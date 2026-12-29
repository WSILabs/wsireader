package svs_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/testutil"
	"github.com/wsilabs/wsireader/internal/testutil/archivetest"
)

// Validate warns about SVS levels stored in a codec SVS doesn't define
// (#198): wsitools' archives written with --allow-nonconformant, which
// OpenSlide and Bio-Formats refuse.

// codecNames are the TIFF Compression codes Validate flags in an SVS, named
// as its message names them.
var codecNames = map[uint32]string{50001: "WebP", 50002: "JPEG XL", 60001: "AVIF", 60003: "HTJ2K"}

// svsArchive is an SVS of three levels (512×256, 256×128 and 128×64)
// stored under the TIFF Compression codes comps, with a JPEG thumbnail
// after level 0 as Aperio writes it, so level k > 0 is page k + 1. Validate
// reads no tile, so every tile is the same JPEG XL codestream whatever the
// code.
func svsArchive(t *testing.T, comps [3]uint32) []byte {
	t.Helper()
	const banner = "Aperio Image Library v12.0.15\r\n"
	const meta = "|AppMag = 20|MPP = 0.4990"
	tile := archivetest.JXLTile(t)
	thumb := testutil.TIFFDir{Tags: []testutil.TIFFTag{
		{Num: 256, Type: 3, Vals: []uint32{64}},
		{Num: 257, Type: 3, Vals: []uint32{32}},
		{Num: 258, Type: 3, Vals: []uint32{8, 8, 8}},
		{Num: 259, Type: 3, Vals: []uint32{7}},
		{Num: 262, Type: 3, Vals: []uint32{6}},
		{Num: 270, Type: 2, Str: banner + "512x256 -> 64x32 - " + meta},
		{Num: 277, Type: 3, Vals: []uint32{3}},
		{Num: 278, Type: 3, Vals: []uint32{32}},
		{Num: 284, Type: 3, Vals: []uint32{1}},
	}, Data: [][]byte{testutil.JPEG(t, 64, 32, 1)}, Strips: true}
	return testutil.BuildTIFF([]testutil.TIFFDir{
		archivetest.Level(512, 256, comps[0], banner+"512x256 [0,0 512x256] (256x256) JPEG/RGB Q=70"+meta, tile),
		thumb,
		archivetest.Level(256, 128, comps[1], banner+"512x256 -> 256x128 - "+meta, tile),
		archivetest.Level(128, 64, comps[2], banner+"512x256 -> 128x64 - "+meta, tile),
	})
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
	return fmt.Sprintf("level %d is stored as %s (TIFF compression %d), which SVS doesn't define; other SVS readers, OpenSlide and Bio-Formats among them, can't read it",
		level, codecNames[code], code)
}

// TestValidateNonstandardCompression: each of the four codes, on every
// level, gives one Warning per level through ValidateFile, which finds the
// SVS reader's hook behind OpenFile's wrapper. Warnings leave the report OK.
func TestValidateNonstandardCompression(t *testing.T) {
	for code := range codecNames {
		t.Run(codecNames[code], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "archive.svs")
			if err := os.WriteFile(path, svsArchive(t, [3]uint32{code, code, code}), 0o644); err != nil {
				t.Fatal(err)
			}
			rep, err := wsireader.ValidateFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if rep.Format != wsireader.FormatSVS {
				t.Fatalf("Format = %v, want SVS; findings %+v", rep.Format, rep.Findings)
			}
			got := nonstandard(rep)
			if len(got) != 3 {
				t.Fatalf("%d nonstandard-compression findings, want 3: %+v", len(got), rep.Findings)
			}
			for i, f := range got {
				want := wsireader.Finding{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression,
					Message: wantMessage(i, code), Pyramid: 0, Level: i, Count: 1}
				if f != want {
					t.Errorf("finding %d = %+v\nwant %+v", i, f, want)
				}
			}
			if !rep.OK() {
				t.Errorf("OK() = false; findings %+v", rep.Findings)
			}
		})
	}
}

// TestValidateNonstandardCompressionSomeLevels: only the levels stored in
// such a codec are flagged, at the Slide's level index (not the page's: the
// thumbnail is page 1). Slide.Validate on a Slide opened from bytes.
func TestValidateNonstandardCompressionSomeLevels(t *testing.T) {
	file := svsArchive(t, [3]uint32{7, 50002, 60003})
	s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if a := s.AssociatedImages(); len(s.Default().Levels) != 3 || len(a) != 1 || a[0].Type() != wsireader.AssociatedThumbnail {
		t.Fatalf("%d levels, %d associated images; want 3 and the thumbnail", len(s.Default().Levels), len(a))
	}
	rep := s.Validate()
	got := nonstandard(rep)
	want := []wsireader.Finding{
		{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(1, 50002), Pyramid: 0, Level: 1, Count: 1},
		{Severity: wsireader.Warning, Code: wsireader.CheckNonstandardCompression, Message: wantMessage(2, 60003), Pyramid: 0, Level: 2, Count: 1},
	}
	if len(got) != len(want) {
		t.Fatalf("findings %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("finding %d = %+v\nwant %+v", i, got[i], want[i])
		}
	}
	// The flagged levels are the ones reading as those codecs.
	for _, c := range []struct {
		level int
		want  wsireader.Compression
	}{{0, wsireader.CompressionJPEG}, {1, wsireader.CompressionJPEGXL}, {2, wsireader.CompressionHTJ2K}} {
		l, err := s.Default().Level(c.level)
		if err != nil || l.Compression != c.want {
			t.Errorf("level %d: %v, %v; want %v", c.level, l.Compression, err, c.want)
		}
	}
	if !rep.OK() {
		t.Errorf("OK() = false; findings %+v", rep.Findings)
	}
}

// TestValidateStandardCompression: codes OpenSlide or Bio-Formats read in
// an SVS aren't flagged: JPEG, Deflate (both codes), Aperio's JPEG 2000
// codes, and JPEG 2000 under its registered code 34712, which Bio-Formats
// reads and no known writer uses there.
func TestValidateStandardCompression(t *testing.T) {
	for _, code := range []uint32{7, 8, 32946, 33003, 33005, 34712} {
		file := svsArchive(t, [3]uint32{code, code, code})
		rep, err := wsireader.Validate(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			t.Fatal(err)
		}
		if rep.Format != wsireader.FormatSVS {
			t.Fatalf("code %d: Format = %v, want SVS; findings %+v", code, rep.Format, rep.Findings)
		}
		if got := nonstandard(rep); len(got) != 0 {
			t.Errorf("code %d: %+v, want no nonstandard-compression finding", code, got)
		}
	}
}
