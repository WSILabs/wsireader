package dicom

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"iter"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
	"github.com/wsilabs/wsireader/internal/format"
)

// Compile-time assertion: *Tiler satisfies format.Reader.
var _ format.Reader = (*Tiler)(nil)

// instanceOpener opens an instance file for random access and returns a
// closer. Production opens the file (fileOpener); tests inject blobs.
type instanceOpener func(path string) (src *io.SectionReader, closeFn func() error, err error)

type levelEngine struct {
	info    levelInfo
	frames  *levelFrames
	tileMap map[tileKey]int
	grid    wsireader.Size
	// base is the plane's first frame in the level: z × tiles for focal
	// plane z of a Z-stack, whose planes share the level's frames, files
	// and tileMap (#85); 0 otherwise.
	base int
	// channel: a fluorescence channel plane (#42 step 4), decoded as gray.
	channel bool
}

// Tiler is the formats/dicom reader. It keeps one open file per instance a
// pyramid level is stored in (more than one for a concatenation), reads each
// frame from it on demand, and closes them in Close().
type Tiler struct {
	pyrs []wsireader.Pyramid
	// planes holds each plane's level engines, indexed by the image id the
	// read methods take: the planes of every pyramid, in pyramid order,
	// then plane order (one plane for brightfield, one per optical path
	// for a fluorescence series, one per focal plane for a Z-stack).
	// levels holds the same planes' wsireader levels.
	planes     [][]*levelEngine
	levels     [][]wsireader.Level
	associated []wsireader.AssociatedImage
	meta       wsireader.Metadata
	dmeta      Metadata // format-specific (Task 8)
	icc        []byte
	notLevels  []notLevel // VOLUME instances left out of a pyramid (Validate)
	closers    []func() error
	sources    []string // level instance files, as opened; frameIndex.source indexes it
}

func openSeriesFromInstances(insts []idicom.Instance, open instanceOpener) (*Tiler, error) {
	s, err := assembleSeries(insts)
	if err != nil {
		return nil, err
	}
	t := &Tiler{}
	for k, p := range s.pyrs {
		pyr := wsireader.Pyramid{
			Index:                       k,
			ExtendedDepthOfField:        p.edf,
			EDFFocalPlanes:              p.edfPlanes,
			EDFFocalPlaneSpacingMicrons: p.edfSpacing,
		}
		for pi, plane := range p.planes {
			var engines []*levelEngine
			for i, li := range plane {
				eng, err := t.openLevel(li, i, open)
				if err != nil {
					t.Close()
					if len(p.planes) > 1 {
						return nil, fmt.Errorf("dicom: optical path %q: %w", p.paths[pi].ID, err)
					}
					return nil, err
				}
				eng.channel = p.channels
				engines = append(engines, eng)
			}
			if p.focal > 1 {
				// One plane per focal plane, each a window on the shared
				// level engines' frames.
				for z := 0; z < p.focal; z++ {
					zs := make([]*levelEngine, len(engines))
					for i, e := range engines {
						ze := *e
						ze.base = z * e.grid.W * e.grid.H
						zs[i] = &ze
					}
					t.addPlane(&pyr, wsireader.Plane{C: 0, Z: z}, zs)
				}
				continue
			}
			t.addPlane(&pyr, wsireader.Plane{C: pi}, engines)
		}
		if p.channels {
			pyr.Channels = channelsOf(p.paths, p.planes[0][0].inst.BitsStored)
			pyr.FocalPlanes = []wsireader.FocalPlane{{OffsetMicrons: 0}}
		}
		if p.focal > 1 {
			pyr.FocalPlanes, pyr.NominalFocalPlane = focalPlaneOffsets(p.focal, p.spacing)
		}
		t.pyrs = append(t.pyrs, pyr)
	}
	l0 := s.levels()[0].inst
	t.meta, t.dmeta = buildMetadata(l0, s)  // Task 8
	t.associated = buildAssociated(s, open) // Task 7
	t.icc = l0.ICCProfile
	t.notLevels = s.notLevels
	return t, nil
}

// addPlane appends plane q, read through engines, to pyr and to the image
// ids the read methods take.
func (t *Tiler) addPlane(pyr *wsireader.Pyramid, q wsireader.Plane, engines []*levelEngine) {
	levels := buildLevels(engines)
	q.Levels = levels
	pyr.Planes = append(pyr.Planes, q)
	t.planes = append(t.planes, engines)
	t.levels = append(t.levels, levels)
}

