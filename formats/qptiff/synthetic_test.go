package qptiff_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/tifflzw"
)

// Small QPTIFF files built in memory: the samples' layout (directories,
// ImageDescription XML, tags) at a few dozen pixels, with every pixel a
// known function of its position, sample and image (pixel).

// tg is one IFD entry: TIFF type 2 (ASCII, str), 3 (SHORT), 4 (LONG) or 5
// (RATIONAL, vals as numerator, denominator pairs). typ 0 removes a default
// tag in img.tags.
type tg struct {
	num  uint16
	typ  uint16
	vals []uint32
	str  string
}

// payload is the entry's value bytes.
func (t tg) payload() []byte {
	le := binary.LittleEndian
	switch t.typ {
	case 2:
		return append([]byte(t.str), 0)
	case 3:
		b := make([]byte, 2*len(t.vals))
		for i, v := range t.vals {
			le.PutUint16(b[2*i:], uint16(v))
		}
		return b
	default: // LONG; RATIONAL is pairs of LONGs
		b := make([]byte, 4*len(t.vals))
		for i, v := range t.vals {
			le.PutUint32(b[4*i:], v)
		}
		return b
	}
}

func (t tg) count() int {
	switch t.typ {
	case 2:
		return len(t.str) + 1
	case 5:
		return len(t.vals) / 2
	}
	return len(t.vals)
}

// ifd is one directory: its tags (without the data offsets and byte
// counts) and its tiles or strips. noData leaves the data tags out; patch,
// when set, edits the data table once it is laid out.
type ifd struct {
	tags   []tg
	tiled  bool
	data   [][]byte
	noData bool
	patch  func(offs, cnts []uint32)
}

// buildTIFF writes a classic little-endian TIFF: each IFD followed by its
// out-of-line values and its data, the data tags added.
func buildTIFF(ifds []ifd) []byte {
	le := binary.LittleEndian
	out := []byte{'I', 'I', 42, 0, 8, 0, 0, 0}
	for k, d := range ifds {
		offTag, cntTag := uint16(273), uint16(279)
		if d.tiled {
			offTag, cntTag = 324, 325
		}
		offs, cnts := make([]uint32, len(d.data)), make([]uint32, len(d.data))
		tags := append([]tg(nil), d.tags...)
		if !d.noData {
			tags = append(tags, tg{num: offTag, typ: 4, vals: offs}, tg{num: cntTag, typ: 4, vals: cnts})
		}
		sort.Slice(tags, func(i, j int) bool { return tags[i].num < tags[j].num })
		ifdOff := len(out)
		extra := ifdOff + 2 + 12*len(tags) + 4
		at := map[int]int{}
		for i, t := range tags {
			if n := len(t.payload()); n > 4 {
				at[i] = extra
				extra += n + n%2
			}
		}
		pos := extra
		for i, b := range d.data {
			offs[i], cnts[i] = uint32(pos), uint32(len(b))
			pos += len(b)
		}
		data := append([]uint32(nil), offs...)
		if d.patch != nil {
			d.patch(offs, cnts)
		}
		pos += pos % 2
		next := uint32(0)
		if k < len(ifds)-1 {
			next = uint32(pos)
		}
		buf := make([]byte, pos-ifdOff)
		le.PutUint16(buf, uint16(len(tags)))
		for i, t := range tags {
			e := buf[2+12*i:]
			le.PutUint16(e, t.num)
			le.PutUint16(e[2:], t.typ)
			le.PutUint32(e[4:], uint32(t.count()))
			if o, ok := at[i]; ok {
				le.PutUint32(e[8:], uint32(o))
				copy(buf[o-ifdOff:], t.payload())
			} else {
				copy(e[8:12], t.payload())
			}
		}
		le.PutUint32(buf[2+12*len(tags):], next)
		for i, b := range d.data {
			copy(buf[int(data[i])-ifdOff:], b)
		}
		out = append(out, buf...)
	}
	return out
}

// baseMPP is level 0's pixel size in µm: XResolution 4294967295/214273
// pixels per cm, as in the brightfield samples.
const baseMPP = 10000 * 214273 / 4294967295.0

// pixel is sample s of pixel (x, y) of the image with seed seed.
func pixel(x, y, s, seed int) byte { return byte(x*3 + y*7 + s*50 + seed*11) }

// img is one QPTIFF directory to build.
type img struct {
	typ      string // ImageType; "" leaves the element out
	w, h     int
	spp      int // 3 (RGB) or 1 (a band)
	tile     int // tile edge; 0 stores the image in strips of 4 rows
	seed     int
	name     string // band Name
	color    string // band Color
	exposure string // ExposureTime; "" gives 10000
	unmixed  bool
	version  string // DescriptionVersion; "" gives 2
	// profile is the ScanProfile element's content, for the first
	// directory: "" gives a ScanResolution of magnification 20, "-" none.
	profile   string
	objective string // Objective; "" gives 20x
	rawXML    string // the whole ImageDescription, replacing the built one
	slideID   string // SlideID; "" gives synthetic
	tags      []tg   // added or replacing default tags; typ 0 removes one
	rows      int    // RowsPerStrip of a strip image; 0 gives stripRows
	noData    bool   // leave the data offsets and byte counts out
	extraData bool   // store one tile or strip more than the image has
	patch     func(offs, cnts []uint32)
}

