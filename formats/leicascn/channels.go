package leicascn

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// checkChannelScan refuses a multichannel (fluorescence) main scan whose
// channels can't be read as Gray8 planes (#42 step 3). The one sample at
// hand, Leica-Fluorescence-1, has one region and stores each (level,
// channel) as its own tiled JPEG directory of one 8-bit gray sample; other
// layouts are refused until a sample shows them:
//
//   - several regions: their gaps would need a gray fill tile, and how
//     regions of channels line up is unmeasured;
//   - a channel directory that isn't one 8-bit BlackIsZero sample in JPEG.
func checkChannelScan(mains []Image, composite []CompositeLevel, pages []*tiff.Page) error {
	if len(mains) > 1 {
		return fmt.Errorf("fluorescence channels in %d regions: channel planes across regions aren't supported until a sample needs them (#42): %w",
			len(mains), wsireader.ErrUnsupportedFormat)
	}
	for li, cl := range composite {
		for _, rl := range cl.Regions {
			for ch, ifd := range rl.IFDPerChannel {
				if ifd < 0 || ifd >= len(pages) {
					return fmt.Errorf("level %d channel %d: IFD %d out of range (%d pages)", li, ch, ifd, len(pages))
				}
				if err := checkChannelPage(pages[ifd]); err != nil {
					return fmt.Errorf("level %d channel %d (IFD %d): %v: %w", li, ch, ifd, err, wsireader.ErrUnsupportedFormat)
				}
			}
		}
	}
	return nil
}

// checkChannelPage refuses a channel directory that isn't what a Gray8
// plane decodes: one 8-bit sample with black as zero, in JPEG (which
// decodes to Gray8 only from a 1-component JPEG).
func checkChannelPage(p *tiff.Page) error {
	if c, _ := p.Compression(); c != 7 {
		return fmt.Errorf("compression %d: SCN channels are read from JPEG only so far (#42)", c)
	}
	if spp, ok := p.SamplesPerPixel(); ok && spp != 1 {
		return fmt.Errorf("%d samples per pixel, want 1", spp)
	}
	bps, ok := p.BitsPerSample()
	if !ok {
		bps = 1 // the TIFF default
	}
	if bps != 8 {
		return fmt.Errorf("%d bits per sample, want 8", bps)
	}
	ph, ok := p.Photometric()
	switch {
	case !ok:
		return errors.New("no PhotometricInterpretation, want 1 (BlackIsZero)")
	case ph != 1:
		return fmt.Errorf("PhotometricInterpretation %d, want 1 (BlackIsZero)", ph)
	}
	return nil
}

// channelsOf builds the n channel descriptions of a fluorescence main
// scan from its <channelSettings>: name, display color (the rgb
// attribute) and the filter settings as Properties. A channel the XML
// doesn't describe keeps an empty name and no color.
func channelsOf(infos []ChannelInfo, n int) []wsireader.Channel {
	out := make([]wsireader.Channel, n)
	for c := range out {
		ch := wsireader.Channel{Samples: 1, BitsStored: 8, Component: -1}
		for _, info := range infos {
			if info.Index != c {
				continue
			}
			ch.Name = info.Name
			if col, ok := parseRGB(info.RGB); ok {
				ch.Color = &col
			}
			ch.Properties = channelProperties(info)
			break
		}
		out[c] = ch
	}
	return out
}

// parseRGB parses an SCN channel color, "#rrggbb" in hex.
func parseRGB(s string) (wsireader.RGB, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[0] != '#' {
		return wsireader.RGB{}, false
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		return wsireader.RGB{}, false
	}
	return wsireader.RGB{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v)}, true
}

// channelProperties carries a channel's filter and acquisition settings,
// under "leica." keys, leaving out the ones the XML doesn't give. Nil when
// there are none. Exposure time and gain are the XML's values verbatim;
// no document gives the exposure's unit.
func channelProperties(info ChannelInfo) map[string]string {
	p := map[string]string{}
	set := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			p[k] = v
		}
	}
	set("leica.excitation_filter", info.ExcitationFilter)
	set("leica.dichromatic_mirror", info.DichromaticMirror)
	set("leica.suppression_filter", info.SuppressionFilter)
	if info.ExposureTimeMicros > 0 {
		p["leica.exposure_time"] = strconv.FormatInt(info.ExposureTimeMicros, 10)
	}
	if info.CCDGain > 0 {
		p["leica.ccd_gain"] = strconv.Itoa(info.CCDGain)
	}
	if len(p) == 0 {
		return nil
	}
	return p
}
