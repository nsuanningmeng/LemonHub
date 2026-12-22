package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreWssConsumeQuotaKeepsSelectedRateAfterGroupRename(t *testing.T) {
	previousModels := ratio_setting.ModelRatio2JSONString()
	previousGroups := ratio_setting.GroupRatio2JSONString()
	previousOverrides := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModels))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(previousGroups))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(previousOverrides))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"realtime-test":1}`))
	for _, tc := range []struct {
		name      string
		userGroup string
		auto      bool
		wantDebit int
	}{
		{"base rate", "default", false, 30},
		{"automatic group with special rate", "member", true, 20},
		{"explicit zero override", "free", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			seedUser(t, 1, 1000)
			seedToken(t, 2, 1, "realtime-key", 1000)
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"old":0.3}`))
			require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"member":{"old":0.2},"free":{"old":0}}`))
			ctx := taskBillingTestContext()
			if tc.auto {
				common.SetContextKey(ctx, constant.ContextKeyAutoGroup, "old")
			}
			info := &relaycommon.RelayInfo{
				UserId: 1, TokenId: 2, TokenKey: "realtime-key", OriginModelName: "realtime-test",
				UserGroup: tc.userGroup, UsingGroup: "old",
				PriceData: types.PriceData{
					ModelRatio:     1,
					GroupRatioInfo: types.GroupRatioInfo{GroupRatio: GetUserGroupRatio(tc.userGroup, "old")},
				},
			}
			usage := &dto.RealtimeUsage{
				TotalTokens: 100, InputTokens: 100, InputTokenDetails: dto.InputTokenDetails{TextTokens: 100},
			}
			require.NoError(t, PreWssConsumeQuota(ctx, info, usage))
			assert.Equal(t, 1000-tc.wantDebit, getUserQuota(t, 1))

			// The same connection receives another event after the old keys disappear.
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"new":0.3}`))
			require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"member":{"new":0.2},"free":{"new":0}}`))
			require.NoError(t, PreWssConsumeQuota(ctx, info, usage))
			assert.Equal(t, 1000-2*tc.wantDebit, getUserQuota(t, 1))
			assert.Equal(t, 1000-2*tc.wantDebit, getTokenRemainQuota(t, 2))
		})
	}
}

func TestRealtimeSessionSettlesCumulativeUsageOnce(t *testing.T) {
	previousModels := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousModels)) })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"realtime-test":1}`))
	usage := &dto.RealtimeUsage{
		InputTokens: 30, TotalTokens: 30, InputTokenDetails: dto.InputTokenDetails{TextTokens: 30},
	}
	price := types.PriceData{ModelRatio: 1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}

	t.Run("wallet reserves only the difference", func(t *testing.T) {
		truncate(t)
		t.Setenv("LOG_SQL_DSN", "")
		previousLogDB := model.LOG_DB
		require.NoError(t, model.InitLogDB())
		t.Cleanup(func() { model.LOG_DB = previousLogDB })
		seedUser(t, 1, 1000)
		seedToken(t, 2, 1, "realtime-key", 1000)
		seedChannel(t, 3)
		ctx := taskBillingTestContext()
		info := &relaycommon.RelayInfo{
			UserId: 1, TokenId: 2, TokenKey: "realtime-key", OriginModelName: "realtime-test",
			ForcePreConsume: true, UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
			PriceData: price, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 3},
		}
		require.Nil(t, PreConsumeBilling(ctx, 10, info))
		require.NoError(t, PreWssConsumeQuota(ctx, info, usage))
		assert.Equal(t, 970, getUserQuota(t, 1))
		PostWssConsumeQuota(ctx, info, info.OriginModelName, usage, "")
		assert.Equal(t, 970, getUserQuota(t, 1))
		assert.Equal(t, 970, getTokenRemainQuota(t, 2))
		assert.Equal(t, 30, getTokenUsedQuota(t, 2))
	})

	t.Run("subscription refunds the unused part of the original hold", func(t *testing.T) {
		f := newSubscriptionSessionFixture(t, "subscription_only", 200, true)
		seedChannel(t, 3)
		f.info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 3}
		f.info.OriginModelName = "realtime-test"
		f.info.PriceData = price
		require.NoError(t, PreWssConsumeQuota(f.ctx, f.info, usage))
		assertSubscriptionSessionBalances(t, f, 60, 1000, 940, 60)
		PostWssConsumeQuota(f.ctx, f.info, f.info.OriginModelName, usage, "")
		assertSubscriptionSessionBalances(t, f, 30, 1000, 970, 30)
	})
}
