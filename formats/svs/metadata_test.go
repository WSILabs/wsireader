package svs

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
)

func TestDetectWriter(t *testing.T) {
	for _, tc := range []struct {
		name             string
		input            string
		wantManufacturer string
		wantModel        string
		wantSoftwares    []string
	}{
		{
			name:             "Aperio canonical",
			input:            "Aperio Image Library v11.2.1",
			wantManufacturer: "Aperio",
			wantModel:        "",
			wantSoftwares:    []string{"Aperio Image Library v11.2.1"},
		},
		{
			// GT450 DX scans (#182); the banner ends in a space.
			name:             "Aperio GT450 DX (observed)",
			input:            "Aperio Leica Biosystems GT450 DX v1.2.4 ",
			wantManufacturer: "Leica Biosystems",
			wantModel:        "GT450 DX",
			wantSoftwares:    []string{"Aperio Leica Biosystems GT450 DX v1.2.4"},
		},
		{
			// The source of cervix_2x_jpeg.iris.
			name:             "Aperio GT450 (observed)",
			input:            "Aperio Leica Biosystems GT450 v1.0.1",
			wantManufacturer: "Leica Biosystems",
			wantModel:        "GT450",
			wantSoftwares:    []string{"Aperio Leica Biosystems GT450 v1.0.1"},
		},
		{
			name:             "Leica banner without a version",
			input:            "Aperio Leica Biosystems GT450",
			wantManufacturer: "Leica Biosystems",
			wantModel:        "GT450",
			wantSoftwares:    []string{"Aperio Leica Biosystems GT450"},
		},
		{
			name:             "Leica banner with the maker only",
			input:            "Aperio Leica Biosystems",
			wantManufacturer: "Leica Biosystems",
			wantModel:        "",
			wantSoftwares:    []string{"Aperio Leica Biosystems"},
		},
		{
			name:             "Not the Leica banner",
			input:            "Aperio Leica BiosystemsX v1.0",
			wantManufacturer: "",
			wantModel:        "",
			wantSoftwares:    []string{"Aperio Leica BiosystemsX v1.0"},
		},
		{
			// A two-word maker in the comma suffix is split whole too.
			name:             "Comma suffix with Leica Biosystems",
			input:            "Aperio Image, Leica Biosystems GT450",
			wantManufacturer: "Leica Biosystems",
			wantModel:        "GT450",
			wantSoftwares:    []string{"Aperio Image", "Leica Biosystems GT450"},
		},
		{
			name:             "Grundium Ocus (observed)",
			input:            "Aperio Image, Grundium Ocus",
			wantManufacturer: "Grundium",
			wantModel:        "Ocus",
			wantSoftwares:    []string{"Aperio Image", "Grundium Ocus"},
		},
		{
			name:             "Grundium with whitespace",
			input:            "  Aperio Image,  Grundium Ocus  ",
			wantManufacturer: "Grundium",
			wantModel:        "Ocus",
			wantSoftwares:    []string{"Aperio Image", "Grundium Ocus"},
		},
		{
			name:             "Hypothetical multi-word model",
			input:            "Aperio Image, MyVendor Pro 5",
			wantManufacturer: "MyVendor",
			wantModel:        "Pro 5",
			wantSoftwares:    []string{"Aperio Image", "MyVendor Pro 5"},
		},
		{
			name:             "Empty input",
			input:            "",
			wantManufacturer: "",
			wantModel:        "",
			wantSoftwares:    nil,
		},
		{
			name:             "Undetected pattern",
			input:            "SomethingElse v2.0",
			wantManufacturer: "",
			wantModel:        "",
			wantSoftwares:    []string{"SomethingElse v2.0"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DetectWriter(tc.input)
			if got.Manufacturer != tc.wantManufacturer {
				t.Errorf("manufacturer = %q, want %q", got.Manufacturer, tc.wantManufacturer)
			}
			if got.Model != tc.wantModel {
				t.Errorf("model = %q, want %q", got.Model, tc.wantModel)
			}
			if !slices.Equal(got.Softwares, tc.wantSoftwares) {
				t.Errorf("softwares = %v, want %v", got.Softwares, tc.wantSoftwares)
			}
		})
	}
}

