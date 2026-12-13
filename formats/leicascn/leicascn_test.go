package leicascn

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/tiff"
)

func TestFactory_Format(t *testing.T) {
	if got := New().Format(); got != wsireader.FormatLeicaSCN {
		t.Errorf("Format() = %v, want %v", got, wsireader.FormatLeicaSCN)
	}
}

func TestFactory_Supports_RealFixtures(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	for _, name := range []string{"Leica-1.scn", "Leica-2.scn", "Leica-Fluorescence-1.scn"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, "scn", name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			tf, err := tiff.Open(f, st.Size())
			if err != nil {
				t.Fatal(err)
			}
			if !New().Supports(tf) {
				t.Errorf("Supports() = false on real SCN fixture %s; want true", name)
			}
		})
	}
}

// TestFactory_Supports_RejectsVendorTIFFs verifies the SCN factory
// declines non-SCN TIFFs. Includes one fixture per vendor format
// where available; skipped when the file isn't on disk.
func TestFactory_Supports_RejectsVendorTIFFs(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	for _, tc := range []struct{ subdir, name string }{
		{"svs", "CMU-1.svs"},
		{"generic-tiff", "CMU-1.tiff"},
		{"ome-tiff", "Leica-1.ome.tiff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, tc.subdir, tc.name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			tf, err := tiff.Open(f, st.Size())
			if err != nil {
				t.Fatal(err)
			}
			if New().Supports(tf) {
				t.Errorf("Supports() = true on non-SCN %s; want false", tc.name)
			}
		})
	}
}

func TestFactory_Open_Leica1(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	path := filepath.Join(dir, "scn", "Leica-1.scn")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not present", path)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	tlr, err := New().Open(tf, &wsireader.Config{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tlr.Close()

	if got := tlr.Format(); got != wsireader.FormatLeicaSCN {
		t.Errorf("Format() = %v, want %v", got, wsireader.FormatLeicaSCN)
	}
	// Leica-1 main scan has 5 pyramid levels.
	if got := len(tlr.Pyramids()[0].Levels); got != 5 {
		t.Errorf("len(Levels) = %d, want 5", got)
	}
	// The overview, then the label synthesized from it (#8).
	if got := len(tlr.AssociatedImages()); got != 2 {
		t.Fatalf("len(Associated()) = %d, want 2", got)
	}
	for i, want := range []wsireader.AssociatedType{wsireader.AssociatedOverview, wsireader.AssociatedLabel} {
		if got := tlr.AssociatedImages()[i].Type(); got != want {
			t.Errorf("Associated[%d].Type() = %q, want %q", i, got, want)
		}
	}
	// SizeC == 1 for brightfield Leica-1.
	if got := tlr.SizeC(); got != 1 {
		t.Errorf("SizeC() = %d, want 1", got)
	}
}

func TestFactory_Open_Fluorescence_SizeC(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	path := filepath.Join(dir, "scn", "Leica-Fluorescence-1.scn")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not present", path)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	tlr, err := New().Open(tf, &wsireader.Config{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer tlr.Close()

	if got := tlr.SizeC(); got != 3 {
		t.Errorf("SizeC() = %d, want 3", got)
	}
	for i, want := range []string{"405|Empty", "L5|Empty", "TX2|Empty"} {
		if got := tlr.ChannelName(i); got != want {
			t.Errorf("ChannelName(%d) = %q, want %q", i, got, want)
		}
	}
	// 2 auxiliaries (brightfield + fluorescence overview), plus one label
	// from the brightfield one (#8).
	if got := len(tlr.AssociatedImages()); got != 3 {
		t.Errorf("len(Associated()) = %d, want 3", got)
	}
}

