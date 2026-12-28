package svs

import "testing"

// Aperio-written thumbnails and wsitools crops' are taken as built from the
// pyramid (#53, #177): a Grundium thumbnail is recolored, a wsitools
// conversion may carry its source's, and other writers are unmeasured. The
// rule reads level 0's description, whose chain marks a crop.
func TestThumbnailFromPyramid(t *testing.T) {
	for desc, want := range map[string]bool{
		"Aperio Image Library v10.0.51\r\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20":                     true,
		"Aperio Image Library v12.4.7 \r\n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70;first export;" + descCMU1:     true,
		"Aperio Image Library vFS90 01\r\n48768x39522 [0,100 47676x39422] (240x240) J2K/KDU Q=70|AppMag = 20":                      true,
		"Aperio Image, Grundium Ocus\r\n|MPP =0.250552|AppMag=40":                                                                  false,
		"Aperio Image, wsitools/0.26.10 (from Aperio)\r\n78000x30462 (256x256) JPEG/RGB Q=85|AppMag = 20|MPP = 0.499":              false,
		"Aperio Image, wsitools/0.26.10 (from Roche VENTANA DP 200)\r\n8192x8192 (1024x1024) JPEG/RGB Q=94|AppMag = 40|MPP = 0.25": false,
		// wsitools#220 crops (cmu1_description_wsitools220.svs and a crop with no description).
		"Aperio Image, wsitools/0.49.0 \r\n46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=85;wsitools export; with a semicolon;" +
			"Aperio Image Library v10.0.51\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20": true,
		"Aperio Image, wsitools/0.49.0 \r\n46000x32914 [0,0 1000x1000] (256x256) JPEG/RGB Q=85;" +
			"Aperio Image Library v10.0.51\n46920x33014 [0,100 46000x32914] (256x256) JPEG/RGB Q=30|AppMag = 20": true,
		// A wsitools#220 downsample keeps the crop's thumbnail, rebuilt from
		// the same pixels (cmu1_crop_downsample_description_wsitools220.svs).
		descDownsample: true,
		// The banner without a crop chain is not a crop.
		"Aperio Image, wsitools/0.49.0 \r\n46000x32914 (256x256) JPEG/RGB Q=85|AppMag = 20": false,
		"Aperio Image": false,
		// GT450 thumbnails are unmeasured (#182 leaves them as they were); an
		// ImageScope export of a GT450 scan rebuilds its thumbnail like any
		// ImageScope export.
		"Aperio Leica Biosystems GT450 DX v1.2.4 \n34000x30000 [0,0,34000x30000] (256x256) JPEG/YCC Q=91|AppMag = 40": false,
		"Aperio Image Library v12.4.7 \r\n126940x88416 [100,100 1000x1000] (256x256) JPEG/RGB Q=70;" +
			"Aperio Leica Biosystems GT450 v1.0.1 \n126940x88416 [0,0,126940x88416] (256x256) JPEG/YCC Q=91|AppMag = 40": true,
	} {
		md, err := parseDescription(desc)
		if err != nil {
			t.Fatalf("parseDescription(%.40q): %v", desc, err)
		}
		if got := thumbnailFromPyramid(md); got != want {
			t.Errorf("thumbnailFromPyramid(%.70q) = %v, want %v", desc, got, want)
		}
	}
}
