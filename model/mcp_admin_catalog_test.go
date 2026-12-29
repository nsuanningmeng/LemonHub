package model

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPAdminCatalogSearchReturnsBoundedPagesAndHonorsCancellation(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Ability{}, &Model{}, &Vendor{}, &PrefillGroup{}))
	require.NoError(t, db.Create(&[]Ability{
		{Group: "one", Model: "alpha", ChannelId: 1, Enabled: true}, {Group: "two", Model: "alpha", ChannelId: 2, Enabled: true},
		{Group: "one", Model: "registered", ChannelId: 1, Enabled: true}, {Group: "one", Model: "inactive", ChannelId: 1, Enabled: false},
		{Group: "one", Model: "zulu", ChannelId: 2, Enabled: true},
	}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "registered", Endpoints: strings.Repeat("x", MCPAdminMaxResponseBytes+1)}).Error)
	page, err := MissingModelNames(db.Offset(1).Limit(1))
	require.NoError(t, err)
	assert.Equal(t, []string{"zulu"}, page)
	absent, err := MissingModelNames(db)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "zulu"}, absent)

	vendor := Vendor{Name: "sized", Description: strings.Repeat("a", MCPAdminMaxResponseBytes)}
	require.NoError(t, db.Create(&vendor).Error)
	keyword := "sized"
	_, _, err = ListVendors(db, &keyword, 0, 1, true)
	require.Error(t, err)
	vendors, _, err := SearchVendors("sized", 0, 1)
	require.NoError(t, err)
	require.Len(t, vendors, 1)
	assert.Equal(t, vendor.Description, vendors[0].Description)
	models, _, err := SearchModelsPage(db, "registered", "", "", "", 0, 1, true)
	require.NoError(t, err)
	require.Len(t, models, 1)
	assert.Less(t, len(models[0].Endpoints), MCPAdminMaxResponseBytes, "an oversized legacy mapping cannot fill an entire page")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = MissingModelNames(db.WithContext(ctx))
	assert.ErrorIs(t, err, context.Canceled)
	_, _, err = SearchModelsPage(db.WithContext(ctx), "", "", "", "", 0, 1, true)
	assert.ErrorIs(t, err, context.Canceled)
}

func TestMCPAdminCatalogRejectsLossyLegacyData(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Model{}, &Vendor{}, &PrefillGroup{}))

	vendor := Vendor{Name: "legacy", Description: "visible"}
	require.NoError(t, db.Create(&vendor).Error)
	revision, err := MCPRecordRevision(&vendor)
	require.NoError(t, err)
	observed := WithMCPRecordRevision(t.Context(), revision)
	for _, tc := range []struct{ name, column, value string }{
		{"NUL in description", "description", "visible\x00tail"},
		{"invalid UTF-8 in description", "description", "visible\xff"},
		{"oversized declared varchar", "icon", strings.Repeat("a", MCPAdminMaxResponseBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Model(&Vendor{}).Where("id = ?", vendor.Id).Update(tc.column, tc.value).Error)
			_, _, err := ListVendors(db, nil, 0, 1, true)
			require.Error(t, err)
			require.Error(t, vendor.UpdateContext(observed))
			var stored Vendor
			require.NoError(t, db.First(&stored, vendor.Id).Error)
			if tc.column == "description" {
				assert.Equal(t, tc.value, stored.Description)
			} else {
				assert.Equal(t, tc.value, stored.Icon)
			}
			require.NoError(t, db.Model(&Vendor{}).Where("id = ?", vendor.Id).Updates(map[string]any{"description": vendor.Description, "icon": vendor.Icon}).Error)
		})
	}

	entry := Model{ModelName: "legacy-model"}
	require.NoError(t, db.Create(&entry).Error)
	revision, err = MCPRecordRevision(&entry)
	require.NoError(t, err)
	require.NoError(t, db.Model(&entry).Update("endpoints", "\x00legacy-mapping").Error)
	require.Error(t, entry.UpdateContext(WithMCPRecordRevision(t.Context(), revision), false))
	_, _, err = SearchModelsPage(db, "", "", "", "", 0, 1, true)
	require.Error(t, err)

	group := PrefillGroup{Name: "large stored json", Type: "model", Items: JSONValue(`["visible"]`)}
	require.NoError(t, db.Create(&group).Error)
	revision, err = MCPRecordRevision(&group)
	require.NoError(t, err)
	// A literal NUL is possible in a legacy SQLite JSON column even though
	// it is invalid JSON. Never transfer its unbounded tail or offer a revision.
	raw := string(group.Items) + "\x00" + strings.Repeat("a", MCPAdminMaxResponseBytes)
	require.NoError(t, db.Model(&group).Update("items", raw).Error)
	groups, err := ListPrefillGroups(db, "model", true)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Nil(t, groups[0].Items)
	require.Error(t, group.UpdateContext(WithMCPRecordRevision(t.Context(), revision)))
}