// description is a directory's ImageDescription, as the samples write it.
func (m img) description(first bool) string {
	if m.rawXML != "" {
		return m.rawXML
	}
	or := func(s, def string) string {
		if s == "" {
			return def
		}
		return s
	}
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-16"?>` + "\n<PerkinElmer-QPI-ImageDescription>\n")
	fmt.Fprintf(&b, "  <DescriptionVersion>%s</DescriptionVersion>\n", or(m.version, "2"))
	b.WriteString("  <AcquisitionSoftware>VectraPolaris 1.0</AcquisitionSoftware>\n")
	if m.typ != "" {
		fmt.Fprintf(&b, "  <ImageType>%s</ImageType>\n", m.typ)
	}
	b.WriteString("  <Identifier>2264e79d-1f1a-4fd4-96cc-e7c3fe03d068</Identifier>\n")
	fmt.Fprintf(&b, "  <SlideID>%s</SlideID>\n  <Barcode />\n", or(m.slideID, "synthetic"))
	fmt.Fprintf(&b, "  <IsUnmixedComponent>%s</IsUnmixedComponent>\n", map[bool]string{false: "False", true: "True"}[m.unmixed])
	fmt.Fprintf(&b, "  <ExposureTime>%s</ExposureTime>\n  <SignalUnits>64</SignalUnits>\n", or(m.exposure, "10000"))
	if m.name != "" {
		fmt.Fprintf(&b, "  <Name>%s</Name>\n", m.name)
	}
	if m.color != "" {
		fmt.Fprintf(&b, "  <Color>%s</Color>\n", m.color)
	}
	fmt.Fprintf(&b, "  <Objective>%s</Objective>\n", or(m.objective, "20x"))
	if first && m.profile != "-" {
		profile := or(m.profile, `<root><V>3</V><Mode>im_Brightfield</Mode>
      <ScanResolution><V>1</V><PixelSizeMicrons>0.5</PixelSizeMicrons><Magnification>20</Magnification><ObjectiveName>20x</ObjectiveName><Binning>2</Binning></ScanResolution>
      <MsiResolution><Magnification>40</Magnification></MsiResolution></root>`)
		fmt.Fprintf(&b, "  <ScanProfile>%s</ScanProfile>\n", profile)
	}
	b.WriteString("  <ValidationCode>7049F055</ValidationCode>\n</PerkinElmer-QPI-ImageDescription>")
	return b.String()
}

// lzw compresses b as a TIFF LZW strip or tile.
func lzw(b []byte) []byte {
	var buf bytes.Buffer
	w := tifflzw.NewWriter(&buf, tifflzw.MSB, 8)
	w.Write(b)
	w.Close()
	return buf.Bytes()
}

// stripRows is the RowsPerStrip of synthetic strip images.
const stripRows = 4

// directory builds m's IFD: LZW tiles (padded with 0 past the image) or
// strips of pixel values.
func (m img) directory(first bool) ifd {
	spp := m.spp
	shorts := func(v uint32) []uint32 {
		s := make([]uint32, spp)
		for i := range s {
			s[i] = v
		}
		return s
	}
	photometric := uint32(1)
	if spp == 3 {
		photometric = 2
	}
	subfile := uint32(0)
	if m.typ == "ReducedResolution" {
		subfile = 1
	}
	tags := []tg{
		{num: 254, typ: 4, vals: []uint32{subfile}},
		{num: 256, typ: 4, vals: []uint32{uint32(m.w)}},
		{num: 257, typ: 4, vals: []uint32{uint32(m.h)}},
		{num: 258, typ: 3, vals: shorts(8)},
		{num: 259, typ: 3, vals: []uint32{5}},
		{num: 262, typ: 3, vals: []uint32{photometric}},
		{num: 270, typ: 2, str: m.description(first)},
		{num: 277, typ: 3, vals: []uint32{uint32(spp)}},
		{num: 282, typ: 5, vals: []uint32{4294967295, 214273}},
		{num: 283, typ: 5, vals: []uint32{4294967295, 214273}},
		{num: 284, typ: 3, vals: []uint32{1}},
		{num: 296, typ: 3, vals: []uint32{3}},
		{num: 305, typ: 2, str: "PerkinElmer-QPI"},
		{num: 306, typ: 2, str: "2017:10:25 15:46:04"},
		{num: 339, typ: 3, vals: shorts(1)},
	}
	d := ifd{tiled: m.tile > 0, noData: m.noData, patch: m.patch}
	if d.tiled {
		tags = append(tags, tg{num: 322, typ: 4, vals: []uint32{uint32(m.tile)}}, tg{num: 323, typ: 4, vals: []uint32{uint32(m.tile)}})
		for ty := 0; ty*m.tile < m.h; ty++ {
			for tx := 0; tx*m.tile < m.w; tx++ {
				t := make([]byte, m.tile*m.tile*spp)
				for y := 0; y < m.tile; y++ {
					for x := 0; x < m.tile; x++ {
						px, py := tx*m.tile+x, ty*m.tile+y
						if px >= m.w || py >= m.h {
							continue
						}
						for s := 0; s < spp; s++ {
							t[(y*m.tile+x)*spp+s] = pixel(px, py, s, m.seed)
						}
					}
				}
				d.data = append(d.data, lzw(t))
			}
		}
	} else {
		rows := m.rows
		if rows == 0 {
			rows = stripRows
		}
		tags = append(tags, tg{num: 278, typ: 4, vals: []uint32{uint32(rows)}})
		for y0 := 0; y0 < m.h; y0 += rows {
			var s []byte
			for y := y0; y < min(y0+rows, m.h); y++ {
				for x := 0; x < m.w; x++ {
					for c := 0; c < spp; c++ {
						s = append(s, pixel(x, y, c, m.seed))
					}
				}
			}
			d.data = append(d.data, lzw(s))
		}
	}
	if m.extraData {
		d.data = append(d.data, d.data[0])
	}
	for _, o := range m.tags {
		kept := tags[:0]
		for _, t := range tags {
			if t.num != o.num {
				kept = append(kept, t)
			}
		}
		tags = kept
		if o.typ != 0 {
			tags = append(tags, o)
		}
	}
	d.tags = tags
	return d
}

