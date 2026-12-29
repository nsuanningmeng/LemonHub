package model

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestChannelPriorityPlan(t *testing.T) {
	for _, tc := range []struct {
		name       string
		values     []int64
		id, target int
		position   string
		want       map[int]int64
	}{
		{"midpoint", []int64{100, 80, 0}, 3, 2, "before", map[int]int64{3: 90}},
		{"top preserves peers", []int64{0, 0, 0}, 3, 1, "before", map[int]int64{3: 10}},
		{"bottom", []int64{0, 0, 0}, 1, 3, "after", map[int]int64{1: -10}},
		{"same tier", []int64{100, 80, 0}, 3, 2, "same", map[int]int64{3: 80}},
		{"same slot", []int64{100, 80, 0}, 2, 1, "after", map[int]int64{}},
		{"same tier no op", []int64{0, 0}, 1, 2, "same", map[int]int64{}},
		{"shift smaller upper tier", []int64{100, 99, 99, 0}, 4, 2, "before", map[int]int64{1: 101, 4: 100}},
		{"shift smaller lower tier", []int64{100, 100, 99, 0}, 4, 3, "before", map[int]int64{3: 98, 4: 99}},
		{"shift complete adjacent tiers", []int64{102, 101, 100, 99, 0}, 5, 3, "after", map[int]int64{4: 98, 5: 99}},
		{"upper safe bound", []int64{maxSortablePriority, 0}, 2, 1, "before", map[int]int64{1: maxSortablePriority - 1, 2: maxSortablePriority}},
		{"lower safe bound", []int64{-maxSortablePriority, 0}, 2, 1, "after", map[int]int64{1: -maxSortablePriority + 1, 2: -maxSortablePriority}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := make([]ChannelPriority, len(tc.values))
			for i, value := range tc.values {
				items[i] = ChannelPriority{ID: i + 1, Priority: &value}
			}
			changes, err := planChannelPriorityMove(items, ChannelPriorityMove{ID: tc.id, TargetID: tc.target, Position: tc.position})
			require.NoError(t, err)
			got := map[int]int64{}
			for _, change := range changes {
				require.NotNil(t, change.Priority)
				got[change.ID] = *change.Priority
			}
			assert.Equal(t, tc.want, got)
		})
	}
	_, err := planChannelPriorityMove([]ChannelPriority{{ID: 1}, {ID: 2}}, ChannelPriorityMove{ID: 1, TargetID: 2, Position: "invalid"})
	assert.ErrorIs(t, err, ErrChannelPriorityInvalid)
}

func TestChannelPriorityDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(":memory:")
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
			}
			cfg := &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "priority_test_"}}
			if dialect == "postgres" {
				// Match production: pgx needs a typed prepared parameter for JSON.
				cfg.PrepareStmt = true
			}
			db, err := gorm.Open(driver, cfg)
			require.NoError(t, err)
			// Refuse to reuse or delete pre-existing tables even if a production DSN is supplied.
			require.False(t, db.Migrator().HasTable(&Channel{}), "priority test channels table must not exist")
			require.False(t, db.Migrator().HasTable(&Ability{}), "priority test abilities table must not exist")
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(common.DatabaseType(dialect))
			initCol()
			t.Cleanup(func() {
				require.NoError(t, db.Migrator().DropTable(&Ability{}, &Channel{}))
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				initCol()
				require.NoError(t, sqlDB.Close())
			})
			// The channel stores the entire comma-separated list. Each
			// individual group still fits the original per-group limit.
			type legacyChannel struct {
				Id          int
				Key         string      `gorm:"not null"`
				Group       string      `gorm:"type:varchar(64);default:'default'"`
				ChannelInfo ChannelInfo `gorm:"type:json"`
			}
			table := db.NamingStrategy.TableName("Channel")
			legacy := legacyChannel{Key: "preserve-on-upgrade", Group: "default,legacy"}
			require.NoError(t, db.Table(table).AutoMigrate(&legacyChannel{}))
			if dialect == "mysql" {
				require.NoError(t, db.Exec("ALTER TABLE "+table+" MODIFY COLUMN "+commonGroupCol+
					" VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL DEFAULT 'ops''team' COMMENT 'routing'").Error)
				require.ErrorContains(t, ensureChannelGroupWidth(db, false), "upgrade the primary")
			} else if dialect == "postgres" {
				require.NoError(t, db.Exec("ALTER TABLE "+table+" ALTER COLUMN "+commonGroupCol+
					` TYPE varchar(64) COLLATE "C", ALTER COLUMN `+commonGroupCol+` SET DEFAULT 'ops''team'`).Error)
			}
			require.NoError(t, db.Table(table).Create(&legacy).Error)
			require.NoError(t, migrateChannelTable(db))
			require.NoError(t, db.AutoMigrate(&Ability{}))
			var upgraded Channel
			require.NoError(t, db.First(&upgraded, legacy.Id).Error)
			assert.Equal(t, legacy.Key, upgraded.Key)
			assert.Equal(t, legacy.Group, upgraded.Group)

			const groups = "default,production-chat,production-images,production-audio,production-embeddings"
			require.NoError(t, db.Model(&upgraded).Update("group", groups).Error)
			var expanded Channel
			require.NoError(t, db.First(&expanded, legacy.Id).Error)
			require.Equal(t, groups, expanded.Group)
			require.NoError(t, migrateChannelTable(db))
			if dialect == "mysql" {
				require.NoError(t, ensureChannelGroupWidth(db, false))
				var width int
				var collation, nullable, defaultValue, comment string
				require.NoError(t, db.Raw(`SELECT CHARACTER_MAXIMUM_LENGTH, COLLATION_NAME, IS_NULLABLE,
					COLUMN_DEFAULT, COLUMN_COMMENT FROM information_schema.COLUMNS
					WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'group'`,
					table).Row().Scan(&width, &collation, &nullable, &defaultValue, &comment))
				assert.Equal(t, 4096, width)
				assert.Equal(t, "utf8mb4_bin", collation)
				assert.Equal(t, "NO", nullable)
				assert.Equal(t, "ops'team", defaultValue)
				assert.Equal(t, "routing", comment)
			} else if dialect == "postgres" {
				var width int
				var collation, defaultValue string
				require.NoError(t, db.Raw(`SELECT character_maximum_length, collation_name, column_default
					FROM information_schema.columns WHERE table_schema = current_schema()
					AND table_name = ? AND column_name = 'group'`,
					table).Row().Scan(&width, &collation, &defaultValue))
				assert.Equal(t, 4096, width)
				assert.Equal(t, "C", collation)
				assert.Contains(t, defaultValue, "ops''team")
			}
			var reloaded Channel
			require.NoError(t, db.First(&reloaded, legacy.Id).Error)
			assert.Equal(t, legacy.Key, reloaded.Key)
			assert.Equal(t, groups, reloaded.Group)
			// Non-strict MySQL would silently truncate a route name, leaving
			// channels.models out of sync with abilities.model.
			reloaded.Models = strings.Repeat("模", 255)
			require.NoError(t, reloaded.Update())
			oversize := Channel{Id: reloaded.Id, Models: reloaded.Models + "型"}
			require.ErrorContains(t, oversize.Update(), "255")
			var persisted Channel
			require.NoError(t, db.First(&persisted, legacy.Id).Error)
			require.Equal(t, reloaded.Models, persisted.Models)
			var names []string
			require.NoError(t, db.Model(&Ability{}).Distinct("model").Where("channel_id = ?", legacy.Id).Pluck("model", &names).Error)
			require.Equal(t, []string{reloaded.Models}, names)
			require.NoError(t, reloaded.Delete())

			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("database version: %s", version)
			high, low, zero := int64(100), int64(99), int64(0)
			w1, w2, w3, w4 := uint(11), uint(22), uint(33), uint(44)
			channels := []Channel{
				{Name: "high", Priority: &high, Weight: &w1, Key: "preserved", Status: 1},
				{Name: "low", Priority: &low, Weight: &w2, Status: 1},
				{Name: "peer", Priority: &low, Weight: &w3, Status: 1},
				{Name: "moving", Priority: &zero, Weight: &w4, Status: 1},
			}
			require.NoError(t, db.Create(&channels).Error)
			for _, channel := range channels {
				for _, group := range []string{"default", "second"} {
					require.NoError(t, db.Create(&Ability{Group: group, Model: "test", ChannelId: channel.Id, Priority: channel.Priority, Weight: uint(*channel.Weight), Enabled: true}).Error)
				}
			}
			initial, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			move := ChannelPriorityMove{Revision: initial.Revision, ID: channels[3].Id, TargetID: channels[1].Id, Position: "before", Preview: true}
			preview, err := ReorderChannelPriority(move)
			require.NoError(t, err)
			require.Len(t, preview.Changes, 2)
			unchanged, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			assert.Equal(t, initial, unchanged, "preview does not persist")
			assert.Equal(t, initial.Revision, preview.Revision)
			move.Revision = preview.Revision
			move.Preview = false
			applied, err := ReorderChannelPriority(move)
			require.NoError(t, err)
			assert.Equal(t, preview.Items, applied.Items)
			assert.Equal(t, preview.Changes, applied.Changes)
			assert.NotEqual(t, preview.Revision, applied.Revision)
			for _, change := range applied.Changes {
				var abilities []Ability
				require.NoError(t, db.Where("channel_id = ?", change.ID).Find(&abilities).Error)
				require.Len(t, abilities, 2)
				for _, ability := range abilities {
					assert.Equal(t, change.Priority, ability.Priority)
					assert.True(t, ability.Enabled)
				}
			}
			var saved Channel
			require.NoError(t, db.First(&saved, channels[0].Id).Error)
			assert.Equal(t, "preserved", saved.Key)
			assert.Equal(t, channels[0].Weight, saved.Weight)
			_, err = ReorderChannelPriority(move)
			assert.ErrorIs(t, err, ErrChannelPriorityConflict)
			undo := ChannelPriorityMove{Revision: applied.Revision}
			for _, change := range applied.Changes {
				undo.Restore = append(undo.Restore, ChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
			}
			restored, err := ReorderChannelPriority(undo)
			require.NoError(t, err)
			assert.Equal(t, initial.Items, restored.Items)
			assert.Equal(t, initial.Revision, restored.Revision)
			if dialect != "sqlite" {
				sqlDB.SetMaxOpenConns(2)
			}
			start := make(chan struct{})
			errorsCh := make(chan error, 2)
			var workers sync.WaitGroup
			for range 2 {
				workers.Go(func() { <-start; _, moveErr := ReorderChannelPriority(move); errorsCh <- moveErr })
			}
			close(start)
			workers.Wait()
			close(errorsCh)
			succeeded, conflicted := 0, 0
			for moveErr := range errorsCh {
				if moveErr == nil {
					succeeded++
				} else {
					require.ErrorIs(t, moveErr, ErrChannelPriorityConflict)
					conflicted++
				}
			}
			assert.Equal(t, 1, succeeded)
			assert.Equal(t, 1, conflicted)
			_, err = ReorderChannelPriority(undo)
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			// An ability write failure must roll back every channel change too.
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("priority_test_failure", func(tx *gorm.DB) {
				if tx.Statement.Table == "priority_test_abilities" {
					tx.AddError(errors.New("forced routing write failure"))
				}
			}))
			_, err = ReorderChannelPriority(move)
			require.ErrorContains(t, err, "forced routing write failure")
			require.NoError(t, db.Callback().Update().Remove("priority_test_failure"))
			unchanged, err = GetChannelPriorityOrder()
			require.NoError(t, err)
			assert.Equal(t, initial, unchanged)
			// Null priority is an effective zero and undo must restore the null itself.
			require.NoError(t, db.Model(&Channel{}).Where("id = ?", channels[3].Id).Update("priority", nil).Error)
			nullable, err := GetChannelPriorityOrder()
			require.NoError(t, err)
			var sorted []ChannelPriority
			require.NoError(t, NewChannelSortOptions("priority", "asc", false).Apply(db.Model(&Channel{}).Select("id", "priority")).Find(&sorted).Error)
			assert.Equal(t, []int{channels[3].Id, channels[2].Id, channels[1].Id, channels[0].Id}, []int{sorted[0].ID, sorted[1].ID, sorted[2].ID, sorted[3].ID})
			move.Revision = nullable.Revision
			applied, err = ReorderChannelPriority(move)
			require.NoError(t, err)
			undo = ChannelPriorityMove{Revision: applied.Revision}
			for _, change := range applied.Changes {
				undo.Restore = append(undo.Restore, ChannelPriorityChange{ID: change.ID, Previous: change.Priority, Priority: change.Previous})
			}
			restored, err = ReorderChannelPriority(undo)
			require.NoError(t, err)
			assert.Equal(t, nullable.Items, restored.Items)
			// Legacy priorities outside JavaScript's lossless number range must never be rewritten.
			for _, legacyPriority := range []int64{maxSortablePriority + 1, -maxSortablePriority - 1} {
				require.NoError(t, db.Model(&Channel{}).Where("id = ?", channels[0].Id).Update("priority", legacyPriority).Error)
				require.NoError(t, db.Model(&Ability{}).Where("channel_id = ?", channels[0].Id).Update("priority", legacyPriority).Error)
				before, err := GetChannelPriorityOrder()
				require.NoError(t, err)
				move.Revision = before.Revision
				_, err = ReorderChannelPriority(move)
				require.ErrorIs(t, err, ErrChannelPriorityRange)
				after, err := GetChannelPriorityOrder()
				require.NoError(t, err)
				assert.Equal(t, before, after)
				var abilities []Ability
				require.NoError(t, db.Where("channel_id = ?", channels[0].Id).Find(&abilities).Error)
				require.Len(t, abilities, 2)
				for _, ability := range abilities {
					require.NotNil(t, ability.Priority)
					assert.Equal(t, legacyPriority, *ability.Priority)
				}
			}

			if dialect != "sqlite" {
				// A user-widened column must keep both its full capacity and its data,
				// including when no existing row currently needs the extra width.
				type wideChannel struct {
					Id    int
					Group string `gorm:"type:varchar(5000);default:'default'"`
				}
				require.NoError(t, db.Table(table).AutoMigrate(&wideChannel{}))
				atLimit := strings.Repeat("组,", 2047) + "尾组"
				require.NoError(t, db.Model(&channels[0]).Update("group", atLimit).Error)
				require.NoError(t, migrateChannelTable(db))
				overLimit := atLimit + "甲"
				require.NoError(t, db.Model(&channels[0]).Update("group", overLimit).Error)
				require.NoError(t, migrateChannelTable(db))
				var preserved Channel
				require.NoError(t, db.Select("group").First(&preserved, channels[0].Id).Error)
				assert.Equal(t, overLimit, preserved.Group)
				alter := "ALTER TABLE " + table + " ALTER COLUMN " + commonGroupCol + " TYPE TEXT"
				if dialect == "mysql" {
					alter = "ALTER TABLE " + table + " MODIFY COLUMN " + commonGroupCol + " TEXT CHARACTER SET utf8mb4"
				}
				require.NoError(t, db.Exec(alter).Error)
				require.NoError(t, migrateChannelTable(db))
				var group string
				require.NoError(t, db.Model(&Channel{}).Select("group").Where("id = ?", channels[0].Id).Row().Scan(&group))
				assert.Equal(t, overLimit, group)
			}
			if dialect == "mysql" {
				t.Run("non-unit auto increment", testBatchChannelIDs)
			}
		})
	}
}
