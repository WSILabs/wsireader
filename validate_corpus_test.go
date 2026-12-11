package wsireader_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// corpusDir returns the WSIREADER_TESTDIR path, or skips if unset.
func corpusDir(t *testing.T) string {
	t.Helper()
	d := os.Getenv("WSIREADER_TESTDIR")
	if d == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	return d
}

func TestValidateNDPIFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "ndpi", "CMU-1.ndpi")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean NDPI fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatNDPI {
		t.Fatalf("Format = %q, want ndpi", rep.Format)
	}
}

// TestValidateNDPINoMPPFalsePositive guards opentile-go#55: CMU-1.ndpi carries MPP at
// the slide level (Metadata.MPP) but not per-level (Level.MPP). Validate must
// NOT emit a missing-metadata finding for it.
func TestValidateNDPINoMPPFalsePositive(t *testing.T) {
	p := filepath.Join(corpusDir(t), "ndpi", "CMU-1.ndpi")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	s, err := wsireader.OpenFile(p)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	defer s.Close()
	if s.Metadata().MPP.IsZero() {
		t.Skip("fixture has no slide-level MPP; nothing to guard")
	}
	rep := s.Validate()
	for _, f := range rep.Findings {
		if f.Code == wsireader.CheckMissingMetadata {
			t.Fatalf("missing-metadata false positive despite slide MPP %v: %+v", s.Metadata().MPP, f)
		}
	}
}

func TestValidatePhilipsTIFFFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "philips-tiff", "Philips-1.tiff")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean Philips TIFF fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatPhilipsTIFF {
		t.Fatalf("Format = %q, want philips-tiff", rep.Format)
	}
}

func TestValidateLeicaSCNFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "scn", "Leica-1.scn")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean Leica SCN fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatLeicaSCN {
		t.Fatalf("Format = %q, want leica-scn", rep.Format)
	}
}

func TestValidateOMETIFFFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "ome-tiff", "Leica-1.ome.tiff")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean OME-TIFF fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatOMETIFF {
		t.Fatalf("Format = %q, want ome-tiff", rep.Format)
	}
}

func TestValidateBIFFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "bif", "Ventana-1.bif")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean BIF fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatBIF {
		t.Fatalf("Format = %q, want bif", rep.Format)
	}
}

// TestValidateCOGWSIFixtureOK confirms that ValidateFile on a COG-WSI file
// returns OK and correctly reports FormatCOGWSI. COG-WSI delegates its
// tile-byte machinery to an inner generictiff reader via UnwrapReader(); the
// validatorOfAny chain therefore reaches the generictiff Validate hook
// automatically — no separate cogwsi/validate.go is required. All COG-WSI
// conformance checks (ghost-area invariants, WSIImageType enum, IFD ordering)
// are fatal at Open time (ErrNotConformantCOGWSI), so a successfully-opened
// file carries no soft post-open nonconformant findings.
func TestValidateCOGWSIFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "cog-wsi", "CMU-1-Small-Region_cog-wsi.tiff")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean cog-wsi fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatCOGWSI {
		t.Fatalf("Format = %q, want cog-wsi", rep.Format)
	}
}

// TestValidateHamamatsu1NDPIOK validates the 64-bit-offset NDPI fixture
// (Hamamatsu-1.ndpi) and confirms no false CheckOffsetsOutOfBounds are
// emitted — this is the key regression test for the 64-bit accessor fix.
func TestValidateHamamatsu1NDPIOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "ndpi", "Hamamatsu-1.ndpi")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("64-bit-offset NDPI fixture not OK (false positive?): %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatNDPI {
		t.Fatalf("Format = %q, want ndpi", rep.Format)
	}
}

// TestValidateIFEFixtureOK validates the cervix_2x_jpeg.iris IFE fixture and
// confirms no CheckOffsetsOutOfBounds (or other Error-severity) findings.
// The fixture is large (~2 GB) so the test is skipped when WSIREADER_TESTDIR
// is unset or the file is absent.
func TestValidateIFEFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "ife", "cervix_2x_jpeg.iris")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean IFE fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatIFE {
		t.Fatalf("Format = %q, want ife", rep.Format)
	}
}

// TestValidateSZIFixtureOK validates the CMU-1.szi SZI fixture and confirms
// no CheckOffsetsOutOfBounds (or other Error-severity) findings.
// The test is skipped when WSIREADER_TESTDIR is unset or the file is absent.
func TestValidateSZIFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "szi", "CMU-1.szi")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean SZI fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatSZI {
		t.Fatalf("Format = %q, want szi", rep.Format)
	}
}

func TestValidateSVSFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "svs", "CMU-1-Small-Region.svs")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean SVS fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatSVS {
		t.Fatalf("Format = %q, want svs", rep.Format)
	}
}

func TestValidateGenericTIFFFixtureOK(t *testing.T) {
	p := filepath.Join(corpusDir(t), "generic-tiff", "CMU-1-Small-Region.stripped.tiff")
	if _, err := os.Stat(p); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(p)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean generic-TIFF fixture not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatGenericTIFF {
		t.Fatalf("Format = %q, want generic-tiff", rep.Format)
	}
}

// TestValidateDICOMFixtureOK validates a known-good DICOM WSM series
// (scan_621_grundium_dicom) and confirms no CheckOffsetsOutOfBounds
// (or other Error-severity) findings. DICOM is multi-file, so the test
// passes the series directory path to ValidateFile. The test is skipped
// when WSIREADER_TESTDIR is unset or the fixture directory is absent.
func TestValidateDICOMFixtureOK(t *testing.T) {
	dir := filepath.Join(corpusDir(t), "dicom", "scan_621_grundium_dicom")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("fixture absent: %v", err)
	}
	rep, err := wsireader.ValidateFile(dir)
	if err != nil {
		t.Fatalf("ValidateFile: %v", err)
	}
	if !rep.OK() {
		t.Fatalf("clean DICOM series not OK: %+v", rep.Findings)
	}
	if rep.Format != wsireader.FormatDICOM {
		t.Fatalf("Format = %q, want dicom", rep.Format)
	}
}
