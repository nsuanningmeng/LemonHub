package riskengine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"github.com/tiktoken-go/tokenizer"
)

// BenchmarkRiskLongContext exercises slicing, request serialization, HTTP
// dispatch, parsing and verified reuse. No network, customer data or vendor
// inference is involved. cl100k_base defines the input sizes only.
func BenchmarkRiskLongContext(b *testing.B) {
	codec, err := tokenizer.Get(tokenizer.Cl100kBase)
	require.NoError(b, err)
	for _, size := range []int{2000, 300000, 1000000} {
		input := strings.Repeat(" code", size)
		actual, err := codec.Count(input)
		require.NoError(b, err)
		require.Equal(b, size, actual)
		for _, scenario := range []string{"fresh", "incremental"} {
			b.Run(fmt.Sprintf("%d/%s", size, scenario), func(b *testing.B) {
				const site = 304
				defer Clear(site, "")
				cfg, p := fixture("omni", "https://synthetic.invalid")
				var calls, wire atomic.Int64
				e := testEngine(func(r *http.Request) (int, string) {
					n, err := io.Copy(io.Discard, r.Body)
					if err != nil {
						return 503, ""
					}
					wire.Add(n)
					calls.Add(1)
					return http.StatusOK, omniNegative
				})
				var hits int
				b.ReportAllocs()
				b.SetBytes(int64(len(input)))
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					b.StopTimer()
					Clear(site, p.ID)
					ctx := WithReuse(context.Background(), site, 1, 1, 0, p.ID)
					if scenario == "incremental" {
						// Grow the history by 100 tokens with the exact same
						// intent suffix. Changed intent is tested separately.
						base := WithReuse(context.Background(), site, 1, 1, 0, p.ID)
						seed := e.review(base, p, cfg, input[:len(input)-500], nil)
						require.Equal(b, "pass", seed.Result, seed.Reason)
						Commit(base)
						calls.Store(0)
						wire.Store(0)
					}
					b.StartTimer()
					out := e.review(ctx, p, cfg, input, nil)
					hits = Commit(ctx)
					b.StopTimer()
					require.Equal(b, "pass", out.Result, out.Reason)
					require.NotEmpty(b, out.Scores)
					require.Equal(b, len(input), out.Scores[len(out.Scores)-1].End)
					require.Positive(b, calls.Load())
					require.Equal(b, len(out.Scores), int(calls.Load())+hits)
					if scenario == "incremental" {
						require.Positive(b, hits)
					} else {
						require.Zero(b, hits)
					}
					b.ReportMetric(float64(hits), "cached_shards/op")
					b.ReportMetric(float64(calls.Load()), "model_calls/op")
					b.ReportMetric(float64(wire.Load()), "sent_bytes/op")
					calls.Store(0)
					wire.Store(0)
					b.StartTimer()
				}
			})
		}
	}
}

// BenchmarkOmniConversation counts the input strings received by a local
// moderation transport. cl100k_base is a comparison metric, not vendor usage.
// Each iteration starts cold. Within one session, normal pass reuse applies.
func BenchmarkOmniConversation(b *testing.B) {
	codec, err := tokenizer.Get(tokenizer.Cl100kBase)
	require.NoError(b, err)
	inputs := make(map[string][]string)
	for _, scenario := range []string{"chat", "tools"} {
		messages := []map[string]any{{"role": "system", "content": "Explain project status in plain Chinese. Quote the source of each figure."}}
		for day := 1; day <= 20; day++ {
			messages = append(messages, map[string]any{"role": "user", "content": fmt.Sprintf("整理第%d天的项目进度，指出延期事项和下一步计划。", day)})
			raw, err := common.Marshal(map[string]any{"messages": messages})
			require.NoError(b, err)
			inputs[scenario] = append(inputs[scenario], string(raw))
			if scenario == "tools" {
				call := map[string]any{"id": fmt.Sprint(day), "type": "function", "function": map[string]string{"name": "lookup", "arguments": "{}"}}
				messages = append(messages, map[string]any{"role": "assistant", "tool_calls": []any{call}},
					map[string]any{"role": "tool", "tool_call_id": fmt.Sprint(day), "content": strings.Repeat("项目记录：已核对部署配置和发布计划，等待本轮测试结果。", 30)})
				raw, err = common.Marshal(map[string]any{"messages": messages})
				require.NoError(b, err)
				inputs[scenario] = append(inputs[scenario], string(raw))
			}
			messages = append(messages, map[string]any{"role": "assistant", "content": "今天完成了计划中的配置调整，测试报告仍在审核。明天安排相关负责人核对发布日期，确认回滚步骤。"})
		}
	}
	inputs["long-user"] = []string{`{"input":"` + strings.Repeat("请仔细检查项目记录和发布计划。", 500) + `"}`}
	inputs["100k-han"] = []string{`{"input":"` + strings.Repeat("请核对本周的工作安排", 10000) + `"}`}
	for _, scenario := range []string{"chat", "tools", "long-user", "100k-han"} {
		for _, current := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/current=%t", scenario, current), func(b *testing.B) {
				const site = 325
				defer Clear(site, "")
				cfg, p := fixture("omni", "https://synthetic.invalid")
				p.OmniCurrentTurn = current
				var mu sync.Mutex
				var sent []string
				e := testEngine(func(r *http.Request) (int, string) {
					var req struct{ Input string }
					if err := common.DecodeJson(r.Body, &req); err != nil || req.Input == "" {
						return 400, ""
					}
					mu.Lock()
					sent = append(sent, req.Input)
					mu.Unlock()
					return 200, omniNegative
				})
				var calls, tokens int
				for i := 0; i < b.N; i++ {
					b.StopTimer()
					Clear(site, "")
					sent = nil
					b.StartTimer()
					for _, input := range inputs[scenario] {
						ctx := WithReuse(context.Background(), site, 1, 1, 0, p.ID)
						out := e.review(ctx, p, cfg, input, nil)
						require.Equal(b, "pass", out.Result, out.Reason)
						require.NotEmpty(b, out.Scores)
						require.Equal(b, current, out.Scores[0].OmniCurrentTurn)
						Commit(ctx)
					}
					b.StopTimer()
					require.NotEmpty(b, sent)
					calls += len(sent)
					for _, text := range sent {
						n, err := codec.Count(text)
						require.NoError(b, err)
						tokens += n
					}
				}
				b.ReportMetric(float64(calls)/float64(b.N), "calls/session")
				b.ReportMetric(float64(tokens)/float64(b.N), "tokens/session")
			})
		}
	}
}
