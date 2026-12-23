package szi

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"io"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// sziWithTile builds a 1×1 SZI whose tile entry has the header h and holds
// data as it is.
func sziWithTile(t *testing.T, h zip.FileHeader, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range []struct{ name, body string }{
		{"root/root.dzi", boundManifest},
		{"root/scan-properties.xml", boundProperties},
	} {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(e.body))
	}
	h.Name = "root/root_files/0/0_0.jpeg"
	w, err := zw.CreateRaw(&h)
	if err != nil {
		t.Fatal(err)
	}
	w.Write(data)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Tile and TileInto read a tile entry to its end, as TileReader does, so
// that archive/zip checks its CRC-32. They returned a tile whose CRC is
// wrong, which TileReader refused at the end of its stream. (Tile entries
// are stored, checked at open, and must declare what they store, #107, so
// the CRC is the one check left to the end.)
func TestTileEntryChecks(t *testing.T) {
	tile := tinyJPEG(t)
	sum := crc32.ChecksumIEEE(tile)
	n := uint64(len(tile))
	for _, c := range []struct {
		name string
		h    zip.FileHeader
		data []byte
		want error
	}{
		{"stored", zip.FileHeader{Method: zip.Store, CRC32: sum, CompressedSize64: n, UncompressedSize64: n}, tile, nil},
		{"stored, CRC wrong", zip.FileHeader{Method: zip.Store, CRC32: sum ^ 1, CompressedSize64: n, UncompressedSize64: n}, tile, zip.ErrChecksum},
	} {
		t.Run(c.name, func(t *testing.T) {
			data := sziWithTile(t, c.h, c.data)
			tlr, err := New().OpenRaw(bytes.NewReader(data), int64(len(data)), nil)
			if err != nil {
				t.Fatal(err)
			}
			l := tlr.(*Tiler).levelEngines[0]
			testutil.CheckRawReads(t, l, 0, 0, c.want)
			if c.name == "stored" {
				loc := func(x, y int) (int64, int64, error) {
					_, off, n, err := tlr.(*Tiler).ImageTileLocation(0, 0, x, y)
					return off, n, err
				}
				testutil.CheckLocation(t, l, loc, data, 0, 0, nil)
			}
		})
	}
}

// A tile entry's local header places its data: the central directory's
// sizes can fit the file while the header's name and extra-field lengths
// put the data past its end. Tile reads short there, and TileLocation
// reported the range anyway (found by FuzzOpen, corpus 1a150773cca33478).
func TestTileDataPastEnd(t *testing.T) {
	tile := tinyJPEG(t)
	n := uint64(len(tile))
	data := sziWithTile(t, zip.FileHeader{Method: zip.Store, CRC32: crc32.ChecksumIEEE(tile), CompressedSize64: n, UncompressedSize64: n}, tile)
	const name = "root/root_files/0/0_0.jpeg"
	h := bytes.Index(data, []byte(name)) - 30
	if h < 0 || !bytes.Equal(data[h:h+4], []byte("PK\x03\x04")) {
		t.Fatalf("no local header for %s", name)
	}
	// The extra-field length: the data then starts 65,535 bytes later,
	// past the end of the file.
	binary.LittleEndian.PutUint16(data[h+28:], 0xffff)
	tlr, err := New().OpenRaw(bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		t.Fatal(err)
	}
	l := tlr.(*Tiler).levelEngines[0]
	testutil.CheckRawReads(t, l, 0, 0, io.ErrUnexpectedEOF)
	loc := func(x, y int) (int64, int64, error) {
		_, off, n, err := tlr.(*Tiler).ImageTileLocation(0, 0, x, y)
		return off, n, err
	}
	testutil.CheckLocation(t, l, loc, data, 0, 0, io.ErrUnexpectedEOF)
}
