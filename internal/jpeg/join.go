package jpeg

import "fmt"

// JoinStrips returns a stripped TIFF JPEG image (its strips plus the page's
// JPEGTables, tag 347) as one self-contained JPEG stream of width × height,
// the form AssociatedImage.Bytes() promises (WSILabs/wsitools#59, #61).
//
// Two TIFF layouts:
//   - one JPEG per strip (strip 1 starts with SOI; Aperio and wsitools write
//     this): the strips are joined into one frame at restart markers, with the
//     tables spliced in and the restart interval set to one strip's MCU count
//     (ConcatenateScans + StripRestartInterval);
//   - one JPEG split across strips at restart markers: the strips are
//     concatenated, the tables spliced in, and the SOF patched to the full
//     image size (it carries the first strip's height).
//
// rgb splices an Adobe APP14 (transform 0) marker so a decoder reads the
// components as RGB, as a TIFF reader does for PhotometricInterpretation 2.
func JoinStrips(strips [][]byte, width, height int, tables []byte, rgb bool) ([]byte, error) {
	if len(strips) == 0 {
		return nil, fmt.Errorf("%w: no strips", ErrBadJPEG)
	}
	if width <= 0 || height <= 0 || width > 0xFFFF || height > 0xFFFF {
		return nil, fmt.Errorf("%w: %dx%d doesn't fit a JPEG SOF", ErrBadJPEG, width, height)
	}
	separate := len(strips) > 1 && len(strips[1]) >= 2 && strips[1][0] == 0xFF && strips[1][1] == 0xD8
	if !separate {
		var data []byte
		for _, s := range strips {
			data = append(data, s...)
		}
		if len(tables) > 0 {
			var err error
			if rgb {
				data, err = InsertTablesAndAPP14(data, tables)
			} else {
				data, err = InsertTables(data, tables)
			}
			if err != nil {
				return nil, fmt.Errorf("splice JPEGTables: %w", err)
			}
		}
		if patched, err := ReplaceSOFDimensions(data, uint16(width), uint16(height)); err == nil {
			data = patched
		}
		return data, nil
	}

	probe := strips[0]
	if len(tables) > 0 {
		var err error
		if probe, err = InsertTables(strips[0], tables); err != nil {
			return nil, fmt.Errorf("splice JPEGTables into strip 0: %w", err)
		}
	}
	mcuW, mcuH, err := MCUSizeOf(probe)
	if err != nil {
		return nil, fmt.Errorf("strip 0 MCU size: %w", err)
	}
	sof, err := FirstFragmentSOF(strips[0])
	if err != nil {
		return nil, fmt.Errorf("strip 0 SOF: %w", err)
	}
	ri, err := StripRestartInterval(sof, mcuW, mcuH, true)
	if err != nil {
		return nil, err
	}
	return ConcatenateScans(strips, ConcatOpts{
		Width:           uint16(width),
		Height:          uint16(height),
		JPEGTables:      tables,
		ColorspaceFix:   rgb,
		RestartInterval: ri,
	})
}
