package ometiff

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// lucaXML has the shape of LuCa-7color_Scan1.ome.tiff's OME-XML (Bio-Formats
// 6.0.0-rc1): a 5-channel image whose planes take IFDs 0-4, then RGB
// associated images at IFDs 5-7, named as that file names them. The Label
// Image's TiffData deliberately has no IFD.
const lucaXML = `<?xml version="1.0" encoding="UTF-8"?>
<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06" Creator="OME Bio-Formats 6.0.0-rc1" UUID="urn:uuid:911813b9-df1a-51a7-8f06-1c215e3a49d4">
 <Image ID="Image:0" Name="resolution #1"><Pixels SizeX="24960" SizeY="34560" SizeC="5" SizeZ="1" SizeT="1" Type="uint8" DimensionOrder="XYCZT" SignificantBits="8">
  <Channel ID="Channel:0:0" Name="DAPI" Color="65535" SamplesPerPixel="1"/><Channel ID="Channel:0:1" Name="FITC" Color="16711935" SamplesPerPixel="1"/>
  <Channel ID="Channel:0:2" Name="CY3" Color="-65281" SamplesPerPixel="1"/><Channel ID="Channel:0:3" Name="Texas Red" Color="-8388353" SamplesPerPixel="1"/>
  <Channel ID="Channel:0:4" Name="CY5" Color="-16776961" SamplesPerPixel="1"/>
  <TiffData FirstC="0" FirstT="0" FirstZ="0" IFD="0" PlaneCount="1"><UUID FileName="LuCa-7color_Scan1.ome.tiff">urn:uuid:911813B9-df1a-51a7-8f06-1c215e3a49d4</UUID></TiffData>
  <TiffData FirstC="1" IFD="1" PlaneCount="1"/><TiffData FirstC="2" IFD="2" PlaneCount="1"/>
  <TiffData FirstC="3" IFD="3" PlaneCount="1"/><TiffData FirstC="4" IFD="4" PlaneCount="1"/></Pixels></Image>
 <Image ID="Image:1" Name="thumbnail"><Pixels SizeX="195" SizeY="270" SizeC="3" SizeZ="1" SizeT="1" Type="uint8" DimensionOrder="XYCZT">
  <Channel ID="Channel:1:0" SamplesPerPixel="3"/><TiffData IFD="5" PlaneCount="1"/></Pixels></Image>
 <Image ID="Image:2" Name="Overview"><Pixels SizeX="2090" SizeY="4036" SizeC="3" SizeZ="1" SizeT="1" Type="uint8" DimensionOrder="XYCZT">
  <Channel ID="Channel:2:0" SamplesPerPixel="3"/><TiffData IFD="6" PlaneCount="1"/></Pixels></Image>
 <Image ID="Image:3" Name="Label"><Pixels SizeX="522" SizeY="450" SizeC="3" SizeZ="1" SizeT="1" Type="uint8" DimensionOrder="XYCZT">
  <Channel ID="Channel:3:0" SamplesPerPixel="3"/><TiffData PlaneCount="1"/></Pixels></Image>
</OME>`

// Images map to TIFF pages through <TiffData IFD>, the lowest one when an
// Image has several; an Image without one keeps its position (#42).
func TestPageOfTiffData(t *testing.T) {
	md, err := parseOMEMetadata(lucaXML)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct{ ifd, page int }{{0, 0}, {5, 5}, {6, 6}, {-1, 3}} {
		if got := md.Images[i].IFD; got != want.ifd {
			t.Errorf("Image %d: IFD = %d, want %d", i, got, want.ifd)
		}
		if got := pageOf(md.Images, i); got != want.page {
			t.Errorf("Image %d: pageOf = %d, want %d", i, got, want.page)
		}
	}
	if got := md.Images[0].ChannelSamples; len(got) != 5 || got[0] != 1 {
		t.Errorf("Image 0 ChannelSamples = %v, want five 1s", got)
	}
	if got := md.Images[1].ChannelSamples; len(got) != 1 || got[0] != 3 {
		t.Errorf("thumbnail ChannelSamples = %v, want [3]", got)
	}
}

