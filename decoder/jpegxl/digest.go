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
// can't tell when it rebuilds the wrong JPEG: libjxl 0.12 rebuilt JPEGs
// that libjxl 0.13 had recompressed with differing scan data, and no
// error. ReconstructJPEG checks the digest when the box is there.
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
// rebuilt doesn't match the digest the container records: the libjxl it
// runs on is older than the one that recompressed the JPEG, or the file
// is damaged. Nothing is returned rather than the wrong JPEG.
var ErrJPEGDigestMismatch = errors.New("decoder/jpegxl: the reconstructed JPEG doesn't match its recorded digest")

// HasJPEGReconstruction reports whether src carries JPEG reconstruction
// data libjxl would use: one jbrd box, before the codestream (#156). It
// reads only the container's boxes, so it works in every build.
func HasJPEGReconstruction(src []byte) bool {
	_, ok := codestream.JXLReconstructionData(src)
	return ok
}

// AddJPEGDigest returns jxl, a container with JPEG reconstruction data,
// with a box recording the length and SHA-256 of jpeg, the JPEG it was
// recompressed from, before its codestream. ReconstructJPEG then refuses
// to return any other JPEG (ErrJPEGDigestMismatch). An archiver writing
// reversible JPEG XL should add it. Returns an error for a container
// without reconstruction data or with a digest already.
func AddJPEGDigest(jxl, jpeg []byte) ([]byte, error) {
	if !HasJPEGReconstruction(jxl) {
		return nil, fmt.Errorf("decoder/jpegxl: no JPEG reconstruction data to add a digest to: %w", ErrNoJPEGReconstruction)
	}
	boxes := codestream.JXLBoxes(jxl)
	at := -1
	for _, b := range boxes {
		if isDigestBox(b) {
			return nil, fmt.Errorf("decoder/jpegxl: the container has a JPEG digest already")
		}
		if at < 0 && (b.Type == "jxlc" || b.Type == "jxlp") {
			at = b.Start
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

func isDigestBox(b codestream.JXLBox) bool {
	return b.Type == "uuid" && bytes.HasPrefix(b.Payload, digestUUID)
}

// jpegDigest returns the length and SHA-256 a container records for its
// JPEG; ok is false without a digest box.
func jpegDigest(src []byte) (n uint64, sum []byte, ok bool, err error) {
	for _, b := range codestream.JXLBoxes(src) {
		if !isDigestBox(b) {
			continue
		}
		if ok {
			return 0, nil, false, fmt.Errorf("decoder/jpegxl: two JPEG digest boxes: %w", decoder.ErrCorruptInput)
		}
		p := b.Payload[len(digestUUID):]
		if len(p) < 1 || p[0] != digestVersion {
			return 0, nil, false, fmt.Errorf("decoder/jpegxl: a JPEG digest box of an unknown version: %w", decoder.ErrCorruptInput)
		}
		if len(p) != digestPayloadLen-len(digestUUID) {
			return 0, nil, false, fmt.Errorf("decoder/jpegxl: a JPEG digest box of %d bytes: %w", len(b.Payload), decoder.ErrCorruptInput)
		}
		n, sum, ok = binary.BigEndian.Uint64(p[1:]), p[9:], true
	}
	return n, sum, ok, nil
}

// checkDigest compares a reconstructed JPEG with the container's digest,
// if it has one.
func checkDigest(src, jpeg []byte) error {
	n, sum, ok, err := jpegDigest(src)
	if err != nil || !ok {
		return err
	}
	got := sha256.Sum256(jpeg)
	if uint64(len(jpeg)) != n || !bytes.Equal(got[:], sum) {
		return fmt.Errorf("decoder/jpegxl: rebuilt %d bytes, the digest records %d bytes with another SHA-256 (a libjxl older than the encoder's, or a damaged file): %w",
			len(jpeg), n, ErrJPEGDigestMismatch)
	}
	return nil
}
