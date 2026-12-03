package model

import (
	"bytes"
	"errors"
	"log"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMCPAPIKeyRetryOwnershipAndBillingFence(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}, &MCPAPIKeyCreateReceipt{}))
	scopes := MCPToolScopes{"api_key_create", "api_key_update"}
	cred := MCPCredential{Name: "operator", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: scopes}
	issueMCPTestAccess(t, &cred, scopes)
	var trace bytes.Buffer
	DB = DB.Session(&gorm.Session{Logger: logger.New(log.New(&trace, "", 0), logger.Config{LogLevel: logger.Info, SlowThreshold: time.Second})})
	key := uuid.NewString()
	create := func(tok *Token, group string) ([]string, error) {
		tok.Name = "first"
		tok.Group = "auto"
		tok.RemainQuota = 90
		tok.UnlimitedQuota = false
		return []string{"name", "group", "remain_quota", "unlimited_quota"}, nil
	}
	args := map[string]any{"name": "first", "group": "auto", "remain_quota": 90}
	id, replayed, err := CreateMCPAPIKey(t.Context(), &cred, key, args, create)
	require.NoError(t, err)
	assert.False(t, replayed)
	replayID, replayed, err := CreateMCPAPIKey(t.Context(), &cred, key, args, create)
	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, id, replayID)
	_, _, err = CreateMCPAPIKey(t.Context(), &cred, key, map[string]any{"name": "other"}, create)
	require.ErrorIs(t, err, ErrMCPAPIKeyRequestConflict)
	var token Token
	require.NoError(t, DB.First(&token, id).Error)
	require.NotEmpty(t, token.Key)
	rows, err := ListMCPAPIKeys(t.Context(), owner.Id, id, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, 90, rows[0].RemainQuota)
	data, err := common.Marshal(rows)
	require.NoError(t, err)
	assert.NotContains(t, string(data), token.Key)
	assert.NotContains(t, string(data), `"key":`)
	empty, err := ListMCPAPIKeys(t.Context(), owner.Id+1, id, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, empty)
	require.NoError(t, DB.Model(&Token{}).Where("id = ?", id).Update("remain_quota", 73).Error)
	rename := func(tok *Token, _ string) ([]string, error) {
		assert.Empty(t, tok.Key)
		tok.Name = "renamed"
		return []string{"name"}, nil
	}
	_, err = UpdateMCPAPIKey(t.Context(), &cred, id, rows[0].Revision, rename)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	rows, err = ListMCPAPIKeys(t.Context(), owner.Id, id, 0, 10)
	require.NoError(t, err)
	server := useTaskLedgerRedis(t)
	common.RDB.SAdd(t.Context(), getTaskBillingTokenQuotaFenceKey(token.Key), "uncertain")
	_, err = UpdateMCPAPIKey(t.Context(), &cred, id, rows[0].Revision, rename)
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	assert.False(t, server.Exists(getTokenCacheFenceKey(token.Key)))
	server.Del(getTaskBillingTokenQuotaFenceKey(token.Key))
	// A delayed commit continues to own the marker. A reader can request
	// recovery after ten seconds, but cannot publish its old snapshot.
	const delayed = "test:delayed_token_commit"
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register(delayed, func(tx *gorm.DB) {
		if tx.Statement.Table != "tokens" {
			return
		}
		snapshot, err := common.RDB.Time(t.Context()).Result()
		require.NoError(t, err)
		delay := (tokenCacheFenceSeconds + 1) * time.Second
		server.FastForward(delay)
		server.SetTime(snapshot.Add(delay))
		status, err := cacheInitToken(token, snapshot.Add(delay))
		require.NoError(t, err)
		assert.Equal(t, tokenCacheEditRecoveryNeeded, status)
		assert.False(t, server.Exists(getTokenCacheKey(token.Key)))
	}))
	t.Cleanup(func() { DB.Callback().Update().Remove(delayed) })
	updated, err := UpdateMCPAPIKey(t.Context(), &cred, id, rows[0].Revision, rename)
	require.NoError(t, err)
	assert.Equal(t, "renamed", updated.Name)
	assert.Equal(t, 73, updated.RemainQuota)
	assert.NotEqual(t, rows[0].Revision, updated.Revision)
	assert.True(t, server.Exists(getTokenCacheFenceKey(token.Key)))
	assert.False(t, server.Exists(getTokenCacheKey(token.Key)))
	assert.NotContains(t, trace.String(), token.Key)
	require.NoError(t, DB.Delete(&Token{}, id).Error)
	replayID, replayed, err = CreateMCPAPIKey(t.Context(), &cred, key, args, create)
	require.NoError(t, err)
	assert.True(t, replayed)
	assert.Equal(t, id, replayID)
	var count int64
	require.NoError(t, DB.Model(&Token{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestMCPAPIKeyAndDashboardCreateSerializeAccountLimit(t *testing.T) {
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}, &MCPAPIKeyCreateReceipt{}))
	scopes := MCPToolScopes{"api_key_create"}
	cred := MCPCredential{Name: "writer", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: scopes}
	issueMCPTestAccess(t, &cred, scopes)
	cfg := operation_setting.GetTokenSetting()
	old := cfg.MaxUserTokens
	cfg.MaxUserTokens = 1
	t.Cleanup(func() { cfg.MaxUserTokens = old })
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, _, err := CreateMCPAPIKey(t.Context(), &cred, uuid.NewString(), map[string]any{"name": "from MCP"}, func(token *Token, _ string) ([]string, error) {
			token.Name = "from MCP"
			token.Group = "auto"
			return []string{"name", "group"}, nil
		})
		results <- err
	}()
	go func() {
		<-start
		results <- CreateOwnedToken(t.Context(), &Token{UserId: owner.Id, Name: "dashboard", Key: "synthetic-race-key", Group: "auto"})
	}()
	close(start)
	first, second := <-results, <-results
	if first == nil {
		require.ErrorIs(t, second, ErrUserTokenLimit)
	} else {
		require.ErrorIs(t, first, ErrUserTokenLimit)
		require.NoError(t, second)
	}
	var count int64
	require.NoError(t, DB.Model(&Token{}).Where("user_id = ?", owner.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestMCPAPIKeyEditsPreserveUncommittedRelayReservations(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}))
	cred := MCPCredential{Name: "operations", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"api_key_update"}}
	issueMCPTestAccess(t, &cred, cred.Scopes)
	useTaskLedgerRedis(t)
	token := Token{UserId: owner.Id, Key: "test-relay-reservation", Name: "production", Group: "auto", RemainQuota: 100, ExpiredTime: -1}
	require.NoError(t, DB.Create(&token).Error)
	_, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	rows, err := ListMCPAPIKeys(ctx, owner.Id, token.Id, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	// This is the intermediate state in TryReserveTokenQuota between its Lua
	// debit and SQL persistence. A metadata edit must not erase the debit.
	status, err := cacheTryReserveTokenQuota(token.Id, token.Key, 100)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, status)
	_, err = UpdateMCPAPIKey(ctx, &cred, token.Id, rows[0].Revision, func(t *Token, _ string) ([]string, error) {
		t.RemainQuota = 10
		return []string{"remain_quota"}, nil
	})
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	_, err = UpdateOwnedToken(ctx, token.Id, owner.Id, func(t *Token) ([]string, error) {
		t.RemainQuota = 10
		return []string{"remain_quota"}, nil
	})
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	// An authorization-cache repair must honor the still pending reservation
	// on its very first read, including an exhausted key.
	require.NoError(t, common.RDB.HSet(ctx, getTokenCacheKey(token.Key), "CacheMAC", "invalid").Err())
	_, err = ValidateUserToken(token.Key)
	require.ErrorIs(t, err, ErrTokenInvalid)
	live, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Zero(t, live.RemainQuota)
	assert.Equal(t, 100, live.UsedQuota)

	require.NoError(t, persistTokenQuotaDelta(token.Id, -100))
	_, err = UpdateMCPAPIKey(ctx, &cred, token.Id, rows[0].Revision, func(*Token, string) ([]string, error) {
		t.Fatal("stale key settings must not be edited")
		return nil, nil
	})
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	rows, err = ListMCPAPIKeys(ctx, owner.Id, token.Id, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	updated, err := UpdateMCPAPIKey(ctx, &cred, token.Id, rows[0].Revision, func(t *Token, _ string) ([]string, error) {
		t.RemainQuota = 10
		return []string{"remain_quota"}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, 10, updated.RemainQuota)
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, 10, token.RemainQuota)
	assert.Equal(t, 100, token.UsedQuota)
}

