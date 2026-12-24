package tests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
	"github.com/wsilabs/wsireader/internal/testutil"
)

// sparseTIFFCases are small committed files of each TIFF-family reader that
// takes a tile with offset and byte count 0 as empty (#138, #148).
var sparseTIFFCases = []struct {
	path   string
	format wsireader.Format
}{
	{"fuzz/testdata/seeds/generic-jpeg.tif", wsireader.FormatGenericTIFF},
	{"fuzz/testdata/seeds/cogwsi-jpeg.tiff", wsireader.FormatCOGWSI},
	{"fuzz/testdata/seeds/cogwsi-bigtiff.tiff", wsireader.FormatCOGWSI},
	{"fuzz/testdata/seeds/svs-jpeg.svs", wsireader.FormatSVS},
	{"fuzz/testdata/seeds/qptiff-brightfield.qptiff", wsireader.FormatQPTIFF},
	{"fuzz/testdata/seeds/qptiff-fluorescence.qptiff", wsireader.FormatQPTIFF},
	{"../formats/ometiff/testdata/rgb-zstack.ome.tif", wsireader.FormatOMETIFF},
	{"../formats/ometiff/testdata/gray-zstack.ome.tif", wsireader.FormatOMETIFF},
	{"../formats/leicascn/testdata/channels.scn", wsireader.FormatLeicaSCN},
}

