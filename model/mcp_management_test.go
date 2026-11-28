package model

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPChannelAndLogListsRejectOversizedHistoricIdentifiers(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Log{}))
	previous, previousDialect := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { LOG_DB = previous; common.SetLogDatabaseType(previousDialect) })
	ctx := context.Background()
	// An embedded NUL in a legacy SQLite text column must not hide the suffix.
	value := "raw\x00" + strings.Repeat("界", 500)
	channel := Channel{Name: value, Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	rows, err := ListMCPChannels(ctx, channel.Id, 0, 1)
	require.ErrorIs(t, err, ErrMCPListTextTooLarge)
	assert.Empty(t, rows)
	status, err := GetMCPChannelStatus(ctx, channel.Id)
	require.NoError(t, err)
	assert.Equal(t, common.ChannelStatusEnabled, status)

	entry := Log{CreatedAt: 10, Type: LogTypeConsume, ModelName: value}
	require.NoError(t, db.Create(&entry).Error)
	logs, err := (MCPUsageFilter{Start: 10, End: 10, SiteScope: SiteScopeAll}).Logs(ctx, 0, 1)
	require.ErrorIs(t, err, ErrMCPListTextTooLarge)
	assert.Empty(t, logs)
	var stored Log
	require.NoError(t, db.First(&stored, entry.Id).Error)
	assert.Equal(t, value, stored.ModelName)
}

func TestMCPProfileEditsPreserveAccountAndEnforceTargetScope(t *testing.T) {
	db := setupModelSafetyDB(t)
	secret := "a-private-token"
	user := User{Username: "operator-test", Password: "private-hash", AccessToken: &secret, Group: "paid", DisplayName: "Keep", Quota: 45000, Role: common.RoleCommonUser, SiteId: 7}
	require.NoError(t, db.Create(&user).Error)
	ctx := context.Background()
	belowAdmin, err := FindMCPUsers(ctx, common.RoleSubSiteAdmin, 7, user.Id, "")
	require.NoError(t, err)
	assert.Empty(t, belowAdmin)
	profiles, err := FindMCPUsers(ctx, common.RoleAdminUser, 7, user.Id, "")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	base := profiles[0].Revision
	remark := "reviewed"
	revision, err := EditMCPUserProfile(ctx, common.RoleAdminUser, 7, user.Id, nil, &remark, base)
	require.NoError(t, err)
	assert.NotEqual(t, base, revision)
	replacement := "Blocked"
	_, err = EditMCPUserProfile(ctx, common.RoleAdminUser, 7, user.Id, &replacement, nil, base)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	var changed User
	require.NoError(t, db.First(&changed, user.Id).Error)
	assert.Equal(t, "Keep", changed.DisplayName)
	assert.Equal(t, user.Group, changed.Group)
	assert.Equal(t, user.Quota, changed.Quota)
	assert.Equal(t, user.Password, changed.Password)
	assert.Equal(t, user.AccessToken, changed.AccessToken)
	assert.Equal(t, user.AuthVersion, changed.AuthVersion)
	assert.Equal(t, remark, changed.Remark)

	profiles, err = FindMCPUsers(ctx, common.RoleAdminUser, SiteScopeAll, 0, user.Username)
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	assert.Equal(t, revision, profiles[0].Revision)
	content, err := common.Marshal(profiles)
	require.NoError(t, err)
	assert.NotContains(t, string(content), secret)
	assert.NotContains(t, string(content), user.Password)
	assert.NotContains(t, string(content), remark)

	_, err = EditMCPUserProfile(ctx, common.RoleRootUser, 0, user.Id, &replacement, nil, revision)
	require.Error(t, err)
	require.NoError(t, db.Model(&user).Update("role", common.RoleAdminUser).Error)
	_, err = EditMCPUserProfile(ctx, common.RoleAdminUser, SiteScopeAll, user.Id, &replacement, nil, revision)
	require.Error(t, err)
	profiles, err = FindMCPUsers(ctx, common.RoleAdminUser, SiteScopeAll, user.Id, "")
	require.NoError(t, err)
	assert.Empty(t, profiles)
	require.NoError(t, db.First(&changed, user.Id).Error)
	assert.Equal(t, "Keep", changed.DisplayName)
}

