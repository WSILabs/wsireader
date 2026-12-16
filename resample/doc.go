// Package resample provides pure-Go pixel resamplers operating on
// decoder.Image of 8-bit samples, 1, 3 or 4 per pixel (Gray8, RGB8,
// RGBA8), or 16-bit samples, 1 or 3 per pixel (Gray16, RGB16), computed
// wide and clamped to 65,535. Used by Plane.ScaledStrips and exposed as
// standalone primitives for ad-hoc callers.
//
// Kernels: Nearest (cheap, ugly for downsampling), Bilinear, Lanczos
// (best for arbitrary ratios), Box (area-averaging, best for integer
// downsampling).
//
// Future Go-assembly acceleration is possible but out of scope for
// v0.22; the public API stays stable.
package resample
