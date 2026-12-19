package riskengine

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func turnDispatchPool() (riskcfg.Config, riskcfg.Policy) {
	cfg, p := fixture("omni", "https://example.invalid")
	p.OmniCurrentTurn = true
	template := cfg.Nodes[0]
	cfg.Nodes, p.Nodes = nil, nil
	for i := range 10 {
		n := template
		n.ID = fmt.Sprintf("node%d", i)
		n.Group, n.Keys = n.ID, []string{"synthetic-" + n.ID}
		n.Context, n.TPM, n.RPM, n.Concurrency = 100000, 20000, 500, 1
		cfg.Nodes = append(cfg.Nodes, n)
		p.Nodes = append(p.Nodes, n.ID)
	}
	return cfg, p
}

func TestOmniTurnShortTailCanUseSkippedGroup(t *testing.T) {
	cfg, p := turnDispatchPool()
	for _, tc := range []struct {
		name  string
		first int
	}{{"partial group first", 0}, {"unused group first", 9}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := testEngine(func(r *http.Request) (int, string) {
					var req struct{ Input string }
					require.NoError(t, common.DecodeJson(r.Body, &req))
					if strings.HasPrefix(req.Input, "start") {
						return 200, omniPositive
					}
					return 200, omniNegative
				})
				// Only the last group can take the first shard. Every other
				// group has room for the shorter tail in this same minute.
				job := &task{slot: &slot{}, recovery: recoveryPolicy(cfg)}
				for _, n := range cfg.Nodes[:9] {
					call, reason := e.begin(n, 15000)
					require.Empty(t, reason)
					e.finish(call, n, job.recovery, "", nil, nil)
				}
				plan := e.plans(t.Context(), p, cfg)[0]
				copy(plan.nodes, cfg.Nodes) // Override the weighted first pick.
				plan.nodes[0], plan.nodes[tc.first] = plan.nodes[tc.first], plan.nodes[0]
				input := `{"input":"start` + strings.Repeat("字", 7000) + `"}`
				report := e.evaluate(t.Context(), job, plan, input)
				out := decision(p, map[string]providerResult{omni: report})
				require.Equal(t, "block", out.Result, out.Reason)
				require.Empty(t, out.Missing)
				require.Len(t, out.Scores, 2)
				require.Equal(t, "node9", out.Scores[0].Node)
				require.NotEqual(t, "node9", out.Scores[1].Node)
			})
		})
	}
}

func TestOmniTurnPoolRemainingBudget(t *testing.T) {
	for _, tc := range []struct {
		name         string
		nodes, chars int
		increment    int64
		shared       bool
	}{
		{name: "shared budget", nodes: 10, chars: 7000, shared: true},
		{name: "equal balances", nodes: 10, chars: 7000},
		{name: "unequal balances", nodes: 10, chars: 7000, increment: 100},
		{name: "two unequal balances", nodes: 2, chars: 7000, increment: 100},
		{name: "multiple full shards", nodes: 10, chars: 13500, increment: 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg, p := turnDispatchPool()
				cfg.Nodes, p.Nodes = cfg.Nodes[:tc.nodes], p.Nodes[:tc.nodes]
				var inputs []string
				e := testEngine(func(r *http.Request) (int, string) {
					var req struct{ Input string }
					assert.NoError(t, common.DecodeJson(r.Body, &req))
					inputs = append(inputs, req.Input)
					return 200, omniNegative
				})
				for i := range cfg.Nodes {
					n := &cfg.Nodes[i]
					if tc.shared {
						n.Group = "single"
					}
					c, reason := e.begin(*n, 200+int64(i)*tc.increment)
					require.Empty(t, reason)
					e.finish(c, *n, recoveryPolicy(cfg), "", nil, nil)
				}
				const site = 480
				defer Clear(site, "")
				review := func(s string) riskcfg.Result {
					ctx := WithReuse(t.Context(), site, 1, 1, 0, p.ID)
					out := e.review(ctx, p, cfg, `{"input":"`+s+`"}`, nil)
					Commit(ctx)
					return out
				}
				text := strings.Repeat("审查输入分片测试样例", tc.chars/10)
				out := review(text)
				if tc.shared {
					require.Equal(t, "group_budget", out.Reason)
					require.Empty(t, inputs)
					return
				}
				require.Equal(t, "pass", out.Result, out.Reason)
				sent, end := len(inputs), 0
				require.Len(t, out.Scores, sent)
				for i, s := range out.Scores {
					require.LessOrEqual(t, s.Start, end)
					require.Greater(t, s.End, end)
					require.LessOrEqual(t, s.End, len(text))
					require.Equal(t, text[s.Start:s.End], inputs[i])
					end = s.End
				}
				require.Equal(t, len(text), end)
				again := review(text)
				require.Equal(t, "pass", again.Result, again.Reason)
				require.Equal(t, sent, len(inputs), "an identical cached submission must not be sent again")
				time.Sleep(time.Minute)
				require.Equal(t, "pass", review(text).Result)
				require.Equal(t, sent, len(inputs), "resetting the budget must preserve the cached fallback")
				require.Equal(t, "group_budget", review(strings.Repeat("文", 90000)).Reason)
				require.Equal(t, sent, len(inputs), "do not send a subset when the whole pool is insufficient")
			})
		})
	}
}

func TestOmniTurnPoolPreservesCachedPrefix(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg, p := turnDispatchPool()
		const site = 481
		defer Clear(site, "")
		e := testEngine(func(r *http.Request) (int, string) { return 200, omniNegative })
		review := func(chars int) (riskcfg.Result, int) {
			ctx := WithReuse(t.Context(), site, 1, 1, 0, p.ID)
			out := e.review(ctx, p, cfg, `{"input":"`+strings.Repeat("字", chars)+`"}`, nil)
			return out, Commit(ctx)
		}
		first, hits := review(7000)
		require.Equal(t, "pass", first.Result)
		require.Zero(t, hits)
		for _, n := range cfg.Nodes {
			if n.ID == first.Scores[0].Node {
				continue
			}
			c, reason := e.begin(n, 2000)
			require.Empty(t, reason)
			e.finish(c, n, recoveryPolicy(cfg), "", nil, nil)
		}
		next, hits := review(13000)
		require.Equal(t, "pass", next.Result, next.Reason)
		require.Equal(t, 1, hits)
		require.True(t, next.Scores[0].Cached)
		require.Equal(t, first.Scores[0].End, next.Scores[0].End)
		require.Equal(t, 13000*len("字"), next.Scores[len(next.Scores)-1].End)
	})
}