// openLevel opens the instance files of level i (li) and indexes their
// frames; the files join t.closers and t.sources.
func (t *Tiler) openLevel(li levelInfo, i int, open instanceOpener) (*levelEngine, error) {
	frames := &levelFrames{}
	for _, part := range li.parts {
		src, closeFn, err := open(part.Path)
		if err != nil {
			return nil, err
		}
		t.closers = append(t.closers, closeFn)
		var fi *frameIndex
		if part.PixelData.Encapsulated {
			fi, err = newFrameIndex(src, src.Size(), part.PixelData)
		} else {
			fi, err = newNativeFrameIndex(src.Size(), src, part.PixelData, nativeFrameSize(part), part.NumFrames)
		}
		if err != nil {
			return nil, fmt.Errorf("dicom: level %d (%s): %w", i, part.Path, err)
		}
		if fi.nativeSize == 0 && fi.offsets == nil {
			fi.useCache(src, part) // walked before in this process? (#220)
		}
		fi.source = len(t.sources)
		t.sources = append(t.sources, part.Path)
		frames.parts = append(frames.parts, fi)
		frames.starts = append(frames.starts, part.ConcatenationFrameOffset)
	}
	across := ceilDiv(li.inst.TotalCols, li.inst.TileCols)
	down := ceilDiv(li.inst.TotalRows, li.inst.TileRows)
	return &levelEngine{
		info:    li,
		frames:  frames,
		tileMap: buildTileMap(li.inst.Sparse(), across, down, li.inst.TileCols, li.inst.TileRows, li.inst.FramePositions, li.inst.NumFrames),
		grid:    wsireader.Size{W: across, H: down},
	}, nil
}

func buildLevels(engines []*levelEngine) []wsireader.Level {
	out := make([]wsireader.Level, len(engines))
	for i, e := range engines {
		out[i] = wsireader.Level{
			Index:       i,
			Size:        wsireader.Size{W: e.info.inst.TotalCols, H: e.info.inst.TotalRows},
			TileSize:    wsireader.Size{W: e.info.inst.TileCols, H: e.info.inst.TileRows},
			Grid:        e.grid,
			TileOverlap: wsireader.Point{},
			Compression: compressionForSyntax(e.info.inst.TransferSyntax),
			Downsample:  e.info.downsample,
		}
	}
	return out
}

// nativeFrameSize is the byte size of one native (uncompressed) frame:
// Rows × Columns × Samples per Pixel × Bits Allocated / 8. Bits Allocated is
// a multiple of 8 for WSM (PS3.3 C.8.12.4.1.x: 8 or 16).
func nativeFrameSize(in idicom.Instance) int64 {
	bits := in.BitsAllocated
	if bits == 0 {
		bits = 8
	}
	spp := max(in.SamplesPerPixel, 1)
	return int64(in.TileCols) * int64(in.TileRows) * int64(spp) * int64(bits/8)
}

func ceilDiv(a, b int) int {
	if b == 0 {
		return 0
	}
	return (a + b - 1) / b
}

// --- format.Reader methods ---

func (t *Tiler) Format() wsireader.Format                      { return wsireader.FormatDICOM }
func (t *Tiler) Pyramids() []wsireader.Pyramid                 { return t.pyrs }
func (t *Tiler) AssociatedImages() []wsireader.AssociatedImage { return t.associated }
func (t *Tiler) Metadata() wsireader.Metadata                  { return t.meta }
func (t *Tiler) ICCProfile() []byte                            { return t.icc }

func (t *Tiler) Level(imageIdx, level int) (wsireader.Level, error) {
	if err := t.checkLevel(imageIdx, level); err != nil {
		return wsireader.Level{}, err
	}
	return t.levels[imageIdx][level], nil
}

// checkLevel wraps the wsireader sentinels, so callers (and the C API's
// WR_ERR_RANGE) can recognize an out-of-range image or level.
func (t *Tiler) checkLevel(imageIdx, level int) error {
	if imageIdx < 0 || imageIdx >= len(t.planes) {
		return fmt.Errorf("dicom: image %d: %w", imageIdx, wsireader.ErrImageIndexOutOfRange)
	}
	if level < 0 || level >= len(t.planes[imageIdx]) {
		return fmt.Errorf("dicom: level %d: %w", level, wsireader.ErrLevelOutOfRange)
	}
	return nil
}

func (t *Tiler) ImageRawTile(imageIdx, level, tx, ty int) ([]byte, error) {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return nil, err
	}
	if tx < 0 || ty < 0 || tx >= e.grid.W || ty >= e.grid.H {
		return nil, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileOutOfBounds}
	}
	idx, ok := e.tileMap[tileKey{tx, ty}]
	if !ok {
		// A TILED_SPARSE level with no frame at this position: an empty
		// cell, reported like every other format's (#24).
		return nil, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrSparseTile}
	}
	out, err := e.frames.frame(e.base + idx)
	if err != nil {
		return nil, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
	}
	return out, nil
}

func (t *Tiler) ImageRawTileInto(imageIdx, level, tx, ty int, dst []byte) (int, error) {
	b, err := t.ImageRawTile(imageIdx, level, tx, ty)
	if err != nil {
		return 0, err
	}
	if len(dst) < len(b) {
		return 0, io.ErrShortBuffer // as every reader reports it (TileMaxSize sizes dst)
	}
	return copy(dst, b), nil
}

