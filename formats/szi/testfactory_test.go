// testfactory_test.go provides a thin Factory shim for white-box tests that
// were written against the pre-v0.23 Factory API.
package szi

import (
	"io"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Factory is a thin test shim.
type Factory struct{}

// New returns a Factory shim. Only used in white-box tests.
func New() *Factory { return &Factory{} }

// Format returns FormatSZI.
func (f *Factory) Format() wsireader.Format { return wsireader.FormatSZI }

// Supports always returns false for SZI (ZIP/non-TIFF format).
func (f *Factory) Supports(_ *tiff.File) bool { return false }

// SupportsRaw reports whether r looks like an SZI (ZIP) file.
func (f *Factory) SupportsRaw(r io.ReaderAt, size int64) bool {
	return matchSZI(r, size) == nil
}

// Open returns ErrUnsupportedFormat — SZI is not a TIFF-based format.
func (f *Factory) Open(_ *tiff.File, _ *wsireader.Config) (format.Reader, error) {
	return nil, wsireader.ErrUnsupportedFormat
}

// OpenRaw constructs a format.Reader from a raw ZIP reader.
func (f *Factory) OpenRaw(r io.ReaderAt, size int64, cfg *wsireader.Config) (format.Reader, error) {
	return openSZIFormat(r, size, wsireaderConfigToFormatConfig(cfg))
}

func wsireaderConfigToFormatConfig(cfg *wsireader.Config) *format.Config {
	if cfg == nil {
		return &format.Config{}
	}
	ts, hasTS := cfg.TileSize()
	return &format.Config{
		TileSize:             ts,
		HasTileSize:          hasTS,
		CorruptTilePolicy:    cfg.CorruptTilePolicy(),
		NDPISynthesizedLabel: cfg.NDPISynthesizedLabel(),
		Backing:              cfg.Backing(),
	}
}
