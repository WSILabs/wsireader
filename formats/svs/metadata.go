package svs

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"github.com/wsilabs/wsireader"
)

// Metadata is the SVS-specific slide metadata. It embeds wsireader.Metadata so
// the common fields (magnification, scanner identity, acquisition datetime)
// are populated via the embedded struct; Aperio-specific fields (MPP,
// SoftwareLine, Filename) live on the outer struct.
//
// Consumers read the common fields via wsireader.Slide.Metadata() as usual;
// to read the Aperio-specific fields, pass the Tiler to svs.MetadataOf.
//
// AcquisitionDateTime on the embedded wsireader.Metadata carries the Aperio
// Date+Time fields as recorded, the scanner's wall clock. When the file also
// records a "Time Zone" (GMT-05:00, GMT+0200), the time carries that fixed
// offset (#186). Most Aperio files record none; then the wall clock is labeled
// UTC, and callers should treat it as the scanner's local time.
type Metadata struct {
	wsireader.Metadata
	MPP          float64 // microns per pixel
	SoftwareLine string  // first line of ImageDescription
	Filename     string  // Aperio "Filename" key if present

	// Exports are the Aperio ImageScope Extract Image Region exports that
	// made this file, newest first; empty for a file as the scanner wrote it.
	// The newest export's description, when it has one, is also
	// Properties[wsireader.PropertyComments].
	Exports []Export
}

// Export is one Aperio ImageScope Extract Image Region export recorded in an
// SVS file's ImageDescription. ImageScope writes the region's geometry and
// the text of its Description box, then the source file's own description,
// so a crop of a crop records every export before it.
type Export struct {
	// Software is the first line the export wrote, such as
	// "Aperio Image Library v12.4.7".
	Software string
	// Geometry is the source's level-0 size, the region taken from it, the
	// tile size, the output size when the region was scaled, and the
	// compression, such as
	// "46000x32914 [42673,5576 2000x2000] (256x256) JPEG/RGB Q=70".
	Geometry string
	// Description is the text typed in the export's Description box, "" when
	// it was left empty. ImageScope cuts the text at its first "|" (the rest
	// joins the "key = value" properties) and writes it in the Windows code
	// page; it is decoded as UTF-8 when its bytes are valid UTF-8, else as
	// Windows-1252.
	Description string
}

// WriterVendor describes the SVS writer detected from the
// ImageDescription first line. SVS is the WSI ad-hoc standard and
// is written by multiple vendors (Aperio canonical, Grundium,
// likely 3DHistech via export). The first line of the
// ImageDescription names the writer:
//
//	"Aperio Image Library v11.2.1"     → Aperio canonical
//	"Aperio Leica Biosystems GT450 DX v1.2.4"
//	                                    → Leica Biosystems; "GT450 DX" model
//	"Aperio Image, Grundium Ocus"      → Grundium-written; "Ocus" model
//	"Aperio Image, <other>"            → other writer named in suffix
//	anything else                       → undetected; format-default fallback
//
// When undetected, the parser falls back to the "svs" namespace
// for Properties keys; standardized SVS-format keys (MPP, AppMag,
// ScanScope ID) still populate cross-format Metadata regardless.
type WriterVendor struct {
	Manufacturer string   // e.g., "Aperio", "Leica Biosystems", "Grundium", "" if undetected
	Model        string   // e.g., "Ocus", "" if not declared
	Softwares    []string // sensibly-split software components
}

// DetectWriter parses the SVS ImageDescription's first line to
// identify the writer-vendor. See WriterVendor for pattern map.
func DetectWriter(firstLine string) WriterVendor {
	line := strings.TrimSpace(firstLine)
	if line == "" {
		return WriterVendor{}
	}
	// "Aperio Image Library v..." → canonical Aperio
	if strings.HasPrefix(line, "Aperio Image Library") {
		return WriterVendor{
			Manufacturer: "Aperio",
			Model:        "",
			Softwares:    []string{line},
		}
	}
	// "Aperio Leica Biosystems <model> v<version>" → an Aperio GT450 scanner's
	// own banner (#182): "Aperio Leica Biosystems GT450 DX v1.2.4", "...
	// GT450 v1.0.1". The maker is named as Leica's GT450 DICOM export names
	// it (Manufacturer "Leica Biosystems", openslide-testdata Leica-4).
	if after, found := strings.CutPrefix(line, "Aperio "+makerLeica); found && (after == "" || after[0] == ' ') {
		return WriterVendor{
			Manufacturer: makerLeica,
			Model:        bannerModel(after),
			Softwares:    []string{line},
		}
	}
	// "Aperio Image, <name>" → writer is in the comma-suffix
	if after, found := strings.CutPrefix(line, "Aperio Image,"); found {
		writerID := strings.TrimSpace(after)
		// First word = manufacturer; rest = model (splitMaker), except
		// for a known maker with a space in its name.
		// e.g., "Grundium Ocus" → manufacturer="Grundium", model="Ocus"
		// e.g., "Some Vendor Pro 5" → manufacturer="Some", model="Vendor Pro 5"
		// e.g., "Leica Biosystems GT450" → "Leica Biosystems", "GT450"
		mfr, mod := splitMaker(writerID)
		return WriterVendor{
			Manufacturer: mfr,
			Model:        mod,
			Softwares:    []string{"Aperio Image", writerID},
		}
	}
	// Undetected: fall back to "" manufacturer; surface raw line as software.
	return WriterVendor{
		Manufacturer: "",
		Model:        "",
		Softwares:    []string{line},
	}
}

