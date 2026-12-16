package wsireader

import (
	"testing"

	"github.com/wsilabs/wsireader/decoder"
)

func TestDecodeConfigDefaults(t *testing.T) {
	c := newDecodeConfig(nil, decoder.RGB8)
	if c.format != decoder.RGB8 {
		t.Errorf("default format: got %v, want RGB8", c.format)
	}
	if c.scale != 1 {
		t.Errorf("default scale: got %d, want 1", c.scale)
	}
}

func TestWithFormat(t *testing.T) {
	c := newDecodeConfig([]DecodeOption{WithFormat(decoder.RGBA8)}, decoder.RGB8)
	if c.format != decoder.RGBA8 {
		t.Errorf("WithFormat(RGBA): got %v", c.format)
	}
}

func TestWithScale(t *testing.T) {
	c := newDecodeConfig([]DecodeOption{WithScale(4)}, decoder.RGB8)
	if c.scale != 4 {
		t.Errorf("WithScale(4): got %d", c.scale)
	}
}

func TestMultipleOptions(t *testing.T) {
	c := newDecodeConfig([]DecodeOption{
		WithFormat(decoder.RGBA8),
		WithScale(2),
	}, decoder.RGB8)
	if c.format != decoder.RGBA8 || c.scale != 2 {
		t.Errorf("multi-option: got format=%v scale=%d", c.format, c.scale)
	}
}
