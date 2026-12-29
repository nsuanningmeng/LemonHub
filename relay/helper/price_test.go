package helper

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelPriceHelperRejectsOverflowingCacheLifetimeRatio(t *testing.T) {
	savedModels := ratio_setting.ModelRatio2JSONString()
	savedCache := ratio_setting.CreateCacheRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedModels))
		require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(savedCache))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"cache-lifetime-overflow-review":1}`))
	require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(`{"cache-lifetime-overflow-review":9e307}`))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "cache-lifetime-overflow-review", UsingGroup: "default", UserGroup: "default"}
	_, err := ModelPriceHelper(ctx, info, 1, &types.TokenCountMeta{})
	require.ErrorContains(t, err, "cache creation lifetime ratio")

	require.NoError(t, ratio_setting.UpdateCreateCacheRatioByJSONString(`{"cache-lifetime-overflow-review":9e306}`))
	price, err := ModelPriceHelper(ctx, info, 1, &types.TokenCountMeta{})
	require.NoError(t, err)
	assert.False(t, math.IsInf(price.CacheCreation12hRatio, 0))
	assert.Equal(t, 1.8e307, price.CacheCreation12hRatio)
}

func TestHandleGroupRatioUsesSelectedAutoGroup(t *testing.T) {
	gin.SetMode(gin.TestMode)

	savedGroupRatios := ratio_setting.GroupRatio2JSONString()
	savedGroupGroupRatios := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(savedGroupRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(savedGroupGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"groupA":1,"groupB":2.5}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	common.SetContextKey(ctx, constant.ContextKeyAutoGroup, "groupB")
	info := &relaycommon.RelayInfo{
		UserGroup:  "groupA",
		UsingGroup: "groupA",
	}

	groupRatioInfo := HandleGroupRatio(ctx, info)

	assert.Equal(t, "groupB", info.UsingGroup)
	assert.Equal(t, 2.5, groupRatioInfo.GroupRatio)
}

func TestModelPriceHelperTieredUsesPreloadedRequestInput(t *testing.T) {
	gin.SetMode(gin.TestMode)

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"tiered-test-model":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"tiered-test-model":"param(\"stream\") == true ? tier(\"stream\", p * 3) : tier(\"base\", p * 2)"}`,
	}))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPost, "/api/channel/test/1", nil)
	req.Body = nil
	req.ContentLength = 0
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Set("group", "default")

	info := &relaycommon.RelayInfo{
		OriginModelName: "tiered-test-model",
		UserGroup:       "default",
		UsingGroup:      "default",
		RequestHeaders:  map[string]string{"Content-Type": "application/json"},
		BillingRequestInput: &billingexpr.RequestInput{
			Headers: map[string]string{"Content-Type": "application/json"},
			Body:    []byte(`{"stream":true}`),
		},
	}

	priceData, err := ModelPriceHelper(ctx, info, 1000, &types.TokenCountMeta{
		BillingRatios: map[string]float64{"n": 3},
	})
	require.NoError(t, err)
	require.Equal(t, 1500, priceData.QuotaToPreConsume)
	require.NotNil(t, info.TieredBillingSnapshot)
	require.Equal(t, "stream", info.TieredBillingSnapshot.EstimatedTier)
	require.Equal(t, billing_setting.BillingModeTieredExpr, info.TieredBillingSnapshot.BillingMode)
	require.Equal(t, common.QuotaPerUnit, info.TieredBillingSnapshot.QuotaPerUnit)
}

