// Package all registers every format implemented by wsireader. Import this
// package for its side effect (via a blank import).
//
//	import _ "github.com/wsilabs/wsireader/formats/all"
//
// Each format package's init() calls format.Register; importing this package
// triggers all of them in the correct order.
package all

import (
	// Import all format packages for their init() side effects.
	// Order matters: more-specific formats before catch-alls.
	_ "github.com/wsilabs/wsireader/formats/bif"
	_ "github.com/wsilabs/wsireader/formats/cogwsi"
	// dicom registers a path-aware hook (not the normal registry opener) —
	// it must be imported here so the hook is installed before any OpenFile call.
	_ "github.com/wsilabs/wsireader/formats/dicom"
	_ "github.com/wsilabs/wsireader/formats/ife"
	_ "github.com/wsilabs/wsireader/formats/leicascn"
	_ "github.com/wsilabs/wsireader/formats/ndpi"
	_ "github.com/wsilabs/wsireader/formats/ometiff"
	_ "github.com/wsilabs/wsireader/formats/philipstiff"
	_ "github.com/wsilabs/wsireader/formats/qptiff"
	_ "github.com/wsilabs/wsireader/formats/svs"
	// SZI before generictiff so ZIP-magic detection runs first.
	_ "github.com/wsilabs/wsireader/formats/szi"
	// DZI installs a path-aware OpenFile hook (like dicom); no content matcher.
	_ "github.com/wsilabs/wsireader/formats/dzi"
	// mrxs likewise: a .mrxs file plus its sibling data folder.
	_ "github.com/wsilabs/wsireader/formats/mrxs"
	// generictiff must be last: it's the catch-all.
	_ "github.com/wsilabs/wsireader/formats/generictiff"
)
