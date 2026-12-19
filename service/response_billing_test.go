package service

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newResponseWallet(t *testing.T) *relaycommon.RelayInfo {
	t.Helper()
	truncate(t)
	resetShutdownRefundFailures(t)
	const id = 7331
	seedUser(t, id, 500)
	seedToken(t, id, id, "response-wallet", 500)
	seedChannel(t, id)
	info := &relaycommon.RelayInfo{UserId: id, TokenId: id, TokenKey: "response-wallet", ForcePreConsume: true, UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id}, StartTime: time.Now(), RelayFormat: types.RelayFormatOpenAI, OriginModelName: "test-model",
		PriceData: hosttypes.PriceData{ModelRatio: 1, CompletionRatio: 1, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}}
	require.Nil(t, PreConsumeBilling(taskBillingTestContext(), 100, info))
	return info
}

func TestResponseSettlementAfterRefundIsRejected(t *testing.T) {
	info := newResponseWallet(t)
	ctx := taskBillingTestContext()
	info.Billing.Refund(ctx)
	require.NoError(t, WaitBillingRefunds(context.Background()))
	require.Error(t, info.Billing.Settle(20))
	assert.Equal(t, 500, getUserQuota(t, info.UserId))
	assert.Equal(t, 500, getTokenRemainQuota(t, info.TokenId))
	assert.Zero(t, getTokenUsedQuota(t, info.TokenId))
}

func TestResponseRefundAndSettlementHaveOneWinner(t *testing.T) {
	info := newResponseWallet(t)
	ctx := taskBillingTestContext()
	start := make(chan struct{})
	var workers sync.WaitGroup
	var settled error
	workers.Add(2)
	go func() { defer workers.Done(); <-start; settled = info.Billing.Settle(20) }()
	go func() { defer workers.Done(); <-start; info.Billing.Refund(ctx) }()
	close(start)
	workers.Wait()
	require.NoError(t, WaitBillingRefunds(context.Background()))
	paid := 0
	if settled == nil {
		paid = 20
	}
	assert.Equal(t, 500-paid, getUserQuota(t, info.UserId))
	assert.Equal(t, 500-paid, getTokenRemainQuota(t, info.TokenId))
	assert.Equal(t, paid, getTokenUsedQuota(t, info.TokenId))
}

func TestResponseSettlementAccountsOnce(t *testing.T) {
	info := newResponseWallet(t)
	ctx := taskBillingTestContext()
	usage := &dto.Usage{PromptTokens: 16, CompletionTokens: 4, TotalTokens: 20}
	PostTextConsumeQuota(ctx, info, usage, nil)
	PostTextConsumeQuota(ctx, info, usage, nil)
	info.Billing.Refund(ctx)
	require.NoError(t, WaitBillingRefunds(context.Background()))
	require.NoError(t, info.Billing.Settle(20))
	assert.Error(t, info.Billing.Settle(21))
	var user model.User
	require.NoError(t, model.DB.First(&user, info.UserId).Error)
	assert.Equal(t, 480, user.Quota)
	assert.Equal(t, 20, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	assert.Equal(t, 480, getTokenRemainQuota(t, info.TokenId))
	assert.Equal(t, 20, getTokenUsedQuota(t, info.TokenId))
	assert.EqualValues(t, 20, getChannelUsedQuota(t, info.ChannelId))
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("user_id = ? AND type = ?", info.UserId, model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 20, logs[0].Quota)
}

func TestResponseRefundTokenFailureRollsBackWallet(t *testing.T) {
	info := newResponseWallet(t)
	require.NoError(t, model.DB.Exec("CREATE TRIGGER reject_response_refund BEFORE UPDATE ON tokens WHEN OLD.id=7331 BEGIN SELECT RAISE(ABORT, 'forced token error'); END;").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS reject_response_refund").Error) })
	info.Billing.Refund(taskBillingTestContext())
	require.ErrorIs(t, WaitBillingRefunds(context.Background()), ErrBillingRefundsFailed)
	assert.Equal(t, 400, getUserQuota(t, info.UserId))
	assert.Equal(t, 400, getTokenRemainQuota(t, info.TokenId))
	assert.Equal(t, 100, getTokenUsedQuota(t, info.TokenId))
}

func TestResponseNoDeliveryIgnoresEstimatesAndFlatPriceInBatchMode(t *testing.T) {
	for _, trusted := range []bool{false, true} {
		t.Run(map[bool]string{true: "trusted", false: "held"}[trusted], func(t *testing.T) {
			truncate(t)
			resetShutdownRefundFailures(t)
			oldBatch := common.BatchUpdateEnabled
			common.BatchUpdateEnabled = true
			t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
			const id = 7332
			balance := common.GetTrustQuota() + 100
			seedUser(t, id, balance)
			seedToken(t, id, id, "response-batch", 0)
			seedChannel(t, id)
			require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", id).Update("unlimited_quota", true).Error)
			info := &relaycommon.RelayInfo{UserId: id, TokenId: id, TokenKey: "response-batch", TokenUnlimited: true, ForcePreConsume: !trusted,
				UserSetting: dto.UserSetting{BillingPreference: "wallet_only"}, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: id}, OriginModelName: "test-model",
				PriceData: hosttypes.PriceData{UsePrice: true, ModelPrice: 0.01, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}}}
			ctx := taskBillingTestContext()
			require.Nil(t, PreConsumeBilling(ctx, 100, info))
			if trusted {
				assert.Zero(t, info.Billing.GetPreConsumedQuota())
			} else {
				assert.Equal(t, balance-100, getUserQuota(t, id))
				assert.Equal(t, -100, getTokenRemainQuota(t, id))
			}
			info.MarkResponseFailure("reasoning_only", nil)
			PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 22125, CompletionTokens: 1024}, nil)
			info.Billing.Refund(ctx)
			require.NoError(t, WaitBillingRefunds(context.Background()))
			require.Error(t, info.Billing.Settle(20))
			assert.Equal(t, balance, getUserQuota(t, id))
			assert.Zero(t, getTokenRemainQuota(t, id))
			assert.Zero(t, getTokenUsedQuota(t, id))
			var count int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestFailedResponseSettlementDoesNotPublishUncommittedCharge(t *testing.T) {
	info := newResponseWallet(t)
	ctx := taskBillingTestContext()
	require.NoError(t, model.DB.Exec("CREATE TRIGGER reject_response_settlement BEFORE UPDATE ON users WHEN OLD.id=7331 BEGIN SELECT RAISE(ABORT, 'forced user error'); END;").Error)
	t.Cleanup(func() { require.NoError(t, model.DB.Exec("DROP TRIGGER IF EXISTS reject_response_settlement").Error) })
	PostTextConsumeQuota(ctx, info, &dto.Usage{PromptTokens: 100, CompletionTokens: 40, TotalTokens: 140}, nil)
	var user model.User
	require.NoError(t, model.DB.First(&user, info.UserId).Error)
	assert.Equal(t, 400, user.Quota)
	assert.Zero(t, user.UsedQuota)
	assert.Zero(t, user.RequestCount)
	assert.Equal(t, 400, getTokenRemainQuota(t, info.TokenId))
	assert.Equal(t, 100, getTokenUsedQuota(t, info.TokenId))
	assert.Zero(t, getChannelUsedQuota(t, info.ChannelId))
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Zero(t, count)
}