func TestParseDescription(t *testing.T) {
	desc := "Aperio Image Library v11.2.1\n" +
		"46000x32914 [0,100 46000x32714] (240x240) JPEG/RGB Q=30|" +
		"AppMag = 20|MPP = 0.4990|Date = 02/02/2017|Time = 11:22:33|" +
		"ScanScope ID = SS1234|Filename = CMU-1"

	md, err := parseDescription(desc)
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	if md.Magnification != 20 {
		t.Errorf("Magnification: got %v, want 20", md.Magnification)
	}
	if md.MPP != 0.499 {
		t.Errorf("MPP: got %v, want 0.499", md.MPP)
	}
	if md.ScannerSerial != "SS1234" {
		t.Errorf("ScannerSerial: got %q, want SS1234", md.ScannerSerial)
	}
	if md.SoftwareLine != "Aperio Image Library v11.2.1" {
		t.Errorf("SoftwareLine: got %q", md.SoftwareLine)
	}
	want := time.Date(2017, 2, 2, 11, 22, 33, 0, time.UTC)
	if !md.AcquisitionDateTime.Equal(want) {
		t.Errorf("AcquisitionDateTime: got %v, want %v", md.AcquisitionDateTime, want)
	}
}

func TestParseDescriptionMissingFields(t *testing.T) {
	md, err := parseDescription("Aperio Image Library v11.2.1\n256x256 (16x16) JPEG/RGB")
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	if md.Magnification != 0 || md.MPP != 0 || md.ScannerSerial != "" {
		t.Errorf("expected zero values for missing fields, got %+v", md)
	}
}

func TestParseDescriptionRejectsNonAperio(t *testing.T) {
	_, err := parseDescription("Hamamatsu Ndpi\n...")
	if err == nil {
		t.Fatal("expected error on non-Aperio description")
	}
}

func TestParseDescriptionRejectsGarbageAppMag(t *testing.T) {
	desc := "Aperio Image Library v1.0\n1x1 (1x1)|AppMag = notanumber"
	_, err := parseDescription(desc)
	if err == nil {
		t.Fatal("expected error on garbage AppMag")
	}
}

func TestParseDescriptionRejectsGarbageMPP(t *testing.T) {
	desc := "Aperio Image Library v1.0\n1x1 (1x1)|MPP = not_a_float"
	_, err := parseDescription(desc)
	if err == nil {
		t.Fatal("expected error on garbage MPP")
	}
}

// TestParseDescriptionTimeZone: a recorded "Time Zone" gives the wall clock
// its offset (#186); without one the wall clock is UTC, as before.
func TestParseDescriptionTimeZone(t *testing.T) {
	for _, c := range []struct {
		name, tz string
		want     time.Time
	}{
		// 239551.svs (Aperio Image Library v10.2.41).
		{"colon", "|Time Zone = GMT-05:00", time.Date(2012, 1, 3, 12, 40, 53, 0, time.FixedZone("", -5*3600))},
		// GT450 DX v1.2.4 scans.
		{"no colon", "|Time Zone = GMT+0200", time.Date(2012, 1, 3, 12, 40, 53, 0, time.FixedZone("", 2*3600))},
		{"none", "", time.Date(2012, 1, 3, 12, 40, 53, 0, time.UTC)},
		{"unparseable", "|Time Zone = Eastern", time.Date(2012, 1, 3, 12, 40, 53, 0, time.UTC)},
	} {
		t.Run(c.name, func(t *testing.T) {
			md, err := parseDescription("Aperio Image Library v10.2.41\r\n24480x8115 [0,100 23999x8015] (240x240) JPEG/RGB Q=70|AppMag = 20|Date = 01/03/12|Time = 12:40:53" + c.tz + "|MPP = 0.4967")
			if err != nil {
				t.Fatal(err)
			}
			got := md.AcquisitionDateTime
			_, gotOff := got.Zone()
			_, wantOff := c.want.Zone()
			if !got.Equal(c.want) || gotOff != wantOff {
				t.Errorf("AcquisitionDateTime %v, want %v", got, c.want)
			}
			if h, m, s := got.Clock(); h != 12 || m != 40 || s != 53 {
				t.Errorf("wall clock %02d:%02d:%02d, want 12:40:53", h, m, s)
			}
		})
	}
}

func TestParseAperioTimeZone(t *testing.T) {
	for _, c := range []struct {
		s   string
		off int
		ok  bool
	}{
		{"GMT-05:00", -5 * 3600, true},
		{"GMT+0200", 2 * 3600, true},
		{"GMT+00:00", 0, true},
		{" GMT+0530 ", 5*3600 + 30*60, true},
		{"GMT+14:00", 14 * 3600, true},
		{"GMT-12:00", -12 * 3600, true},
		{"GMT", 0, false},
		{"GMT+2", 0, false},
		{"GMT+02", 0, false},
		{"GMT+14:30", 0, false},
		{"GMT+15:00", 0, false},
		{"GMT+02:60", 0, false},
		{"GMT+0a00", 0, false},
		{"GMT++200", 0, false},
		{"GMT+02:00:00", 0, false},
		{"UTC+02:00", 0, false},
		{"gmt+0200", 0, false},
		{"", 0, false},
	} {
		off, ok := parseAperioTimeZone(c.s)
		if ok != c.ok || (ok && off != c.off) {
			t.Errorf("parseAperioTimeZone(%q) = %d, %v; want %d, %v", c.s, off, ok, c.off, c.ok)
		}
	}
}

