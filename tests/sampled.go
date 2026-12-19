package tests

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/wsilabs/wsireader"
)

// SamplePosition is one tile position chosen for a sampled fixture, paired
// with a label describing which code path it covers.
type SamplePosition struct {
	X, Y   int
	Reason string
}

// SamplePositions returns up to ~16 deliberately-chosen tile positions for
// a level: nine corner/diagonal/near-edge positions (Layer 1, position-
// based) plus circumstance-based positions (Layer 2) derived from the
// level's geometry. Duplicates collapse — bottom-right corner appears
// only once even though it's reached via both layers.
func SamplePositions(grid wsireader.Size, imageSize wsireader.Size, tileSize wsireader.Size) []SamplePosition {
	cands := []SamplePosition{
		// Layer 1: position-based
		{0, 0, "top-left corner"},
		{grid.W - 1, 0, "top-right corner; OOB fill in x"},
		{0, grid.H - 1, "bottom-left corner; OOB fill in y"},
		{grid.W - 1, grid.H - 1, "bottom-right corner; OOB fill in both axes"},
		{grid.W / 4, grid.H / 4, "interior diagonal q1"},
		{grid.W / 2, grid.H / 2, "interior diagonal q2 (center)"},
		{3 * grid.W / 4, 3 * grid.H / 4, "interior diagonal q3"},
		{1, grid.H / 2, "near-left mid-row"},
		{grid.W / 2, 1, "near-top mid-column"},
	}

	// Layer 2: circumstance-based
	if tileSize.W > 0 && imageSize.W%tileSize.W != 0 {
		cands = append(cands, SamplePosition{
			X: grid.W - 1, Y: grid.H / 2,
			Reason: "right-edge mid-column; OOB fill in x via 'right of image' callback",
		})
	}
	if tileSize.H > 0 && imageSize.H%tileSize.H != 0 {
		cands = append(cands, SamplePosition{
			X: grid.W / 2, Y: grid.H - 1,
			Reason: "bottom-edge mid-row; OOB fill in y via 'below image' callback",
		})
	}

	// Deduplicate by (X, Y) — first reason wins (Layer 1 takes priority).
	seen := make(map[[2]int]bool)
	out := make([]SamplePosition, 0, len(cands))
	for _, p := range cands {
		if p.X < 0 || p.Y < 0 || p.X >= grid.W || p.Y >= grid.H {
			continue
		}
		key := [2]int{p.X, p.Y}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, p)
	}
	return out
}

// SampleKey formats a sampled-tile lookup key. The Reason isn't part of the
// key — it's metadata.
func SampleKey(level int, p SamplePosition) string {
	return fmt.Sprintf("%d:%d:%d", level, p.X, p.Y)
}

// SparseTileHash is what TileHash records for a grid cell with no stored
// image (wsireader.ErrSparseTile; MIRAX grids are mostly empty), so a
// fixture pins which cells are empty as well as the bytes of the rest.
const SparseTileHash = "sparse"

// DecodedTileHashPrefix marks a TileHash taken over decoded pixels instead of
// raw bytes (see reencodedJPEG).
const DecodedTileHashPrefix = "decoded:"

// TileHash returns the hex SHA-256 of tile (x, y)'s raw bytes, or
// SparseTileHash when the cell has no stored image. A tile that wsireader
// re-encodes with Go's image/jpeg (reencodedJPEG) is hashed over its decoded
// pixels instead, with DecodedTileHashPrefix: the encoder's bytes change
// between Go releases (Go 1.25 and 1.26 encode the same pixels differently),
// so a fixture pinning them would fail on whichever toolchain didn't write
// it, while the pixels come from the file.
func TileHash(s *wsireader.Slide, lvl *wsireader.Level, x, y int) (string, error) {
	if reencodedJPEG(s, lvl, x, y) {
		img, err := lvl.DecodedTile(x, y)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		rowBytes := img.Width * img.Format.BytesPerPixel()
		for r := 0; r < img.Height; r++ {
			h.Write(img.Pix[r*img.Stride : r*img.Stride+rowBytes])
		}
		return DecodedTileHashPrefix + hex.EncodeToString(h.Sum(nil)), nil
	}
	b, err := lvl.Tile(x, y)
	if errors.Is(err, wsireader.ErrSparseTile) {
		return SparseTileHash, nil
	}
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// reencodedJPEG reports whether tile (x, y) is one wsireader assembles from
// strips and re-encodes with Go's image/jpeg: a JPEG level of an OME-TIFF or
// QPTIFF slide that isn't stored as tiles (internal/striplevel). NDPI's
// unstored tiles are libjpeg-turbo crops, which are stable, and keep their
// byte hashes.
func reencodedJPEG(s *wsireader.Slide, lvl *wsireader.Level, x, y int) bool {
	if f := s.Format(); f != wsireader.FormatOMETIFF && f != wsireader.FormatQPTIFF {
		return false
	}
	if lvl.Compression != wsireader.CompressionJPEG {
		return false
	}
	_, err := lvl.TileLocation(x, y)
	return errors.Is(err, wsireader.ErrTileNotStored)
}