// TestTIFFSparseTiles rewrites level-0 tile table entries of small files of
// each TIFF-family reader and checks how they read:
//   - offset and byte count 0, on the first stored tile and on the bottom
//     row's last (an edge tile): an empty tile. Every raw read, DecodedTile
//     and the location report ErrSparseTile, TilesInFileOrder leaves the
//     cell out, a region read of the whole level is background there and as
//     before everywhere else, ReadRegionScaled and ScaledStrips read
//     through, the other tiles read as before, and Validate reports nothing
//     new;
//   - byte count 0 at a nonzero offset: a damaged table, ErrCorruptTile from
//     the same reads, and a region read over it fails;
//   - every tile of the level empty: Validate adds a CheckEmptyLevel warning.
func TestTIFFSparseTiles(t *testing.T) {
	for _, c := range sparseTIFFCases {
		t.Run(c.path, func(t *testing.T) {
			orig, err := os.ReadFile(c.path)
			if err != nil {
				t.Fatal(err)
			}
			base := openBytes(t, orig, c.format)
			lv0 := base.Default().Levels[0]
			stored, err := lv0.TilesInFileOrder(context.Background())
			if err != nil || len(stored) < 2 {
				t.Fatalf("TilesInFileOrder: %d tiles, %v; want 2 or more", len(stored), err)
			}
			a, b := stored[0], stored[len(stored)-1]
			baseReport := codes(base.Validate())

			t.Run("sparse", func(t *testing.T) {
				// The first stored tile and the last one in row-major order,
				// on the bottom row: an edge tile, partial where the level
				// isn't a whole number of tiles.
				empty := map[wsireader.Point]bool{a.Tile: true}
				file := rewrite(t, orig, a.Location.Offset, 0, 0)
				if e := lastRowMajor(stored); e.Tile != a.Tile {
					empty[e.Tile] = true
					file = rewrite(t, file, e.Location.Offset, 0, 0)
				}
				s := openBytes(t, file, c.format)
				lv := s.Default().Levels[0]
				for p := range empty {
					x, y := p.X, p.Y
					testutil.CheckRawReads(t, &lv, x, y, wsireader.ErrSparseTile)
					if _, err := lv.TileBodyInto(x, y, make([]byte, 1<<16)); !errors.Is(err, wsireader.ErrSparseTile) {
						t.Errorf("(%d, %d) TileBodyInto: %v, want ErrSparseTile", x, y, err)
					}
					if _, err := lv.TileLocation(x, y); !errors.Is(err, wsireader.ErrSparseTile) {
						t.Errorf("(%d, %d) TileLocation: %v, want ErrSparseTile", x, y, err)
					}
					if _, err := lv.DecodedTile(x, y); !errors.Is(err, wsireader.ErrSparseTile) {
						t.Errorf("(%d, %d) DecodedTile: %v, want ErrSparseTile", x, y, err)
					}
					var te *wsireader.TileError
					if _, err := lv.Tile(x, y); !errors.As(err, &te) || te.X != x || te.Y != y {
						t.Errorf("(%d, %d) Tile: %v, want a TileError there", x, y, err)
					}
				}

				got, err := lv.TilesInFileOrder(context.Background())
				if err != nil || len(got) != len(stored)-len(empty) {
					t.Errorf("TilesInFileOrder: %d tiles, %v; want %d", len(got), err, len(stored)-len(empty))
				}
				for _, st := range got {
					if empty[st.Tile] {
						t.Errorf("TilesInFileOrder lists the empty tile %v", st.Tile)
					}
				}
				if _, err := lv.TileOrder(context.Background()); err != nil {
					t.Errorf("TileOrder: %v", err)
				}

				for ty := 0; ty < lv.Grid.H; ty++ {
					for tx := 0; tx < lv.Grid.W; tx++ {
						if empty[wsireader.Point{X: tx, Y: ty}] {
							continue
						}
						want, wantErr := lv0.Tile(tx, ty)
						have, err := lv.Tile(tx, ty)
						if (err != nil) != (wantErr != nil) || !bytes.Equal(have, want) {
							t.Errorf("tile (%d, %d): %d bytes, %v; before: %d bytes, %v", tx, ty, len(have), err, len(want), wantErr)
						}
					}
				}

				// The whole level: the empty cells are background, every
				// other pixel as before.
				all := wsireader.Region{Size: lv.Size}
				want, err := lv0.ReadRegion(all)
				testutil.SkipIfNoDecode(t, err)
				if err != nil {
					t.Fatalf("ReadRegion of the original: %v", err)
				}
				img, err := lv.ReadRegion(all)
				if err != nil {
					t.Fatalf("ReadRegion: %v", err)
				}
				var bg byte = 0xFF
				if s.Default().Format().Samples == 1 {
					bg = 0
				}
				bpp := img.Format.BytesPerPixel()
				bad := 0
				for py := 0; py < lv.Size.H; py++ {
					for px := 0; px < lv.Size.W; px++ {
						o := py*img.Stride + px*bpp
						have, was := img.Pix[o:o+bpp], want.Pix[py*want.Stride+px*bpp:][:bpp]
						ok := bytes.Equal(have, was)
						if empty[wsireader.Point{X: px / lv.TileSize.W, Y: py / lv.TileSize.H}] {
							ok = bytes.Count(have, []byte{bg}) == bpp
						}
						if !ok {
							if bad++; bad <= 3 {
								t.Errorf("ReadRegion pixel (%d, %d) = %v; before %v, background %#x", px, py, have, was, bg)
							}
						}
					}
				}

				half := wsireader.Size{W: max(lv.Size.W/2, 1), H: max(lv.Size.H/2, 1)}
				if _, err := s.Default().ReadRegionScaled(all, half); err != nil {
					t.Errorf("ReadRegionScaled: %v", err)
				}
				it := s.Default().ScaledStrips(all, half, 16)
				for {
					if _, err := it.Next(); err == io.EOF {
						break
					} else if err != nil {
						t.Errorf("ScaledStrips: %v", err)
						break
					}
				}
				it.Close()

				if r := codes(s.Validate()); r != baseReport {
					t.Errorf("Validate: %s; before: %s", r, baseReport)
				}
			})

			t.Run("damaged", func(t *testing.T) {
				file := rewrite(t, orig, b.Location.Offset, uint64(b.Location.Offset), 0)
				s := openBytes(t, file, c.format)
				lv := s.Default().Levels[0]
				x, y := b.Tile.X, b.Tile.Y
				testutil.CheckRawReads(t, &lv, x, y, wsireader.ErrCorruptTile)
				if _, err := lv.TileBodyInto(x, y, make([]byte, 1<<16)); !errors.Is(err, wsireader.ErrCorruptTile) {
					t.Errorf("TileBodyInto: %v, want ErrCorruptTile", err)
				}
				if _, err := lv.TileLocation(x, y); !errors.Is(err, wsireader.ErrCorruptTile) {
					t.Errorf("TileLocation: %v, want ErrCorruptTile", err)
				}
				if _, err := lv.DecodedTile(x, y); !errors.Is(err, wsireader.ErrCorruptTile) {
					t.Errorf("DecodedTile: %v, want ErrCorruptTile", err)
				}
				_, err := lv.ReadRegion(cellRegion(&lv, x, y))
				testutil.SkipIfNoDecode(t, err)
				if !errors.Is(err, wsireader.ErrCorruptTile) {
					t.Errorf("ReadRegion over the damaged tile: %v, want ErrCorruptTile", err)
				}
			})

			t.Run("empty level", func(t *testing.T) {
				file := bytes.Clone(orig)
				for _, st := range stored {
					tab, i, err := testutil.FindTile(file, uint64(st.Location.Offset))
					if err != nil {
						t.Fatal(err)
					}
					tab.Set(file, i, 0, 0)
				}
				s := openBytes(t, file, c.format)
				rep := s.Validate()
				want := codes(&wsireader.Report{Findings: append(slices.Clone(base.Validate().Findings),
					wsireader.Finding{Code: wsireader.CheckEmptyLevel, Pyramid: 0, Level: 0})})
				if r := codes(rep); r != want {
					t.Errorf("Validate: %s, want %s", r, want)
				}
				if rep.OK() != base.Validate().OK() {
					t.Errorf("Validate: OK %v, before %v: an empty level is a Warning", rep.OK(), base.Validate().OK())
				}
			})
		})
	}
}

