package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/QuantumNous/new-api/pkg/riskgate"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tiktoken-go/tokenizer"
)

func omniRelayRows(t *testing.T, started time.Time) []model.RiskOmniDaily {
	t.Helper()
	var rows []model.RiskOmniDaily
	// A live loopback call can straddle midnight UTC.
	end := time.Now()
	for day := started.UTC().Truncate(24 * time.Hour); !day.After(end); day = day.AddDate(0, 0, 1) {
		daily, err := model.ListRiskOmniDaily(t.Context(), 0, day.Unix())
		require.NoError(t, err)
		for i := range daily {
			assert.Equal(t, day.Unix(), daily[i].Day)
			daily[i].Day = 0 // Compare per-key counts independently of the clock.
		}
		rows = append(rows, daily...)
	}
	return rows
}

func TestOmniRelayMeasuresEachSubmittedShardAndSkipsCachedPass(t *testing.T) {
	// The single-key host fixture has a fixed Authorization assertion. Redirect
	// only the review node to a two-key endpoint, retaining its relay and DB.
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("unexpected call to original node")
	})
	const first, second = "synthetic-one-1234", "synthetic-two-1234"
	turn := strings.Repeat("请核对工作记录。", 375)
	var sent [2]atomic.Pointer[string]
	var submissions atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		submissions.Add(1)
		var req struct{ Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		switch r.Header.Get("Authorization") {
		case "Bearer " + first:
			sent[0].Store(&req.Input)
			_, _ = io.WriteString(w, `{"model":"omni-moderation-latest","results":[{"category_scores":{"sexual":0.1}}],"usage":{"input_tokens":714}}`)
		case "Bearer " + second:
			sent[1].Store(&req.Input)
			riskScore(w, .1)
		default:
			t.Error("unexpected review credential")
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(provider.Close)
	endpoint, err := url.Parse(provider.URL)
	require.NoError(t, err)
	system_setting.GetFetchSetting().AllowedPorts = []string{endpoint.Port()}
	n := &h.cfg.Nodes[0]
	n.BaseURL, n.Keys, n.Concurrency = provider.URL, []string{first, second}, 1
	h.cfg.Policies[0].OmniCurrentTurn = true
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))

	body := `{"model":"gpt-4o","messages":[{"role":"system","content":"excluded metadata"},{"role":"user","content":"` + turn + `"}]}`
	started := time.Now()
	for range 2 {
		w := httptest.NewRecorder()
		h.serve(t.Context(), body, w)
		require.NoError(t, riskgate.Drain(t.Context()))
		waitCancellationHostWork(t)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.EqualValues(t, 2, submissions.Load())
	}
	assert.EqualValues(t, 2, h.calls.Load())
	require.NotNil(t, sent[0].Load())
	require.NotNil(t, sent[1].Load())
	head, tail := *sent[0].Load(), *sent[1].Load()
	require.True(t, strings.HasPrefix(turn, head) && strings.HasSuffix(turn, tail))
	require.Greater(t, len(head)+len(tail), len(turn))
	codec, err := tokenizer.Get(tokenizer.Cl100kBase)
	require.NoError(t, err)
	tailTokens, err := codec.Count(tail)
	require.NoError(t, err)
	assert.ElementsMatch(t, []model.RiskOmniDaily{
		{KeyHash: riskengine.OmniKeyHash(0, first), Calls: 1, ReportedCalls: 1, ReportedTokens: 714},
		{KeyHash: riskengine.OmniKeyHash(0, second), Calls: 1, EstimatedTokens: int64(tailTokens)},
	}, omniRelayRows(t, started))
}

func TestOmniRelayCountsRejectedSubmissionSeparately(t *testing.T) {
	h := newRiskHost(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		assert.Equal(t, "synthetic fixture", req.Input)
		w.WriteHeader(http.StatusTooManyRequests)
	})
	h.cfg.Policies[0].OmniCurrentTurn = true
	require.NoError(t, model.WriteRiskConfig(t.Context(), 0, 1, "publish", h.cfg, 0))
	started := time.Now()
	w := httptest.NewRecorder()
	h.serve(t.Context(), riskRequest, w)
	require.NoError(t, riskgate.Drain(t.Context()))
	waitCancellationHostWork(t)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.EqualValues(t, 1, h.reviews.Load())
	codec, err := tokenizer.Get(tokenizer.Cl100kBase)
	require.NoError(t, err)
	tokens, err := codec.Count("synthetic fixture")
	require.NoError(t, err)
	rows := omniRelayRows(t, started)
	require.Len(t, rows, 1)
	row := rows[0]
	assert.EqualValues(t, 1, row.Calls)
	assert.EqualValues(t, 1, row.FailedCalls)
	assert.EqualValues(t, tokens, row.FailedTokens)
	assert.Zero(t, row.EstimatedTokens)
	assert.Zero(t, row.ReportedTokens)
	assert.Zero(t, row.ReportedCalls)
	assert.Zero(t, row.UncountedCalls)
}
