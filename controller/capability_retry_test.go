package controller

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityRelayRetryRespectsBackupPolicy(t *testing.T) {
	for _, tc := range []struct {
		name  string
		limit int
	}{
		{"backup can serve without the primary organization", 4096},
		{"undersized backup preserves the upstream error", 256},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var primary, backup atomic.Int32
			f := setupCapabilityFixture(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.Header.Get("Authorization") == "Bearer backup-key" {
					backup.Add(1)
					assert.Empty(t, r.Header.Get("OpenAI-Organization"))
					_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"backup answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`)
					return
				}
				primary.Add(1)
				assert.Equal(t, "primary-org", r.Header.Get("OpenAI-Organization"))
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, embeddedOverloadFixture)
			})
			// The first channel is selected by the host. Only the backup is
			// eligible for a fresh selection after the upstream 503.
			require.NoError(t, model.DB.Where("channel_id = ?", f.channel.Id).Delete(&model.Ability{}).Error)
			other := f
			other.channel.Id, other.channel.Name, other.channel.Key = 0, "backup", "backup-key"
			other.channel.OpenAIOrganization = nil
			require.NoError(t, model.DB.Create(&other.channel).Error)
			require.NoError(t, model.DB.Create(&model.Ability{Group: f.channel.Group, Model: f.channel.Models, ChannelId: other.channel.Id, Enabled: true}).Error)
			setupCapabilityQueue(t)
			other.createProfile(t, "chat", "reject", tc.limit)

			const body = `{"model":"gpt-4o","max_tokens":256,"messages":[{"role":"user","content":"hello"}]}`
			response, c := runProtocolConversionRelay(t, f.user, f.token, f.channel, "/v1/chat/completions", body, types.RelayFormatOpenAI)
			require.EqualValues(t, 1, primary.Load())
			assert.Equal(t, other.channel.Id, c.GetInt("channel_id"))
			if tc.limit == 256 {
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				require.NoError(t, service.WaitBillingRefunds(ctx))
				f.assertBalancesUnchanged(t)
				assert.Zero(t, backup.Load())
				assert.Equal(t, []string{strconv.Itoa(f.channel.Id)}, c.GetStringSlice("use_channel"))
				assert.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
				assert.Contains(t, response.Body.String(), "server_is_overloaded")
				assert.NotContains(t, response.Body.String(), "context_length_exceeded")
				return
			}
			assert.EqualValues(t, 1, backup.Load())
			assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), "backup answer")
		})
	}
}
