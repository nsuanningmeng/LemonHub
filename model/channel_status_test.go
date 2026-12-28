package model

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupChannelStatusTest(t *testing.T) {
	t.Helper()
	truncateTables(t)
	require.NoError(t, DB.Exec("DELETE FROM abilities").Error)
	require.NoError(t, DB.Exec("DELETE FROM channels").Error)

	memoryCacheEnabled := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() {
		common.MemoryCacheEnabled = memoryCacheEnabled
	})
}

func TestUpdateChannelStatusPersistsMultiKeyState(t *testing.T) {
	setupChannelStatusTest(t)

	channel := Channel{
		Name:   "multi-key-status",
		Key:    "key-a\nkey-b",
		Status: common.ChannelStatusEnabled,
		ChannelInfo: ChannelInfo{
			IsMultiKey:           true,
			MultiKeySize:         2,
			MultiKeyMode:         constant.MultiKeyModePolling,
			MultiKeyPollingIndex: 1,
		},
	}
	require.NoError(t, DB.Create(&channel).Error)

	changed := UpdateChannelStatus(channel.Id, "key-a", common.ChannelStatusAutoDisabled, "provider rejected key")
	require.True(t, changed)

	var stored Channel
	require.NoError(t, DB.First(&stored, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.ChannelInfo.MultiKeyStatusList[0])
	assert.Equal(t, "provider rejected key", stored.ChannelInfo.MultiKeyDisabledReason[0])
	assert.NotZero(t, stored.ChannelInfo.MultiKeyDisabledTime[0])
	assert.Equal(t, 1, stored.ChannelInfo.MultiKeyPollingIndex)
}

func TestSaveStatusStateFromSingleKeySnapshotPreservesUnownedColumns(t *testing.T) {
	setupChannelStatusTest(t)

	channel := Channel{
		Name:        "single-key-status",
		Key:         "original-key",
		Status:      common.ChannelStatusEnabled,
		Models:      "original-model",
		Group:       "default",
		UsedQuota:   100,
		ChannelInfo: ChannelInfo{},
	}
	require.NoError(t, DB.Create(&channel).Error)

	stale, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)

	concurrentChannelInfo := ChannelInfo{
		IsMultiKey:           true,
		MultiKeySize:         2,
		MultiKeyMode:         constant.MultiKeyModePolling,
		MultiKeyPollingIndex: 1,
	}
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"key":          "rotated-key",
		"used_quota":   gorm.Expr("used_quota + ?", 250),
		"models":       "concurrent-model",
		"channel_info": concurrentChannelInfo,
	}).Error)

	stale.Status = common.ChannelStatusManuallyDisabled
	stale.SetOtherInfo(map[string]interface{}{
		"status_reason": "manual operation",
		"status_time":   int64(1234),
	})
	changed, err := stale.saveStatusState(DB, false)
	require.NoError(t, err)
	require.True(t, changed)

	var stored Channel
	require.NoError(t, DB.First(&stored, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
	assert.Equal(t, "rotated-key", stored.Key)
	assert.Equal(t, int64(350), stored.UsedQuota)
	assert.Equal(t, "concurrent-model", stored.Models)
	assert.Equal(t, concurrentChannelInfo, stored.ChannelInfo)

	otherInfo := stored.GetOtherInfo()
	assert.Equal(t, "manual operation", otherInfo["status_reason"])
	assert.Equal(t, float64(1234), otherInfo["status_time"])
}

func setupAutomaticChannelStatusTest(t *testing.T, status int, multiKey, memoryCache bool) *Channel {
	t.Helper()
	setupChannelStatusTest(t)
	channelSyncLock.Lock()
	oldChannels, oldRoutes, oldConfigs := channelsIDM, group2model2channels, channel2advancedCustomConfig
	channelSyncLock.Unlock()
	t.Cleanup(func() {
		channelSyncLock.Lock()
		channelsIDM, group2model2channels, channel2advancedCustomConfig = oldChannels, oldRoutes, oldConfigs
		channelSyncLock.Unlock()
	})
	channel := &Channel{
		Name:   "automatic-channel-status",
		Key:    "key-a",
		Status: status,
		Models: "test-model",
		Group:  "default",
	}
	if multiKey {
		channel.Key = "key-a\nkey-b"
		channel.ChannelInfo = ChannelInfo{
			IsMultiKey:           true,
			MultiKeySize:         2,
			MultiKeyMode:         constant.MultiKeyModePolling,
			MultiKeyPollingIndex: 1,
			MultiKeyStatusList:   map[int]int{1: common.ChannelStatusAutoDisabled},
		}
		if status != common.ChannelStatusEnabled {
			channel.ChannelInfo.MultiKeyStatusList[0] = common.ChannelStatusAutoDisabled
		}
	}
	require.NoError(t, channel.Insert())
	common.MemoryCacheEnabled = memoryCache
	if memoryCache {
		InitChannelCache()
	}
	return channel
}

func TestAutomaticChannelStatusPreservesManualDisable(t *testing.T) {
	for _, memoryCache := range []bool{false, true} {
		for _, multiKey := range []bool{false, true} {
			for _, target := range []int{common.ChannelStatusEnabled, common.ChannelStatusAutoDisabled} {
				t.Run(fmt.Sprintf("cache=%v/multi-key=%v/target=%d", memoryCache, multiKey, target), func(t *testing.T) {
					channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusManuallyDisabled, multiKey, memoryCache)
					if memoryCache {
						// Another process may have disabled the channel since this cache was loaded.
						cached, err := CacheGetChannel(channel.Id)
						require.NoError(t, err)
						cached.Status = common.ChannelStatusEnabled
					}

					assert.False(t, UpdateChannelStatusAutomatically(channel.Id, "key-a", target, "late probe"))
					stored, err := GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
					assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
					var ability Ability
					require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
					assert.False(t, ability.Enabled)
					if memoryCache {
						cached, err := CacheGetChannel(channel.Id)
						require.NoError(t, err)
						assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
						assert.Equal(t, channel.ChannelInfo, cached.ChannelInfo)
					}

					// An explicit administrator action must still be able to enable it.
					require.True(t, UpdateChannelStatus(channel.Id, "", common.ChannelStatusEnabled, "manual operation"))
					stored, err = GetChannelById(channel.Id, true)
					require.NoError(t, err)
					assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
					require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
					assert.True(t, ability.Enabled)
				})
			}
		}
	}
}

