package dicom

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/wsilabs/wsireader"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// nativePixelData returns a minimal instance body: a defined-length (native)
// PixelData element (7FE0,0010) OB holding pix.
func nativePixelData(pix []byte) []byte {
	b := []byte{0xE0, 0x7F, 0x10, 0x00, 'O', 'B', 0, 0, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(b[8:], uint32(len(pix)))
	return append(b, pix...)
}

// An associated instance's own ICC Profile (0028,2000) describes it (opentile-go#147):
// buildAssociated keeps it, the image reports it through
// wsireader.ICCProfiler, and the Slide's color rule classifies it as its own
// profile, or none when the instance has no profile.
func TestAssociatedImageICCProfile(t *testing.T) {
	var _ wsireader.ICCProfiler = (*associatedImage)(nil)
	icc := []byte("instance-profile")
	pix := rgbRaster(2, 2)
	var s series
	for _, p := range [][]byte{icc, nil} {
		s.associated = append(s.associated, assocInfo{role: "LABEL", inst: idicom.Instance{
			Path: "label.dcm", TotalCols: 2, TotalRows: 2, SamplesPerPixel: 3,
			Photometric: "RGB", TransferSyntax: "1.2.840.10008.1.2.1", ICCProfile: p,
		}})
	}
	blob := append([]byte("X"), nativePixelData(pix)...)
	for i := range s.associated {
		s.associated[i].inst.PixelData = locate(t, blob)
	}
	open := blobOpener(map[string][]byte{"label.dcm": blob}, nil)
	got := buildAssociated(s, open)
	if len(got) != 2 {
		t.Fatalf("buildAssociated returned %d images, want 2", len(got))
	}
	var slide wsireader.Slide // AssociatedColor reads only the image
	for i, c := range []struct {
		icc  []byte
		want wsireader.ColorSource
	}{
		{icc, wsireader.ColorSourceOwn},
		{nil, wsireader.ColorSourceNone},
	} {
		p, ok := got[i].(wsireader.ICCProfiler)
		if !ok {
			t.Fatalf("image %d does not implement wsireader.ICCProfiler", i)
		}
		if !bytes.Equal(p.ICCProfile(), c.icc) {
			t.Errorf("image %d: ICCProfile = %q, want %q", i, p.ICCProfile(), c.icc)
		}
		src, prof := slide.AssociatedColor(got[i])
		if src != c.want || !bytes.Equal(prof, c.icc) {
			t.Errorf("image %d: AssociatedColor = %v, %q; want %v, %q", i, src, prof, c.want, c.icc)
		}
	}
}
