package model

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedSubscriptionResetPlan(t *testing.T, plan *SubscriptionPlan) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&SubscriptionPreConsumeRecord{}))
	require.NoError(t, DB.Create(plan).Error)
}

func seedSubscriptionResetSub(t *testing.T, sub *UserSubscription) {
	t.Helper()
	require.NoError(t, DB.Create(sub).Error)
}

func getSubscriptionResetSub(t *testing.T, id int) UserSubscription {
	t.Helper()
	var sub UserSubscription
	require.NoError(t, DB.Where("id = ?", id).First(&sub).Error)
	return sub
}

func TestAdminResetUserSubscriptionsByPlanResetsAllActiveMatchesAndAdvancesTime(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9101,
		Title:            "Pro",
		PriceAmount:      10,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      1000,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	otherPlan := &SubscriptionPlan{
		Id:               9102,
		Title:            "Basic",
		PriceAmount:      1,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      100,
		QuotaResetPeriod: SubscriptionResetDaily,
	}
	seedSubscriptionResetPlan(t, plan)
	seedSubscriptionResetPlan(t, otherPlan)

	activeEnd := now + 30*24*3600
	expiredEnd := now - 1
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9201, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 300, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9202, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 500, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9203, UserId: 101, PlanId: otherPlan.Id, AmountTotal: 100, AmountUsed: 60, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9204, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 700, StartTime: now - 7200, EndTime: expiredEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now - 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9205, UserId: 102, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 800, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 120})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9206, UserId: 101, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 900, StartTime: now - 3600, EndTime: activeEnd, Status: "cancelled", LastResetTime: now - 3600, NextResetTime: now + 120})

	beforeReset := GetDBTimestamp()
	result, err := AdminResetUserSubscriptionsByPlan(101, plan.Id, true)
	afterReset := GetDBTimestamp()

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, plan.Id, result.PlanId)
	assert.Equal(t, 2, result.MatchedCount)
	assert.Equal(t, 2, result.ResetCount)
	assert.Equal(t, 1, result.UserCount)
	assert.Equal(t, []int{101}, result.AffectedUserIds)
	assert.True(t, result.AdvanceResetTime)

	for _, id := range []int{9201, 9202} {
		sub := getSubscriptionResetSub(t, id)
		assert.Zero(t, sub.AmountUsed)
		assert.GreaterOrEqual(t, sub.LastResetTime, beforeReset)
		assert.LessOrEqual(t, sub.LastResetTime, afterReset)
		assert.Equal(t, calcNextResetTime(time.Unix(sub.LastResetTime, 0), plan, sub.EndTime), sub.NextResetTime)
	}
	assert.EqualValues(t, 60, getSubscriptionResetSub(t, 9203).AmountUsed)
	assert.EqualValues(t, 700, getSubscriptionResetSub(t, 9204).AmountUsed)
	assert.EqualValues(t, 800, getSubscriptionResetSub(t, 9205).AmountUsed)
	assert.EqualValues(t, 900, getSubscriptionResetSub(t, 9206).AmountUsed)
}

func TestAdminResetUserSubscriptionsByPlanKeepsResetTimes(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9301,
		Title:            "Team",
		PriceAmount:      20,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      2000,
		QuotaResetPeriod: SubscriptionResetMonthly,
	}
	seedSubscriptionResetPlan(t, plan)

	lastReset := now - 86400
	nextReset := now + 86400
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9302, UserId: 201, PlanId: plan.Id, AmountTotal: 2000, AmountUsed: 1200, StartTime: now - 172800, EndTime: now + 30*24*3600, Status: "active", LastResetTime: lastReset, NextResetTime: nextReset})

	result, err := AdminResetUserSubscriptionsByPlan(201, plan.Id, false)

	require.NoError(t, err)
	assert.False(t, result.AdvanceResetTime)
	sub := getSubscriptionResetSub(t, 9302)
	assert.Zero(t, sub.AmountUsed)
	assert.Equal(t, lastReset, sub.LastResetTime)
	assert.Equal(t, nextReset, sub.NextResetTime)
}

func TestAdminResetUserSubscriptionsByPlanNoActiveMatchReturnsError(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:            9401,
		Title:         "Expired",
		PriceAmount:   10,
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
	}
	seedSubscriptionResetPlan(t, plan)
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9402, UserId: 301, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 500, StartTime: now - 7200, EndTime: now - 1, Status: "active"})

	result, err := AdminResetUserSubscriptionsByPlan(301, plan.Id, true)

	require.Error(t, err)
	assert.Nil(t, result)
	assert.True(t, strings.Contains(err.Error(), "该用户没有有效的此套餐订阅"))
}

