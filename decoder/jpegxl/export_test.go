//go:build cgo && !nocgo && !nojxl

package jpegxl

// For the external tests (package jpegxl_test), which read the JPEG XL
// tiles of slides through the wsireader package; it imports this one, so
// they can't be in package jpegxl.
type (
	LibjxlFrame     = libjxlFrame
	LibjxlFrameList = libjxlFrameList
)

var (
	LibjxlFrames = libjxlFrames
	CheckHeaders = checkHeaders
	LibjxlICC    = libjxlICC
)

// LinkedVersion is the linked libjxl's JxlDecoderVersion.
func LinkedVersion() uint32 { return linkedVersion() }

// UnwalkedUse is what libjxl alone committed decoding a codestream, or
// rebuilding its JPEG, for TestJXLCommitOutsideBudget (runLibjxl).
type UnwalkedUse struct {
	CSide       uint64 // the most the C side committed (commitUse.cSide)
	Exact       bool   // commitUse.exact
	Limit, Peak uint64 // the decode budget, and the most its manager held
	OutLen      uint64 // the output's bytes
	Err         error
	MeasureErr  error // why it wasn't measured
}

// MeasureUnwalked runs libjxl on src without the walk and measures what
// the process committed.
func MeasureUnwalked(src []byte, jpeg bool) UnwalkedUse {
	w, h := sizeOrZero(src)
	r := runLibjxl(src, w, h, jpeg, true)
	return UnwalkedUse{
		CSide: r.use.cSide(), Exact: r.use.exact,
		Limit: r.st.limit, Peak: r.st.peak, OutLen: r.outLen,
		Err: r.err, MeasureErr: r.measureErr,
	}
}