// <Channel Color> is RGBA, red in the top byte, written as a signed int;
// <TiffData> attributes take the OME-TIFF defaults; "Overview" and "Label"
// classify as associated images whatever their case.
func TestParseLuCaChannels(t *testing.T) {
	md, err := parseOMEMetadata(lucaXML)
	if err != nil {
		t.Fatal(err)
	}
	m := md.Images[0]
	want := []wsireader.RGB{{R: 0, G: 0, B: 255}, {R: 0, G: 255, B: 0}, {R: 255, G: 255, B: 0}, {R: 255, G: 128, B: 0}, {R: 255, G: 0, B: 0}}
	for c, w := range want {
		if got := m.ChannelColors[c]; got == nil || *got != w {
			t.Errorf("channel %d (%s) color %v, want %v", c, m.ChannelNames[c], got, w)
		}
	}
	if md.Images[1].ChannelColors[0] != nil {
		t.Errorf("thumbnail channel color %v, want nil (no Color attribute)", md.Images[1].ChannelColors[0])
	}
	if m.DimensionOrder != "XYCZT" || m.SignificantBits != 8 {
		t.Errorf("DimensionOrder %q SignificantBits %d", m.DimensionOrder, m.SignificantBits)
	}
	if got, w := m.TiffData[0], (OMETiffData{IFD: 0, PlaneCount: 1, UUID: "urn:uuid:911813B9-df1a-51a7-8f06-1c215e3a49d4"}); got != w {
		t.Errorf("TiffData[0] = %+v, want %+v", got, w)
	}
	if got, w := m.TiffData[3], (OMETiffData{IFD: 3, FirstC: 3, PlaneCount: 1}); got != w {
		t.Errorf("TiffData[3] = %+v, want %+v", got, w)
	}
	cls, err := classifyImages(md.Images)
	if err != nil {
		t.Fatal(err)
	}
	if w := (omeClassification{LevelImages: []int{0}, Thumbnail: 1, Macro: 2, Label: 3}); !reflect.DeepEqual(cls, w) {
		t.Errorf("classification %+v, want %+v", cls, w)
	}
	for in, w := range map[string]*wsireader.RGB{
		"4278190335": {R: 255, G: 0, B: 0}, // the same red, written unsigned
		"-1":         {R: 255, G: 255, B: 255},
		"":           nil,
		"red":        nil,
		"4294967296": nil,
	} {
		got := parseOMEColor(in)
		if (got == nil) != (w == nil) || (got != nil && *got != *w) {
			t.Errorf("parseOMEColor(%q) = %v, want %v", in, got, w)
		}
	}
}

// planeCounts counts channel planes from the base directory's samples per
// pixel; brightfield RGB is one plane however <Channel> describes it.
func TestPlaneCounts(t *testing.T) {
	for _, c := range []struct {
		name    string
		m       OMEImage
		spp     int
		c, z, t int
	}{
		{"brightfield RGB, one 3-sample Channel", OMEImage{SizeC: 3, SizeZ: 1, SizeT: 1, Channels: 1}, 3, 1, 1, 1},
		{"CMU-1-Small-Region: three 1-sample Channels, one RGB directory", OMEImage{SizeC: 3, SizeZ: 1, SizeT: 1, Channels: 3}, 3, 1, 1, 1},
		{"no Channel elements", OMEImage{SizeC: 3}, 3, 1, 1, 1},
		{"LuCa-7color", OMEImage{SizeC: 5, SizeZ: 1, SizeT: 1, Channels: 5}, 1, 5, 1, 1},
		{"retina_large", OMEImage{SizeC: 2, SizeZ: 64, SizeT: 1, Channels: 2}, 1, 2, 64, 1},
		{"two RGB channel planes", OMEImage{SizeC: 6, Channels: 2}, 3, 2, 1, 1},
	} {
		if gc, gz, gt := planeCounts(c.m, c.spp); gc != c.c || gz != c.z || gt != c.t {
			t.Errorf("%s: planeCounts = %d, %d, %d; want %d, %d, %d", c.name, gc, gz, gt, c.c, c.z, c.t)
		}
	}
}

