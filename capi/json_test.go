package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/dicom"
)

func TestSeriesListJSON(t *testing.T) {
	list := []dicom.SeriesInfo{
		{SeriesUID: "1.3", LevelCount: 3, InstanceCount: 6, Manufacturer: "Acme", Model: "X", Magnification: 20,
			StudyUID: "1.1", FrameOfReferenceUID: "1.2", ContainerIdentifier: "C1",
			SpecimenIdentifiers: []string{"S1", "S2"}, AccessionNumber: "A", SeriesDescription: "D",
			SeriesNumber: 4, HasSeriesNumber: true, Roles: []string{"VOLUME", "LABEL"},
			OpenPath: "/data/x.dcm", Dominant: true, DuplicateCount: 2,
			Conflicts: []dicom.Conflict{{SOPInstanceUID: "9.9", Paths: []string{"/data/a.dcm", "/data/b.dcm"}}}},
		{SeriesUID: "1.10"}, // every optional value missing; sorts first
	}
	b, err := seriesListJSON(list)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if got := doc["api_version"]; !reflect.DeepEqual(got, []any{float64(apiVersionMajor), float64(apiVersionMinor)}) {
		t.Errorf("api_version = %v", got)
	}
	series := doc["series"].([]any)
	if len(series) != 2 {
		t.Fatalf("series = %v", series)
	}
	wantKeys := []string{"accession_number", "conflicts", "container_identifier", "dominant", "duplicate_count", "frame_of_reference_uid",
		"instance_count", "magnification", "manufacturer", "model", "open_path", "roles",
		"series_description", "series_number", "series_uid", "specimen_identifiers", "study_uid",
		"volume_level_count"}
	for _, e := range series {
		var keys []string
		for k := range e.(map[string]any) {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(keys, wantKeys) {
			t.Errorf("keys = %v\nwant %v", keys, wantKeys)
		}
	}
	empty, full := series[0].(map[string]any), series[1].(map[string]any)
	if empty["series_uid"] != "1.10" || full["series_uid"] != "1.3" {
		t.Errorf("not sorted by series_uid: %v, %v", empty["series_uid"], full["series_uid"])
	}
	for k, want := range map[string]any{
		"series_number": nil, "magnification": nil, "study_uid": "", "container_identifier": "",
		"specimen_identifiers": []any{}, "roles": []any{}, "dominant": false,
		"instance_count": float64(0), "volume_level_count": float64(0), "open_path": "",
		"duplicate_count": float64(0), "conflicts": []any{},
	} {
		if !reflect.DeepEqual(empty[k], want) {
			t.Errorf("empty %s = %#v, want %#v", k, empty[k], want)
		}
	}
	for k, want := range map[string]any{
		"study_uid": "1.1", "frame_of_reference_uid": "1.2", "container_identifier": "C1",
		"specimen_identifiers": []any{"S1", "S2"}, "accession_number": "A", "series_description": "D",
		"series_number": float64(4), "instance_count": float64(6), "volume_level_count": float64(3),
		"roles": []any{"VOLUME", "LABEL"}, "open_path": "/data/x.dcm", "dominant": true,
		"manufacturer": "Acme", "model": "X", "magnification": float64(20),
		"duplicate_count": float64(2),
		"conflicts":       []any{map[string]any{"sop_instance_uid": "9.9", "paths": []any{"/data/a.dcm", "/data/b.dcm"}}},
	} {
		if !reflect.DeepEqual(full[k], want) {
			t.Errorf("full %s = %#v, want %#v", k, full[k], want)
		}
	}

	// No series: an empty array, not null.
	b, err = seriesListJSON(nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := fmt.Sprintf(`{"api_version":[%d,%d],"series":[]}`, apiVersionMajor, apiVersionMinor); string(b) != want {
		t.Errorf("empty list = %s, want %s", b, want)
	}
}

// TestPyramidJSON: a pyramid's channels, focal planes and nominal plane
// (API 2.0), and levels from its plane (0, nominal) without focal_plane.
func TestPyramidJSON(t *testing.T) {
	levels := func(w int) []wsireader.Level {
		return []wsireader.Level{
			{Index: 0, Size: wsireader.Size{W: w, H: 100}, TileSize: wsireader.Size{W: 64, H: 64},
				Grid: wsireader.Size{W: 4, H: 2}, Downsample: 1, MPP: wsireader.MPP{X: 0.25, Y: 0.25},
				Compression: wsireader.CompressionJPEG},
			{Index: 1, Size: wsireader.Size{W: w / 2, H: 50}, TileSize: wsireader.Size{W: 64, H: 64},
				Grid: wsireader.Size{W: 2, H: 1}, Downsample: 2, Compression: wsireader.CompressionJPEG},
		}
	}
	pyr := &wsireader.Pyramid{
		Index: 1,
		Name:  "fluo",
		Channels: []wsireader.Channel{
			{Name: "DAPI", Color: &wsireader.RGB{R: 0, G: 0, B: 255}, Samples: 1, BitsStored: 12, Component: -1,
				Properties: map[string]string{"emission_nm": "461"}},
			{Name: "", Samples: 1, BitsStored: 8, Component: 2},
		},
		FocalPlanes:                 []wsireader.FocalPlane{{OffsetMicrons: -1.5}, {OffsetMicrons: 0}, {OffsetMicrons: 1.5}},
		NominalFocalPlane:           1,
		ExtendedDepthOfField:        true,
		EDFFocalPlanes:              5,
		EDFFocalPlaneSpacingMicrons: 0.5,
		Regions: []wsireader.Region{
			{Size: wsireader.Size{W: 100, H: 50}},
			{Origin: wsireader.Point{X: 120, Y: 40}, Size: wsireader.Size{W: 136, H: 60}},
		},
		Planes: []wsireader.Plane{
			{C: 0, Z: 0, Levels: levels(999)}, // not the nominal plane: its levels must not show
			{C: 0, Z: 1, Levels: levels(256)},
			{C: 1, Z: 1, Levels: levels(256)},
		},
	}
	jp, err := pyramidJSON(pyr)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(jp)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]any{
		"index": float64(1), "name": "fluo", "nominal_focal_plane": float64(1), "extended_depth_of_field": true,
		"edf_focal_planes": float64(5), "edf_focal_plane_spacing_microns": 0.5, "focal_plane_spacing_unknown": false,
		"channels": []any{
			map[string]any{"name": "DAPI", "samples": float64(1), "bits_stored": float64(12),
				"color": []any{float64(0), float64(0), float64(255)}, "component": float64(-1),
				"properties": map[string]any{"emission_nm": "461"}},
			map[string]any{"name": "", "samples": float64(1), "bits_stored": float64(8),
				"color": nil, "component": float64(2), "properties": map[string]any{}},
		},
		"focal_planes": []any{
			map[string]any{"offset_microns": -1.5}, map[string]any{"offset_microns": float64(0)},
			map[string]any{"offset_microns": 1.5},
		},
		"regions": []any{
			map[string]any{"x": float64(0), "y": float64(0), "width": float64(100), "height": float64(50)},
			map[string]any{"x": float64(120), "y": float64(40), "width": float64(136), "height": float64(60)},
		},
	} {
		if !reflect.DeepEqual(doc[k], want) {
			t.Errorf("%s = %#v\nwant %#v", k, doc[k], want)
		}
	}
	lv := doc["levels"].([]any)
	if len(lv) != 2 {
		t.Fatalf("levels = %v", lv)
	}
	l0 := lv[0].(map[string]any)
	if got := l0["size"]; !reflect.DeepEqual(got, []any{float64(256), float64(100)}) {
		t.Errorf("level 0 size %v: not the nominal plane's", got)
	}
	var keys []string
	for k := range l0 {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	wantKeys := []string{"compression", "downsample", "grid", "mpp", "overlap_mode", "overlapping",
		"size", "stitched_grid", "tile_overlap", "tile_size"}
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Errorf("level keys = %v\nwant %v", keys, wantKeys)
	}

	// No plane at (0, nominal): an error, not a pyramid without levels.
	pyr.Planes = pyr.Planes[2:]
	if _, err := pyramidJSON(pyr); err == nil {
		t.Error("pyramid without a (0, nominal) plane: no error")
	}
}
