package wsireader

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/fastpath"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// openAnyHook is set by internal/format's bridge to avoid an import cycle.
// internal/format imports wsireader; wsireader cannot import internal/format.
// Returns an any value that satisfies slideReader (a format.Reader).
// dispatchOpen type-asserts the result to slideReader.
var openAnyHook func(
	r io.ReaderAt,
	size int64,
	tileSize Size,
	hasTileSize bool,
	corruptTilePolicy CorruptTilePolicy,
	ndpiSynthLabel bool,
	backing Backing,
) (any, error)

// dicomPathOpenHook is set by formats/dicom's init() via SetDICOMPathOpenHook
// to avoid an import cycle: formats/dicom imports wsireader; wsireader cannot
// import formats/dicom. The hook receives the path and returns a slideReader
// wrapped in an any (type-asserted in OpenFile). Returns the bare
// ErrUnsupportedFormat if the path is not a DICOM series; OpenFile falls
// through to normal dispatch. Any other error is reported.
var dicomPathOpenHook func(path string) (any, error)

// SetDICOMPathOpenHook registers the DICOM path-open function. Called once
// from formats/dicom's init() via factory.go. The hook receives a path (file
// or directory) and returns a slideReader (as any) or an error. If it returns
// the bare ErrUnsupportedFormat the path is not DICOM and OpenFile falls
// through to the normal single-file dispatch; an error wrapping it (a DICOM
// series the reader refuses) is reported. Not safe for concurrent use during
// setup.
//
// This indirection avoids an import cycle: formats/dicom imports the root
// wsireader package (for Level, Image, etc.); the root cannot import
// formats/dicom. The same pattern is used by internal/format (SetOpenAnyHook).
func SetDICOMPathOpenHook(fn func(path string) (any, error)) {
	dicomPathOpenHook = fn
}

// dicomSeriesOpenHook opens one DICOM series by Series Instance UID; set by
// formats/dicom's init() via SetDICOMSeriesOpenHook. OpenFile uses it
// instead of dicomPathOpenHook when [WithDICOMSeriesUID] is set.
var dicomSeriesOpenHook func(path, seriesUID string) (any, error)

// SetDICOMSeriesOpenHook registers the DICOM open-by-series-UID function.
// Called once from formats/dicom's init(). The hook receives a path (folder
// or DICOM file) and a non-empty Series Instance UID and returns a
// slideReader (as any) or an error: one wrapping [ErrUnsupportedFormat] when
// the path is not DICOM, or [ErrDICOMSeriesNotFound] when the series isn't
// there. Unlike [SetDICOMPathOpenHook]'s hook, OpenFile never falls through
// to other formats on its error. Not safe for concurrent use during setup.
func SetDICOMSeriesOpenHook(fn func(path, seriesUID string) (any, error)) {
	dicomSeriesOpenHook = fn
}

// dziPathOpenHook is set by formats/dzi's init() via SetDZIPathOpenHook. It is
// consulted by OpenFile after the DICOM hook and before single-file dispatch,
// because bare DZI is path-based (a .dzi manifest + a sibling _files/ tile tree
// that an io.ReaderAt alone cannot locate). nil when formats/dzi is not imported.
var dziPathOpenHook func(path string) (any, error)

// SetDZIPathOpenHook registers the bare-DZI path-open function. Called once from
// formats/dzi's init().
func SetDZIPathOpenHook(fn func(path string) (any, error)) {
	dziPathOpenHook = fn
}

// mrxsPathOpenHook is set by formats/mrxs's init() via SetMRXSPathOpenHook.
// It is consulted by OpenFile after the DZI hook and before single-file
// dispatch: a MIRAX slide is a .mrxs file (only a JPEG preview) plus a sibling
// folder of index and data files, which an io.ReaderAt alone cannot locate.
// nil when formats/mrxs is not imported. It receives the [Backing] OpenFile
// was asked for, which applies to each data file (#39).
var mrxsPathOpenHook func(path string, b Backing) (any, error)

// SetMRXSPathOpenHook registers a MIRAX path-open function that takes no
// backing (each data file is then read however the function reads it).
// Kept for compatibility: formats/mrxs uses [SetMRXSPathOpenHookBacking].
func SetMRXSPathOpenHook(fn func(path string) (any, error)) {
	mrxsPathOpenHook = func(path string, _ Backing) (any, error) { return fn(path) }
}

