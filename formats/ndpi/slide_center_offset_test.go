package ndpi_test

import (
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/ndpi"
)

// TestNDPISlideCenterOffsetCMU1 pins opentile-go#142 on CMU-1.ndpi (OpenSlide test
// data). Expected values are what tifffile reads from tags 65422/65423.
func TestNDPISlideCenterOffsetCMU1(t *testing.T) {
	s, err := wsireader.OpenFile(ndpiFixture(t, "CMU-1.ndpi"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	md, ok := ndpi.MetadataOf(s)
	if !ok {
		t.Fatal("MetadataOf: ok=false")
	}
	if !md.HasSlideCenterOffset {
		t.Fatal("HasSlideCenterOffset: false")
	}
	if md.XOffsetFromSlideCenterNM != 4876667 || md.YOffsetFromSlideCenterNM != -2340000 {
		t.Errorf("offsets: got (%d, %d) nm, want (4876667, -2340000)",
			md.XOffsetFromSlideCenterNM, md.YOffsetFromSlideCenterNM)
	}
	props := s.Metadata().Properties
	if v := props["hamamatsu.XOffsetFromSlideCenter"]; v != "4876667" {
		t.Errorf("hamamatsu.XOffsetFromSlideCenter: got %q", v)
	}
	if v := props["hamamatsu.YOffsetFromSlideCenter"]; v != "-2340000" {
		t.Errorf("hamamatsu.YOffsetFromSlideCenter: got %q", v)
	}
}
