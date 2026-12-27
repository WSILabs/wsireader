package jpegxl

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/internal/codestream"
)

// A JPEG digest box records, inside a JPEG XL container, the length and
// SHA-256 of the JPEG its reconstruction data rebuilds (#156). libjxl
// can't tell when it rebuilds the wrong JPEG: libjxl 0.11 and 0.12 did, with
// no error, for a 4:4:4 JPEG that libjxl 0.13 recompressed with its
// defaults, which is why ReconstructJPEG needs 0.13 (#166). ReconstructJPEG
// checks the digest when the box is there, whatever the cause of a
// mismatch.
//
// The box is an ISOBMFF uuid box, which JPEG XL readers skip:
//
//	size (4 bytes, big-endian) = 65
//	"uuid"
//	b22143d6-8b31-4365-b84e-72841a5354c0 (16 bytes)
//	version (1 byte) = 1
//	the JPEG's length (8 bytes, big-endian)
//	the JPEG's SHA-256 (32 bytes)
var digestUUID = []byte{0xB2, 0x21, 0x43, 0xD6, 0x8B, 0x31, 0x43, 0x65, 0xB8, 0x4E, 0x72, 0x84, 0x1A, 0x53, 0x54, 0xC0}

const (
	digestVersion    = 1
	digestPayloadLen = 16 + 1 + 8 + sha256.Size // after "uuid"
)

// ErrJPEGDigestMismatch is returned by ReconstructJPEG when the JPEG it
// rebuilt doesn't match the digest the container records: the file is
// damaged, or libjxl rebuilt it wrongly. Nothing is returned rather than
// the wrong JPEG.
//
// The digest guards against those, not against tampering: it isn't keyed,
// and a container whose digest box was taken out reconstructs unchecked.
var ErrJPEGDigestMismatch = errors.New("decoder/jpegxl: the reconstructed JPEG doesn't match its recorded digest")

// HasJPEGReconstruction reports whether src carries JPEG reconstruction
// data libjxl would use: one jbrd box, before the codestream is complete
// (#156). It reads only the container's boxes, so it works in every build.
// libjxl's encoder puts the box after the codestream's headers; one placed
// inside the first frame isn't told apart (see ReconstructJPEG). Whether
// this build can rebuild the JPEG is another question: ReconstructJPEG
// needs libjxl 0.13.
func HasJPEGReconstruction(src []byte) bool {
	_, err := codestream.JXLReconstructionData(src)
	return err == nil
}

// AddJPEGDigest returns jxl, a container with JPEG reconstruction data,
// with a box recording the length and SHA-256 of jpeg, the JPEG it was
// recompressed from, before its codestream. ReconstructJPEG then refuses
// to return any other JPEG (ErrJPEGDigestMismatch). An archiver writing
// reversible JPEG XL should add it. A container with a digest of jpeg
// already is returned unchanged (copied); one with a digest of another
// JPEG returns ErrJPEGDigestMismatch. Returns ErrNoJPEGReconstruction for
// a container without reconstruction data.
func AddJPEGDigest(jxl, jpeg []byte) ([]byte, error) {
	if _, err := codestream.JXLReconstructionData(jxl); err != nil {
		return nil, reconstructionError("can't add a JPEG digest", err)
	}
	d, err := jpegDigest(jxl)
	if err != nil {
		return nil, err
	}
	if d != nil {
		if err := d.check(jpeg); err != nil {
			return nil, fmt.Errorf("decoder/jpegxl: the container has a digest of another JPEG: %w", ErrJPEGDigestMismatch)
		}
		return bytes.Clone(jxl), nil
	}
	boxes, _ := codestream.JXLBoxes(jxl)
	at := -1
	for _, b := range boxes {
		if b.Type == "jxlc" || b.Type == "jxlp" {
			at = b.Start
			break
		}
	}
	if at < 0 {
		return nil, fmt.Errorf("decoder/jpegxl: the container has no codestream box: %w", decoder.ErrCorruptInput)
	}
	sum := sha256.Sum256(jpeg)
	box := binary.BigEndian.AppendUint32(nil, 8+digestPayloadLen)
	box = append(box, "uuid"...)
	box = append(box, digestUUID...)
	box = append(box, digestVersion)
	box = binary.BigEndian.AppendUint64(box, uint64(len(jpeg)))
	box = append(box, sum[:]...)
	out := make([]byte, 0, len(jxl)+len(box))
	out = append(append(append(out, jxl[:at]...), box...), jxl[at:]...)
	return out, nil
}

// reconstructionError wraps an error from codestream.JXLReconstructionData:
// ErrNoJPEGReconstruction for a readable container without the data,
// decoder.ErrCorruptInput for one libjxl would refuse.
func reconstructionError(what string, err error) error {
	if errors.Is(err, codestream.ErrNoJBRD) {
		return fmt.Errorf("decoder/jpegxl: %s: %v: %w", what, err, ErrNoJPEGReconstruction)
	}
	return fmt.Errorf("decoder/jpegxl: %s: %v: %w", what, err, decoder.ErrCorruptInput)
}

func isDigestBox(b codestream.JXLBox) bool {
	return b.Type == "uuid" && bytes.HasPrefix(b.Payload, digestUUID)
}

// jpegDigest is the length and SHA-256 a container records for its JPEG;
// nil without a digest box. A container with no digest before bytes that
// can't be read as boxes, enough of them to hold one, is refused: a digest
// might be there, and an unchecked JPEG could be the wrong one. (Fewer
// can't hold one: DICOM pads an odd-length frame with a zero byte.) A
// digest box of an unknown version is refused for the same reason.
func jpegDigest(src []byte) (*digest, error) {
	boxes, unread := codestream.JXLBoxes(src)
	var d *digest
	for _, b := range boxes {
		if !isDigestBox(b) {
			continue
		}
		if d != nil {
			return nil, fmt.Errorf("decoder/jpegxl: two JPEG digest boxes: %w", decoder.ErrCorruptInput)
		}
		p := b.Payload[len(digestUUID):]
		if len(p) < 1 || p[0] != digestVersion {
			return nil, fmt.Errorf("decoder/jpegxl: a JPEG digest box of an unknown version: %w", decoder.ErrCorruptInput)
		}
		if len(p) != digestPayloadLen-len(digestUUID) {
			return nil, fmt.Errorf("decoder/jpegxl: a JPEG digest box of %d bytes: %w", len(b.Payload), decoder.ErrCorruptInput)
		}
		d = &digest{n: binary.BigEndian.Uint64(p[1:]), sum: p[9:]}
	}
	if d == nil && unread >= 8+digestPayloadLen {
		return nil, fmt.Errorf("decoder/jpegxl: the container's boxes are damaged, so a JPEG digest can't be looked for: %w", decoder.ErrCorruptInput)
	}
	return d, nil
}

type digest struct {
	n   uint64
	sum []byte
}

// check compares a reconstructed JPEG with the digest; a nil digest
// accepts any.
func (d *digest) check(jpeg []byte) error {
	if d == nil {
		return nil
	}
	got := sha256.Sum256(jpeg)
	if uint64(len(jpeg)) != d.n || !bytes.Equal(got[:], d.sum) {
		return fmt.Errorf("decoder/jpegxl: rebuilt %d bytes, the digest records %d bytes with another SHA-256 (a damaged file, or a libjxl bug): %w",
			len(jpeg), d.n, ErrJPEGDigestMismatch)
	}
	return nil
}
