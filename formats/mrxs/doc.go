// Package mrxs reads 3DHISTECH MIRAX (.mrxs) slides (#6).
//
// A slide is a small X.mrxs file (a JPEG preview, not a container) and a
// sibling folder X/ holding Slidedat.ini, an index file and data files. The
// index locates every stored image; camera positions place them. See
// docs/formats/mrxs.md for the measured format notes and
// docs/superpowers/plans/2026-12-11-mrxs-reader-plan.md for the plan.
//
// Clean-room: written from OpenSlide's public format description and
// measurements of real files, with OpenSlide's output as a black-box oracle.
// No OpenSlide code was read.
package mrxs