func buildQPTIFF(imgs []img) []byte {
	ifds := make([]ifd, len(imgs))
	for i, m := range imgs {
		ifds[i] = m.directory(i == 0)
	}
	return buildTIFF(ifds)
}

func openQPTIFF(t *testing.T, imgs []img, opts ...wsireader.Option) *wsireader.Slide {
	t.Helper()
	b := buildQPTIFF(imgs)
	s, err := wsireader.Open(bytes.NewReader(b), int64(len(b)), opts...)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// brightfield is a brightfield scan: level 0 in 32 × 32 tiles, level 1
// tiled, level 2 (the coarsest) in strips, then the overview and the label.
func brightfield() []img {
	return []img{
		{typ: "FullResolution", w: 70, h: 50, spp: 3, tile: 32, seed: 0},
		{typ: "Thumbnail", w: 14, h: 10, spp: 3, seed: 9},
		{typ: "ReducedResolution", w: 35, h: 25, spp: 3, tile: 32, seed: 1},
		{typ: "ReducedResolution", w: 17, h: 13, spp: 3, seed: 2},
		{typ: "Overview", w: 20, h: 30, spp: 3, seed: 10, objective: "WideFOV"},
		{typ: "Label", w: 12, h: 9, spp: 3, seed: 11, objective: "WideFOV"},
	}
}

var bands = []struct{ name, color, exposure string }{
	{"DAPI", "0,0,255", "1592"}, {"FITC", "0,255,0", "2021"}, {"CY5", "255,0,0", "3180"},
}

// fluorescence is a 3-band scan: level 0 and 1 in 16 × 16 tiles, level 2
// in strips; its label comes before its overview.
func fluorescence() []img {
	var out []img
	sizes := [][2]int{{40, 30}, {20, 15}, {10, 8}}
	for l, sz := range sizes {
		for b, band := range bands {
			typ, tile := "ReducedResolution", 16
			switch l {
			case 0:
				typ = "FullResolution"
			case 2:
				tile = 0
			}
			out = append(out, img{typ: typ, w: sz[0], h: sz[1], spp: 1, tile: tile, seed: 10*l + b,
				name: band.name, color: band.color, exposure: band.exposure})
		}
		if l == 0 {
			out = append(out, img{typ: "Thumbnail", w: 8, h: 6, spp: 3, seed: 40})
		}
	}
	return append(out,
		img{typ: "Label", w: 12, h: 9, spp: 3, seed: 41},
		img{typ: "Overview", w: 20, h: 30, spp: 3, seed: 42})
}

// checkPixels reads every tile of lv and compares the image's part with
// pixel(…, seed).
func checkPixels(t *testing.T, lv *wsireader.Level, spp, seed int) {
	t.Helper()
	for ty := 0; ty < lv.Grid.H; ty++ {
		for tx := 0; tx < lv.Grid.W; tx++ {
			img, err := lv.DecodedTile(tx, ty)
			if err != nil {
				t.Fatalf("level %d tile (%d, %d): %v", lv.Index, tx, ty, err)
			}
			if int(img.Format.Samples) != spp {
				t.Fatalf("level %d: format %v, want %d samples", lv.Index, img.Format, spp)
			}
			for y := 0; y < lv.TileSize.H && ty*lv.TileSize.H+y < lv.Size.H; y++ {
				for x := 0; x < lv.TileSize.W && tx*lv.TileSize.W+x < lv.Size.W; x++ {
					for s := 0; s < spp; s++ {
						px, py := tx*lv.TileSize.W+x, ty*lv.TileSize.H+y
						if got, want := img.Pix[y*img.Stride+x*spp+s], pixel(px, py, s, seed); got != want {
							t.Fatalf("level %d (%d, %d) sample %d = %d, want %d", lv.Index, px, py, s, got, want)
						}
					}
				}
			}
		}
	}
}

// checkAssociated decodes a and compares it with pixel(…, seed), then
// checks Bytes is the same pixels LZW-encoded as one stream.
func checkAssociated(t *testing.T, a wsireader.AssociatedImage, seed int) {
	t.Helper()
	img, err := a.Decode(decoder.DecodeOptions{})
	if err != nil {
		t.Fatalf("%s: %v", a.Type(), err)
	}
	raster := make([]byte, 0, 3*img.Width*img.Height)
	for y := 0; y < img.Height; y++ {
		for x := 0; x < img.Width; x++ {
			for s := 0; s < 3; s++ {
				if got, want := img.Pix[y*img.Stride+3*x+s], pixel(x, y, s, seed); got != want {
					t.Fatalf("%s (%d, %d) sample %d = %d, want %d", a.Type(), x, y, s, got, want)
				}
				raster = append(raster, pixel(x, y, s, seed))
			}
		}
	}
	b, err := a.Bytes()
	if err != nil {
		t.Fatalf("%s Bytes: %v", a.Type(), err)
	}
	r := tifflzw.NewReader(bytes.NewReader(b), tifflzw.MSB, 8)
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, raster) {
		t.Errorf("%s: Bytes decode to %d bytes (err %v), want the %d-byte raster", a.Type(), len(got), err, len(raster))
	}
}

