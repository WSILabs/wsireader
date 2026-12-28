package tests

import (
	"os"
	"path/filepath"
	"testing"
)

// publicFixtures is every fixture in the public WSILabs/wsi-fixtures corpus
// (v20; its manifest.json is authoritative), as paths under WSIREADER_TESTDIR.
// DICOM series are folders; a MIRAX slide is its .mrxs file (its data folder
// sits beside it).
var publicFixtures = []string{
	"svs/CMU-1-Small-Region.svs",
	"svs/239551.svs",
	"svs/590_crop_jp2k_imagescope.svs",
	"svs/590_crop_jpeg70_imagescope.svs",
	"svs/590_crop_lzw_imagescope.tif",
	"svs/590_crop_none_imagescope.tif",
	"svs/cmu1_description_1_imagescope.svs",
	"svs/cmu1_description_2_imagescope.svs",
	"svs/cmu1_description_3_imagescope.svs",
	"svs/cmu1_description_empty_imagescope.svs",
	"svs/cmu1_description_chars_imagescope.svs",
	"svs/cmu1_description_pipe_imagescope.svs",
	"svs/616_description_imagescope.svs",
	"svs/cmu1_description_wsitools.svs",
	"svs/cmu1_description_1_then_wsitools.svs",
	"svs/cmu1_description_wsitools220.svs",
	"svs/cmu1_description_1_then_wsitools220.svs",
	"svs/cmu1_crop_wsitools220.svs",
	"svs/cmu1_crop_downsample_wsitools220.svs",
	"svs/cmu1_crop_downsample_description_wsitools220.svs",
	"ndpi/CMU-1.ndpi",
	"philips-tiff/Philips-4.tiff",
	"generic-tiff/CMU-1-Small-Region.stripped.tiff",
	"ome-tiff/CMU-1-Small-Region.ome.tiff",
	"ome-tiff/LuCa-7color_crop.ome.tiff",
	"ome-tiff/XT375_crop.ome.tif",
	"ome-tiff/retina_large_crop.ome.tiff",
	"ome-tiff/3DHISTECH-ZSTACK-crop.ome.tiff",
	"bif/Ventana-1.bif",
	"cog-wsi/CMU-1-Small-Region_cog-wsi.tiff",
	"dicom/3DHISTECH-JP2K",
	"dicom/3DHISTECH-HTJ2K",
	"dicom/scan_621_grundium_dicom",
	"dicom/Leica-4",
	"dicom/IDC-TCGA-LUAD",
	"dicom/IDC-TCGA-STAD",
	"dicom/IDC-TCGA-HNSC",
	"dicom/IDC-HTAN-OHSU",
	"dicom/IDC-HTAN-WUSTL",
	"dicom/IDC-HTAN-TNP-SARDANA",
	"dicom/3DHISTECH-ZSTACK-crop",
	"mrxs/CMU-1-Saved-1_2.mrxs",
	"mrxs/CMU-1-Saved-1_2",
	"mrxs/CMU-1-Saved-1_16.mrxs",
	"mrxs/CMU-1-Saved-1_16",
	"qptiff/HandEcompressed_crop.qptiff",
	"qptiff/LuCa-7color_crop.qptiff",
}

// TestPublicFixturesPresent fails when CI's fixture corpus is missing a
// fixture, which would otherwise make every test using it skip silently: a
// skip looks like a pass (#23). It runs only when
// WSIREADER_REQUIRE_PUBLIC_FIXTURES is set, as CI's fixture download steps
// do; local runs with a partial sample_files skip it.
func TestPublicFixturesPresent(t *testing.T) {
	if os.Getenv("WSIREADER_REQUIRE_PUBLIC_FIXTURES") == "" {
		t.Skip("WSIREADER_REQUIRE_PUBLIC_FIXTURES not set")
	}
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Fatal("WSIREADER_REQUIRE_PUBLIC_FIXTURES is set but WSIREADER_TESTDIR is not")
	}
	for _, f := range publicFixtures {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("public fixture %s missing from %s: %v", f, dir, err)
		}
	}
}
