package bif_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/wsilabs/wsireader"
	_ "github.com/wsilabs/wsireader/formats/all"
)

// Secondary coarse gate: legacy L0 stitched dims vs openslide (the all-4 oracle;
// bio-formats crashes on 3 of 4 — see design §0). Targets are Phase-0-measured
// constants from `openslide-show-properties` (hardcoded with provenance, like
// the bio-formats spatial oracle).
//
// Since v0.59 (opentile-go#68) wsireader honors the per-column/per-row cross-axis drift
// the scanner records in its joint graph (a faint stage skew), so the stitched
// hull is a slight parallelogram whose bounding box is LARGER than openslide's
// nominal (de-sheared) extent by the integrated drift span. openslide is
// therefore a LOWER bound: ours must be ≥ openslide (less a few px of
// reader-disagreement slack) and ≤ openslide + the drift cap (≈ a few px per
// grid row/column). The PRIMARY correctness gates are placement-fidelity
// (TestLegacyPlacementResidual, TestLegacySeamContinuity, TestLegacyCrossAxisYDrift),
// not these dims.
func TestLegacyDimsVsOpenslide(t *testing.T) {
	dir := os.Getenv("WSIREADER_TESTDIR")
	if dir == "" {
		t.Skip("WSIREADER_TESTDIR not set")
	}
	type want struct {
		osW, osH       int
		naiveW, naiveH int // for the better-than-naive assertion
	}
	targets := map[string]want{
		"1_19":         {9583, 11645, 10240, 12240},
		"AC1.592":      {25754, 21966, 27648, 23120},
		"S12-18199-1A": {17194, 10349, 18432, 10880},
		"OS-1":         {105813, 93951, 118784, 102000},
	}
	const lowerSlack = 8  // openslide-vs-bio-formats reader disagreement (px)
	const driftPerGap = 8 // cross-axis drift cap per grid row/column (px; older iScan stages skew up to ~6/gap)
	for name, w := range targets {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, "bif", name+".bif")
			if _, err := os.Stat(path); err != nil {
				t.Skipf("%s not present", name)
			}
			s, err := wsireader.OpenFile(path)
			if err != nil {
				t.Fatalf("open: %v", err)
			}
			defer s.Close()
			lvl, err := s.Default().Level(0)
			if err != nil {
				t.Fatal(err)
			}
			dW := lvl.Size.W - w.osW
			dH := lvl.Size.H - w.osH
			// Width drift accumulates over the vertical joins (one per grid row);
			// height drift over the horizontal joins (one per grid column).
			capW := lvl.Grid.H * driftPerGap
			capH := lvl.Grid.W * driftPerGap
			t.Logf("%s L0 = %dx%d, openslide = %dx%d (dW=%+d dH=%+d, drift cap +%d/+%d)",
				name, lvl.Size.W, lvl.Size.H, w.osW, w.osH, dW, dH, capW, capH)
			if dW < -lowerSlack || dW > capW || dH < -lowerSlack || dH > capH {
				t.Errorf("%s L0 = %dx%d, openslide = %dx%d (dW=%+d dH=%+d; want dW∈[-%d,%d] dH∈[-%d,%d])",
					name, lvl.Size.W, lvl.Size.H, w.osW, w.osH, dW, dH, lowerSlack, capW, lowerSlack, capH)
			}
			naiveErrW := w.naiveW - w.osW
			if naiveErrW > 0 && absInt(dW)*10 > naiveErrW {
				t.Errorf("%s width error %d not <10%% of naive error %d", name, absInt(dW), naiveErrW)
			}
		})
	}
}

func absInt(a int) int {
	if a < 0 {
		return -a
	}
	return a
}
