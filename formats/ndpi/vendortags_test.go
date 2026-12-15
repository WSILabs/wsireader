package ndpi_test

import (
	"encoding/binary"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/formats/ndpi"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// CMU-1.ndpi's FileFormat and level-0 AuthCode (wsireader#9, #11), as
// tifffile reads tags 65420 and 65428.
func TestNDPIVendorTagsCMU1(t *testing.T) {
	s, err := wsireader.OpenFile(ndpiFixture(t, "CMU-1.ndpi"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	md, ok := ndpi.MetadataOf(s)
	if !ok {
		t.Fatal("MetadataOf: not NDPI")
	}
	if md.FileFormat != 1 || md.AuthCode != 3916405674 || md.AuthCodeTag != 65428 {
		t.Errorf("FileFormat %d, AuthCode %d (tag %d); want 1, 3916405674 (65428)", md.FileFormat, md.AuthCode, md.AuthCodeTag)
	}
	props := s.Metadata().Properties
	if props["hamamatsu.FileFormat"] != "1" || props["hamamatsu.AuthCode"] != "3916405674" {
		t.Errorf("Properties FileFormat %q, AuthCode %q", props["hamamatsu.FileFormat"], props["hamamatsu.AuthCode"])
	}
	for _, f := range s.Validate().Findings {
		if f.Code == wsireader.CheckUnverifiedVersion || f.Code == wsireader.CheckMissingMetadata {
			t.Errorf("unexpected finding on an unmodified file: %+v", f)
		}
	}
}

// Validate flags a FileFormat other than 1 and a stripped level without an
// AuthCode. The file is CMU-1.ndpi with level 0's two tag entries patched
// in place (65420's value 1 -> 2; 65428 renumbered to the unused 65430,
// which keeps the IFD sorted); it still opens and reads.
func TestNDPIValidateVendorTags(t *testing.T) {
	path := ndpiFixture(t, "CMU-1.ndpi")
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	// Level 0 is the first IFD; NDPI's first-IFD offset is classic TIFF's.
	var hdr [8]byte
	if _, err := f.ReadAt(hdr[:], 0); err != nil {
		t.Fatal(err)
	}
	ifd := int64(binary.LittleEndian.Uint32(hdr[4:]))
	var cnt [2]byte
	if _, err := f.ReadAt(cnt[:], ifd); err != nil {
		t.Fatal(err)
	}
	n := int(binary.LittleEndian.Uint16(cnt[:]))
	entries := make([]byte, 12*n)
	if _, err := f.ReadAt(entries, ifd+2); err != nil {
		t.Fatal(err)
	}
	patches := map[int64][]byte{}
	for i := 0; i < n; i++ {
		e := entries[12*i:]
		at := ifd + 2 + int64(12*i)
		switch binary.LittleEndian.Uint16(e) {
		case 65420:
			patches[at+8] = []byte{2, 0, 0, 0}
		case 65428:
			patches[at] = []byte{0x96, 0xff} // 65430
		}
	}
	if len(patches) != 2 {
		t.Fatalf("found %d of the two level-0 tag entries", len(patches))
	}
	r := &patchedReader{r: f, patches: patches}

	s, err := wsireader.Open(r, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	md, _ := ndpi.MetadataOf(s)
	if md.FileFormat != 2 || md.AuthCodeTag != 0 {
		t.Errorf("patched file: FileFormat %d, AuthCodeTag %d; want 2, 0", md.FileFormat, md.AuthCodeTag)
	}
	// Without cgo the raw tile can't be cropped; the metadata checks above
	// still ran.
	if _, err := s.Default().Levels[0].Tile(0, 0); err != nil && !testutil.NoDecode(err) {
		t.Errorf("patched file no longer reads: %v", err)
	}

	rep, err := wsireader.Validate(r, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	var version, auth bool
	for _, f := range rep.Findings {
		switch {
		case f.Code == wsireader.CheckUnverifiedVersion && strings.Contains(f.Message, "65420"):
			version = f.Severity == wsireader.Warning
		case f.Code == wsireader.CheckMissingMetadata && strings.Contains(f.Message, "AuthCode"):
			auth = f.Level == 0 && f.Severity == wsireader.Warning
		}
	}
	if !version || !auth {
		t.Errorf("findings %+v: want an unverified-version and a level-0 missing-AuthCode warning", rep.Findings)
	}
	if !rep.OK() {
		t.Error("warnings made the report not OK")
	}
}

// patchedReader overlays byte patches on a ReaderAt.
type patchedReader struct {
	r       io.ReaderAt
	patches map[int64][]byte
}

func (p *patchedReader) ReadAt(b []byte, off int64) (int, error) {
	n, err := p.r.ReadAt(b, off)
	for at, v := range p.patches {
		for i, c := range v {
			if pos := at + int64(i) - off; pos >= 0 && pos < int64(n) {
				b[pos] = c
			}
		}
	}
	return n, err
}