func TestModelPriceHelperTieredPreConsumeMaxTokensFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"tiered-fallback-model":"tiered_expr"}`,
		"billing_setting.billing_expr":    `{"tiered-fallback-model":"tier(\"base\", p * 3 + c * 15)"}`,
		"group_ratio_setting.group_ratio": `{"default":1,"free":0}`,
	}))

	const promptTokens = 1000

	cases := []struct {
		name      string
		group     string
		maxTokens int
		expected  int
	}{
		{
			// max_tokens omitted in a paid group -> fall back to 8192 completion tokens.
			// p*3 + c*15 = 1000*3 + 8192*15 = 125880 -> /1e6 * 500000 = 62940
			name:      "non-free group falls back to 8192 completion tokens",
			group:     "default",
			maxTokens: 0,
			expected:  62940,
		},
		{
			// explicit max_tokens is used verbatim, no fallback.
			// 1000*3 + 100*15 = 4500 -> /1e6 * 500000 = 2250
			name:      "explicit max_tokens is used verbatim",
			group:     "default",
			maxTokens: 100,
			expected:  2250,
		},
		{
			// free group (ratio 0) stays zero; fallback is gated on non-zero group ratio.
			name:      "free group stays zero without fallback",
			group:     "free",
			maxTokens: 0,
			expected:  0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			req.Header.Set("Content-Type", "application/json")
			ctx.Request = req
			ctx.Set("group", tc.group)

			info := &relaycommon.RelayInfo{
				OriginModelName: "tiered-fallback-model",
				UserGroup:       tc.group,
				UsingGroup:      tc.group,
				RequestHeaders:  map[string]string{"Content-Type": "application/json"},
				BillingRequestInput: &billingexpr.RequestInput{
					Headers: map[string]string{"Content-Type": "application/json"},
					Body:    []byte(`{}`),
				},
			}

			priceData, err := ModelPriceHelper(ctx, info, promptTokens, &types.TokenCountMeta{MaxTokens: tc.maxTokens})
			require.NoError(t, err)
			require.Equal(t, tc.expected, priceData.QuotaToPreConsume)
		})
	}
}

func TestModelPriceHelperTieredRejectsPreConsumeOverflow(t *testing.T) {
	gin.SetMode(gin.TestMode)

	saved := map[string]string{}
	require.NoError(t, config.GlobalConfig.SaveToDB(func(key, value string) error {
		saved[key] = value
		return nil
	}))
	t.Cleanup(func() {
		require.NoError(t, config.GlobalConfig.LoadFromDB(saved))
	})

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode":    `{"tiered-overflow-model":"tiered_expr"}`,
		"billing_setting.billing_expr":    `{"tiered-overflow-model":"tier(\"overflow\", p * 1000000000000000)"}`,
		"group_ratio_setting.group_ratio": `{"default":1}`,
	}))

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	ctx.Set("group", "default")
	info := &relaycommon.RelayInfo{
		OriginModelName: "tiered-overflow-model",
		UserGroup:       "default",
		UsingGroup:      "default",
		BillingRequestInput: &billingexpr.RequestInput{
			Body: []byte(`{}`),
		},
	}

	_, err := ModelPriceHelper(ctx, info, 1000, &types.TokenCountMeta{})

	var clamp *common.QuotaClamp
	require.ErrorAs(t, err, &clamp)
	require.Equal(t, "QuotaRound", clamp.Op)
	require.Equal(t, common.QuotaClampOverflow, clamp.Kind)
}

func TestModelPriceHelperRequestBillingRatiosOnlyApplyToFixedPrice(t *testing.T) {
	gin.SetMode(gin.TestMode)
	savedModelPrices := ratio_setting.ModelPrice2JSONString()
	savedModelRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedModelPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedModelRatios))
	})

	modelPrices, err := common.Marshal(map[string]float64{
		"fixed-image-price":      0.04,
		"fractional-image-price": 0.0000012,
		"overflow-image-price":   float64(common.MaxQuota) / common.QuotaPerUnit / 2,
	})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(string(modelPrices)))
	modelRatios, err := common.Marshal(map[string]float64{"ratio-image-price": 15})
	require.NoError(t, err)
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(string(modelRatios)))

	tests := []struct {
		name           string
		model          string
		wantQuota      int
		wantUsePrice   bool
		wantImageCount bool
	}{
		{
			name:           "fixed price applies image count",
			model:          "fixed-image-price",
			wantQuota:      180000,
			wantUsePrice:   true,
			wantImageCount: true,
		},
		{
			name:         "ratio price ignores request billing ratios",
			model:        "ratio-image-price",
			wantQuota:    15000,
			wantUsePrice: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Set("group", "default")
			info := &relaycommon.RelayInfo{
				OriginModelName: tt.model,
				UserGroup:       "default",
				UsingGroup:      "default",
			}
			meta := &types.TokenCountMeta{
				ImagePriceRatio: 3,
				BillingRatios:   map[string]float64{"n": 3},
			}

			priceData, err := ModelPriceHelper(ctx, info, 1000, meta)

			require.NoError(t, err)
			require.Equal(t, tt.wantQuota, priceData.QuotaToPreConsume)
			require.Equal(t, tt.wantUsePrice, priceData.UsePrice)
			require.Equal(t, tt.wantImageCount, priceData.HasOtherRatio("n"))
			require.Equal(t, priceData.OtherRatios(), info.PriceData.OtherRatios())
		})
	}

	newInfo := func(model string) (*gin.Context, *relaycommon.RelayInfo) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Set("group", "default")
		return ctx, &relaycommon.RelayInfo{
			OriginModelName: model,
			UserGroup:       "default",
			UsingGroup:      "default",
		}
	}
	meta := &types.TokenCountMeta{BillingRatios: map[string]float64{"n": 3}}

	ctx, info := newInfo("fractional-image-price")
	priceData, err := ModelPriceHelper(ctx, info, 0, meta)
	require.NoError(t, err)
	// 0.0000012 * 500000 * 3 = 1.8, then truncate once to 1.
	require.Equal(t, 1, priceData.QuotaToPreConsume)

	ctx, info = newInfo("overflow-image-price")
	_, err = ModelPriceHelper(ctx, info, 0, meta)
	var clamp *common.QuotaClamp
	require.ErrorAs(t, err, &clamp)
	require.Equal(t, "QuotaFromFloat", clamp.Op)
	require.Equal(t, common.QuotaClampOverflow, clamp.Kind)
	require.Nil(t, info.Billing)
}

func TestDeepSeekToolsPricePreservesOperatorOverrides(t *testing.T) {
	savedPrices := ratio_setting.ModelPrice2JSONString()
	savedRatios := ratio_setting.GroupRatio2JSONString()
	savedGroupRatios := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedPrices))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(savedRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(savedGroupRatios))
	})
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	for _, tc := range []struct {
		name, prices string
		wantPrice    float64
		wantQuota    int
	}{
		{"older price map", `{}`, 0.00075, 375},
		{"explicit free", `{"deepseek-search":0,"deepseek-fetch":0}`, 0, 0},
		{"operator price", `{"deepseek-search":0.002,"deepseek-fetch":0.002}`, 0.002, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(tc.prices))
			for _, name := range []string{constant.DeepSeekSearchModel, constant.DeepSeekFetchModel} {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				info := &relaycommon.RelayInfo{OriginModelName: name, RelayFormat: types.RelayFormatDeepSeekTools, UsingGroup: "default", UserGroup: "default"}
				price, err := ModelPriceHelper(ctx, info, 0, &types.TokenCountMeta{})
				require.NoError(t, err)
				assert.True(t, price.UsePrice)
				assert.Equal(t, tc.wantPrice, price.ModelPrice)
				assert.Equal(t, tc.wantQuota, price.QuotaToPreConsume)
			}
		})
	}
}

func TestModelPriceHelperPerCallCapturesVideoOutputRatio(t *testing.T) {
	models, outputs := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(models))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(outputs))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"video-token-fixture":0.5}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"video-token-fixture":140.25}`))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "video-token-fixture", UsingGroup: "default", UserGroup: "default"}
	price, err := ModelPriceHelperPerCall(ctx, info)
	require.NoError(t, err)
	assert.False(t, price.UsePrice)
	assert.Equal(t, 0.5, price.ModelRatio)
	assert.Equal(t, 140.25, price.CompletionRatio)
}

