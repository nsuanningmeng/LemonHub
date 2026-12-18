package riskengine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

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
