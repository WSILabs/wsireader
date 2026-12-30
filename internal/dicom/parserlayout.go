package dicom

import (
	"bytes"
	"encoding/binary"
	"errors"
	"sync"

	"github.com/WSILabs/dicom"
	"github.com/WSILabs/dicom/pkg/tag"
)

// The header walk and the dataset parser (github.com/WSILabs/dicom) must read
// every value length the same way. The parser allocates each value at its
// declared length before reading it, so the walk checks every length first
// and the parser sees only checked bytes (#133). Explicit VR has two element
// header layouts (PS3.5 Table 7.1-1): a 2-byte length, or two reserved bytes
// and a 4-byte length. The walk follows the standard (longVR). Versions of
// the parser up to v1.1.0-wsilabs.2 read OV, SV and UV with a 2-byte length:
// after an Extended Offset Table (OV) the parser read the real length as the
// next tag, lost sync, and declared values of hundreds of megabytes (#202).
// Every version reads "NA", which is no VR, with a 4-byte length.
//
// parserAgrees asks the linked parser how it reads a VR, once per VR, rather
// than assuming a version: a program that imports wsireader may build it
// against another version of the parser.
func parserAgrees(vr string) bool {
	if vr == "SQ" {
		// The walk descends into sequences itself, and no parser reads one
		// at all if it gets their header wrong.
		return true
	}
	if v, ok := parserLayout.Load(vr); ok {
		return v.(bool)
	}
	ok := probeParser(vr)
	parserLayout.Store(vr, ok)
	return ok
}

// parserLayout caches parserAgrees: VR → whether the parser reads that VR's
// header as the walk does.
var parserLayout sync.Map

// parserReadsUN reports whether the linked parser reads a UN of undefined
// length as Implicit VR Little Endian whatever the transfer syntax, as PS3.5
// 6.2.2 says and the walk does. Versions up to v1.1.0-wsilabs.4 read it as
// the file's syntax, so the walk cut or refused one (#203); from .5 it
// needn't. Asked of the parser once, as parserAgrees is.
func parserReadsUN() bool {
	unOnce.Do(func() { unAgrees = probeUN() })
	return unAgrees
}

var (
	unOnce   sync.Once
	unAgrees bool
)

// probeUN parses an Explicit VR file holding the UNs of undefined length the
// walk hands the parser once it agrees: a standard sequence written as UN at
// the top level, and a private UN nested in an Explicit VR sequence's item,
// each holding one Implicit VR element, then an Explicit VR LO. The parser
// agrees if it reads all three. Read as Explicit VR, an inner element's
// value bytes become a tag and what follows a VR and a 2-byte length: at
// most 64 KiB.
func probeUN() (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	ts := probeElement(tag.TransferSyntaxUID, "UI", []byte("1.2.840.10008.1.2.1\x00"))
	var b []byte
	b = append(b, make([]byte, 128)...)
	b = append(b, "DICM"...)
	b = append(b, probeElement(tag.FileMetaInformationGroupLength, "UL", binary.LittleEndian.AppendUint32(nil, uint32(len(ts))))...)
	b = append(b, ts...)
	le := binary.LittleEndian
	implicit := func(t tag.Tag, length uint32, value []byte) []byte {
		e := le.AppendUint16(nil, t.Group)
		e = le.AppendUint16(e, t.Element)
		e = le.AppendUint32(e, length)
		return append(e, value...)
	}
	explicitOpen := func(t tag.Tag, vr string) []byte {
		e := le.AppendUint16(nil, t.Group)
		e = le.AppendUint16(e, t.Element)
		e = append(e, vr...)
		e = append(e, 0, 0)
		return le.AppendUint32(e, UndefinedLength)
	}
	closeItem := func() []byte {
		return append(implicit(tag.ItemDelimitationItem, 0, nil), implicit(tag.SequenceDelimitationItem, 0, nil)...)
	}
	// Shared Functional Groups as UN, holding Pixel Spacing.
	b = append(b, explicitOpen(tag.SharedFunctionalGroupsSequence, "UN")...)
	b = append(b, implicit(tag.Item, UndefinedLength, nil)...)
	b = append(b, implicit(tag.PixelSpacing, 4, []byte(`1\1 `))...)
	b = append(b, closeItem()...)
	// A private UN nested in Specimen Description Sequence's item.
	b = append(b, explicitOpen(tag.SpecimenDescriptionSequence, "SQ")...)
	b = append(b, implicit(tag.Item, UndefinedLength, nil)...)
	b = append(b, explicitOpen(probeTag, "UN")...)
	b = append(b, implicit(tag.Item, UndefinedLength, nil)...)
	b = append(b, implicit(probeSentinel, 4, []byte("priv"))...)
	b = append(b, closeItem()...)
	b = append(b, closeItem()...)
	b = append(b, probeElement(tag.StudyDescription, "LO", []byte("OK"))...)
	ds, err := dicom.Parse(bytes.NewReader(b), int64(len(b)), nil)
	if err != nil {
		return false
	}
	inner, err := ds.FindElementByTagNested(probeSentinel)
	if err != nil {
		return false
	}
	if v, _ := inner.Value.GetValue().([]byte); string(v) != "priv" {
		return false
	}
	ps, err := ds.FindElementByTagNested(tag.PixelSpacing)
	if err != nil {
		return false
	}
	if v, _ := ps.Value.GetValue().([]string); len(v) != 2 || v[0] != "1" {
		return false
	}
	s, err := ds.FindElementByTag(tag.StudyDescription)
	if err != nil {
		return false
	}
	got, _ := s.Value.GetValue().([]string)
	return len(got) == 1 && got[0] == "OK"
}