func TestAutomaticChannelStatusLosesRaceToManualDisable(t *testing.T) {
	for _, multiKey := range []bool{false, true} {
		for _, target := range []int{common.ChannelStatusEnabled, common.ChannelStatusAutoDisabled} {
			t.Run(fmt.Sprintf("multi-key=%v/target=%d", multiKey, target), func(t *testing.T) {
				initial := common.ChannelStatusEnabled
				if target == common.ChannelStatusEnabled {
					initial = common.ChannelStatusAutoDisabled
				}
				channel := setupAutomaticChannelStatusTest(t, initial, multiKey, true)
				interleaved := false
				const callback = "test:manual-disable-before-automatic-write"
				require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if interleaved || tx.Statement.Table != "channels" {
						return
					}
					interleaved = true
					manual := tx.Session(&gorm.Session{NewDB: true})
					require.NoError(t, manual.Model(&Channel{}).Where("id = ?", channel.Id).
						Update("status", common.ChannelStatusManuallyDisabled).Error)
					require.NoError(t, manual.Model(&Ability{}).Where("channel_id = ?", channel.Id).
						Update("enabled", false).Error)
				}))
				t.Cleanup(func() { require.NoError(t, DB.Callback().Update().Remove(callback)) })

				assert.False(t, UpdateChannelStatusAutomatically(channel.Id, "key-a", target, "late probe"))
				require.True(t, interleaved)
				stored, err := GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.Status)
				assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
				var ability Ability
				require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
				assert.False(t, ability.Enabled)
				cached, err := CacheGetChannel(channel.Id)
				require.NoError(t, err)
				assert.Equal(t, common.ChannelStatusManuallyDisabled, cached.Status)
				assert.Equal(t, channel.ChannelInfo, cached.ChannelInfo)
			})
		}
	}
}

