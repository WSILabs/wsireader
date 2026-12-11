package format_test

import (
	"context"
	"io"
	"iter"
	"testing"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
)

func TestReaderInterfaceExists(t *testing.T) {
	var _ format.Reader = (*nilReader)(nil)
}

// nilReader satisfies format.Reader for compile-time verification.
type nilReader struct{}

func (*nilReader) Format() wsireader.Format                                { return "" }
func (*nilReader) Pyramids() []wsireader.Pyramid                           { return nil }
func (*nilReader) Level(_, _ int) (wsireader.Level, error)                 { return wsireader.Level{}, nil }
func (*nilReader) AssociatedImages() []wsireader.AssociatedImage           { return nil }
func (*nilReader) Metadata() wsireader.Metadata                            { return wsireader.Metadata{} }
func (*nilReader) ICCProfile() []byte                                      { return nil }
func (*nilReader) WarmLevel(_, _ int) error                                { return nil }
func (*nilReader) ImageRawTile(_, _, _, _ int) ([]byte, error)             { return nil, nil }
func (*nilReader) ImageRawTileInto(_, _, _, _ int, _ []byte) (int, error)  { return 0, nil }
func (*nilReader) ImageTileMaxSize(_, _ int) int                           { return 0 }
func (*nilReader) ImageTilePrefix(_, _ int) []byte                         { return nil }
func (*nilReader) ImageTileBodyMaxSize(_, _ int) int                       { return 0 }
func (*nilReader) ImageTileBodyInto(_, _, _, _ int, _ []byte) (int, error) { return 0, nil }
func (*nilReader) ImageTileReader(_, _, _, _ int) (io.ReadCloser, error)   { return nil, nil }
func (*nilReader) ImageRangeTiles(_ context.Context, _, _ int) iter.Seq2[wsireader.Point, wsireader.TileResult] {
	return nil
}
func (*nilReader) Close() error { return nil }