// makerLeica is the maker of Aperio GT450 scanners. Its name has two words,
// so it is matched whole where a maker is otherwise the first word.
const makerLeica = "Leica Biosystems"

// bannerModel is the model in the rest of a scanner banner after its maker:
// the words before a trailing version ("GT450 DX v1.2.4" → "GT450 DX").
func bannerModel(rest string) string {
	f := strings.Fields(rest)
	if n := len(f); n > 0 && len(f[n-1]) > 1 && f[n-1][0] == 'v' && f[n-1][1] >= '0' && f[n-1][1] <= '9' {
		f = f[:n-1]
	}
	return strings.Join(f, " ")
}

// splitMaker splits a scanner named as "<maker> <model>" into the two: the
// maker is the first word, or the whole of a known maker with a space in its
// name ("Leica Biosystems GT450 DX" → "Leica Biosystems", "GT450 DX"), in
// any case (DICOM Manufacturer strings vary).
func splitMaker(name string) (maker, model string) {
	if n := len(makerLeica); len(name) >= n && strings.EqualFold(name[:n], makerLeica) && (len(name) == n || name[n] == ' ') {
		return name[:n], strings.TrimSpace(name[n:])
	}
	f := strings.Fields(name)
	if len(f) == 0 {
		return "", ""
	}
	return f[0], strings.Join(f[1:], " ")
}

