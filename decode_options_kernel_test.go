package wsireader

import (
	"testing"

	"github.com/wsilabs/wsireader/decoder"
	"github.com/wsilabs/wsireader/resample"
)

func TestDecodeConfigKernelDefault(t *testing.T) {
	c := newDecodeConfig(nil, decoder.RGB8)
	if c.kernel != resample.Lanczos {
		t.Errorf("default kernel: got %v, want Lanczos", c.kernel)
	}
}

func TestWithResampleKernel(t *testing.T) {
	c := newDecodeConfig([]DecodeOption{WithResampleKernel(resample.Box)}, decoder.RGB8)
	if c.kernel != resample.Box {
		t.Errorf("WithResampleKernel(Box): got %v", c.kernel)
	}
}
