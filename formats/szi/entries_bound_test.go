package szi

import (
	"archive/zip"
	"bytes"
	"image"
	"image/jpeg"
	"math"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

const (
	boundManifest = `<?xml version="1.0"?>
<Image xmlns="http://schemas.microsoft.com/deepzoom/2008" Format="jpeg" Overlap="0" TileSize="256">
  <Size Height="1" Width="1"/>
</Image>`
	boundProperties = `<?xml version="1.0"?>
<image xmlns="http://www.pathozoom.com/SZI" date="2024-01-01" version="1.0">
  <properties>
    <property><name>ObjectiveMagnification</name><value>10</value></property>
  </properties>
</image>`
)

// boundSZI builds a 1×1 SZI. manifestPad is appended to the manifest (XML
// allows trailing whitespace). tile and label, if not nil, are stored with
// the given declared size.
func boundSZI(t *testing.T, manifestPad string, tile []byte, tileSize uint64, label []byte, labelSize uint64) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, body string) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate})
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	raw := func(name string, data []byte, declared uint64) {
		w, err := zw.CreateRaw(&zip.FileHeader{Name: name, Method: zip.Store,
			CompressedSize64: uint64(len(data)), UncompressedSize64: declared})
		if err != nil {
			t.Fatal(err)
		}
		w.Write(data)
	}
	add("root/root.dzi", boundManifest+manifestPad)
	add("root/scan-properties.xml", boundProperties)
	if tile != nil {
		raw("root/root_files/0/0_0.jpeg", tile, tileSize)
	}
	if label != nil {
		raw("root/associated_images/label.jpg", label, labelSize)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tinyJPEG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, 1, 1)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestEntrySize(t *testing.T) {
	for _, c := range []struct {
		name   string
		f      zip.FileHeader
		size   int64
		want   int
		errHas string
	}{
		{"stored", zip.FileHeader{Method: zip.Store, CompressedSize64: 10, UncompressedSize64: 10}, 100, 10, ""},
		{"stored, declared larger", zip.FileHeader{Method: zip.Store, CompressedSize64: 10, UncompressedSize64: 1 << 30}, 100, 0, "stores 10"},
		{"stored past the file", zip.FileHeader{Method: zip.Store, CompressedSize64: 200, UncompressedSize64: 200}, 100, 0, "compressed bytes"},
		{"deflated", zip.FileHeader{Method: zip.Deflate, CompressedSize64: 10, UncompressedSize64: 10000}, 100, 10000, ""},
		{"deflated past 1032:1", zip.FileHeader{Method: zip.Deflate, CompressedSize64: 10, UncompressedSize64: 20000}, 100, 0, "deflated"},
		{"deflated, huge declared", zip.FileHeader{Method: zip.Deflate, CompressedSize64: 10, UncompressedSize64: math.MaxUint64}, 100, 0, "deflated"},
		{"other method", zip.FileHeader{Method: 12, CompressedSize64: 10, UncompressedSize64: 10}, 100, 0, "method 12"},
	} {
		f := &zip.File{FileHeader: c.f}
		f.Name = "e"
		got, err := entrySize(f, c.size)
		if c.errHas == "" {
			if err != nil || got != c.want {
				t.Errorf("%s: entrySize = %d, %v; want %d", c.name, got, err, c.want)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.errHas) {
			t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.errHas)
		}
	}
}

// A manifest that inflates past the metadata limit is refused at open,
// before it is read (#107).
func TestOversizedManifestRefused(t *testing.T) {
	data := boundSZI(t, strings.Repeat(" ", 32<<20), nil, 0, nil, 0)
	var err error
	n := testutil.AllocatedBytes(func() { _, err = New().OpenRaw(bytes.NewReader(data), int64(len(data)), nil) })
	if err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("%d-byte SZI with a 32 MiB manifest: err = %v, want over the limit", len(data), err)
	}
	if n > 1<<20 {
		t.Errorf("allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}
}

// A stored tile or associated entry declaring more than it stores fails
// when read, before its declared size is allocated (#107).
func TestDeclaredEntrySizeRefused(t *testing.T) {
	label := tinyJPEG(t)
	data := boundSZI(t, "", []byte{1, 2, 3}, 256<<20, label, 256<<20)
	tlr, err := New().OpenRaw(bytes.NewReader(data), int64(len(data)), nil)
	if err != nil {
		t.Fatal(err)
	}
	n := testutil.AllocatedBytes(func() { _, err = tlr.ImageRawTile(0, 0, 0, 0) })
	if err == nil || !strings.Contains(err.Error(), "stores 3") {
		t.Errorf("tile declaring 256 MiB over 3 bytes: err = %v, want declared size refused", err)
	}
	if n > 1<<20 {
		t.Errorf("tile: allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}
	// TileReader refuses it as Tile does, not partway through the stream.
	if rc, err := tlr.ImageTileReader(0, 0, 0, 0); err == nil || !strings.Contains(err.Error(), "stores 3") {
		if rc != nil {
			rc.Close()
		}
		t.Errorf("TileReader of a tile declaring 256 MiB over 3 bytes: err = %v, want declared size refused", err)
	}
	// Nor has it a location: its bytes aren't the tile it declares.
	if _, _, _, err := tlr.(*Tiler).ImageTileLocation(0, 0, 0, 0); err == nil || !strings.Contains(err.Error(), "stores 3") {
		t.Errorf("TileLocation of a tile declaring 256 MiB over 3 bytes: err = %v, want declared size refused", err)
	}
	assoc := tlr.(*Tiler).associated
	if len(assoc) != 1 {
		t.Fatalf("%d associated images, want the label", len(assoc))
	}
	n = testutil.AllocatedBytes(func() { _, err = assoc[0].Bytes() })
	if err == nil || !strings.Contains(err.Error(), "stores") {
		t.Errorf("label declaring 256 MiB: err = %v, want declared size refused", err)
	}
	if n > 1<<20 {
		t.Errorf("label: allocated %d bytes before refusing, want ≤ %d", n, 1<<20)
	}
}
