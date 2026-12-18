package jpeg

import (
	"encoding/binary"
	"fmt"
)

// CheckStructure walks a JPEG's markers, without decoding, and reports the
// first break in its structure: no SOI at the start, a second SOI, a
// segment running past the end, or no EOI before the data runs out. A
// stream that passes can still decode wrong; one that fails can't be
// decoded whole. Bytes after the EOI are ignored (DICOM pads a frame to
// even length; TIFF writers sometimes leave slack).
//
// Entropy-coded data after each SOS is skipped to the next marker: 0xFF
// 0x00 (a stuffed byte), RSTn and 0xFF fill bytes are part of it. In a
// JPEG-LS scan (SOF55), 0xFF followed by a byte below 0x80 is data too
// (ITU-T T.87 bit stuffing).
func CheckStructure(b []byte) error {
	if len(b) < 2 || b[0] != 0xFF || Marker(b[1]) != SOI {
		return fmt.Errorf("%w: doesn't start with an SOI marker", ErrBadJPEG)
	}
	jpegLS := false
	i := 2
	for {
		// A marker: 0xFF, any number of 0xFF fill bytes, then its code.
		if i >= len(b) {
			return fmt.Errorf("%w: ends at byte %d without an EOI marker", ErrBadJPEG, len(b))
		}
		if b[i] != 0xFF {
			return fmt.Errorf("%w: byte %d is 0x%02X, not a marker", ErrBadJPEG, i, b[i])
		}
		at := i
		for i < len(b) && b[i] == 0xFF {
			i++
		}
		if i >= len(b) {
			return fmt.Errorf("%w: ends at byte %d without an EOI marker", ErrBadJPEG, len(b))
		}
		m := Marker(b[i])
		i++
		switch {
		case m == 0x00:
			return fmt.Errorf("%w: a stuffed 0xFF00 outside scan data at byte %d", ErrBadJPEG, at)
		case m == SOI:
			return fmt.Errorf("%w: a second SOI marker at byte %d", ErrBadJPEG, at)
		case m == EOI:
			return nil
		case m.isStandalone():
			continue // TEM, or an RSTn between segments
		}
		if i+2 > len(b) {
			return fmt.Errorf("%w: marker 0x%02X at byte %d is cut off", ErrBadJPEG, byte(m), at)
		}
		n := int(binary.BigEndian.Uint16(b[i:]))
		if n < 2 {
			return fmt.Errorf("%w: marker 0x%02X at byte %d has length %d", ErrBadJPEG, byte(m), at, n)
		}
		if i+n > len(b) {
			return fmt.Errorf("%w: marker 0x%02X at byte %d runs %d bytes past the end", ErrBadJPEG, byte(m), at, i+n-len(b))
		}
		i += n
		if m == 0xF7 { // SOF55: JPEG-LS
			jpegLS = true
		}
		if m != SOS {
			continue
		}
		// Entropy-coded data, to the next marker.
		for {
			if i >= len(b) {
				return fmt.Errorf("%w: scan data runs to the end (byte %d) without an EOI marker", ErrBadJPEG, len(b))
			}
			if b[i] != 0xFF {
				i++
				continue
			}
			if i+1 >= len(b) {
				return fmt.Errorf("%w: scan data runs to the end (byte %d) without an EOI marker", ErrBadJPEG, len(b))
			}
			next := b[i+1]
			if next == 0x00 || (next >= byte(RST0) && next <= byte(RST0)+7) || (jpegLS && next < 0x80) {
				i += 2
				continue
			}
			if next == 0xFF {
				i++ // a fill byte before a marker
				continue
			}
			break // a marker: the outer loop reads it
		}
	}
}
