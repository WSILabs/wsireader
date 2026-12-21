// Package ndpi implements wsireader format support for Hamamatsu NDPI
// files. NDPI is a TIFF variant with vendor-private tags (FileFormat,
// Magnification, ZOffsetFromSlideCenter, etc.) and pyramid levels stored as
// horizontal strips — typically 8 pixels tall — that must be reshaped into
// square output tiles at the JPEG marker level.
//
// This package detects NDPI files via the FileFormat (65420) vendor tag AND
// the Make (271) tag, ports tifffile's _series_ndpi page classification via
// tag 65421 (Magnification, FLOAT), and exposes pyramid levels as
// wsireader.Level values. Stripped levels use pure-Go marker concatenation
// (internal/jpeg); one-frame levels and the label image require cgo
// (internal/jpegturbo).
package ndpi

import (
	"errors"
	"fmt"
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/jpeg"
	"github.com/wsilabs/wsireader/internal/tiff"
)

func init() {
	format.Register(wsireader.FormatNDPI, matchNDPI, openNDPI)
}

// tagMake is the standard TIFF Make tag (camera/scanner manufacturer).
const tagMake uint16 = 271

// matchNDPI returns nil iff r is an NDPI file. Per tifffile line 10608:
// NDPI requires BOTH FileFormat (65420) AND Make (271).
func matchNDPI(r io.ReaderAt, size int64) error {
	file, err := tiff.Open(r, size)
	if err != nil {
		return fmt.Errorf("ndpi: not a TIFF: %w", err)
	}
	pages := file.Pages()
	if len(pages) == 0 {
		return errors.New("ndpi: TIFF has no pages")
	}
	p := pages[0]
	if _, ok := p.ScalarU32(tagFileFormat); !ok {
		return errors.New("ndpi: missing FileFormat tag (65420)")
	}
	if _, ok := p.ASCII(tagMake); !ok {
		return errors.New("ndpi: missing Make tag (271)")
	}
	return nil
}

// openNDPI constructs a format.Reader from a raw reader. It re-parses
// the TIFF (matchNDPI already parsed it; header-only reads are cheap).
func openNDPI(r io.ReaderAt, size int64, cfg *format.Config) (format.Reader, error) {
	file, err := tiff.Open(r, size)
	if err != nil {
		return nil, fmt.Errorf("ndpi: %w", err)
	}
	return openFromTIFFFile(file, cfg)
}

