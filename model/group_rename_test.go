package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupGroupRename(t *testing.T, memory bool) *gorm.DB {
	t.Helper()
	db := optionPersistenceDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &User{}, &Token{}, &SubscriptionPlan{}, &UserSubscription{}, &SubscriptionOrder{}, &Log{}, &QuotaData{}, &Task{}, &EmailCampaign{}))
	previous := map[string]string{
		"GroupRatio":                 ratio_setting.GroupRatio2JSONString(),
		"GroupGroupRatio":            ratio_setting.GroupGroupRatio2JSONString(),
		"UserUsableGroups":           setting.UserUsableGroups2JSONString(),
		"TopupGroupRatio":            common.TopupGroupRatio2JSONString(),
		"AutoGroups":                 setting.AutoGroups2JsonString(),
		groupSpecialUsableOption:     ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.MarshalJSONString(),
		"ModelRequestRateLimitGroup": setting.ModelRequestRateLimitGroup2JSONString(),
	}
	previousMemory, previousLog := common.MemoryCacheEnabled, LOG_DB
	previousCache := channelCacheSnapshot{groupModels: group2model2channels, channels: channelsIDM, advanced: channel2advancedCustomConfig}
	common.MemoryCacheEnabled, LOG_DB = memory, db
	t.Cleanup(func() {
		common.MemoryCacheEnabled, LOG_DB = previousMemory, previousLog
		group2model2channels, channelsIDM, channel2advancedCustomConfig = previousCache.groupModels, previousCache.channels, previousCache.advanced
		InvalidatePricingCache()
		for key, value := range previous {
			require.NoError(t, updateOptionMap(key, value))
		}
	})
	require.NoError(t, UpdateOptionsBulk(map[string]string{
		"GroupRatio":                 `{"default":1,"vip":0.8,"svip":0.3}`,
		"GroupGroupRatio":            `{"vip":{"vip":0.25},"svip":{"vip":0.7}}`,
		"UserUsableGroups":           `{"default":"standard","vip":"vip members"}`,
		"TopupGroupRatio":            `{"vip":1.2}`,
		"AutoGroups":                 `["svip","vip","default"]`,
		groupSpecialUsableOption:     `{"vip":{"-:svip":""},"default":{"+:vip":"vip members"}}`,
		"ModelRequestRateLimitGroup": `{"vip":[15,10]}`,
	}))
	return db
}

func TestRenameGroupRoutesAndBillsUnderNewNameWithoutRewritingUsage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		memory bool
	}{{"cached", true}, {"database", false}} {
		t.Run(tc.name, func(t *testing.T) {
			db := setupGroupRename(t, tc.memory)
			channel := Channel{Name: "vip", Key: "fixture", Group: "default,vip,svip", Models: "a,b", Status: common.ChannelStatusEnabled, UsedQuota: 550}
			disabled := Channel{Name: "off", Key: "disabled", Group: "vip", Models: "disabled", Status: common.ChannelStatusManuallyDisabled}
			for _, ch := range []*Channel{&channel, &disabled} {
				require.NoError(t, db.Create(ch).Error)
				require.NoError(t, ch.AddAbilities(nil))
			}
			require.NoError(t, InitChannelCache())
			user := User{Username: "vip", Group: "vip", Quota: 120, UsedQuota: 55, SiteId: 7}
			require.NoError(t, db.Create(&user).Error)
			token := Token{Key: "keep-this-key", SiteId: 7, UserId: user.Id, Group: "svip,vip,auto", AutoGroups: `["vip","svip"]`, RemainQuota: 80, UsedQuota: 55}
			require.NoError(t, db.Create(&token).Error)
			log := Log{Type: LogTypeConsume, Group: "vip", UserId: user.Id, TokenId: token.Id, Quota: 55, Other: `{"group_ratio":0.8}`}
			usage := QuotaData{UseGroup: "vip", UserID: user.Id, TokenID: token.Id, Quota: 55}
			task := Task{TaskID: "billed", Group: "vip", Status: TaskStatusSuccess, Quota: 55}
			require.NoError(t, db.Create(&log).Error)
			require.NoError(t, db.Create(&usage).Error)
			require.NoError(t, db.Create(&task).Error)
			require.NoError(t, RenameGroup("vip", "  黄金  "))

			active, err := GetRandomSatisfiedChannel("黄金", "a", 0, "")
			require.NoError(t, err)
			require.NotNil(t, active)
			assert.Equal(t, "default,黄金,svip", active.Group)
			assert.Equal(t, "vip", active.Name)
			assert.Equal(t, channel.UsedQuota, active.UsedQuota)
			old, err := GetRandomSatisfiedChannel("vip", "a", 0, "")
			require.NoError(t, err)
			assert.Nil(t, old)
			assert.ElementsMatch(t, []string{"a", "b"}, GetGroupEnabledModels("黄金"))
			assert.Empty(t, GetGroupEnabledModels("vip"))
			require.NoError(t, db.First(&disabled, disabled.Id).Error)
			assert.Equal(t, "黄金", disabled.Group)
			assert.Equal(t, common.ChannelStatusManuallyDisabled, disabled.Status)
			var updated User
			require.NoError(t, db.First(&updated, user.Id).Error)
			user.Group = "黄金"
			assert.Equal(t, user, updated)
			token.Group = "svip,黄金,auto"
			token.AutoGroups = `["黄金","svip"]`
			assert.Equal(t, token, getTokenFromDB(t, token.Id))
			assert.False(t, ratio_setting.ContainsGroupRatio("vip"))
			assert.Equal(t, 0.8, ratio_setting.GetGroupRatio("黄金"))
			assert.Equal(t, 1.2, common.GetTopupGroupRatio("黄金"))
			assert.Equal(t, []string{"svip", "黄金", "default"}, setting.GetAutoGroups())
			assert.Equal(t, "vip members", setting.GetUserUsableGroupsCopy()["黄金"])
			ratio, ok := ratio_setting.GetGroupGroupRatio("黄金", "黄金")
			assert.True(t, ok)
			assert.Equal(t, 0.25, ratio)
			access, ok := ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.Get("default")
			assert.True(t, ok)
			assert.Equal(t, map[string]string{"+:黄金": "vip members"}, access)
			total, success, ok := setting.GetGroupRateLimit("黄金")
			assert.True(t, ok)
			assert.Equal(t, 15, total)
			assert.Equal(t, 10, success)
			assert.JSONEq(t, `{"default":1,"黄金":0.8,"svip":0.3}`, requireOptionValue(t, db, "GroupRatio"))
			assert.JSONEq(t, `["svip","黄金","default"]`, requireOptionValue(t, db, "AutoGroups"))

			var afterLog Log
			var afterUsage QuotaData
			var afterTask Task
			require.NoError(t, db.First(&afterLog, log.Id).Error)
			require.NoError(t, db.First(&afterUsage, usage.Id).Error)
			require.NoError(t, db.First(&afterTask, task.ID).Error)
			assert.Equal(t, log, afterLog)
			assert.Equal(t, usage, afterUsage)
			assert.Equal(t, task.Group, afterTask.Group)
			assert.Equal(t, task.Quota, afterTask.Quota)
		})
	}
}

