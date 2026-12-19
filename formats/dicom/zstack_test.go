package dicom

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// zInst is a TILED_FULL JPEG VOLUME instance of a synthetic Z-stack series:
// a cols×rows matrix in 2×2 tiles, planes focal planes 1.5 µm apart, edf
// marking an extended-depth-of-field instance.
func zInst(path string, cols, rows, planes int, edf bool) idicom.Instance {
	in := dupInst(path, path, "S", cols)
	in.TotalRows = rows
	in.TileCols, in.TileRows = 2, 2
	in.FocalPlanes = planes
	in.ExtendedDepthOfField = edf
	in.NumFrames = planes * ceilDiv(cols, 2) * ceilDiv(rows, 2)
	if planes > 1 {
		in.SpacingBetweenSlices = 0.0015
	}
	return in
}

// zFrame is the synthetic content of frame i of the instance at path.
func zFrame(path string, i int) []byte { return []byte(fmt.Sprintf("%s#%d", path, i)) }

// zSeries builds the 3DHISTECH layout (#85) in miniature: every level twice,
// as a Z-stack of 3 planes and as its EDF image. Z level 0 (4×2, 2 tiles,
// 6 frames) is a concatenation of two parts that splits focal plane 1
// (frames 0–2 in "z0a", 3–5 in "z0b"); Z level 1 (2×1, 1 tile, 3 frames)
// and the EDF levels are single instances. Frame contents name their file
// and frame (zFrame); the two Z level 0 parts number their frames from 0.
func zSeries(t *testing.T) ([]idicom.Instance, map[string][]byte) {
	t.Helper()
	blobs := map[string][]byte{}
	add := func(in idicom.Instance) idicom.Instance {
		var frames [][]byte
		for i := 0; i < in.NumFrames; i++ {
			frames = append(frames, zFrame(in.Path, i))
		}
		blob := append([]byte("header"), buildEncapsulated(frames)...)
		blobs[in.Path] = blob
		in.PixelData = locate(t, blob)
		return in
	}
	z0a := zInst("z0a", 4, 2, 3, false)
	z0a.NumFrames, z0a.ConcatenationUID, z0a.InConcatenationNumber = 3, "9.9", 1
	z0b := zInst("z0b", 4, 2, 3, false)
	z0b.NumFrames, z0b.ConcatenationUID, z0b.InConcatenationNumber, z0b.ConcatenationFrameOffset = 3, "9.9", 2, 3
	return []idicom.Instance{
		add(z0b), add(zInst("e1", 2, 1, 1, true)), add(z0a),
		add(zInst("z1", 2, 1, 3, false)), add(zInst("e0", 4, 2, 1, true)),
	}, blobs
}

