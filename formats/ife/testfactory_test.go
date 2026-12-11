// testfactory_test.go provides a thin Factory shim for white-box tests that
// were written against the pre-v0.23 Factory API.
package ife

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

// Format returns FormatIFE.
func (f *Factory) Format() wsireader.Format { return wsireader.FormatIFE }

// Supports always returns false for IFE (non-TIFF format).
func (f *Factory) Supports(_ *tiff.File) bool { return false }

// SupportsRaw reports whether r looks like an IFE file.
func (f *Factory) SupportsRaw(r io.ReaderAt, size int64) bool {
	return matchIFE(r, size) == nil
}

// OpenRaw constructs a *tiler from a raw reader.
func (f *Factory) OpenRaw(r io.ReaderAt, size int64, cfg *wsireader.Config) (*tiler, error) {
	reader, err := openIFEFormat(r, size, wsireaderConfigToFormatConfig(cfg))
	if err != nil {
		return nil, err
	}
	return reader.(*tiler), nil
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