func TestRenameGroupLateFailureRollsBackAllTablesAndCaches(t *testing.T) {
	db := setupGroupRename(t, true)
	channel := Channel{Group: "vip,svip", Key: "test", Models: "a", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	require.NoError(t, InitChannelCache())
	user := User{Username: "test", Group: "vip"}
	require.NoError(t, db.Create(&user).Error)
	token := Token{Key: "key", UserId: user.Id, Group: "vip"}
	require.NoError(t, db.Create(&token).Error)
	forced := errors.New("failed to rebuild routing table")
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:rename-failed", func(tx *gorm.DB) {
		if tx.Statement.Table == "abilities" {
			tx.AddError(forced)
		}
	}))
	require.ErrorIs(t, RenameGroup("vip", "gold"), forced)
	assert.True(t, ratio_setting.ContainsGroupRatio("vip"))
	assert.False(t, ratio_setting.ContainsGroupRatio("gold"))
	assert.Equal(t, []string{"svip", "vip", "default"}, setting.GetAutoGroups())
	assert.JSONEq(t, `{"default":1,"vip":0.8,"svip":0.3}`, requireOptionValue(t, db, "GroupRatio"))
	assert.Equal(t, token, getTokenFromDB(t, token.Id))
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, "vip", user.Group)
	require.NoError(t, db.First(&channel, channel.Id).Error)
	assert.Equal(t, "vip,svip", channel.Group)
	assert.Equal(t, []string{"a"}, GetGroupEnabledModels("vip"))
	assert.Empty(t, GetGroupEnabledModels("gold"))
	active, err := GetRandomSatisfiedChannel("vip", "a", 0, "")
	require.NoError(t, err)
	require.NotNil(t, active)
	assert.Equal(t, "vip,svip", active.Group)
}

