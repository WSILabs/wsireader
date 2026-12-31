package wsireader

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

// ChannelDisplay is how one channel shows in a composite
// (Pyramid.RenderComposite): its samples mapped linearly through a display
// window onto a color. Pyramid.DisplayDefaults gives a starting set, one
// per channel.
type ChannelDisplay struct {
	// Channel is the channel shown: an index into the pyramid's Channels.
	Channel int

	// Color is the color of a sample at or above End. A sample at or
	// below Start shows black, and one in between shows Color scaled
	// linearly (see RenderComposite for the exact math).
	Color RGB

	// Start and End are the display window, in stored sample units
	// (0–255 for 8-bit samples, 0–65,535 for 16-bit).
	Start, End float64

	// Min and Max are the data range: the bounds a window slider spans.
	// DisplayDefaults gives the sample type's range for 8-bit samples (0
	// and 255) and the coarsest level's actual minimum and maximum for
	// 16-bit. RenderComposite doesn't use them.
	Min, Max float64

	// Visible includes the channel in the composite.
	Visible bool
}

// Combine is how RenderComposite combines the colors of the visible
// channels.
type Combine int

const (
	// CombineAdd adds the channels' colors per component, saturating at
	// 255: OMERO's rendering.
	CombineAdd Combine = iota

	// CombineMax takes the largest of the channels' colors per component:
	// "lighten", large_image's default.
	CombineMax
)

// String returns "add" or "max", or "Combine(n)" for an unknown value.
func (c Combine) String() string {
	switch c {
	case CombineAdd:
		return "add"
	case CombineMax:
		return "max"
	}
	return fmt.Sprintf("Combine(%d)", int(c))
}

// maxParallelPlanes bounds the plane reads a composite or DisplayDefaults
// runs at once: the decoder pools hold min(NumCPU, 8) handles per codec,
// so more readers would only queue, while each holds its own buffers.
const maxParallelPlanes = 8

// RenderComposite renders the channels of focal plane z as one RGB8 image
// of size out: the L0 rectangle src of every visible entry of d, each
// tinted by its color through its display window, combined by mode.
//
// Each visible entry's plane (Channel, z) is read with
// Plane.ReadRegionScaled(src, out) in its native format and the default
// (Lanczos) kernel, so out-of-image pixels are 0, a src wholly outside the
// image included (where ReadRegionScaled returns ErrRegionEmpty); reads
// of different channels run concurrently, and an entry that repeats a
// channel reuses its read. Then, for each output pixel and each color component k (R, G,
// B), in float64:
//
//	acc[k] = 0
//	for each visible entry e of d, in d's order:
//	    x = the entry's plane's value at the pixel (Gray8 or Gray16)
//	    v = clamp((x − e.Start) / (e.End − e.Start), 0, 1)
//	        (when e.End ≤ e.Start: v = 1 if x ≥ e.End, else 0)
//	    c = v × e.Color[k]
//	    CombineAdd: acc[k] = acc[k] + c
//	    CombineMax: acc[k] = max(acc[k], c)
//	output[k] = uint8(min(255, floor(acc[k] + 0.5)))
//
// Invisible entries are skipped, and an empty or all-invisible d renders
// black. An entry may repeat a channel (with CombineAdd its colors add).
// The result doesn't depend on the order the reads finish in. The
// window is linear (no gamma), and Min and Max are not used. The slide's
// ICC profile doesn't apply: a channel's samples are signal, not colors.
//
// Errors: z outside the pyramid's focal planes, an entry (visible or not)
// whose Channel is outside the pyramid's channels, or a visible entry
// whose channel has no plane at z wraps ErrPlaneOutOfRange; a visible
// entry whose plane isn't 1-sample (Gray8 or Gray16) wraps
// decoder.ErrUnsupportedPixelFormat; an unknown mode, a non-positive out,
// or a visible entry whose Start or End isn't finite fails; an empty src
// returns ErrRegionEmpty; an out more than 64 times src on an axis wraps
// decoder.ErrUnsupportedScale, as with ReadRegionScaled; a failed channel
// read fails the render, naming the channel.
func (pyr *Pyramid) RenderComposite(z int, src Region, out Size, d []ChannelDisplay, mode Combine) (*decoder.Image, error) {
	return pyr.renderComposite(z, src, out, d, mode, resample.Lanczos)
}