// parseDescription decodes the ImageDescription tag stored by Aperio scanners.
// Format: first line is a free-form software banner; subsequent content is
// '|'-separated "key = value" pairs embedded in the same string.
func parseDescription(desc string) (Metadata, error) {
	if !strings.HasPrefix(desc, aperioPrefix) {
		return Metadata{}, errors.New("svs: description is not Aperio")
	}
	var md Metadata

	// Cross-format: surface the full raw ImageDescription tag verbatim so
	// consumers that want the structured Aperio header can read it without
	// reaching back into the TIFF.
	md.ImageDescription = desc

	// Split off the software banner (first line).
	newline := strings.IndexByte(desc, '\n')
	if newline < 0 {
		md.SoftwareLine = desc
		w := DetectWriter(desc)
		md.ScannerManufacturer = w.Manufacturer
		md.ScannerModel = w.Model
		md.ScannerSoftware = w.Softwares
		// v0.20: Writer = the actual writer (per v0.18's detection).
		// For Aperio canonical (single-element softwares), use the full
		// SoftwareLine. For comma-suffix patterns (Grundium etc., two-
		// element), use the writer-vendor identifier from the suffix.
		if len(w.Softwares) >= 2 {
			md.Writer = w.Softwares[1]
		} else if len(w.Softwares) == 1 {
			md.Writer = w.Softwares[0]
		}
		return md, nil
	}
	md.SoftwareLine = strings.TrimRight(desc[:newline], "\r\n ")
	w := DetectWriter(md.SoftwareLine)
	md.ScannerSoftware = w.Softwares
	// v0.20: Writer = the actual writer (per v0.18's detection).
	// For Aperio canonical (single-element softwares), use the full
	// SoftwareLine. For comma-suffix patterns (Grundium etc., two-
	// element), use the writer-vendor identifier from the suffix.
	if len(w.Softwares) >= 2 {
		md.Writer = w.Softwares[1]
	} else if len(w.Softwares) == 1 {
		md.Writer = w.Softwares[0]
	}
	if writer, _, ok := wsitoolsConversion(md.SoftwareLine); ok {
		md.Writer = writer
	}

	// The scanner is the first line's writer, except where the first line
	// names software that copied a scan (#177):
	//   - in an ImageScope or wsitools export, the oldest banner in the
	//     chain, normally the scanner's own line;
	//   - in a wsitools conversion, the source it names in "(from X)".
	// When DetectWriter recognizes no maker in an export's oldest banner (a
	// source with no description), the first line's writer is kept, as
	// before #177.
	var source string
	md.Exports, source = parseExports(desc)
	scanner := scannerOf(md.SoftwareLine)
	if len(md.Exports) > 0 {
		if s := scannerOf(sourceSoftware(source)); s.Manufacturer != "" {
			scanner = s
		}
	}
	md.ScannerManufacturer = scanner.Manufacturer
	md.ScannerModel = scanner.Model
	if len(md.Exports) > 0 && md.Exports[0].Description != "" {
		md.SetProperty(wsireader.PropertyComments, md.Exports[0].Description)
	}

	// Parse '|' separated key-value pairs in the remainder.
	body := desc[newline+1:]
	kv := splitKV(body)

	if v, ok := kv["AppMag"]; ok {
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return md, fmt.Errorf("svs: parse AppMag %q: %w", v, err)
		}
		md.Magnification = parsed
	}
	if v, ok := kv["MPP"]; ok {
		parsed, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return md, fmt.Errorf("svs: parse MPP %q: %w", v, err)
		}
		md.MPP = parsed
		// Aperio reports a single MPP; pixels are square, so X == Y.
		md.Metadata.MPP = wsireader.MPP{X: parsed, Y: parsed}
	}
	if v, ok := kv["ScanScope ID"]; ok {
		md.ScannerSerial = v
	}
	if v, ok := kv["Filename"]; ok {
		md.Filename = v
	}
	if v, ok := kv["User"]; ok {
		md.SetProperty(wsireader.PropertyUserName, v)
	}

	// Cross-format vendor passthrough: surface every kv under the
	// scanner maker's namespace (propertyNamespace) so consumers can reach
	// format-specific fields without reparsing the raw ImageDescription.
	// Skip keys that contain characters never seen in real Aperio key
	// names — splitKV sees the codec/geometry prelude (e.g. "46000x32914
	// [...] JPEG/RGB Q=30") as a "key" because it embeds an '=' sign, but
	// it's not a real kv pair.
	namespace := propertyNamespace(scanner.Manufacturer)
	for k, v := range kv {
		if !isAperioKey(k) {
			continue
		}
		md.SetProperty(namespace+"."+k, v)
	}

	// Aperio Date/Time are separate fields in MM/DD/YYYY and HH:MM:SS form.
	date, hasDate := kv["Date"]
	tm, hasTime := kv["Time"]
	if hasDate && hasTime {
		parsed, err := parseAperioDateTime(date, tm)
		if err != nil {
			return md, fmt.Errorf("svs: parse Date/Time %q %q: %w", date, tm, err)
		}
		if off, ok := parseAperioTimeZone(kv["Time Zone"]); ok {
			y, mo, d := parsed.Date()
			h, mi, sec := parsed.Clock()
			parsed = time.Date(y, mo, d, h, mi, sec, 0, time.FixedZone("", off))
		}
		md.AcquisitionDateTime = parsed
	}
	return md, nil
}

// maxExports bounds the chain read from one ImageDescription. Real files
// record at most four exports; a crafted tag could describe millions.
const maxExports = 64

