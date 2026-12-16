//go:build amd64 && !amd64.v3

package resample

// pinFloatGolden: the golden hashes were recorded on amd64 at the default
// GOAMD64=v1, where Go doesn't fuse x*y+z into an FMA instruction.
const pinFloatGolden = true
