package tests

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
)

// TestJPEGSpliceRoundTrip (#156): on sampled tiles of every JPEG level
// with shared tables, in every fixture:
//   - UnspliceJPEGTile takes the level's prefix back out of Tile, giving
//     the stored body;
//   - ReferencedJPEGTables gives the same tables for the body and for the
//     body spliced with them, and taking them back out gives the body.
func TestJPEGSpliceRoundTrip(t *testing.T) {
	root := os.Getenv("WSIREADER_TESTDIR")
	if root == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	levels, trimmed := 0, 0
	for _, rel := range locationFixtures {
		path := filepath.Join(root, rel)
		st, err := os.Stat(path)
		if err != nil || (st.IsDir() && strings.HasPrefix(rel, "mrxs/")) {
			continue
		}
		t.Run(rel, func(t *testing.T) {
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Skipf("open: %v", err)
			}
			defer s.Close()
			for _, lv := range s.Default().Levels {
				prefix := lv.TilePrefix()
				if lv.Compression != wsireader.CompressionJPEG || len(prefix) == 0 {
					continue
				}
				levels++
				buf := make([]byte, lv.TileBodyMaxSize())
				for _, c := range sampleTiles(lv.Grid) {
					n, err := lv.TileBodyInto(c[0], c[1], buf)
					if err != nil || n == 0 {
						continue // sparse or not stored
					}
					body := buf[:n]
					tile, err := lv.Tile(c[0], c[1])
					if err != nil {
						t.Fatalf("level %d tile %v: %v", lv.Index, c, err)
					}
					if got, err := wsireader.UnspliceJPEGTile(prefix, tile); err != nil || !bytes.Equal(got, body) {
						t.Errorf("level %d tile %v: unsplice of Tile: %v (%d bytes, body %d)", lv.Index, c, err, len(got), len(body))
					}
					ref, err := wsireader.ReferencedJPEGTables(prefix, body)
					if err != nil {
						t.Fatalf("level %d tile %v: referenced tables: %v", lv.Index, c, err)
					}
					if len(ref) < len(prefix) {
						trimmed++
					}
					jpg, err := wsireader.SpliceJPEGTile(ref, body)
					if err != nil {
						t.Fatal(err)
					}
					again, err := wsireader.ReferencedJPEGTables(prefix, jpg)
					if err != nil || !bytes.Equal(again, ref) {
						t.Errorf("level %d tile %v: referenced tables of the spliced JPEG differ: %v", lv.Index, c, err)
						continue
					}
					if got, err := wsireader.UnspliceJPEGTile(again, jpg); err != nil || !bytes.Equal(got, body) {
						t.Errorf("level %d tile %v: unsplice of the referenced splice: %v", lv.Index, c, err)
					}
				}
			}
		})
	}
	t.Logf("%d JPEG levels with shared tables; %d sampled tiles needed fewer tables", levels, trimmed)
}
