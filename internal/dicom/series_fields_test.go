package dicom

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// localDICOM returns $WSIREADER_TESTDIR/dicom/<name>, skipping when absent.
func localDICOM(t *testing.T, name string) string {
	t.Helper()
	base := os.Getenv("WSIREADER_TESTDIR")
	if base == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	dir := filepath.Join(base, "dicom", name)
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("%s fixture not present: %v", name, err)
	}
	return dir
}

func TestParseInstanceSeriesFields(t *testing.T) {
	cases := []struct {
		fixture, file string
		want          Instance
	}{
		{"3DHISTECH-JP2K", "000010.dcm", Instance{
			SeriesUID:           "2.25.136442225281759786635460287190404012567",
			StudyUID:            "2.25.229657274315044610913259338298080404914",
			FrameOfReferenceUID: "2.25.260343734137031447471692274441905945424",
			ContainerIdentifier: "826",
			SpecimenIdentifiers: []string{"Unknown_0_20210527083722"},
			AccessionNumber:     "A20210527083722",
			SeriesDescription:   "",
			SeriesNumber:        "", // present but empty
		}},
		{"scan_621_grundium_dicom", "scan_621__label.dcm", Instance{
			SeriesUID:           "1.2.246.606.1.3.0.3447.1778024193.102559",
			StudyUID:            "1.2.246.606.1.2.0.3447.1778024193.102560",
			FrameOfReferenceUID: "1.2.246.606.1.3.0.3447.1778024193.102561",
			ContainerIdentifier: "scan_621_",
			SpecimenIdentifiers: []string{"scan_621_"},
			AccessionNumber:     "",
			SeriesDescription:   "",
			SeriesNumber:        "1",
		}},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			in, err := ParseInstance(filepath.Join(localDICOM(t, c.fixture), c.file))
			if err != nil {
				t.Fatalf("ParseInstance: %v", err)
			}
			got := Instance{
				SeriesUID:           in.SeriesUID,
				StudyUID:            in.StudyUID,
				FrameOfReferenceUID: in.FrameOfReferenceUID,
				ContainerIdentifier: in.ContainerIdentifier,
				SpecimenIdentifiers: in.SpecimenIdentifiers,
				AccessionNumber:     in.AccessionNumber,
				SeriesDescription:   in.SeriesDescription,
				SeriesNumber:        in.SeriesNumber,
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("series fields\n got %+v\nwant %+v", got, c.want)
			}
		})
	}
}

func TestCleanStr(t *testing.T) {
	for in, want := range map[string]string{"": "", " 12 ": "12", "1.2.3\x00": "1.2.3", "a b": "a b"} {
		if got := cleanStr(in); got != want {
			t.Errorf("cleanStr(%q) = %q, want %q", in, got, want)
		}
	}
}
