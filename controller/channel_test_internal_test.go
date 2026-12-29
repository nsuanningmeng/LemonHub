package controller

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	relaytypes "github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateChannelProxy(t *testing.T) {
	tests := []struct {
		name    string
		proxy   string
		wantErr bool
	}{
		{name: "empty"},
		{name: "http", proxy: "http://proxy.example:8080"},
		{name: "https", proxy: "https://proxy.example:8443"},
		{name: "socks5", proxy: "socks5://proxy.example"},
		{name: "socks5h", proxy: "socks5h://proxy.example:1080/"},
		{name: "unsupported", proxy: "ftp://proxy.example", wantErr: true},
		{name: "path", proxy: "socks5://proxy.example:1080/path", wantErr: true},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			setting, err := common.Marshal(dto.ChannelSettings{Proxy: test.proxy})
			require.NoError(t, err)
			channel := &model.Channel{
				Type:    constant.ChannelTypeOpenAI,
				Setting: common.GetPointer(string(setting)),
			}

			err = validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "invalid channel proxy")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidateChannelRequiresNewAPIBaseURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL *string
		wantErr bool
	}{
		{name: "missing", wantErr: true},
		{name: "blank", baseURL: common.GetPointer("  "), wantErr: true},
		{name: "configured", baseURL: common.GetPointer("https://new-api.example")},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			channel := &model.Channel{
				Type:    constant.ChannelTypeNewAPI,
				BaseURL: test.baseURL,
			}

			err := validateChannel(channel, false)

			if test.wantErr {
				require.ErrorContains(t, err, "New API channel base URL cannot be empty")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestNewAPIChannelRegistration(t *testing.T) {
	apiType, ok := common.ChannelType2APIType(constant.ChannelTypeNewAPI)

	require.True(t, ok)
	assert.Equal(t, constant.APITypeNewAPI, apiType)
	assert.Equal(t, "New API", constant.GetChannelTypeName(constant.ChannelTypeNewAPI))
	require.Greater(t, len(constant.ChannelBaseURLs), constant.ChannelTypeNewAPI)
	assert.Empty(t, constant.ChannelBaseURLs[constant.ChannelTypeNewAPI])
}

func TestResponsesCompactChannelSupport(t *testing.T) {
	tests := []struct {
		name        string
		channelType int
		apiType     int
		want        bool
	}{
		{name: "OpenAI", channelType: constant.ChannelTypeOpenAI, apiType: constant.APITypeOpenAI, want: true},
		{name: "Azure", channelType: constant.ChannelTypeAzure, apiType: constant.APITypeOpenAI, want: true},
		{name: "Codex", channelType: constant.ChannelTypeCodex, apiType: constant.APITypeCodex, want: true},
		{name: "Advanced Custom", channelType: constant.ChannelTypeAdvancedCustom, apiType: constant.APITypeAdvancedCustom, want: true},
		{name: "Sub2API", channelType: constant.ChannelTypeSub2API, apiType: constant.APITypeSub2API, want: true},
		{name: "New API", channelType: constant.ChannelTypeNewAPI, apiType: constant.APITypeNewAPI, want: true},
		{name: "Anthropic", channelType: constant.ChannelTypeAnthropic, apiType: constant.APITypeAnthropic, want: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, common.SupportsResponsesCompact(test.channelType, test.apiType))
		})
	}
}

func TestMultiprotocolGatewayEndpointTypes(t *testing.T) {
	want := []constant.EndpointType{
		constant.EndpointTypeOpenAI,
		constant.EndpointTypeOpenAIResponse,
		constant.EndpointTypeOpenAIResponseCompact,
		constant.EndpointTypeAnthropic,
		constant.EndpointTypeGemini,
		constant.EndpointTypeOpenAIAlphaSearch,
	}

	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeNewAPI, "gpt-5"))
	assert.Equal(t, want, common.GetEndpointTypesByChannelType(constant.ChannelTypeSub2API, "gpt-5"))
}