func TestModelPriceHelperHoldsDeclaredOutputAtCompletionPrice(t *testing.T) {
	input := ratio_setting.ModelRatio2JSONString()
	output := ratio_setting.CompletionRatio2JSONString()
	groups := ratio_setting.GroupRatio2JSONString()
	oldMinimum := common.PreConsumedQuota
	t.Cleanup(func() {
		common.PreConsumedQuota = oldMinimum
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(input))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(output))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(groups))
	})
	common.PreConsumedQuota = 500
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"output-budget-test":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"output-budget-test":5}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"budget":1.5,"free":0}`))

	for _, tc := range []struct {
		name   string
		format types.RelayFormat
		group  string
		limit  int
		want   int
	}{
		{"chat", types.RelayFormatOpenAI, "budget", 8000, 121500},
		{"messages", types.RelayFormatClaude, "budget", 8000, 121500},
		{"responses", types.RelayFormatOpenAIResponses, "budget", 8000, 121500},
		{"gemini", types.RelayFormatGemini, "budget", 8000, 121500},
		{"free", types.RelayFormatOpenAI, "free", 8000, 0},
		{"image estimate is not a text limit", types.RelayFormatOpenAIImage, "budget", 1584, 6252},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{OriginModelName: "output-budget-test", RelayFormat: tc.format, UsingGroup: tc.group, UserGroup: "default"}
			price, err := ModelPriceHelper(ctx, info, 70, &types.TokenCountMeta{MaxTokens: tc.limit})
			require.NoError(t, err)
			assert.Equal(t, tc.want, price.QuotaToPreConsume)
		})
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	info := &relaycommon.RelayInfo{OriginModelName: "output-budget-test", RelayFormat: types.RelayFormatOpenAI, UsingGroup: "budget", UserGroup: "default"}
	_, err := ModelPriceHelper(ctx, info, 70, &types.TokenCountMeta{MaxTokens: math.MaxInt32 / 10})
	assert.Error(t, err)
	_, err = ModelPriceHelper(ctx, info, 70, &types.TokenCountMeta{MaxTokens: -1})
	assert.Error(t, err)
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"output-budget-test":-1}`))
	_, err = ModelPriceHelper(ctx, info, 70, &types.TokenCountMeta{MaxTokens: 10})
	assert.Error(t, err)
}