func TestMCPChannelPatchUpdatesRoutingCopyAtomically(t *testing.T) {
	db := setupModelSafetyDB(t)
	initCol()
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	header := "secret-header"
	channel := Channel{Name: "Current", Key: "private-key", HeaderOverride: &header, Group: "paid"}
	require.NoError(t, db.Create(&channel).Error)
	ability := Ability{ChannelId: channel.Id, Group: "paid", Model: "a", Enabled: true, Weight: 17}
	require.NoError(t, db.Create(&ability).Error)
	ctx := context.Background()
	zero := 0
	tag := "reviewed"
	before, err := GetMCPChannelRoutes(ctx, channel.Id)
	require.NoError(t, err)
	require.NoError(t, UpdateMCPChannelRouting(ctx, channel.Id, MCPChannelPatch{Revision: before.Revision, Weight: &zero, Tag: &tag}))
	var stored Channel
	require.NoError(t, db.First(&stored, channel.Id).Error)
	require.NotNil(t, stored.Weight)
	assert.Equal(t, uint(0), *stored.Weight)
	assert.Equal(t, &tag, stored.Tag)
	assert.Equal(t, channel.Key, stored.Key)
	assert.Equal(t, channel.HeaderOverride, stored.HeaderOverride)
	require.NoError(t, db.First(&ability).Error)
	assert.Equal(t, uint(0), ability.Weight)
	assert.Equal(t, &tag, ability.Tag)
	require.True(t, ability.Enabled)
	rows, err := ListMCPChannels(ctx, channel.Id, 0, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	data, err := common.Marshal(rows)
	require.NoError(t, err)
	assert.NotContains(t, string(data), channel.Key)
	assert.NotContains(t, string(data), header)

	// A model/group edit replaces *all* obsolete abilities, preserving status, weight and tag.
	models, groups := "m1,m2", "paid,fallback"
	require.ErrorIs(t, UpdateMCPChannelRouting(ctx, channel.Id, MCPChannelPatch{Revision: before.Revision, Models: &models, Groups: &groups}), ErrMCPRecordChanged)
	current, err := GetMCPChannelRoutes(ctx, channel.Id)
	require.NoError(t, err)
	assert.Equal(t, before.Models, current.Models)
	assert.Equal(t, before.Group, current.Group)
	require.NoError(t, UpdateMCPChannelRouting(ctx, channel.Id, MCPChannelPatch{Revision: current.Revision, Models: &models, Groups: &groups}))
	routes, err := GetMCPChannelRoutes(ctx, channel.Id)
	require.NoError(t, err)
	assert.Equal(t, models, routes.Models)
	assert.Equal(t, groups, routes.Group)
	var updatedAbilities []Ability
	require.NoError(t, db.Where("channel_id = ?", channel.Id).Find(&updatedAbilities).Error)
	require.Len(t, updatedAbilities, 4)
	for _, routing := range updatedAbilities {
		assert.Contains(t, []string{"m1", "m2"}, routing.Model)
		assert.Contains(t, []string{"paid", "fallback"}, routing.Group)
		assert.True(t, routing.Enabled)
		assert.Equal(t, uint(0), routing.Weight)
		assert.Equal(t, &tag, routing.Tag)
	}

	// A failed ability write must roll back changes already made to the channel.
	require.NoError(t, db.Migrator().DropTable(&Ability{}))
	weight := 15
	name := "Should be rolled back"
	require.Error(t, UpdateMCPChannelRouting(ctx, channel.Id, MCPChannelPatch{Revision: routes.Revision, Name: &name, Weight: &weight}))
	require.NoError(t, db.First(&stored, channel.Id).Error)
	assert.Equal(t, channel.Name, stored.Name)
	assert.Equal(t, uint(0), *stored.Weight)
}

func TestMCPUsageLogsAndTotalsHonorScopeAndHidePrivateFields(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Log{}))
	oldLogDB, oldDialect := LOG_DB, common.LogDatabaseType()
	LOG_DB = db
	common.SetLogDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { LOG_DB = oldLogDB; common.SetLogDatabaseType(oldDialect) })
	inclusive := int64(120)
	rows := []Log{
		{Type: LogTypeConsume, SiteId: 1, UserId: 7, ChannelId: 9, ModelName: "grok", CreatedAt: 100, Quota: 21, RequestId: "consume-1", PromptTokens: 3, InputTokensTotal: &inclusive, CompletionTokens: 5, Other: "private-payload", Content: "private-message", Ip: "private-address", TokenName: "private-token"},
		{Type: LogTypeConsume, SiteId: 1, UserId: 8, ChannelId: 9, ModelName: "grok", CreatedAt: 101, Quota: 10, RequestId: "consume-2"},
		{Type: LogTypeError, SiteId: 1, UserId: 7, ChannelId: 9, ModelName: "grok", CreatedAt: 102, Quota: 99, RequestId: "error"},
		{Type: LogTypeManage, SiteId: 1, UserId: 7, ChannelId: 9, ModelName: "grok", CreatedAt: 102, Quota: 999, RequestId: "management"},
		{Type: LogTypeConsume, SiteId: 2, UserId: 7, ChannelId: 9, ModelName: "grok", CreatedAt: 100, Quota: 3000, RequestId: "other-site"},
		{Type: LogTypeConsume, SiteId: 1, UserId: 7, ChannelId: 9, ModelName: "grok", CreatedAt: 104, Quota: 6000, RequestId: "later"},
	}
	require.NoError(t, db.Create(&rows).Error)
	filter := MCPUsageFilter{Start: 100, End: 102, SiteScope: 1, ChannelID: 9, Model: "grok"}
	ctx := context.Background()
	logs, err := filter.Logs(ctx, 0, 4)
	require.NoError(t, err)
	require.Len(t, logs, 3)
	assert.Equal(t, "error", logs[0].RequestID)
	data, err := common.Marshal(logs)
	require.NoError(t, err)
	for _, private := range []string{"private-", "management", "later", "other-site"} {
		assert.NotContains(t, string(data), private)
	}
	total, err := filter.Summary(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(31), total.Quota)
	assert.Equal(t, int64(125), total.Tokens)
	assert.Equal(t, int64(2), total.Requests)
	top, err := filter.TopUsers(ctx, 1)
	require.NoError(t, err)
	require.Len(t, top, 1)
	assert.Equal(t, 7, top[0].UserID)
	assert.Equal(t, int64(21), top[0].Quota)
	filter.UserID = 8
	filtered, err := filter.Summary(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(10), filtered.Quota)
}