func TestCopyChannelRejectsInvalidLegacyProxySettings(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	settingBytes, err := common.Marshal(dto.ChannelSettings{
		Proxy: "socks5://proxy.example/legacy-path",
	})
	require.NoError(t, err)
	setting := string(settingBytes)
	origin := &model.Channel{
		Type:    constant.ChannelTypeOpenAI,
		Name:    "legacy proxy channel",
		Key:     "test-key",
		Models:  "gpt-test",
		Group:   "default",
		Setting: &setting,
	}
	require.NoError(t, db.Create(origin).Error)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: fmt.Sprintf("%d", origin.Id)}}
	ctx.Set("id", 1)
	ctx.Set("role", common.RoleRootUser)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/copy", nil)

	CopyChannel(ctx)

	assert.Contains(t, recorder.Body.String(), "invalid channel settings")
	var channelCount int64
	require.NoError(t, db.Model(&model.Channel{}).Count(&channelCount).Error)
	assert.Equal(t, int64(1), channelCount)
}

func TestDeleteChannelResetsProxyCacheWhenPreReadFails(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	service.ResetProxyClientCache()
	t.Cleanup(service.ResetProxyClientCache)

	proxyURL := "http://proxy.example:8080"
	beforeDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: "999999"}}
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/999999", nil)

	DeleteChannel(ctx)

	assert.Contains(t, recorder.Body.String(), `"success":true`)
	afterDelete, err := service.GetHttpClientWithProxy(proxyURL)
	require.NoError(t, err)
	assert.NotSame(t, beforeDelete, afterDelete)
}