func TestParseDescriptionTwoDigitYear(t *testing.T) {
	// Real-world Aperio slides (CMU-1-Small-Region.svs, CMU-1.svs, JP2K-33003-1.svs)
	// use two-digit years in Date field.
	desc := "Aperio Image Library v11.2.1\n" +
		"256x256 (16x16) JPEG/RGB|" +
		"Date = 12/29/09|Time = 09:59:15"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	want := time.Date(2009, 12, 29, 9, 59, 15, 0, time.UTC)
	if !md.AcquisitionDateTime.Equal(want) {
		t.Errorf("AcquisitionDateTime: got %v, want %v", md.AcquisitionDateTime, want)
	}
}

func TestParseDescriptionRejectsMalformedDate(t *testing.T) {
	desc := "Aperio Image Library v11.2.1\n1x1 (1x1)|Date = garbage|Time = 09:59:15"
	_, err := parseDescription(desc)
	if err == nil {
		t.Fatal("expected error on malformed date")
	}
}

func TestParseDescriptionTrimsCRLFFromSoftwareLine(t *testing.T) {
	desc := "Aperio Image Library v11.2.1 \r\n46000x32914 [42673,5576 2220x2967] (240x240) JPEG/RGB Q=30"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(md.SoftwareLine, "\r") || strings.HasSuffix(md.SoftwareLine, "\n") {
		t.Errorf("SoftwareLine retains line ending: %q", md.SoftwareLine)
	}
	want := "Aperio Image Library v11.2.1"
	if md.SoftwareLine != want {
		t.Errorf("SoftwareLine: got %q, want %q", md.SoftwareLine, want)
	}
}

// TestParseDescriptionLineEndings exercises every line-ending and
// trailing-whitespace variant we've seen on real Aperio slides plus a
// minimal "no whitespace before newline" case. Each variant must produce
// the same trimmed SoftwareLine. Locks in the L1 fix so future edits to
// parseDescription cannot regress without breaking a test.
func TestParseDescriptionLineEndings(t *testing.T) {
	const wantSoftware = "Aperio v1.0"
	cases := []struct {
		name string
		desc string
	}{
		{
			name: "CRLF",
			desc: "Aperio v1.0 \r\n100x100 [0,0 100x100] (256x256) JPEG/RGB",
		},
		{
			name: "LF only",
			desc: "Aperio v1.0 \n100x100 [0,0 100x100] (256x256) JPEG/RGB",
		},
		{
			name: "trailing whitespace",
			desc: "Aperio v1.0   \n100x100 [0,0 100x100] (256x256) JPEG/RGB",
		},
		{
			name: "no whitespace before newline",
			desc: "Aperio v1.0\n100x100 [0,0 100x100] (256x256) JPEG/RGB",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			md, err := parseDescription(c.desc)
			if err != nil {
				t.Fatal(err)
			}
			if md.SoftwareLine != wantSoftware {
				t.Errorf("SoftwareLine: got %q, want %q", md.SoftwareLine, wantSoftware)
			}
		})
	}
}

// TestParseDescriptionDuplicateKeyLastWins documents the v0.1 parser
// convention for repeated key=value pairs in the Aperio header: the last
// occurrence wins. Locks the convention in so future parser refactors
// cannot silently change semantics.
func TestParseDescriptionDuplicateKeyLastWins(t *testing.T) {
	desc := "Aperio v1.0 \n100x100 [0,0 100x100] (256x256) JPEG/RGB Q=30|MPP = 0.5|MPP = 0.25"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatal(err)
	}
	if md.MPP != 0.25 {
		t.Errorf("duplicate MPP: got %v, want 0.25 (last-wins)", md.MPP)
	}
}

