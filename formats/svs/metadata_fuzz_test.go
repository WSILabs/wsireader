package svs

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// Descriptions in the form of the GT450 DX v1.2.4 scans (#182) and of the
// two time zone forms seen (#186), as seeds.
const (
	descGT450   = "Aperio Leica Biosystems GT450 DX v1.2.4 \n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40|MPP = 0.2635|Date = 12/28/26|Time = 10:11:12|Time Zone = GMT+0200|ScannerType = GT450 DX"
	descGMT0500 = "Aperio Image Library v10.2.41\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|Date = 03/14/11|Time = 09:26:53|Time Zone = GMT-05:00|User = someone"
	descFromGT  = "Aperio Image, wsitools/0.49.0 (from Leica Biosystems GT450 DX)\r\n34000x30000 (256x256) JPEG/RGB Q=85|AppMag = 40|MPP = 0.2635"
)

// FuzzParseDescription: parseDescription never panics, and what it reports
// comes from the input. The scanner's maker and model are words of the
// description, every key other than the cross-format ones is under the
// maker's namespace, and an acquisition time carries a whole-minute offset
// within ±14:00 (#182, #186).
func FuzzParseDescription(f *testing.F) {
	for _, d := range []string{descCMU1, descCMU1SmallRegion, desc590Crop, descChain, descChars, descPipe, descGrundium, descScaled, descMoved, descFS90, descWsitools, descDownsample, descGT450, descGMT0500, descFromGT} {
		f.Add(d)
	}
	f.Fuzz(func(t *testing.T, desc string) {
		md, _ := parseDescription(desc)
		for _, w := range strings.Fields(md.ScannerManufacturer + " " + md.ScannerModel) {
			if !strings.Contains(desc, w) {
				t.Fatalf("scanner %q / %q: %q isn't in the input", md.ScannerManufacturer, md.ScannerModel, w)
			}
		}
		ns := propertyNamespace(md.ScannerManufacturer) + "."
		for k := range md.Properties {
			if k == wsireader.PropertyComments || k == wsireader.PropertyUserName {
				continue
			}
			if !strings.HasPrefix(k, ns) {
				t.Fatalf("key %q outside namespace %q", k, ns)
			}
		}
		if t0 := md.AcquisitionDateTime; !t0.IsZero() {
			if _, off := t0.Zone(); off%60 != 0 || off < -14*3600 || off > 14*3600 {
				t.Fatalf("acquisition time %v: offset %d s", t0, off)
			}
		}
	})
}

// FuzzParseAperioTimeZone: a zone that parses is a whole-minute offset
// within ±14:00 that reads back the same when written in either form seen;
// one that doesn't is offset 0.
func FuzzParseAperioTimeZone(f *testing.F) {
	for _, s := range []string{"GMT-05:00", "GMT+0200", "GMT+14:00", "GMT-1400", "GMT", "UTC+02:00", " GMT+02:00 ", "GMT+2", "GMT+02:60", "GMT+14:01"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		off, ok := parseAperioTimeZone(s)
		if !ok {
			if off != 0 {
				t.Fatalf("%q: not ok, offset %d", s, off)
			}
			return
		}
		if off%60 != 0 || off < -14*3600 || off > 14*3600 {
			t.Fatalf("%q: offset %d s", s, off)
		}
		if !strings.HasPrefix(strings.TrimSpace(s), "GMT") {
			t.Fatalf("%q parsed without GMT", s)
		}
		sign, a := '+', off
		if off < 0 {
			sign, a = '-', -off
		}
		h, m := a/3600, a%3600/60
		for _, form := range []string{fmt.Sprintf("GMT%c%02d:%02d", sign, h, m), fmt.Sprintf("GMT%c%02d%02d", sign, h, m)} {
			if back, ok := parseAperioTimeZone(form); !ok || back != off {
				t.Fatalf("%q = %d s, but %q reads %d, %v", s, off, form, back, ok)
			}
		}
	})
}
