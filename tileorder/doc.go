// Package tileorder defines OrderStrategy: a mapping from tile grid
// coordinates (x, y) within one pyramid level to a linear index, the order
// in which a writer stores the level's tiles.
//
// It is shared by wsireader, which reports the order a file's tiles are
// stored in (wsireader.Level.TileOrder), and by wsitools, which writes
// tiles in a chosen order. Strategies cover one level; the order of levels
// in a file is the format's business.
//
// Strategies: RowMajor (the usual default), ColumnMajor (Aperio level 0
// and MIRAX quick saves store this), HilbertCurve (better 2-D locality for
// range reads) and Morton (Z-order).
//
// On grids whose sides are not powers of two, HilbertCurve and Morton
// order tiles by their index on the enclosing power-of-two curve: tile A
// comes before tile B when A's curve index is smaller. This is the
// definition wsitools writes; other writers' Hilbert variants (such as the
// generalized "gilbert" curve) are different orders.
//
// Moved from wsitools internal/tiff/tileorder (wsireader#66).
package tileorder
