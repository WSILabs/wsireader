// Package format defines the internal Reader interface every
// wsireader format implementation provides. The public
// wsireader.Slide type wraps a Reader and delegates method calls.
// This interface is internal to wsireader; external callers use
// *wsireader.Slide.
//
// Each format package (formats/svs, formats/ometiff, etc.) registers
// itself via Register in its init() function. wsireader.OpenFile and
// wsireader.Open dispatch through OpenAny, which probes each registered
// format in registration order.
//
// Replaces the public Tiler interface as of wsireader v0.23.
package format