func TestMCPAdminBoundedUserResetNeverPartiallyResets(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&SubscriptionPlan{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &Task{}))
	plan := SubscriptionPlan{Title: "Reset cap"}
	require.NoError(t, db.Create(&plan).Error)
	now := time.Now().Unix()
	subs := []UserSubscription{{UserId: 23, PlanId: plan.Id, Status: "active", EndTime: now + 7200, AmountUsed: 11}, {UserId: 23, PlanId: plan.Id, Status: "active", EndTime: now + 3600, AmountUsed: 22}}
	require.NoError(t, db.Create(&subs).Error)
	_, err := ResetUserSubscriptions(db, 23, plan.Id, false, 1)
	require.Error(t, err)
	var amounts []int64
	require.NoError(t, db.Model(&UserSubscription{}).Order("id").Pluck("amount_used", &amounts).Error)
	assert.Equal(t, []int64{11, 22}, amounts)
	result, err := ResetUserSubscriptions(db, 23, plan.Id, false, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, result.ResetCount)
	require.NoError(t, db.Model(&UserSubscription{}).Order("id").Pluck("amount_used", &amounts).Error)
	assert.Equal(t, []int64{0, 0}, amounts)
}

func TestEmptyPricingSnapshotIsCachedUntilInvalidation(t *testing.T) {
	resetPricingEndpointTestTables(t)
	require.Empty(t, GetPricing())
	require.NoError(t, DB.Create(&Channel{Id: 302, Name: "new", Key: "test", Type: 1, Status: common.ChannelStatusEnabled}).Error)
	insertPricingEndpointAbility(t, 302, "new-model")
	assert.Empty(t, GetPricing(), "fresh empty cache remains a valid snapshot")
	InvalidatePricingCache()
	require.Len(t, GetPricing(), 1)
	assert.Equal(t, "new-model", GetPricing()[0].ModelName)
}

func TestFailedPricingMetadataReadKeepsPublishedSnapshot(t *testing.T) {
	resetPricingEndpointTestTables(t)
	vendor := Vendor{Name: "initial vendor"}
	require.NoError(t, DB.Create(&vendor).Error)
	RefreshPricing()
	before := GetVendors()
	require.NotEmpty(t, before)
	require.NoError(t, DB.Model(&vendor).Update("name", "edited vendor").Error)
	failedReads := 0
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("test:unavailable_catalog_vendor", func(tx *gorm.DB) {
		if tx.Statement.Table == "vendors" {
			failedReads++
			tx.AddError(errors.New("temporary read failure"))
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Query().Remove("test:unavailable_catalog_vendor")) })
	RefreshPricing()
	assert.Equal(t, before, GetVendors())
	InvalidatePricingCache()
	assert.Empty(t, GetVendors())
	assert.Empty(t, GetVendors())
	assert.Equal(t, 2, failedReads, "one explicit refresh and one lazy refresh after invalidation")
}

func TestSubscriptionCustomResetCatchUpHonorsEndAndExactBoundaries(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&UserSubscription{}))
	plan := &SubscriptionPlan{QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 7}
	for _, tc := range []struct {
		name                       string
		end, now, last, next, used int64
	}{
		{"not due", 201, 105, 100, 107, 13},
		{"exact boundary", 201, 121, 121, 128, 0},
		{"between boundaries", 201, 138, 135, 142, 0},
		{"expired before next reset", 140, 250, 135, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub := UserSubscription{StartTime: 100, EndTime: tc.end, LastResetTime: 100, NextResetTime: 107, AmountUsed: 13}
			require.NoError(t, db.Create(&sub).Error)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return maybeResetUserSubscriptionWithPlanTx(tx, &sub, plan, tc.now) }))
			var stored UserSubscription
			require.NoError(t, db.First(&stored, sub.Id).Error)
			assert.Equal(t, tc.last, stored.LastResetTime)
			assert.Equal(t, tc.next, stored.NextResetTime)
			assert.Equal(t, tc.used, stored.AmountUsed)
		})
	}
	plan.QuotaResetCustomSeconds = math.MaxInt64
	assert.Zero(t, calcNextResetTime(time.Unix(100, 0), plan, 0))
}
