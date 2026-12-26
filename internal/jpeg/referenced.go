package jpeg

import (
	"encoding/binary"
	"fmt"
)

// tableRef names a quantization table ('Q') or a DC ('D') or AC ('A')
// Huffman table by its 0–3 destination.
type tableRef struct {
	class byte
	id    byte
}

// ReferencedTables returns prefix, a level's splice prefix (DQT and DHT
// segments, maybe an APP14), keeping only the tables jpg's frame and
// scans use (#156). A table jpg defines itself before its frame header
// isn't taken from prefix, and of a table prefix defines twice only the
// last definition, the one in effect, stays. Segments other than DQT and
// DHT stay as they are; a DQT or DHT segment left with no table is
// dropped.
//
// jpg is a tile as stored (a tile body) or that tile with a prefix
// spliced in before its first scan. Splicing puts tables after the frame
// header, so both give the same result, provided the tile's first FF DA
// bytes are its SOS marker (SpliceJPEGTile splices there), as in every
// local sample.
//
// libjxl can't keep JPEG reconstruction data for a JPEG defining a
// quantization table it doesn't use whose values differ from the used
// one, which Philips, ImageScope and other writers' JPEGTables do; an
// earlier definition of a table defined again is such a table.
func ReferencedTables(prefix, jpg []byte) ([]byte, error) {
	segs, err := prefixSegments(prefix)
	if err != nil {
		return nil, err
	}
	refs, err := tableRefs(jpg)
	if err != nil {
		return nil, err
	}
	// The last definition of each table: [segment, table] indexes.
	last := map[tableRef][2]int{}
	for si, s := range segs {
		for ti, t := range s.tables {
			last[t.ref] = [2]int{si, ti}
		}
	}
	out := make([]byte, 0, len(prefix))
	for si, s := range segs {
		if s.marker != byte(DQT) && s.marker != byte(DHT) {
			out = append(out, prefix[s.start:s.end]...)
			continue
		}
		var keep []byte
		for ti, t := range s.tables {
			if refs[t.ref] && last[t.ref] == [2]int{si, ti} {
				keep = append(keep, s.payload[t.start:t.end]...)
			}
		}
		if len(keep) == 0 {
			continue
		}
		out = append(out, 0xFF, s.marker)
		out = binary.BigEndian.AppendUint16(out, uint16(len(keep)+2))
		out = append(out, keep...)
	}
	return out, nil
}

type prefixSegment struct {
	marker     byte
	start, end int // the whole segment in prefix
	payload    []byte
	tables     []tableSpan
}

type tableSpan struct {
	ref        tableRef
	start, end int // in payload
}

// prefixSegments parses a splice prefix: marker segments with lengths,
// no SOI, no entropy-coded data.
func prefixSegments(prefix []byte) ([]prefixSegment, error) {
	var segs []prefixSegment
	for i := 0; i < len(prefix); {
		if len(prefix)-i < 4 || prefix[i] != 0xFF {
			return nil, fmt.Errorf("%w: splice prefix: no marker segment at byte %d", ErrBadJPEG, i)
		}
		n := int(binary.BigEndian.Uint16(prefix[i+2:]))
		if n < 2 || n > len(prefix)-i-2 {
			return nil, fmt.Errorf("%w: splice prefix: segment at byte %d has length %d", ErrBadJPEG, i, n)
		}
		s := prefixSegment{marker: prefix[i+1], start: i, end: i + 2 + n, payload: prefix[i+4 : i+2+n]}
		tables, err := segmentTables(s.marker, s.payload)
		if err != nil {
			return nil, fmt.Errorf("splice prefix: %w", err)
		}
		s.tables = tables
		segs = append(segs, s)
		i = s.end
	}
	return segs, nil
}

