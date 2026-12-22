package service

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaFileVariantsNormalizeBeforeForwarding(t *testing.T) {
	for _, encoded := range []string{"+/8=", "+/8", "-_8=", "-_8", " -_\n8 "} {
		raw := "data:application/octet-stream;base64," + encoded
		data, mime, err := GetBase64Data(nil, types.NewBase64FileSource(raw, ""))
		require.NoError(t, err)
		assert.Equal(t, "application/octet-stream", mime)
		assert.Equal(t, "+/8=", data)
		mime, data, err = DecodeBase64FileData(raw)
		require.NoError(t, err)
		assert.Equal(t, "application/octet-stream", mime)
		assert.Equal(t, "+/8=", data)
	}
	for _, encoded := range []string{"", "+_8=", "-/8", "A", "invalid!"} {
		_, _, err := GetBase64Data(nil, types.NewBase64FileSource(encoded, "image/png"))
		require.ErrorIs(t, err, ErrInvalidMediaInput)
	}
	_, _, err := GetImageConfig(nil, types.NewBase64FileSource("bm90LWEtcG5n", "image/png"))
	require.ErrorIs(t, err, ErrInvalidMediaInput)
}
