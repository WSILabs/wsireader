package svs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/wsilabs/wsireader"
)

// Level-0 ImageDescriptions from real files, cut after a few properties.
const (
	// CMU-1.svs, as the scanner wrote it.
	descCMU1 = "Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.4990"
	// CMU-1-Small-Region.svs: an ImageScope 11.2.1 export of CMU-1, no description.
	descCMU1SmallRegion = "Aperio Image Library v11.2.1 \r\n46000x32914 [42673,5576 2220x2967] (240x240) JPEG/RGB Q=30;Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.4990"
	// 590_crop_jpeg70_imagescope.svs: the source's first line ends in a bare \n.
	desc590Crop = "Aperio Image Library v12.4.7 \r\n18000x15796 [3350,3250 2500x2530] (256x256) JPEG/RGB Q=70;Aperio Image Library v8.0.19\n18360x15896 [0,100 18000x15796] (240x240) J2K/MIL Q=30|AppMag = 20|MPP = 0.4982"
	// cmu1_description_3_imagescope.svs: three exports, the middle one's description holding a ";".
	descChain = "Aperio Image Library v12.4.7 \r\n1610x1490 [100,100 1270x1142] (256x256) JPEG/RGB Q=70;third export;" +
		"Aperio Image Library v12.4.7 \r\n2000x2000 [300,300 1610x1490] (256x256) JPEG/RGB Q=70;second export; with a semicolon;" +
		"Aperio Image Library v12.4.7 \r\n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70;first export;" +
		"Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.4990"
	// cmu1_description_chars_imagescope.svs: "  café µm 5°C 日本  " typed; Windows-1252 bytes.
	descChars = "Aperio Image Library v12.4.7 \r\n46000x32914 [43001,5036 1000x1000] (256x256) JPEG/RGB Q=70; caf\xe9 \xb5m 5\xb0C ?? ;" +
		"Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.4990"
	// cmu1_description_pipe_imagescope.svs: "before the pipe|Injected = yes" typed.
	descPipe = "Aperio Image Library v12.4.7 \r\n46000x32914 [42945,5262 1000x1000] (256x256) JPEG/RGB Q=70;before the pipe;" +
		"Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.4990|" +
		"Filtered = 5|Injected = yes|OriginalWidth = 46000|OriginalHeight = 32914|ICC Profile = ScanScope v1"
	// 616_description_imagescope.svs: a Grundium source, whose description has no geometry line.
	descGrundium = "Aperio Image Library v12.4.7 \r\n49152x40960 [30229,16384 100x1000] (256x256) JPEG/RGB Q=70;from a Grundium scan;" +
		"Aperio Image, Grundium Ocus\r\n|MPP =0.250552|AppMag=40|BigTIFF = true|OriginalWidth = 49152|OriginalHeight = 40960"
	// A scaled ImageScope export of the Grundium scan (" -> " output size), no description.
	descScaled = "Aperio Image Library v12.4.7 \r\n49152x40960 [3536,3862 30951x20127] (256x256) -> 3095x2012 JPEG/RGB Q=70;" +
		"Aperio Image, Grundium Ocus\r\n|BigTIFF = true|OriginalWidth = 49152|OriginalHeight = 40960|AppMag = 4|MPP = 2.5056"
	// An ImageScope export whose description had ";" and "|" in it: the text
	// after the "|" went to the end of the properties.
	descMoved = "Aperio Image Library v12.4.7 \r\n11323x11382 [0,30 10959x10657] (256x256) JPEG/RGB Q=70;contains ;, ;" +
		"Aperio Image Library v12.4.7 \r\n15068x14958 [1231,1053 11323x11382] (256x256) JPEG/RGB Q=70;this is a crop of a crop;" +
		"Aperio Image Library v12.4.7 \r\n49152x40960 [1088,8595 15068x14958] (256x256) JPEG/RGB Q=70;this is the first extract region (crop);" +
		"Aperio Image, Grundium Ocus\r\n|MPP =0.250552|AppMag=40|BigTIFF = true| or a line break. A | or a line break"
	// 235567_50percent_001.svs (wsi-knowledge prior art): exports by ImageScope
	// 12.0.14, 10.2.41 and 9.1.5 of an FS90 scan. 9.1.5's copy of the scan's
	// description has two spaces where its line break was.
	descFS90 = "Aperio Image Library v12.0.14 \r\n14722x14269 [6772,8309 4609x4401] (240x240) J2K/KDU Q=30;" +
		"Aperio Image Library v10.2.41\r\n31272x30493 [1003,1262 29445x28538] (256x256) -> 14722x14269 J2K/KDU Q=30;" +
		"Aperio Image Library v9.1.5\r\n33975x31944 [1203,425 31272x30493] (240x240) J2K/MIL Q=30;" +
		"Aperio Image Library vFS90 01  34680x32044 [0,100 33975x31944] (256x256) J2K/YUV16 Q=70|StripeWidth = 2040|Filename = 235567"
	// A wsitools 0.26.10 crop, which writes ImageScope's form; its copy of the
	// source's first line ends in a bare \n.
	descWsitools = "Aperio Image Library v0.26.10\r\n78000x30462 [0,0 8192x8192] (256x256) JPEG/RGB Q=85;" +
		"Aperio Image Library v10.0.51\n79560x30562 [0,100 78000x30462] (256x256) JPEG/RGB Q=30|AppMag = 20|MPP = 0.499"
	// cmu1_crop_downsample_description_wsitools220.svs: a wsitools#220
	// downsample (2x, "downsampled 2x") of a #220 crop of CMU-1 made without
	// a description. The downsample's geometry is ImageScope's scaled form
	// over the whole source.
	descDownsample = "Aperio Image, wsitools/0.49.0 \r\n2000x2000 [0,0 2000x2000] (256x256) -> 1000x1000 JPEG/RGB Q=85;downsampled 2x;" +
		"Aperio Image, wsitools/0.49.0 \n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=85;" +
		"Aperio Image Library v10.0.51\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 10|MPP = 0.998"
)

