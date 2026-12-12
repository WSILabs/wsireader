package dzi

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/wsilabs/wsireader"
	idzi "github.com/wsilabs/wsireader/internal/dzi"
)

// loadSidecar reads the optional scan-properties.xml beside the .dzi (#7):
// the same file and layout an SZI carries, so an unzipped SZI keeps its
// metadata. The .dzi manifest itself stays standard Deep Zoom.
//
// The sidecar is metadata only, so a problem with it never stops the slide
// from opening. It is used when it names this image: its ImageWidth and
// ImageHeight match the manifest, or it gives no size and this is the
// directory's only .dzi. Otherwise it is ignored, and the reason is kept for
// Validate.
func (t *Tiler) loadSidecar(dziPath string) {
	dir := filepath.Dir(dziPath)
	p := filepath.Join(dir, idzi.ScanPropertiesFile)
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		t.sidecarIssue = sidecarIssue{wsireader.CheckNonConformantFormat, fmt.Sprintf("%s: %v", idzi.ScanPropertiesFile, err)}
		return
	}
	sp, err := idzi.ParseScanProperties(data)
	if err != nil {
		t.sidecarIssue = sidecarIssue{wsireader.CheckNonConformantFormat, fmt.Sprintf("%s is not valid XML, ignored: %v", idzi.ScanPropertiesFile, err)}
		return
	}
	switch {
	case sp.ImageWidth != 0 || sp.ImageHeight != 0:
		if sp.ImageWidth != t.manifest.Width || sp.ImageHeight != t.manifest.Height {
			t.sidecarIssue = sidecarIssue{wsireader.CheckInconsistentPyramid, fmt.Sprintf(
				"%s describes a %d×%d image, not this %d×%d one; ignored",
				idzi.ScanPropertiesFile, sp.ImageWidth, sp.ImageHeight, t.manifest.Width, t.manifest.Height)}
			return
		}
	default:
		if dzis, _ := filepath.Glob(filepath.Join(dir, "*.dzi")); len(dzis) != 1 {
			t.sidecarIssue = sidecarIssue{wsireader.CheckMissingMetadata, fmt.Sprintf(
				"%s gives no image size and the directory holds %d .dzi files; ignored",
				idzi.ScanPropertiesFile, len(dzis))}
			return
		}
	}
	t.metadata = sp.Cross
}

// sidecarIssue is why a scan-properties.xml sidecar was not used.
type sidecarIssue struct {
	code wsireader.CheckCode
	msg  string
}

// Validate reports a scan-properties.xml sidecar that was present but not
// used. Implements [wsireader.Validator].
func (t *Tiler) Validate(p *wsireader.ValidationProbe) {
	if t.sidecarIssue.code != "" {
		p.Flag(t.sidecarIssue.code, -1, -1, t.sidecarIssue.msg)
	}
}
