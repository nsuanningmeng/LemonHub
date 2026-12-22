package service

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func useFreshAffinityStore(t *testing.T, client *redis.Client) {
	t.Helper()
	previous := getChannelAffinityCache()
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	settings := operation_setting.GetChannelAffinitySetting()
	oldSettings := *settings
	*settings = operation_setting.ChannelAffinitySetting{
		Enabled:           true,
		SwitchOnSuccess:   true,
		MaxEntries:        8,
		DefaultTTLSeconds: 3600,
		Rules: []operation_setting.ChannelAffinityRule{{
			Name:              "codex cli trace",
			ModelRegex:        []string{"^gpt-.*$"},
			PathRegex:         []string{"/v1/responses"},
			KeySources:        []operation_setting.ChannelAffinityKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
			IncludeRuleName:   true,
			IncludeUsingGroup: true,
		}},
	}
	common.RDB, common.RedisEnabled = client, client != nil
	store := newChannelAffinityStore()
	channelAffinityCache = store
	t.Cleanup(func() {
		if store.local != nil {
			store.local.StopJanitor()
		}
		channelAffinityCache = previous
		common.RDB, common.RedisEnabled = oldClient, oldEnabled
		*settings = oldSettings
	})
}

func codexAffinityRequest(t *testing.T) *gin.Context {
	t.Helper()
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses",
		strings.NewReader(`{"model":"gpt-5","prompt_cache_key":"private-session-value"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	return ctx
}

func TestChannelAffinityAcrossLocalRestart(t *testing.T) {
	dir := t.TempDir()
	useFreshAffinityStore(t, nil)
	ctx := codexAffinityRequest(t)
	_, found := GetPreferredChannelByAffinity(ctx, "gpt-5", "default")
	require.False(t, found)
	ctx.Set("channel_id", 42)
	RecordChannelAffinity(ctx, 13)
	require.NoError(t, SaveChannelAffinityCache(dir))
	path := filepath.Join(dir, channelAffinitySnapshot)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "private-session-value")

	useFreshAffinityStore(t, nil)
	require.NoError(t, RestoreChannelAffinityCache(dir))
	assert.NoFileExists(t, path, "a crash must not leave a replayable snapshot")
	_, found = GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "other")
	assert.False(t, found)
	restored := codexAffinityRequest(t)
	id, found := GetPreferredChannelByAffinity(restored, "gpt-5", "default")
	require.True(t, found)
	assert.Equal(t, 42, id)
	assert.Equal(t, 1, GetChannelAffinityCacheStats().ByRuleName["codex cli trace"])

	deleted, err := ClearChannelAffinityCacheByRuleName("codex cli trace")
	require.NoError(t, err)
	require.Equal(t, 1, deleted)
	require.NoError(t, SaveChannelAffinityCache(dir))
	useFreshAffinityStore(t, nil)
	require.NoError(t, RestoreChannelAffinityCache(dir))
	_, found = GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "default")
	assert.False(t, found, "cleared bindings must not reappear on restart")
}

func TestChannelAffinityRestartPreservesOriginalExpiry(t *testing.T) {
	dir := t.TempDir()
	useFreshAffinityStore(t, nil)
	rule := operation_setting.GetChannelAffinitySetting().Rules[0]
	cache := getChannelAffinityCache()
	key := cache.FullKey(buildChannelAffinityCacheKeySuffix(rule, "gpt-5", "default", "private-session-value"))
	expiredKey := cache.FullKey(buildChannelAffinityCacheKeySuffix(rule, "gpt-5", "other", "private-session-value"))
	expires := time.Now().Add(5 * time.Minute).UnixMilli()
	data, err := common.Marshal(map[string]channelBinding{
		key:        {ChannelID: 23, ExpiresAt: expires},
		expiredKey: {ChannelID: 24, ExpiresAt: 1},
	})
	require.NoError(t, err)
	path := filepath.Join(dir, channelAffinitySnapshot)
	require.NoError(t, os.WriteFile(path, data, 0600))
	require.NoError(t, RestoreChannelAffinityCache(dir))
	assert.Equal(t, 1, GetChannelAffinityCacheStats().Total)
	_, found := GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "other")
	assert.False(t, found, "a binding that expired while offline cannot be reused")
	id, found := GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "default")
	require.True(t, found)
	assert.Equal(t, 23, id)
	require.NoError(t, SaveChannelAffinityCache(dir))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	var saved map[string]channelBinding
	require.NoError(t, common.Unmarshal(data, &saved))
	assert.Equal(t, expires, saved[key].ExpiresAt, "a restart must not renew the TTL")
}

func TestChannelAffinityCorruptSnapshotDoesNotBlockNewBindings(t *testing.T) {
	dir := t.TempDir()
	useFreshAffinityStore(t, nil)
	path := filepath.Join(dir, channelAffinitySnapshot)
	require.NoError(t, os.WriteFile(path, []byte(`{"partial":`), 0600))
	require.Error(t, RestoreChannelAffinityCache(dir))
	ctx := codexAffinityRequest(t)
	_, found := GetPreferredChannelByAffinity(ctx, "gpt-5", "default")
	require.False(t, found)
	RecordChannelAffinity(ctx, 51)
	require.NoError(t, SaveChannelAffinityCache(dir))
	useFreshAffinityStore(t, nil)
	require.NoError(t, RestoreChannelAffinityCache(dir))
	id, found := GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "default")
	require.True(t, found)
	assert.Equal(t, 51, id)
}

func TestChannelAffinityRestartWithExistingRedis(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	const key = "new-api:channel_affinity:v1:codex cli trace:default:private-session-value"
	require.NoError(t, server.Set(key, "19"))
	server.SetTTL(key, time.Minute)
	dir := t.TempDir()
	useFreshAffinityStore(t, client)
	ctx := codexAffinityRequest(t)
	id, found := GetPreferredChannelByAffinity(ctx, "gpt-5", "default")
	require.True(t, found)
	assert.Equal(t, 19, id)
	RecordChannelAffinity(ctx, 42)
	require.NoError(t, SaveChannelAffinityCache(dir))
	assert.NoFileExists(t, filepath.Join(dir, channelAffinitySnapshot))
	value, err := server.Get(key)
	require.NoError(t, err)
	assert.Equal(t, "42", value)

	server.FastForward(30 * time.Minute)
	useFreshAffinityStore(t, client)
	require.NoError(t, RestoreChannelAffinityCache(dir))
	id, found = GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "default")
	require.True(t, found)
	assert.Equal(t, 42, id)
	server.FastForward(31 * time.Minute)
	_, found = GetPreferredChannelByAffinity(codexAffinityRequest(t), "gpt-5", "default")
	assert.False(t, found)
}