// CheckComposite runs every check RenderComposite makes before it reads any
// pixels, with the same errors in the same order, so a caller (the C API's
// size query) can refuse a render exactly where RenderComposite would
// without rendering: z in range, a known mode, a non-empty src and positive
// out, every entry's Channel in range, and every visible entry's window
// finite and its plane Gray8 or Gray16.
func (pyr *Pyramid) CheckComposite(z int, src Region, out Size, d []ChannelDisplay, mode Combine) error {
	if err := pyr.checkFocalPlane(z); err != nil {
		return err
	}
	if mode != CombineAdd && mode != CombineMax {
		return fmt.Errorf("wsireader: RenderComposite: unknown combine mode %d", int(mode))
	}
	// The same checks, in the same order, as ReadRegionScaled, so an
	// empty d fails where a channel read would.
	if src.Size.W <= 0 || src.Size.H <= 0 {
		return ErrRegionEmpty
	}
	if out.W <= 0 || out.H <= 0 {
		return fmt.Errorf("wsireader: RenderComposite: out dims must be positive")
	}
	for i, e := range d {
		if e.Channel < 0 || e.Channel >= len(pyr.Channels) {
			return fmt.Errorf("%w: RenderComposite: entry %d: channel %d (pyramid %d has %d channels)",
				ErrPlaneOutOfRange, i, e.Channel, pyr.Index, len(pyr.Channels))
		}
		if !e.Visible {
			continue
		}
		if !isFinite(e.Start) || !isFinite(e.End) {
			return fmt.Errorf("wsireader: RenderComposite: entry %d: window [%v, %v] isn't finite", i, e.Start, e.End)
		}
		if _, err := pyr.compositePlane(e.Channel, z); err != nil {
			return err
		}
	}
	return nil
}

// renderComposite is RenderComposite with the channels resampled by
// kernel (RenderThumbnail passes its caller's WithResampleKernel).
func (pyr *Pyramid) renderComposite(z int, src Region, out Size, d []ChannelDisplay, mode Combine, kernel resample.Kernel) (*decoder.Image, error) {
	if err := pyr.CheckComposite(z, src, out, d, mode); err != nil {
		return nil, err
	}

	// slot[i] is the read entry i uses, -1 for an invisible entry; a
	// channel listed twice is read once.
	slot := make([]int, len(d))
	var planes []*Plane
	read := make(map[int]int)
	for i, e := range d {
		slot[i] = -1
		if !e.Visible {
			continue
		}
		if j, ok := read[e.Channel]; ok {
			slot[i] = j
			continue
		}
		pl, err := pyr.compositePlane(e.Channel, z) // checked by CheckComposite
		if err != nil {
			return nil, err
		}
		read[e.Channel] = len(planes)
		slot[i] = len(planes)
		planes = append(planes, pl)
	}

	imgs := make([]*decoder.Image, len(planes))
	errs := make([]error, len(planes))
	parallelFor(len(planes), func(j int) {
		imgs[j], errs[j] = planes[j].ReadRegionScaled(src, out, WithResampleKernel(kernel))
		if errors.Is(errs[j], ErrRegionEmpty) {
			// src is wholly outside the image (an empty src failed above): its
			// pixels are 0, as out-of-image pixels are in any render (#211).
			imgs[j], errs[j] = decoder.NewImageFormat(out.W, out.H, planes[j].Format()), nil
		}
	})
	// Report the failing channel that comes first in d, not the first to
	// fail, so the error doesn't depend on scheduling.
	for j, err := range errs {
		if f := planes[j].Format(); err == nil && (imgs[j].Format != f || imgs[j].Width != out.W || imgs[j].Height != out.H) {
			err = fmt.Errorf("wsireader: read returned %v %dx%d, want %v %dx%d",
				imgs[j].Format, imgs[j].Width, imgs[j].Height, f, out.W, out.H)
		}
		if err != nil {
			return nil, fmt.Errorf("wsireader: RenderComposite: channel %d: %w", planes[j].C, err)
		}
	}

	// An 8-bit channel maps its samples through a table; a 16-bit one
	// computes each pixel's value with the same operations.
	type layer struct {
		img *decoder.Image
		lut *displayLUT // Gray8
		win window16    // Gray16
	}
	var layers []layer
	for i, e := range d {
		if j := slot[i]; j >= 0 {
			l := layer{img: imgs[j]}
			if imgs[j].Format == decoder.Gray16 {
				l.win = newWindow16(e)
			} else {
				l.lut = newDisplayLUT(e)
			}
			layers = append(layers, l)
		}
	}

	dst := decoder.NewImageFormat(out.W, out.H, decoder.RGB8)
	// One row of accumulators at a time: per pixel, the entries still
	// combine in d's order, as the math states.
	acc := make([]float64, 3*out.W)
	for y := 0; y < out.H; y++ {
		clear(acc)
		for _, l := range layers {
			if l.lut == nil {
				l.win.combine(acc, l.img.Pix[y*l.img.Stride:y*l.img.Stride+2*out.W], mode)
				continue
			}
			row := l.img.Pix[y*l.img.Stride : y*l.img.Stride+out.W]
			if mode == CombineAdd {
				for x, s := range row {
					c, a := &l.lut[s], acc[3*x:3*x+3]
					a[0] += c[0]
					a[1] += c[1]
					a[2] += c[2]
				}
			} else {
				for x, s := range row {
					c, a := &l.lut[s], acc[3*x:3*x+3]
					a[0] = max(a[0], c[0])
					a[1] = max(a[1], c[1])
					a[2] = max(a[2], c[2])
				}
			}
		}
		px := dst.Pix[y*dst.Stride : y*dst.Stride+3*out.W]
		for k, a := range acc {
			px[k] = toDisplayByte(a)
		}
	}
	return dst, nil
}