// openBytes opens file and checks its format.
func openBytes(t *testing.T, file []byte, want wsireader.Format) *wsireader.Slide {
	t.Helper()
	s, err := wsireader.Open(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	if s.Format() != want {
		t.Fatalf("format %v, want %v", s.Format(), want)
	}
	return s
}

// rewrite returns a copy of orig whose tile stored at offset has the given
// table entries.
func rewrite(t *testing.T, orig []byte, offset int64, newOffset, count uint64) []byte {
	t.Helper()
	file := bytes.Clone(orig)
	tab, i, err := testutil.FindTile(file, uint64(offset))
	if err != nil {
		t.Fatal(err)
	}
	tab.Set(file, i, newOffset, count)
	return file
}

// lastRowMajor is the stored tile that comes last in row-major order.
func lastRowMajor(stored []wsireader.StoredTile) wsireader.StoredTile {
	last := stored[0]
	for _, st := range stored[1:] {
		if st.Tile.Y > last.Tile.Y || (st.Tile.Y == last.Tile.Y && st.Tile.X > last.Tile.X) {
			last = st
		}
	}
	return last
}

// cellRegion is tile (x, y)'s area of the level, clipped to its size.
func cellRegion(lv *wsireader.Level, x, y int) wsireader.Region {
	ts := lv.TileSize
	return wsireader.Region{
		Origin: wsireader.Point{X: x * ts.W, Y: y * ts.H},
		Size:   wsireader.Size{W: min(ts.W, lv.Size.W-x*ts.W), H: min(ts.H, lv.Size.H-y*ts.H)},
	}
}

// codes lists a report's findings as sorted code@pyramid/level strings.
func codes(r *wsireader.Report) string {
	var out []string
	for _, f := range r.Findings {
		out = append(out, fmt.Sprintf("%s@%d/%d", f.Code, f.Pyramid, f.Level))
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}
