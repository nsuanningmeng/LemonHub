package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Move the persisted schedule into the past without changing the clock used
// by HTTP and the channel health metrics.
func makeChannelToolCheckDue(t *testing.T, ch *model.Channel) {
	t.Helper()
	require.NoError(t, model.DB.Table("channels").Where("id = ?", ch.Id).UpdateColumn("next_tool_check_at", 1).Error)
	require.NoError(t, model.DB.First(ch, ch.Id).Error)
}

func TestChannelToolProbeTaskAuthorization(t *testing.T) {
	monitor := operation_setting.GetMonitorSetting()
	oldMode, oldInterval := monitor.ChannelTestMode, common.RequestInterval
	monitor.ChannelTestMode, common.RequestInterval = operation_setting.ChannelTestModeScheduledAll, 0
	t.Cleanup(func() { monitor.ChannelTestMode, common.RequestInterval = oldMode, oldInterval })

	for _, tc := range []struct {
		name       string
		role       int
		wantProbes int
	}{
		{"manual without sensitive write", common.RoleAdminUser, 0},
		{"manual with sensitive write", common.RoleRootUser, 1},
		{"scheduled", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))
			// Batches use the root account for health logs, even when a less
			// privileged administrator initiates a run.
			require.NoError(t, db.Model(&user).Updates(map[string]any{
				"role": common.RoleRootUser, "setting": `{"channel_notify_enabled":false}`,
			}).Error)
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
			var tools, greetings atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				data, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				if gjson.GetBytes(data, "tools.0.function.name").String() == "verify_tool" {
					tools.Add(1)
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"message":"busy"}}`)
					return
				}
				assert.Equal(t, "hi", gjson.GetBytes(data, "messages.0.content").String())
				greetings.Add(1)
				writeRecoverySuccess(w)
			}))
			t.Cleanup(upstream.Close)
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			ch.Models, ch.Group = "gpt-4o", "default"
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
			require.NoError(t, db.Save(&ch).Error)
			makeChannelToolCheckDue(t, &ch)

			handler := channelTestHandler{}
			if tc.role == 0 {
				_, err := model.CreateSystemTask(handler.Type(), handler.NewPayload(), nil)
				require.NoError(t, err)
			} else {
				recorder := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(recorder)
				c.Request = httptest.NewRequest(http.MethodGet, "/api/channel/test", nil)
				c.Set("id", user.Id+1)
				c.Set("role", tc.role)
				TestAllChannels(c)
				require.Equal(t, http.StatusOK, recorder.Code)
				require.True(t, gjson.GetBytes(recorder.Body.Bytes(), "success").Bool())
			}
			task, err := model.GetActiveSystemTask(handler.Type())
			require.NoError(t, err)
			require.NotNil(t, task)
			task, claimed, err := model.ClaimSystemTask(task.ID, task.Type, "test-runner", common.GetTimestamp()+60)
			require.NoError(t, err)
			require.True(t, claimed)
			handler.Run(t.Context(), task, "test-runner")
			finished, err := model.GetSystemTaskByTaskID(task.TaskID)
			require.NoError(t, err)
			require.NotNil(t, finished)
			require.Equal(t, model.SystemTaskStatusSucceeded, finished.Status, finished.Error)
			assert.EqualValues(t, 1, gjson.Get(finished.Result, "succeeded").Int())
			assert.EqualValues(t, 1, greetings.Load(), "a refused tool challenge still permits the normal health check")
			assert.EqualValues(t, tc.wantProbes, tools.Load())
			probes, err := model.RecentToolProbes()
			require.NoError(t, err)
			assert.Len(t, probes, tc.wantProbes)
			assertRecoveryNoWalletDebit(t, db, user, token)
		})
	}
}

func TestChannelToolProbeAndFirstRelay(t *testing.T) {
	for _, tc := range []struct {
		name, nativeResponse  string
		endpoint              constant.EndpointType
		stream, transient     bool
		disabled, passthrough bool
		globalPass, recovery  bool
		custom                bool
		wantTest, wantRelay   []string
	}{
		{name: "native", nativeResponse: "tool_calls", wantTest: []string{"native probe"}, wantRelay: []string{"native"}},
		{name: "streaming repair", endpoint: constant.EndpointTypeOpenAI, stream: true, nativeResponse: "text", wantTest: []string{"native probe"}, wantRelay: []string{"native"}},
		{name: "tools rejected", nativeResponse: "error", wantTest: []string{"native probe", "prompt probe"}, wantRelay: []string{"prompt"}},
		{name: "tools silently ignored", nativeResponse: "ignore", wantTest: []string{"native probe", "prompt probe"}, wantRelay: []string{"request"}},
		{name: "inconclusive check respects the paid cooldown", transient: true, nativeResponse: "tool_calls", wantTest: []string{"unavailable", "hi"}, wantRelay: []string{"native"}},
		{name: "disabled", disabled: true, wantTest: []string{"hi"}},
		{name: "passthrough", passthrough: true, wantTest: []string{"hi"}},
		{name: "global passthrough", globalPass: true, wantTest: []string{"hi"}},
		{name: "disabled channel recovery", recovery: true, wantTest: []string{"hi"}},
		{name: "custom test messages", custom: true, wantTest: []string{"custom health check"}},
		{name: "non chat endpoint", endpoint: constant.EndpointTypeEmbeddings, wantTest: []string{"embeddings"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token, _ := cancellationHostFixture(t, "openai")
			setupToolProbeBudget(t)
			model_setting.GetGlobalSettings().PassThroughRequestEnabled = tc.globalPass
			mock := &toolCompatibilityUpstream{t: t, nativeResponse: tc.nativeResponse, stream: tc.stream}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				req := gjson.ParseBytes(raw)
				message := req.Get("messages.@reverse.0.content").String()
				w.Header().Set("Content-Type", "application/json")
				mock.mu.Lock()
				switch {
				case r.URL.Path == "/v1/embeddings":
					mock.calls = append(mock.calls, "embeddings")
					assert.False(t, req.Get("tools").Exists())
					_, _ = io.WriteString(w, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.1]}],"usage":{"prompt_tokens":10,"total_tokens":10}}`)
				case message == "hi" || message == "custom health check":
					mock.calls = append(mock.calls, message)
					assert.False(t, req.Get("tools").Exists())
					assert.Equal(t, tc.stream, req.Get("stream").Bool())
					mock.reply(w, "health", "Hello")
				case tc.transient && len(mock.calls) == 0:
					mock.calls = append(mock.calls, "unavailable")
					assert.Equal(t, "verify_tool", req.Get("tools.0.function.name").String())
					w.WriteHeader(http.StatusTooManyRequests)
					_, _ = io.WriteString(w, `{"error":{"message":"temporarily unavailable"}}`)
				default:
					mock.mu.Unlock()
					r.Body = io.NopCloser(bytes.NewReader(raw))
					mock.ServeHTTP(w, r)
					return
				}
				mock.mu.Unlock()
			}))
			t.Cleanup(upstream.Close)
			ch := lifecycleHostChannel(t, db, upstream.URL, constant.ChannelTypeOpenAI)
			ch.Models, ch.Group = "gpt-4o", "default"
			if tc.recovery {
				ch.Status = common.ChannelStatusAutoDisabled
			}
			if tc.custom {
				ch.ParamOverride = common.GetPointer(`{"messages":[{"role":"user","content":"custom health check"}]}`)
			}
			ch.ModelMapping = common.GetPointer(`{"gpt-4o":"private-alias"}`)
			ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: !tc.disabled, PassThroughBodyEnabled: tc.passthrough, SystemPrompt: "Channel instructions"})
			require.NoError(t, db.Save(&ch).Error)
			makeChannelToolCheckDue(t, &ch)

			result := testChannel(t.Context(), &ch, user.Id, "", string(tc.endpoint), tc.stream)
			require.NoError(t, result.localErr)
			require.Nil(t, result.newAPIError)
			assert.True(t, result.perfSample.Success)
			mock.mu.Lock()
			first := slices.Clone(mock.calls)
			mock.mu.Unlock()
			require.Equal(t, tc.wantTest, first)
			assertRecoveryNoWalletDebit(t, db, user, token)
			current, err := model.GetChannelById(ch.Id, true)
			require.NoError(t, err)
			if tc.wantRelay == nil {
				assert.Equal(t, ch.NextToolCheckAt, current.NextToolCheckAt, "ineligible checks leave the next opportunity available")
				return
			}
			require.Greater(t, current.NextToolCheckAt, ch.NextToolCheckAt)
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, "gpt-4o", logs[0].ModelName)
			assert.Equal(t, tc.stream, logs[0].IsStream)
			if tc.transient {
				assert.Equal(t, 35, logs[0].PromptTokens)
				assert.Equal(t, 20, logs[0].CompletionTokens)
			} else {
				assert.Equal(t, 700, logs[0].PromptTokens)
				assert.Equal(t, 50, logs[0].CompletionTokens)
			}
			assert.EqualValues(t, logs[0].CompletionTokens, result.perfSample.OutputTokens)

			body := strings.Replace(compatibilityBody, "Private question", "Private question about Paris", 1)
			if tc.stream {
				body = `{"stream":true,` + body[1:]
			}
			rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1/chat/completions", body, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), `"name":"weather"`)
			assert.Contains(t, rec.Body.String(), `"finish_reason":"tool_calls"`)
			assert.NotContains(t, rec.Body.String(), "verify_tool")

			// Even when the next opportunity arrives, a fresh strategy only needs a connectivity check.
			makeChannelToolCheckDue(t, &ch)
			again := testChannel(t.Context(), &ch, user.Id, "gpt-4o", string(tc.endpoint), tc.stream)
			require.NoError(t, again.localErr)
			require.Nil(t, again.newAPIError)
			mock.mu.Lock()
			defer mock.mu.Unlock()
			assert.Equal(t, slices.Concat(first, tc.wantRelay, []string{"hi"}), mock.calls)
			if tc.nativeResponse == "ignore" {
				require.Len(t, mock.turns, 1)
				assert.False(t, mock.turns[0].Get("tools").Exists())
				assert.Contains(t, mock.turns[0].Get("messages.0.content").String(), "weather")
			}
		})
	}
}