func TestZStackSeries(t *testing.T) {
	insts, blobs := zSeries(t)
	tl, err := openSeriesFromInstances(insts, blobOpener(blobs, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()

	pyrs := tl.Pyramids()
	if len(pyrs) != 2 || !pyrs[0].ExtendedDepthOfField || pyrs[1].ExtendedDepthOfField {
		t.Fatalf("pyramids: %d, EDF %v %v; want the EDF pyramid first, then the Z-stack", len(pyrs), pyrs[0].ExtendedDepthOfField, pyrs[len(pyrs)-1].ExtendedDepthOfField)
	}
	if n := len(pyrs[0].Planes); n != 1 || len(pyrs[0].FocalPlanes) > 1 {
		t.Errorf("EDF pyramid: %d planes, focal planes %v; want one plane, no Z", n, pyrs[0].FocalPlanes)
	}
	z := pyrs[1]
	if want := []wsireader.FocalPlane{{OffsetMicrons: -1.5}, {OffsetMicrons: 0}, {OffsetMicrons: 1.5}}; !reflect.DeepEqual(z.FocalPlanes, want) || z.NominalFocalPlane != 1 {
		t.Errorf("Z-stack focal planes %v nominal %d, want %v nominal 1", z.FocalPlanes, z.NominalFocalPlane, want)
	}
	if len(z.Planes) != 3 {
		t.Fatalf("Z-stack: %d planes, want 3", len(z.Planes))
	}
	for i, q := range z.Planes {
		if q.C != 0 || q.Z != i || len(q.Levels) != 2 || q.Levels[0].Size != (wsireader.Size{W: 4, H: 2}) || q.Levels[1].Downsample != 2 {
			t.Errorf("Z plane %d: c=%d z=%d levels %+v", i, q.C, q.Z, q.Levels)
		}
	}

	// Image ids: EDF plane 0, then the Z planes 1–3. Plane z's level-0
	// tile tx is frame z·2 + tx of the concatenation; part b holds frames
	// 3–5 as its own 0–2.
	l0 := func(z, tx int) []byte {
		i := 2*z + tx
		if i < 3 {
			return zFrame("z0a", i)
		}
		return zFrame("z0b", i-3)
	}
	for z := 0; z < 3; z++ {
		for tx := 0; tx < 2; tx++ {
			if got, err := tl.ImageRawTile(1+z, 0, tx, 0); err != nil || !bytes.Equal(got, l0(z, tx)) {
				t.Errorf("Z plane %d level 0 tile %d = %q, %v; want %q", z, tx, got, err, l0(z, tx))
			}
		}
		if got, err := tl.ImageRawTile(1+z, 1, 0, 0); err != nil || !bytes.Equal(got, zFrame("z1", z)) {
			t.Errorf("Z plane %d level 1 = %q, %v; want %q", z, got, err, zFrame("z1", z))
		}
	}
	if got, err := tl.ImageRawTile(0, 0, 1, 0); err != nil || !bytes.Equal(got, zFrame("e0", 1)) {
		t.Errorf("EDF level 0 tile 1 = %q, %v", got, err)
	}

	// Each file is opened once: the focal planes share their levels'.
	if want := []string{"e0", "e1", "z0a", "z0b", "z1"}; !reflect.DeepEqual(tl.TileSources(), want) {
		t.Errorf("sources %v, want %v", tl.TileSources(), want)
	}
	// TileLocation follows the plane into the right part.
	src, off, n, err := tl.ImageTileLocation(1+1, 0, 1, 0) // frame 3: part b's frame 0
	if err != nil || tl.TileSources()[src] != "z0b" || !bytes.Equal(blobs["z0b"][off:off+n], zFrame("z0b", 0)) {
		t.Errorf("location of Z plane 1 tile 1: %d %d %d %v", src, off, n, err)
	}
}

// A Z-stack series without an EDF image is one pyramid; an EDF-only
// series is one pyramid marked EDF.
func TestZStackAlone(t *testing.T) {
	insts, blobs := zSeries(t)
	var z, e []idicom.Instance
	for _, in := range insts {
		if in.ExtendedDepthOfField {
			e = append(e, in)
		} else {
			z = append(z, in)
		}
	}
	for _, c := range []struct {
		name   string
		insts  []idicom.Instance
		edf    bool
		planes int
	}{{"Z-stack only", z, false, 3}, {"EDF only", e, true, 1}} {
		tl, err := openSeriesFromInstances(c.insts, blobOpener(blobs, nil))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		p := tl.Pyramids()
		if len(p) != 1 || p[0].ExtendedDepthOfField != c.edf || len(p[0].Planes) != c.planes {
			t.Errorf("%s: %d pyramids, EDF %v, %d planes", c.name, len(p), p[0].ExtendedDepthOfField, len(p[0].Planes))
		}
		tl.Close()
	}
}

func TestZStackRefusals(t *testing.T) {
	lv := func(f func(*idicom.Instance)) levelInfo {
		in := zInst("a", 4, 2, 3, false)
		if f != nil {
			f(&in)
		}
		return levelInfo{inst: in}
	}
	small := func(in *idicom.Instance) {
		in.Path, in.TotalCols, in.TotalRows, in.NumFrames = "b", 2, 1, 3
	}
	for _, c := range []struct {
		name   string
		levels []levelInfo
		want   string
	}{
		{"focal planes differ", []levelInfo{lv(nil), lv(func(in *idicom.Instance) { small(in); in.FocalPlanes, in.NumFrames = 2, 2 })}, "must hold the same focal planes"},
		{"TILED_SPARSE", []levelInfo{lv(func(in *idicom.Instance) { in.DimOrg = "TILED_SPARSE" })}, "only TILED_FULL"},
		{"no Dimension Organization Type", []levelInfo{lv(func(in *idicom.Instance) { in.DimOrg = "" })}, "only TILED_FULL"},
		{"optical paths", []levelInfo{lv(func(in *idicom.Instance) { in.NumOpticalPaths = 2 })}, "2 optical paths"},
		{"frames", []levelInfo{lv(func(in *idicom.Instance) { in.NumFrames = 5 })}, "5 frames, not 3 focal planes × 2 tiles"},
		{"no spacing", []levelInfo{lv(func(in *idicom.Instance) { in.SpacingBetweenSlices = 0 })}, "without a positive Spacing"},
		{"NaN spacing", []levelInfo{lv(func(in *idicom.Instance) { in.SpacingBetweenSlices = math.NaN() })}, "without a positive Spacing"},
		{"infinite spacing", []levelInfo{lv(func(in *idicom.Instance) { in.SpacingBetweenSlices = math.Inf(1) })}, "without a positive Spacing"},
		{"spacing differs", []levelInfo{lv(nil), lv(func(in *idicom.Instance) { small(in); in.SpacingBetweenSlices = 0.002 })}, "Spacing Between Slices 0.002 mm"},
		{"same size twice", []levelInfo{lv(nil), lv(func(in *idicom.Instance) { in.Path = "b" })}, "ambiguous"},
	} {
		_, _, err := zStack(c.levels)
		if err == nil || !strings.Contains(err.Error(), c.want) || !errors.Is(err, wsireader.ErrUnsupportedFormat) {
			t.Errorf("%s: %v, want %q wrapping ErrUnsupportedFormat", c.name, err, c.want)
		}
	}

	// Focal planes of epifluorescence, even one path, aren't read as
	// brightfield.
	fl := chanLevel("A", 400, 400)
	fl.inst.FocalPlanes, fl.inst.SpacingBetweenSlices, fl.inst.DimOrg = 3, 0.001, "TILED_FULL"
	if _, _, err := assemblePyramid([]idicom.Instance{fl.inst}); err == nil || !strings.Contains(err.Error(), "fluorescence Z-stacks") {
		t.Errorf("fluorescence Z: %v", err)
	}
}

// The folder's dominant series counts EDF and Z-stack levels apart, and
// not a concatenation missing a part (#85): 3DHISTECH's folder holds a
// partial copy of the series whose UID sorts first.
func TestLevelCountZStack(t *testing.T) {
	insts, _ := zSeries(t)
	if n := levelCount(insts); n != 4 {
		t.Errorf("complete series: %d levels, want 4 (2 EDF + 2 Z)", n)
	}
	var partial []idicom.Instance
	for _, in := range insts {
		if in.Path != "z0a" { // Z level 0 loses its first part
			in.SeriesUID = "A" // sorts before "S"
			partial = append(partial, in)
		}
	}
	if n := levelCount(partial); n != 3 {
		t.Errorf("partial series: %d levels, want 3", n)
	}
	if uid := dominantSeriesUID(append(partial, insts...), nil); uid != "S" {
		t.Errorf("dominant = %q, want the complete series", uid)
	}

	// Without In-concatenation Total Number (3DHISTECH writes none), a
	// missing last part shows only in the frame count: it doesn't count as
	// a level, and the series doesn't open (its tiles would read blank).
	var noLast []idicom.Instance
	for _, in := range insts {
		if in.Path != "z0b" {
			in.SeriesUID = "A"
			noLast = append(noLast, in)
		}
	}
	if n := levelCount(noLast); n != 3 {
		t.Errorf("series missing its last part: %d levels, want 3", n)
	}
	if uid := dominantSeriesUID(append(noLast, insts...), nil); uid != "S" {
		t.Errorf("dominant = %q, want the complete series", uid)
	}
	_, blobs := zSeries(t)
	if _, err := openSeriesFromInstances(noLast, blobOpener(blobs, nil)); err == nil ||
		!strings.Contains(err.Error(), "3 frames, not 3 focal plane(s) × 2 tiles (a part is missing?)") || !errors.Is(err, wsireader.ErrUnsupportedFormat) {
		t.Errorf("open without the last part: %v", err)
	}
}

// EDF and other levels split into two pyramids only when they share a
// size (the 3DHISTECH layout); otherwise the series is one pyramid, as
// before #85, marked EDF only when every level is.
func TestEDFSplitOnlyOnSharedSize(t *testing.T) {
	_, blobs := zSeries(t)
	e0 := zInst("e0", 4, 2, 1, true)
	e0.PixelData = locate(t, blobs["e0"])
	z1 := zInst("z1", 2, 1, 1, false) // single-plane, 2×1
	z1.NumFrames = 1
	z1.PixelData = locate(t, blobs["z1"])
	tl, err := openSeriesFromInstances([]idicom.Instance{z1, e0}, blobOpener(blobs, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	p := tl.Pyramids()
	if len(p) != 1 || p[0].ExtendedDepthOfField || len(p[0].Planes[0].Levels) != 2 {
		t.Errorf("EDF level 0 + other level 1: %d pyramids, EDF %v; want one 2-level pyramid, not marked", len(p), p[0].ExtendedDepthOfField)
	}
}

// A VOLUME instance left out of the Z-stack pyramid (a different extent)
// is reported under pyramid 1.
func TestNotLevelPyramid(t *testing.T) {
	insts, _ := zSeries(t)
	for i := range insts {
		insts[i].ImagedVolumeWidth, insts[i].ImagedVolumeHeight = 1, 0.5
	}
	odd := zInst("zx", 1, 1, 3, false)
	odd.ImagedVolumeWidth, odd.ImagedVolumeHeight = 0.5, 0.5
	s, err := assembleSeries(append(insts, odd))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.notLevels) != 1 || s.notLevels[0].pyr != 1 || !strings.Contains(s.notLevels[0].msg, "zx") {
		t.Errorf("left out: %+v, want zx under pyramid 1", s.notLevels)
	}
}

// How an EDF pyramid was made (#96): Number of Focal Planes and Distance
// Between Focal Planes when every instance of its levels records the same
// usable value, else 0; never on the Z-stack, even when its instances
// carry them.
func TestEDFProvenance(t *testing.T) {
	set := func(insts []idicom.Instance, n int, d float64) {
		for i := range insts {
			insts[i].EDFFocalPlanes, insts[i].EDFFocalPlaneDistance = n, d
		}
	}
	for _, c := range []struct {
		name   string
		edit   func(insts []idicom.Instance)
		wantN  int
		wantD  float64
		zN     int
		zD     float64
		single bool // one pyramid of EDF levels only
	}{
		{name: "recorded", edit: func(in []idicom.Instance) {
			set(in, 5, 1)
		}, wantN: 5, wantD: 1},
		{name: "absent", edit: func([]idicom.Instance) {}},
		{name: "planes differ", edit: func(in []idicom.Instance) {
			set(in, 5, 0.5)
			in[1].EDFFocalPlanes = 3 // e1
		}, wantD: 0.5},
		{name: "distance missing on one level", edit: func(in []idicom.Instance) {
			set(in, 5, 1)
			in[4].EDFFocalPlaneDistance = 0 // e0
		}, wantN: 5},
		{name: "zero and negative", edit: func(in []idicom.Instance) {
			set(in, 0, -1)
		}},
		{name: "NaN", edit: func(in []idicom.Instance) {
			set(in, 2, math.NaN())
		}, wantN: 2},
		{name: "EDF levels only", edit: func(in []idicom.Instance) {
			set(in, 7, 2.5)
		}, wantN: 7, wantD: 2.5, single: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			insts, _ := zSeries(t)
			c.edit(insts)
			if c.single {
				insts = []idicom.Instance{insts[1], insts[4]} // e1, e0
			}
			s, err := assembleSeries(insts)
			if err != nil {
				t.Fatal(err)
			}
			p := s.pyrs[0]
			if !p.edf || p.edfPlanes != c.wantN || p.edfSpacing != c.wantD {
				t.Errorf("EDF pyramid: edf %v, %d planes %g µm apart; want %d, %g", p.edf, p.edfPlanes, p.edfSpacing, c.wantN, c.wantD)
			}
			if c.single {
				if len(s.pyrs) != 1 {
					t.Errorf("%d pyramids, want 1", len(s.pyrs))
				}
				return
			}
			if z := s.pyrs[1]; z.edf || z.edfPlanes != 0 || z.edfSpacing != 0 {
				t.Errorf("Z-stack: edf %v, %d planes %g µm apart; want none", z.edf, z.edfPlanes, z.edfSpacing)
			}
		})
	}

	// A concatenation part that disagrees with its first part.
	a, b := zInst("a", 4, 2, 1, true), zInst("b", 4, 2, 1, true)
	a.EDFFocalPlanes, a.EDFFocalPlaneDistance = 5, 1
	b.EDFFocalPlanes, b.EDFFocalPlaneDistance = 5, 2
	if n, d := edfProvenance([][]levelInfo{{{inst: a, parts: []idicom.Instance{a, b}}}}); n != 5 || d != 0 {
		t.Errorf("parts disagreeing on the distance: %d, %g; want 5, 0", n, d)
	}

	// Through the tiler to the public Pyramid.
	insts, blobs := zSeries(t)
	set(insts, 5, 1)
	tl, err := openSeriesFromInstances(insts, blobOpener(blobs, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer tl.Close()
	p := tl.Pyramids()
	if p[0].EDFFocalPlanes != 5 || p[0].EDFFocalPlaneSpacingMicrons != 1 || p[1].EDFFocalPlanes != 0 || p[1].EDFFocalPlaneSpacingMicrons != 0 {
		t.Errorf("pyramids: EDF %d, %g; Z-stack %d, %g; want 5, 1 and 0, 0",
			p[0].EDFFocalPlanes, p[0].EDFFocalPlaneSpacingMicrons, p[1].EDFFocalPlanes, p[1].EDFFocalPlaneSpacingMicrons)
	}
}