func TestParseExports(t *testing.T) {
	cmu1 := Export{"Aperio Image Library v12.4.7", "46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70", "first export"}
	for _, c := range []struct {
		name string
		desc string
		want []Export
	}{
		{"scanner", descCMU1, nil},
		{"no description", descCMU1SmallRegion, []Export{
			{"Aperio Image Library v11.2.1", "46000x32914 [42673,5576 2220x2967] (240x240) JPEG/RGB Q=30", ""},
		}},
		{"source line ends in \\n", desc590Crop, []Export{
			{"Aperio Image Library v12.4.7", "18000x15796 [3350,3250 2500x2530] (256x256) JPEG/RGB Q=70", ""},
		}},
		{"chain", descChain, []Export{
			{"Aperio Image Library v12.4.7", "1610x1490 [100,100 1270x1142] (256x256) JPEG/RGB Q=70", "third export"},
			{"Aperio Image Library v12.4.7", "2000x2000 [300,300 1610x1490] (256x256) JPEG/RGB Q=70", "second export; with a semicolon"},
			cmu1,
		}},
		{"Windows-1252", descChars, []Export{
			{"Aperio Image Library v12.4.7", "46000x32914 [43001,5036 1000x1000] (256x256) JPEG/RGB Q=70", " café µm 5°C ?? "},
		}},
		{"pipe", descPipe, []Export{
			{"Aperio Image Library v12.4.7", "46000x32914 [42945,5262 1000x1000] (256x256) JPEG/RGB Q=70", "before the pipe"},
		}},
		{"Grundium source", descGrundium, []Export{
			{"Aperio Image Library v12.4.7", "49152x40960 [30229,16384 100x1000] (256x256) JPEG/RGB Q=70", "from a Grundium scan"},
		}},
		{"scaled", descScaled, []Export{
			{"Aperio Image Library v12.4.7", "49152x40960 [3536,3862 30951x20127] (256x256) -> 3095x2012 JPEG/RGB Q=70", ""},
		}},
		{"text moved past the pipe", descMoved, []Export{
			{"Aperio Image Library v12.4.7", "11323x11382 [0,30 10959x10657] (256x256) JPEG/RGB Q=70", "contains ;, "},
			{"Aperio Image Library v12.4.7", "15068x14958 [1231,1053 11323x11382] (256x256) JPEG/RGB Q=70", "this is a crop of a crop"},
			{"Aperio Image Library v12.4.7", "49152x40960 [1088,8595 15068x14958] (256x256) JPEG/RGB Q=70", "this is the first extract region (crop)"},
		}},
		{"wsitools", descWsitools, []Export{
			{"Aperio Image Library v0.26.10", "78000x30462 [0,0 8192x8192] (256x256) JPEG/RGB Q=85", ""},
		}},
		{"wsitools#220 downsample of a crop", descDownsample, []Export{
			{"Aperio Image, wsitools/0.49.0", "2000x2000 [0,0 2000x2000] (256x256) -> 1000x1000 JPEG/RGB Q=85", "downsampled 2x"},
			{"Aperio Image, wsitools/0.49.0", "46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=85", ""},
		}},
		{"FS90 source without a line break", descFS90, []Export{
			{"Aperio Image Library v12.0.14", "14722x14269 [6772,8309 4609x4401] (240x240) J2K/KDU Q=30", ""},
			{"Aperio Image Library v10.2.41", "31272x30493 [1003,1262 29445x28538] (256x256) -> 14722x14269 J2K/KDU Q=30", ""},
			{"Aperio Image Library v9.1.5", "33975x31944 [1203,425 31272x30493] (240x240) J2K/MIL Q=30", ""},
		}},
		{"FS90 source, description typed", "Aperio Image Library v12.4.7 \r\n100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70;my note;" +
			"Aperio Image Library vFS90 01  34680x32044 [0,100 33975x31944] (256x256) J2K/YUV16 Q=70|StripeWidth = 2040", []Export{
			{"Aperio Image Library v12.4.7", "100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70", "my note"},
		}},
		// Constructed: what the rule gives for shapes no file shows. An
		// export of a source with an empty description; if ImageScope wrote a
		// ";" after the description there, it would stay in the text.
		{"empty source", "Aperio Image Library v12.4.7 \r\n100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70;just text", []Export{
			{"Aperio Image Library v12.4.7", "100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70", "just text"},
		}},
		{"empty source, properties", "Aperio Image Library v12.4.7 \r\n100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70;just text|AppMag = 20", []Export{
			{"Aperio Image Library v12.4.7", "100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70", "just text"},
		}},
		{"UTF-8 kept", "Aperio Image Library v1\r\n10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70;café;" + descCMU1, []Export{
			{"Aperio Image Library v1", "10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70", "café"},
		}},
		{"only a semicolon", "Aperio Image Library v1\r\n10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70;;;" + descCMU1, []Export{
			{"Aperio Image Library v1", "10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70", ";"},
		}},
		{"no geometry", "Aperio Image Library v1\r\nfoo;bar|AppMag = 20", nil},
		{"one line", "Aperio Image Library v1;x|AppMag = 20", nil},
		{"geometry across lines", "Aperio Image Library v1\r\n10x10 [junk\r\nmore;stuff|AppMag = 20", nil},
		{"a description starting like a source", "Aperio Image Library v1\r\n10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70;Aperio Image of a node;" + descCMU1, []Export{
			{"Aperio Image Library v1", "10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70", "Aperio Image of a node"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, _ := parseExports(c.desc); !reflect.DeepEqual(got, c.want) {
				t.Errorf("parseExports:\n got %q\nwant %q", got, c.want)
			}
		})
	}
}

// TestParseExportsBounded: a crafted chain stops at maxExports.
func TestParseExportsBounded(t *testing.T) {
	desc := strings.Repeat("Aperio Image Library v1\r\n1x1 [0,0 1x1] (1x1) J;", 10*maxExports)
	if got, _ := parseExports(desc); len(got) != maxExports {
		t.Errorf("%d exports, want %d", len(got), maxExports)
	}
}

// TestSourceSoftware: the scanner's own software line after the oldest
// export, including ImageScope 9.1.5's two-space copy of an FS90 line.
func TestSourceSoftware(t *testing.T) {
	for _, c := range []struct{ desc, want string }{
		{descChain, "Aperio Image Library v10.0.51"},
		{desc590Crop, "Aperio Image Library v8.0.19"},
		{descGrundium, "Aperio Image, Grundium Ocus"},
		{descFS90, "Aperio Image Library vFS90 01"},
		{descWsitools, "Aperio Image Library v10.0.51"},
	} {
		if _, source := parseExports(c.desc); sourceSoftware(source) != c.want {
			t.Errorf("%.50q: source software %q, want %q", c.desc, sourceSoftware(source), c.want)
		}
	}
}

// TestScannerFromChain: an export reports the scanner of the oldest banner
// in its chain, the writer of its first line, and names the properties
// after the scanner's maker without a version (#177).
func TestScannerFromChain(t *testing.T) {
	for _, c := range []struct {
		name, desc          string
		maker, model, wrote string
		key                 string // a property key that must be set
	}{
		{"scanner", descCMU1, "Aperio", "", "Aperio Image Library v10.0.51", "aperio.AppMag"},
		{"ImageScope export of an Aperio scan", descChain, "Aperio", "", "Aperio Image Library v12.4.7", "aperio.AppMag"},
		{"ImageScope export of a Grundium scan", descGrundium, "Grundium", "Ocus", "Aperio Image Library v12.4.7", "grundium.MPP"},
		{"FS90 chain", descFS90, "Aperio", "", "Aperio Image Library v12.0.14", "aperio.StripeWidth"},
		{"wsitools 0.26 crop", descWsitools, "Aperio", "", "Aperio Image Library v0.26.10", "aperio.AppMag"},
		{"wsitools#220 downsample of a crop", descDownsample, "Aperio", "", "wsitools/0.49.0", "aperio.MPP"},
		{"wsitools#220 crop", "Aperio Image, wsitools/0.49.0 \r\n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=85;" +
			"wsitools export; with a semicolon;Aperio Image Library v10.0.51\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20",
			"Aperio", "", "wsitools/0.49.0", "aperio.AppMag"},
		// wsitools conversions: the scanner is the source named in "(from X)"
		// (openscope samples CMU-2.from-cog.svs, Ventana-1.from-bif.svs; the
		// BIF reader reports Ventana-1.bif as Roche / VENTANA DP 200).
		{"wsitools conversion of an Aperio scan", "Aperio Image, wsitools/0.26.10 (from Aperio)\r\n78000x30462 (256x256) JPEG/RGB Q=85|AppMag = 20|MPP = 0.499",
			"Aperio", "", "wsitools/0.26.10", "aperio.AppMag"},
		{"wsitools conversion of a BIF", "Aperio Image, wsitools/0.26.10 (from Roche VENTANA DP 200)\r\n8192x8192 (1024x1024) JPEG/RGB Q=94|AppMag = 40|MPP = 0.25",
			"Roche", "VENTANA DP 200", "wsitools/0.26.10", "roche.AppMag"},
		// A source with no maker: wsitools writes no "(from" (cervix_4x_jpeg_001_crop_and_50percent_from_iris.svs).
		{"wsitools conversion without a source", "Aperio Image, wsitools/0.39.0\r\n26001x21262 (256x256) JPEG/RGB Q=85|AppMag = 80|MPP = 0.1315",
			"wsitools/0.39.0", "", "wsitools/0.39.0", "wsitools.AppMag"},
		// Constructed: an ImageScope export of a wsitools conversion takes the
		// conversion's source as the scanner.
		{"export of a wsitools conversion", "Aperio Image Library v12.4.7 \r\n8192x8192 [0,0 1000x1000] (1024x1024) JPEG/RGB Q=70;" +
			"Aperio Image, wsitools/0.26.10 (from Roche VENTANA DP 200)\r\n8192x8192 (1024x1024) JPEG/RGB Q=94|AppMag = 40|MPP = 0.25",
			"Roche", "VENTANA DP 200", "Aperio Image Library v12.4.7", "roche.AppMag"},
		// GT450 scans (#182): the maker is Leica Biosystems, and the keys are
		// Aperio's. Constructed in the form of the GT450 DX v1.2.4 scans the
		// issue was measured on.
		{"GT450 scan", "Aperio Leica Biosystems GT450 DX v1.2.4 \n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40|MPP = 0.2635|ScannerType = GT450 DX",
			"Leica Biosystems", "GT450 DX", "Aperio Leica Biosystems GT450 DX v1.2.4", "aperio.ScannerType"},
		// The GT450 line is from cervix_2x_jpeg.iris, made from a GT450 SVS;
		// no local SVS export has it.
		{"export of a GT450 scan", "Aperio Image Library v12.4.7 \r\n126940x88416 [100,100 1000x1000] (256x256) JPEG/RGB Q=70;" +
			"Aperio Leica Biosystems GT450 v1.0.1 \n126940x88416 [0,0,126940x88416] (256x256) JPEG/YCC Q=91|AppMag = 40|MPP = 0.263",
			"Leica Biosystems", "GT450", "Aperio Image Library v12.4.7", "aperio.AppMag"},
		// wsitools names a source as wsireader reports it, so a GT450 source
		// is "(from Leica Biosystems GT450 DX)": a two-word maker.
		{"wsitools conversion of a GT450 scan", "Aperio Image, wsitools/0.49.0 (from Leica Biosystems GT450 DX)\r\n34000x30000 (256x256) JPEG/RGB Q=85|AppMag = 40|MPP = 0.2635",
			"Leica Biosystems", "GT450 DX", "wsitools/0.49.0", "aperio.AppMag"},
		// The DICOM reader reports Leica-4 as Leica Biosystems / GT450.
		{"wsitools conversion of a GT450 DICOM", "Aperio Image, wsitools/0.49.0 (from Leica Biosystems GT450)\r\n34000x30000 (256x256) JPEG/RGB Q=85|AppMag = 40",
			"Leica Biosystems", "GT450", "wsitools/0.49.0", "aperio.AppMag"},
		{"wsitools conversion naming the maker in upper case", "Aperio Image, wsitools/0.49.0 (from LEICA BIOSYSTEMS GT450)\r\n34000x30000 (256x256) JPEG/RGB Q=85|AppMag = 40",
			"LEICA BIOSYSTEMS", "GT450", "wsitools/0.49.0", "aperio.AppMag"},
		// A wsitools#220 crop of a GT450 scan: the oldest banner is the scanner.
		{"wsitools#220 crop of a GT450 scan", "Aperio Image, wsitools/0.49.0 \r\n34000x30000 [0,0 1000x1000] (256x256) JPEG/RGB Q=85;" +
			"Aperio Leica Biosystems GT450 DX v1.2.4 \n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40",
			"Leica Biosystems", "GT450 DX", "wsitools/0.49.0", "aperio.AppMag"},
		{"GT450 scan with CRLF", "Aperio Leica Biosystems GT450 DX v1.2.4 \r\n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40",
			"Leica Biosystems", "GT450 DX", "Aperio Leica Biosystems GT450 DX v1.2.4", "aperio.AppMag"},
		{"wsitools conversion of a Leica source without a model", "Aperio Image, wsitools/0.49.0 (from Leica Biosystems)\r\n34000x30000 (256x256) JPEG/RGB Q=85|AppMag = 40",
			"Leica Biosystems", "", "wsitools/0.49.0", "aperio.AppMag"},
		{"export of a source with no description", "Aperio Image Library v12.4.7 \r\n100x100 [0,0 10x10] (256x256) JPEG/RGB Q=70;just text|AppMag = 20",
			"Aperio", "", "Aperio Image Library v12.4.7", "aperio.AppMag"},
	} {
		t.Run(c.name, func(t *testing.T) {
			md, err := parseDescription(c.desc)
			if err != nil {
				t.Fatal(err)
			}
			if md.ScannerManufacturer != c.maker || md.ScannerModel != c.model || md.Writer != c.wrote {
				t.Errorf("scanner %q %q, writer %q; want %q %q, %q", md.ScannerManufacturer, md.ScannerModel, md.Writer, c.maker, c.model, c.wrote)
			}
			if _, ok := md.Properties[c.key]; !ok {
				t.Errorf("no property %q in %v", c.key, md.Properties)
			}
			// Every header key is in the expected namespace: none falls back
			// to "svs" or takes a namespace from a two-word maker's name.
			// (The canonical keys, "comments" and "user-name", have no dot.)
			ns := c.key[:strings.IndexByte(c.key, '.')+1]
			for k := range md.Properties {
				if strings.Contains(k, ".") && !strings.HasPrefix(k, ns) {
					t.Errorf("property %q, want the %q namespace", k, ns)
				}
			}
		})
	}
}

// TestGT450Software: a GT450 scan's banner is its writer and its software,
// as before #182; only the scanner it reports changed.
func TestGT450Software(t *testing.T) {
	const banner = "Aperio Leica Biosystems GT450 DX v1.2.4"
	md, err := parseDescription(banner + " \r\n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40|ScanScope ID = SS0001")
	if err != nil {
		t.Fatal(err)
	}
	if md.Writer != banner || len(md.ScannerSoftware) != 1 || md.ScannerSoftware[0] != banner || md.ScannerSerial != "SS0001" {
		t.Errorf("writer %q, software %q, serial %q; want %q, [%q], SS0001", md.Writer, md.ScannerSoftware, md.ScannerSerial, banner, banner)
	}
}

// TestParseDescriptionComments: the newest export's description is
// Properties[PropertyComments], and only when it has one.
func TestParseDescriptionComments(t *testing.T) {
	for _, c := range []struct {
		desc string
		want string
		ok   bool
	}{
		{descCMU1, "", false},
		{descCMU1SmallRegion, "", false},
		{descChain, "third export", true},
		{descChars, " café µm 5°C ?? ", true},
		{descGrundium, "from a Grundium scan", true},
		// Constructed: the newest export has none, an earlier one has.
		{"Aperio Image Library v1\r\n10x10 [0,0 5x5] (256x256) JPEG/RGB Q=70;" + descChain, "", false},
	} {
		md, err := parseDescription(c.desc)
		if err != nil {
			t.Fatalf("parseDescription(%.40q): %v", c.desc, err)
		}
		got, ok := md.Properties[wsireader.PropertyComments]
		if got != c.want || ok != c.ok {
			t.Errorf("%.60q: comments = %q, %v; want %q, %v", c.desc, got, ok, c.want, c.ok)
		}
	}
	// The text after a "|" in the Description box is a property, as
	// ImageScope wrote it.
	md, err := parseDescription(descPipe)
	if err != nil {
		t.Fatal(err)
	}
	if got := md.Properties["aperio.Injected"]; got != "yes" {
		t.Errorf("aperio.Injected = %q, want yes", got)
	}
}

// TestScannerFixtures: real exports report the scanner of their chain's
// oldest banner, name properties after it, and keep the slide's color on a
// thumbnail rebuilt from the pyramid (#177).
func TestScannerFixtures(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	for _, c := range []struct {
		name, maker, model, writer, key string
		thumb                           wsireader.ColorSource
	}{
		{"CMU-1-Small-Region.svs", "Aperio", "", "Aperio Image Library v11.2.1", "aperio.AppMag", wsireader.ColorSourceSlide},
		{"616_description_imagescope.svs", "Grundium", "Ocus", "Aperio Image Library v12.4.7", "grundium.MPP", wsireader.ColorSourceSlide},
		{"cmu1_description_wsitools.svs", "Aperio", "", "Aperio Image Library v0.48.0", "aperio.AppMag", wsireader.ColorSourceSlide},
		// wsitools#220 crops and downsamples, made by wsitools 0.49.0 (wsi-fixtures v20).
		{"cmu1_description_wsitools220.svs", "Aperio", "", "wsitools/0.49.0", "aperio.AppMag", wsireader.ColorSourceSlide},
		{"cmu1_description_1_then_wsitools220.svs", "Aperio", "", "wsitools/0.49.0", "aperio.AppMag", wsireader.ColorSourceSlide},
		{"cmu1_crop_wsitools220.svs", "Aperio", "", "wsitools/0.49.0", "aperio.AppMag", wsireader.ColorSourceSlide},
		{"cmu1_crop_downsample_wsitools220.svs", "Aperio", "", "wsitools/0.49.0", "aperio.AppMag", wsireader.ColorSourceSlide},
		{"cmu1_crop_downsample_description_wsitools220.svs", "Aperio", "", "wsitools/0.49.0", "aperio.AppMag", wsireader.ColorSourceSlide},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, "svs", c.name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("fixture missing: %v", err)
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			md := s.Metadata()
			if md.ScannerManufacturer != c.maker || md.ScannerModel != c.model || md.Writer != c.writer {
				t.Errorf("scanner %q %q, writer %q; want %q %q, %q", md.ScannerManufacturer, md.ScannerModel, md.Writer, c.maker, c.model, c.writer)
			}
			if _, ok := md.Properties[c.key]; !ok {
				t.Errorf("no property %q", c.key)
			}
			for _, a := range s.AssociatedImages() {
				if a.Type() != wsireader.AssociatedThumbnail {
					continue
				}
				if got, _ := s.AssociatedColor(a); got != c.thumb {
					t.Errorf("thumbnail color %v, want %v", got, c.thumb)
				}
			}
		})
	}
}

