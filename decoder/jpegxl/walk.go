//go:build cgo && !nocgo && !nojxl

package jpegxl

import (
	"errors"
	"fmt"
	"math"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// maxFrameAreaRatio is how many times the image's area, in image pixels, a
// frame may cover (#161). libjxl limits a frame's MA trees, and the patches
// and context maps it reads, by the frame's own pixels, and allocates them
// outside its memory manager; a frame no larger than this ties them to the
// image size the caller accepts. Crafted trees at libjxl's limit on frames
// of 4 times the image's area took 21 to 23 bytes per image pixel and
// channel outside the budget (63 MiB at 1024 x 1024; FuzzJXLWalk allows 48
// for libjxl's per-channel copy of the tree, which those files didn't reach).
// Measured on every local JPEG XL file and tile (5,377 frames) and libjxl
// 0.13's output in testdata/frames, the largest frame was 2.5 times its
// image: a layer placed past the canvas. One patch atlas was wider than
// its image, so the rule is on the area, not each side.
const maxFrameAreaRatio = 4

// minReorderVersion is the oldest libjxl that joins a container's jxlp
// boxes by their counters, 0.12.0 (JxlDecoderVersion's encoding). Older
// versions read them in file order, whatever the counters say (decode.cc's
// kPartialCodestream stage in 0.11.2).
const minReorderVersion = 12000

// checkHeaders reads src's headers, every frame's included
// (codestream.ReadJXLHeaderCheckICC), and refuses, before libjxl runs:
//   - more extra channels than maxExtraChannels, as wsi_jxl_decode refuses
//     them at the basic info, before libjxl reads anything else
//     (ErrUnsupportedPixelFormat);
//   - an embedded ICC profile whose encoded size is more than the decode
//     budget, before the walk reads its stream: libjxl stores the stream
//     through its memory manager, so it couldn't decode, and the stream may
//     declare up to 2^28 symbols (ErrMemoryLimit);
//   - what libjxl would allocate outside its memory budget (#161): a frame
//     that draws splines, and a frame, of any type and the preview
//     included, of more than maxFrameAreaRatio times the image's area
//     (ErrMemoryLimit);
//   - headers the walk can't read (ErrCorruptInput): libjxl reads the same
//     headers, and would refuse them too.
//
// A file that passes all of them is still refused when its jxlp boxes join
// out of file order and the linked libjxl is older than minReorderVersion
// (ErrCodecUnavailable): that libjxl reads the boxes in file order, a
// different codestream from the one the walk checked.
func checkHeaders(src []byte) error {
	h, err := codestream.ReadJXLHeaderCheckICC(src, func(image codestream.JXLHeader, encSize uint64) error {
		if err := checkExtraChannels(image.ExtraChannels); err != nil {
			return err
		}
		if limit := decodeBudget(len(src), image.XSize, image.YSize, image.ExtraChannels); encSize > limit {
			return fmt.Errorf("decoder/jpegxl: the embedded ICC profile is %d bytes encoded, more than the %d MiB libjxl may use for this %d×%d image: %w",
				encSize, limit>>20, image.XSize, image.YSize, decoder.ErrMemoryLimit)
		}
		return nil
	})
	if errors.Is(err, decoder.ErrMemoryLimit) || errors.Is(err, decoder.ErrUnsupportedPixelFormat) {
		return err // the ICC check's
	}
	if h.XSize != 0 { // the image header was read
		if err := checkExtraChannels(h.ExtraChannels); err != nil {
			return err
		}
	}
	if err != nil {
		return fmt.Errorf("decoder/jpegxl: headers: %v: %w", err, decoder.ErrCorruptInput)
	}
	if h.FrameFlags&codestream.JXLFlagSplines != 0 {
		return fmt.Errorf("decoder/jpegxl: frame %d, %s, draws splines, which libjxl allocates outside its memory budget (#161): %w",
			h.SplinesFrameIndex, frameName(h.SplinesFrame), decoder.ErrMemoryLimit)
	}
	// The image is at most 2^61 pixels; the first test keeps the product
	// from overflowing all the same.
	image := h.XSize * h.YSize
	if f := h.LargestFrame; image <= math.MaxUint64/maxFrameAreaRatio && h.LargestFrameArea > maxFrameAreaRatio*image {
		return fmt.Errorf("decoder/jpegxl: frame %d, %s, is %d×%d, more than %d times the area of the %d×%d image; libjxl sizes some of what it allocates outside its memory budget by a frame's area (#161): %w",
			h.LargestFrameIndex, frameName(f), f.XSize, f.YSize, maxFrameAreaRatio, h.XSize, h.YSize, decoder.ErrMemoryLimit)
	}
	if v := linkedVersion(); v < minReorderVersion && codestream.JXLOutOfOrder(src) {
		return fmt.Errorf("decoder/jpegxl: the container's jxlp boxes come out of order, which libjxl 0.12 and later reorder; this build links libjxl %s, which reads them in file order: %w",
			versionString(v), decoder.ErrCodecUnavailable)
	}
	return nil
}

// checkExtraChannels refuses more than maxExtraChannels extra channels.
func checkExtraChannels(n int) error {
	if n > maxExtraChannels {
		return extraChannelsError(n)
	}
	return nil
}

// extraChannelsError is the error for a codestream declaring n extra
// channels, more than maxExtraChannels.
func extraChannelsError(n int) error {
	return fmt.Errorf("decoder/jpegxl: the codestream declares %d extra channels, more than JPEG XL Level 5's %d: %w",
		n, maxExtraChannels, decoder.ErrUnsupportedPixelFormat)
}

// frameName names a frame's kind in an error.
func frameName(f codestream.JXLFrame) string {
	switch {
	case f.Preview:
		return "the preview"
	case f.Type == codestream.JXLFrameLF:
		return fmt.Sprintf("an LF frame of level %d", f.LFLevel)
	case f.Type == codestream.JXLFrameReferenceOnly:
		return "a reference-only frame"
	case f.Type == codestream.JXLFrameSkipProgressive:
		return "a skip-progressive frame"
	}
	return "a regular frame"
}
