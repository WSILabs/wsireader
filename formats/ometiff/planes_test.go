package ometiff

import (
	"errors"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// lucaXML has the shape of LuCa-7color_Scan1.ome.tiff's OME-XML (Bio-Formats
// 6.0.0-rc1): a 5-channel image whose planes take IFDs 0-4, then RGB
// associated images at IFDs 5-7, named as that file names them.
const lucaXML = `<?xml version="1.0" encoding="UTF-8"?>
<OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06" Creator="OME Bio-Formats 6.0.0-rc1">
 <Image ID="Image:0" Name="resolution #1"><Pixels SizeX="24960" SizeY="34560" SizeC="5" SizeZ="1" SizeT="1" Type="uint8" DimensionOrder="XYCZT">
  <Channel ID="Channel:0:0" Name="DAPI" SamplesPerPixel="1"/><Channel ID="Channel:0:1" Name="FITC" SamplesPerPixel="1"/>
  <Channel ID="Channel:0:2" Name="CY3" SamplesPerPixel="1"/><Channel ID="Channel:0:3" Name="Texas Red" SamplesPerPixel="1"/>
  <Channel ID="Channel:0:4" Name="CY5" SamplesPerPixel="1"/>
  <TiffData FirstC="0" IFD="0" PlaneCount="1"/><TiffData FirstC="1" IFD="1" PlaneCount="1"/><TiffData FirstC="2" IFD="2" PlaneCount="1"/>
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

// A main image stored as more than one plane is refused with
// ErrUnsupportedFormat and a message naming what it has. Channel planes
// come from the base directory's samples per pixel (spp): brightfield RGB
// is one 3-sample directory however the <Channel> list describes it.
func TestCheckSinglePlane(t *testing.T) {
	for _, c := range []struct {
		name string
		m    OMEImage
		spp  int
		want string // "" = accepted
	}{
		{"brightfield RGB, one 3-sample Channel", OMEImage{SizeC: 3, SizeZ: 1, SizeT: 1, Channels: 1, ChannelSamples: []int{3}}, 3, ""},
		{"CMU-1-Small-Region: three 1-sample Channels, one RGB directory", OMEImage{SizeC: 3, SizeZ: 1, SizeT: 1, Channels: 3, ChannelSamples: []int{1, 1, 1}}, 3, ""},
		{"no Channel elements", OMEImage{SizeC: 3}, 3, ""},
		{"LuCa-7color", OMEImage{Name: "resolution #1", SizeC: 5, SizeZ: 1, SizeT: 1, Channels: 5}, 1, "5 channels stored as separate planes"},
		{"retina_large", OMEImage{SizeC: 2, SizeZ: 64, SizeT: 1, Channels: 2}, 1, "2 channels stored as separate planes, 64 focal planes"},
		{"RGB Z-stack", OMEImage{SizeC: 3, SizeZ: 5, Channels: 1}, 3, "5 focal planes"},
		{"time series", OMEImage{SizeC: 1, SizeT: 3, Channels: 1}, 1, "3 time points"},
	} {
		err := checkSinglePlane(c.m, 0, c.spp)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.want != "" && (err == nil || !errors.Is(err, wsireader.ErrUnsupportedFormat) || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want an ErrUnsupportedFormat naming %q", c.name, err, c.want)
		}
	}
}
