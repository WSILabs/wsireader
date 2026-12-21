package wsireader

// Format identifies the source file format.
type Format string

const (
	FormatSVS  Format = "svs"
	FormatNDPI Format = "ndpi"
	// FormatPhilipsTIFF is the Philips IntelliSite Pathology Solution TIFF
	// reader. Renamed in v0.12 from FormatPhilips to FormatPhilipsTIFF to
	// align with v0.10's FormatGenericTIFF and v0.11's FormatLeicaSCN naming
	// convention; Philips has multiple WSI file formats (TIFF; iSyntax), so
	// the bare "philips" identifier was ambiguous. Reports as "philips-tiff".
	FormatPhilipsTIFF Format = "philips-tiff"
	// FormatOMETIFF is the OME-TIFF reader. Renamed in v0.12 to align
	// with v0.10/v0.11's FormatGenericTIFF / FormatLeicaSCN convention;
	// OME has multiple file formats (OME-TIFF, OME-Zarr, OME-NGFF), so
	// the bare "ome" identifier ambiguously claimed the family.
	FormatOMETIFF Format = "ome-tiff"
	FormatBIF     Format = "bif"
	FormatIFE     Format = "ife"
	// FormatGenericTIFF is the catch-all reader for tiled pyramidal TIFF
	// without vendor metadata (added in v0.10). Activates when no
	// vendor format factory claims the file. Reports as "generic-tiff"
	// to differentiate from possible future generic-non-TIFF readers.
	FormatGenericTIFF Format = "generic-tiff"
	// FormatLeicaSCN is the Leica SCN reader (added in v0.11). SCN is a
	// BigTIFF dialect produced by Leica SCN400 / SCN400F scanners;
	// scanner production stopped ~2015. Reports as "leica-scn" to
	// differentiate from other Leica-related formats (LIF, LMS) that
	// aren't SCN.
	FormatLeicaSCN Format = "leica-scn"
	// FormatSZI identifies a Smart Zoom Image file (ZIP-wrapped
	// Microsoft Deep Zoom pyramid + scan-properties.xml +
	// associated_images/, per the smartinmedia/SZI-Format spec).
	//
	// Added in v0.16.
	FormatSZI Format = "szi"
	// FormatCOGWSI identifies a Cloud Optimized GeoTIFF for WSI file —
	// a strict extension of GDAL Cloud Optimized GeoTIFF carrying
	// WSI-specific private tags + ghost-area marker. Spec at
	// docs/specs/2026-05-20-cog-wsi-format.md. Added in v0.19.
	FormatCOGWSI Format = "cog-wsi"
	// FormatDICOM identifies a DICOM VL Whole Slide Microscopy Image Storage
	// series (one directory of .dcm instances per series). The first multi-file
	// format in wsireader; opened via OpenFile(directoryPath). Added in v0.32.
	FormatDICOM Format = "dicom"
	// FormatDZI identifies a bare Deep Zoom Image — a filesystem .dzi XML
	// manifest plus a sibling <name>_files/<level>/<col>_<row>.<ext> tile tree
	// (the OpenSeadragon / Microsoft Deep Zoom layout). Unlike SZI (a ZIP
	// wrapper), bare DZI is opened from a path via OpenFile (the .dzi file or a
	// directory containing exactly one), like DICOM. Overlap=0 only. Added in v0.52.
	FormatDZI Format = "dzi"
	// FormatMRXS identifies a 3DHISTECH MIRAX slide: a .mrxs file (a JPEG
	// preview) plus a sibling folder holding Slidedat.ini, an index and data
	// files. Opened from the .mrxs path via OpenFile, like DICOM and bare DZI.
	// Brightfield only; levels are stitched from overlapping camera frames
	// (OverlapStitched). Added in v0.72.
	FormatMRXS Format = "mrxs"
	// FormatQPTIFF identifies a PerkinElmer (now Akoya) Vectra QPTIFF
	// whole-slide scan: a TIFF or BigTIFF whose directories each describe
	// themselves in PerkinElmer-QPI XML. Brightfield scans open as one RGB
	// plane, fluorescence scans as one Gray8 plane per band; inForm component
	// exports (unmixed float32 components) are refused. Added in v0.90.
	FormatQPTIFF Format = "qptiff"
	// FormatUnknown is the zero value of Format, used when a file did not
	// open as any known format (e.g. Report.Format on an Unopenable file).
	FormatUnknown Format = ""
)

// FormatInfo describes one format this build can open; see [Formats].
type FormatInfo struct {
	// Format is the value Slide.Format reports for a file of this format.
	Format Format

	// PathOnly reports a format read from a path rather than from bytes:
	// a DICOM folder, a bare DZI manifest beside its tile folder, a MIRAX
	// .mrxs file beside its data folder. Only OpenFile opens these; Open,
	// given an io.ReaderAt, can't.
	PathOnly bool

	// Fallback reports a catch-all format, tried only after every other
	// format has declined the file (generic TIFF).
	Fallback bool
}

// Formats lists the formats this build can open, in the order OpenFile
// tries them: the path formats first, then the formats read from bytes,
// then the fallbacks. Which formats are present depends on the format
// packages imported (formats/all imports every one). A file no listed
// format claims fails to open with [ErrUnknownFormat]. Added in v0.91
// (#109).
func Formats() []FormatInfo {
	var out []FormatInfo
	for _, p := range []struct {
		set bool
		f   Format
	}{
		{dicomPathOpenHook != nil, FormatDICOM},
		{dziPathOpenHook != nil, FormatDZI},
		{mrxsPathOpenHook != nil, FormatMRXS},
	} {
		if p.set {
			out = append(out, FormatInfo{Format: p.f, PathOnly: true})
		}
	}
	if registeredFormatsHook != nil {
		main, fallback := registeredFormatsHook()
		for _, f := range main {
			out = append(out, FormatInfo{Format: f})
		}
		for _, f := range fallback {
			out = append(out, FormatInfo{Format: f, Fallback: true})
		}
	}
	return out
}