// SetMRXSPathOpenHookBacking registers the MIRAX path-open function, which
// receives the [Backing] chosen for OpenFile. Called once from formats/mrxs's
// init().
func SetMRXSPathOpenHookBacking(fn func(path string, b Backing) (any, error)) {
	mrxsPathOpenHook = fn
}

// registeredFormatsHook is set by internal/format's bridge, like openAnyHook.
// It lists the formats Open dispatches to, in order: the main registry, then
// the fallbacks.
var registeredFormatsHook func() (main, fallback []Format)

// SetRegisteredFormatsHook registers the function [Formats] lists the
// byte-dispatched formats with. Called once from internal/format's init()
// via a bridge file; not for callers.
func SetRegisteredFormatsHook(fn func() (main, fallback []Format)) {
	registeredFormatsHook = fn
}

// SetOpenAnyHook registers the format dispatch function. Called once from
// internal/format's init() via a bridge file. Must be called before any
// Open/OpenFile call. Not safe for concurrent use during setup.
func SetOpenAnyHook(fn func(
	r io.ReaderAt,
	size int64,
	tileSize Size,
	hasTileSize bool,
	corruptTilePolicy CorruptTilePolicy,
	ndpiSynthLabel bool,
	backing Backing,
) (any, error)) {
	openAnyHook = fn
}

func dispatchOpen(r io.ReaderAt, size int64, cfg *config) (slideReader, error) {
	if openAnyHook == nil {
		return nil, fmt.Errorf("wsireader: no format registered — import a formats package (e.g. _ \"github.com/wsilabs/wsireader/formats/all\")")
	}
	result, err := openAnyHook(r, size, cfg.tileSize, cfg.hasTileSize, cfg.corruptTile, cfg.ndpiSynthLabel, cfg.backing)
	if err != nil {
		return nil, err
	}
	sr, ok := result.(slideReader)
	if !ok {
		return nil, fmt.Errorf("wsireader: internal error: format returned unexpected type %T", result)
	}
	return sr, nil
}

// Open parses r as a WSI file and returns a *Slide for the matching format.
// size is the total file size in bytes.
//
// Dispatch probes each registered format in registration order; the first
// whose match function returns nil wins. Returns an error if no format
// claims the input (requires a format package to be imported, e.g.
// _ "github.com/wsilabs/wsireader/formats/all").
func Open(r io.ReaderAt, size int64, opts ...Option) (*Slide, error) {
	cfg := newConfig(opts)
	rdr, err := dispatchOpen(r, size, cfg)
	if err != nil {
		return nil, err
	}
	return newSlide(rdr, size, cfg.resolveMemoryBudget())
}

// OpenFile opens path for reading and delegates to [Open]. The
// returned [*Slide] owns the underlying file handle (or memory map);
// Close releases it.
//
// # DICOM series (Contract 1 & 2)
//
// DICOM VL Whole Slide Microscopy is the only format reachable via
// OpenFile but NOT via Open(io.ReaderAt, size). A DICOM series is
// multi-file; [Open] cannot express it. When the formats/dicom package
// is imported (e.g. via _ "github.com/wsilabs/wsireader/formats/all"),
// OpenFile detects DICOM before the normal single-file dispatch:
//
//   - Directory path: opens the directory's dominant WSM series (the one
//     with the most pyramid levels; ties go to the lexicographically
//     first Series Instance UID).
//   - Single DICOM file (Contract 2): performs a bounded sibling-scan —
//     same directory only, same SeriesUID only, WSM-filtered — so that
//     passing any one instance opens the full series.
//   - [WithDICOMSeriesUID] picks a series by UID instead (see there).
//
// The [WithBacking] option is accepted but ignored for DICOM (the Tiler
// owns its own per-instance mmaps).
//
// The default backing is [BackingAuto]: the file is
// memory-mapped read-only and tile reads become userspace memcpys
// from the mapped region — no pread(2) syscall per [Level.Tile]
// call. The kernel page cache handles paging in tile-data regions
// on first access; warm-cache reads hit RAM at memory-bandwidth
// speed. When the file can't be mapped (some FUSE / network mounts,
// platform limits), OpenFile reopens it with the os.File + pread
// path instead.
//
// Pass [WithBacking](BackingPread) to always use pread, e.g. when the
// caller needs os.File truncation semantics, or
// [WithBacking](BackingMmap) to require a mapping.
//
// Failure modes:
//   - mmap unavailable for this file under BackingMmap (filesystem
//     doesn't support it, or some platform-specific failure): returns
//     [ErrMmapUnavailable] wrapping the underlying error.
//   - file truncated underneath an open mmap-backed *Slide: subsequent
//     Tile() calls into the truncated region raise SIGBUS in the
//     calling thread. WSI files don't get truncated under normal
//     use; if your storage allows it, use BackingPread.
func OpenFile(path string, opts ...Option) (*Slide, error) {
	s, err := openFile(path, opts...)
	if err == nil {
		s.path = path
	}
	return s, err
}