// openFromTIFFFile is the shared construction path used by both openNDPI
// and Factory.Open.
func openFromTIFFFile(file *tiff.File, cfg *format.Config) (format.Reader, error) {
	pages := file.Pages()
	if len(pages) == 0 {
		return nil, fmt.Errorf("ndpi: file has no pages")
	}
	md, err := parseMetadata(pages[0])
	if err != nil {
		return nil, err
	}
	// Several level pages at one size are focal planes, which would
	// otherwise be read as extra levels (#94, until #12).
	if err := checkFocalPlanes(pages); err != nil {
		return nil, err
	}

	// Resolve the requested tile size and snap to native strip width.
	// Native strip dimensions are only discoverable by parsing the embedded
	// JPEG header (via readStripes), so we do a lightweight first pass to
	// find the smallest strip width across all pyramid-level pages.
	reqSize := wsireader.Size{W: 512, H: 512}
	if cfg.HasTileSize {
		if cfg.TileSize.W != cfg.TileSize.H {
			return nil, fmt.Errorf("ndpi: tile size must be square, got %v", cfg.TileSize)
		}
		reqSize = cfg.TileSize
	}

	// Pre-read each pyramid-level page's StripInfo so we can (a) compute the
	// smallest-strip-width needed for AdjustTileSize and (b) reuse the
	// parsed header when constructing the level.
	stripInfos := make(map[*tiff.Page]*StripInfo, len(pages))
	smallestStrip := 0
	for _, p := range pages {
		if classifyPage(p) != pageLevel {
			continue
		}
		si, err := readStripes(p, file.ReaderAt(), file.Size())
		if err != nil {
			return nil, fmt.Errorf("ndpi: read strips for page: %w", err)
		}
		if si == nil {
			continue // non-stripped level (one-frame); doesn't constrain tile size
		}
		stripInfos[p] = si
		if smallestStrip == 0 || si.StripW < smallestStrip {
			smallestStrip = si.StripW
		}
	}
	adjusted := AdjustTileSize(reqSize.W, smallestStrip)

	var levelImpls []ndpiLevel
	var associated []wsireader.AssociatedImage
	coefs := newCoefFrameCache(coefCacheBytes)
	var overview *overviewImage
	var dirSpecs []ndpiDirSpec
	levelIdx := 0
	for _, p := range pages {
		pt := classifyPage(p)
		switch pt {
		case pageLevel:
			// Stripped vs one-frame: NDPI tag 65426 (McuStarts) is the
			// authoritative discriminator — present iff the level stores
			// per-strip RSTn offsets inside the page's single JPEG.
			if si := stripInfos[p]; si != nil {
				lvl, err := newStrippedImage(levelIdx, p, adjusted, si, file.ReaderAt(), file.Size())
				if err != nil {
					return nil, fmt.Errorf("ndpi: level %d: %w", levelIdx, err)
				}
				lvl.coefs = coefs
				levelImpls = append(levelImpls, lvl)
			} else {
				lvl, err := newOneFrameImage(levelIdx, p, adjusted, file.ReaderAt(), file.Size())
				if err != nil {
					return nil, fmt.Errorf("ndpi: level %d: %w", levelIdx, err)
				}
				levelImpls = append(levelImpls, lvl)
			}
			dirSpecs = append(dirSpecs, ndpiDirSpec{page: p, typ: wsireader.DirLevel, level: levelIdx})
			levelIdx++
		case pageMacro:
			ov, err := newOverviewImage(p, file.ReaderAt(), file.Size())
			if err != nil {
				return nil, fmt.Errorf("ndpi: overview: %w", err)
			}
			overview = ov
			associated = append(associated, ov)
			// overview.Type() == "overview"
			dirSpecs = append(dirSpecs, ndpiDirSpec{page: p, typ: wsireader.DirAssociated, assoc: ov.Type()})
		case pageMap:
			// L6 / R13 (v0.4): surface Map pages as AssociatedImage with
			// Type() == "map". Deliberate Go-side extension — Python
			// opentile 0.20.0 does not expose Map pages. See
			// formats/ndpi/mappage.go for the rationale.
			mp, err := newMapPage(p, file.ReaderAt(), file.Size())
			if err != nil {
				return nil, fmt.Errorf("ndpi: map page: %w", err)
			}
			associated = append(associated, mp)
			// mp.Type() == "map"; surfaced via Associated() → DirAssociated
			dirSpecs = append(dirSpecs, ndpiDirSpec{page: p, typ: wsireader.DirAssociated, assoc: mp.Type()})
		case pageUnknown:
			// Skip pages with no magnification tag; they're malformed or not
			// part of the standard NDPI layout. Surface as DirOther so every
			// physical IFD is represented in TIFFDirectories().
			dirSpecs = append(dirSpecs, ndpiDirSpec{page: p, typ: wsireader.DirOther})
		}
	}
	if overview != nil && cfg.NDPISynthesizedLabel {
		// Default label crop: 0 → 30% of macro width. Derive MCU pixel size
		// from the overview's actual JPEG SOF0 sampling factors rather than
		// hardcoding 16x16 (correct for the Hamamatsu YCbCr 4:2:0 default,
		// but wrong for 4:2:2 or 4:4:4 inputs).
		ovBytes, err := overview.Bytes()
		if err != nil {
			return nil, fmt.Errorf("ndpi: read overview for MCU detection: %w", err)
		}
		mcuW, _, err := jpeg.MCUSizeOf(ovBytes)
		if err != nil {
			return nil, fmt.Errorf("ndpi: derive overview MCU: %w", err)
		}
		// mcuH is no longer needed after the L17 fix — newLabelImage now
		// uses the full image height, not an MCU-floored height. See
		// formats/ndpi/associated.go::newLabelImage for the rule.
		associated = append(associated, newLabelImage(overview, 0.3, mcuW))
		// label is synthesized from the overview page (no separate IFD);
		// it is NOT added to dirSpecs.
	}
	images := []wsireader.Pyramid{{
		Name:   "",
		Index:  0,
		Planes: []wsireader.Plane{{Levels: levelToValueSlice(levelImpls)}},
	}}
	return &tiler{md: md, images: images, levelImpls: levelImpls, associated: associated, dirSpecs: dirSpecs, file: file, coefs: coefs}, nil
}
