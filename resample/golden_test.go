package resample

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

// testKernel is one resampler under test: the four public kernels through
// ImageInto, plus the naive Lanczos reference (lanczosNaiveRef).
type testKernel struct {
	name string
	run  func(src, dst *decoder.Image) error
}

var testKernels = []testKernel{
	{"Nearest", func(s, d *decoder.Image) error { return ImageInto(s, d, Nearest) }},
	{"Bilinear", func(s, d *decoder.Image) error { return ImageInto(s, d, Bilinear) }},
	{"Lanczos", func(s, d *decoder.Image) error { return ImageInto(s, d, Lanczos) }},
	{"Box", func(s, d *decoder.Image) error { return ImageInto(s, d, Box) }},
	{"LanczosNaive", lanczosNaiveRef},
}

// resampleCase is one geometry: source and output sizes, and extra bytes
// at the end of every row of both images (so Stride is honored).
type resampleCase struct {
	name           string
	sw, sh, dw, dh int
	pad            int
}

// resampleCases covers down and up, integer and fractional ratios, odd
// sizes, padded strides and the 1-pixel extremes.
var resampleCases = []resampleCase{
	{"down2x", 64, 48, 32, 24, 0},
	{"down4x", 64, 48, 16, 12, 0},
	{"down_frac_odd", 37, 29, 23, 17, 0},
	{"down_frac_padded", 37, 29, 23, 17, 5},
	{"up2x_odd", 37, 29, 74, 58, 0},
	{"up_frac_padded", 37, 29, 50, 41, 3},
	{"mixed", 37, 29, 20, 40, 0},
	{"identity", 37, 29, 37, 29, 0},
	{"to1x1", 37, 29, 1, 1, 0},
	{"from1x1", 1, 1, 5, 3, 0},
}

// newPadded returns a zeroed w×h image of format f whose rows are pad bytes
// longer than the pixels need.
func newPadded(w, h int, f decoder.PixelFormat, pad int) *decoder.Image {
	stride := w*f.BytesPerPixel() + pad
	return &decoder.Image{Width: w, Height: h, Stride: stride, Format: f, Pix: make([]byte, stride*h)}
}