func TestAutomaticChannelStatusCommitsDisableAndRecovery(t *testing.T) {
	for _, multiKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("multi-key=%v", multiKey), func(t *testing.T) {
			channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, multiKey, true)
			for _, target := range []int{common.ChannelStatusAutoDisabled, common.ChannelStatusEnabled} {
				require.True(t, UpdateChannelStatusAutomatically(channel.Id, "key-a", target, "health check"))
				stored, err := GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, target, stored.Status)
				var ability Ability
				require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
				assert.Equal(t, target == common.ChannelStatusEnabled, ability.Enabled)
				cached, err := CacheGetChannel(channel.Id)
				require.NoError(t, err)
				assert.Equal(t, target, cached.Status)
				assert.Equal(t, target == common.ChannelStatusEnabled, IsChannelEnabledForGroupModel(channel.Group, channel.Models, channel.Id))
				selected, err := GetRandomSatisfiedChannel(channel.Group, channel.Models, 0, "")
				require.NoError(t, err)
				if target == common.ChannelStatusEnabled {
					require.NotNil(t, selected)
					assert.Equal(t, channel.Id, selected.Id)
				} else {
					assert.Nil(t, selected)
				}
				assert.Equal(t, stored.ChannelInfo, cached.ChannelInfo)
			}
		})
	}
}

func TestAutomaticChannelStatusRollsBackWhenAbilitiesFail(t *testing.T) {
	channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, true, true)
	const callback = "test:reject-ability-status-write"
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "abilities" {
			tx.AddError(errors.New("ability update failed"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Update().Remove(callback)) })

	assert.False(t, UpdateChannelStatusAutomatically(channel.Id, "key-a", common.ChannelStatusAutoDisabled, "failed probe"))
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, stored.Status)
	assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
	var ability Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
	assert.True(t, ability.Enabled)
	cached, err := CacheGetChannel(channel.Id)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, cached.Status)
	assert.Equal(t, channel.ChannelInfo, cached.ChannelInfo)
}

func TestEnableChannelKeysRestoresOnlyExhaustedAutomaticDisable(t *testing.T) {
	for _, allKeys := range []bool{false, true} {
		for _, tc := range []struct {
			name       string
			status     int
			reason     string
			wantStatus int
		}{
			{"exhausted", common.ChannelStatusAutoDisabled, "All keys are disabled", common.ChannelStatusEnabled},
			{"manual", common.ChannelStatusManuallyDisabled, "manual operation", common.ChannelStatusManuallyDisabled},
			{"manual after exhaustion", common.ChannelStatusManuallyDisabled, "All keys are disabled", common.ChannelStatusManuallyDisabled},
			{"other automatic reason", common.ChannelStatusAutoDisabled, "provider unavailable", common.ChannelStatusAutoDisabled},
		} {
			t.Run(fmt.Sprintf("all=%t/%s", allKeys, tc.name), func(t *testing.T) {
				setupChannelStatusTest(t)
				channel := Channel{Name: "enable-keys", Type: 1, Key: "key-one\nkey-two", Models: "test-model", Group: "default", Status: tc.status,
					ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyPollingIndex: 1,
						MultiKeyStatusList:     map[int]int{0: common.ChannelStatusAutoDisabled, 1: common.ChannelStatusManuallyDisabled},
						MultiKeyDisabledReason: map[int]string{0: "failure", 1: "manual"}, MultiKeyDisabledTime: map[int]int64{0: 12, 1: 34}}}
				channel.SetOtherInfo(map[string]any{"status_reason": tc.reason, "status_time": int64(123)})
				require.NoError(t, channel.Insert())
				index := common.GetPointer(0)
				if allKeys {
					index = nil
				}
				count, err := EnableChannelKeys(channel.Id, channel.Key, index)
				require.NoError(t, err)
				wantCount := 1
				if allKeys {
					wantCount = 2
				}
				assert.Equal(t, wantCount, count)
				stored, err := GetChannelById(channel.Id, true)
				require.NoError(t, err)
				assert.Equal(t, tc.wantStatus, stored.Status)
				assert.NotContains(t, stored.ChannelInfo.MultiKeyStatusList, 0)
				assert.NotContains(t, stored.ChannelInfo.MultiKeyDisabledReason, 0)
				assert.NotContains(t, stored.ChannelInfo.MultiKeyDisabledTime, 0)
				assert.Equal(t, 1, stored.ChannelInfo.MultiKeyPollingIndex)
				if allKeys {
					assert.Empty(t, stored.ChannelInfo.MultiKeyStatusList)
				} else {
					assert.Equal(t, common.ChannelStatusManuallyDisabled, stored.ChannelInfo.MultiKeyStatusList[1])
				}
				if tc.wantStatus == common.ChannelStatusEnabled {
					assert.Empty(t, stored.GetOtherInfo()["status_reason"])
				} else {
					assert.Equal(t, tc.reason, stored.GetOtherInfo()["status_reason"])
				}
				var abilities []Ability
				require.NoError(t, DB.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
				require.NotEmpty(t, abilities)
				for _, ability := range abilities {
					assert.Equal(t, tc.wantStatus == common.ChannelStatusEnabled, ability.Enabled)
				}
			})
		}
	}
}

