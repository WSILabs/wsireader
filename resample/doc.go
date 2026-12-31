// Package resample provides pure-Go pixel resamplers operating on
// decoder.Image of 8-bit samples, 1, 3 or 4 per pixel (Gray8, RGB8,
// RGBA8), or 16-bit samples, 1 or 3 per pixel (Gray16, RGB16), computed
// wide and clamped to 65,535. Used by Plane.ScaledStrips and exposed as
// standalone primitives for ad-hoc callers.
//
// Kernels: Nearest (cheap, ugly for downsampling), Bilinear, Lanczos
// (sharpest, with some overshoot at edges), Box (the exact area average:
// each output pixel is the mean of the source area it covers, a pixel on
// its border weighted by the part of it inside, #200; no overshoot).
//
// ImageInto resamples a whole image. An output made in pieces, such as
// strips, maps each axis once with an Axis and resamples each piece with
// PartInto, giving it the source pixels Axis.Needs names: the pieces then
// join into exactly the image one call makes. An Axis can also start and
// end inside source pixels (its Offset and Scale), as a region does on a
// reduced pyramid level.
//
// Future Go-assembly acceleration is possible but out of scope for
// v0.22; the public API stays stable.
package resample