func TestMetadataOf_Leica1(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	path := filepath.Join(dir, "scn", "Leica-1.scn")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not present", path)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	tf, err := tiff.Open(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	tlr, _ := New().Open(tf, &wsireader.Config{})
	md, ok := MetadataOf(tlr)
	if !ok {
		t.Fatal("MetadataOf returned !ok on a SCN Tiler")
	}
	if md.Barcode != "MDQwNTA2MjlD" {
		t.Errorf("Barcode = %q, want %q", md.Barcode, "MDQwNTA2MjlD")
	}
	if got := len(md.Auxiliaries); got != 1 {
		t.Errorf("Auxiliaries = %d, want 1", got)
	}
	if got := len(md.Regions); got != 1 {
		t.Errorf("Regions = %d, want 1", got)
	}
	if got := md.ScannerManufacturer; got != "Leica" {
		t.Errorf("ScannerManufacturer = %q, want %q", got, "Leica")
	}
	if got := md.ScannerModel; got != "Leica SCN400" {
		t.Errorf("ScannerModel = %q, want %q", got, "Leica SCN400")
	}
	if md.AcquisitionDateTime.IsZero() {
		t.Error("AcquisitionDateTime should be parsed (Leica-1 carries 2011-05-31T09:33:14.31Z)")
	}
	if md.Metadata.Writer == "" {
		t.Error("Writer (v0.20) should be populated from DeviceVersion; got empty")
	}

	// Cross-format Metadata fields populated in v0.17 T6.
	if md.MPP.Symmetric() != 0.5 {
		t.Errorf("MPP.Symmetric() = %v, want 0.5 (Leica-1 is 20× / 500 nm/pixel)", md.MPP.Symmetric())
	}
	if md.MPP.X != 0.5 || md.MPP.Y != 0.5 {
		t.Errorf("MPP{X,Y} = (%v, %v), want (0.5, 0.5)", md.MPP.X, md.MPP.Y)
	}
	if md.Magnification != 20 {
		t.Errorf("Magnification = %v, want 20", md.Magnification)
	}
	if len(md.ImageDescription) == 0 {
		t.Error("ImageDescription should be populated with raw SCN-XML")
	}
	if got := md.Properties["leica.collection.uuid"]; got == "" {
		t.Error("Properties[leica.collection.uuid] should be populated")
	}
	if got := md.Properties["leica.barcode"]; got != "MDQwNTA2MjlD" {
		t.Errorf("Properties[leica.barcode] = %q, want %q", got, "MDQwNTA2MjlD")
	}
	if got := md.Properties["leica.region_count"]; got != "1" {
		t.Errorf("Properties[leica.region_count] = %q, want %q", got, "1")
	}
	if got := md.Properties["leica.illumination_source"]; got != "brightfield" {
		t.Errorf("Properties[leica.illumination_source] = %q, want %q", got, "brightfield")
	}
}