// checkFocalPlane fails with ErrPlaneOutOfRange when z isn't one of the
// pyramid's focal planes.
func (pyr *Pyramid) checkFocalPlane(z int) error {
	if z < 0 || z >= len(pyr.FocalPlanes) {
		return fmt.Errorf("%w: pyramid %d has no focal plane %d (it has %d)",
			ErrPlaneOutOfRange, pyr.Index, z, len(pyr.FocalPlanes))
	}
	return nil
}

// compositePlane is the plane of channel c at z that a composite or
// DisplayDefaults reads: it must be Gray8 or Gray16, and come from a
// Slide, since its reads run on other goroutines where the nil-slide panic
// couldn't be recovered.
func (pyr *Pyramid) compositePlane(c, z int) (*Plane, error) {
	pl, err := pyr.Plane(c, z)
	if err != nil {
		return nil, err
	}
	if f := pl.Format(); f != decoder.Gray8 && f != decoder.Gray16 {
		return nil, fmt.Errorf("wsireader: channel %d is %v: %w (channels must be Gray8 or Gray16)",
			c, f, decoder.ErrUnsupportedPixelFormat)
	}
	if pl.slide == nil {
		return nil, fmt.Errorf("wsireader: pyramid %d didn't come from a Slide", pyr.Index)
	}
	return pl, nil
}

// displayLUT holds an entry's color contribution c = v × Color[k] for
// every 8-bit sample x: the same float64 operations the math states, done
// once per value instead of once per pixel.
type displayLUT [256][3]float64

func newDisplayLUT(e ChannelDisplay) *displayLUT {
	var t displayLUT
	col := [3]float64{float64(e.Color.R), float64(e.Color.G), float64(e.Color.B)}
	for x := range t {
		v := windowValue(float64(x), e.Start, e.End)
		for k := range col {
			t[x][k] = v * col[k]
		}
	}
	return &t
}

// window16 is an entry's window and color for 16-bit samples: combine
// applies it per pixel with the operations newDisplayLUT does once per
// 8-bit value, in the same order.
type window16 struct {
	start, end float64
	col        [3]float64
}

func newWindow16(e ChannelDisplay) window16 {
	return window16{e.Start, e.End, [3]float64{float64(e.Color.R), float64(e.Color.G), float64(e.Color.B)}}
}

// combine adds (or maxes) the entry's colors for row, a row of
// little-endian 16-bit samples, into acc, three accumulators per pixel.
// The float64 conversions round each product, so it can't fuse into the
// add (as a table entry in memory can't).
func (w *window16) combine(acc []float64, row []byte, mode Combine) {
	n := len(acc) / 3
	if mode == CombineAdd {
		for x := 0; x < n; x++ {
			v := windowValue(float64(binary.LittleEndian.Uint16(row[2*x:])), w.start, w.end)
			a := acc[3*x : 3*x+3]
			a[0] += float64(v * w.col[0])
			a[1] += float64(v * w.col[1])
			a[2] += float64(v * w.col[2])
		}
		return
	}
	for x := 0; x < n; x++ {
		v := windowValue(float64(binary.LittleEndian.Uint16(row[2*x:])), w.start, w.end)
		a := acc[3*x : 3*x+3]
		a[0] = max(a[0], float64(v*w.col[0]))
		a[1] = max(a[1], float64(v*w.col[1]))
		a[2] = max(a[2], float64(v*w.col[2]))
	}
}

