package main

import (
	"encoding/json"
	"reflect"
	"sort"
	"testing"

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
	if want := `{"api_version":[1,2],"series":[]}`; string(b) != want {
		t.Errorf("empty list = %s, want %s", b, want)
	}
}
