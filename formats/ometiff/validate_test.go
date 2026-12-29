package ometiff_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/testutil/archivetest"
)

// Validate warns about OME-TIFF levels stored in a codec OME-TIFF doesn't
// define (#198): wsitools' archives written with --allow-nonconformant,
// which OpenSlide and Bio-Formats refuse.

// codecNames are the TIFF Compression codes Validate flags in an OME-TIFF,
// named as its message names them.
var codecNames = map[uint32]string{50001: "WebP", 50002: "JPEG XL", 60001: "AVIF", 60003: "HTJ2K"}

// codecCompression is the Compression each of those codes reads as.
var codecCompression = map[uint32]wsireader.Compression{
	50001: wsireader.CompressionWebP,
	50002: wsireader.CompressionJPEGXL,
	60001: wsireader.CompressionAVIF,
	60003: wsireader.CompressionHTJ2K,
}

// omeXML is an OME document of RGB Images, one for each of names, the
// Image k of z[k] focal planes 1 µm apart in the top-level directories
// from ifd[k] on, each 512×256.
func omeXML(names []string, z, ifd []int) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><OME xmlns="http://www.openmicroscopy.org/Schemas/OME/2016-06">`)
	for k, name := range names {
		fmt.Fprintf(&b, `<Image ID="Image:%d" Name="%s"><Pixels ID="Pixels:%d" DimensionOrder="XYCZT" Type="uint8" Interleaved="true"`+
			` SizeX="512" SizeY="256" SizeC="3" SizeZ="%d" SizeT="1" PhysicalSizeX="0.5" PhysicalSizeY="0.5" PhysicalSizeZ="1">`+
			`<Channel ID="Channel:%d:0" SamplesPerPixel="3"/>`+
			`<TiffData FirstC="0" FirstT="0" FirstZ="0" IFD="%d" PlaneCount="%d"/></Pixels></Image>`,
			k, name, k, z[k], k, ifd[k], z[k])
	}
	b.WriteString(`</OME>`)
	return b.String()
}

// omePlane is one plane's directory: level 0 (512×256) under TIFF
// Compression code l0 with desc as its ImageDescription, and level 1
// (256×128) under l1 as its SubIFD. Validate reads no tile, so every tile
// is the same JPEG XL codestream whatever the code.
func omePlane(t *testing.T, desc string, l0, l1 uint32) testutil.TIFFDir {
	tile := archivetest.JXLTile(t)
	d := archivetest.Level(512, 256, l0, desc, tile)
	d.SubIFDs = []testutil.TIFFDir{archivetest.Level(256, 128, l1, "", tile)}
	return d
}

func nonstandard(rep *wsireader.Report) []wsireader.Finding {
	var out []wsireader.Finding
	for _, f := range rep.Findings {
		if f.Code == wsireader.CheckNonstandardCompression {
			out = append(out, f)
		}
	}
	return out
}

func wantMessage(level int, code uint32) string {
	return fmt.Sprintf("level %d is stored as %s (TIFF compression %d), which OME-TIFF doesn't define; other OME-TIFF readers, OpenSlide and Bio-Formats among them, can't read it",
		level, codecNames[code], code)
}

func writeTemp(t *testing.T, file []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "archive.ome.tiff")
	if err := os.WriteFile(path, file, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestValidateNonstandardCompression: two single-plane pyramids of two
// levels, pyramid 0's level 0 and pyramid 1's level 1 in one of the four
// codes, the other levels JPEG. Each flagged level gets one Warning at the
// Slide's pyramid and level index, through ValidateFile, which finds the
// OME-TIFF reader's hook behind OpenFile's wrapper. Warnings leave the
// report OK.
func TestValidateNonstandardCompression(t *testing.T) {
	for code := range codecNames {
		t.Run(codecNames[code], func(t *testing.T) {
			desc := omeXML([]string{"first", "second"}, []int{1, 1}, []int{0, 1})
			path := writeTemp(t, testutil.BuildTIFF([]testutil.TIFFDir{
				omePlane(t, desc, code, 7),
				omePlane(t, "", 7, code),
			}))
			rep, err := wsireader.ValidateFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Format != wsireader.FormatOMETIFF {
				t.Fatalf("Format = %v, want OME-TIFF; findings %+v", rep.Format, rep.Findings)
			}
			got := nonstandard(rep)
			want := []wsireader.Finding{
				{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(0, code), Pyramid: 0, Level: 0, Count: 1},
				{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(1, code), Pyramid: 1, Level: 1, Count: 1},
			}
			if len(got) != len(want) {
				t.Fatalf("findings %+v, want %+v", got, want)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Errorf("finding %d = %+v\nwant %+v", i, got[i], want[i])
				}
			}
			if !rep.OK() {
				t.Errorf("OK() = false; findings %+v", rep.Findings)
			}

			// The flagged levels are the ones reading as the codec.
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if len(s.Pyramids()) != 2 {
				t.Fatalf("%d pyramids, want 2", len(s.Pyramids()))
			}
			for p, pyr := range s.Pyramids() {
				for l, lv := range pyr.Planes[0].Levels {
					want := wsireader.CompressionJPEG
					if p == l {
						want = codecCompression[code]
					}
					if lv.Compression != want {
						t.Errorf("pyramid %d level %d: %v, want %v", p, l, lv.Compression, want)
					}
				}
			}
		})
	}
}

// TestValidateNonstandardCompressionPlanes: an RGB Z-stack, three focal
// planes in one pyramid, both levels of every plane in JPEG XL. Each level
// is flagged once per plane, rolled up into one finding whose Count is the
// number of planes.
func TestValidateNonstandardCompressionPlanes(t *testing.T) {
	desc := omeXML([]string{"VOLUME"}, []int{3}, []int{0})
	file := testutil.BuildTIFF([]testutil.TIFFDir{
		omePlane(t, desc, 50002, 50002),
		omePlane(t, "", 50002, 50002),
		omePlane(t, "", 50002, 50002),
	})
	s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if pyrs := s.Pyramids(); len(pyrs) != 1 || len(pyrs[0].Planes) != 3 || pyrs[0].LevelCount() != 2 {
		t.Fatalf("pyramids %d, want 1 of 3 planes and 2 levels", len(pyrs))
	}
	rep := s.Validate()
	got := nonstandard(rep)
	const planes = "; Count is the number of planes where it is"
	want := []wsireader.Finding{
		{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(0, 50002) + planes, Pyramid: 0, Level: 0, Count: 3},
		{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(1, 50002) + planes, Pyramid: 0, Level: 1, Count: 3},
	}
	if len(got) != len(want) {
		t.Fatalf("findings %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d = %+v\nwant %+v", i, got[i], want[i])
		}
	}
	if !rep.OK() {
		t.Errorf("OK() = false; findings %+v", rep.Findings)
	}
}

// TestValidateStandardCompression: JPEG, LZW and Deflate levels aren't
// flagged.
func TestValidateStandardCompression(t *testing.T) {
	desc := omeXML([]string{"first"}, []int{1}, []int{0})
	for _, code := range []uint32{7, 5, 8} {
		file := testutil.BuildTIFF([]testutil.TIFFDir{omePlane(t, desc, code, code)})
		rep, err := wsireader.Validate(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		if rep.Format != wsireader.FormatOMETIFF {
			t.Fatalf("code %d: Format = %v, want OME-TIFF; findings %+v", code, rep.Format, rep.Findings)
		}
		if got := nonstandard(rep); len(got) != 0 {
			t.Errorf("code %d: %+v, want no nonstandard-compression finding", code, got)
		}
	}
}
