package dzi_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// scanProps is a scan-properties.xml as wsitools' WriteScanProperties emits
// it; size "" leaves out ImageWidth/ImageHeight.
func scanProps(w, h int) string {
	size := ""
	if w > 0 {
		size = fmt.Sprintf(`<property><name>ImageWidth</name><value>%d</value></property>
<property><name>ImageHeight</name><value>%d</value></property>`, w, h)
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<image xmlns="http://www.pathozoom.com/szi" version="1.0" date="2026-12-12"><properties>` + size + `
<property><name>MicronsPerPixel</name><value>0.499</value></property>
<property><name>MicronsPerPixelX</name><value>0.499</value></property>
<property><name>MicronsPerPixelY</name><value>0.5</value></property>
<property><name>VendorName</name><value>Aperio</value></property>
<property><name>ObjectiveMagnification</name><value>20</value></property>
<property><name>SoftwareName</name><value>wsitools</value></property>
</properties></image>`
}

func openWithSidecar(t *testing.T, sidecar string, extraDZI bool) (*wsireader.Slide, *wsireader.Report) {
	t.Helper()
	dir := t.TempDir()
	dziPath := writeSyntheticDZI(t, dir, "img", 512, 300, 256, 0)
	if extraDZI {
		writeSyntheticDZI(t, dir, "other", 64, 64, 256, 0)
	}
	if sidecar != "" {
		if err := os.WriteFile(filepath.Join(dir, "scan-properties.xml"), []byte(sidecar), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := wsireader.OpenFile(dziPath)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, s.Validate()
}

func findingCodes(r *wsireader.Report) []wsireader.CheckCode {
	var codes []wsireader.CheckCode
	for _, f := range r.Findings {
		codes = append(codes, f.Code)
	}
	return codes
}

func TestSidecarMetadata(t *testing.T) {
	for _, c := range []struct {
		name     string
		sidecar  string
		extraDZI bool
		used     bool
		code     wsireader.CheckCode // the finding when not used
	}{
		{"no sidecar", "", false, false, ""},
		{"matching size", scanProps(512, 300), false, true, ""},
		{"matching size, shared directory", scanProps(512, 300), true, true, ""},
		{"no size, only .dzi", scanProps(0, 0), false, true, ""},
		{"no size, shared directory", scanProps(0, 0), true, false, wsireader.CheckMissingMetadata},
		{"other image's size", scanProps(64, 64), false, false, wsireader.CheckInconsistentPyramid},
		{"malformed XML", "<image><properties>", false, false, wsireader.CheckNonConformantFormat},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, rep := openWithSidecar(t, c.sidecar, c.extraDZI)
			md := s.Metadata()
			if c.used {
				if md.MPP != (wsireader.MPP{X: 0.499, Y: 0.5}) || md.Magnification != 20 ||
					md.ScannerManufacturer != "Aperio" || md.Writer != "wsitools" {
					t.Errorf("metadata = %+v", md)
				}
			} else if md.MPP != (wsireader.MPP{}) || md.Magnification != 0 {
				t.Errorf("sidecar used: MPP %v, magnification %v", md.MPP, md.Magnification)
			}
			var found bool
			for _, f := range rep.Findings {
				if f.Code == c.code {
					found = true
				}
				if strings.Contains(f.Message, "scan-properties") && f.Code != c.code {
					t.Errorf("unexpected sidecar finding %v: %s", f.Code, f.Message)
				}
			}
			if c.code != "" && !found {
				t.Errorf("findings %v, want %v", findingCodes(rep), c.code)
			}
		})
	}
}
