package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestToolProbeUsageIncludesCacheAndBoundsReportedCounts(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		tokens     int
		overrun    bool
	}{
		{"Claude cached input", `{"usage":{"input_tokens":12,"cache_creation_input_tokens":1700,"cache_read_input_tokens":800,"output_tokens":31}}`, 2543, false},
		{"Claude cumulative stream", "data: " + `{"message":{"usage":{"input_tokens":12,"cache_creation_input_tokens":1700,"cache_read_input_tokens":800,"output_tokens":1}}}` +
			"\n\ndata: " + `{"usage":{"output_tokens":31}}` + "\n\n", 2543, false},
		{"oversized completion", `{"usage":{"prompt_tokens":10,"completion_tokens":18446744073709551615}}`, 100000010, true},
		{"oversized total", `{"usage":{"prompt_tokens":10,"completion_tokens":4,"total_tokens":18446744073709551617}}`, 100000000, true},
		{"reasoning alone exceeds output cap", `{"response":{"usage":{"input_tokens":10,"output_tokens":4,"output_tokens_details":{"reasoning_tokens":160}}}}`, 170, true},
		{"truncated usage envelope", `{"usage":{"prompt_tokens":10,"completion_tokens":4},"choices":[`, 1024, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tokens, overrun := toolProbeUsage(tc.wire, 1024)
			assert.Equal(t, tc.tokens, tokens)
			assert.Equal(t, tc.overrun, overrun)
		})
	}
}

func TestToolProbeStopsAfterAmbiguousUpstreamFailure(t *testing.T) {
	for _, tc := range []struct {
		name, body, result string
		tokens             int
	}{
		{"partial stream with late tool error", "data: " + `{"choices":[{"delta":{"content":"partial"}}]}` + "\n\ndata: " +
			`{"error":{"message":"tools not supported"}}` + "\n\n", "unknown", 1024},
		{"partial stream with interim counts", "data: " + `{"choices":[{"delta":{"content":"partial"}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}` + "\n\n", "unknown", 1024},
		{"reported output before tool error", "data: " + `{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2}}` + "\n\ndata: " +
			`{"error":{"message":"tools not supported"}}` + "\n\n", "unknown", 1024},
		{"oversized output count", `{"choices":[{"message":{"content":"ignored"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":18446744073709551615}}`, "output_overrun", 100000010},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := toolCompatibilityTestDB(t)
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(upstream.Close)
			probe := toolProbe{adaptor: contextHTTPAdaptor{target: upstream.URL}, url: upstream.URL, model: "mapped", stream: strings.HasPrefix(tc.body, "data:"),
				info: &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 355}}}
			probe.target = probe.route("inconclusive")
			require.NoError(t, db.Create(&probe.target).Error)
			assert.Equal(t, service.ToolUnknown, probe.detect(t.Context()))
			assert.EqualValues(t, 1, calls.Load())
			var record model.ToolProbe
			require.NoError(t, db.First(&record).Error)
			assert.Equal(t, tc.result, record.Result)
			assert.Equal(t, tc.tokens, record.Tokens)
		})
	}
}
