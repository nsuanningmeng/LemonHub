package channel_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/cohere"
	"github.com/QuantumNous/new-api/relay/channel/palm"
	"github.com/QuantumNous/new-api/relay/channel/zhipu"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type blockingStreamBody struct {
	start  chan struct{}
	done   chan struct{}
	once   sync.Once
	prefix string
}

func (b *blockingStreamBody) Read(p []byte) (int, error) {
	if b.prefix != "" {
		n := copy(p, b.prefix)
		b.prefix = b.prefix[n:]
		return n, nil
	}
	close(b.start)
	<-b.done
	return 0, io.ErrClosedPipe
}
func (b *blockingStreamBody) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

func TestLegacyHTTPStreamCancellationAndUsage(t *testing.T) {
	for _, tc := range []struct {
		name             string
		response         func(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError)
		prefix, terminal string
	}{
		{"cohere", (&cohere.Adaptor{}).DoResponse, "{\"text\":\"hello\"}\n", `{"is_finished":true,"response":{"meta":{"billed_units":{"input_tokens":25,"output_tokens":4}}}}`},
		{"zhipu", (&zhipu.Adaptor{}).DoResponse, "data:hello\n", `meta:{"usage":{"prompt_tokens":25,"completion_tokens":4,"total_tokens":29}}`},
		{"palm", (&palm.Adaptor{}).DoResponse, "", `{"candidates":[{"content":"hello"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, prefix := range []string{"", tc.prefix} {
				ctx, cancel := context.WithCancel(context.Background())
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
				info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
				info.SetEstimatePromptTokens(17)
				body := &blockingStreamBody{start: make(chan struct{}), done: make(chan struct{}), prefix: prefix}
				finished := make(chan struct{})
				var value any
				var apiErr *types.NewAPIError
				go func() { defer close(finished); value, apiErr = tc.response(c, &http.Response{Body: body}, info) }()
				select {
				case <-body.start:
				case <-time.After(5 * time.Second):
					cancel()
					_ = body.Close()
					t.Fatal("upstream read did not start")
				}
				cancel()
				select {
				case <-finished:
				case <-time.After(5 * time.Second):
					_ = body.Close()
					t.Fatal("upstream read leaked after cancellation")
				}
				require.Nil(t, apiErr)
				assert.True(t, info.IsPureDownstreamCancellation())
				assert.Equal(t, prefix == "", info.StreamOutcome().CancelledWithoutBillableOutput)
				assert.NotContains(t, rec.Body.String(), "[DONE]")
				if prefix != "" {
					require.IsType(t, &dto.Usage{}, value)
					usage := value.(*dto.Usage)
					require.NotNil(t, usage)
					assert.Equal(t, 17, usage.PromptTokens)
					assert.Positive(t, usage.CompletionTokens)
					assert.Contains(t, rec.Body.String(), "hello")
				}
				if tc.prefix == "" {
					break
				}
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			info.SetEstimatePromptTokens(25)
			result, err := tc.response(c, &http.Response{Body: io.NopCloser(strings.NewReader(tc.prefix + tc.terminal))}, info)
			require.Nil(t, err)
			require.IsType(t, &dto.Usage{}, result)
			usage := result.(*dto.Usage)
			require.NotNil(t, usage)
			assert.Equal(t, 25, usage.PromptTokens)
			if tc.name != "palm" {
				assert.Equal(t, 4, usage.CompletionTokens)
			}
			assert.Contains(t, rec.Body.String(), "hello")
			assert.Equal(t, 1, strings.Count(rec.Body.String(), "[DONE]"))
		})
	}
}

func TestLegacyHTTPStreamEOFRequiresTerminal(t *testing.T) {
	for _, tc := range []struct {
		name     string
		response func(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError)
		body     string
		partial  bool
	}{
		{"cohere empty EOF", (&cohere.Adaptor{}).DoResponse, "", false},
		{"cohere missing finish", (&cohere.Adaptor{}).DoResponse, `{"text":"hello"}`, true},
		{"zhipu empty EOF", (&zhipu.Adaptor{}).DoResponse, "", false},
		{"zhipu missing meta", (&zhipu.Adaptor{}).DoResponse, "data:hello\n", true},
		{"zhipu malformed meta", (&zhipu.Adaptor{}).DoResponse, "data:hello\nmeta:{", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			info := &relaycommon.RelayInfo{IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-4o"}}
			info.SetEstimatePromptTokens(17)
			_, apiErr := tc.response(c, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}, info)
			require.NotNil(t, apiErr)
			assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
			assert.NotContains(t, rec.Body.String(), "[DONE]")
			outcome := info.StreamOutcome()
			assert.True(t, outcome.UpstreamFailed)
			assert.False(t, info.IsPureDownstreamCancellation())
			if tc.partial {
				assert.Contains(t, rec.Body.String(), "hello")
				require.NotNil(t, outcome.PartialUsage)
				assert.Equal(t, 17, outcome.PartialUsage.PromptTokens)
				assert.Positive(t, outcome.PartialUsage.CompletionTokens)
			} else {
				assert.Empty(t, rec.Body.String())
				assert.Nil(t, outcome.PartialUsage)
			}
		})
	}
}