// randImage returns a w×h image of format f, padding included, filled with
// deterministic pseudo-random bytes (xorshift64 from seed).
func randImage(w, h int, f decoder.PixelFormat, pad int, seed uint64) *decoder.Image {
	img := newPadded(w, h, f, pad)
	x := seed | 1
	for i := range img.Pix {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		img.Pix[i] = byte(x >> 32)
	}
	return img
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// TestResampleGolden pins every kernel's RGB8 and RGBA8 output to the hashes
// recorded before Gray8 support was added (#42 step 1), so that change (and
// any later one) leaves RGB and RGBA output byte-identical.
//
// The floating-point kernels (all but Nearest) are pinned only where the
// hashes were recorded (pinFloatGolden): elsewhere fused multiply-adds may
// round differently, as they did on the macOS arm64 runner. The Gray8
// equivalence tests compare outputs on one machine, so they run everywhere.
func TestResampleGolden(t *testing.T) {
	for _, k := range testKernels {
		if k.name != "Nearest" && !pinFloatGolden {
			t.Logf("%s: hashes recorded on amd64 (GOAMD64=v1) only; not compared here", k.name)
			continue
		}
		for _, f := range []decoder.PixelFormat{decoder.RGB8, decoder.RGBA8} {
			for i, c := range resampleCases {
				key := k.name + "/" + f.String() + "/" + c.name
				src := randImage(c.sw, c.sh, f, c.pad, uint64(1000+i))
				dst := newPadded(c.dw, c.dh, f, c.pad)
				if err := k.run(src, dst); err != nil {
					t.Fatalf("%s: %v", key, err)
				}
				got := sha(dst.Pix)
				want, ok := resampleGolden[key]
				if !ok {
					t.Errorf("no golden hash: %q: %q,", key, got)
					continue
				}
				if got != want {
					t.Errorf("%s: sha256 %s, want %s", key, got, want)
				}
			}
		}
	}
}

// resampleGolden holds the SHA-256 of dst.Pix for every kernel, format and
// case of TestResampleGolden, recorded on the code before Gray8 support.
// The six Bilinear cases with an upscaled axis (up2x_odd, up_frac_padded,
// mixed) were re-recorded when bilinear stopped extrapolating past the
// first row and column (#77), and the eight Box cases at ratios that
// aren't whole numbers (down_frac_odd, down_frac_padded, up_frac_padded,
// mixed) when Box became the exact area average (#200), and the six
// Lanczos cases with an enlarged axis (up2x_odd, up_frac_padded, mixed)
// and their naive-reference twins when enlarging stopped narrowing the
// kernel (#212); every other hash is unchanged.
var resampleGolden = map[string]string{
	"Nearest/RGB8/down2x":                 "1bf871e3f670284f456f30df4a28e1f10fde28f2ba3badb3bc4c460479c72e82",
	"Nearest/RGB8/down4x":                 "7a71ab97fe7ef0b20cfd2ac0058fc2817be6ba59389b630629a40e40ff1374c9",
	"Nearest/RGB8/down_frac_odd":          "9a97262385f0159601e989eececcf138f98dbbafc837b3711b4fb47cf0bdafc4",
	"Nearest/RGB8/down_frac_padded":       "d2e1073a48d140ad9ffa3da0b57c65a94faf0173b0c2933e8142d212a3fe1382",
	"Nearest/RGB8/up2x_odd":               "5a20da8c3759a222861234fecebef7d06f65728156c759abeacd32669a8085e0",
	"Nearest/RGB8/up_frac_padded":         "91715abf292bbbfcc5de6ded337f627ce18514ff975555119827d7585e1c44d1",
	"Nearest/RGB8/mixed":                  "c5051ff6ed26b01a4066cdbd6fa903a44aee501e861ab64b5ebfc50ca3527146",
	"Nearest/RGB8/identity":               "fe527ad0c36d409bb6c066ade015dabdaec13f70560f92b7158c3c0296d26c14",
	"Nearest/RGB8/to1x1":                  "4f05678dba164ea8dcf2f4337cb361b89bf039bc0fdad07309a242cd5f20dc9e",
	"Nearest/RGB8/from1x1":                "de46737fe8cdce01e0c770fa44bb5ff8578fe083f58ebb6239eec6b0acc8d238",
	"Nearest/RGBA8/down2x":                "de8f3f7beba13f0137407afd917e1e3fd4f3512cedd0af5008003435b9ae78e3",
	"Nearest/RGBA8/down4x":                "9ac354fe51641716e62ab86deadf5c73d004a3d3b0526f4233b5c8e33450207e",
	"Nearest/RGBA8/down_frac_odd":         "5994be8f891d221786a3fb44209d9922127a0aa5e028f48afd0f804d0bc653ad",
	"Nearest/RGBA8/down_frac_padded":      "413e29079f185a8a79c7689c99b4344db00ff3ac6550b57a0f9a023482c6355a",
	"Nearest/RGBA8/up2x_odd":              "63e9f456fbb888d1283075acad261e2f92c10c6a428b5a44369f47debb5f875e",
	"Nearest/RGBA8/up_frac_padded":        "b1df6facb1ee3f9bca4384e40926cfec50eecbdb50a12498f4cbdd892b247cec",
	"Nearest/RGBA8/mixed":                 "92f188a09625c957502b8ae28ce27c77b04aa5f59aec8a1649f79f21c19ab228",
	"Nearest/RGBA8/identity":              "d6007ad4d2f7f21298ced49c5ba06a3541f9118e8c786911976571eac86c69a5",
	"Nearest/RGBA8/to1x1":                 "3f9baaa2abfc66f7f6fa6cf72825387a12736a82af9073603c17c292025c7a95",
	"Nearest/RGBA8/from1x1":               "7c11b30275e187d67084fca3d513d108451a488a5205930f144b8c08b09d6eb0",
	"Bilinear/RGB8/down2x":                "53009bae5f5b03051dba1bfc7d45fce8015bc588bdafab902c95a55d0386f74a",
	"Bilinear/RGB8/down4x":                "5d657d9bc2a1c6b7a2dc5e6d29daf1b27f3bf1a797b71110227d78dc09d664e8",
	"Bilinear/RGB8/down_frac_odd":         "6a910b13e47ff9c73b751953c88eadf9df3e007a688b97d7b45e706e45830a94",
	"Bilinear/RGB8/down_frac_padded":      "9d4ac31cf771d44cefce41a0231044515deac1ce8bf6aa4342cdccd314ed510b",
	"Bilinear/RGB8/up2x_odd":              "3484e0bbf4eb07a50a346c882a8d9e7e0b49f27c08aefafa9190e8dd4380182b",
	"Bilinear/RGB8/up_frac_padded":        "39d38691bb60e5067204c7c39e4ee96aabc3ef0c56c7ded37818a742dbf1dd6b",
	"Bilinear/RGB8/mixed":                 "6355e62149248061bd1a848eba7bc2331c8bf257ecc670fabff2d83ba44e6339",
	"Bilinear/RGB8/identity":              "fe527ad0c36d409bb6c066ade015dabdaec13f70560f92b7158c3c0296d26c14",
	"Bilinear/RGB8/to1x1":                 "3fa8e46ba9ae8cb16f3159b8c8eeac1aa26da36160d9e6ace3d2c95d0b0a5e46",
	"Bilinear/RGB8/from1x1":               "de46737fe8cdce01e0c770fa44bb5ff8578fe083f58ebb6239eec6b0acc8d238",
	"Bilinear/RGBA8/down2x":               "ec002fd2e703201c6556438d42049007ce236f1ae114083a46eacda7f71e1f73",
	"Bilinear/RGBA8/down4x":               "2f5fcb60e971ed2ea6348ea125c95ba3112b15daa04be35c1861fa3f0544d675",
	"Bilinear/RGBA8/down_frac_odd":        "724eb5cbca550922a87cca88c3af8c79140ec2f0e54db1eb98569c5b2ec3511a",
	"Bilinear/RGBA8/down_frac_padded":     "70d6eff2a0321fc56d651405a209966e24cf43aa9cac6bc93254c2559f41b7b3",
	"Bilinear/RGBA8/up2x_odd":             "e4830b9b0e38b4ae207e619a2d07dbb10a74cd4ef97d0c7f0da50d7b44f5cd81",
	"Bilinear/RGBA8/up_frac_padded":       "10443eefebe31602ee1ff55e5683abd26282722a9da494e0add2cf0dcdd17c06",
	"Bilinear/RGBA8/mixed":                "f40b2a7e853a7d3b3d1b98133a4c1e74ff81631b4de4147fc77413fa7ae2dd30",
	"Bilinear/RGBA8/identity":             "d6007ad4d2f7f21298ced49c5ba06a3541f9118e8c786911976571eac86c69a5",
	"Bilinear/RGBA8/to1x1":                "c40cdb52bece6619c70946df831c569472ceb84481e0e80802fbc24eb0bf9015",
	"Bilinear/RGBA8/from1x1":              "7c11b30275e187d67084fca3d513d108451a488a5205930f144b8c08b09d6eb0",
	"Lanczos/RGB8/down2x":                 "49ca96744dd2fdf9c93ca4e4c259c755b609d9b4f70af2505bf03a5f4b596915",
	"Lanczos/RGB8/down4x":                 "dfb389a4224f6e38bd3d00f48756636d56d913b6ef114a1c2be3f1f7d65bda87",
	"Lanczos/RGB8/down_frac_odd":          "2d32e26df4844000eba5b34d70229dcd7742deb902269b2837a9cd27440df314",
	"Lanczos/RGB8/down_frac_padded":       "dab394cabf41ce3c4afa738ac0ea353d9ff9488438e96d9d6f4d6e00fe736e02",
	"Lanczos/RGB8/up2x_odd":               "ba9082a0cdff65b0d2f28845f8f3439e90b6f949484e89e54d6707df7e723576",
	"Lanczos/RGB8/up_frac_padded":         "e4c675a6db0b35df6848eaa10c8a0e7fbd16b8f3f54eff0c916dc43743a283c0",
	"Lanczos/RGB8/mixed":                  "7f03368538547e440f60678dae4c5ef8460af1b00133a09840ef8b4293c319f8",
	"Lanczos/RGB8/identity":               "fe527ad0c36d409bb6c066ade015dabdaec13f70560f92b7158c3c0296d26c14",
	"Lanczos/RGB8/to1x1":                  "cd97cc1798a41f1a5b57f92771f63d345a35ec89d6c354d48a4fb1ea6ba78aa3",
	"Lanczos/RGB8/from1x1":                "de46737fe8cdce01e0c770fa44bb5ff8578fe083f58ebb6239eec6b0acc8d238",
	"Lanczos/RGBA8/down2x":                "dfe71f7d2f866130084067ce705042d57d1f409ccdd282adcef0b519173fc1bf",
	"Lanczos/RGBA8/down4x":                "158456679d0cf58aa9b329d34c4384c2ea7a92b5d91bc46b1216c92f680ff92e",
	"Lanczos/RGBA8/down_frac_odd":         "f27e0e74ec114712520fc12ac77bb5625e3af9a4563c6cb1b0115294a1152d8b",
	"Lanczos/RGBA8/down_frac_padded":      "a6b23d9f2097cafbc8d9fd96b9671cd2110261fce3d15fdfbebbe0f1022b2606",
	"Lanczos/RGBA8/up2x_odd":              "3daa56e3793cbd6fbbc7d6fca577c71868c2e1aef19627d8386d7ead39d985b0",
	"Lanczos/RGBA8/up_frac_padded":        "0c62eabcaaf92108e41dbb297831da592560ec07700e98e37abe499f257e75d0",
	"Lanczos/RGBA8/mixed":                 "aeafa4ff1af00c9a6ba5e4a2228b61f939a4fe0c4f9651a5e4016dbc629f7445",
	"Lanczos/RGBA8/identity":              "d6007ad4d2f7f21298ced49c5ba06a3541f9118e8c786911976571eac86c69a5",
	"Lanczos/RGBA8/to1x1":                 "db66989eeaf14f2a6124679bdf4bfebc78a4cf27d3ee8eef90553875bce9be53",
	"Lanczos/RGBA8/from1x1":               "7c11b30275e187d67084fca3d513d108451a488a5205930f144b8c08b09d6eb0",
	"Box/RGB8/down2x":                     "53009bae5f5b03051dba1bfc7d45fce8015bc588bdafab902c95a55d0386f74a",
	"Box/RGB8/down4x":                     "0eb868c1e0e9c6d8a654896cc8e41e882e9d9a6691672e970919b38824f86d27",
	"Box/RGB8/down_frac_odd":              "3c1cbe9f878d205da37c0924b157e169fc4a60e6ec0ba732c05e5f7e076f6844",
	"Box/RGB8/down_frac_padded":           "464ba02b6e5d46e029fcf2adcdd45d31fed8a7999f4fe05d69e459783b242e66",
	"Box/RGB8/up2x_odd":                   "5a20da8c3759a222861234fecebef7d06f65728156c759abeacd32669a8085e0",
	"Box/RGB8/up_frac_padded":             "857071810f84f604be31fa2e56c51ef2b547c016821639888c3a6c8533858d63",
	"Box/RGB8/mixed":                      "c9fb7262865ffe0b85390ff6c7ce182ca118821d1730594e4e1d9c3f7979eb57",
	"Box/RGB8/identity":                   "fe527ad0c36d409bb6c066ade015dabdaec13f70560f92b7158c3c0296d26c14",
	"Box/RGB8/to1x1":                      "b03256ba20cace04f110a6341390d8283789a96c79598ea85ca6f275bd0601cb",
	"Box/RGB8/from1x1":                    "de46737fe8cdce01e0c770fa44bb5ff8578fe083f58ebb6239eec6b0acc8d238",
	"Box/RGBA8/down2x":                    "ec002fd2e703201c6556438d42049007ce236f1ae114083a46eacda7f71e1f73",
	"Box/RGBA8/down4x":                    "6d8f0cebd5528aba1f16d8a13cf2eabdd6fb7227d86eb803c23131bb23af96f0",
	"Box/RGBA8/down_frac_odd":             "41aeadc6f3a96283cfdf0410088a4c456a36faca6007d654d1189f8be3917467",
	"Box/RGBA8/down_frac_padded":          "423ec4ad6345be2e7295738f9ab94c0ff5bd07f672b279ff8accb557b97c077f",
	"Box/RGBA8/up2x_odd":                  "63e9f456fbb888d1283075acad261e2f92c10c6a428b5a44369f47debb5f875e",
	"Box/RGBA8/up_frac_padded":            "1b54f97d6e8608f94639ab84a5fcb786036406f08faf5bb75962e2429ba5ddb9",
	"Box/RGBA8/mixed":                     "8dc2231e118cbd9ecc22f98e711012d506b8081d722228898b8e3044b9cf7295",
	"Box/RGBA8/identity":                  "d6007ad4d2f7f21298ced49c5ba06a3541f9118e8c786911976571eac86c69a5",
	"Box/RGBA8/to1x1":                     "db66989eeaf14f2a6124679bdf4bfebc78a4cf27d3ee8eef90553875bce9be53",
	"Box/RGBA8/from1x1":                   "7c11b30275e187d67084fca3d513d108451a488a5205930f144b8c08b09d6eb0",
	"LanczosNaive/RGB8/down2x":            "49ca96744dd2fdf9c93ca4e4c259c755b609d9b4f70af2505bf03a5f4b596915",
	"LanczosNaive/RGB8/down4x":            "dfb389a4224f6e38bd3d00f48756636d56d913b6ef114a1c2be3f1f7d65bda87",
	"LanczosNaive/RGB8/down_frac_odd":     "2d32e26df4844000eba5b34d70229dcd7742deb902269b2837a9cd27440df314",
	"LanczosNaive/RGB8/down_frac_padded":  "dab394cabf41ce3c4afa738ac0ea353d9ff9488438e96d9d6f4d6e00fe736e02",
	"LanczosNaive/RGB8/up2x_odd":          "ba9082a0cdff65b0d2f28845f8f3439e90b6f949484e89e54d6707df7e723576",
	"LanczosNaive/RGB8/up_frac_padded":    "e4c675a6db0b35df6848eaa10c8a0e7fbd16b8f3f54eff0c916dc43743a283c0",
	"LanczosNaive/RGB8/mixed":             "7f03368538547e440f60678dae4c5ef8460af1b00133a09840ef8b4293c319f8",
	"LanczosNaive/RGB8/identity":          "fe527ad0c36d409bb6c066ade015dabdaec13f70560f92b7158c3c0296d26c14",
	"LanczosNaive/RGB8/to1x1":             "cd97cc1798a41f1a5b57f92771f63d345a35ec89d6c354d48a4fb1ea6ba78aa3",
	"LanczosNaive/RGB8/from1x1":           "de46737fe8cdce01e0c770fa44bb5ff8578fe083f58ebb6239eec6b0acc8d238",
	"LanczosNaive/RGBA8/down2x":           "dfe71f7d2f866130084067ce705042d57d1f409ccdd282adcef0b519173fc1bf",
	"LanczosNaive/RGBA8/down4x":           "158456679d0cf58aa9b329d34c4384c2ea7a92b5d91bc46b1216c92f680ff92e",
	"LanczosNaive/RGBA8/down_frac_odd":    "f27e0e74ec114712520fc12ac77bb5625e3af9a4563c6cb1b0115294a1152d8b",
	"LanczosNaive/RGBA8/down_frac_padded": "a6b23d9f2097cafbc8d9fd96b9671cd2110261fce3d15fdfbebbe0f1022b2606",
	"LanczosNaive/RGBA8/up2x_odd":         "3daa56e3793cbd6fbbc7d6fca577c71868c2e1aef19627d8386d7ead39d985b0",
	"LanczosNaive/RGBA8/up_frac_padded":   "0c62eabcaaf92108e41dbb297831da592560ec07700e98e37abe499f257e75d0",
	"LanczosNaive/RGBA8/mixed":            "aeafa4ff1af00c9a6ba5e4a2228b61f939a4fe0c4f9651a5e4016dbc629f7445",
	"LanczosNaive/RGBA8/identity":         "d6007ad4d2f7f21298ced49c5ba06a3541f9118e8c786911976571eac86c69a5",
	"LanczosNaive/RGBA8/to1x1":            "db66989eeaf14f2a6124679bdf4bfebc78a4cf27d3ee8eef90553875bce9be53",
	"LanczosNaive/RGBA8/from1x1":          "7c11b30275e187d67084fca3d513d108451a488a5205930f144b8c08b09d6eb0",
}
