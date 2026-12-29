package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestChannelModelStorageLimit(t *testing.T) {
	setupChannelStatusTest(t)
	tag := "test-model-width"
	name := strings.Repeat("模", 255)
	channel := &Channel{Name: "limited", Tag: &tag, Models: "a," + name, Group: "legacy", Key: "test"}
	require.NoError(t, channel.Insert())
	tooLong := name + "型"
	for _, tc := range []struct {
		name string
		save func() error
	}{
		{"insert", func() error { return (&Channel{Models: tooLong, Key: "test"}).Insert() }},
		{"batch", func() error {
			return BatchInsertChannels([]Channel{{Key: "first", Models: "valid"}, {Key: "second", Models: tooLong}})
		}},
		{"update", func() error { return (&Channel{Id: channel.Id, Models: "b," + tooLong}).Update() }},
		{"tag", func() error { return EditChannelByTag(tag, nil, nil, &tooLong, nil, nil, nil, nil, nil) }},
		{"ability refresh", func() error { c := *channel; c.Models = tooLong; return c.UpdateAbilities(nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorContains(t, tc.save(), "255")
			var rows []Channel
			require.NoError(t, DB.Find(&rows).Error)
			require.Len(t, rows, 1)
			require.Equal(t, channel.Models, rows[0].Models)
			var models []string
			require.NoError(t, DB.Model(&Ability{}).Pluck("model", &models).Error)
			require.ElementsMatch(t, []string{"a", name}, models)
		})
	}
}

func TestChannelWriteRollsBackWhenAbilitiesFail(t *testing.T) {
	setupChannelStatusTest(t)
	tag := "old-tag"
	current := &Channel{Key: "key", Name: "old", Tag: &tag, Group: "g", Models: "m", UsedQuota: 991}
	require.NoError(t, current.Insert())
	fail := errors.New("forced route failure")
	const cb = "test:fail-channel-route"
	require.NoError(t, DB.Callback().Create().Before("gorm:create").Register(cb, func(tx *gorm.DB) {
		if tx.Statement.Table == "abilities" {
			tx.AddError(fail)
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Create().Remove(cb)) })
	next := "new"
	for _, tc := range []struct {
		name string
		save func() error
	}{
		{"insert", func() error { return (&Channel{Key: "key-2", Tag: &tag, Models: next}).Insert() }},
		{"edit", func() error { return (&Channel{Id: current.Id, Models: next, Group: next}).Update() }},
		{"tag", func() error { return EditChannelByTag(tag, &next, nil, &next, &next, nil, nil, nil, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, tc.save(), fail)
			var all []Channel
			require.NoError(t, DB.Find(&all).Error)
			require.Len(t, all, 1)
			require.Equal(t, current.Models, all[0].Models)
			require.Equal(t, current.Group, all[0].Group)
			require.Equal(t, current.Tag, all[0].Tag)
			require.Equal(t, current.UsedQuota, all[0].UsedQuota)
			var abilities []Ability
			require.NoError(t, DB.Find(&abilities).Error)
			require.Len(t, abilities, 1)
			require.Equal(t, current.Id, abilities[0].ChannelId)
			require.Equal(t, current.Models, abilities[0].Model)
			require.Equal(t, current.Group, abilities[0].Group)
		})
	}
}

// The matrix fixture uses one dedicated MySQL connection. Change only that
// connection, without altering the server defaults.
func testBatchChannelIDs(t *testing.T) {
	require.NoError(t, DB.Exec("SET SESSION auto_increment_increment = 2").Error)
	t.Cleanup(func() { require.NoError(t, DB.Exec("SET SESSION auto_increment_increment = DEFAULT").Error) })
	rows := []Channel{{Name: "multi-a", Models: "alpha", Group: "g", Key: "key-a"}, {Name: "multi-b", Models: "beta", Group: "g", Key: "key-b"}, {Name: "multi-c", Models: "gamma", Group: "g", Key: "key-c"}}
	require.NoError(t, BatchInsertChannels(rows))
	for _, row := range rows {
		var stored Channel
		require.NoError(t, DB.Where("name = ?", row.Name).First(&stored).Error)
		require.Equal(t, stored.Id, row.Id)
		var route Ability
		require.NoError(t, DB.Where("model = ?", row.Models).First(&route).Error)
		require.Equal(t, stored.Id, route.ChannelId)
	}
}

func TestChannelUpstreamModelSettingsUsesFreshRoutes(t *testing.T) {
	setupChannelStatusTest(t)
	current := Channel{Name: "old", Key: "key", Group: "old", Models: "m"}
	require.NoError(t, current.Insert())
	stale := current
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", current.Id).Updates(map[string]any{"group": "new", "status": 2}).Error)
	next := "added"
	settings := current.GetOtherSettings()
	require.NoError(t, current.ApplyUpstreamModelSettings(settings, &next))
	require.Equal(t, next, current.Models)
	replacement := "overwritten"
	require.Error(t, stale.ApplyUpstreamModelSettings(settings, &replacement))
	require.Equal(t, "m", stale.Models)
	var stored Channel
	require.NoError(t, DB.First(&stored, current.Id).Error)
	require.Equal(t, next, stored.Models)
	var routes []Ability
	require.NoError(t, DB.Find(&routes).Error)
	require.Len(t, routes, 1)
	require.Equal(t, next, routes[0].Model)
	require.Equal(t, "new", routes[0].Group)
	require.False(t, routes[0].Enabled)
}

func TestChannelMCPRouteListLimit(t *testing.T) {
	setupChannelStatusTest(t)
	current := Channel{Name: "old", Key: "key", Group: "old", Models: "m"}
	require.NoError(t, current.Insert())
	ctx := context.Background()
	snapshot, err := GetMCPChannelRoutes(ctx, current.Id)
	require.NoError(t, err)
	groups := strings.TrimSuffix(strings.Repeat(strings.Repeat("a", 64)+",", 64), ",")
	require.ErrorContains(t, UpdateMCPChannelRouting(ctx, current.Id, MCPChannelPatch{Revision: snapshot.Revision, Groups: &groups}), "4096")
	var stored Channel
	require.NoError(t, DB.First(&stored, current.Id).Error)
	require.Equal(t, current.Group, stored.Group)
}

func TestChannelUpstreamModelSettingsRejectsChangedSource(t *testing.T) {
	setupChannelStatusTest(t)
	for field, replacement := range map[string]any{
		"type":            2,
		"key":             "replacement",
		"base_url":        "https://example.invalid",
		"setting":         `{"proxy":"https://proxy.invalid"}`,
		"header_override": `{"x-target":"changed"}`,
		"other":           "new-source",
	} {
		t.Run(field, func(t *testing.T) {
			snapshot := Channel{Type: 1, Key: "original", Group: "g", Models: "old"}
			require.NoError(t, snapshot.Insert())
			require.NoError(t, DB.Model(&Channel{}).Where("id = ?", snapshot.Id).Updates(map[string]any{field: replacement}).Error)
			settings := snapshot.GetOtherSettings()
			settings.UpstreamModelUpdateLastDetectedModels = []string{"new"}
			next := "new"
			require.ErrorContains(t, snapshot.ApplyUpstreamModelSettings(settings, &next), "渠道配置已更新")
			require.ErrorContains(t, snapshot.ApplyUpstreamModelSettings(settings, nil), "渠道配置已更新")
			var stored Channel
			require.NoError(t, DB.First(&stored, snapshot.Id).Error)
			require.Equal(t, "old", stored.Models)
			require.Empty(t, stored.OtherSettings)
			var routes []Ability
			require.NoError(t, DB.Where("channel_id = ?", snapshot.Id).Find(&routes).Error)
			require.Len(t, routes, 1)
			require.Equal(t, "old", routes[0].Model)
		})
	}
}

func TestDeleteChannelAndRoutesTogether(t *testing.T) {
	for _, action := range []string{"single", "by status", "all disabled"} {
		t.Run(action, func(t *testing.T) {
			setupChannelStatusTest(t)
			auto := Channel{Key: "auto", Models: "m", Group: "old", Status: common.ChannelStatusAutoDisabled}
			manual := Channel{Key: "manual", Models: "m", Group: "old", Status: common.ChannelStatusManuallyDisabled}
			active := Channel{Key: "active", Models: "m", Group: "old", Status: common.ChannelStatusEnabled}
			for _, row := range []*Channel{&auto, &manual, &active} {
				require.NoError(t, row.Insert())
			}
			require.NoError(t, DB.Create(&Log{ChannelId: auto.Id, Type: LogTypeConsume, Quota: 87}).Error)
			require.NoError(t, DB.Create(&Task{ChannelId: auto.Id, Quota: 57, TaskID: "prior"}).Error)
			remove := func() (int64, error) {
				switch action {
				case "single":
					return 1, auto.Delete()
				case "by status":
					return DeleteChannelByStatus(common.ChannelStatusAutoDisabled)
				default:
					return DeleteDisabledChannel()
				}
			}
			checkRows := func(expected ...int) {
				t.Helper()
				var channels, routes []int
				require.NoError(t, DB.Model(&Channel{}).Pluck("id", &channels).Error)
				require.NoError(t, DB.Model(&Ability{}).Pluck("channel_id", &routes).Error)
				require.ElementsMatch(t, expected, channels)
				require.ElementsMatch(t, expected, routes)
			}
			require.NoError(t, DB.Exec("CREATE TRIGGER reject_route_delete BEFORE DELETE ON abilities BEGIN SELECT RAISE(ABORT, 'reject delete'); END").Error)
			_, err := remove()
			require.NoError(t, DB.Exec("DROP TRIGGER reject_route_delete").Error)
			require.ErrorContains(t, err, "reject delete")
			checkRows(auto.Id, manual.Id, active.Id)
			count, err := remove()
			require.NoError(t, err)
			if action == "all disabled" {
				require.EqualValues(t, 2, count)
				checkRows(active.Id)
			} else {
				require.EqualValues(t, 1, count)
				checkRows(manual.Id, active.Id)
			}
			var log Log
			var task Task
			require.NoError(t, DB.Where("channel_id = ?", auto.Id).First(&log).Error)
			require.NoError(t, DB.Where("channel_id = ?", auto.Id).First(&task).Error)
			require.Equal(t, 87, log.Quota)
			require.Equal(t, 57, task.Quota)
		})
	}
}

func TestChannelTagStatusCommitsWithRoutes(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after int
		update        func(string) error
	}{
		{"enable", common.ChannelStatusManuallyDisabled, common.ChannelStatusEnabled, EnableChannelByTag},
		{"disable", common.ChannelStatusEnabled, common.ChannelStatusManuallyDisabled, DisableChannelByTag},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupChannelStatusTest(t)
			tag, other := "target", "other"
			a := Channel{Key: "a", Tag: &tag, Status: tc.before, Models: "m,n"}
			b := Channel{Key: "b", Tag: &tag, Status: tc.before, Models: "m"}
			c := Channel{Key: "c", Tag: &other, Status: tc.before, Models: "n"}
			for _, ch := range []*Channel{&a, &b, &c} {
				require.NoError(t, ch.Insert())
			}
			// Old ability tags may be stale in both directions. Authoritative
			// membership belongs to channels, not the derived routing rows.
			require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", b.Id).Update("tag", other).Error)
			require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", c.Id).Update("tag", tag).Error)
			check := func(ch *Channel, status int) {
				t.Helper()
				var stored Channel
				require.NoError(t, DB.First(&stored, ch.Id).Error)
				require.Equal(t, status, stored.Status)
				var routes []Ability
				require.NoError(t, DB.Where("channel_id = ?", ch.Id).Find(&routes).Error)
				require.Len(t, routes, len(ch.GetModels()))
				for _, route := range routes {
					require.Equal(t, status == common.ChannelStatusEnabled, route.Enabled)
				}
			}
			require.NoError(t, DB.Exec("CREATE TRIGGER reject_tag_status BEFORE UPDATE OF enabled ON abilities BEGIN SELECT RAISE(ABORT, 'reject status'); END").Error)
			err := tc.update(tag)
			require.NoError(t, DB.Exec("DROP TRIGGER reject_tag_status").Error)
			require.ErrorContains(t, err, "reject status")
			for _, ch := range []*Channel{&a, &b, &c} {
				check(ch, tc.before)
			}
			require.NoError(t, tc.update(tag))
			check(&a, tc.after)
			check(&b, tc.after)
			check(&c, tc.before)
		})
	}
}

func TestChannelTagEditUsesCurrentChannelMembership(t *testing.T) {
	setupChannelStatusTest(t)
	tag, other, next := "target", "other", "renamed"
	a := Channel{Key: "a", Tag: &tag, Models: "m", Weight: common.GetPointer(uint(5))}
	b := Channel{Key: "b", Tag: &other, Models: "n", Weight: common.GetPointer(uint(6))}
	require.NoError(t, a.Insert())
	require.NoError(t, b.Insert())
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", a.Id).Update("tag", other).Error)
	require.NoError(t, DB.Model(&Ability{}).Where("channel_id = ?", b.Id).Update("tag", tag).Error)
	require.NoError(t, EditChannelByTag(tag, &next, nil, nil, nil, nil, common.GetPointer(uint(0)), nil, nil))
	var first, second Ability
	require.NoError(t, DB.Where("channel_id = ?", a.Id).First(&first).Error)
	require.NoError(t, DB.Where("channel_id = ?", b.Id).First(&second).Error)
	require.Equal(t, &next, first.Tag)
	require.Zero(t, first.Weight)
	require.Equal(t, &tag, second.Tag)
	require.Equal(t, uint(6), second.Weight)
}