func TestBrightfieldSynthetic(t *testing.T) {
	s := openQPTIFF(t, brightfield())
	if s.Format() != wsireader.FormatQPTIFF {
		t.Fatalf("Format %q", s.Format())
	}
	pyr := s.Pyramids()[0]
	if len(pyr.Planes) != 1 || len(pyr.Channels) != 1 || pyr.Channels[0].Samples != 3 {
		t.Fatalf("planes %d channels %+v", len(pyr.Planes), pyr.Channels)
	}
	plane := s.Default()
	if plane.Format() != decoder.RGB8 {
		t.Errorf("format %v", plane.Format())
	}
	wantSizes := []wsireader.Size{{W: 70, H: 50}, {W: 35, H: 25}, {W: 17, H: 13}}
	if len(plane.Levels) != len(wantSizes) {
		t.Fatalf("%d levels", len(plane.Levels))
	}
	for k := range plane.Levels {
		lv, _ := plane.Level(k)
		// The strip level takes level 0's tile size.
		if lv.Size != wantSizes[k] || lv.TileSize != (wsireader.Size{W: 32, H: 32}) || lv.Compression != wsireader.CompressionLZW {
			t.Errorf("level %d: %v tile %v %v", k, lv.Size, lv.TileSize, lv.Compression)
		}
		checkPixels(t, lv, 3, k)
	}
	if mpp := plane.Levels[1].MPP.X; math.Abs(mpp-2*baseMPP) > 1e-9 {
		t.Errorf("level 1 MPP %v", plane.Levels[1].MPP)
	}

	// A tiled level's tiles are stored bytes with a location; a strip level's
	// are built.
	l0, _ := plane.Level(0)
	loc, err := l0.TileLocation(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	b := buildQPTIFF(brightfield())
	raw, _ := l0.Tile(2, 1)
	if !bytes.Equal(b[loc.Offset:loc.Offset+loc.Length], raw) {
		t.Error("TileLocation bytes differ from Tile")
	}
	l2, _ := plane.Level(2)
	if _, err := l2.TileLocation(0, 0); !errors.Is(err, wsireader.ErrTileNotStored) {
		t.Errorf("strip level TileLocation: %v, want ErrTileNotStored", err)
	}

	assoc := s.AssociatedImages()
	want := []struct {
		typ  wsireader.AssociatedType
		size wsireader.Size
		seed int
	}{
		{wsireader.AssociatedThumbnail, wsireader.Size{W: 14, H: 10}, 9},
		{wsireader.AssociatedOverview, wsireader.Size{W: 20, H: 30}, 10},
		{wsireader.AssociatedLabel, wsireader.Size{W: 12, H: 9}, 11},
	}
	if len(assoc) != len(want) {
		t.Fatalf("%d associated images", len(assoc))
	}
	for i, w := range want {
		if assoc[i].Type() != w.typ || assoc[i].Size() != w.size || assoc[i].Compression() != wsireader.CompressionLZW {
			t.Errorf("associated %d: %s %v %v", i, assoc[i].Type(), assoc[i].Size(), assoc[i].Compression())
			continue
		}
		checkAssociated(t, assoc[i], w.seed)
	}

	md := s.Metadata()
	if math.Abs(md.MPP.X-baseMPP) > 1e-9 || md.MPP.Y != md.MPP.X {
		t.Errorf("MPP %v", md.MPP)
	}
	if md.Magnification != 20 {
		t.Errorf("Magnification %v (ScanResolution's, not MsiResolution's 40)", md.Magnification)
	}
	if md.AcquisitionDateTime.Format("2006-01-02 15:04:05") != "2017-10-25 15:46:04" {
		t.Errorf("AcquisitionDateTime %v", md.AcquisitionDateTime)
	}
	for k, v := range map[string]string{
		"qptiff.SlideID": "synthetic", "qptiff.Barcode": "", "qptiff.ImageType": "FullResolution",
		"qptiff.Objective": "20x", "qptiff.ScanResolution.ObjectiveName": "20x",
		"qptiff.ScanResolution.PixelSizeMicrons": "0.5", "qptiff.Software": "PerkinElmer-QPI",
	} {
		if got, ok := md.Properties[k]; !ok || got != v {
			t.Errorf("property %s = %q (%v), want %q", k, got, ok, v)
		}
	}
	for _, k := range []string{"qptiff.ScanProfile", "qptiff.ValidationCode", "qptiff.ScanResolution.V", "qptiff.MsiResolution.Magnification"} {
		if _, ok := md.Properties[k]; ok {
			t.Errorf("property %s present", k)
		}
	}
	if !strings.Contains(md.ImageDescription, "<PerkinElmer-QPI-ImageDescription>") {
		t.Error("ImageDescription isn't the first directory's")
	}

	dirs, ok := s.TIFFDirectories()
	if !ok || len(dirs) != 6 {
		t.Fatalf("%d TIFF directories (%v)", len(dirs), ok)
	}
	for i, d := range dirs[:3] {
		if d.Type != wsireader.DirLevel || d.Image != 0 || d.Level != i {
			t.Errorf("directory %d: %+v", i, d)
		}
	}
	for i, d := range dirs[3:] {
		if d.Type != wsireader.DirAssociated || d.AssociatedType != want[i].typ {
			t.Errorf("associated directory %d: %v %v", i, d.Type, d.AssociatedType)
		}
	}

	rep := s.Validate()
	for _, f := range rep.Findings {
		if f.Code == wsireader.CheckUnverifiedVersion || f.Severity == wsireader.Error {
			t.Errorf("finding %+v", f)
		}
	}
}

func TestFluorescenceSynthetic(t *testing.T) {
	s := openQPTIFF(t, fluorescence())
	pyr := s.Pyramids()[0]
	if len(pyr.Planes) != len(bands) || len(pyr.Channels) != len(bands) {
		t.Fatalf("%d planes, %d channels", len(pyr.Planes), len(pyr.Channels))
	}
	colors := []wsireader.RGB{{B: 255}, {G: 255}, {R: 255}}
	for c, ch := range pyr.Channels {
		if ch.Name != bands[c].name || ch.Color == nil || *ch.Color != colors[c] ||
			ch.Samples != 1 || ch.BitsStored != 8 || ch.Component != -1 || ch.Properties["qptiff.exposure_time"] != bands[c].exposure {
			t.Errorf("channel %d: %+v", c, ch)
		}
	}
	wantSizes := []wsireader.Size{{W: 40, H: 30}, {W: 20, H: 15}, {W: 10, H: 8}}
	for c := range pyr.Planes {
		p, err := pyr.Plane(c, 0)
		if err != nil {
			t.Fatal(err)
		}
		if p.Format() != decoder.Gray8 {
			t.Errorf("plane %d format %v", c, p.Format())
		}
		for k := range p.Levels {
			lv, _ := p.Level(k)
			if lv.Size != wantSizes[k] || lv.TileSize != (wsireader.Size{W: 16, H: 16}) {
				t.Errorf("plane %d level %d: %v tile %v", c, k, lv.Size, lv.TileSize)
			}
			checkPixels(t, lv, 1, 10*k+c)
		}
	}
	assoc := s.AssociatedImages()
	if len(assoc) != 3 || assoc[0].Type() != wsireader.AssociatedThumbnail || assoc[1].Type() != wsireader.AssociatedOverview || assoc[2].Type() != wsireader.AssociatedLabel {
		t.Fatalf("associated images %v", assoc)
	}
	checkAssociated(t, assoc[1], 42)
	checkAssociated(t, assoc[2], 41)

	dirs, _ := s.TIFFDirectories()
	levelDirs := 0
	for _, d := range dirs {
		if d.Type == wsireader.DirLevel {
			if d.Image < 0 || d.Image >= len(bands) {
				t.Errorf("level directory image %d", d.Image)
			}
			levelDirs++
		}
	}
	if levelDirs != 9 {
		t.Errorf("%d level directories, want 9", levelDirs)
	}
}

// TestRefusals: files whose directories don't fit the layout, or hold what
// the reader doesn't read, are refused, saying why.
func TestRefusals(t *testing.T) {
	bf, fl := brightfield, fluorescence
	for _, tc := range []struct {
		name string
		imgs func() []img
		want string
	}{
		{"component export", func() []img {
			m := bf()
			m[0].unmixed = true
			return m
		}, "an inForm component export (unmixed components: IsUnmixedComponent is True in directory 0) isn't supported"},
		{"float components", func() []img {
			m := fl()
			for i := range m[:3] {
				m[i].tags = []tg{{num: 339, typ: 3, vals: []uint32{3}}, {num: 258, typ: 3, vals: []uint32{32}}}
			}
			return m
		}, "an inForm component export (unmixed components: directory 0 holds floating-point samples) isn't supported"},
		{"ImageType out of place", func() []img {
			m := bf()
			return []img{m[0], m[1], m[2], m[5], m[3], m[4]}
		}, `directory 4 has ImageType "ReducedResolution" after the pyramid, where only an Overview and a Label may follow`},
		{"thumbnail missing", func() []img {
			m := bf()
			return append([]img{m[0]}, m[2:]...)
		}, `directory 1 has ImageType "ReducedResolution", want "Thumbnail" after the 1 full-resolution image(s)`},
		{"no thumbnail at all", func() []img {
			return bf()[:1]
		}, "no Thumbnail directory after the 1 full-resolution image(s)"},
		{"wrong reduced size", func() []img {
			m := bf()
			m[2].w = 36
			return m
		}, "level 1 (directory 2) is 36x25, want half of level 0's 70x50"},
		{"band name mismatch", func() []img {
			m := fl()
			m[5].name = "TRITC" // level 1, band 1
			return m
		}, `directory 5 (level 1, band 1) is named "TRITC" where level 0's band 1 is "FITC"`},
		{"unknown tail", func() []img {
			m := bf()
			m[5].typ = "Macro"
			return m
		}, `directory 5 has ImageType "Macro" after the pyramid`},
		{"no ImageType", func() []img {
			m := bf()
			m[4].typ = ""
			return m
		}, "directory 4 has no ImageType after the pyramid"},
		{"two labels", func() []img {
			m := bf()
			m[4].typ = "Label"
			return m
		}, "two Label directories (4 and 5)"},
		{"level short of bands", func() []img {
			m := fl()
			return append(m[:9], m[10:]...) // level 2 keeps 2 of 3 bands
		}, "level 2 has 2 ReducedResolution directories (from directory 7), want one per band (3)"},
		{"bands of a level differ in size", func() []img {
			m := fl()
			m[1].w = 41
			return m
		}, "directory 1 (level 0, band 1) is 41x30 where directory 0 of the same level is 40x30"},
		{"RGB band", func() []img {
			m := fl()
			m[2].spp = 3
			return m
		}, "directory 2 (level 0, band 2): 3 samples per pixel, want 1 (one band per image)"},
		{"predictor", func() []img {
			m := bf()
			m[2].tags = []tg{{num: 317, typ: 3, vals: []uint32{2}}}
			return m
		}, "directory 2 (level 1): Predictor 2: not supported until a sample needs it"},
		{"JPEGTables", func() []img {
			m := bf()
			m[0].tags = []tg{{num: 259, typ: 3, vals: []uint32{7}}, {num: 347, typ: 4, vals: []uint32{0}}}
			return m
		}, "directory 0 (level 0): JPEG with shared JPEGTables: not supported until a sample needs it"},
		{"deflate", func() []img {
			m := bf()
			m[3].tags = []tg{{num: 259, typ: 3, vals: []uint32{8}}}
			return m
		}, "directory 3 (level 2): compression 8: pyramid images are read in JPEG, LZW or uncompressed only"},
		{"JPEG associated image", func() []img {
			m := bf()
			m[5].tags = []tg{{num: 259, typ: 3, vals: []uint32{7}}}
			return m
		}, "directory 5 (label): compression 7: associated images are read in LZW or uncompressed only"},
		{"not QPI XML", func() []img {
			m := bf()
			m[1].rawXML = "<OME/>"
			return m
		}, "directory 1: ImageDescription: root element <OME>, want <PerkinElmer-QPI-ImageDescription>"},
		{"no ImageDescription", func() []img {
			m := bf()
			m[1].tags = []tg{{num: 270}}
			return m
		}, "directory 1 has no ImageDescription"},
		{"directory 0 not full resolution", func() []img {
			m := bf()
			m[0].typ = "Thumbnail"
			return m
		}, `directory 0 has ImageType "Thumbnail", want "FullResolution"`},
		{"16-bit band", func() []img {
			m := fl()
			m[0].tags = []tg{{num: 258, typ: 3, vals: []uint32{16}}}
			return m
		}, "directory 0 (level 0, band 0): 16 bits per sample, want 8"},
		{"signed samples", func() []img {
			m := bf()
			m[0].tags = []tg{{num: 339, typ: 3, vals: []uint32{2, 2, 2}}}
			return m
		}, "directory 0 (level 0): SampleFormat 2, want 1 (unsigned integer)"},
		{"RGB Photometric", func() []img {
			m := bf()
			m[2].tags = []tg{{num: 262, typ: 3, vals: []uint32{6}}}
			return m
		}, "directory 2 (level 1): PhotometricInterpretation 6, want 2 (RGB)"},
		{"band Photometric", func() []img {
			m := fl()
			m[4].tags = []tg{{num: 262, typ: 3, vals: []uint32{0}}}
			return m
		}, "directory 4 (level 1, band 0): PhotometricInterpretation 0, want 1 (BlackIsZero)"},
		{"RGB planar", func() []img {
			m := bf()
			m[0].tags = []tg{{num: 284, typ: 3, vals: []uint32{2}}}
			return m
		}, "directory 0 (level 0): PlanarConfiguration 2, want 1 (chunky)"},
		{"tiles and strips in a level", func() []img {
			m := fl()
			m[5].tile = 0
			return m
		}, "directory 5 (level 1, band 1) is stored in strips where directory 4 of the same level is stored in 16x16 tiles"},
		{"JPEG strips of a band", func() []img {
			m := fl()
			m[7].tags = []tg{{num: 259, typ: 3, vals: []uint32{7}}}
			return m
		}, "directory 7 (level 2, band 0): JPEG strips of a 1-sample band: not supported until a sample needs them"},
		{"JPEG in one strip", func() []img {
			m := bf()
			m[3].rows = 13
			m[3].tags = []tg{{num: 259, typ: 3, vals: []uint32{7}}}
			return m
		}, "directory 3 (level 2): a JPEG image in one strip: not supported until a sample needs it"},
		{"tiled associated image", func() []img {
			m := bf()
			m[5].tile = 16
			return m
		}, "directory 5 (label): stored in tiles: not supported until a sample needs it"},
		{"gray associated image", func() []img {
			m := bf()
			m[5].spp = 1
			return m
		}, "directory 5 (label): 1 samples per pixel, want 3 (RGB)"},
		{"associated image Predictor", func() []img {
			m := bf()
			m[1].tags = []tg{{num: 317, typ: 3, vals: []uint32{2}}}
			return m
		}, "directory 1 (thumbnail): Predictor 2: not supported until a sample needs it"},
		{"two overviews", func() []img {
			m := bf()
			m[5].typ = "Overview"
			return m
		}, "two Overview directories (4 and 5)"},
		{"huge tiles", func() []img {
			m := bf()
			m[0].tags = []tg{{num: 322, typ: 4, vals: []uint32{8192}}, {num: 323, typ: 4, vals: []uint32{8192}}}
			return m
		}, "directory 0 (level 0): 8192x8192 tiles: tiles over 4096x4096 aren't supported"},
		{"huge associated image", func() []img {
			m := bf()
			m[4].tags = []tg{{num: 256, typ: 4, vals: []uint32{20000}}, {num: 257, typ: 4, vals: []uint32{20000}}}
			return m
		}, "directory 4 (overview): 20000x20000 is 1200000000 bytes decoded, over the 536870912-byte limit"},
		{"huge strip level", func() []img {
			return []img{
				{typ: "FullResolution", w: 40, h: 30, spp: 3, tags: []tg{{num: 256, typ: 4, vals: []uint32{20000}}, {num: 257, typ: 4, vals: []uint32{20000}}}},
				{typ: "Thumbnail", w: 8, h: 6, spp: 3},
			}
		}, "directory 0 (level 0): strip level 20000x20000: 1200000000 bytes decoded exceeds the 536870912-byte limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := buildQPTIFF(tc.imgs())
			s, err := wsireader.Open(bytes.NewReader(b), int64(len(b)))
			if err == nil {
				s.Close()
				t.Fatal("opened")
			}
			if !errors.Is(err, wsireader.ErrUnsupportedFormat) || errors.Is(err, wsireader.ErrInvalidTIFF) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v\nwant ErrUnsupportedFormat containing %q", err, tc.want)
			}
		})
	}
}

