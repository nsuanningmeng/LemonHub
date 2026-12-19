package riskengine

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOmniTurnShardCoverage(t *testing.T) {
	for _, tc := range []struct {
		name, text     string
		limit, omitted int
	}{
		{"fits", strings.Repeat("汉", 12000), 100000, 0},
		{"one over", strings.Repeat("🍋", 12001), 100000, 0},
		{"small byte budget", strings.Repeat("🍋a汉", 500), 179, 0},
		{"exact total", strings.Repeat("🍋汉", 131072), 8115, 0},
		{"over total", strings.Repeat("🍋", 131072) + "中" + strings.Repeat("a", 131072), 8115, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := plan{turnPolicy: true, limit: tc.limit}
			parts, suffix := p.shards(tc.text)
			require.Empty(t, suffix)
			require.NotEmpty(t, parts)
			assert.Equal(t, tc.omitted, p.omittedBytes)
			end, gap := 0, 0
			for i, part := range parts {
				require.Greater(t, part.end, end)
				require.LessOrEqual(t, part.end-part.start, tc.limit)
				text := tc.text[part.start:part.end]
				require.True(t, utf8.ValidString(text))
				require.LessOrEqual(t, utf8.RuneCountInString(text), 12000)
				if part.start > end {
					assert.Equal(t, 131072, utf8.RuneCountInString(tc.text[:end]))
					assert.Equal(t, 131072, utf8.RuneCountInString(tc.text[part.start:]))
					gap += part.start - end
				} else if i > 0 && tc.limit >= 8115 {
					assert.Equal(t, 128, utf8.RuneCountInString(tc.text[part.start:end]))
				}
				end = part.end
			}
			assert.Equal(t, len(tc.text), end)
			assert.Equal(t, tc.omitted, gap)
		})
	}
}

func TestOmniTurnShardCapAndConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := fixture("omni", "https://example.invalid")
		p.OmniCurrentTurn = true
		cfg.Nodes[0].Context, cfg.Nodes[0].Concurrency = 100000, 64
		var active, peak, calls atomic.Int32
		e := testEngine(func(r *http.Request) (int, string) {
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); old < n && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			calls.Add(1)
			time.Sleep(time.Millisecond)
			return 200, omniNegative
		})
		out := e.review(t.Context(), p, cfg, `{"input":"`+strings.Repeat("字", 100000)+`"}`, nil)
		require.Equal(t, "pass", out.Result, out.Reason)
		require.EqualValues(t, 9, calls.Load())
		require.EqualValues(t, 4, peak.Load())
		require.Len(t, out.Scores, 9)
		assert.Equal(t, 300000, out.Scores[8].End)
	})
}

func TestOmniClippedTurnPreservesCoverageAndCacheScope(t *testing.T) {
	const site = 417
	t.Cleanup(func() { Clear(site, "") })
	cfg, p := fixture("omni", "https://example.invalid")
	p.OmniCurrentTurn = true
	cfg.Nodes[0].Context = 100000
	var calls atomic.Int32
	e := testEngine(func(r *http.Request) (int, string) {
		var req struct{ Input string }
		assert.NoError(t, common.DecodeJson(r.Body, &req))
		assert.False(t, strings.Contains(req.Input, "omitted"))
		assert.False(t, strings.Contains(req.Input, "[Request ending]"))
		calls.Add(1)
		if strings.HasSuffix(req.Input, "B") {
			return 200, omniPositive
		}
		return 200, omniNegative
	})
	input := `{"input":"` + strings.Repeat("前", 131072) + "omitted" + strings.Repeat("后", 131071)
	run := func(tail string) riskcfg.Result {
		ctx := WithReuse(t.Context(), site, 1, 1, 0, p.ID)
		out := e.review(ctx, p, cfg, input+tail+`"}`, nil)
		Commit(ctx)
		return out
	}
	out := run("A")
	require.Equal(t, "pass", out.Result)
	assert.Equal(t, "omni_clipped", out.Reason)
	require.Len(t, out.Scores, 24)
	assert.EqualValues(t, 24, calls.Swap(0))
	for _, s := range out.Scores {
		assert.True(t, s.OmniCurrentTurn)
		assert.Equal(t, len("omitted"), s.OmniOmittedBytes)
	}
	out = run("A")
	assert.Equal(t, "omni_clipped", out.Reason)
	assert.Zero(t, calls.Load())
	out = run("B")
	assert.Equal(t, "block", out.Result, out.Reason)
	assert.Empty(t, out.Penalties)
	assert.EqualValues(t, 1, calls.Load())
}

