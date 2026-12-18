package mrxs

import (
	"testing"

	"github.com/wsilabs/wsireader"
)

// VIMSLIDE_SLIDE_ROTATION is the slide's turn when present and an integer:
// modulo 360, down to a multiple of 90, as openscope-qt reads it
// (QString::toInt). Absent or not an integer, 90 by convention (#37).
func TestSlideRotation(t *testing.T) {
	file := func(d int) wsireader.Rotation {
		return wsireader.Rotation{Degrees: d, Source: wsireader.RotationSourceFile}
	}
	conv := wsireader.Rotation{Degrees: 90, Source: wsireader.RotationSourceConvention}
	for _, c := range []struct {
		ini  string
		want wsireader.Rotation
	}{
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 90\n", file(90)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 360\n", file(0)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 0\n", file(0)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 270\n", file(270)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 450\n", file(90)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = -90\n", file(270)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 135\n", file(90)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 180.0\n", conv},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 3600000090\n", file(90)},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = sideways\n", conv},
		{"[GENERAL]\nVIMSLIDE_SLIDE_ROTATION = 1e30\n", conv},
		{"[GENERAL]\nCURRENT_SLIDE_VERSION = 1.9\n", conv},
		{"", conv},
	} {
		c0 := &container{ini: parseINI([]byte(c.ini))}
		if got := c0.slideRotation(); got != c.want {
			t.Errorf("%q: %+v, want %+v", c.ini, got, c.want)
		}
	}
}

// Each local sample's rotations (#37). Only CMU-1-Saved-1_16 and -1_2 are
// public (wsi-fixtures); the rest skip when absent. Mirax2.2-4's label is
// upright as stored, so its 180 convention is wrong for it: the value is a
// default, documented as such.
func TestSampleRotations(t *testing.T) {
	conv := func(d int) wsireader.Rotation {
		return wsireader.Rotation{Degrees: d, Source: wsireader.RotationSourceConvention}
	}
	file := func(d int) wsireader.Rotation {
		return wsireader.Rotation{Degrees: d, Source: wsireader.RotationSourceFile}
	}
	for _, c := range []struct {
		name         string
		slide, label wsireader.Rotation
	}{
		{"CMU-1-Saved-1_16", conv(90), conv(180)},
		{"CMU-1-Saved-1_2", conv(90), conv(180)},
		{"CMU-1", conv(90), conv(180)},
		{"CMU-3", conv(90), conv(180)},
		{"CMU-1-Exported", conv(90), wsireader.Rotation{}}, // SlideMaster export: no label
		{"Mirax2.2-1", file(90), conv(180)},
		{"Mirax2.2-4-PNG", file(0), conv(180)},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, _ := openSample(t, c.name)
			md := s.Metadata()
			if md.SlideRotation != c.slide || md.LabelRotation != c.label {
				t.Errorf("slide %+v label %+v, want %+v and %+v", md.SlideRotation, md.LabelRotation, c.slide, c.label)
			}
		})
	}
}