func TestAdminResetPlanSubscriptionsResetsAllActiveUsers(t *testing.T) {
	truncateTables(t)

	now := GetDBTimestamp()
	plan := &SubscriptionPlan{
		Id:               9501,
		Title:            "Business",
		PriceAmount:      30,
		DurationUnit:     SubscriptionDurationMonth,
		DurationValue:    1,
		TotalAmount:      3000,
		QuotaResetPeriod: SubscriptionResetNever,
	}
	seedSubscriptionResetPlan(t, plan)

	activeEnd := now + 30*24*3600
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9502, UserId: 401, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1000, StartTime: now - 3600, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9503, UserId: 401, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1100, StartTime: now - 3500, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9504, UserId: 402, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1200, StartTime: now - 3400, EndTime: activeEnd, Status: "active", LastResetTime: now - 3600, NextResetTime: now + 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9505, UserId: 403, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1300, StartTime: now - 7200, EndTime: now - 1, Status: "active", LastResetTime: now - 3600, NextResetTime: now - 10})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9506, UserId: 404, PlanId: plan.Id, AmountTotal: 3000, AmountUsed: 1400, StartTime: now - 3600, EndTime: activeEnd, Status: "cancelled", LastResetTime: now - 3600, NextResetTime: now + 10})

	result, err := AdminResetPlanSubscriptions(plan.Id, true)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, 3, result.MatchedCount)
	assert.Equal(t, 3, result.ResetCount)
	assert.Equal(t, 2, result.UserCount)
	assert.Equal(t, []int{401, 402}, result.AffectedUserIds)
	for _, id := range []int{9502, 9503, 9504} {
		sub := getSubscriptionResetSub(t, id)
		assert.Zero(t, sub.AmountUsed)
		assert.Zero(t, sub.LastResetTime)
		assert.Zero(t, sub.NextResetTime)
	}
	assert.EqualValues(t, 1300, getSubscriptionResetSub(t, 9505).AmountUsed)
	assert.EqualValues(t, 1400, getSubscriptionResetSub(t, 9506).AmountUsed)
}

func TestAdminResetPlanSubscriptionsNoMatchSucceeds(t *testing.T) {
	truncateTables(t)

	plan := &SubscriptionPlan{
		Id:            9601,
		Title:         "Empty",
		PriceAmount:   10,
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
	}
	seedSubscriptionResetPlan(t, plan)

	result, err := AdminResetPlanSubscriptions(plan.Id, true)

	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Zero(t, result.MatchedCount)
	assert.Zero(t, result.ResetCount)
	assert.Zero(t, result.UserCount)
	assert.Empty(t, result.AffectedUserIds)
}

func TestAdminResetProtectsPendingSubscriptionBilling(t *testing.T) {
	for _, scope := range []string{"one user", "whole plan"} {
		t.Run(scope, func(t *testing.T) {
			fixture := newSubscriptionSettlementFixture(t, 1000, 100)
			other := UserSubscription{UserId: fixture.user.Id, PlanId: fixture.sub.PlanId, AmountTotal: 1000, AmountUsed: 67, StartTime: fixture.sub.StartTime, EndTime: fixture.sub.EndTime - 5, Status: "active"}
			seedSubscriptionResetSub(t, &other)
			reset := func() (*SubscriptionResetResult, error) {
				if scope == "one user" {
					return AdminResetUserSubscriptionsByPlan(fixture.user.Id, fixture.sub.PlanId, false)
				}
				return AdminResetPlanSubscriptions(fixture.sub.PlanId, false)
			}
			result, err := reset()
			require.ErrorIs(t, err, ErrSubscriptionBillingPending)
			assert.Nil(t, result)
			assert.EqualValues(t, 67, getSubscriptionResetSub(t, other.Id).AmountUsed)
			assertSubscriptionSettlementBalances(t, fixture, 100, 1000, 900, 100)

			_, err = SettleSubscriptionBilling(fixture.params)
			require.NoError(t, err)
			result, err = reset()
			require.NoError(t, err)
			assert.Equal(t, 2, result.ResetCount)
			assert.Zero(t, getSubscriptionResetSub(t, other.Id).AmountUsed)
			assertSubscriptionSettlementBalances(t, fixture, 0, 1000, 840, 160)
		})
	}
}