func TestDisabledMCPAPIKeyCannotBeRepublishedByDelayedReader(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}))
	cred := MCPCredential{Name: "operations", OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion, Scopes: MCPToolScopes{"api_key_update"}}
	issueMCPTestAccess(t, &cred, cred.Scopes)
	server := useTaskLedgerRedis(t)
	now := time.Now()
	server.SetTime(now)
	token := Token{UserId: owner.Id, Key: "test-delayed-relay-read", Name: "production", Group: "auto", RemainQuota: 100, ExpiredTime: -1}
	require.NoError(t, DB.Create(&token).Error)
	rows, err := ListMCPAPIKeys(ctx, owner.Id, token.Id, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)

	// Pause immediately after the database produced the old enabled state.
	read, resume := make(chan struct{}), make(chan struct{})
	defer close(resume)
	var intercepted atomic.Bool
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:hold_api_key_snapshot", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" && intercepted.CompareAndSwap(false, true) {
			close(read)
			<-resume
		}
	}))
	done := make(chan error, 1)
	go func() {
		_, err := GetTokenByKey(token.Key, false)
		done <- err
	}()
	<-read
	_, err = UpdateMCPAPIKey(ctx, &cred, token.Id, rows[0].Revision, func(key *Token, _ string) ([]string, error) {
		key.Status = common.TokenStatusDisabled
		return []string{"status"}, nil
	})
	require.NoError(t, err)
	delay := (tokenCacheFenceSeconds + 1) * time.Second
	server.FastForward(delay)
	server.SetTime(now.Add(delay))
	resume <- struct{}{}
	require.ErrorIs(t, <-done, ErrQuotaCacheUnavailable)
	assert.False(t, server.Exists(getTokenCacheKey(token.Key)))
	_, err = ValidateUserToken(token.Key)
	require.ErrorIs(t, err, ErrTokenInvalid)
}