func TestMCPChannelPriorityHonorsCanceledRequest(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	channel := Channel{Name: "Primary", Key: "secret"}
	require.NoError(t, db.Create(&channel).Error)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := GetChannelPriorityOrderWithContext(ctx)
	require.ErrorIs(t, err, context.Canceled)
	_, err = ReorderChannelPriorityWithContext(ctx, ChannelPriorityMove{ID: channel.Id})
	require.ErrorIs(t, err, context.Canceled)
}

func TestMCPPriorityLimitsNeverPublishPartialOrder(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	var channels []Channel
	for _, priority := range []int64{100, 99, 99, 0} {
		channels = append(channels, Channel{Name: "test", Key: "unused", Priority: &priority})
	}
	require.NoError(t, db.Create(&channels).Error)
	ctx := t.Context()
	initial, err := GetChannelPriorityOrderWithContext(ctx)
	require.NoError(t, err)
	partial, err := readChannelPriorityOrder(db.WithContext(ctx), 2)
	require.ErrorIs(t, err, ErrMCPPrioritySnapshotLimit)
	assert.Empty(t, partial.Revision)
	move := ChannelPriorityMove{ID: channels[3].Id, TargetID: channels[1].Id, Position: "before", Revision: initial.Revision}
	_, err = reorderChannelPriority(ctx, move, 3, 100)
	require.ErrorIs(t, err, ErrMCPPrioritySnapshotLimit)
	move.Preview = true
	preview, err := reorderChannelPriority(ctx, move, 4, 1)
	require.NoError(t, err)
	require.Len(t, preview.Changes, 2)
	move.Preview = false
	_, err = reorderChannelPriority(ctx, move, 4, 1)
	require.ErrorIs(t, err, ErrMCPPriorityChangeLimit)
	current, err := GetChannelPriorityOrderWithContext(ctx)
	require.NoError(t, err)
	assert.Equal(t, initial, current)
}

func TestMCPChannelStatusChecksObservedStateInsideTransaction(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}))
	channel := Channel{Name: "test", Key: "unused", Status: common.ChannelStatusAutoDisabled}
	require.NoError(t, db.Create(&channel).Error)
	ctx := t.Context()
	changed, err := UpdateMCPChannelStatus(ctx, channel.Id, common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled)
	require.ErrorIs(t, err, ErrMCPChannelStatusChanged)
	assert.False(t, changed)
	var stored Channel
	require.NoError(t, db.First(&stored, channel.Id).Error)
	assert.Equal(t, common.ChannelStatusAutoDisabled, stored.Status)
	changed, err = UpdateMCPChannelStatus(ctx, channel.Id, common.ChannelStatusAutoDisabled, common.ChannelStatusEnabled)
	require.NoError(t, err)
	assert.True(t, changed)
	changed, err = UpdateMCPChannelStatus(ctx, channel.Id, common.ChannelStatusAutoDisabled, common.ChannelStatusEnabled)
	require.NoError(t, err)
	assert.False(t, changed)
}
