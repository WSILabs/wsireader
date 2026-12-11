// testfactory_test.go provides a thin Factory shim for white-box tests that
// were written against the pre-v0.23 Factory API.
package ndpi

import (
	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Factory is a thin test shim.
type Factory struct{}

// New returns a Factory shim. Only used in white-box tests.
func New() *Factory { return &Factory{} }

// Format returns FormatNDPI.
func (f *Factory) Format() wsireader.Format { return wsireader.FormatNDPI }

// Supports reports whether the tiff.File looks like an NDPI file.
func (f *Factory) Supports(file *tiff.File) bool {
	pages := file.Pages()
	if len(pages) == 0 {
		return false
	}
	p := pages[0]
	if _, ok := p.ScalarU32(tagFileFormat); !ok {
		return false
	}
	_, ok := p.ASCII(tagMake)
	return ok
}

// Open constructs a format.Reader from an already-parsed tiff.File.
func (f *Factory) Open(file *tiff.File, cfg *wsireader.Config) (format.Reader, error) {
	return openFromTIFFFile(file, wsireaderConfigToFormatConfig(cfg))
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