func TestLateTokenEditReleasePreservesRefilledReservations(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}))
	server := useTaskLedgerRedis(t)
	now := time.Now()
	server.SetTime(now)
	token := Token{UserId: owner.Id, Key: "test-delayed-edit-release", Group: "auto", RemainQuota: 100, ExpiredTime: -1}
	require.NoError(t, DB.Create(&token).Error)
	_, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	// Commit a lower absolute quota and new permissions, then delay the
	// original process before it can release its own Redis marker.
	var oldMarker string
	models := "restricted-model"
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Token{}).Where("id = ?", token.Id).UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
			return err
		}
		var locked Token
		if err := lockForUpdate(tx).First(&locked, token.Id).Error; err != nil {
			return err
		}
		oldMarker, err = fenceTokenUpdate(ctx, &locked)
		if err != nil {
			return err
		}
		return tx.Model(&locked).Updates(map[string]any{"remain_quota": 20, "model_limits_enabled": true, "model_limits": models}).Error
	}))
	delay := (tokenCacheFenceSeconds + 1) * time.Second
	server.FastForward(delay)
	server.SetTime(now.Add(delay))
	_, err = GetTokenByKey(token.Key, false)
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	server.FastForward(delay)
	server.SetTime(now.Add(2 * delay))
	fresh, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 20, fresh.RemainQuota)
	assert.True(t, fresh.ModelLimitsEnabled)
	assert.Equal(t, models, fresh.ModelLimits)
	result, err := cacheTryReserveTokenQuota(token.Id, token.Key, 15)
	require.NoError(t, err)
	require.Equal(t, cacheQuotaOK, result)
	// Another process has recovered the committed write. Its new reservation
	// must survive the original process waking up and completing cleanup.
	require.NoError(t, releaseTokenEditFence(ctx, token.Key, oldMarker))
	live, err := ValidateUserToken(token.Key)
	require.NoError(t, err)
	assert.Equal(t, 5, live.RemainQuota)
	assert.Equal(t, 15, live.UsedQuota)
	assert.True(t, live.ModelLimitsEnabled)
	assert.Equal(t, models, live.ModelLimits)
	result, err = cacheTryReserveTokenQuota(token.Id, token.Key, 6)
	require.NoError(t, err)
	assert.Equal(t, cacheQuotaInsufficient, result)
	require.NoError(t, persistTokenQuotaDelta(token.Id, -15))
	require.NoError(t, DB.First(&token, token.Id).Error)
	assert.Equal(t, 5, token.RemainQuota)
	assert.Equal(t, 15, token.UsedQuota)
}

func TestFailedTokenEditKeepsFenceUntilNewLockHolderRecovers(t *testing.T) {
	ctx := t.Context()
	owner := setupMCPCredentialTest(t)
	require.NoError(t, DB.AutoMigrate(&Token{}))
	server := useTaskLedgerRedis(t)
	now := time.Now()
	server.SetTime(now)
	key := Token{UserId: owner.Id, Key: "test-uncertain-edit", Group: "auto", RemainQuota: 100, ExpiredTime: -1}
	require.NoError(t, DB.Create(&key).Error)
	_, err := GetTokenByKey(key.Key, false)
	require.NoError(t, err)
	interrupted := errors.New("interrupted write")
	err = updateTokenMetadata(ctx, func(tx *gorm.DB, fence func(*Token) error) error {
		var locked Token
		if err := lockForUpdate(tx).First(&locked, key.Id).Error; err != nil {
			return err
		}
		if err := fence(&locked); err != nil {
			return err
		}
		if err := tx.Model(&locked).Update("remain_quota", 5).Error; err != nil {
			return err
		}
		return interrupted
	})
	require.ErrorIs(t, err, interrupted)
	_, err = GetTokenByKey(key.Key, false)
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	delay := (tokenCacheFenceSeconds + 1) * time.Second
	server.FastForward(delay)
	server.SetTime(now.Add(delay))
	_, err = GetTokenByKey(key.Key, false)
	require.ErrorIs(t, err, ErrQuotaCacheUnavailable)
	server.FastForward(delay)
	server.SetTime(now.Add(2 * delay))
	recovered, err := ValidateUserToken(key.Key)
	require.NoError(t, err)
	assert.Equal(t, 100, recovered.RemainQuota)
}
