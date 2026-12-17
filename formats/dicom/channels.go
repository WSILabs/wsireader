package dicom

import (
	"fmt"
	"sort"
	"strconv"

	"github.com/wsilabs/wsireader"
	"github.com/wsilabs/wsireader/decoder"
	idicom "github.com/wsilabs/wsireader/internal/dicom"
)

// Fluorescence series (#42 step 4). Every IDC fluorescence series we hold
// (HTAN OHSU, WUSTL, HMS, TNP SARDANA) stores one instance per (level,
// optical path), all MONOCHROME2 with one unsigned 8- or 16-bit sample, and
// marks every path's illumination as epifluorescence (DCM 111743); every
// brightfield instance is marked DCM 111744. Such a series opens as one
// pyramid with one plane per optical path, even with a single path.

// isFluorescence reports whether every VOLUME level's optical paths are
// all epifluorescence. A series mixing fluorescence and other paths is
// refused; one without illumination codes is not fluorescence.
func isFluorescence(levels []levelInfo) (bool, error) {
	fl, other := 0, 0
	for _, l := range levels {
		for _, p := range l.inst.OpticalPaths {
			if p.Fluorescence() {
				fl++
			} else {
				other++
			}
		}
	}
	if fl > 0 && other > 0 {
		return false, fmt.Errorf("dicom: series mixes %d epifluorescence and %d other optical paths: %w", fl, other, wsireader.ErrUnsupportedFormat)
	}
	return fl > 0, nil
}

// singlePath reports whether every level holds the same single optical
// path.
func singlePath(levels []levelInfo) bool {
	id := ""
	for i, l := range levels {
		ps := l.inst.OpticalPaths
		if len(ps) != 1 || l.inst.NumOpticalPaths > 1 || (i > 0 && ps[0].ID != id) {
			return false
		}
		id = ps[0].ID
	}
	return true
}

// channelPlanes groups a fluorescence series' VOLUME levels (largest
// first) into one plane per optical path, ordered numerically by Optical
// Path Identifier when every identifier is a non-negative integer, else by
// the string. Each path's levels must have the same sizes and tile sizes as
// every other path's. It returns the planes' levels and their paths.
//
// Refused until a sample needs them, wrapping wsireader.ErrUnsupportedFormat:
// an instance holding several optical paths or focal planes, samples that
// aren't one unsigned MONOCHROME2 sample of 8 or 16 bits with every bit
// stored, mixed bit depths, a transfer syntax that doesn't decode to gray,
// and paths whose levels differ.
func channelPlanes(levels []levelInfo) ([][]levelInfo, []idicom.OpticalPath, error) {
	refuse := func(format string, a ...any) error {
		return fmt.Errorf("dicom: "+format+": %w", append(a, wsireader.ErrUnsupportedFormat)...)
	}
	byPath := map[string][]levelInfo{}
	paths := map[string]idicom.OpticalPath{}
	bits := 0
	for _, l := range levels {
		in := l.inst
		if len(in.OpticalPaths) != 1 || in.NumOpticalPaths > 1 {
			return nil, nil, refuse("%s holds %d optical paths: several channels in one instance aren't supported until a sample needs them (#42)", in.Path, max(len(in.OpticalPaths), in.NumOpticalPaths))
		}
		if in.FocalPlanes > 1 {
			return nil, nil, refuse("%s holds %d focal planes: fluorescence Z-stacks aren't supported until a sample needs them (#42)", in.Path, in.FocalPlanes)
		}
		if err := checkChannelInstance(in); err != nil {
			return nil, nil, refuse("%s: %v", in.Path, err)
		}
		if bits == 0 {
			bits = in.BitsAllocated
		} else if in.BitsAllocated != bits {
			return nil, nil, refuse("%s has %d-bit samples where others have %d: channels of different bit depths aren't supported", in.Path, in.BitsAllocated, bits)
		}
		p := in.OpticalPaths[0]
		byPath[p.ID] = append(byPath[p.ID], l)
		if _, ok := paths[p.ID]; !ok {
			paths[p.ID] = p
		}
	}

	ids := make([]string, 0, len(byPath))
	for id := range byPath {
		ids = append(ids, id)
	}
	orderPathIDs(ids)

	type geom struct{ w, h, tw, th int }
	geometry := func(ls []levelInfo) []geom {
		g := make([]geom, len(ls))
		for i, l := range ls {
			g[i] = geom{l.inst.TotalCols, l.inst.TotalRows, l.inst.TileCols, l.inst.TileRows}
		}
		return g
	}
	planes := make([][]levelInfo, len(ids))
	outPaths := make([]idicom.OpticalPath, len(ids))
	var first []geom
	for i, id := range ids {
		ls := byPath[id] // largest first: levels was sorted
		for j := 1; j < len(ls); j++ {
			if ls[j].inst.TotalCols == ls[j-1].inst.TotalCols && ls[j].inst.TotalRows == ls[j-1].inst.TotalRows {
				return nil, nil, fmt.Errorf("dicom: optical path %q has %d different instances for the %d×%d level; which one is the level is ambiguous", id, 2, ls[j].inst.TotalCols, ls[j].inst.TotalRows)
			}
		}
		g := geometry(ls)
		if i == 0 {
			first = g
		} else if !sameGeometry(first, g) {
			return nil, nil, refuse("optical path %q has levels %v, optical path %q has %v: channels whose levels differ aren't supported", id, g, ids[0], first)
		}
		planes[i] = ls
		outPaths[i] = paths[id]
	}
	return planes, outPaths, nil
}