func TestEnableChannelKeysRejectsChangedCredentialSnapshot(t *testing.T) {
	setupChannelStatusTest(t)
	channel := Channel{Name: "changed-key", Type: 1, Key: "new-key", Models: "test-model", Group: "default", Status: common.ChannelStatusAutoDisabled,
		ChannelInfo: ChannelInfo{IsMultiKey: true, MultiKeySize: 1, MultiKeyStatusList: map[int]int{0: common.ChannelStatusAutoDisabled}}}
	require.NoError(t, channel.Insert())
	_, err := EnableChannelKeys(channel.Id, "old-key", common.GetPointer(0))
	require.Error(t, err)
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, channel.Status, stored.Status)
	assert.Equal(t, channel.ChannelInfo.MultiKeyStatusList, stored.ChannelInfo.MultiKeyStatusList)
}

func TestEnableChannelKeysRollsBackWhenAbilitiesFail(t *testing.T) {
	channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusAutoDisabled, true, false)
	channel.ChannelInfo.MultiKeyStatusList = map[int]int{0: common.ChannelStatusAutoDisabled, 1: common.ChannelStatusAutoDisabled}
	channel.SetOtherInfo(map[string]any{"status_reason": "All keys are disabled"})
	require.NoError(t, DB.Model(channel).Select("channel_info", "other_info").Updates(channel).Error)
	const callback = "test:reject-key-enable-ability-write"
	require.NoError(t, DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "abilities" {
			tx.AddError(errors.New("ability update failed"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Update().Remove(callback)) })
	_, err := EnableChannelKeys(channel.Id, channel.Key, common.GetPointer(0))
	require.Error(t, err)
	stored, err := GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.Status)
	assert.Equal(t, channel.ChannelInfo, stored.ChannelInfo)
	assert.Equal(t, "All keys are disabled", stored.GetOtherInfo()["status_reason"])
	var ability Ability
	require.NoError(t, DB.Where("channel_id = ?", channel.Id).First(&ability).Error)
	assert.False(t, ability.Enabled)
}

func TestBatchSetChannelTagUpdatesOnlySelectedAbilities(t *testing.T) {
	// A second connection sees the old tag until the first one commits.
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "channel-tags.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(2)
	previousDB := DB
	DB = db
	t.Cleanup(func() {
		DB = previousDB
		assert.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	checkBatchSetChannelTag(t, db)
}

func checkBatchSetChannelTag(t *testing.T, db *gorm.DB) {
	t.Helper()
	oldTag, newTag := "old-tag", "new-tag"
	priority, weight := int64(7), uint(23)
	channels := []Channel{
		{Name: "enabled", Status: common.ChannelStatusEnabled},
		{Name: "disabled", Status: common.ChannelStatusAutoDisabled},
		{Name: "unselected", Status: common.ChannelStatusEnabled},
	}
	for i := range channels {
		channel := &channels[i]
		channel.Models, channel.Group = "model-a,model-b", "default,second"
		channel.Tag, channel.Priority, channel.Weight = &oldTag, &priority, &weight
		require.NoError(t, db.Create(channel).Error)
		require.NoError(t, channel.AddAbilities(db))
	}
	ids := []int{channels[0].Id, channels[1].Id}
	for _, tc := range []struct {
		name string
		tag  *string
	}{
		{name: "set", tag: &newTag},
		{name: "clear", tag: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, BatchSetChannelTag(ids, tc.tag))
			for i, channel := range channels {
				wantTag := tc.tag
				if i == 2 {
					wantTag = &oldTag
				}
				var stored Channel
				require.NoError(t, db.First(&stored, channel.Id).Error)
				assert.Equal(t, wantTag, stored.Tag, channel.Name)
				assert.Equal(t, channel.Status, stored.Status, channel.Name)
				var abilities []Ability
				require.NoError(t, db.Where("channel_id = ?", channel.Id).Find(&abilities).Error)
				require.Len(t, abilities, 4)
				for _, ability := range abilities {
					assert.Equal(t, wantTag, ability.Tag, channel.Name)
					assert.Equal(t, channel.Status == common.ChannelStatusEnabled, ability.Enabled, channel.Name)
					assert.Equal(t, channel.Priority, ability.Priority, channel.Name)
					assert.Equal(t, weight, ability.Weight, channel.Name)
				}
			}
		})
	}
	t.Run("rollback", func(t *testing.T) {
		require.NoError(t, BatchSetChannelTag(ids, &oldTag))
		const callback = "test:reject-batch-tag-ability-write"
		reject := errors.New("ability write rejected")
		require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
			if tx.Statement.Table == "abilities" {
				tx.AddError(reject)
			}
		}))
		t.Cleanup(func() { require.NoError(t, db.Callback().Create().Remove(callback)) })
		require.ErrorIs(t, BatchSetChannelTag(ids, &newTag), reject)
		var channels, abilities int64
		require.NoError(t, db.Model(&Channel{}).Where("id IN ? AND tag = ?", ids, oldTag).Count(&channels).Error)
		require.NoError(t, db.Model(&Ability{}).Where("channel_id IN ? AND tag = ?", ids, oldTag).Count(&abilities).Error)
		assert.EqualValues(t, 2, channels)
		assert.EqualValues(t, 8, abilities)
	})
}

