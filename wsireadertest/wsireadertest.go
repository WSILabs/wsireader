// Package wsireadertest provides test helpers for wsireader consumers and the
// library's own internal tests. Helpers here construct wsireader.Config
// values with explicit field overrides — never call this from production
// code paths.
package wsireadertest

import "github.com/wsilabs/wsireader"

// NewConfig constructs an wsireader.Config for use in tests. A non-zero
// tileSize is treated as explicitly set (TileSize ok=true); a zero Size
// is treated as "use format default" (TileSize ok=false). The policy
// argument follows the same semantics as WithCorruptTilePolicy.
func NewConfig(tileSize wsireader.Size, policy wsireader.CorruptTilePolicy) *wsireader.Config {
	return wsireader.NewTestConfig(tileSize, policy)
}