// imagePlanes maps (channel, focal plane) planes to directories through
// TiffData, listed by channel then focal plane, and refuses what wsireader
// can't read yet with ErrUnsupportedFormat and a message naming it.
func TestImagePlanes(t *testing.T) {
	const root = "urn:uuid:911813b9-df1a-51a7-8f06-1c215e3a49d4"
	luca, err := parseOMEMetadata(lucaXML)
	if err != nil {
		t.Fatal(err)
	}
	td := func(tds ...OMETiffData) []OMETiffData { return tds }
	for _, c := range []struct {
		name string
		m    OMEImage
		spp  int
		want []int  // each plane's directory, by (c, z); nil: refused
		msg  string // the refusal names this
	}{
		{"LuCa-7color", luca.Images[0], 1, []int{0, 1, 2, 3, 4}, ""},
		{"one TiffData with a PlaneCount (XT375's layout)", OMEImage{SizeC: 3, Type: "uint8", TiffData: td(OMETiffData{IFD: 2, PlaneCount: 3})}, 1, []int{2, 3, 4}, ""},
		{"a lone TiffData without IFD or PlaneCount covers every plane", OMEImage{SizeC: 3, TiffData: td(OMETiffData{})}, 1, []int{0, 1, 2}, ""},
		{"an IFD without PlaneCount is one plane", OMEImage{SizeC: 3, TiffData: td(OMETiffData{IFD: 0, PlaneCount: 1})}, 1, nil, "no <TiffData> gives channel 1's directory"},
		// retina_large's layout: XYZCT, one TiffData per plane.
		{"Z after C (XYZCT)", OMEImage{SizeC: 2, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 0.2, DimensionOrder: "XYZCT", TiffData: td(OMETiffData{})}, 1, []int{0, 1, 2, 3, 4, 5}, ""},
		// plane = c + 2·z, so channel 0's planes are directories 0, 2, 4.
		{"C fastest (XYCZT)", OMEImage{SizeC: 2, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 0.2, DimensionOrder: "XYCZT", TiffData: td(OMETiffData{})}, 1, []int{0, 2, 4, 1, 3, 5}, ""},
		{"one channel, Z only, no DimensionOrder", OMEImage{SizeC: 1, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, TiffData: td(OMETiffData{IFD: 4})}, 1, []int{4, 5, 6}, ""},
		// Without PhysicalSizeZ the planes open, spacing unknown (#125).
		{"Z without PhysicalSizeZ", OMEImage{SizeC: 2, SizeZ: 3, DimensionOrder: "XYZCT", Type: "uint8", TiffData: td(OMETiffData{})}, 1, []int{0, 1, 2, 3, 4, 5}, ""},
		{"C × Z without DimensionOrder", OMEImage{SizeC: 2, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 0.2, TiffData: td(OMETiffData{})}, 1, nil, "2 channels × 3 focal planes without a DimensionOrder"},
		// RGB focal planes, one 3-sample directory each, read since #122.
		{"RGB focal planes", OMEImage{SizeC: 3, SizeZ: 4, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, TiffData: td(OMETiffData{})}, 3, []int{0, 1, 2, 3}, ""},
		{"RGBA focal planes", OMEImage{SizeC: 4, SizeZ: 4, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, TiffData: td(OMETiffData{})}, 4, nil, "4 focal planes of 4 samples each"},
		{"RGB focal planes without PhysicalSizeZ", OMEImage{SizeC: 3, SizeZ: 4, TiffData: td(OMETiffData{})}, 3, []int{0, 1, 2, 3}, ""},
		{"a focal plane without a directory", OMEImage{SizeC: 1, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, TiffData: td(OMETiffData{IFD: 0, PlaneCount: 1})}, 1, nil, "no <TiffData> gives focal plane 1's directory"},
		{"Z without a finite PhysicalSizeZ", OMEImage{SizeC: 1, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: math.NaN(), TiffData: td(OMETiffData{})}, 1, nil, "3 focal planes without a finite, positive PhysicalSizeZ"},
		{"Z with PhysicalSizeZ 0", OMEImage{SizeC: 1, SizeZ: 3, PhysicalSizeZGiven: true, TiffData: td(OMETiffData{})}, 1, nil, "3 focal planes without a finite, positive PhysicalSizeZ"},
		{"Z in a unit not converted", OMEImage{SizeC: 1, SizeZ: 3, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, PhysicalSizeZUnit: "pixel", TiffData: td(OMETiffData{})}, 1, nil, `3 focal planes with PhysicalSizeZUnit "pixel"`},
		{"more planes than directories", OMEImage{SizeC: 2, SizeZ: 501, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, DimensionOrder: "XYZCT", TiffData: td(OMETiffData{})}, 1, nil, "2 channels × 501 focal planes × 1 time points, but the file has 1000 directories"},
		{"a plane count that overflows", OMEImage{SizeC: 1 << 40, SizeZ: 1 << 40, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, DimensionOrder: "XYZCT", TiffData: td(OMETiffData{})}, 1, nil, "but the file has 1000 directories"},
		{"an RGB time series names no focal planes", OMEImage{SizeC: 3, SizeT: 2}, 3, nil, "2 time points: wsireader has no time axis"},
		{"a (C, Z) plane without a directory", OMEImage{SizeC: 2, SizeZ: 2, PhysicalSizeZGiven: true, PhysicalSizeZ: 1, DimensionOrder: "XYZCT", TiffData: td(OMETiffData{IFD: 0, PlaneCount: 3})}, 1, nil, "no <TiffData> gives channel 1 focal plane 1's directory"},
		{"XT375 (uint16)", OMEImage{Name: "Image0", SizeC: 22, SizeZ: 1, SizeT: 1, Type: "uint16", TiffData: td(OMETiffData{PlaneCount: 22})}, 1, []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21}, ""},
		{"time series", OMEImage{SizeC: 2, SizeT: 3, Type: "uint8"}, 1, nil, "3 time points: wsireader has no time axis"},
		{"float channels", OMEImage{SizeC: 2, Type: "float"}, 1, nil, "float channels: pixel type not supported"},
		{"two RGB channel planes", OMEImage{SizeC: 6, Type: "uint8"}, 3, nil, "2 channels of 3 samples each"},
		{"planes in another file", OMEImage{SizeC: 2, TiffData: td(OMETiffData{UUID: "urn:uuid:other"})}, 1, nil, "multi-file OME-TIFF not supported"},
		{"FirstC past SizeC", OMEImage{SizeC: 2, TiffData: td(OMETiffData{FirstC: 2})}, 1, nil, "FirstC=2"},
		{"bad DimensionOrder", OMEImage{SizeC: 2, DimensionOrder: "XYCCT", TiffData: td(OMETiffData{})}, 1, nil, "DimensionOrder"},
	} {
		c.m.SizeZ, c.m.SizeT = max(c.m.SizeZ, 1), max(c.m.SizeT, 1)
		nc, nz, nt := planeCounts(c.m, c.spp)
		planes, err := imagePlanes(c.m, 0, c.spp, nc, nz, nt, root, 1000)
		var got []int
		for k, pd := range planes {
			got = append(got, pd.dir)
			if pd.c != k/nz || pd.z != k%nz {
				t.Errorf("%s: plane %d is (c=%d, z=%d), want (%d, %d)", c.name, k, pd.c, pd.z, k/nz, k%nz)
			}
		}
		switch {
		case c.want != nil && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != nil && !reflect.DeepEqual(got, c.want):
			t.Errorf("%s: dirs %v, want %v", c.name, got, c.want)
		case c.want == nil && (err == nil || !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), c.msg)):
			t.Errorf("%s: err = %v, want an ErrUnsupportedFormat naming %q", c.name, err, c.msg)
		}
	}
}

