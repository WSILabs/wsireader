package ndpi_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

func TestWithNDPISynthesizedLabelDisabled(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	slide := filepath.Join(dir, "ndpi", "CMU-1.ndpi")
	if _, err := os.Stat(slide); err != nil {
		t.Skipf("slide not present: %v", err)
	}
	tiler, err := wsireader.OpenFile(slide, wsireader.WithNDPISynthesizedLabel(false))
	if err != nil {
		t.Fatal(err)
	}
	defer tiler.Close()
	for _, a := range tiler.AssociatedImages() {
		if a.Type() == "label" {
			t.Errorf("expected no synthesized label with WithNDPISynthesizedLabel(false), got %s", a.Type())
		}
	}
}

func TestWithNDPISynthesizedLabelDefaultEnabled(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	slide := filepath.Join(dir, "ndpi", "CMU-1.ndpi")
	if _, err := os.Stat(slide); err != nil {
		t.Skipf("slide not present: %v", err)
	}
	tiler, err := wsireader.OpenFile(slide)
	if err != nil {
		t.Fatal(err)
	}
	defer tiler.Close()
	hasLabel := false
	for _, a := range tiler.AssociatedImages() {
		if a.Type() == "label" {
			hasLabel = true
		}
	}
	if !hasLabel {
		t.Error("default (no option): expected synthesized label")
	}
}