// TestBrokenStructure: files whose TIFF structure is broken (a missing
// tag, a data table that doesn't fit its image or the file) are refused
// with ErrInvalidTIFF, saying where.
func TestBrokenStructure(t *testing.T) {
	bf := brightfield
	for _, tc := range []struct {
		name string
		imgs func() []img
		want string
	}{
		{"TileWidth without TileLength", func() []img {
			m := bf()
			m[0].tags = []tg{{num: 323}}
			return m
		}, "directory 0 (level 0): TileWidth without TileLength"},
		{"neither tiles nor strips", func() []img {
			m := bf()
			m[3].noData = true
			return m
		}, "directory 3 (level 2): neither tiles nor strips"},
		{"zero image size", func() []img {
			m := bf()
			m[2].tags = []tg{{num: 256, typ: 4, vals: []uint32{0}}}
			return m
		}, "directory 2 (level 1): image size 0 x 25"},
		{"no TileOffsets", func() []img {
			m := bf()
			m[2].noData = true
			return m
		}, "directory 2 (level 1): TileOffsets: "},
		{"tile table longer than the grid", func() []img {
			m := bf()
			m[0].extraData = true
			return m
		}, "directory 0 (level 0): 7 tile offsets and 7 byte counts for a 3x2 grid"},
		{"tile past the end of the file", func() []img {
			m := bf()
			m[0].patch = func(offs, cnts []uint32) { cnts[0] = 1 << 30 }
			return m
		}, "directory 0 (level 0): tile 0 (1073741824 bytes at offset "},
		{"level strip past the end of the file", func() []img {
			m := bf()
			m[3].patch = func(offs, cnts []uint32) { offs[1] = 1 << 31 }
			return m
		}, "directory 3 (level 2): strip 1 ("},
		{"associated strip past the end of the file", func() []img {
			m := bf()
			m[5].patch = func(offs, cnts []uint32) { cnts[2] = 0xFFFFFFFF }
			return m
		}, "directory 5 (label): strip 2 (4294967295 bytes at offset "},
		{"associated strips overlapping", func() []img {
			m := bf()
			m[5].h, m[5].rows = 200, 1
			m[5].patch = func(offs, cnts []uint32) { // each strip: all of the label's data
				var all uint32
				for _, n := range cnts {
					all += n
				}
				for i := range offs {
					offs[i], cnts[i] = offs[0], all
				}
			}
			return m
		}, "directory 5 (label): 200 strips total more than the file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := buildQPTIFF(tc.imgs())
			s, err := wsireader.Open(bytes.NewReader(b), int64(len(b)))
			if err == nil {
				s.Close()
				t.Fatal("opened")
			}
			if !errors.Is(err, wsireader.ErrInvalidTIFF) || errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v\nwant ErrInvalidTIFF containing %q", err, tc.want)
			}
		})
	}
}