// openFile is OpenFile without recording the path.
func openFile(path string, opts ...Option) (*Slide, error) {
	cfg := newConfig(opts)

	// A DICOM series chosen by UID: only the DICOM reader can satisfy it,
	// so its errors (not DICOM, no such series) are final.
	if cfg.dicomSeriesUID != "" {
		if dicomSeriesOpenHook == nil {
			return nil, fmt.Errorf("wsireader: WithDICOMSeriesUID needs the DICOM reader — import formats/dicom (or formats/all)")
		}
		result, err := dicomSeriesOpenHook(path, cfg.dicomSeriesUID)
		if err != nil {
			return nil, err
		}
		sr, ok := result.(slideReader)
		if !ok {
			return nil, fmt.Errorf("wsireader: dicom hook returned unexpected type %T", result)
		}
		return newSlide(sr, 0, cfg.resolveMemoryBudget())
	}

	// DICOM path-aware branch — must come before the single-file dispatch
	// because DICOM is multi-file (a directory or a single instance that
	// expands to its sibling series). The hook is nil when formats/dicom is
	// not imported. The bare ErrUnsupportedFormat from the hook means "not a
	// DICOM WSM path — fall through to normal dispatch"; an error that wraps
	// it is a DICOM series the reader refuses, reported as is.
	if dicomPathOpenHook != nil {
		result, err := dicomPathOpenHook(path)
		if err == nil {
			sr, ok := result.(slideReader)
			if !ok {
				return nil, fmt.Errorf("wsireader: dicom hook returned unexpected type %T", result)
			}
			return newSlide(sr, 0, cfg.resolveMemoryBudget())
		}
		if err != ErrUnsupportedFormat {
			return nil, err
		}
		// The bare ErrUnsupportedFormat: not DICOM — fall through.
	}

	// Bare-DZI path-aware branch — same rationale as DICOM: bare DZI is a .dzi
	// manifest + sibling _files/ tile tree, so it needs the path, not just an
	// io.ReaderAt. ErrUnsupportedFormat means "not a bare DZI — fall through."
	if dziPathOpenHook != nil {
		result, err := dziPathOpenHook(path)
		if err == nil {
			sr, ok := result.(slideReader)
			if !ok {
				return nil, fmt.Errorf("wsireader: dzi hook returned unexpected type %T", result)
			}
			return newSlide(sr, 0, cfg.resolveMemoryBudget())
		}
		if !errors.Is(err, ErrUnsupportedFormat) {
			return nil, err
		}
		// ErrUnsupportedFormat: not a bare DZI — fall through to normal dispatch.
	}

	// MIRAX path-aware branch: a .mrxs file and its sibling data folder. Like
	// the DICOM and DZI hooks, ErrUnsupportedFormat means "not MRXS — fall
	// through", but only the bare sentinel: a MIRAX slide refused by design
	// (fluorescence) wraps it, and that refusal is final, not "unknown format".
	if mrxsPathOpenHook != nil {
		result, err := mrxsPathOpenHook(path, cfg.backing)
		if err == nil {
			sr, ok := result.(slideReader)
			if !ok {
				return nil, fmt.Errorf("wsireader: mrxs hook returned unexpected type %T", result)
			}
			return newSlide(sr, 0, cfg.resolveMemoryBudget())
		}
		if err != ErrUnsupportedFormat { //nolint:errorlint // identity: see above
			return nil, err
		}
	}

	switch cfg.backing {
	case BackingAuto:
		s, err := openFileMmap(path, opts)
		if errors.Is(err, ErrMmapUnavailable) {
			return openFilePread(path, opts)
		}
		return s, err
	case BackingMmap:
		return openFileMmap(path, opts)
	case BackingPread:
		return openFilePread(path, opts)
	default:
		return nil, fmt.Errorf("wsireader: unknown backing %d", cfg.backing)
	}
}

