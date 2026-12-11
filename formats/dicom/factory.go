package dicom

import (
	"github.com/wsilabs/wsireader"
)

func init() {
	wsireader.SetDICOMPathOpenHook(openForHook)
	wsireader.SetDICOMSeriesOpenHook(openSeriesForHook)
}
