package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestChannelToolCompatibilityDefaultAndExplicitOptOut(t *testing.T) {
	for _, tc := range []struct {
		name        string
		channelType int
		raw         *string
		want        bool
	}{
		{"new Gemini", constant.ChannelTypeGemini, nil, true},
		{"empty Gemini", constant.ChannelTypeGemini, common.GetPointer(""), true},
		{"legacy Gemini", constant.ChannelTypeGemini, common.GetPointer(`{"force_format":true}`), true},
		{"disabled Gemini", constant.ChannelTypeGemini, common.GetPointer(`{"tool_call_compatibility_enabled":false}`), false},
		{"Vertex AI", constant.ChannelTypeVertexAi, nil, false},
		{"OpenAI", constant.ChannelTypeOpenAI, common.GetPointer(`{}`), false},
		{"enabled OpenAI", constant.ChannelTypeOpenAI, common.GetPointer(`{"tool_call_compatibility_enabled":true}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			channel := Channel{Type: tc.channelType, Setting: tc.raw}
			settings := channel.GetSetting()
			assert.Equal(t, tc.want, settings.ToolCallCompatibilityEnabled)
			assert.Same(t, tc.raw, channel.Setting)
			settings.SystemPrompt = "edited"
			channel.SetSetting(settings)
			assert.Equal(t, tc.want, channel.GetSetting().ToolCallCompatibilityEnabled)
		})
	}
}

func TestChannelValidateSettingsRejectsInvalidHTTPTransport(t *testing.T) {
	tests := []struct {
		name    string
		setting dto.ChannelSettings
		wantErr string
	}{
		{
			name:    "auto with shards is valid",
			setting: dto.ChannelSettings{HTTPProtocol: "auto", HTTP2ConnectionShards: 4},
		},
		{
			name:    "http1 with shards greater than one rejected",
			setting: dto.ChannelSettings{HTTPProtocol: "http1", HTTP2ConnectionShards: 2},
			wantErr: "http2_connection_shards",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{}
			channel.SetSetting(tt.setting)
			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestAdvancedCustomChannelRequiresModelListRouteOnlyWhenUpdateChecksEnabled(t *testing.T) {
	inferenceRoute := dto.AdvancedCustomRoute{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}

	tests := []struct {
		name          string
		checksEnabled bool
		routes        []dto.AdvancedCustomRoute
		wantErr       string
	}{
		{
			name:   "legacy channel without discovery route remains valid",
			routes: []dto.AdvancedCustomRoute{inferenceRoute},
		},
		{
			name:          "enabled checks require discovery route",
			checksEnabled: true,
			routes:        []dto.AdvancedCustomRoute{inferenceRoute},
			wantErr:       dto.AdvancedCustomModelListPath,
		},
		{
			name:          "enabled checks accept discovery route",
			checksEnabled: true,
			routes: []dto.AdvancedCustomRoute{
				inferenceRoute,
				{
					IncomingPath: dto.AdvancedCustomModelListPath,
					UpstreamPath: dto.AdvancedCustomModelListPath,
					Converter:    "none",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom}
			channel.SetOtherSettings(dto.ChannelOtherSettings{
				UpstreamModelUpdateCheckEnabled: tt.checksEnabled,
				AdvancedCustom: &dto.AdvancedCustomConfig{
					Routes: tt.routes,
				},
			})

			err := channel.ValidateSettings()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestChannelValidateSettingsRejectsInvalidIgnoredModelPatterns(t *testing.T) {
	channel := &Channel{}
	channel.SetOtherSettings(dto.ChannelOtherSettings{
		UpstreamModelUpdateIgnoredModels: []string{"literal(?!legacy)", "regex:^test-.*"},
	})
	require.NoError(t, channel.ValidateSettings())

	channel.SetOtherSettings(dto.ChannelOtherSettings{
		UpstreamModelUpdateIgnoredModels: []string{" regex:^(?!gpt).* "},
	})
	require.ErrorContains(t, channel.ValidateSettings(), "upstream_model_update_ignored_models")
}