func TestResetDueSubscriptionsRechecksLockedState(t *testing.T) {
	for _, scenario := range []string{"cancelled", "expired", "read error", "active", "reset disabled", "stale plan cache"} {
		t.Run(scenario, func(t *testing.T) {
			truncateTables(t)
			now := GetDBTimestamp()
			plan := SubscriptionPlan{Title: "Reset test", QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 3600}
			if scenario == "reset disabled" {
				plan.QuotaResetPeriod = SubscriptionResetNever
			}
			seedSubscriptionResetPlan(t, &plan)
			InvalidateSubscriptionPlanCache(plan.Id)
			if scenario == "stale plan cache" {
				_, err := getSubscriptionPlanByIdTx(nil, plan.Id)
				require.NoError(t, err)
				require.NoError(t, DB.Model(&plan).UpdateColumn("quota_reset_period", SubscriptionResetNever).Error)
				t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
			}
			sub := UserSubscription{UserId: 91, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 87, StartTime: now - 3700, EndTime: now + 7200, Status: "active", NextResetTime: now - 100}
			if scenario == "expired" {
				sub.EndTime = now - 25
			}
			seedSubscriptionResetSub(t, &sub)
			readErr := errors.New("simulated locked subscription query failure")
			const hook = "test:reset_recheck"
			require.NoError(t, DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*UserSubscription); !ok {
					return
				}
				switch scenario {
				case "cancelled":
					// Simulate a cancellation after the worker listed potential rows.
					tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Model(&UserSubscription{}).Where("id = ?", sub.Id).UpdateColumn("status", "cancelled").Error)
				case "read error":
					tx.AddError(readErr)
				}
			}))
			count, err := ResetDueSubscriptions(20)
			require.NoError(t, DB.Callback().Query().Remove(hook))
			if scenario == "read error" {
				require.ErrorIs(t, err, readErr)
			} else {
				require.NoError(t, err)
			}
			saved := getSubscriptionResetSub(t, sub.Id)
			if scenario == "active" {
				assert.Equal(t, 1, count)
				assert.Zero(t, saved.AmountUsed)
				assert.Greater(t, saved.NextResetTime, now)
				return
			}
			if scenario == "cancelled" {
				assert.Equal(t, "cancelled", saved.Status)
			}
			assert.Zero(t, count)
			assert.EqualValues(t, 87, saved.AmountUsed)
		})
	}
}

func TestPreConsumeIgnoresStaleResetSchedule(t *testing.T) {
	truncateTables(t)
	t.Cleanup(func() {
		require.NoError(t, DB.Where("request_id IN ?", []string{"after-schedule-change", "overrun"}).Delete(&SubscriptionPreConsumeRecord{}).Error)
	})
	now := GetDBTimestamp()
	plan := SubscriptionPlan{Title: "Paused reset", QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 3600}
	seedSubscriptionResetPlan(t, &plan)
	InvalidateSubscriptionPlanCache(plan.Id)
	t.Cleanup(func() { InvalidateSubscriptionPlanCache(plan.Id) })
	_, err := GetSubscriptionPlanById(plan.Id)
	require.NoError(t, err)
	sub := UserSubscription{UserId: 91, PlanId: plan.Id, AmountTotal: 100, AmountUsed: 87, StartTime: now - 3700, EndTime: now + 7200, Status: "active", NextResetTime: now - 100}
	seedSubscriptionResetSub(t, &sub)
	require.NoError(t, DB.Model(&plan).UpdateColumn("quota_reset_period", SubscriptionResetNever).Error)

	// Another node disabled the reset. Reading an old cached plan here would
	// give the subscriber another 87 units before the next scheduled scan.
	receipt, err := PreConsumeUserSubscription("after-schedule-change", sub.UserId, "model", 0, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 87, receipt.AmountUsedBefore)
	assert.EqualValues(t, 97, receipt.AmountUsedAfter)
	_, err = PreConsumeUserSubscription("overrun", sub.UserId, "model", 0, 4)
	assert.ErrorIs(t, err, ErrSubscriptionQuotaInsufficient)
	assert.EqualValues(t, 97, getSubscriptionResetSub(t, sub.Id).AmountUsed)
}

