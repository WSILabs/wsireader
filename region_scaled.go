package wsireader

import (
	"errors"
	"fmt"
	imagelib "image"
	"io"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// imageReadRegionScaled is the logic-bearing scaled-region read, backing
// (*Plane).ReadRegionScaled; image is the plane's internal image id. It
// picks the best source level via imageBestLevelForDownsample, reads at
// that level, then resamples to the target.
//
// src is at L0 (full-resolution) coordinates. out dimensions are the
// desired final pixel size — any value, regardless of level resolutions.
//
// Use WithResampleKernel to choose the resample quality. Default:
// resample.Lanczos. Use WithFormat as with DecodedTile. WithScale is ignored:
// the output size is fixed by out, and the codec-domain scale is chosen
// automatically from the residual downsample (the strip fast path below).
//
// Out-of-bounds: the L0 rectangle is auto-clipped against the slide
// dimensions before level selection. Out-of-bounds output pixels read as
// the plane's background (white on an RGB plane, 0 on a single-sample
// plane). Returns ErrRegionEmpty if the L0 rectangle has no in-bounds
// pixels.
func (s *Slide) imageReadRegionScaled(image int, src Region, out Size, opts ...DecodeOption) (*decoder.Image, error) {
	l0x, l0y, l0w, l0h := src.Origin.X, src.Origin.Y, src.Size.W, src.Size.H
	outW, outH := out.W, out.H
	if l0w <= 0 || l0h <= 0 {
		return nil, ErrRegionEmpty
	}
	if outW <= 0 || outH <= 0 {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled: out dims must be positive")
	}
	// Ignore any caller WithScale (see above): pin scale 1 on a copy of opts
	// (full-slice cap so the caller's backing array is never mutated). A
	// forwarded scale used to skip the strip fast path and decode tiles at a
	// reduced size that the compositor placed at full-resolution origins (opentile-go#146).
	opts = append(opts[:len(opts):len(opts)], WithScale(1))
	native := s.planeFormat(image)
	cfg := newDecodeConfig(opts, native)

	downsampleX := float64(l0w) / float64(outW)
	downsampleY := float64(l0h) / float64(outH)
	downsample := downsampleX
	if downsampleY > downsample {
		downsample = downsampleY
	}
	if downsample < 1.0 {
		downsample = 1.0 // never upsample below L0
	}

	level := s.imageBestLevelForDownsample(image, downsample)
	lvl, err := s.r.Level(image, level)
	if err != nil {
		return nil, err
	}

	// Fast path: route through the codec-scaling strip machinery when it
	// applies — an output format the plane's native format widens to, and
	// the source level's codec can downscale in the codec domain with a
	// residual > 1. This decodes part of the residual in the codec (faster +
	// anti-aliased) instead of full-decode + spatial resample. The strips
	// are in the native format; a wider output is that widened, as every
	// decoder's RGBA is RGB plus opaque alpha. (RGBA used to fall through: a
	// 64-px RGBA thumbnail of CMU-2 took ~300 ms vs 11 ms, #53.) Other
	// cases fall through.
	l0Rect := imagelib.Rect(l0x, l0y, l0x+l0w, l0y+l0h)
	outSize := imagelib.Pt(outW, outH)
	if decoder.CanConvert(native, cfg.format) &&
		scaleCapable(lvl.Compression) && autoIDCTScale(lvl, l0Rect, outSize) > 1 {
		sc := newStripConfig([]StripOption{WithStripKernel(cfg.kernel)})
		it := newStripIterator(s, image, l0Rect, outSize, outH, sc)
		defer it.Close()
		strip, err := it.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, ErrRegionEmpty
			}
			return nil, err
		}
		return convertTo(strip, cfg.format)
	}

	// Read the level pixels the region covers and resample them with the
	// region's mapping (#211), as the strip path above does: the origin
	// and size are fractional at a reduced level, and truncating them
	// shifted and stretched the output.
	lds := lvl.Downsample
	if lds <= 0 {
		lds = 1
	}
	var l0Size Size
	if l0, err := s.r.Level(image, 0); err == nil {
		l0Size = l0.Size
	}
	ax, baseX := regionAxis(l0x, l0x+l0w, l0Size.W, lvl.Size.W, 1, outW, lds)
	ay, baseY := regionAxis(l0y, l0y+l0h, l0Size.H, lvl.Size.H, 1, outH, lds)

	intermediate, err := s.imageReadRegion(image, level, Region{Origin: Point{X: baseX, Y: baseY}, Size: Size{W: ax.SrcLen, H: ay.SrcLen}}, opts...)
	if err != nil {
		return nil, err
	}

	if ax.Offset == 0 && ay.Offset == 0 && ax.SrcLen == outW && ay.SrcLen == outH && ax.Scale == 1 && ay.Scale == 1 {
		return intermediate, nil // no resample needed; exact-match
	}

	dstImg := decoder.NewImageFormat(outW, outH, cfg.format)
	if err := resample.PartInto(intermediate, dstImg, cfg.kernel, resample.Part{X: ax, Y: ay}); err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	return dstImg, nil
}

// imageReadRegionScaledInto is the logic-bearing scaled-region-into-dst
// read, backing (*Plane).ReadRegionScaledInto. dst.Width / dst.Height
// define the output dimensions.
func (s *Slide) imageReadRegionScaledInto(image int, src Region, dst *decoder.Image, opts ...DecodeOption) error {
	if dst == nil {
		return fmt.Errorf("wsireader: ReadRegionScaledInto: dst is nil")
	}
	if dst.Width <= 0 || dst.Height <= 0 {
		return fmt.Errorf("wsireader: ReadRegionScaledInto: dst dims must be positive")
	}
	out, err := s.imageReadRegionScaled(image, src, Size{W: dst.Width, H: dst.Height}, opts...)
	if err != nil {
		return err
	}
	if dst.Width != out.Width || dst.Height != out.Height {
		return fmt.Errorf("wsireader: ReadRegionScaledInto: dst dims (%dx%d) != computed output dims (%dx%d)",
			dst.Width, dst.Height, out.Width, out.Height)
	}
	if dst.Format != out.Format {
		return fmt.Errorf("wsireader: ReadRegionScaledInto: dst format %v != opts format %v", dst.Format, out.Format)
	}
	// Row by row at each image's stride: dst may be a view into a larger
	// buffer.
	if err := decoder.ConvertInto(out, dst); err != nil {
		return fmt.Errorf("wsireader: ReadRegionScaledInto: %w", err)
	}
	return nil
}