// A single full-resolution image of one sample is a one-band fluorescence
// scan, not a brightfield one; a level whose band has no Name matches level
// 0's by position.
func TestSingleBand(t *testing.T) {
	s := openQPTIFF(t, []img{
		{typ: "FullResolution", w: 40, h: 30, spp: 1, tile: 16, seed: 0, name: "DAPI", color: "0,0,255"},
		{typ: "Thumbnail", w: 8, h: 6, spp: 3, seed: 5},
		{typ: "ReducedResolution", w: 20, h: 15, spp: 1, tile: 16, seed: 1, name: "DAPI"},
		{typ: "ReducedResolution", w: 10, h: 8, spp: 1, seed: 2},
	})
	pyr := s.Pyramids()[0]
	if len(pyr.Planes) != 1 || len(pyr.Channels) != 1 {
		t.Fatalf("%d planes, %d channels", len(pyr.Planes), len(pyr.Channels))
	}
	ch := pyr.Channels[0]
	if ch.Name != "DAPI" || ch.Color == nil || *ch.Color != (wsireader.RGB{B: 255}) || ch.Samples != 1 {
		t.Errorf("channel %+v", ch)
	}
	plane := s.Default()
	if plane.Format() != decoder.Gray8 {
		t.Fatalf("format %v", plane.Format())
	}
	for k := range plane.Levels {
		lv, _ := plane.Level(k)
		checkPixels(t, lv, 1, k)
	}
}