var (
	probeTag      = tag.Tag{Group: 0x0009, Element: 0x1010}
	probeSentinel = tag.Tag{Group: 0x0009, Element: 0x1011}
)

// probeParser parses a small Explicit VR Little Endian file: one element of
// the VR, encoded as the walk reads it, then an LO element. The parser agrees
// if it reads both. The value's bytes keep every misreading small: a 2-byte
// reading of a 4-byte layout, or the reverse, declares at most 64 KiB before
// it runs out of input.
func probeParser(vr string) bool {
	value := []byte{1, 0, 0, 0, ' ', ' ', ' ', ' '}
	ts := probeElement(tag.TransferSyntaxUID, "UI", []byte("1.2.840.10008.1.2.1\x00"))
	var b []byte
	b = append(b, make([]byte, 128)...)
	b = append(b, "DICM"...)
	b = append(b, probeElement(tag.FileMetaInformationGroupLength, "UL", binary.LittleEndian.AppendUint32(nil, uint32(len(ts))))...)
	b = append(b, ts...)
	b = append(b, probeElement(probeTag, vr, value)...)
	b = append(b, probeElement(probeSentinel, "LO", []byte("OK"))...)

	var ds dicom.Dataset
	var err error
	func() {
		defer func() {
			if recover() != nil {
				err = errProbePanic
			}
		}()
		ds, err = dicom.Parse(bytes.NewReader(b), int64(len(b)), nil)
	}()
	if err != nil {
		return false
	}
	e, err := ds.FindElementByTag(probeTag)
	if err != nil || e.RawValueRepresentation != vr || e.ValueLength != uint32(len(value)) {
		return false
	}
	s, err := ds.FindElementByTag(probeSentinel)
	if err != nil {
		return false
	}
	got, ok := s.Value.GetValue().([]string)
	return ok && len(got) == 1 && got[0] == "OK"
}

var errProbePanic = errors.New("dicom: the parser panicked on the probe")

// probeElement encodes one Explicit VR Little Endian element in the layout
// the walk reads.
func probeElement(t tag.Tag, vr string, value []byte) []byte {
	b := binary.LittleEndian.AppendUint16(nil, t.Group)
	b = binary.LittleEndian.AppendUint16(b, t.Element)
	b = append(b, vr...)
	if longVR(vr) {
		b = append(b, 0, 0)
		b = binary.LittleEndian.AppendUint32(b, uint32(len(value)))
	} else {
		b = binary.LittleEndian.AppendUint16(b, uint16(len(value)))
	}
	return append(b, value...)
}
