package svs

import "testing"

// Only Aperio-written thumbnails are taken as built from the pyramid (#53):
// a Grundium thumbnail is recolored, and other writers are unmeasured.
func TestThumbnailFromPyramid(t *testing.T) {
	for line, want := range map[string]bool{
		"Aperio Image Library v10.0.51":                 true,
		"Aperio Image Library v12.4.7 ":                 true,
		"Aperio Image Library vFS90 01":                 true,
		"Aperio Image, Grundium Ocus":                   false,
		"Aperio Image, wsitools/0.26.10 (from Aperio)":  false,
		"Aperio Image, wsitools/0.26.10 (from Roche VE": false,
		"":          false,
		"Hamamatsu": false,
	} {
		if got := thumbnailFromPyramid(line); got != want {
			t.Errorf("thumbnailFromPyramid(%q) = %v, want %v", line, got, want)
		}
	}
}