// TestExportsFixtures reads the ImageScope exports made for #172.
func TestExportsFixtures(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	for _, c := range []struct {
		name         string
		descriptions []string // newest first
	}{
		{"cmu1_description_1_imagescope.svs", []string{"first export"}},
		{"cmu1_description_2_imagescope.svs", []string{"second export; with a semicolon", "first export"}},
		{"cmu1_description_3_imagescope.svs", []string{"third export", "second export; with a semicolon", "first export"}},
		{"cmu1_description_empty_imagescope.svs", []string{""}},
		{"cmu1_description_chars_imagescope.svs", []string{" café µm 5°C ?? "}},
		{"cmu1_description_pipe_imagescope.svs", []string{"before the pipe"}},
		{"616_description_imagescope.svs", []string{"from a Grundium scan"}},
		// wsitools 0.48.0 crops with --description, which write ImageScope's
		// form (the second of an ImageScope export).
		{"cmu1_description_wsitools.svs", []string{"wsitools export; with a semicolon"}},
		{"cmu1_description_1_then_wsitools.svs", []string{"wsitools second export", "first export"}},
		// wsitools#220 output (local until in wsi-fixtures).
		{"cmu1_description_wsitools220.svs", []string{"wsitools export; with a semicolon"}},
		{"cmu1_crop_wsitools220.svs", []string{""}},
		{"cmu1_crop_downsample_wsitools220.svs", []string{"", ""}},
		{"cmu1_crop_downsample_description_wsitools220.svs", []string{"downsampled 2x", ""}},
		{"CMU-1-Small-Region.svs", []string{""}},
		{"590_crop_jpeg70_imagescope.svs", []string{""}},
		{"CMU-1.svs", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(dir, "svs", c.name)
			if _, err := os.Stat(path); err != nil {
				t.Skipf("fixture missing: %v", err)
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			md, ok := MetadataOf(s)
			if !ok {
				t.Fatal("not SVS")
			}
			var got []string
			for _, e := range md.Exports {
				got = append(got, e.Description)
				if !strings.HasPrefix(e.Software, "Aperio Image") || !isGeometry(e.Geometry) {
					t.Errorf("export %+v", e)
				}
			}
			if !reflect.DeepEqual(got, c.descriptions) {
				t.Errorf("descriptions %q, want %q", got, c.descriptions)
			}
			want := ""
			if len(c.descriptions) > 0 {
				want = c.descriptions[0]
			}
			if got := s.Metadata().Properties[wsireader.PropertyComments]; got != want {
				t.Errorf("comments %q, want %q", got, want)
			}
		})
	}
}

// FuzzParseExports: no panic, every export comes from a line of the input,
// and a description of valid UTF-8 is a piece of the input.
func FuzzParseExports(f *testing.F) {
	for _, d := range []string{descCMU1, descCMU1SmallRegion, desc590Crop, descChain, descChars, descPipe, descGrundium, descScaled, descMoved, descFS90, descWsitools, descDownsample} {
		f.Add(d)
	}
	f.Fuzz(func(t *testing.T, desc string) {
		got, _ := parseExports(desc)
		if len(got) > strings.Count(desc, "\n") || len(got) > maxExports {
			t.Fatalf("%d exports from %d lines", len(got), strings.Count(desc, "\n"))
		}
		for _, e := range got {
			if !isGeometry(e.Geometry) || !strings.Contains(desc, e.Geometry) || strings.ContainsAny(e.Geometry, "\r\n|;") {
				t.Fatalf("geometry %q", e.Geometry)
			}
			if utf8.ValidString(desc) && !strings.Contains(desc, e.Description) {
				t.Fatalf("description %q isn't in the input", e.Description)
			}
			if strings.ContainsAny(e.Description, "\r\n|") {
				t.Fatalf("description %q holds a line break or |", e.Description)
			}
		}
	})
}