func TestResetDueSubscriptionsSkipsDisabledScheduleBeforeBatchLimit(t *testing.T) {
	truncateTables(t)
	now := GetDBTimestamp()
	for index, period := range []string{SubscriptionResetNever, SubscriptionResetCustom} {
		plan := SubscriptionPlan{Title: period, QuotaResetPeriod: period, QuotaResetCustomSeconds: 3600}
		seedSubscriptionResetPlan(t, &plan)
		sub := UserSubscription{UserId: 93 + index, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 87, StartTime: now - 3700, EndTime: now + 7200, Status: "active", NextResetTime: now - 100 + int64(index)}
		seedSubscriptionResetSub(t, &sub)
	}
	count, err := ResetDueSubscriptions(1)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	var rows []UserSubscription
	require.NoError(t, DB.Order("user_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.EqualValues(t, 87, rows[0].AmountUsed)
	assert.Zero(t, rows[1].AmountUsed)
}

func TestResetDueSubscriptionsReschedulesLengthenedPeriodWithoutClearingUsage(t *testing.T) {
	for _, tc := range []struct {
		name         string
		endAfter     int64
		expiresFirst bool
	}{
		{"next reset in future", 2 * 86400, false},
		{"expires before next reset", 7200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncateTables(t)
			now := GetDBTimestamp()
			plan := SubscriptionPlan{Title: "Rescheduled", QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 3600}
			seedSubscriptionResetPlan(t, &plan)
			delayed := UserSubscription{UserId: 95, PlanId: plan.Id, AmountTotal: 1000, AmountUsed: 87, StartTime: now - 7300, EndTime: now + tc.endAfter, Status: "active", LastResetTime: now - 3700, NextResetTime: now - 100}
			seedSubscriptionResetSub(t, &delayed)
			require.NoError(t, DB.Model(&plan).UpdateColumn("quota_reset_custom_seconds", 86400).Error)

			other := SubscriptionPlan{Title: "Hourly", QuotaResetPeriod: SubscriptionResetCustom, QuotaResetCustomSeconds: 3600}
			seedSubscriptionResetPlan(t, &other)
			due := UserSubscription{UserId: 96, PlanId: other.Id, AmountTotal: 1000, AmountUsed: 42, StartTime: now - 3650, EndTime: now + 7200, Status: "active", NextResetTime: now - 50}
			seedSubscriptionResetSub(t, &due)

			count, err := ResetDueSubscriptions(1)
			require.NoError(t, err)
			assert.Zero(t, count)
			saved := getSubscriptionResetSub(t, delayed.Id)
			assert.Equal(t, delayed.AmountUsed, saved.AmountUsed)
			assert.Equal(t, delayed.LastResetTime, saved.LastResetTime)
			if tc.expiresFirst {
				assert.Zero(t, saved.NextResetTime)
			} else {
				assert.Equal(t, delayed.LastResetTime+86400, saved.NextResetTime)
			}
			// The stale entry must no longer consume the only batch slot.
			count, err = ResetDueSubscriptions(1)
			require.NoError(t, err)
			assert.Equal(t, 1, count)
			assert.Zero(t, getSubscriptionResetSub(t, due.Id).AmountUsed)
		})
	}
}

func TestAdminResetWaitsForSubscriptionTaskAfterSubmissionSettlement(t *testing.T) {
	fixture := newSubscriptionSettlementFixture(t, 1000, 100)
	_, err := SettleSubscriptionBilling(fixture.params)
	require.NoError(t, err)
	task := Task{UserId: fixture.user.Id, TaskID: "subscription-reset", Quota: 160, Status: TaskStatusInProgress, BillingStatus: TaskBillingStatusReady,
		PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: fixture.sub.Id}}
	require.NoError(t, DB.Create(&task).Error)
	_, err = AdminResetUserSubscriptionsByPlan(fixture.user.Id, fixture.sub.PlanId, false)
	require.ErrorIs(t, err, ErrSubscriptionBillingPending)
	assertSubscriptionSettlementBalances(t, fixture, 160, 1000, 840, 160)
	require.NoError(t, DB.Model(&task).Updates(map[string]any{"status": TaskStatusSuccess, "billing_status": TaskBillingStatusCompleting}).Error)
	_, err = AdminResetUserSubscriptionsByPlan(fixture.user.Id, fixture.sub.PlanId, false)
	require.ErrorIs(t, err, ErrSubscriptionBillingPending)
	require.NoError(t, DB.Model(&task).Update("billing_status", TaskBillingStatusReady).Error)
	other := Task{UserId: fixture.user.Id, TaskID: "unrelated", Status: TaskStatusInProgress,
		PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: fixture.sub.Id + 1}}
	require.NoError(t, DB.Create(&other).Error)
	_, err = AdminResetUserSubscriptionsByPlan(fixture.user.Id, fixture.sub.PlanId, false)
	require.NoError(t, err)
	assertSubscriptionSettlementBalances(t, fixture, 0, 1000, 840, 160)
}
