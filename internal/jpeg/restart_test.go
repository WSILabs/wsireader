package jpeg

import "testing"

func TestStripRestartInterval(t *testing.T) {
	for _, c := range []struct {
		name       string
		w, h       uint16
		mcuW, mcuH int
		multi      bool
		want       int
		wantErr    bool
	}{
		// CMU-1-Small-Region's thumbnail: 574 px wide, 16-row strips, 4:4:4.
		// floor(574*16/64) = 143 undercounts; the encoder wrote 72*2 = 144.
		{"partial MCU column rounds up", 574, 16, 8, 8, true, 144, false},
		{"590 crop thumbnail, 4:4:4", 758, 16, 8, 8, true, 95 * 2, false},
		{"exact multiple", 1024, 16, 16, 16, true, 64, false},
		{"4:2:0 partial both ways, single strip", 100, 20, 16, 16, false, 7 * 2, false},
		{"strip height not whole MCU rows", 574, 12, 8, 8, true, 0, true},
		{"single strip may be any height", 574, 12, 8, 8, false, 72 * 2, false},
		{"bad MCU", 8, 8, 0, 8, false, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := StripRestartInterval(&SOF{Width: c.w, Height: c.h}, c.mcuW, c.mcuH, c.multi)
			if (err != nil) != c.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, c.wantErr)
			}
			if err == nil && got != c.want {
				t.Errorf("got %d, want %d", got, c.want)
			}
		})
	}
	if _, err := StripRestartInterval(nil, 8, 8, false); err == nil {
		t.Error("nil SOF accepted")
	}
}