func TestChannelToolProbeAutomaticCheckIsolatesHealthAndStreamMode(t *testing.T) {
	db, user, _, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	previous := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = previous })
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false

	mock := &toolCompatibilityUpstream{t: t, nativeResponse: "text"}
	streamMock := &toolCompatibilityUpstream{t: t, nativeResponse: "text", stream: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		wire := gjson.ParseBytes(data)
		assert.Equal(t, "Bearer PRIVATE_B11_KEY", r.Header.Get("Authorization"))
		assert.Equal(t, "fixture-route", wire.Get("routing").String())
		assert.Equal(t, "false", wire.Get("custom_flag").Raw)
		upstream := mock
		if wire.Get("stream").Bool() {
			upstream = streamMock
		}
		if wire.Get("messages.0.content").String() == "hi" {
			assert.False(t, wire.Get("tools").Exists())
			upstream.mu.Lock()
			upstream.calls = append(upstream.calls, "hi")
			upstream.mu.Unlock()
			upstream.reply(w, "health", "Hello")
			return
		}
		assert.Equal(t, wire.Get("stream").Bool(), wire.Get("stream_options.include_usage").Bool())
		assert.Equal(t, "verify_tool", wire.Get("tools.0.function.name").String())
		r.Body = io.NopCloser(bytes.NewReader(data))
		upstream.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeOpenAI)
	ch.Models, ch.Group = "gpt-4o,unselected", "default"
	ch.ModelMapping = common.GetPointer(`{"gpt-4o":"private-alias"}`)
	ch.ParamOverride = common.GetPointer(`{"routing":"fixture-route","custom_flag":false}`)
	ch.SetSetting(dto.ChannelSettings{ToolCallCompatibilityEnabled: true})
	require.NoError(t, db.Save(&ch).Error)
	initial := testChannel(t.Context(), &ch, user.Id, "gpt-4o", "", false)
	require.NoError(t, initial.localErr)
	require.NoError(t, db.First(&ch, ch.Id).Error)
	require.Positive(t, ch.NextToolCheckAt)
	var strategies []model.ToolCompatibility
	require.NoError(t, db.Find(&strategies).Error)
	require.Empty(t, strategies, "the initial check schedules a later round")

	makeChannelToolCheckDue(t, &ch)
	// The negative threshold deterministically selects the latency branch
	// on an ordinary check, regardless of the test machine's clock speed.
	first := testChannelForHealthCheck(t.Context(), &ch, user.Id, true, -1)
	assert.Equal(t, channelTestSummary{Tested: 1, Succeeded: 1}, first)
	require.NoError(t, db.Find(&strategies).Error)
	require.Len(t, strategies, 1, "a check only learns the actual tested model")
	second := testChannelForHealthCheck(t.Context(), &ch, user.Id, false, -1)
	assert.Equal(t, channelTestSummary{Tested: 1, Failed: 1}, second, "normal latency policy resumes on the ordinary check")

	require.NoError(t, db.First(&ch, ch.Id).Error)
	earlyStream := testChannel(t.Context(), &ch, user.Id, "gpt-4o", "", true)
	require.NoError(t, earlyStream.localErr)
	require.NoError(t, db.Find(&strategies).Error)
	require.Len(t, strategies, 1, "manual and scheduled tests share one channel-wide interval")
	makeChannelToolCheckDue(t, &ch)
	stream := testChannel(t.Context(), &ch, user.Id, "gpt-4o", "", true)
	require.NoError(t, stream.localErr)
	assert.True(t, stream.perfSample.HasTtft)
	require.NoError(t, db.Find(&strategies).Error)
	require.Len(t, strategies, 2, "the stream mode requires separate evidence")
	mock.mu.Lock()
	assert.Equal(t, []string{"hi", "native probe", "hi"}, mock.calls)
	mock.mu.Unlock()
	streamMock.mu.Lock()
	defer streamMock.mu.Unlock()
	assert.Equal(t, []string{"hi", "native probe"}, streamMock.calls)
}

