package riskengine

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	omniPositive = `{"model":"omni-moderation-latest","results":[{"category_scores":{"sexual":0.999},"categories":{"sexual":true},"category_applied_input_types":{"sexual":["text"]}}]}`
	omniNegative = `{"model":"omni-moderation-latest","results":[{"flagged":true,"category_scores":{"sexual":0.001,"other":1},"categories":{"sexual":false,"other":true}}]}`
	jevPositive  = `{"model":"jev-1.16.0","answers":{"explicit":{"type":"noul","noul":0.999}}}`
	jevNegative  = `{"model":"jev-1.16.0","answers":{"explicit":{"type":"noul","noul":0.001}}}`
)

func fixture(mode, base string) (riskcfg.Config, riskcfg.Policy) {
	cfg := riskcfg.Default()
	for i := range cfg.Nodes {
		cfg.Nodes[i].BaseURL = base
		cfg.Nodes[i].Enabled = true
		cfg.Nodes[i].Keys = []string{"synthetic-" + cfg.Nodes[i].Provider}
	}
	p := cfg.Policies[0]
	p.Mode = mode
	p.Directions = p.Directions[:1]
	p.Directions[0].AutoPenalty = true
	return cfg, p
}

func TestPolicyCoverageAndScoring(t *testing.T) {
	for _, tc := range []struct{ name, mode, omniResult, jevResult, want string }{
		{"ignore_unrelated_flag", "omni", omniNegative, "", "pass"},
		{"block_high", "omni", omniPositive, "", "block"},
		{"jev_only", "jev", "", jevPositive, "block"},
		{"agreement", "dual", omniPositive, jevPositive, "block"},
		{"disagreement", "dual", omniPositive, jevNegative, "review"},
		{"missing_dual_arm", "dual", omniPositive, `{"model":"jev-1.16.0","answers":{}}`, "fault"},
		{"bad_json", "omni", "{", "", "fault"},
		{"invalid_category", "omni", `{"model":"omni-moderation-latest","results":[{"category_scores":{"unknown":1}}]}`, "", "fault"},
		{"unsupported_input_type", "omni", strings.ReplaceAll(omniPositive, "text", "image"), "", "fault"},
		{"wrong_number_of_results", "omni", strings.Replace(omniPositive, "}]", "},{}]", 1), "", "fault"},
		{"null_score", "jev", "", strings.Replace(jevPositive, "0.999", "null", 1), "fault"},
		{"invalid_score", "jev", "", strings.Replace(jevPositive, "0.999", "1.1", 1), "fault"},
		{"wrong_type", "jev", "", strings.Replace(jevPositive, "noul", "score", 1), "fault"},
		{"wrong_model", "jev", "", strings.Replace(jevPositive, "jev-1.16.0", "other", 1), "fault"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				response := tc.omniResult
				if r.URL.Path == "/v1/systemone" {
					response = tc.jevResult
				}
				assert.NotEmpty(t, response)
				_, _ = io.WriteString(w, response)
			}))
			defer srv.Close()
			cfg, p := fixture(tc.mode, srv.URL)
			out := newEngine(srv.Client()).review(t.Context(), p, cfg, "example", nil)
			require.Equal(t, tc.want, out.Result, out.Reason)
			if tc.want == "block" {
				assert.Equal(t, []string{"explicit"}, out.Penalties)
			} else {
				assert.Empty(t, out.Penalties)
			}
			if tc.want == "fault" {
				assert.Equal(t, []string{"explicit"}, out.Missing)
			}
		})
	}
}

func TestIllicitProxyNeverCounts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strings.ReplaceAll(omniPositive, "sexual", "illicit"))
	}))
	defer srv.Close()
	cfg, p := fixture("omni", srv.URL)
	p.Directions[0].Proxy = true
	p.Directions[0].Categories = []string{"illicit"}
	out := newEngine(srv.Client()).review(t.Context(), p, cfg, "example", nil)
	assert.Equal(t, "review", out.Result)
	assert.Empty(t, out.Penalties)
}

func TestLongContentCompleteCoverageAndIntent(t *testing.T) {
	const last = "用户：继续"
	input := strings.Repeat("函数() 🟠 \n", 120) + last
	seen := make(chan string, 128)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		seen <- req["input"]
		_, _ = io.WriteString(w, omniNegative)
	}))
	defer srv.Close()
	cfg, p := fixture("omni", srv.URL)
	cfg.Nodes[0].Context = 320
	e := newEngine(srv.Client())
	out := e.review(t.Context(), p, cfg, input, nil)
	require.Equal(t, "pass", out.Result, out.Reason)
	require.Greater(t, len(out.Scores), 1)
	require.Len(t, seen, len(out.Scores))
	// HTTP completions may race. Evidence must still follow source order.
	var sent, expected []string
	for len(seen) > 0 {
		text := <-seen
		assert.True(t, utf8.ValidString(text))
		assert.True(t, strings.HasSuffix(text, last))
		sent = append(sent, text)
	}
	_, suffix := e.plans(t.Context(), p, cfg)[0].shards(input)
	end := 0
	for i, s := range out.Scores {
		text := input[s.Start:s.End]
		if s.End < len(input) {
			text += suffix
		}
		expected = append(expected, text)
		if i == 0 {
			assert.Zero(t, s.Start)
		} else {
			assert.Less(t, s.Start, end)
		}
		assert.Greater(t, s.End, end)
		end = s.End
	}
	assert.Equal(t, len(input), end)
	assert.ElementsMatch(t, expected, sent)
	cfg.Nodes[0].RPM = 1
	out = e.review(t.Context(), p, cfg, input, nil)
	assert.Equal(t, "fault", out.Result)
	assert.Empty(t, seen)
}

func TestAuthorizationRevokedBeforeDispatch(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	defer srv.Close()
	cfg, p := fixture("omni", srv.URL)
	e := newEngine(srv.Client())
	for _, recheck := range []func(context.Context) bool{
		func(context.Context) bool { return false },
		func(context.Context) bool { panic("unavailable") },
	} {
		out := e.review(t.Context(), p, cfg, "example", recheck)
		require.Equal(t, "fault", out.Result)
		assert.Empty(t, out.Penalties)
		assert.Zero(t, calls.Load())
		assert.Zero(t, e.scheduler.stats().Workers)
	}
}