func (t *Tiler) engine(imageIdx, level int) (*levelEngine, error) {
	if err := t.checkLevel(imageIdx, level); err != nil {
		return nil, err
	}
	return t.planes[imageIdx][level], nil
}

// ImageTileMaxSize returns the largest frame length for the level (bound for
// buffers). With no offset table in the instance this walks every frame's
// item header once (see frameIndex).
func (t *Tiler) ImageTileMaxSize(imageIdx, level int) int {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return 0
	}
	return e.frames.maxLength()
}

// ImageKnownTileMaxSize is ImageTileMaxSize when it needs no walk of the
// item headers: false for a level of an instance with no offset table
// until its frames are indexed, by its first tile read or TileMaxSize
// (#213). Level.KnownTileMaxSize calls it.
func (t *Tiler) ImageKnownTileMaxSize(imageIdx, level int) (int, bool) {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return 0, true // as ImageTileMaxSize: nothing to read
	}
	return e.frames.knownMaxLength()
}

// ImageIndexState reports whether the level's frame positions are known,
// reading nothing (#220). Level.IndexState calls it.
func (t *Tiler) ImageIndexState(imageIdx, level int) wsireader.IndexState {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return wsireader.IndexNotNeeded // as ImageKnownTileMaxSize: nothing to read
	}
	return e.frames.indexState()
}

// DICOM frames are self-contained JPEGs: no shared prefix.
func (t *Tiler) ImageTilePrefix(imageIdx, level int) []byte { return nil }
func (t *Tiler) ImageTileBodyMaxSize(imageIdx, level int) int {
	return t.ImageTileMaxSize(imageIdx, level)
}
func (t *Tiler) ImageTileBodyInto(imageIdx, level, tx, ty int, dst []byte) (int, error) {
	return t.ImageRawTileInto(imageIdx, level, tx, ty, dst)
}

func (t *Tiler) ImageTileReader(imageIdx, level, tx, ty int) (io.ReadCloser, error) {
	b, err := t.ImageRawTile(imageIdx, level, tx, ty)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (t *Tiler) WarmLevel(imageIdx, level int) error {
	return t.WarmLevelContext(context.Background(), imageIdx, level)
}

// WarmLevelContext is WarmLevel, stopped when ctx is done (#220): a walk
// stopped partway returns ctx's error and leaves the level IndexNeeded,
// and the next one starts over. Level.WarmContext calls it.
func (t *Tiler) WarmLevelContext(ctx context.Context, imageIdx, level int) error {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return err
	}
	return e.frames.warm(ctx)
}

func (t *Tiler) ImageRangeTiles(ctx context.Context, imageIdx, level int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return func(yield func(wsireader.Point, wsireader.TileResult) bool) {
		e, err := t.engine(imageIdx, level)
		if err != nil {
			return
		}
		for ty := 0; ty < e.grid.H; ty++ {
			for tx := 0; tx < e.grid.W; tx++ {
				select {
				case <-ctx.Done():
					return
				default:
				}
				b, err := t.ImageRawTile(imageIdx, level, tx, ty)
				if !yield(wsireader.Point{X: tx, Y: ty}, wsireader.TileResult{Bytes: b, Err: err}) {
					return
				}
			}
		}
	}
}

func (t *Tiler) Close() error {
	var firstErr error
	for _, c := range t.closers {
		if c != nil {
			if err := c(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// TileSources lists the instance files that hold pyramid levels, as opened;
// ImageTileLocation's source indexes it (#24).
func (t *Tiler) TileSources() []string { return t.sources }

// ImageTileLocation reports where a tile's frame lives: the instance file,
// and the item value of an encapsulated frame or the computed range of a
// native one (#24). See wsireader.Level.TileLocation.
func (t *Tiler) ImageTileLocation(imageIdx, level, tx, ty int) (int, int64, int64, error) {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return 0, 0, 0, err
	}
	if tx < 0 || ty < 0 || tx >= e.grid.W || ty >= e.grid.H {
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrTileOutOfBounds}
	}
	idx, ok := e.tileMap[tileKey{tx, ty}]
	if !ok {
		return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: wsireader.ErrSparseTile}
	}
	fi, j, err := e.frames.locate(e.base + idx)
	if err == nil {
		var off, n int64
		if off, n, err = fi.location(j); err == nil {
			return fi.source, off, n, nil
		}
	}
	return 0, 0, 0, &wsireader.TileError{Level: level, X: tx, Y: ty, Err: err}
}

// ImageStoredCells lists the cells holding a frame: the level's tile map.
// A sparse grid is declared by the Total Pixel Matrix, and the core's
// TilesInFileOrder would otherwise visit every cell of it.
func (t *Tiler) ImageStoredCells(imageIdx, level int) ([]wsireader.Point, bool) {
	e, err := t.engine(imageIdx, level)
	if err != nil {
		return nil, false
	}
	out := make([]wsireader.Point, 0, len(e.tileMap))
	for k := range e.tileMap {
		out = append(out, wsireader.Point{X: k.tx, Y: k.ty})
	}
	return out, true
}