// parseExports reads the chain of Aperio ImageScope Extract Image Region
// exports from an ImageDescription, newest first (#172). An export writes
//
//	software \r\n geometry ;description ;source |properties
//
// where source is the source file's ImageDescription up to its first "|",
// so it holds every earlier export in the same form. The description ends
// at the first ";" segment that starts the source (see startsSource).
// ImageScope's Description box can't take a line break (Enter presses
// Export), and a ";" typed in it is written as is, so the segments before
// that point are one description. Descriptions were measured on ImageScope
// 12.4.7 exports of Aperio and Grundium scans; the chain without
// descriptions also on exports by ImageScope 9.1.5 to 12.2.2.
//
// A level-0 line with no ";" after its geometry is the scanner's own and
// ends the chain. So does an export of a source with an empty description
// whose box was left empty, which records nothing; no file shows a source
// with an empty description.
//
// source is what follows the oldest export: the scanner's own description
// up to its first "|" (all of desc up to it when there are no exports).
func parseExports(desc string) (exports []Export, source string) {
	if i := strings.IndexByte(desc, '|'); i >= 0 {
		desc = desc[:i]
	}
	var out []Export
	for len(out) < maxExports {
		nl := strings.IndexByte(desc, '\n')
		if nl < 0 {
			return out, desc
		}
		software := strings.TrimRight(desc[:nl], "\r ")
		rest := desc[nl+1:]
		semi := strings.IndexByte(rest, ';')
		if semi < 0 || !isGeometry(rest[:semi]) || strings.ContainsAny(rest[:semi], "\r\n") {
			return out, desc
		}
		// Walk the segments after the geometry to the first one that starts
		// the source; the description is everything before it.
		start, end, next := semi+1, len(rest), ""
		for p := start; ; {
			q := strings.IndexByte(rest[p:], ';')
			segEnd := len(rest)
			if q >= 0 {
				segEnd = p + q
			}
			if startsSource(rest[p:segEnd]) {
				end, next = p-1, rest[p:]
				break
			}
			if q < 0 {
				break
			}
			p = segEnd + 1
		}
		text := ""
		if end > start {
			text = descriptionText(rest[start:end])
		}
		out = append(out, Export{Software: software, Geometry: rest[:semi], Description: text})
		desc = next
	}
	return out, desc
}

// sourceSoftware is the software line that starts source, the scanner's
// own description in an export's chain: its first line, or, where the line
// break became two spaces (ImageScope 9.1.5's copy of an FS90 scan's), the
// text before the geometry.
func sourceSoftware(source string) string {
	if nl := strings.IndexByte(source, '\n'); nl >= 0 {
		return strings.TrimRight(source[:nl], "\r ")
	}
	for i := 1; i < len(source); i++ {
		if source[i-1] == ' ' && isGeometry(source[i:]) {
			return strings.TrimRight(source[:i], " ")
		}
	}
	return strings.TrimSpace(source)
}

// wsitoolsConversion splits the first line wsitools writes when it converts
// a slide of another format, or a crop of one, to SVS:
// "Aperio Image, wsitools/0.26.10 (from Roche VENTANA DP 200)". writer is
// "wsitools/0.26.10" and from the source's maker and model as wsitools read
// them, which are what wsireader reports for that source (Ventana-1.bif:
// Roche, VENTANA DP 200; CMU-2.svs: Aperio). ok is false for any other
// line, including a conversion without "(from", which wsitools writes when
// the source names no maker.
func wsitoolsConversion(line string) (writer, from string, ok bool) {
	rest, isWsitools := strings.CutPrefix(strings.TrimSpace(line), "Aperio Image, ")
	if !isWsitools || !strings.HasPrefix(rest, "wsitools/") || !strings.HasSuffix(rest, ")") {
		return "", "", false
	}
	i := strings.Index(rest, " (from ")
	if i < 0 {
		return "", "", false
	}
	from = strings.TrimSpace(rest[i+len(" (from ") : len(rest)-1])
	if from == "" {
		return "", "", false
	}
	return strings.TrimSpace(rest[:i]), from, true
}

// scannerOf is the scanner a software line names: the source in a wsitools
// conversion's "(from X)" (split by splitMaker), else the line's writer.
func scannerOf(line string) WriterVendor {
	if _, from, ok := wsitoolsConversion(line); ok {
		maker, model := splitMaker(from)
		return WriterVendor{Manufacturer: maker, Model: model}
	}
	return DetectWriter(line)
}

// propertyNamespace is the prefix of the "key = value" properties: the
// scanner's maker in lower case, without a version after "/" (wsitools
// writes "wsitools/0.48.0"), so the keys don't change with the writer's
// version; "svs" when the maker isn't recognized. Leica Biosystems' GT450
// writes Aperio's header, with the keys of Aperio Image Library files
// (AppMag, MPP, ScanScope ID), so its namespace is "aperio" (#182).
func propertyNamespace(maker string) string {
	if strings.EqualFold(maker, makerLeica) {
		return "aperio"
	}
	if i := strings.IndexByte(maker, '/'); i >= 0 {
		maker = maker[:i]
	}
	if ns := strings.ToLower(strings.TrimSpace(maker)); ns != "" {
		return ns
	}
	return "svs"
}