// planeDirs numbers planes in DimensionOrder after X and Y, first letter
// fastest, so the same TiffData lands on different planes in XYCZT and
// XYZCT.
func TestPlaneDirsOrder(t *testing.T) {
	td := []OMETiffData{{FirstC: 1, IFD: 10, PlaneCount: 2}}
	for order, want := range map[string][]int{
		// plane = c + 2·z: (c1,z0) is plane 1, (c0,z1) plane 2.
		"XYCZT": {-1, 10, 11, -1, -1, -1},
		// plane = z + 3·c: (c1,z0) is plane 3.
		"XYZCT": {-1, -1, -1, 10, 11, -1},
	} {
		got, err := planeDirs(OMEImage{DimensionOrder: order, TiffData: td}, 2, 3, 1)
		if err != nil {
			t.Fatalf("%s: %v", order, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: dirs %v, want %v", order, got, want)
		}
	}
	// A later TiffData overrides an earlier one, as tifffile assigns them.
	got, err := planeDirs(OMEImage{TiffData: []OMETiffData{{PlaneCount: 0}, {FirstC: 1, IFD: 7, PlaneCount: 1}}}, 3, 1, 1)
	if err != nil || !reflect.DeepEqual(got, []int{0, 7, 2}) {
		t.Errorf("override: dirs %v, %v; want [0 7 2]", got, err)
	}
}

// channelsOf takes BitsStored from SignificantBits when it fits the
// directories' bits, else the directories' bits; a 16-bit channel claiming
// 8 or fewer significant bits is refused (it would read as Gray8).
func TestChannelsOfBits(t *testing.T) {
	for _, c := range []struct {
		sb, bits, want int // want 0: refused
	}{
		{0, 8, 8}, {8, 8, 8}, {6, 8, 6}, {12, 8, 8},
		{0, 16, 16}, {16, 16, 16}, {12, 16, 12}, {20, 16, 16},
		{8, 16, 0}, {1, 16, 0},
	} {
		chans, err := channelsOf(OMEImage{SignificantBits: c.sb, ChannelNames: []string{"a", "b"}}, 2, c.bits)
		switch {
		case c.want == 0 && (err == nil || !strings.Contains(err.Error(), "in 16-bit channels: not supported until a sample needs it")):
			t.Errorf("SignificantBits %d, %d bits: err = %v, want a refusal", c.sb, c.bits, err)
		case c.want != 0 && err != nil:
			t.Errorf("SignificantBits %d, %d bits: %v", c.sb, c.bits, err)
		case c.want != 0 && (len(chans) != 2 || chans[1].BitsStored != c.want || chans[1].Samples != 1 || chans[1].Name != "b"):
			t.Errorf("SignificantBits %d, %d bits: channels %+v, want BitsStored %d", c.sb, c.bits, chans, c.want)
		}
	}
}
