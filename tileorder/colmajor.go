package tileorder

// ColumnMajor stores tiles column by column: (0,0), (0,1), ..., (0,H-1),
// (1,0), ..., (W-1,H-1). Measured on Aperio SVS level 0 (CMU-1, CMU-2,
// JP2K-33003-1) and on 3DHISTECH MIRAX quick saves (wsireader#66).
var ColumnMajor OrderStrategy = columnMajor{}

type columnMajor struct{}

func (columnMajor) Name() string { return "column-major" }

func (columnMajor) Index(x, y, _, tilesY uint32) uint32 {
	return x*tilesY + y
}

func (columnMajor) IndexToXY(idx, _, tilesY uint32) (x, y uint32) {
	return idx / tilesY, idx % tilesY
}

func (c columnMajor) key(x, y, tilesX, tilesY uint32) uint64 {
	return uint64(c.Index(x, y, tilesX, tilesY))
}

func init() { register(ColumnMajor) }
