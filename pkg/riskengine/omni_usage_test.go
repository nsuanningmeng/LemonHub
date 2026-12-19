package riskengine

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOmniMeterReportsOnlyOutboundAttempts(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	cfg.Nodes[0].Keys = []string{"fixture-key-1", "fixture-key-2"}
	p.OmniCurrentTurn = true
	var sent []OmniSubmission
	ctx := WithOmniMeter(t.Context(), 21, func(s OmniSubmission) { sent = append(sent, s) })
	e := testEngine(func(r *http.Request) (int, string) {
		return 200, omniNegative
	})
	out := e.review(ctx, p, cfg, `{"input":"not sent"}`, func(context.Context) bool { return false })
	assert.Equal(t, "authorization_changed", out.Reason)
	require.Empty(t, sent)
	require.NoError(t, e.probe(ctx, cfg.Nodes[0], ""))
	require.Len(t, sent, 1)
	assert.Equal(t, "The sky is blue.", sent[0].Input)
	assert.Equal(t, OmniKeyHash(21, "fixture-key-1"), sent[0].KeyHash)
	assert.NotEqual(t, OmniKeyHash(22, "fixture-key-1"), sent[0].KeyHash)
	for _, text := range []string{"first", "next"} {
		out = e.review(ctx, p, cfg, `{"input":"`+text+`","instructions":"omitted"}`, nil)
		require.Equal(t, "pass", out.Result)
	}
	require.Len(t, sent, 3)
	assert.Equal(t, "first", sent[1].Input)
	assert.Equal(t, "next", sent[2].Input)
	assert.Equal(t, OmniKeyHash(21, "fixture-key-1"), sent[1].KeyHash)
	assert.Equal(t, OmniKeyHash(21, "fixture-key-2"), sent[2].KeyHash)
	require.NoError(t, testEngine(func(*http.Request) (int, string) {
		return 200, `{"model":"jev-1.16.0","answers":{"sky":{"type":"noul","noul":1}}}`
	}).probe(ctx, cfg.Nodes[1], ""))
	assert.Len(t, sent, 3)
}

type failedMeterTransport struct{ wrote bool }

func (f failedMeterTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	if f.wrote {
		httptrace.ContextClientTrace(r.Context()).WroteRequest(httptrace.WroteRequestInfo{})
	}
	return nil, errors.New("synthetic failure")
}

func TestOmniMeterDistinguishesUnsentAndWrittenFailures(t *testing.T) {
	cfg, _ := fixture("omni", "https://example.invalid")
	var sent []OmniSubmission
	ctx := WithOmniMeter(t.Context(), 2, func(s OmniSubmission) { sent = append(sent, s) })
	for _, wrote := range []bool{false, true} {
		e := newEngine(&http.Client{Transport: failedMeterTransport{wrote}})
		require.Error(t, e.probe(ctx, cfg.Nodes[0], ""))
	}
	require.Len(t, sent, 1)
	assert.True(t, sent[0].Failed)
	assert.NotEmpty(t, sent[0].Input)
}

func TestOmniMeterFallbackUsesEachActualKey(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	other := cfg.Nodes[0]
	other.ID, other.Group, other.Keys = "other", "second", []string{"other-key"}
	cfg.Nodes = append(cfg.Nodes, other)
	p.Nodes = append(p.Nodes, other.ID)
	var sent []OmniSubmission
	var keys []string
	ctx := WithOmniMeter(t.Context(), 4, func(s OmniSubmission) { sent = append(sent, s) })
	e := testEngine(func(r *http.Request) (int, string) {
		keys = append(keys, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if len(keys) == 1 {
			return 429, ""
		}
		return 200, strings.TrimSuffix(omniNegative, "}") + `,"usage":{"prompt_tokens":22}}`
	})
	out := e.review(ctx, p, cfg, "text", nil)
	require.Equal(t, "pass", out.Result, out.Reason)
	require.Len(t, sent, 2)
	require.Len(t, keys, 2)
	assert.NotEqual(t, keys[0], keys[1])
	for i, s := range sent {
		assert.Equal(t, OmniKeyHash(4, keys[i]), s.KeyHash)
	}
	assert.True(t, sent[0].Failed)
	assert.False(t, sent[1].Failed)
	assert.Empty(t, sent[1].Input)
	assert.EqualValues(t, 22, sent[1].ReportedTokens)
}

func TestOmniMissingRequestedScoreIsMeteredAsFailure(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	e := testEngine(func(*http.Request) (int, string) {
		return 200, `{"model":"omni-moderation-latest","results":[{"category_scores":{"other":0.3}}],"usage":{"input_tokens":50}}`
	})
	var sent []OmniSubmission
	ctx := WithOmniMeter(t.Context(), 0, func(s OmniSubmission) { sent = append(sent, s) })
	out := e.review(ctx, p, cfg, "review me", nil)
	require.Equal(t, "missing_score", out.Reason)
	require.ErrorContains(t, e.probe(ctx, cfg.Nodes[0], ""), "missing_score")
	require.Len(t, sent, 2)
	for _, s := range sent {
		assert.True(t, s.Failed)
		assert.NotEmpty(t, s.Input)
		assert.Zero(t, s.ReportedTokens)
	}
}

func TestOmniMeterUTCAndUsageValidation(t *testing.T) {
	at := time.Date(2026, 5, 2, 2, 15, 0, 0, time.FixedZone("UTC+8", 8*3600))
	for _, value := range []string{"0", "-1", "1.5", `"27"`, "999999999999999999999", "null"} {
		var got OmniSubmission
		m := omniMeter{site: 42, record: func(s OmniSubmission) { got = s }}
		m.submit(at, "key", "fixture", []byte(`{"usage":{"input_tokens":`+value+`}}`), false)
		assert.Equal(t, time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC).Unix(), got.Day)
		assert.Equal(t, "fixture", got.Input)
		assert.Zero(t, got.ReportedTokens)
	}
}

func TestOmniResumedGroupProbeUsesCurrentSitesMeter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		cfg.CooldownSec, cfg.Recovery = 1, 1
		old := cfg.Nodes[0]
		e := testEngine(func(*http.Request) (int, string) { return 200, omniNegative })
		var sent []OmniSubmission
		record := func(s OmniSubmission) { sent = append(sent, s) }
		policy := recoveryPolicy(cfg)
		policy.meter = omniMeter{site: 11, record: record}
		group := &e.state(old).budget.circuit
		group.paused = &policy
		group.openedAt = time.Now().Unix()
		cfg.Nodes[0].Keys = []string{"rotated"}
		ctx := WithOmniMeter(t.Context(), 22, record)
		ready, _ := e.availability(ctx, p, cfg)
		require.False(t, ready)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Len(t, sent, 1)
		assert.Equal(t, 22, sent[0].SiteID)
		assert.Equal(t, OmniKeyHash(22, "rotated"), sent[0].KeyHash)
	})
}