// PlanarConfiguration 2, the format note's value for band images, stores a
// 1-sample image as 1 does.
func TestPlanarBands(t *testing.T) {
	m := fluorescence()
	for i := range m {
		if m[i].spp == 1 {
			m[i].tags = []tg{{num: 284, typ: 3, vals: []uint32{2}}}
		}
	}
	pyr := openQPTIFF(t, m).Pyramids()[0]
	for c := range pyr.Planes {
		for k := range pyr.Planes[c].Levels {
			lv, _ := pyr.Planes[c].Level(k)
			checkPixels(t, lv, 1, 10*k+c)
		}
	}
}

// An ImageDescription that isn't UTF-8 reads as Windows-1252: 0xE4 is ä,
// 0x96 an en dash (a control character in Latin-1).
func TestWindows1252Description(t *testing.T) {
	m := fluorescence()
	m[0].slideID = "Pr\xe4parat"
	for i := range m {
		if m[i].name == "FITC" {
			m[i].name = "CD8 \x96 FITC"
		}
	}
	s := openQPTIFF(t, m)
	md := s.Metadata()
	if got := md.Properties["qptiff.SlideID"]; got != "Präparat" {
		t.Errorf("SlideID %q", got)
	}
	if !utf8.ValidString(md.ImageDescription) || !strings.Contains(md.ImageDescription, "<SlideID>Präparat</SlideID>") {
		t.Errorf("ImageDescription isn't the description as UTF-8")
	}
	if got := s.Pyramids()[0].Channels[1].Name; got != "CD8 – FITC" {
		t.Errorf("channel 1 name %q", got)
	}
}