func TestGeminiDefaultToolCheckSharedWithNativeTraffic(t *testing.T) {
	db, user, token, _ := cancellationHostFixture(t, "openai")
	setupToolProbeBudget(t)
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	var probes, normal, actual atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		wire := gjson.ParseBytes(raw)
		assert.Contains(t, r.URL.Path, "/models/gpt-4o:generateContent")
		assert.NotEmpty(t, r.Header.Get("x-goog-api-key"))
		w.Header().Set("Content-Type", "application/json")
		part := `{"text":"ok"}`
		switch wire.Get("tools.0.functionDeclarations.0.name").Str {
		case "verify_tool":
			probes.Add(1)
			assert.Equal(t, "128", wire.Get("generationConfig.maxOutputTokens").Raw)
			nonce := wire.Get("tools.0.functionDeclarations.0.parameters.properties.key.enum.0").Str
			assert.NotEmpty(t, nonce)
			part = `{"functionCall":{"name":"verify_tool","args":{"key":"` + nonce + `"}}}`
		case "weather":
			actual.Add(1)
			part = `{"functionCall":{"name":"weather","args":{"location":"Paris"}}}`
		default:
			normal.Add(1)
			assert.Equal(t, "hi", wire.Get("contents.0.parts.0.text").Str)
		}
		_, _ = io.WriteString(w, `{"candidates":[{"content":{"role":"model","parts":[`+part+`]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":16,"candidatesTokenCount":5,"totalTokenCount":21}}`)
	}))
	t.Cleanup(server.Close)
	ch := lifecycleHostChannel(t, db, server.URL, constant.ChannelTypeGemini)
	ch.Models, ch.Group = "gpt-4o", "default"
	ch.Setting = common.GetPointer(`{"force_format":false}`)
	require.NoError(t, db.Save(&ch).Error)
	makeChannelToolCheckDue(t, &ch)
	test := testChannel(t.Context(), &ch, user.Id, "gpt-4o", string(constant.EndpointTypeGemini), false)
	require.NoError(t, test.localErr)
	require.Nil(t, test.newAPIError)
	require.True(t, test.toolCheckUsed)
	require.EqualValues(t, 1, probes.Load())
	assert.Zero(t, normal.Load())
	current, err := model.GetChannelById(ch.Id, true)
	require.NoError(t, err)
	require.Greater(t, current.NextToolCheckAt, ch.NextToolCheckAt)
	followup := testChannel(t.Context(), current, user.Id, "gpt-4o", string(constant.EndpointTypeGemini), false)
	require.NoError(t, followup.localErr)
	require.False(t, followup.toolCheckUsed)
	assert.EqualValues(t, 1, normal.Load())
	assertRecoveryNoWalletDebit(t, db, user, token)
	rec, _ := runProtocolConversionRelay(t, user, token, ch, "/v1beta/models/gpt-4o:generateContent", `{"contents":[{"role":"user","parts":[{"text":"Paris?"}]}],"tools":[{"functionDeclarations":[{"name":"weather","parameters":{"type":"OBJECT"}}]}]}`, types.RelayFormatGemini)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, "weather", gjson.Get(rec.Body.String(), "candidates.0.content.parts.0.functionCall.name").Str)
	assert.EqualValues(t, 1, actual.Load())
	assert.EqualValues(t, 1, probes.Load())
}
