package ife

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestCervixEndToEnd exercises the IFE Tiler against the real
// cervix_2x_jpeg.iris fixture. Skipped when WSIREADER_TESTDIR is unset
// (matches the rest of the integration suite). Verifies:
//
//   - Magic detection + Open round-trip via the Factory.
//   - Level count and per-level dimensions match the T3 gate findings.
//   - ImageRawTile(0, 0, 0, 0) returns a JPEG bytestream (SOI marker FFD8).
//   - Out-of-bounds (col, row) returns ErrTileOutOfBounds.
//   - Non-zero Z/C/T via TileAt returns ErrDimensionUnavailable.
//   - ImageTileReader streams the same bytes ImageRawTile returns.
func TestCervixEndToEnd(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	path := filepath.Join(dir, "ife", "cervix_2x_jpeg.iris")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("%s not present", path)
	}

	f := New()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer file.Close()
	stat, _ := file.Stat()

	if !f.SupportsRaw(file, stat.Size()) {
		t.Fatal("SupportsRaw returned false on cervix")
	}
	tiler, err := f.OpenRaw(file, stat.Size(), &wsireader.Config{})
	if err != nil {
		t.Fatalf("OpenRaw: %v", err)
	}
	defer tiler.Close()

	if got := tiler.Format(); got != wsireader.FormatIFE {
		t.Errorf("Format = %v, want %v", got, wsireader.FormatIFE)
	}

	imgs := tiler.Pyramids()
	if len(imgs) != 1 {
		t.Fatalf("Pyramids count = %d, want 1", len(imgs))
	}
	levels := imgs[0].Levels
	if len(levels) != 9 {
		t.Errorf("level count = %d, want 9", len(levels))
	}

	// Native (L0) and coarsest (L8) dims per T3 gate; L2-L8 updated to
	// true content extent (scale-derived from TILE_TABLE x_extent/y_extent,
	// fixing the old overlap-padded values — every adjacent ratio is now ~2×).
	wantSizes := []wsireader.Size{
		{W: 126976, H: 88576},
		{W: 63488, H: 44288},
		{W: 31744, H: 22144},
		{W: 15872, H: 11072},
		{W: 7936, H: 5536},
		{W: 3968, H: 2768},
		{W: 1984, H: 1384},
		{W: 992, H: 692},
		{W: 496, H: 346},
	}
	for i, want := range wantSizes {
		if got := levels[i].Size; got != want {
			t.Errorf("L%d Size = %v, want %v", i, got, want)
		}
	}

	// All levels share 256×256 tiles, JPEG-compressed.
	for i, lvl := range levels {
		if got := lvl.TileSize; got != (wsireader.Size{W: 256, H: 256}) {
			t.Errorf("L%d TileSize = %v, want 256×256", i, got)
		}
		if got := lvl.Compression; got != wsireader.CompressionJPEG {
			t.Errorf("L%d Compression = %v, want jpeg", i, got)
		}
	}

	// ImageRawTile(0, 0, 0, 0) returns a JPEG SOI marker.
	a, err := tiler.ImageRawTile(0, 0, 0, 0)
	if err != nil {
		t.Fatalf("L0 ImageRawTile(0,0,0,0): %v", err)
	}
	if len(a) < 2 || a[0] != 0xFF || a[1] != 0xD8 {
		t.Errorf("L0 tile: missing JPEG SOI marker; first 4 bytes = % x", a[:min(4, len(a))])
	}

	// TileAt with Z/C/T non-zero → ErrDimensionUnavailable via levelImpl.
	lvl0 := tiler.levelImpls[0]

	b, err := lvl0.TileAt(wsireader.TileCoord{X: 0, Y: 0})
	if err != nil {
		t.Fatalf("L0 TileAt: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Errorf("ImageRawTile and TileAt({X:0,Y:0}) bytes differ (lengths %d/%d)", len(a), len(b))
	}

	// Out-of-bounds.
	_, err = tiler.ImageRawTile(0, 0, -1, 0)
	if !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("ImageRawTile(0,0,-1,0): got %v, want ErrTileOutOfBounds", err)
	}
	_, err = tiler.ImageRawTile(0, 0, 496, 0)
	if !errors.Is(err, wsireader.ErrTileOutOfBounds) {
		t.Errorf("ImageRawTile(0,0,496,0): got %v, want ErrTileOutOfBounds", err)
	}

	// Non-zero Z/C/T → ErrDimensionUnavailable (2D-only format).
	for _, coord := range []wsireader.TileCoord{
		{X: 0, Y: 0, Z: 1},
		{X: 0, Y: 0, C: 1},
		{X: 0, Y: 0, T: 1},
	} {
		_, err := lvl0.TileAt(coord)
		if !errors.Is(err, wsireader.ErrDimensionUnavailable) {
			t.Errorf("TileAt(%+v): got %v, want ErrDimensionUnavailable", coord, err)
		}
	}

	// ImageTileReader returns same bytes.
	rc, err := tiler.ImageTileReader(0, 0, 0, 0)
	if err != nil {
		t.Fatalf("ImageTileReader(0,0,0,0): %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, a) {
		t.Errorf("ImageTileReader bytes differ from ImageRawTile (lengths %d/%d)", len(got), len(a))
	}

	// Metadata extraction (since v0.8 metadata closeout).
	cm := tiler.Metadata()
	// opentile-go#81: cervix's header is conformant after the ifefixheader patch — the
	// magnification coefficient (40/256 = 0.15625) × max_scale 256 = 40 via the
	// Iris convention, no override. The raw coefficient stays in
	// MagnificationFromHeader.
	if cm.Magnification != 40 {
		t.Errorf("Metadata.Magnification = %v, want 40 (coefficient × max_scale 256)", cm.Magnification)
	}
	if !strings.HasPrefix(cm.Writer, "iris/") {
		t.Errorf("Writer (v0.20): got %q, want prefix 'iris/' (IFE writer is the Iris codec; source scanner attribution lives in ImageDescription)", cm.Writer)
	}
	icc := tiler.ICCProfile()
	// opentile-go#121: the block's ENTRY_NUMBER says 6064 (the true size truncated to
	// 16 bits by an older Iris encoder); the whole profile is on disk and is
	// recovered from its own header.
	if len(icc) != 13113264 {
		t.Errorf("ICCProfile size = %d, want 13113264 (full profile, not the truncated 6064)", len(icc))
	} else if declared := binary.BigEndian.Uint32(icc[0:4]); int(declared) != len(icc) || string(icc[36:40]) != "acsp" {
		t.Errorf("ICCProfile header: size field %d, signature %q; want %d, \"acsp\"", declared, icc[36:40], len(icc))
	}
	assoc := tiler.AssociatedImages()
	if len(assoc) != 1 {
		t.Fatalf("Associated count = %d, want 1 (thumbnail)", len(assoc))
	}
	if assoc[0].Type() != "thumbnail" {
		t.Errorf("Associated[0].Type = %q, want thumbnail", assoc[0].Type())
	}
	if got := assoc[0].Size(); got.W != 1920 || got.H != 1337 {
		t.Errorf("Associated[0].Size = %v, want 1920×1337", got)
	}
	if assoc[0].Compression() != wsireader.CompressionJPEG {
		t.Errorf("Associated[0].Compression = %v, want jpeg", assoc[0].Compression())
	}
	thumbBytes, err := assoc[0].Bytes()
	if err != nil {
		t.Fatalf("thumbnail Bytes: %v", err)
	}
	if len(thumbBytes) < 2 || thumbBytes[0] != 0xFF || thumbBytes[1] != 0xD8 {
		t.Errorf("thumbnail missing JPEG SOI; first 4 = % x", thumbBytes[:min(4, len(thumbBytes))])
	}

	// IFE-specific metadata via MetadataOf.
	ifeMD, ok := MetadataOf(tiler)
	if !ok {
		t.Fatal("MetadataOf returned !ok on cervix")
	}
	if ifeMD.MPP.IsZero() {
		t.Error("MPP = zero; cervix reports 0.262968 (L0, convention from conformant header)")
	}
	if ifeMD.AttributesFormat != AttributesFormatFreeText {
		t.Errorf("AttributesFormat = %v, want free-text", ifeMD.AttributesFormat)
	}
	if got := len(ifeMD.Attributes); got != 24 {
		t.Errorf("Attributes count = %d, want 24", got)
	}
	// Spot-check a few well-known cervix attributes.
	if v := ifeMD.Attributes["aperio.AppMag"]; v != "40" {
		t.Errorf("aperio.AppMag = %q, want 40", v)
	}
	if v := ifeMD.Attributes["aperio.MPP"]; v != "0.262968" {
		t.Errorf("aperio.MPP = %q", v)
	}
	if v := ifeMD.Attributes["aperio.ScannerType"]; v != "GT450" {
		t.Errorf("aperio.ScannerType = %q", v)
	}
	if ifeMD.CodecMajor == 0 {
		t.Errorf("CodecMajor = %d (zero); cervix encoder is 2025.x", ifeMD.CodecMajor)
	}

	// v0.17 cross-format assertions on cervix's real metadata.
	cm = tiler.Metadata()
	// cervix's conformant header carries micronsPerPixel = 0.262968 × max_scale
	// 256 = 67.32 (MPP at the lowest-resolution layer); the convention divides it
	// back down to the true L0 0.262968. Raw header value in ifeMD.MPPFromHeader.
	if cm.MPP.X < 0.2629 || cm.MPP.X > 0.2630 {
		t.Errorf("cross.MPP.X = %v, want ≈ 0.262968 (L0 = micronsPerPixel / max_scale)", cm.MPP.X)
	}
	if cm.MPP.X != cm.MPP.Y {
		t.Errorf("cross.MPP.X (%v) != Y (%v); IFE pixels are isotropic", cm.MPP.X, cm.MPP.Y)
	}
	if cm.MPP.Symmetric() == 0 {
		t.Error("cross.MPP.Symmetric() = 0; IFE pixels are isotropic, should be non-zero")
	}
	// The raw lowest-res-layer header MPP stays available for transparency.
	if ifeMD.MPPFromHeader.X < 67.31 || ifeMD.MPPFromHeader.X > 67.33 {
		t.Errorf("MPPFromHeader.X = %v, want ≈ 67.32 (raw header, = 0.262968 × 256)", ifeMD.MPPFromHeader.X)
	}
	// Vendor passthrough: every IFE attribute available under "iris.".
	if got := cm.Properties["iris.aperio.AppMag"]; got != "40" {
		t.Errorf("Properties[iris.aperio.AppMag] = %q, want %q", got, "40")
	}
	if got := cm.Properties["iris.aperio.ScannerType"]; got != "GT450" {
		t.Errorf("Properties[iris.aperio.ScannerType] = %q, want %q", got, "GT450")
	}
	// tiff.ImageDescription → cross.ImageDescription (the cervix
	// fixture preserves the source GT450's banner verbatim).
	if cm.ImageDescription == "" {
		t.Error("cross.ImageDescription empty; cervix carries tiff.ImageDescription attribute")
	}
	// Negative: cervix has no user-name field — canonical
	// PropertyUserName must be absent.
	if _, present := cm.Properties[wsireader.PropertyUserName]; present {
		t.Errorf("Properties[%s]: present but cervix has no user-name attribute", wsireader.PropertyUserName)
	}

	// Tiles iterator on the coarsest level (a 2×2 grid → 4 tiles).
	count := 0
	for _, res := range tiler.ImageRangeTiles(context.Background(), 0, len(levels)-1) {
		if res.Err != nil {
			t.Errorf("ImageRangeTiles err on coarsest: %v", res.Err)
			break
		}
		if len(res.Bytes) < 2 || res.Bytes[0] != 0xFF || res.Bytes[1] != 0xD8 {
			t.Errorf("Tiles: tile missing JPEG SOI")
			break
		}
		count++
	}
	if count != 4 {
		t.Errorf("Tiles count = %d, want 4 (2×2 grid)", count)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
