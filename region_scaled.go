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
// (*Pyramid).ReadRegionScaled. It picks the best source pyramid level via
// imageBestLevelForDownsample, reads at that level, then resamples to the
// target.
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
// dimensions before level selection. Out-of-bounds output pixels are
// white-filled. Returns ErrRegionEmpty if the L0 rectangle has no
// in-bounds pixels.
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
	cfg := newDecodeConfig(opts)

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
	// applies — RGB or RGBA output and the source level's codec can
	// downscale in the codec domain with a residual > 1. This decodes part of
	// the residual in the codec (faster + anti-aliased) instead of
	// full-decode + spatial resample. The strips are RGB; RGBA output is
	// that plus opaque alpha, as every decoder's RGBA is. (RGBA used to fall
	// through: a 64-px RGBA thumbnail of CMU-2 took ~300 ms vs 11 ms, #53.)
	// Other cases fall through.
	l0Rect := imagelib.Rect(l0x, l0y, l0x+l0w, l0y+l0h)
	outSize := imagelib.Pt(outW, outH)
	if (cfg.format == decoder.PixelFormatRGB || cfg.format == decoder.PixelFormatRGBA) &&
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
		if cfg.format == decoder.PixelFormatRGBA {
			return rgbToRGBA(strip), nil
		}
		return strip, nil
	}

	// Translate L0 rect to level rect via the chosen level's Downsample.
	lds := lvl.Downsample
	if lds <= 0 {
		lds = 1
	}
	levelX := int(float64(l0x) / lds)
	levelY := int(float64(l0y) / lds)
	levelW := int(float64(l0w) / lds)
	levelH := int(float64(l0h) / lds)
	if levelW <= 0 {
		levelW = 1
	}
	if levelH <= 0 {
		levelH = 1
	}

	intermediate, err := s.imageReadRegion(image, level, Region{Origin: Point{X: levelX, Y: levelY}, Size: Size{W: levelW, H: levelH}}, opts...)
	if err != nil {
		return nil, err
	}

	if intermediate.Width == outW && intermediate.Height == outH {
		return intermediate, nil // no resample needed; exact-match
	}

	dstImg := decoder.NewImageFormat(outW, outH, cfg.format)
	if err := resample.ImageInto(intermediate, dstImg, cfg.kernel); err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	return dstImg, nil
}

// imageReadRegionScaledInto is the logic-bearing scaled-region-into-dst
// read, backing (*Pyramid).ReadRegionScaledInto. dst.Width / dst.Height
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
	copy(dst.Pix, out.Pix)
	return nil
}

// rgbToRGBA returns an RGB image as RGBA with opaque alpha.
func rgbToRGBA(src *decoder.Image) *decoder.Image {
	dst := decoder.NewImageFormat(src.Width, src.Height, decoder.PixelFormatRGBA)
	for y := 0; y < src.Height; y++ {
		s := src.Pix[y*src.Stride : y*src.Stride+3*src.Width]
		d := dst.Pix[y*dst.Stride : y*dst.Stride+4*src.Width]
		for i, j := 0, 0; i < len(s); i, j = i+3, j+4 {
			d[j], d[j+1], d[j+2], d[j+3] = s[i], s[i+1], s[i+2], 0xff
		}
	}
	return dst
}