func sameGeometry[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// checkChannelInstance refuses an instance a Gray8 or Gray16 plane can't
// read: one unsigned MONOCHROME2 sample of 8 or 16 bits, every bit stored
// (no sample stores fewer), in a transfer syntax that decodes to gray
// (native little-endian, JPEG 2000, or 8-bit JPEG baseline).
func checkChannelInstance(in idicom.Instance) error {
	if in.SamplesPerPixel != 1 || in.Photometric != "MONOCHROME2" {
		return fmt.Errorf("%s with %d samples per pixel, want one MONOCHROME2 sample", in.Photometric, in.SamplesPerPixel)
	}
	if in.PixelRepresentation != 0 {
		return fmt.Errorf("signed samples (Pixel Representation %d) aren't supported until a sample needs them (#42)", in.PixelRepresentation)
	}
	if in.BitsAllocated != 8 && in.BitsAllocated != 16 {
		return fmt.Errorf("%d bits allocated, want 8 or 16", in.BitsAllocated)
	}
	if in.BitsStored != in.BitsAllocated {
		return fmt.Errorf("%d of %d bits stored: not supported until a sample needs it (#42)", in.BitsStored, in.BitsAllocated)
	}
	switch c := compressionForSyntax(in.TransferSyntax); {
	case !in.PixelData.Encapsulated && (in.TransferSyntax == "1.2.840.10008.1.2.1" || in.TransferSyntax == "1.2.840.10008.1.2"):
	case in.PixelData.Encapsulated && c == wsireader.CompressionJP2K:
	case in.PixelData.Encapsulated && in.TransferSyntax == "1.2.840.10008.1.2.4.50" && in.BitsAllocated == 8:
	default:
		return fmt.Errorf("transfer syntax %s doesn't decode to gray channels yet (#42)", in.TransferSyntax)
	}
	return nil
}

// orderPathIDs sorts Optical Path Identifiers numerically when every one is
// a non-negative integer ("0" … "39" in every IDC series), else as strings.
func orderPathIDs(ids []string) {
	nums := make(map[string]int, len(ids))
	for _, id := range ids {
		n, err := strconv.Atoi(id)
		if err != nil || n < 0 || strconv.Itoa(n) != id {
			sort.Strings(ids)
			return
		}
		nums[id] = n
	}
	sort.Slice(ids, func(i, j int) bool { return nums[ids[i]] < nums[ids[j]] })
}

// channelsOf describes the planes' channels: the name is the Optical Path
// Description (else the identifier), BitsStored the instances' Bits Stored,
// and Properties carry the identifier and the illumination wavelength. The
// files give no display color.
func channelsOf(paths []idicom.OpticalPath, bitsStored int) []wsireader.Channel {
	out := make([]wsireader.Channel, len(paths))
	for i, p := range paths {
		name := p.Description
		if name == "" {
			name = p.ID
		}
		props := map[string]string{"dicom.optical_path_id": p.ID}
		if p.WavelengthNM > 0 {
			props["dicom.illumination_wavelength_nm"] = strconv.FormatFloat(p.WavelengthNM, 'g', -1, 64)
		}
		out[i] = wsireader.Channel{Name: name, Samples: 1, BitsStored: bitsStored, Component: -1, Properties: props}
	}
	return out
}

// decodeNativeGray converts one native frame of a channel plane, one
// unsigned 8- or 16-bit (little-endian) sample per pixel, to opts.Format
// (zero: the native Gray8 or Gray16), widened as decoder.CanConvert allows,
// into opts.Dst when it is given.
func decodeNativeGray(raw []byte, in idicom.Instance, opts decoder.DecodeOptions) (*decoder.Image, error) {
	native := decoder.Gray8
	if in.BitsAllocated == 16 {
		native = decoder.Gray16
	}
	requested := opts.Format
	if requested.IsZero() && opts.Dst != nil {
		requested = opts.Dst.Format
	}
	format, err := decoder.ResolveFrom(requested, native)
	if err != nil {
		return nil, fmt.Errorf("dicom: native frames: %w", err)
	}
	w, h := in.TileCols, in.TileRows
	if len(raw) != w*h*native.BytesPerPixel() {
		return nil, fmt.Errorf("dicom: native frame is %d bytes, want %d×%d×%d: %w", len(raw), w, h, native.BytesPerPixel(), decoder.ErrCorruptInput)
	}
	src := &decoder.Image{Width: w, Height: h, Stride: w * native.BytesPerPixel(), Format: native, Pix: raw}
	if opts.Dst == nil && format == native {
		return src, nil
	}
	dst := opts.Dst
	if dst == nil {
		dst = decoder.NewImageFormat(w, h, format)
	} else {
		if !dst.Format.IsZero() && dst.Format != format {
			return nil, fmt.Errorf("dicom: native frames: %w: dst is %v, decoding to %v", decoder.ErrUnsupportedPixelFormat, dst.Format, format)
		}
		dst.Format = format
		if dst.Stride == 0 {
			dst.Stride = w * format.BytesPerPixel()
		}
	}
	if err := decoder.ConvertInto(src, dst); err != nil {
		return nil, fmt.Errorf("dicom: native frames: %w", err)
	}
	return dst, nil
}
