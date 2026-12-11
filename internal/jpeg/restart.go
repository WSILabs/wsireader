package jpeg

import "fmt"

// StripRestartInterval returns the restart interval for joining
// independently encoded JPEG strips into one frame with ConcatenateScans: the
// number of MCUs in one strip, ceil(W/mcuW) × ceil(H/mcuH), from the strip's
// own SOF dimensions.
//
// Each strip's encoder pads a partial edge MCU, so the count rounds up per
// dimension. Python opentile (and this package before WSILabs/wsitools#59)
// used floor(W×H / (mcuW×mcuH)), which undercounts whenever the width isn't a
// multiple of the MCU width: CMU-1-Small-Region's 574-px-wide thumbnail with
// 8×8 MCUs and 16-row strips got 143 instead of 144, and decoders then met
// each restart marker one MCU early ("extraneous bytes before marker 0xd0").
//
// multi reports whether more than one strip will be joined. Then every strip
// but the last must be a whole number of MCU rows tall, or the strips can't be
// joined at restart boundaries, and an error is returned.
func StripRestartInterval(sof *SOF, mcuW, mcuH int, multi bool) (int, error) {
	if sof == nil {
		return 0, fmt.Errorf("%w: no SOF", ErrBadJPEG)
	}
	if mcuW <= 0 || mcuH <= 0 {
		return 0, fmt.Errorf("invalid MCU size %dx%d", mcuW, mcuH)
	}
	w, h := int(sof.Width), int(sof.Height)
	if multi && h%mcuH != 0 {
		return 0, fmt.Errorf("%w: strip height %d is not a multiple of the %d-row MCU; strips can't be joined at restart boundaries", ErrBadJPEG, h, mcuH)
	}
	return ((w + mcuW - 1) / mcuW) * ((h + mcuH - 1) / mcuH), nil
}