// segmentTables lists the tables in a DQT or DHT payload (none for other
// markers).
func segmentTables(marker byte, p []byte) ([]tableSpan, error) {
	var tables []tableSpan
	for i := 0; i < len(p); {
		start := i
		var ref tableRef
		switch Marker(marker) {
		case DQT:
			pq, tq := p[i]>>4, p[i]&15
			if pq > 1 || tq > 3 {
				return nil, fmt.Errorf("%w: DQT table Pq=%d Tq=%d", ErrBadJPEG, pq, tq)
			}
			ref = tableRef{'Q', tq}
			i += 1 + 64*(1+int(pq))
		case DHT:
			tc, th := p[i]>>4, p[i]&15
			if tc > 1 || th > 3 || len(p)-i < 17 {
				return nil, fmt.Errorf("%w: DHT table Tc=%d Th=%d", ErrBadJPEG, tc, th)
			}
			n := 0
			for _, c := range p[i+1 : i+17] {
				n += int(c)
			}
			ref = tableRef{'D', th}
			if tc == 1 {
				ref.class = 'A'
			}
			i += 17 + n
		default:
			return nil, nil
		}
		if i > len(p) {
			return nil, fmt.Errorf("%w: %02X table runs past its segment", ErrBadJPEG, marker)
		}
		tables = append(tables, tableSpan{ref, start, i})
	}
	return tables, nil
}

// tableRefs walks jpg's marker segments and scans and returns the tables
// its frame header and scan headers name, less those it defines before its
// frame header.
func tableRefs(jpg []byte) (map[tableRef]bool, error) {
	if len(jpg) < 2 || jpg[0] != 0xFF || Marker(jpg[1]) != SOI {
		return nil, fmt.Errorf("%w: no SOI", ErrBadJPEG)
	}
	own := map[tableRef]bool{}
	refs := map[tableRef]bool{}
	use := func(t tableRef) {
		if !own[t] {
			refs[t] = true
		}
	}
	sawSOF := false
	for i := 2; i < len(jpg); {
		if jpg[i] != 0xFF {
			return nil, fmt.Errorf("%w: no marker at byte %d", ErrBadJPEG, i)
		}
		if i+1 >= len(jpg) {
			break
		}
		m := Marker(jpg[i+1])
		switch {
		case m == 0xFF: // fill byte
			i++
			continue
		case m == EOI:
			return refs, nil
		case m.isStandalone():
			i += 2
			continue
		}
		if len(jpg)-i < 4 {
			return nil, fmt.Errorf("%w: truncated marker segment at byte %d", ErrBadJPEG, i)
		}
		n := int(binary.BigEndian.Uint16(jpg[i+2:]))
		if n < 2 || n > len(jpg)-i-2 {
			return nil, fmt.Errorf("%w: segment at byte %d has length %d", ErrBadJPEG, i, n)
		}
		p := jpg[i+4 : i+2+n]
		next := i + 2 + n
		switch {
		case m == DQT || m == DHT:
			tables, err := segmentTables(byte(m), p)
			if err != nil {
				return nil, err
			}
			if !sawSOF {
				for _, t := range tables {
					own[t.ref] = true
				}
			}
		case isSOF(m):
			sof, err := ParseSOF(p)
			if err != nil {
				return nil, err
			}
			sawSOF = true
			for _, c := range sof.Components {
				use(tableRef{'Q', c.QuantTableID})
			}
		case m == SOS:
			if len(p) < 1 || len(p) < 1+2*int(p[0])+3 {
				return nil, fmt.Errorf("%w: short SOS header", ErrBadJPEG)
			}
			ns := int(p[0])
			ss, se := p[1+2*ns], p[2+2*ns]
			for c := 0; c < ns; c++ {
				td, ta := p[2+2*c]>>4, p[2+2*c]&15
				if ss == 0 {
					use(tableRef{'D', td})
				}
				if se > 0 {
					use(tableRef{'A', ta})
				}
			}
			// The entropy-coded data runs to the next marker other than a
			// stuffed 0xFF00 or a restart marker.
			for next < len(jpg)-1 && !(jpg[next] == 0xFF && jpg[next+1] != 0 && !Marker(jpg[next+1]).isRST()) {
				next++
			}
			if next >= len(jpg)-1 {
				return refs, nil // no EOI: what was read is what's referenced
			}
		}
		i = next
	}
	return refs, nil
}

// isSOF reports whether m starts a frame: SOF0–SOF15 less DHT, JPG and DAC.
func isSOF(m Marker) bool {
	return m >= 0xC0 && m <= 0xCF && m != DHT && m != 0xC8 && m != 0xCC
}

func (m Marker) isRST() bool { return m >= RST0 && m <= RST0+7 }
