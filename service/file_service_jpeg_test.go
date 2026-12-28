package service

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestImageConfigUnequalChromaSampling(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 37, 19)), nil))
	data := buf.Bytes()
	frame := bytes.Index(data, []byte{0xff, 0xc0})
	require.GreaterOrEqual(t, frame, 0)
	data[frame+17] = 0x22 // Cr 2x2, Cb 1x1
	cfg, format, err := decodeImageConfig(data)
	require.NoError(t, err)
	assert.Equal(t, "jpeg", format)
	assert.Equal(t, 37, cfg.Width)
	assert.Equal(t, 19, cfg.Height)
	_, _, err = decodeImageConfig(data[:frame+18])
	require.Error(t, err)
	data[frame+17] = 0
	_, _, err = decodeImageConfig(data)
	require.Error(t, err, "malformed sampling must still be rejected")
}