// startsSource reports whether seg, a ";" segment after an export's
// geometry, starts the source's description rather than continuing the
// export's own. The source starts with its software line, which ends in
// "\r\n" or a bare "\n" (older Aperio libraries, wsitools' copies). In
// ImageScope 9.1.5's copy of an Aperio FS90 scan's description the line
// break is two spaces ("Aperio Image Library vFS90 01  34680x32044 [..."),
// so a segment starting "Aperio Image" with a geometry after it also counts.
func startsSource(seg string) bool {
	if strings.ContainsAny(seg, "\r\n") {
		return true
	}
	if !strings.HasPrefix(seg, "Aperio Image") {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i-1] == ' ' && isGeometry(seg[i:]) {
			return true
		}
	}
	return false
}

// isGeometry reports whether s starts as ImageScope's geometry does: the
// source's level-0 size, then the region in brackets or, for the whole
// image, the tile size in parentheses ("46000x32914 [..." or
// "18000x15796 (256x256)...").
func isGeometry(s string) bool {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i == len(s) || s[i] != 'x' {
		return false
	}
	j := i + 1
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	return j > i+1 && j+1 < len(s) && s[j] == ' ' && (s[j+1] == '[' || s[j+1] == '(')
}

// descriptionText is ImageDescription text as UTF-8: taken as UTF-8 when its
// bytes are valid UTF-8, else as Windows-1252, which ImageScope writes on an
// English-language Windows (é is E9). The same rule as QPTIFF's descriptions.
func descriptionText(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	t, err := charmap.Windows1252.NewDecoder().String(s)
	if err != nil {
		return s // unreachable: every byte has a Windows-1252 decoding
	}
	return t
}

// parseAperioTimeZone reads an Aperio "Time Zone" field as an offset from UTC
// in seconds: "GMT", a sign, and hours and minutes as HH:MM or HHMM. Those are
// the two forms seen, "GMT-05:00" (Aperio Image Library v10.2.41, 239551.svs)
// and "GMT+0200" (GT450 DX v1.2.4). Anything else, or an offset past ±14:00,
// reads as no zone (ok false), and the wall clock is kept as UTC.
func parseAperioTimeZone(s string) (offset int, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(s), "GMT")
	if !found || rest == "" {
		return 0, false
	}
	sign := 1
	switch rest[0] {
	case '+':
	case '-':
		sign = -1
	default:
		return 0, false
	}
	rest = rest[1:]
	if len(rest) == 5 && rest[2] == ':' {
		rest = rest[:2] + rest[3:]
	}
	if len(rest) != 4 {
		return 0, false
	}
	for i := 0; i < 4; i++ {
		if rest[i] < '0' || rest[i] > '9' {
			return 0, false
		}
	}
	h := int(rest[0]-'0')*10 + int(rest[1]-'0')
	m := int(rest[2]-'0')*10 + int(rest[3]-'0')
	if m > 59 || h*60+m > 14*60 {
		return 0, false
	}
	return sign * (h*3600 + m*60), true
}

// parseAperioDateTime accepts the Aperio MM/DD/YY or MM/DD/YYYY + HH:MM:SS
// formats. Two-digit years are what real-world slides emit as of v11.2.1;
// four-digit years are supported for forward compatibility.
func parseAperioDateTime(date, tm string) (time.Time, error) {
	layouts := []string{
		"01/02/06 15:04:05",   // two-digit year (the observed real-world form)
		"01/02/2006 15:04:05", // four-digit year (forward-compatible)
	}
	input := date + " " + tm
	var lastErr error
	for _, layout := range layouts {
		t, err := time.Parse(layout, input)
		if err == nil {
			return t, nil
		}
		lastErr = err
	}
	return time.Time{}, lastErr
}

// isAperioKey returns true if s looks like a real Aperio header key (e.g.
// "AppMag", "ScanScope ID", "Focus Offset"). Real keys are
// alphanumeric-plus-space; the codec/geometry prelude line that splitKV
// occasionally captures as a junk "key" contains '[', '(', '/', ',',
// ';', or newlines — none of which appear in any real Aperio key.
func isAperioKey(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z':
		case c >= 'a' && c <= 'z':
		case c >= '0' && c <= '9':
		case c == ' ' || c == '_' || c == '-' || c == '.':
		default:
			return false
		}
	}
	return true
}

// splitKV parses "k1 = v1|k2 = v2|..." into a map. Whitespace around keys and
// values is trimmed. Tokens without '=' are ignored.
func splitKV(s string) map[string]string {
	out := make(map[string]string)
	for _, tok := range strings.Split(s, "|") {
		eq := strings.IndexByte(tok, '=')
		if eq < 0 {
			continue
		}
		k := strings.TrimSpace(tok[:eq])
		v := strings.TrimSpace(tok[eq+1:])
		if k != "" {
			out[k] = v
		}
	}
	return out
}