// ScanProfile's serializer refers back to an object it has written with an
// empty element: Magnification and the ScanResolution properties come from
// the first ScanResolution with content.
func TestScanResolutionReference(t *testing.T) {
	m := brightfield()
	m[0].objective = "10x"
	m[0].profile = `<root><ScanResolution ref="ref2" /><MsiResolution><Magnification>40</Magnification></MsiResolution>
      <ScanResolution ref="ref2"><V>1</V><Magnification>20</Magnification><ObjectiveName>10x</ObjectiveName></ScanResolution></root>`
	md := openQPTIFF(t, m).Metadata()
	if md.Magnification != 20 {
		t.Errorf("Magnification %v, want 20", md.Magnification)
	}
	if got := md.Properties["qptiff.ScanResolution.ObjectiveName"]; got != "10x" {
		t.Errorf("ScanResolution.ObjectiveName %q", got)
	}
}

// Without ScanProfile, Magnification is the Objective's leading number; an
// Objective without one gives 0.
func TestMagnificationFallback(t *testing.T) {
	for objective, want := range map[string]float64{"10x [10x]": 10, "20x": 20, "WideFOV": 0} {
		m := brightfield()
		m[0].profile, m[0].objective = "-", objective
		if got := openQPTIFF(t, m).Metadata().Magnification; got != want {
			t.Errorf("Objective %q: Magnification %v, want %v", objective, got, want)
		}
	}
	// A ScanProfile without ScanResolution falls back too.
	m := brightfield()
	m[0].profile, m[0].objective = "<root><Mode>x</Mode></root>", "10x"
	if got := openQPTIFF(t, m).Metadata().Magnification; got != 10 {
		t.Errorf("no ScanResolution: Magnification %v, want 10", got)
	}
}

// ResolutionUnit 2 at 96 pixels per inch is the format note's "resolution
// unknown": no MPP.
func TestMPPUnknown(t *testing.T) {
	m := brightfield()
	m[0].tags = []tg{
		{num: 296, typ: 3, vals: []uint32{2}},
		{num: 282, typ: 5, vals: []uint32{96, 1}},
		{num: 283, typ: 5, vals: []uint32{96, 1}},
	}
	s := openQPTIFF(t, m)
	if mpp := s.Metadata().MPP; !mpp.IsZero() {
		t.Errorf("Metadata MPP %v, want zero", mpp)
	}
	if mpp := s.Default().Levels[1].MPP; !mpp.IsZero() {
		t.Errorf("level 1 MPP %v, want zero", mpp)
	}
}

// A DescriptionVersion other than 2 opens when the structure fits;
// Validate says it is unverified.
func TestUnverifiedVersion(t *testing.T) {
	m := brightfield()
	for i := range m {
		m[i].version = "3"
	}
	rep := openQPTIFF(t, m).Validate()
	n := 0
	for _, f := range rep.Findings {
		if f.Code == wsireader.CheckUnverifiedVersion {
			n++
			if f.Severity != wsireader.Warning || f.Pyramid != -1 || f.Level != -1 || !strings.Contains(f.Message, `DescriptionVersion is "3"`) {
				t.Errorf("finding %+v", f)
			}
		}
	}
	if n != 1 {
		t.Errorf("%d unverified-version findings, want 1: %+v", n, rep.Findings)
	}
}

// A scan stored only in strips (one level, no tiles) is served in 512 × 512
// tiles, or the caller's tile size.
func TestStripOnlyScan(t *testing.T) {
	m := []img{
		{typ: "FullResolution", w: 40, h: 30, spp: 3, seed: 3},
		{typ: "Thumbnail", w: 8, h: 6, spp: 3, seed: 4},
	}
	lv := openQPTIFF(t, m).Default().Levels[0]
	if lv.TileSize != (wsireader.Size{W: 512, H: 512}) || lv.Grid != (wsireader.Size{W: 1, H: 1}) {
		t.Errorf("tile %v grid %v, want 512x512, 1x1", lv.TileSize, lv.Grid)
	}
	plane := openQPTIFF(t, m, wsireader.WithTileSize(16, 16)).Default()
	l0, _ := plane.Level(0)
	if l0.TileSize != (wsireader.Size{W: 16, H: 16}) || l0.Grid != (wsireader.Size{W: 3, H: 2}) {
		t.Errorf("WithTileSize: tile %v grid %v", l0.TileSize, l0.Grid)
	}
	checkPixels(t, l0, 3, 3)
}