func TestDeleteChannelBatchReportsAndAuditsActualDeletedCount(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	channel := &model.Channel{Name: "existing", Key: "test-key"}
	require.NoError(t, db.Create(channel).Error)

	requestBody, err := common.Marshal(ChannelBatch{Ids: []int{channel.Id, 999999}})
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodDelete, "/api/channel/batch", bytes.NewReader(requestBody))
	ctx.Request.Header.Set("Content-Type", "application/json")

	DeleteChannelBatch(ctx)

	var response struct {
		Success bool  `json:"success"`
		Data    int64 `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.True(t, response.Success)
	assert.Equal(t, int64(1), response.Data)

	var auditLog model.Log
	require.NoError(t, db.Order("id desc").First(&auditLog).Error)
	var auditData struct {
		Operation struct {
			Params map[string]any `json:"params"`
		} `json:"op"`
	}
	require.NoError(t, common.UnmarshalJsonStr(auditLog.Other, &auditData))
	assert.Equal(t, float64(1), auditData.Operation.Params["count"])
}

func TestSettleTestQuotaUsesTieredBilling(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:   "tiered_expr",
			ExprString:    `param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`,
			ExprHash:      billingexpr.ExprHashString(`param("stream") == true ? tier("stream", p * 3) : tier("base", p * 2)`),
			GroupRatio:    1,
			EstimatedTier: "stream",
			QuotaPerUnit:  common.QuotaPerUnit,
			ExprVersion:   1,
		},
		BillingRequestInput: &billingexpr.RequestInput{
			Body: []byte(`{"stream":true}`),
		},
	}

	quota, result := settleTestQuota(&gin.Context{}, info, types.PriceData{
		ModelRatio:      1,
		CompletionRatio: 2,
	}, &dto.Usage{
		PromptTokens: 1000,
	})

	require.Equal(t, 1500, quota)
	require.NotNil(t, result)
	require.Equal(t, "stream", result.MatchedTier)
}

func TestSettleTestQuotaSaturationIsAudited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
	priceData := types.PriceData{
		UsePrice:       true,
		ModelPrice:     1e300,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}

	quota, result := settleTestQuota(&gin.Context{}, info, priceData, &dto.Usage{})
	other := buildTestLogOther(ctx, info, priceData, &dto.Usage{}, result)

	assert.Equal(t, common.MaxQuota, quota)
	require.NotNil(t, info.QuotaClamp)
	require.Equal(t, common.QuotaClampOverflow, info.QuotaClamp.Kind)
	adminInfo, ok := other["admin_info"].(map[string]interface{})
	require.True(t, ok)
	marker, ok := adminInfo["quota_saturation"].(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, common.MaxQuota, marker["clamped"])
}

func TestBuildTestLogOtherInjectsTieredInfo(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())

	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "tiered_expr",
			ExprString:  `tier("base", p * 2)`,
		},
		ChannelMeta: &relaycommon.ChannelMeta{},
	}
	priceData := types.PriceData{
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}
	usage := &dto.Usage{
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 12,
		},
	}

	requestRules := []billingexpr.RequestRuleTrace{{
		Cond:       `param("service_tier") == "fast"`,
		Multiplier: 2,
		Matched:    true,
	}}
	other := buildTestLogOther(ctx, info, priceData, usage, &billingexpr.TieredResult{
		MatchedTier:  "base",
		RequestRules: requestRules,
	})

	require.Equal(t, "tiered_expr", other["billing_mode"])
	require.Equal(t, "base", other["matched_tier"])
	require.Equal(t, requestRules, other["request_rules"])
	require.NotEmpty(t, other["expr_b64"])
}

func TestResolveChannelTestUserIDUsesRequestUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Set("id", 2)

	userID, err := resolveChannelTestUserID(ctx)

	require.NoError(t, err)
	require.Equal(t, 2, userID)
}

func TestSelectChannelsForAutomaticTestPassiveRecoveryOnlyUsesAutoDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModePassiveRecovery)

	require.Len(t, selected, 1)
	require.Equal(t, 2, selected[0].Id)
}

func TestSelectChannelsForAutomaticTestScheduledSkipsManualDisabled(t *testing.T) {
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusAutoDisabled},
		{Id: 3, Status: common.ChannelStatusManuallyDisabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeScheduledAll)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 2, selected[1].Id)
}

func TestSelectChannelsForAutomaticTestSkipsAutoTestDisabledChannels(t *testing.T) {
	autoTestDisabledSetting := `{"auto_test_disabled":true}`
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled, Setting: &autoTestDisabledSetting},
		{Id: 3, Status: common.ChannelStatusAutoDisabled, Setting: &autoTestDisabledSetting},
	}

	scheduled := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeScheduledAll)
	require.Len(t, scheduled, 1)
	require.Equal(t, 1, scheduled[0].Id)

	recovery := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModePassiveRecovery)
	require.Empty(t, recovery)
}

func TestSelectChannelsForAutomaticTestAutoBanOnlyUsesEligibleChannels(t *testing.T) {
	autoBanEnabled := 1
	autoBanDisabled := 0
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled, AutoBan: &autoBanEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled, AutoBan: &autoBanDisabled},
		{Id: 3, Status: common.ChannelStatusAutoDisabled, AutoBan: &autoBanEnabled},
		{Id: 4, Status: common.ChannelStatusManuallyDisabled, AutoBan: &autoBanEnabled},
		{Id: 5, Status: common.ChannelStatusEnabled},
	}

	selected := selectChannelsForAutomaticTest(channels, operation_setting.ChannelTestModeAutoBanOnly)

	require.Len(t, selected, 2)
	require.Equal(t, 1, selected[0].Id)
	require.Equal(t, 3, selected[1].Id)
}

func TestChannelHealthCheckCountsUnsupportedLocalErrorWithoutAutoDisablePanic(t *testing.T) {
	db := setupPerfMetricsControllerTest(t)
	originalAutomaticDisable := common.AutomaticDisableChannelEnabled
	common.AutomaticDisableChannelEnabled = true
	t.Cleanup(func() { common.AutomaticDisableChannelEnabled = originalAutomaticDisable })

	autoBan := 1
	channel := &model.Channel{
		Name:    "unsupported",
		Type:    constant.ChannelTypeMidjourney,
		Status:  common.ChannelStatusEnabled,
		AutoBan: &autoBan,
	}
	require.NoError(t, db.Create(channel).Error)

	var summary channelTestSummary
	require.NotPanics(t, func() {
		// A negative threshold guarantees the old implementation entered the
		// timeout branch and dereferenced the local-error result's nil context.
		summary = testChannelForHealthCheck(nil, channel, 1, true, -1)
	})

	assert.Equal(t, channelTestSummary{Tested: 1, Failed: 1}, summary)
}

func TestBuildChannelTestPerfSamplesTargetsEveryConfiguredModelAndGroup(t *testing.T) {
	originalWhitelist := perf_metrics_setting.GetSetting().ErrorCodeWhitelist
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"perf_metrics_setting.error_code_whitelist": originalWhitelist,
		}))
	})
	const (
		firstModel  = "zz-channel-test-health-model-a"
		secondModel = "zz-channel-test-health-model-b"
		probeModel  = "zz-channel-test-health-probe"
		firstGroup  = "Gemini"
		secondGroup = "Gemini混合"
	)
	channel := &model.Channel{
		Id:     41,
		Status: common.ChannelStatusEnabled,
		Models: firstModel + ", " + secondModel + ", " + secondModel + ", ",
		Group:  firstGroup + ", " + secondGroup + ", , " + secondGroup + ", ",
	}
	for _, tc := range []struct {
		name       string
		whitelist  string
		statusCode int
		success    bool
	}{
		{name: "successful probe", whitelist: "429,500-503", success: true},
		{name: "listed status", whitelist: "429,500-503", statusCode: 429},
		{name: "range start", whitelist: "429,500-503", statusCode: 500},
		{name: "range middle", whitelist: "429,500-503", statusCode: 502},
		{name: "range end", whitelist: "429,500-503", statusCode: 503},
		{name: "unlisted client error", whitelist: "429,500-503", statusCode: 400, success: true},
		{name: "unlisted health check timeout", whitelist: "429,500-503", statusCode: 408, success: true},
		{name: "listed health check timeout", whitelist: "408,429,500-503", statusCode: 408},
		{name: "below range", whitelist: "429,500-503", statusCode: 499, success: true},
		{name: "above range", whitelist: "429,500-503", statusCode: 504, success: true},
		{name: "empty whitelist counts all errors", statusCode: 400},
		{name: "blank whitelist counts all errors", whitelist: "  ", statusCode: 400},
		{name: "invalid legacy whitelist counts errors", whitelist: "invalid", statusCode: 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
				"perf_metrics_setting.error_code_whitelist": tc.whitelist,
			}))
			var finalError *relaytypes.NewAPIError
			if tc.statusCode != 0 {
				finalError = relaytypes.NewErrorWithStatusCode(fmt.Errorf("probe failed"), relaytypes.ErrorCodeBadResponse, tc.statusCode)
			}
			samples := buildChannelTestPerfSamples(channel, testResult{
				perfModel: probeModel,
				perfGroup: "default",
			}, 240, finalError)

			require.Equal(t, []perfmetrics.Sample{
				{ChannelID: 41, Model: firstModel, Group: firstGroup, LatencyMs: 240, Success: tc.success},
				{ChannelID: 41, Model: firstModel, Group: secondGroup, LatencyMs: 240, Success: tc.success},
				{ChannelID: 41, Model: secondModel, Group: firstGroup, LatencyMs: 240, Success: tc.success},
				{ChannelID: 41, Model: secondModel, Group: secondGroup, LatencyMs: 240, Success: tc.success},
			}, samples)
		})
	}
}

func TestBuildChannelTestPerfSamplesHandlesLegacyConfigurationAndUninitializedRelay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		channel *model.Channel
		result  testResult
		want    []perfmetrics.Sample
	}{
		{
			name:    "legacy channel without configured groups uses resolved group",
			channel: &model.Channel{Id: 41, Status: common.ChannelStatusEnabled, Models: "model-a", Group: " , "},
			result:  testResult{perfModel: "probe", perfGroup: " vip "},
			want:    []perfmetrics.Sample{{ChannelID: 41, Model: "model-a", Group: "vip", LatencyMs: 240, Success: true}},
		},
		{
			name:    "legacy channel without models uses probe for every configured group",
			channel: &model.Channel{Id: 41, Status: common.ChannelStatusEnabled, Models: " , ", Group: "Gemini,Gemini混合"},
			result:  testResult{perfModel: " probe ", perfGroup: "default"},
			want: []perfmetrics.Sample{
				{ChannelID: 41, Model: "probe", Group: "Gemini", LatencyMs: 240, Success: true},
				{ChannelID: 41, Model: "probe", Group: "Gemini混合", LatencyMs: 240, Success: true},
			},
		},
		{
			name:    "error before relay initialization does not create samples",
			channel: &model.Channel{Id: 41, Status: common.ChannelStatusEnabled, Models: "model-a", Group: "Gemini"},
			result:  testResult{},
		},
		{
			name:   "missing channel does not create samples",
			result: testResult{perfModel: "probe", perfGroup: "default"},
		},
		{
			name:    "manually disabled channel does not create samples",
			channel: &model.Channel{Id: 41, Status: common.ChannelStatusManuallyDisabled, Models: "probe", Group: "Gemini"},
			result:  testResult{perfModel: "probe", perfGroup: "default"},
		},
		{
			name:    "auto disabled recovery probe does not create samples",
			channel: &model.Channel{Id: 41, Status: common.ChannelStatusAutoDisabled, Models: "probe", Group: "Gemini"},
			result:  testResult{perfModel: "probe", perfGroup: "default"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, buildChannelTestPerfSamples(tc.channel, tc.result, 240, nil))
		})
	}
}

func TestBuildChannelTestPerfSamplesUsesMeasurementsOnlyForProbedModel(t *testing.T) {
	originalWhitelist := perf_metrics_setting.GetSetting().ErrorCodeWhitelist
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.error_code_whitelist": "408,500-503"}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{"perf_metrics_setting.error_code_whitelist": originalWhitelist}))
	})
	channel := &model.Channel{Id: 42, Status: common.ChannelStatusEnabled, Models: "probe,other", Group: "Gemini,Gemini混合"}
	for _, tc := range []struct {
		name       string
		measured   perfmetrics.Sample
		probeError *relaytypes.NewAPIError
		finalError *relaytypes.NewAPIError
		want       perfmetrics.Sample
	}{
		{
			name:     "streaming response records throughput and first response",
			measured: perfmetrics.Sample{TtftMs: 150, HasTtft: true, OutputTokens: 30, GenerationMs: 600},
			want:     perfmetrics.Sample{TtftMs: 150, HasTtft: true, OutputTokens: 30, GenerationMs: 600, Success: true},
		},
		{
			name:     "nonstream response records throughput without fabricated first response",
			measured: perfmetrics.Sample{OutputTokens: 30, GenerationMs: 750},
			want:     perfmetrics.Sample{OutputTokens: 30, GenerationMs: 750, Success: true},
		},
		{
			name:       "unlisted error counts as healthy but has no speed measurement",
			measured:   perfmetrics.Sample{TtftMs: 150, HasTtft: true, OutputTokens: 30, GenerationMs: 600},
			probeError: relaytypes.NewErrorWithStatusCode(fmt.Errorf("bad request"), relaytypes.ErrorCodeBadResponse, 400),
			finalError: relaytypes.NewErrorWithStatusCode(fmt.Errorf("bad request"), relaytypes.ErrorCodeBadResponse, 400),
			want:       perfmetrics.Sample{Success: true},
		},
		{
			name:       "slow completed response retains measurements despite health threshold failure",
			measured:   perfmetrics.Sample{TtftMs: 150, HasTtft: true, OutputTokens: 30, GenerationMs: 600},
			finalError: relaytypes.NewErrorWithStatusCode(fmt.Errorf("slow response"), relaytypes.ErrorCodeChannelResponseTimeExceeded, 408),
			want:       perfmetrics.Sample{TtftMs: 150, HasTtft: true, OutputTokens: 30, GenerationMs: 600},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			samples := buildChannelTestPerfSamples(channel, testResult{
				perfModel: "probe", perfGroup: "default", perfSample: tc.measured, newAPIError: tc.probeError,
			}, 750, tc.finalError)
			require.Len(t, samples, 4)
			for index, group := range []string{"Gemini", "Gemini混合"} {
				want := tc.want
				want.ChannelID, want.Model, want.Group, want.LatencyMs = 42, "probe", group, 750
				assert.Equal(t, want, samples[index])
				assert.Equal(t, perfmetrics.Sample{ChannelID: 42, Model: "other", Group: group, LatencyMs: 750, Success: tc.want.Success}, samples[index+2])
			}
		})
	}
}

func TestChannelHealthCheckSkipsChannelDisabledAfterBatchSnapshot(t *testing.T) {
	db := setupPerfMetricsControllerTest(t)
	channel := &model.Channel{Name: "queued channel", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(channel).Error)
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", channel.Id).Update("status", common.ChannelStatusManuallyDisabled).Error)

	assert.Equal(t, channelTestSummary{}, testChannelForHealthCheck(context.Background(), channel, 1, true, 1000))
}

func TestRunChannelTestWorkersHonorsConfiguredConcurrency(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	release := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	progress := make([]int, 0, len(channels)+1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			context.Background(),
			channels,
			2,
			func(_ context.Context, _ *model.Channel) channelTestSummary {
				current := active.Add(1)
				defer active.Add(-1)
				for {
					observed := maxActive.Load()
					if current <= observed || maxActive.CompareAndSwap(observed, current) {
						break
					}
				}
				started <- struct{}{}
				<-release
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	select {
	case <-started:
		t.Fatal("started more channel tests than the configured concurrency")
	default:
	}
	close(release)

	summary := <-summaryResult

	assert.Equal(t, int32(2), maxActive.Load())
	assert.Equal(t, channelTestSummary{Tested: 4, Succeeded: 4}, summary)
	assert.Equal(t, []int{0, 1, 2, 3, 4}, progress)
}

func TestRunChannelTestWorkersStopsAfterCancellation(t *testing.T) {
	originalInterval := common.RequestInterval
	common.RequestInterval = 0
	t.Cleanup(func() { common.RequestInterval = originalInterval })

	ctx, cancel := context.WithCancel(context.Background())
	channels := []*model.Channel{
		{Id: 1, Status: common.ChannelStatusEnabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
	}
	started := make(chan struct{}, len(channels))
	progress := make([]int, 0, 1)
	summaryResult := make(chan channelTestSummary, 1)

	go func() {
		summaryResult <- runChannelTestWorkers(
			ctx,
			channels,
			2,
			func(ctx context.Context, _ *model.Channel) channelTestSummary {
				started <- struct{}{}
				<-ctx.Done()
				return channelTestSummary{Tested: 1, Succeeded: 1}
			},
			func(processed, _ int) {
				progress = append(progress, processed)
			},
		)
	}()

	<-started
	<-started
	cancel()

	summary := <-summaryResult

	select {
	case <-started:
		t.Fatal("started another channel test after cancellation")
	default:
	}
	assert.Equal(t, channelTestSummary{Tested: 2, Succeeded: 2}, summary)
	assert.Equal(t, []int{0}, progress)
}

func TestTestAllChannelsRejectsExistingActiveTask(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.SystemTaskLock{}))

	existing, err := model.CreateSystemTask(model.SystemTaskTypeChannelTest, nil, nil)
	require.NoError(t, err)

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/test", nil)

	TestAllChannels(ctx)

	require.Equal(t, http.StatusConflict, recorder.Code)
	require.Contains(t, recorder.Body.String(), existing.TaskID)
	require.Contains(t, recorder.Body.String(), "已有通道测试任务正在运行或等待中")
}
