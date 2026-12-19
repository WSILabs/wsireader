package qptiff

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

func TestParseColor(t *testing.T) {
	for in, want := range map[string]*wsireader.RGB{
		"255,128,0":   {R: 255, G: 128},
		" 0, 0 ,255 ": {B: 255},
		"red":         nil,
		"256,0,0":     nil,
		"1,2":         nil,
		"1,2,3,4":     nil,
		"-1,0,0":      nil,
		"":            nil,
	} {
		got := parseColor(in)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("parseColor(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestLeadingNumber(t *testing.T) {
	for in, want := range map[string]float64{
		"20x": 20, "10x [10x]": 10, " 40 x": 40, "2.5x": 2.5, "WideFOV": 0, "": 0, "0x": 0, ".x": 0,
	} {
		if got := leadingNumber(in); got != want {
			t.Errorf("leadingNumber(%q) = %v, want %v", in, got, want)
		}
	}
}

// The samples declare encoding="utf-16" over single-byte text; the
// declaration is ignored. Elements below the root are not its leaves.
func TestParseDescription(t *testing.T) {
	d, err := parseDescription(`<?xml version="1.0" encoding="utf-16"?>
<PerkinElmer-QPI-ImageDescription>
  <ImageType>FullResolution</ImageType>
  <Name>DAPI</Name>
  <Responsivity><Filter><Name>other</Name></Filter></Responsivity>
  <Barcode />
</PerkinElmer-QPI-ImageDescription>`)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := d.value("Name"); !ok || v != "DAPI" {
		t.Errorf("Name = %q %v", v, ok)
	}
	if v, ok := d.value("Barcode"); !ok || v != "" {
		t.Errorf("Barcode = %q %v", v, ok)
	}
	if _, ok := d.value("Responsivity"); ok {
		t.Error("Responsivity read as a leaf")
	}
	if d.find(func(n *node) bool { return n.name == "Filter" }).child("Name").text != "other" {
		t.Error("find")
	}
	if _, err := parseDescription("<PerkinElmer-QPI-ImageDescription><a>"); err == nil {
		t.Error("truncated XML parsed")
	}
}