// windowValue maps sample x through the display window [start, end] onto
// [0, 1]: clamp((x − start) / (end − start), 0, 1), or for an empty or
// inverted window (end ≤ start) 1 at or above end and 0 below.
func windowValue(x, start, end float64) float64 {
	if end <= start {
		if x >= end {
			return 1
		}
		return 0
	}
	v := (x - start) / (end - start)
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// toDisplayByte is uint8(min(255, floor(a + 0.5))) for an accumulated
// component a ≥ 0.
func toDisplayByte(a float64) uint8 {
	r := math.Floor(a + 0.5)
	if r > 255 {
		return 255
	}
	return uint8(r)
}

func isFinite(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

// parallelFor calls fn(0) … fn(n-1) on up to min(n, GOMAXPROCS,
// maxParallelPlanes) goroutines and returns when all have returned.
func parallelFor(n int, fn func(i int)) {
	workers := min(n, runtime.GOMAXPROCS(0), maxParallelPlanes)
	if workers <= 1 {
		for i := 0; i < n; i++ {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= n {
					return
				}
				fn(i)
			}
		})
	}
	wg.Wait()
}

// defaultPalette colors channel i, cycling, when the file gives none:
// blue, green, red, cyan, magenta, yellow, white.
var defaultPalette = [...]RGB{
	{0, 0, 255}, {0, 255, 0}, {255, 0, 0},
	{0, 255, 255}, {255, 0, 255}, {255, 255, 0},
	{255, 255, 255},
}

// displayKey identifies a cached DisplayDefaults result: the pyramid (a
// pointer into the Slide's navigation) and the focal plane.
// displayKey names one pyramid's focal plane by index, not by *Pyramid, so a
// caller holding a copy of a Pyramid shares the cached entry instead of
// adding one per copy.
type displayKey struct {
	pyramid, z int
}

// displayEntry is one cached DisplayDefaults result. mu serializes its
// computation, so concurrent first calls read the planes once; a failed
// computation isn't kept, so a transient read error isn't cached.
type displayEntry struct {
	mu sync.Mutex
	d  []ChannelDisplay
}

// DisplayDefaults returns default display settings for focal plane z: one
// entry per channel, in channel order (entry i shows channel i), which
// RenderComposite takes as they are or adjusted. For each channel:
//
//   - Color: the channel's Color from the file, else a fixed palette by
//     channel index, cycling: blue (0,0,255), green (0,255,0), red
//     (255,0,0), cyan (0,255,255), magenta (255,0,255), yellow
//     (255,255,0), white (255,255,255).
//   - Start, End: the 0.1st and 99.9th percentiles of the channel's plane
//     at z, read whole at its coarsest level. Over the N samples of that
//     level, the p-th percentile is (nearest rank) the smallest sample
//     value v such that at least r samples are ≤ v, with r = ceil(N / 1000)
//     for Start and r = ceil(999 × N / 1000) for End, computed exactly in
//     integers. If End ≤ Start (a constant channel), End = Start + 1.
//   - Min, Max: for 8-bit samples the type's range, 0 and 255; for 16-bit
//     samples the smallest and largest sample of that same coarsest level
//     (16-bit signal rarely spans 0–65,535, so a slider over the whole
//     type would be mostly empty). For a constant channel, End = Start + 1
//     can sit one above Max (a 16-bit Max is the data maximum; an 8-bit
//     channel constant at 255 gets End 256). Rendering is unaffected; a
//     slider over [Min, Max] should allow for it.
//   - Visible: true.
//
// The result is computed once per pyramid and z and cached by the Slide
// (safe for concurrent use); each call returns a fresh slice, which the
// caller may change. Channels are read concurrently.
//
// Errors: z outside the pyramid's focal planes, or a channel without a
// plane at z, wraps ErrPlaneOutOfRange; a channel whose plane isn't
// 1-sample (Gray8 or Gray16; brightfield RGB has no display window) wraps
// decoder.ErrUnsupportedPixelFormat; a failed read fails the call.
func (pyr *Pyramid) DisplayDefaults(z int) ([]ChannelDisplay, error) {
	if err := pyr.checkFocalPlane(z); err != nil {
		return nil, err
	}
	planes := make([]*Plane, len(pyr.Channels))
	for c := range pyr.Channels {
		pl, err := pyr.compositePlane(c, z)
		if err != nil {
			return nil, err
		}
		planes[c] = pl
	}
	if len(planes) == 0 {
		return nil, nil
	}
	v, _ := planes[0].slide.displays.LoadOrStore(displayKey{pyr.Index, z}, &displayEntry{})
	e := v.(*displayEntry)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.d == nil {
		d, err := displayDefaults(pyr, planes)
		if err != nil {
			return nil, err
		}
		e.d = d
	}
	return append([]ChannelDisplay(nil), e.d...), nil
}

