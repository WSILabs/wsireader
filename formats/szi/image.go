package szi

// image.go previously defined the *image type implementing wsireader.Image.
// In v0.24, wsireader.Image became a value-type struct (now renamed Pyramid);
// the szi Tiler stores t.sziImage (wsireader.Pyramid) directly. This file is
// intentionally empty — retained to avoid stale-file merge conflicts.
