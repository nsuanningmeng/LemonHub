package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCapabilityAlternativeChannelsAuthorizeBeforeLimiting(t *testing.T) {
	const name = "gpt-4o-gizmo-example"
	const normalized = "gpt-4o-gizmo-*"
	channels := []*Channel{
		{Id: 1, Status: common.ChannelStatusManuallyDisabled},
		{Id: 2, Status: common.ChannelStatusEnabled},
		{Id: 3, Status: common.ChannelStatusEnabled},
		{Id: 4, Status: common.ChannelStatusEnabled},
		{Id: 5, Status: common.ChannelStatusEnabled, Key: "normalized-key"},
		{Id: 6, Status: common.ChannelStatusEnabled},
		{Id: 7, Status: common.ChannelStatusEnabled},
		{Id: 8, Status: common.ChannelStatusEnabled},
		{Id: 9, Status: common.ChannelStatusEnabled},
	}
	abilities := []*Ability{
		{ChannelId: 1, Group: "a", Model: name, Enabled: true},
		{ChannelId: 2, Group: "a", Model: name, Enabled: false},
		{ChannelId: 3, Group: "b", Model: name, Enabled: true},
		{ChannelId: 4, Group: "a", Model: "other", Enabled: true},
		{ChannelId: 5, Group: "a", Model: normalized, Enabled: true},
		{ChannelId: 6, Group: "a", Model: normalized, Enabled: true},
		{ChannelId: 6, Group: "a", Model: name, Enabled: true},
		{ChannelId: 7, Group: "a", Model: name, Enabled: true},
		{ChannelId: 8, Group: "a", Model: name, Enabled: true},
		{ChannelId: 9, Group: "a", Model: name, Enabled: true},
	}
	t.Cleanup(initCol)
	setupCapabilityStore(t)
	initCol()
	require.NoError(t, DB.AutoMigrate(&Channel{}, &Ability{}))
	t.Cleanup(func() { require.NoError(t, DB.Migrator().DropTable(&Ability{}, &Channel{})) })
	require.NoError(t, DB.Create(&channels).Error)
	require.NoError(t, DB.Create(&abilities).Error)

	oldCache := common.MemoryCacheEnabled
	t.Cleanup(func() { common.MemoryCacheEnabled = oldCache })
	for _, tc := range []struct {
		name   string
		cached bool
	}{{"database", false}, {"memory", true}} {
		t.Run(tc.name, func(t *testing.T) {
			common.MemoryCacheEnabled = tc.cached
			if tc.cached {
				channelSyncLock.Lock()
				oldIndex, oldChannels := group2model2channels, channelsIDM
				group2model2channels = map[string]map[string][]int{
					"a": {name: {1, 6, 7, 8, 9}, normalized: {5, 6}, "other": {4}},
					"b": {name: {3}},
				}
				channelsIDM = make(map[int]*Channel)
				for _, ch := range channels {
					channelsIDM[ch.Id] = ch
				}
				channelSyncLock.Unlock()
				t.Cleanup(func() {
					channelSyncLock.Lock()
					group2model2channels, channelsIDM = oldIndex, oldChannels
					channelSyncLock.Unlock()
				})
			}

			ids := []int{1, 2, 3, 4, 9, 5, 9, 6, 8, 7}
			got, err := CapabilityAlternativeChannels(t.Context(), "a", name, ids)
			require.NoError(t, err)
			require.Len(t, got, 4)
			assert.Equal(t, []int{9, 5, 6, 8}, []int{got[0].Id, got[1].Id, got[2].Id, got[3].Id})
			assert.Equal(t, "normalized-key", got[1].Key)
			got, err = CapabilityAlternativeChannels(t.Context(), "a", name, []int{1, 2, 3, 4})
			require.NoError(t, err)
			assert.Empty(t, got)
			got, err = CapabilityAlternativeChannels(t.Context(), "A", name, []int{9})
			require.NoError(t, err)
			assert.Empty(t, got, "case-insensitive database collations must not authorize a different group")
			got, err = CapabilityAlternativeChannels(t.Context(), "a", "GPT-4O-GIZMO-EXAMPLE", []int{9})
			require.NoError(t, err)
			assert.Empty(t, got, "model names follow the same exact match as the routing cache")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			got, err = CapabilityAlternativeChannels(ctx, "a", name, ids)
			require.ErrorIs(t, err, context.Canceled)
			assert.Empty(t, got)
		})
	}
}

func TestCapabilityAlternativeSnapshotUsesLivePollingState(t *testing.T) {
	const id = 91
	ch := &Channel{Id: id, Key: "first\nsecond\nthird", Status: common.ChannelStatusEnabled,
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeyMode: constant.MultiKeyModePolling}}
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	channelSyncLock.Lock()
	oldIndex, oldChannels := group2model2channels, channelsIDM
	group2model2channels = map[string]map[string][]int{"test": {"chat": {id}}}
	channelsIDM = map[int]*Channel{id: ch}
	channelSyncLock.Unlock()
	t.Cleanup(func() {
		channelSyncLock.Lock()
		group2model2channels, channelsIDM = oldIndex, oldChannels
		channelSyncLock.Unlock()
		common.MemoryCacheEnabled = oldCache
	})
	alternatives, err := CapabilityAlternativeChannels(t.Context(), "test", "chat", []int{id})
	require.NoError(t, err)
	require.Len(t, alternatives, 1)
	snapshot := alternatives[0]
	require.NotSame(t, ch, snapshot)

	// A normal request and a key disable happen after candidate lookup.
	key, _, keyErr := ch.GetNextEnabledKey()
	require.Nil(t, keyErr)
	assert.Equal(t, "first", key)
	lock := GetChannelPollingLock(id)
	lock.Lock()
	channelSyncLock.Lock()
	ch.ChannelInfo.MultiKeyStatusList = map[int]int{1: common.ChannelStatusAutoDisabled}
	channelSyncLock.Unlock()
	busy, err := CapabilityAlternativeChannels(t.Context(), "test", "chat", []int{id})
	lock.Unlock()
	require.NoError(t, err)
	assert.Empty(t, busy)

	key, _, keyErr = snapshot.GetNextEnabledKey()
	require.Nil(t, keyErr)
	assert.Equal(t, "third", key)
	key, _, keyErr = ch.GetNextEnabledKey()
	require.Nil(t, keyErr)
	assert.Equal(t, "first", key, "an alternate request advances the ordinary polling cursor")

	channelSyncLock.Lock()
	channelsIDM[id] = &Channel{Id: id, Status: common.ChannelStatusEnabled, Key: "rotated"}
	channelSyncLock.Unlock()
	key, _, keyErr = snapshot.GetNextEnabledKey()
	require.NotNil(t, keyErr)
	assert.Empty(t, key)
}
