// testfactory_test.go provides a thin Factory shim for white-box tests that
// were written against the pre-v0.23 Factory API.
package leicascn

import (
	"strings"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/internal/format"
	"github.com/wsilabs/wsireader/internal/tiff"
)

// Factory is a thin test shim.
type Factory struct{}

// New returns a Factory shim. Only used in white-box tests.
func New() *Factory { return &Factory{} }

// Format returns FormatLeicaSCN.
func (f *Factory) Format() wsireader.Format { return wsireader.FormatLeicaSCN }

// Supports reports whether the tiff.File looks like a Leica SCN file.
func (f *Factory) Supports(file *tiff.File) bool {
	pages := file.Pages()
	if len(pages) == 0 {
		return false
	}
	desc, ok := pages[0].ImageDescription()
	return ok && strings.Contains(desc, SchemaURN)
}

// Open constructs a *tiler from an already-parsed tiff.File. A slide of
// several regions is a *stitchedTiler; its tiler is returned.
func (f *Factory) Open(file *tiff.File, cfg *wsireader.Config) (*tiler, error) {
	r, err := openFromTIFFFile(file, wsireaderConfigToFormatConfig(cfg))
	if err != nil {
		return nil, err
	}
	if st, ok := r.(*stitchedTiler); ok {
		return st.tiler, nil
	}
	return r.(*tiler), nil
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
