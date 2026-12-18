package wsireader

// Rotation is an advisory display turn: Degrees clockwise, 0, 90, 180 or
// 270, and where the value comes from (#37). wsireader never applies it.
// Pixels, level sizes, tile grids, MPP, coordinates and associated images
// stay exactly as stored; a viewer decides whether to turn its view.
type Rotation struct {
	Degrees int
	Source  RotationSource
}

// RotationSource says where a Rotation comes from.
type RotationSource int

const (
	// RotationSourceNone is the zero value: nothing is known (the format
	// says nothing about orientation, or there's no label), and Degrees is
	// 0.
	RotationSourceNone RotationSource = 0
	// RotationSourceFile: read from the file (MIRAX
	// VIMSLIDE_SLIDE_ROTATION): what the file records.
	RotationSourceFile RotationSource = 1
	// RotationSourceConvention: the format's usual layout, not recorded in
	// the file. A convention can be wrong for a given slide.
	RotationSourceConvention RotationSource = 2
)

// String returns "none", "file" or "convention".
func (s RotationSource) String() string {
	switch s {
	case RotationSourceFile:
		return "file"
	case RotationSourceConvention:
		return "convention"
	default:
		return "none"
	}
}
