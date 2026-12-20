package qptiff_test

import (
	"testing"

	"github.com/wsilabs/wsireader/internal/testutil"
)

// TestFuzzSeeds writes the synthetic brightfield and fluorescence scans
// as seeds for tests/fuzz (see testutil.FuzzSeedEnv).
func TestFuzzSeeds(t *testing.T) {
	testutil.WriteFuzzSeed(t, "qptiff-brightfield.qptiff", buildQPTIFF(brightfield()))
	testutil.WriteFuzzSeed(t, "qptiff-fluorescence.qptiff", buildQPTIFF(fluorescence()))
}
