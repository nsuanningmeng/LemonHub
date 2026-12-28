package dto

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInputAudioAcceptsBareFormatAndFullMIME(t *testing.T) {
	for _, format := range []string{"wav", "audio/wav", " AUDIO/WAV "} {
		part := MediaContent{Type: ContentTypeInputAudio, InputAudio: &MessageInputAudio{Format: format, Data: "aGk="}}
		source, ok := part.ToFileSource().(*types.Base64Source)
		require.True(t, ok)
		assert.Equal(t, "audio/wav", source.MimeType)
	}
}
