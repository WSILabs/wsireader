package format

import (
	"io"

	"github.com/wsilabs/wsireader"
)

func init() {
	wsireader.SetOpenAnyHook(bridgeOpenAny)
	wsireader.SetRegisteredFormatsHook(registered)
}

// bridgeOpenAny translates wsireader's flat config arguments into a format.Config
// and calls OpenAny. Returns format.Reader as an any interface; open.go
// type-asserts it to slideReader (which has the same method set as format.Reader).
//
// This bridge exists to break the import cycle:
//
//	wsireader → internal/format → wsireader  (would be a cycle)
//
// Instead: internal/format → wsireader (one-way), wsireader sets the hook via
// an exported function that takes only wsireader-defined types.
func bridgeOpenAny(
	r io.ReaderAt,
	size int64,
	tileSize wsireader.Size,
	hasTileSize bool,
	corruptTilePolicy wsireader.CorruptTilePolicy,
	ndpiSynthLabel bool,
	backing wsireader.Backing,
) (any, error) {
	cfg := &Config{
		TileSize:             tileSize,
		HasTileSize:          hasTileSize,
		CorruptTilePolicy:    corruptTilePolicy,
		NDPISynthesizedLabel: ndpiSynthLabel,
		Backing:              backing,
	}
	return OpenAny(r, size, cfg)
}