func TestModelPriceHelperMultiCandidateBudget(t *testing.T) {
	input, output := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	oldMinimum := common.PreConsumedQuota
	t.Cleanup(func() {
		common.PreConsumedQuota = oldMinimum
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(input))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(output))
	})
	common.PreConsumedQuota = 500
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"candidate-budget":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"candidate-budget":5}`))

	for _, tc := range []struct {
		name    string
		request dto.Request
		output  int
	}{
		{"chat", &dto.GeneralOpenAIRequest{MaxCompletionTokens: common.GetPointer(uint(1000)), N: common.GetPointer(4)}, 4000},
		{"gemini", &dto.GeminiChatRequest{GenerationConfig: dto.GeminiChatGenerationConfig{MaxOutputTokens: common.GetPointer(uint(1000)), CandidateCount: common.GetPointer(4)}}, 4000},
		{"omitted limit", &dto.GeneralOpenAIRequest{N: common.GetPointer(4)}, 0},
		{"explicit zero limit", &dto.GeneralOpenAIRequest{MaxTokens: common.GetPointer(uint(0)), N: common.GetPointer(4)}, 0},
		{"zero count", &dto.GeneralOpenAIRequest{MaxTokens: common.GetPointer(uint(1000)), N: common.GetPointer(0)}, 1000},
		{"negative count", &dto.GeneralOpenAIRequest{MaxTokens: common.GetPointer(uint(1000)), N: common.GetPointer(-1)}, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info, _ := setupBillingExprBodyTest(t, `tier("base", p*2 + c*4)`, `{}`)
			info.Request = tc.request
			info.RelayFormat = types.RelayFormatOpenAI
			if _, ok := tc.request.(*dto.GeminiChatRequest); ok {
				info.RelayFormat = types.RelayFormatGemini
			}
			meta := tc.request.GetTokenCountMeta()
			original := meta.MaxTokens
			// The tiered estimator counts the prompt once and uses its existing
			// fallback if no positive per-candidate limit was supplied.
			price, err := ModelPriceHelper(ctx, info, 70, meta)
			require.NoError(t, err)
			estimated := tc.output
			if estimated == 0 {
				estimated = defaultTieredPreConsumeMaxTokens
			}
			require.NotNil(t, info.TieredBillingSnapshot)
			assert.Equal(t, estimated, info.TieredBillingSnapshot.EstimatedCompletionTokens)
			assert.Equal(t, 70+estimated*2, price.QuotaToPreConsume)

			info.OriginModelName = "candidate-budget"
			price, err = ModelPriceHelper(ctx, info, 70, meta)
			require.NoError(t, err)
			assert.Equal(t, (500+tc.output*5)*2, price.QuotaToPreConsume)
			assert.Equal(t, original, meta.MaxTokens)
		})
	}
}

func TestModelPriceHelperRejectsCandidateOverflow(t *testing.T) {
	ctx, info, _ := setupBillingExprBodyTest(t, `tier("base", 1)`, `{}`)
	info.RelayFormat = types.RelayFormatOpenAI
	info.Request = &dto.GeneralOpenAIRequest{MaxTokens: common.GetPointer(uint(2)), N: common.GetPointer(math.MaxInt)}
	_, err := ModelPriceHelper(ctx, info, 10, info.Request.GetTokenCountMeta())
	require.ErrorContains(t, err, "output budget")
	assert.Nil(t, info.TieredBillingSnapshot)
}