// openFilePread is the v0.8 (and earlier) os.File + pread(2) path.
// Used for BackingPread, and for BackingAuto when mapping fails.
func openFilePread(path string, opts []Option) (*Slide, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("wsireader: %w", err) // names the path: "open <path>: ..."
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("wsireader: %w", err)
	}
	cfg := newConfig(opts)
	cfg.backing = BackingPread
	rdr, err := dispatchOpen(f, info.Size(), cfg)
	if err != nil {
		f.Close()
		return nil, pathError(path, err)
	}
	fc := &fileCloser{slideReader: rdr, f: f}
	return newSlide(fc, info.Size(), cfg.resolveMemoryBudget())
}

// pathError puts the path before an error from opening the file's bytes,
// once: the error itself already starts "wsireader:" (a sentinel such as
// ErrUnknownFormat) or names its reader ("svs: ..."), so the path needs no
// second "wsireader:" (WSILabs/wsitools#142: "wsireader: <path>: wsireader:
// unknown format").
func pathError(path string, err error) error { return fmt.Errorf("%s: %w", path, err) }

// openMmap maps a file read-only; a variable so tests can make mapping fail.
var openMmap = tiff.OpenMmap

// openFileMmap is the mmap path (BackingMmap, and BackingAuto first). Memory-maps the file and
// passes the resulting *tiff.MmapFile (which implements io.ReaderAt
// + io.Closer) to dispatchOpen. The returned *Slide owns the mapping;
// Close unmaps and releases the underlying file.
func openFileMmap(path string, opts []Option) (*Slide, error) {
	m, err := openMmap(path)
	if err != nil {
		// A file that can't be opened at all (missing, no permission) is
		// not an mmap problem: report the open error itself.
		var pe *fs.PathError
		if errors.As(err, &pe) && pe.Op == "open" {
			return nil, fmt.Errorf("wsireader: %w", err) // names the path: "open <path>: ..."
		}
		return nil, fmt.Errorf("%s: %w: %v", path, ErrMmapUnavailable, err)
	}
	cfg := newConfig(opts)
	cfg.backing = BackingMmap
	rdr, err := dispatchOpen(m, m.Size(), cfg)
	if err != nil {
		m.Close()
		return nil, pathError(path, err)
	}
	mc := &mmapCloser{slideReader: rdr, m: m}
	return newSlide(mc, m.Size(), cfg.resolveMemoryBudget())
}

// fileCloser wraps a slideReader and closes the underlying os.File on Close.
type fileCloser struct {
	slideReader
	f *os.File
}

func (fc *fileCloser) Close() error {
	return errors.Join(fc.slideReader.Close(), fc.f.Close())
}

// UnwrapReader exposes the inner reader so format-specific MetadataOf
// helpers can walk through wrapper chains.
func (fc *fileCloser) UnwrapReader() any { return fc.slideReader }

// ImageDecodedTile delegates to the wrapped reader's fast-path method
// if it implements decodedTiler; otherwise returns fastpath.ErrUnsupported
// so the dispatcher in imageDecodedTile falls through to the slow
// path. Without this delegation, the type assertion s.r.(decodedTiler)
// would fail on the wrapper even when the wrapped reader supports the
// fast path. Added in v0.27.
func (fc *fileCloser) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if dr, ok := fc.slideReader.(decodedTiler); ok {
		return dr.ImageDecodedTile(image, level, tx, ty, opts)
	}
	return nil, fastpath.ErrUnsupported
}

// mmapCloser wraps a slideReader and releases the mmap on Close.
type mmapCloser struct {
	slideReader
	m *tiff.MmapFile
}

func (mc *mmapCloser) Close() error {
	return errors.Join(mc.slideReader.Close(), mc.m.Close())
}

// UnwrapReader exposes the inner reader so format-specific MetadataOf
// helpers can walk through wrapper chains.
func (mc *mmapCloser) UnwrapReader() any { return mc.slideReader }

// ImageDecodedTile delegates to the wrapped reader's fast-path method
// if it implements decodedTiler; otherwise returns fastpath.ErrUnsupported
// so the dispatcher in imageDecodedTile falls through to the slow
// path. Without this delegation, the type assertion s.r.(decodedTiler)
// would fail on the wrapper even when the wrapped reader supports the
// fast path. Added in v0.27.
func (mc *mmapCloser) ImageDecodedTile(image, level, tx, ty int, opts decoder.DecodeOptions) (*decoder.Image, error) {
	if dr, ok := mc.slideReader.(decodedTiler); ok {
		return dr.ImageDecodedTile(image, level, tx, ty, opts)
	}
	return nil, fastpath.ErrUnsupported
}