func TestOmniTurnBudgetAndStructuredFallback(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	p.OmniCurrentTurn = true
	cfg.Nodes[0].Context, cfg.Nodes[0].TPM = 100000, 20000
	e := testEngine(func(r *http.Request) (int, string) { return 200, omniNegative })
	prepared := e.plans(t.Context(), p, cfg)[0]
	require.Equal(t, 20000, prepared.limit+prepared.overhead)
	cfg.Nodes[0].TPM = 0
	input := `{"unknown":"` + strings.Repeat("字", 12001) + `"}`
	out := e.review(t.Context(), p, cfg, input, nil)
	require.Equal(t, "pass", out.Result)
	require.Len(t, out.Scores, 2)
	assert.False(t, out.Scores[0].OmniCurrentTurn)
	assert.Equal(t, len(input), out.Scores[1].End)
	assert.Equal(t, 128, utf8.RuneCountInString(input[out.Scores[1].Start:out.Scores[0].End]))
}

func TestOmniTurnPoolBudget(t *testing.T) {
	cfg, p := fixture("omni", "https://example.invalid")
	p.OmniCurrentTurn = true
	template := cfg.Nodes[0]
	cfg.Nodes, p.Nodes = nil, nil
	for i := range 10 {
		n := template
		n.ID = fmt.Sprintf("test%d", i)
		n.Group, n.Keys = n.ID, []string{"synthetic-" + n.ID}
		n.TPM, n.RPM = 20000, 500
		cfg.Nodes = append(cfg.Nodes, n)
		p.Nodes = append(p.Nodes, n.ID)
	}
	for _, chars := range []int{25000, 50000, 100000} {
		e := testEngine(func(r *http.Request) (int, string) { return 200, omniNegative })
		text := strings.Repeat("请核对本周的工作安排", chars/10)
		prepared := e.plans(t.Context(), p, cfg)[0]
		parts, suffix := prepared.shards(text)
		require.Empty(t, suffix)
		budget := 0
		for _, part := range parts {
			budget += part.end - part.start + prepared.overhead
		}
		out := e.review(t.Context(), p, cfg, `{"input":"`+text+`"}`, nil)
		t.Logf("chars=%d shards=%d byte budget=%d result=%s reason=%s", chars, len(parts), budget, out.Result, out.Reason)
		if budget > 10*20000 {
			assert.Equal(t, "fault", out.Result)
			assert.Equal(t, "group_budget", out.Reason)
		} else {
			assert.Equal(t, "pass", out.Result, out.Reason)
			assert.Len(t, out.Scores, len(parts))
		}
	}
}

func TestOmniTurnDoesNotClipFullReviewModes(t *testing.T) {
	input := `{"input":"` + strings.Repeat("a", turnMaxChars+1) + `"}`
	for _, mode := range []string{"omni", "dual", "jev"} {
		cfg, p := fixture(mode, "https://example.invalid")
		p.OmniCurrentTurn = mode != "omni"
		cfg.Nodes[0].Context = 100000
		e := testEngine(func(r *http.Request) (int, string) {
			if r.URL.Path == "/v1/moderations" {
				return 200, omniNegative
			}
			return 200, jevNegative
		})
		out := e.review(t.Context(), p, cfg, input, nil)
		require.Equal(t, "complete", out.Reason, mode)
		ends := map[string]int{}
		for _, score := range out.Scores {
			assert.False(t, score.OmniCurrentTurn)
			assert.Zero(t, score.OmniOmittedBytes)
			assert.LessOrEqual(t, score.Start, ends[score.Provider])
			ends[score.Provider] = score.End
		}
		if mode != "jev" {
			assert.Equal(t, len(input), ends[omni])
		}
		if mode != "omni" {
			assert.Equal(t, len(input), ends[jev])
		}
	}
}
