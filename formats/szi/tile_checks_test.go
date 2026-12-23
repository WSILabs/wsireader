package szi

import (
	"archive/zip"
	"bytes"
	"hash/crc32"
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