// TestCrossMetadata_AllFixtures verifies the cross-format
// wsireader.Metadata fields populated by v0.17 T6: MPP X/Y +
// SetMPPSymmetric collapse, ImageDescription verbatim, Magnification,
// ScannerManufacturer, ScannerModel, leica.region_count and
// leica.illumination_source Properties — for all 3 fixtures.
func TestCrossMetadata_AllFixtures(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	cases := []struct {
		name              string
		fixture           string
		wantMPP           float64
		wantMag           float64
		wantModel         string
		wantRegionCount   string
		wantIllumination  string
		wantBarcodeNonNil bool
	}{
		{"Leica-1", "Leica-1.scn", 0.5, 20, "Leica SCN400", "1", "brightfield", true},
		// Leica-2: 4 main regions; cross-Metadata reflects region 0.
		// ViewSizeXNm/PixelsSizeX = 9792000/39168 = 250 nm/px → 0.25 µm/px (40×).
		{"Leica-2", "Leica-2.scn", 0.25, 40, "Leica SCN400", "4", "brightfield", false},
		{"Leica-Fluorescence-1", "Leica-Fluorescence-1.scn", 0.5, 20, "Leica SCN400F", "1", "fluorescence", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "scn", tc.fixture)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			tf, err := tiff.Open(f, st.Size())
			if err != nil {
				t.Fatal(err)
			}
			tlr, err := New().Open(tf, &wsireader.Config{})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer tlr.Close()
			md := tlr.Metadata()
			if md.MPP.Symmetric() != tc.wantMPP {
				t.Errorf("MPP.Symmetric() = %v, want %v", md.MPP.Symmetric(), tc.wantMPP)
			}
			if md.MPP.X != tc.wantMPP || md.MPP.Y != tc.wantMPP {
				t.Errorf("MPP{X,Y} = (%v, %v), want (%v, %v)", md.MPP.X, md.MPP.Y, tc.wantMPP, tc.wantMPP)
			}
			if md.Magnification != tc.wantMag {
				t.Errorf("Magnification = %v, want %v", md.Magnification, tc.wantMag)
			}
			if md.ScannerManufacturer != "Leica" {
				t.Errorf("ScannerManufacturer = %q, want %q", md.ScannerManufacturer, "Leica")
			}
			if md.ScannerModel != tc.wantModel {
				t.Errorf("ScannerModel = %q, want %q", md.ScannerModel, tc.wantModel)
			}
			if len(md.ImageDescription) == 0 {
				t.Error("ImageDescription should be populated with raw SCN-XML")
			}
			if got := md.Properties["leica.region_count"]; got != tc.wantRegionCount {
				t.Errorf("Properties[leica.region_count] = %q, want %q", got, tc.wantRegionCount)
			}
			if got := md.Properties["leica.illumination_source"]; got != tc.wantIllumination {
				t.Errorf("Properties[leica.illumination_source] = %q, want %q", got, tc.wantIllumination)
			}
			if md.Properties["leica.collection.uuid"] == "" {
				t.Error("Properties[leica.collection.uuid] should be populated")
			}
			if tc.wantBarcodeNonNil && md.Properties["leica.barcode"] == "" {
				t.Error("Properties[leica.barcode] should be populated for this fixture")
			}
		})
	}
}

// TestFactory_Open_AllFixtures_ReadL0Corner does an end-to-end smoke
// test on all 3 fixtures: opens, reads L0 (0, 0), confirms valid JPEG.
// For fluorescence, also reads channel 1 via TileAt to verify multi-
// channel dispatch works through the public API path.
func TestFactory_Open_AllFixtures_ReadL0Corner(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR unset")
	}
	for _, name := range []string{"Leica-1.scn", "Leica-2.scn", "Leica-Fluorescence-1.scn"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, "scn", name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", path)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			st, _ := f.Stat()
			tf, err := tiff.Open(f, st.Size())
			if err != nil {
				t.Fatal(err)
			}
			tlr, err := New().Open(tf, &wsireader.Config{})
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			defer tlr.Close()
			if got := len(tlr.Pyramids()[0].Levels); got == 0 {
				t.Fatal("len(Pyramids()[0].Levels) == 0; want > 0")
			}
			b, err := tlr.ImageRawTile(0, 0, 0, 0)
			if err != nil {
				t.Fatalf("ImageRawTile(0,0,0,0): %v", err)
			}
			if len(b) < 2 || b[0] != 0xFF || b[1] != 0xD8 {
				t.Errorf("first 2 bytes = % x, want FF D8", b[:2])
			}

			// Multi-channel check on Fluorescence: channel 1 tile is
			// distinct from channel 0.
			if tlr.SizeC() == 3 {
				c0, _ := tlr.ImageRawTile(0, 0, 0, 0)
				c1, err := tlr.levelImpls[0].TileAt(wsireader.TileCoord{C: 1, X: 0, Y: 0})
				if err != nil {
					t.Errorf("TileAt(C=1): %v", err)
				}
				if len(c0) > 0 && len(c1) > 0 && string(c0) == string(c1) {
					t.Error("channel 0 and channel 1 returned identical bytes")
				}
			}
		})
	}
}