func TestAutomaticChannelRecoveryPublishesCurrentRoutesAndKeys(t *testing.T) {
	channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, true, true)
	previous, err := CacheGetChannel(channel.Id)
	require.NoError(t, err)
	previous.ChannelInfo.MultiKeyPollingIndex = 0

	// Simulate a key rotation and route edit on a different node.
	const rotated = "rotated-a\nrotated-b"
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", channel.Id).Updates(map[string]any{
		"key": rotated, "group": "new-group", "models": "new-model", "status": common.ChannelStatusAutoDisabled,
	}).Error)
	require.True(t, UpdateChannelStatusAutomatically(channel.Id, "rotated-a", common.ChannelStatusEnabled, "health check"))
	assert.False(t, IsChannelEnabledForGroupModel(channel.Group, channel.Models, channel.Id))
	selected, err := GetRandomSatisfiedChannel("new-group", "new-model", 0, "")
	require.NoError(t, err)
	require.NotNil(t, selected)
	assert.Equal(t, rotated, selected.Key)
	assert.Equal(t, []string{"rotated-a", "rotated-b"}, selected.GetKeys())
	assert.Zero(t, selected.ChannelInfo.MultiKeyPollingIndex)
	assert.Equal(t, channel.Key, previous.Key)
}

func TestChannelGroupListAndIndividualNameLimits(t *testing.T) {
	setupChannelStatusTest(t)
	group := strings.Repeat("组", 64)
	channel := &Channel{Key: "test", Name: "group-limits", Group: group + ",second", Models: "model-a"}
	require.NoError(t, channel.Insert())
	var count int64
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", channel.Id).Count(&count).Error)
	assert.Equal(t, int64(2), count)

	channel.Group = group + "超"
	require.ErrorContains(t, channel.Update(), "64")
	longList := strings.Repeat("short,", 700) + "last"
	require.ErrorContains(t, EditChannelByTag("test", nil, nil, nil, &longList, nil, nil, nil, nil), "4096")
	require.ErrorContains(t, BatchInsertChannels([]Channel{{Group: longList}}), "4096")
	current, err := GetChannelById(channel.Id, false)
	require.NoError(t, err)
	assert.Equal(t, group+",second", current.Group)
}

func TestChannelStatusRefreshSerializesWithFullSnapshot(t *testing.T) {
	channel := setupAutomaticChannelStatusTest(t, common.ChannelStatusEnabled, false, true)
	// A full sync may already have read the old row. It must finish publishing
	// before the targeted refresh reads and publishes the committed state.
	const callback = "test:status-refresh-serialization"
	observed := false
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table != "channels" {
			return
		}
		observed = true
		if channelRefreshMu.TryLock() {
			channelRefreshMu.Unlock()
			t.Error("an older channel snapshot could still publish after this status refresh")
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Query().Remove(callback)) })
	lock := GetChannelPollingLock(channel.Id)
	lock.Lock()
	defer lock.Unlock()
	refreshChannelStatusCache(t.Context(), channel.Id)
	require.True(t, observed)
}
