package bif

import (
	"bytes"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/tiff"
)

// Pyramid levels must be numbered 0 to N−1, each once: a negative number
// panicked at open (a shift by it), and a repeated or missing one would
// index levels by the wrong number. Numbers in any IFD order are fine.
func TestLevelNumbers(t *testing.T) {
	level := func(desc string) iFDSpec {
		return iFDSpec{description: desc, imageWidth: 64, imageLength: 64, tileWidth: 64, tileLength: 64}
	}
	for _, c := range []struct {
		name   string
		levels []string
		ok     bool
	}{
		{"in order", []string{"level=0 mag=40", "level=1 mag=20"}, true},
		{"out of IFD order", []string{"level=1 mag=20", "level=0 mag=40"}, true},
		{"negative", []string{"level=-1 mag=40"}, false},
		{"repeated", []string{"level=0 mag=40", "level=0 mag=20"}, false},
		{"missing level 0", []string{"level=1 mag=40"}, false},
		{"gap", []string{"level=0 mag=40", "level=2 mag=10"}, false},
		{"huge", []string{"level=0 mag=40", "level=9223372036854775807 mag=20"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ifds := []iFDSpec{{xmp: []byte(`<iScan ScannerModel="VENTANA DP 200" ScanRes="0.25"/>`), description: "Label_Image"}}
			for _, d := range c.levels {
				ifds = append(ifds, level(d))
			}
			data := buildBIFLikeBigTIFF(t, ifds)
			f, err := tiff.Open(bytes.NewReader(data), int64(len(data)))
			if err != nil {
				t.Fatalf("tiff.Open: %v", err)
			}
			tiler, err := New().Open(f, nil)
			if c.ok {
				if err != nil {
					t.Fatalf("Open: %v", err)
				}
				if got := len(tiler.Pyramids()[0].Planes[0].Levels); got != len(c.levels) {
					t.Errorf("%d levels, want %d", got, len(c.levels))
				}
				return
			}
			if err == nil {
				t.Fatal("Open succeeded")
			}
			if !strings.Contains(err.Error(), "numbered 0 to") {
				t.Errorf("err = %v", err)
			}
		})
	}
}
