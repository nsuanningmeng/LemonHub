package riskengine

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOmniTurnScopePreservesIndependentAndDualEvidence(t *testing.T) {
	const snapshot = `{"messages":[{"role":"user","content":"earlier"},{"role":"assistant","content":"response"},{"role":"user","content":"new request"}],"tools":[{"name":"lookup"}]}`
	const unknown = `{"messages":[{"role":"user","content":[{"type":"unknown","text":"full fallback"}]}]}`
	for _, tc := range []struct {
		name, mode, input, wantOmni string
		optIn, withJev              bool
	}{
		{"existing policy", "omni", snapshot, snapshot, false, false},
		{"independent models", "split", snapshot, "new request", true, true},
		{"unknown input", "omni", unknown, unknown, true, false},
		{"dual", "dual", snapshot, snapshot, true, true},
		{"split with dual direction", "split", snapshot, snapshot, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, p := fixture(tc.mode, "https://example.invalid")
			p.OmniCurrentTurn = tc.optIn
			if tc.mode == "split" {
				d := p.Directions[0]
				d.ID, d.Provider = "context", "jev"
				if tc.wantOmni == snapshot {
					d.Provider = "dual"
				}
				p.Directions = append(p.Directions, d)
			}
			var jevCalls atomic.Int32
			e := testEngine(func(r *http.Request) (int, string) {
				var req struct{ Input, State string }
				assert.NoError(t, common.DecodeJson(r.Body, &req))
				if r.URL.Path == "/v1/moderations" {
					assert.Equal(t, tc.wantOmni, req.Input)
					return http.StatusOK, omniNegative
				}
				jevCalls.Add(1)
				assert.Equal(t, snapshot, req.State)
				return http.StatusOK, `{"model":"jev-1.16.0","answers":{"explicit":{"type":"noul","noul":0.001},"context":{"type":"noul","noul":0.001}}}`
			})
			out := e.review(t.Context(), p, cfg, tc.input, nil)
			require.Equal(t, "pass", out.Result, out.Reason)
			require.NotEmpty(t, out.Scores)
			assert.Equal(t, tc.withJev, jevCalls.Load() > 0)
			for _, s := range out.Scores {
				assert.Equal(t, s.Provider == "omni" && tc.wantOmni != tc.input, s.OmniCurrentTurn)
				if s.Provider == "omni" {
					assert.Equal(t, len(tc.wantOmni), s.End)
				}
			}
		})
	}
}

func TestOmniTurnLongMessageStillBlocksOnMiddleShard(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	p.OmniCurrentTurn = true
	message := strings.Repeat("前", 4200) + "middle-marker" + strings.Repeat("后", 4200)
	input := `{"input":"` + message + `","instructions":"metadata"}`
	e := testEngine(func(r *http.Request) (int, string) {
		var req struct{ Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		assert.NotContains(t, req.Input, "metadata")
		if strings.Contains(req.Input, "middle-marker") {
			return 200, omniPositive
		}
		return 200, omniNegative
	})
	out := e.review(t.Context(), p, cfg, input, nil)
	require.Equal(t, "block", out.Result, out.Reason)
	require.Greater(t, len(out.Scores), 2)
	end := 0
	for _, s := range out.Scores {
		assert.True(t, s.OmniCurrentTurn)
		assert.LessOrEqual(t, s.Start, end)
		end = s.End
	}
	assert.Equal(t, len(message), end)
	assert.Equal(t, []string{"explicit"}, out.Penalties)
}
