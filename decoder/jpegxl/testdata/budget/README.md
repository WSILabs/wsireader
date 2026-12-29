# JPEG XL memory-budget test files (#158)

Written with libjxl 0.12.0's encoder by `mkvectors.go`; from the repository root:

```sh
go run ./decoder/jpegxl/testdata/budget/mkvectors.go decoder/jpegxl/testdata/budget
```

Every file is Level 10 with constant samples, so the files are tiny whatever
they declare. All but one are lossless. Peak is what libjxl 0.12 allocated to
decode it before the budget.

| File | Bytes | Header | Also declares | Peak | Expected |
|---|---|---|---|---|---|
| `ec4.jxl` | 97 | 64×40 | 4 extra channels | 0.7 MiB | decodes (Level 5 allows 4) |
| `ec5.jxl` | 101 | 64×40 | 5 extra channels | 0.8 MiB | refused: more than Level 5's 4 |
| `rotate90-64x40.jxl` | 79 | 64×40 | orientation 6 (rotate 90°) | 0.4 MiB | decodes as 40×64 |
| `gray-lossy-64x40.jxl` | 169 | 64×40 | gray, lossy modular (XYB) | 0.4 MiB | decodes; the budget counts 3 color channels |
| `layer4096.jxl` | 7,120 | 8×8 | its one frame is a 4096×4096 layer | 199 MiB | refused: over budget |
| `layer2048-ec4.jxl` | 4,788 | 8×8 | a 2048×2048 layer, 4 extra channels | 115 MiB | refused: over budget |

`Decode` refuses `layer4096.jxl` and `layer2048-ec4.jxl` before libjxl runs,
since each frame is more than 4 times the 8×8 image's area (#161);
`TestBudgetRefusesLargeLayer` checks the budget's refusal with libjxl alone.