// displayDefaults computes DisplayDefaults for the given Gray8 or Gray16
// planes, one per channel in channel order.
func displayDefaults(pyr *Pyramid, planes []*Plane) ([]ChannelDisplay, error) {
	d := make([]ChannelDisplay, len(planes))
	errs := make([]error, len(planes))
	parallelFor(len(planes), func(c int) {
		st, err := coarsestStats(planes[c], percentileBandBytes)
		if err != nil {
			errs[c] = fmt.Errorf("wsireader: DisplayDefaults: channel %d: %w", c, err)
			return
		}
		col := defaultPalette[c%len(defaultPalette)]
		if fc := pyr.Channels[c].Color; fc != nil {
			col = *fc
		}
		start, end := float64(st.lo), float64(st.hi)
		if end <= start {
			end = start + 1
		}
		lo, hi := 0.0, 255.0
		if planes[c].Format() == decoder.Gray16 {
			lo, hi = float64(st.min), float64(st.max)
		}
		d[c] = ChannelDisplay{Channel: c, Color: col, Start: start, End: end, Min: lo, Max: hi, Visible: true}
	})
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return d, nil
}

// percentileBandBytes bounds the band of the coarsest level read at once
// while counting its samples, so a level that is one huge image (a file
// without a pyramid) is never decoded whole.
const percentileBandBytes = 16 << 20

// levelStats are the statistics DisplayDefaults takes from a coarsest
// level: the 0.1st and 99.9th percentiles (nearest rank) and the smallest
// and largest sample.
type levelStats struct {
	lo, hi, min, max int
}

// coarsestStats counts the samples of a Gray8 or Gray16 plane's coarsest
// level in a histogram (256 or 65,536 bins), read in its native format in
// bands of whole tile rows of about bandBytes, and returns its statistics.
func coarsestStats(pl *Plane, bandBytes int) (levelStats, error) {
	lvl := &pl.Levels[len(pl.Levels)-1]
	w, h := lvl.Size.W, lvl.Size.H
	if w <= 0 || h <= 0 {
		return levelStats{}, ErrRegionEmpty
	}
	f := pl.Format()
	bpp := f.BytesPerPixel()
	// Whole tile rows per band, so no tile is decoded twice.
	unit := lvl.TileSize.H
	if unit <= 0 {
		unit = 256
	}
	rows := max(unit, bandBytes/(w*bpp)/unit*unit)
	rows = min(rows, h)
	buf := make([]byte, w*bpp*rows)
	hist := make([]int64, 1<<f.Bits)
	for y := 0; y < h; y += rows {
		n := min(rows, h-y)
		band := &decoder.Image{Width: w, Height: n, Stride: w * bpp, Format: f, Pix: buf[:w*bpp*n]}
		if err := lvl.ReadRegionInto(Point{X: 0, Y: y}, band); err != nil {
			return levelStats{}, err
		}
		if f == decoder.Gray16 {
			for i := 0; i+1 < len(band.Pix); i += 2 {
				hist[binary.LittleEndian.Uint16(band.Pix[i:])]++
			}
		} else {
			for _, s := range band.Pix {
				hist[s]++
			}
		}
	}
	total := int64(w) * int64(h)
	return levelStats{
		lo:  nearestRank(hist, (total+999)/1000),
		hi:  nearestRank(hist, (999*total+999)/1000),
		min: nearestRank(hist, 1),
		max: nearestRank(hist, total),
	}, nil
}

// nearestRank returns the smallest value v with at least r samples ≤ v.
func nearestRank(hist []int64, r int64) int {
	var n int64
	for v, c := range hist {
		n += c
		if n >= r {
			return v
		}
	}
	return len(hist) - 1
}
