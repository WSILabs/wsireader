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
// picks the source level by the level factors the mapping uses
// (scaledLevel), reads at that level, then resamples to the target.
//
// src is at L0 (full-resolution) coordinates. out dimensions are the
// desired final pixel size — any value, regardless of level resolutions.
//
// Use WithResampleKernel to choose the resample quality. Default:
// resample.Lanczos. Use WithFormat as with DecodedTile. WithScale is ignored:
// the output size is fixed by out, and the codec-domain scale is chosen
// automatically from the residual downsample (the strip fast path below).
//
// Out-of-bounds: the parts of the L0 rectangle outside the slide read as
// the plane's background (white on an RGB plane, 0 on a single-sample
// plane), and only output pixels that read the slide are resampled.
// Only the slide's pixels are read and held, however far past the slide
// the rectangle reaches. Returns ErrRegionEmpty if the L0 rectangle has no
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
	native := s.planeFormat(image)
	cfg := newDecodeConfig(opts, native)

	// The source level, by the factors the mapping uses (#211); never
	// below level 0.
	l0Rect := imagelib.Rect(l0x, l0y, l0x+l0w, l0y+l0h)
	outSize := imagelib.Pt(outW, outH)
	if err := checkKernel(cfg.kernel); err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled: %w", err) // a copy below resamples nothing
	}
	ss, err := s.scaledLevel(image, l0Rect, outSize)
	if err != nil {
		return nil, err
	}
	l0, lvl := ss.l0, ss.level
	if l0Rect.Intersect(imagelib.Rect(0, 0, l0.Size.W, l0.Size.H)).Empty() {
		return nil, ErrRegionEmpty // on either path below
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
	if decoder.CanConvert(native, cfg.format) &&
		scaleCapable(lvl.Compression) && autoIDCTScale(ss, l0Rect, outSize) > 1 {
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
	ax, baseX, errX := regionAxis(l0x, l0x+l0w, l0.Size.W, lvl.Size.W, ss.fx, 1, outW)
	ay, baseY, errY := regionAxis(l0y, l0y+l0h, l0.Size.H, lvl.Size.H, ss.fy, 1, outH)
	if err := errors.Join(errX, errY); err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled: %w", err)
	}
	if ax.Offset == 0 && ay.Offset == 0 && ax.SrcLen == outW && ay.SrcLen == outH && ax.Scale == 1 && ay.Scale == 1 {
		// The region is whole level pixels at scale 1: a copy.
		return s.imageReadRegion(image, lvl.Index, Region{Origin: Point{X: baseX, Y: baseY}, Size: out}, opts...)
	}

	// Only the output pixels that read the level are resampled: the others
	// read only background beyond it, and stay background (reaching).
	k := cfg.kernel
	x0, x1, err := reaching(ax, k, 0, outW, -baseX, lvl.Size.W-baseX)
	if err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	y0, y1, err := reaching(ay, k, 0, outH, -baseY, lvl.Size.H-baseY)
	if err != nil {
		return nil, fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	dstImg := decoder.NewImageFormat(outW, outH, cfg.format)
	if x0 != 0 || x1 != outW || y0 != 0 || y1 != outH {
		fillBackground(dstImg, native)
	}
	if x0 < x1 && y0 < y1 {
		live := imagelib.Rect(x0, y0, x1, y1)
		part := resample.Part{X: ax, Y: ay, Background: backgroundPixel(native, cfg.format)}
		if err := s.resampleLevelPart(image, lvl, dstImg, k, part, baseX, baseY, live, opts); err != nil {
			return nil, err
		}
	}
	return dstImg, nil
}

// resampleLevelPart resamples the output pixels live of dst from a level:
// it reads the level pixels they need (Axis.Needs), from the mapping's
// source index 0 at level pixel (baseX, baseY), and resamples them in
// place with part's mapping. Only the pixels on the level are read; part's
// Background stands for the rest (#211).
func (s *Slide) resampleLevelPart(image int, level Level, dst *decoder.Image, k resample.Kernel, part resample.Part, baseX, baseY int, live imagelib.Rectangle, opts []DecodeOption) error {
	xlo, xhi, err := part.X.Needs(k, live.Min.X, live.Max.X)
	if err != nil {
		return fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	ylo, yhi, err := part.Y.Needs(k, live.Min.Y, live.Max.Y)
	if err != nil {
		return fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	// live's outputs each read the level (reaching), so on is never empty.
	on := imagelib.Rect(baseX+xlo, baseY+ylo, baseX+xhi, baseY+yhi).Intersect(imagelib.Rect(0, 0, level.Size.W, level.Size.H))
	src, err := s.imageReadRegion(image, level.Index, Region{Origin: Point{X: on.Min.X, Y: on.Min.Y}, Size: Size{W: on.Dx(), H: on.Dy()}}, opts...)
	if err != nil {
		return err
	}
	part.SrcX, part.SrcY = on.Min.X-baseX, on.Min.Y-baseY
	part.DstX, part.DstY = live.Min.X, live.Min.Y
	if err := resample.PartInto(src, subImage(dst, live.Min.X, live.Min.Y, live.Dx(), live.Dy()), k, part); err != nil {
		return fmt.Errorf("wsireader: ReadRegionScaled resample: %w", err)
	}
	return nil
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