func TestRenameGroupRejectsUnsafeNamesAndChannelConflicts(t *testing.T) {
	db := setupGroupRename(t, false)
	for _, tc := range []struct{ oldName, newName string }{
		{"default", "new"}, {"auto", "new"}, {"vip", "auto"}, {"vip", "default"}, {"vip", "vip "},
		{"vip", "DEFAULT"}, {"vip", "AuTo"},
		{" vip ", "gold"}, {"vip", " "}, {"vip", "Null"}, {"vip", "ALL"}, {"vip", "x,y"}, {"vip", "+:restricted"},
		{"vip", "x\ny"}, {"vip", strings.Repeat("长", 51)}, {"vip", "__proto__"},
	} {
		require.ErrorIs(t, RenameGroup(tc.oldName, tc.newName), ErrInvalidGroupName)
	}
	require.ErrorIs(t, RenameGroup("gone", "new"), ErrGroupNotFound)
	require.ErrorIs(t, RenameGroup("vip", "svip"), ErrGroupNameConflict)
	legacy := Channel{Key: "k", Group: "vip,aa," + strings.Repeat("g,", 2044) + "g", Models: "a"}
	require.NoError(t, db.Create(&legacy).Error)
	require.ErrorIs(t, RenameGroup("vip", "long"), ErrGroupListTooLong)
	require.ErrorIs(t, RenameGroup("vip", "aa"), ErrGroupNameConflict)
}

func TestRenameGroupSupportsMultipleGroupsBeyondLegacyLimit(t *testing.T) {
	db := setupGroupRename(t, false)
	list := "vip,aa," + strings.Repeat("a", 57)
	channel := Channel{Key: "test", Group: list, Models: "model", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	require.NoError(t, RenameGroup("vip", "gold"))
	var saved Channel
	require.NoError(t, db.First(&saved, channel.Id).Error)
	assert.Equal(t, "gold"+list[3:], saved.Group)
	assert.Equal(t, []string{"model"}, GetGroupEnabledModels("gold"))
}

func TestRenameGroupKeepsAllModelPairsWhenNamesContainDelimiters(t *testing.T) {
	db := setupGroupRename(t, false)
	channel := Channel{Key: "test", Group: "svip,vip", Models: "x|m,m", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, channel.AddAbilities(nil))
	require.NoError(t, RenameGroup("vip", "svip|x"))
	for _, name := range []string{"svip", "svip|x"} {
		assert.ElementsMatch(t, []string{"x|m", "m"}, GetGroupEnabledModels(name))
	}
}

func TestRenameGroupConsolidatesMatchingRatioAliasesWithoutOverwritingLaterEdits(t *testing.T) {
	db := setupGroupRename(t, false)
	require.NoError(t, db.Create(&Option{Key: "group_ratio_setting.group_ratio", Value: `{"vip":0.8,"svip":0.3,"default":1}`}).Error)
	require.NoError(t, RenameGroup("vip", "new"))
	assert.Equal(t, `{"default":1,"new":0.8,"svip":0.3}`, requireOptionValue(t, db, "GroupRatio"))
	assert.JSONEq(t, common.OptionMap["GroupRatio"], common.OptionMap["group_ratio_setting.group_ratio"])
	require.NoError(t, UpdateOption("GroupRatio", `{"default":1,"new":0.6,"svip":0.3}`))
	require.NoError(t, loadOptionsFromDatabase())
	assert.Equal(t, 0.6, ratio_setting.GetGroupRatio("new"))
}

func TestRenameGroupStaleUserCacheCannotUndoGroupOrChangeBalance(t *testing.T) {
	db := setupGroupRename(t, false)
	useUserCacheMiniRedis(t)
	user := User{Username: "reader", Group: "vip", Quota: 200, AuthVersion: 2}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, populateUserCache(user))
	require.NoError(t, cacheDecrUserQuota(user.Id, 50))
	require.NoError(t, RenameGroup("vip", "gold"))
	// A metadata read started before commit and returned after cache refresh.
	require.NoError(t, updateUserCache(user))
	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	assert.Equal(t, "gold", cached.Group)
	assert.Equal(t, 150, cached.Quota)
	assert.Equal(t, user.AuthVersion, cached.AuthVersion)
}

func TestRenameGroupDefersWhileAnUnpricedTaskOrTargetedCampaignUsesIt(t *testing.T) {
	db := setupGroupRename(t, false)
	task := Task{TaskID: "legacy", Group: "vip", Status: TaskStatusInProgress}
	require.NoError(t, db.Create(&task).Error)
	require.ErrorIs(t, RenameGroup("vip", "gold"), ErrGroupInUse)
	assert.True(t, ratio_setting.ContainsGroupRatio("vip"))
	task.PrivateData.BillingContext = &TaskBillingContext{GroupRatio: 0.8}
	require.NoError(t, db.Save(&task).Error)
	campaign := EmailCampaign{Status: EmailCampaignStatusSending, TargetGroup: "vip"}
	require.NoError(t, db.Create(&campaign).Error)
	require.ErrorIs(t, RenameGroup("vip", "gold"), ErrGroupInUse)
	require.NoError(t, db.Model(&campaign).UpdateColumn("status", EmailCampaignStatusCompleted).Error)
	require.NoError(t, RenameGroup("vip", "gold"))
	require.NoError(t, db.First(&task, task.ID).Error)
	require.NoError(t, db.First(&campaign, campaign.Id).Error)
	assert.Equal(t, "vip", task.Group)
	assert.Equal(t, "vip", campaign.TargetGroup)
}