// TestParseDescriptionCrossFormatFields verifies the v0.17 cross-format
// Metadata positions (MicronsPerPixel*, ImageDescription, Properties) are
// populated alongside the SVS-specific fields. Asserts symmetric MPP
// (Aperio reports a single value), the verbatim ImageDescription tag,
// the canonical PropertyUserName slot, and "aperio." vendor passthrough.
func TestParseDescriptionCrossFormatFields(t *testing.T) {
	desc := "Aperio Image Library v11.2.1\n" +
		"46000x32914 [0,100 46000x32714] (240x240) JPEG/RGB Q=30|" +
		"AppMag = 20|MPP = 0.4990|Date = 02/02/2017|Time = 11:22:33|" +
		"ScanScope ID = SS1234|Filename = CMU-1|User = scanner-op-1|" +
		"ICC Profile = ScanScope v1"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	if md.Metadata.MPP.X != 0.499 {
		t.Errorf("MPP.X: got %v, want 0.499", md.Metadata.MPP.X)
	}
	if md.Metadata.MPP.Y != 0.499 {
		t.Errorf("MPP.Y: got %v, want 0.499", md.Metadata.MPP.Y)
	}
	if md.Metadata.MPP.Symmetric() != 0.499 {
		t.Errorf("MPP.Symmetric() (symmetric): got %v, want 0.499", md.Metadata.MPP.Symmetric())
	}
	if md.ImageDescription != desc {
		t.Errorf("ImageDescription: got %q, want verbatim tag", md.ImageDescription)
	}
	if got := md.Properties[wsireader.PropertyUserName]; got != "scanner-op-1" {
		t.Errorf("PropertyUserName: got %q, want scanner-op-1", got)
	}
	if got := md.Properties["aperio.User"]; got != "scanner-op-1" {
		t.Errorf("aperio.User: got %q, want scanner-op-1", got)
	}
	if got := md.Properties["aperio.AppMag"]; got != "20" {
		t.Errorf("aperio.AppMag: got %q, want 20", got)
	}
	if got := md.Properties["aperio.MPP"]; got != "0.4990" {
		t.Errorf("aperio.MPP: got %q, want 0.4990", got)
	}
	if got := md.Properties["aperio.Filename"]; got != "CMU-1" {
		t.Errorf("aperio.Filename: got %q, want CMU-1", got)
	}
	// Key with embedded space round-trips correctly.
	if got := md.Properties["aperio.ICC Profile"]; got != "ScanScope v1" {
		t.Errorf("aperio.ICC Profile: got %q, want ScanScope v1", got)
	}
	// The geometry/codec prelude line that splitKV may capture as a
	// junk "key" must not be surfaced in Properties.
	for k := range md.Properties {
		if strings.ContainsAny(k, "[](),/;\n") {
			t.Errorf("Properties contains junk key %q", k)
		}
	}
}

// TestParseDescriptionAsymmetricMPPNotApplicable documents that Aperio
// only ever reports a single MPP, so MicronsPerPixel is always populated
// (never zero-because-asymmetric) when MPP is present.
func TestParseDescriptionMPPSymmetric(t *testing.T) {
	desc := "Aperio v1.0\n100x100 (256x256) JPEG/RGB Q=30|MPP = 0.25"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatal(err)
	}
	if md.Metadata.MPP.X != 0.25 || md.Metadata.MPP.Y != 0.25 {
		t.Errorf("expected MPP.X=MPP.Y=0.25, got X=%v Y=%v", md.Metadata.MPP.X, md.Metadata.MPP.Y)
	}
	if md.Metadata.MPP.Symmetric() != 0.25 {
		t.Errorf("MPP.Symmetric() = %v, want 0.25", md.Metadata.MPP.Symmetric())
	}
}

// TestParseDescriptionWriterAperioCanonical verifies Writer field
// population for canonical Aperio (v0.20 addition).
func TestParseDescriptionWriterAperioCanonical(t *testing.T) {
	desc := "Aperio Image Library v11.2.1\n" +
		"46000x32914 [0,100 46000x32714] (240x240) JPEG/RGB Q=30|" +
		"AppMag = 20|MPP = 0.4990"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	if md.Writer != "Aperio Image Library v11.2.1" {
		t.Errorf("Writer = %q, want %q", md.Writer, "Aperio Image Library v11.2.1")
	}
}

// TestParseDescriptionWriterGrundum verifies Writer field for Grundium
// (comma-suffix pattern).
func TestParseDescriptionWriterGrundum(t *testing.T) {
	desc := "Aperio Image, Grundium Ocus\n" +
		"100x100 (256x256) JPEG/RGB Q=30"
	md, err := parseDescription(desc)
	if err != nil {
		t.Fatalf("parseDescription: %v", err)
	}
	if md.Writer != "Grundium Ocus" {
		t.Errorf("Writer = %q, want %q", md.Writer, "Grundium Ocus")
	}
}
