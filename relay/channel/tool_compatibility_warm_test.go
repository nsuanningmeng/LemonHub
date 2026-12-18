package channel

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func TestToolCompatibilityWarmRoutingWithoutProbeCapacity(t *testing.T) {
	service.InitHttpClient()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous; assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.ToolCompatibility{}))
	var queries atomic.Int32
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:tool_strategy_reads", func(*gorm.DB) {
		queries.Add(1)
	}))

	const request = `{"model":"m","messages":[{"role":"user","content":"Paris?"}],"tools":[{"type":"function","function":{"name":"weather","parameters":{"type":"object"}}}],"tool_choice":"auto"}`
	const reply = `{"choices":[{"message":{"content":"<tool_call>{\"name\":\"weather\",\"arguments\":{}}</tool_call>"},"finish_reason":"stop"}]}`
	for _, tc := range []struct {
		name     string
		repair   bool
		override map[string]any
	}{
		{name: "native"},
		{name: "repair", repair: true},
		{name: "repair after model override", repair: true, override: map[string]any{"model": "routed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := relaycommon.ApplyParamOverride([]byte(request), tc.override, nil)
			require.NoError(t, err)
			var probes, calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.Equal(t, gjson.GetBytes(wire, "model").String(), gjson.GetBytes(raw, "model").String())
				if gjson.GetBytes(raw, "tools.0.function.name").String() == "verify_tool" {
					probes.Add(1)
					key := gjson.GetBytes(raw, "tools.0.function.parameters.properties.key.enum.0").String()
					assert.NotEmpty(t, key)
					if tc.repair {
						_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"content":"<tool_call>{\"name\":\"verify_tool\",\"arguments\":{\"key\":\"%s\"}}</tool_call>"},"finish_reason":"stop"}]}`, key)
					} else {
						_, _ = fmt.Fprintf(w, `{"choices":[{"message":{"tool_calls":[{"type":"function","id":"p","function":{"name":"verify_tool","arguments":"{\"key\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`, key)
					}
					return
				}
				calls.Add(1)
				assert.Equal(t, wire, raw, "the final request must retain its tools and tool_choice unchanged")
				_, _ = io.WriteString(w, reply)
			}))
			defer upstream.Close()

			for attempt := range 3 {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				info := &relaycommon.RelayInfo{
					RelayFormat: types.RelayFormatOpenAI, RelayMode: relayconstant.RelayModeChatCompletions,
					ChannelMeta: &relaycommon.ChannelMeta{
						ApiType: constant.APITypeOpenAI, ChannelType: constant.ChannelTypeOpenAI, ChannelId: 1,
						ChannelSetting: dto.ChannelSettings{ToolCallCompatibilityEnabled: true}, ParamOverride: tc.override,
					},
				}
				var chat dto.GeneralOpenAIRequest
				require.NoError(t, common.UnmarshalJsonStr(request, &chat))
				relaycommon.AppendRequestConversionFromRequest(info, &chat)
				resp, err := DoApiRequest(contextHTTPAdaptor{target: upstream.URL}, c, info, bytes.NewReader(wire))
				require.NoError(t, err)
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, resp.Body.Close())
				require.NoError(t, err)
				require.Equal(t, http.StatusOK, resp.StatusCode)
				require.Equal(t, reply, string(body))
				require.NotNil(t, info.ToolCompatibility)
				parsed := info.ToolCompatibility.Parse(gjson.GetBytes(body, "choices.0.message.content").String())
				if tc.repair {
					require.Len(t, parsed, 1)
					assert.Equal(t, "weather", parsed[0].Function.Name)
				} else {
					assert.Empty(t, parsed)
				}
				assert.EqualValues(t, 1, probes.Load())
				assert.EqualValues(t, attempt+1, calls.Load())
				if attempt == 0 {
					require.Positive(t, queries.Swap(0))
					require.True(t, toolWork.TryAcquire(toolWorkBytes))
					defer toolWork.Release(toolWorkBytes)
					require.True(t, toolWaiting.TryAcquire(toolWorkBytes))
					defer toolWaiting.Release(toolWorkBytes)
				}
			}
			assert.Zero(t, queries.Load(), "both the learned strategy and the missing auto override should be cached")
		})
	}
}
