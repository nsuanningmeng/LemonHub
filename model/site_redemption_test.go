package model

import (
	"bytes"
	"errors"
	"math"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestRedemptionProcurementBounds(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Site{}, &SiteWalletLog{}, &Redemption{}))
	site := Site{Name: "redemption purchase bounds", Status: SiteStatusNormal, WalletBalance: math.MaxInt64, DiscountRate: DiscountRateBase}
	require.NoError(t, DB.Create(&site).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Unscoped().Where("site_id = ?", site.Id).Delete(&Redemption{}).Error)
		require.NoError(t, DB.Where("site_id = ?", site.Id).Delete(&SiteWalletLog{}).Error)
		require.NoError(t, DB.Delete(&site).Error)
	})
	for _, tc := range []struct {
		name         string
		quota, count int
		cost         int64
	}{
		{"zero face value", 0, 1, 1},
		{"face value above wallet limit", common.MaxWalletQuota + 1, 1, 1},
		{"batch exceeds code limit", 1, 101, 1},
		{"batch cost exceeds ledger range", 1, 2, math.MaxInt64/2 + 1},
		{"oversized batch cost would still look positive", 1, 5, math.MaxInt64/2 + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			codes, err := GenerateRedemptions(site.Id, 1, "batch", tc.quota, tc.count, 0, tc.cost)
			assert.Error(t, err)
			assert.Zero(t, len(codes))
		})
	}
	var count int64
	require.NoError(t, DB.Model(&SiteWalletLog{}).Where("site_id = ?", site.Id).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, DB.Model(&Redemption{}).Where("site_id = ?", site.Id).Count(&count).Error)
	assert.Zero(t, count)
	balance, err := GetSiteWalletBalance(site.Id)
	require.NoError(t, err)
	require.EqualValues(t, math.MaxInt64, balance)

	codes, err := GenerateRedemptions(site.Id, 1, "batch", common.MaxWalletQuota, 2, 0, math.MaxInt64/2)
	require.NoError(t, err)
	require.Len(t, codes, 2)
	balance, err = GetSiteWalletBalance(site.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, balance)
	var ledger SiteWalletLog
	require.NoError(t, DB.Where("site_id = ?", site.Id).First(&ledger).Error)
	assert.EqualValues(t, -(math.MaxInt64 - 1), ledger.Amount)
}

// TestSearchRedemptionsNumericKeywordSiteScoped is a security regression for 越权: a
// numeric-keyword search (which ORs `id = ?` into the predicate) must still be confined
// to the caller's site scope, so a sub-site admin cannot find another tenant's code by
// guessing its numeric id. Locks in the explicit OR grouping in SearchRedemptions.
func TestSearchRedemptionsNumericKeywordSiteScoped(t *testing.T) {
	if err := DB.AutoMigrate(&Redemption{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const siteA, siteB = 6701, 6702
	DB.Where("site_id IN ?", []int{siteA, siteB}).Delete(&Redemption{})
	defer DB.Where("site_id IN ?", []int{siteA, siteB}).Delete(&Redemption{})

	codeA := &Redemption{SiteId: siteA, Name: "acode", Key: common.GetUUID(), Status: common.RedemptionCodeStatusEnabled, Quota: 1, CreatedTime: common.GetTimestamp()}
	if err := DB.Create(codeA).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	idKw := strconv.Itoa(codeA.Id)

	// From site B's scope, searching site A's numeric id must return nothing.
	res, total, err := SearchRedemptions(idKw, "", 0, 10, siteB)
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if total != 0 || len(res) != 0 {
		t.Fatalf("越权: numeric id search under siteB leaked a site-A code (total=%d)", total)
	}
	// From its own site, it is found.
	if _, total, _ = SearchRedemptions(idKw, "", 0, 10, siteA); total != 1 {
		t.Fatalf("own-site numeric search should find the code, total=%d", total)
	}
	// SiteScopeAll (main admin) finds it.
	if _, total, _ = SearchRedemptions(idKw, "", 0, 10, SiteScopeAll); total != 1 {
		t.Fatalf("SiteScopeAll numeric search should find the code, total=%d", total)
	}
}

func TestRedeemForSiteSynchronizesCacheAndRejectsWalletOverflow(t *testing.T) {
	useUserCacheMiniRedis(t)
	require.NoError(t, DB.AutoMigrate(&Redemption{}, &User{}))
	const siteID = 6789

	seed := func(quota int, codeQuota int) (User, Redemption) {
		user := createReserveTestUser(t, quota)
		require.NoError(t, DB.Model(&User{}).Where("id = ?", user.Id).Update("site_id", siteID).Error)
		user.SiteId = siteID
		require.NoError(t, populateUserCache(user))
		redemption := Redemption{
			SiteId:      siteID,
			UserId:      user.Id,
			Name:        "site-cache-credit",
			Key:         common.GetUUID(),
			Status:      common.RedemptionCodeStatusEnabled,
			Quota:       codeQuota,
			CreatedTime: common.GetTimestamp(),
		}
		require.NoError(t, DB.Create(&redemption).Error)
		t.Cleanup(func() {
			_ = DB.Unscoped().Delete(&redemption).Error
			_ = DB.Unscoped().Delete(&user).Error
		})
		return user, redemption
	}

	t.Run("successful credit is immediately spendable from cache", func(t *testing.T) {
		user, redemption := seed(100, 50)
		quota, err := RedeemForSite(redemption.Key, user.Id, siteID)
		require.NoError(t, err)
		assert.Equal(t, 50, quota)
		assert.Equal(t, 150, getUserQuotaFromDB(t, user.Id))
		cached, cacheErr := cacheGetUserBase(user.Id)
		require.NoError(t, cacheErr)
		assert.Equal(t, 150, cached.Quota)
	})

	t.Run("overflow rolls back code consumption and user credit", func(t *testing.T) {
		user, redemption := seed(common.MaxWalletQuota-5, 10)
		_, err := RedeemForSite(redemption.Key, user.Id, siteID)
		assert.ErrorIs(t, err, ErrRedeemFailed)
		assert.Equal(t, common.MaxWalletQuota-5, getUserQuotaFromDB(t, user.Id))
		var persisted Redemption
		require.NoError(t, DB.First(&persisted, redemption.Id).Error)
		assert.Equal(t, common.RedemptionCodeStatusEnabled, persisted.Status)
	})

	t.Run("main redemption path enforces the same overflow guard", func(t *testing.T) {
		user, redemption := seed(common.MaxWalletQuota-5, 10)
		_, err := Redeem(redemption.Key, user.Id)
		assert.ErrorIs(t, err, ErrRedeemFailed)
		assert.Equal(t, common.MaxWalletQuota-5, getUserQuotaFromDB(t, user.Id))
		var persisted Redemption
		require.NoError(t, DB.First(&persisted, redemption.Id).Error)
		assert.Equal(t, common.RedemptionCodeStatusEnabled, persisted.Status)
	})
}

// TestRedemptionWalletIntegration covers the phase-3 wallet↔redemption invariants:
// generation atomically debits the wallet (and fails wholesale when funds are short),
// void refunds exactly the original cost (原路退), redeem is site-isolated, and the
// ledger stays equal to the balance throughout (reconciliation).
func TestRedemptionWalletIntegration(t *testing.T) {
	if err := DB.AutoMigrate(&Site{}, &SiteWalletLog{}, &Redemption{}, &User{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const siteA, siteB = 6601, 6602
	cleanup := func() {
		DB.Where("id IN ?", []int{siteA, siteB}).Delete(&Site{})
		DB.Where("site_id IN ?", []int{siteA, siteB}).Delete(&SiteWalletLog{})
		DB.Where("site_id IN ?", []int{siteA, siteB}).Delete(&Redemption{})
	}
	cleanup()
	defer cleanup()

	// Site A starts with 1000 厘; cost per code = 100 厘.
	if err := DB.Create(&Site{Id: siteA, Name: "A", Status: SiteStatusNormal, WalletBalance: 1000, DiscountRate: DiscountRateBase}).Error; err != nil {
		t.Fatalf("seed A: %v", err)
	}
	if err := DB.Create(&Site{Id: siteB, Name: "B", Status: SiteStatusNormal, WalletBalance: 500, DiscountRate: DiscountRateBase}).Error; err != nil {
		t.Fatalf("seed B: %v", err)
	}
	const cost = int64(100)

	// 1. Generate 6 codes on A → debit 600; balance 1000→400.
	keys, err := GenerateRedemptions(siteA, 1, "batch", 5000, 6, 0, cost)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(keys) != 6 {
		t.Fatalf("expected 6 keys, got %d", len(keys))
	}
	if bal, _ := GetSiteWalletBalance(siteA); bal != 400 {
		t.Fatalf("after generate balance = %d, want 400", bal)
	}

	// 2. Over-spend is rejected wholesale: 5 more codes cost 500 > 400 remaining.
	if _, err := GenerateRedemptions(siteA, 1, "toomany", 5000, 5, 0, cost); !errors.Is(err, ErrInsufficientWalletBalance) {
		t.Fatalf("expected insufficient balance, got %v", err)
	}
	if bal, _ := GetSiteWalletBalance(siteA); bal != 400 {
		t.Fatalf("balance changed on failed generate: %d", bal)
	}
	var aCount int64
	DB.Model(&Redemption{}).Where("site_id = ?", siteA).Count(&aCount)
	if aCount != 6 {
		t.Fatalf("failed batch leaked codes: %d total", aCount)
	}

	// 3. Void one code → refund 100; balance 400→500. Find a code id.
	var code Redemption
	DB.Where("site_id = ?", siteA).First(&code)
	if err := VoidRedemption(code.Id, siteA, 1); err != nil {
		t.Fatalf("void: %v", err)
	}
	if bal, _ := GetSiteWalletBalance(siteA); bal != 500 {
		t.Fatalf("after void balance = %d, want 500", bal)
	}
	_, err = EditRedemption(t.Context(), code, SiteScopeAll, true)
	require.ErrorIs(t, err, ErrRedemptionEditUnavailable)
	// Voiding again (now disabled) must fail.
	if err := VoidRedemption(code.Id, siteA, 1); err == nil {
		t.Fatal("re-voiding a disabled code must fail")
	}
	// Cross-site void is rejected by ownership.
	var codeA2 Redemption
	DB.Where("site_id = ? AND status = ?", siteA, common.RedemptionCodeStatusEnabled).First(&codeA2)
	if err := VoidRedemption(codeA2.Id, siteB, 1); err == nil {
		t.Fatal("voiding site-A code under site-B scope must be rejected")
	}

	// 4. Redeem is site-isolated. Create a user on site A and redeem an A code from A (ok)
	// but the same code is invalid from site B.
	pw, _ := common.Password2Hash("x")
	u := &User{Username: "redeemer", SiteId: siteA, Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: "redeemaff"}
	if err := DB.Create(u).Error; err != nil {
		t.Fatalf("user: %v", err)
	}
	defer DB.Where("id = ?", u.Id).Delete(&User{})
	// An enabled code from site A.
	var liveCode Redemption
	DB.Where("site_id = ? AND status = ?", siteA, common.RedemptionCodeStatusEnabled).First(&liveCode)
	if _, err := RedeemForSite(liveCode.Key, u.Id, siteB); err == nil {
		t.Fatal("CROSS-SITE: redeeming a site-A code from site B must be invalid")
	}
	if q, err := RedeemForSite(liveCode.Key, u.Id, siteA); err != nil || q != 5000 {
		t.Fatalf("redeem on own site should grant 5000 quota: q=%d err=%v", q, err)
	}
	// Forms opened before redemption can neither clear history nor reopen the code.
	liveCode.Name = "edit from an old form"
	for _, statusOnly := range []bool{false, true} {
		_, err := EditRedemption(t.Context(), liveCode, SiteScopeAll, statusOnly)
		require.ErrorIs(t, err, ErrRedemptionEditUnavailable)
	}
	var used Redemption
	require.NoError(t, DB.First(&used, liveCode.Id).Error)
	assert.Equal(t, common.RedemptionCodeStatusUsed, used.Status)
	assert.Equal(t, u.Id, used.UsedUserId)
	assert.Positive(t, used.RedeemedTime)

	// 5. Reconciliation: balance == ledger sum for both sites (initial balances were set
	// directly, so initial + Σledger == balance). Verify ledger-tracked deltas reconcile.
	// Site A ledger deltas: -600 (gen) +100 (void) = -500; 1000 + (-500) = 500 == balance.
	sumA, _ := SumSiteWalletLogAmount(siteA)
	balA, _ := GetSiteWalletBalance(siteA)
	if 1000+sumA != balA {
		t.Fatalf("site A reconcile: 1000 + Σ(%d) = %d != balance %d", sumA, 1000+sumA, balA)
	}
	// ReconcileSiteWallets includes both sites; site B had no wallet activity (sum 0),
	// so its directly-seeded balance won't equal sum — that's expected for this seeded
	// test (in production the initial recharge is itself a ledger entry). Just assert the
	// function runs and returns both sites.
	results, err := ReconcileSiteWallets()
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var sawA bool
	for _, r := range results {
		if r.SiteId == siteA {
			sawA = true
			if r.LedgerSum != sumA || r.Balance != balA {
				t.Fatalf("reconcile A mismatch: %+v", r)
			}
		}
	}
	if !sawA {
		t.Fatal("reconcile did not include site A")
	}
}

func TestRedemptionPreservesTenantAndSpentHistory(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}, &SiteWalletLog{}, &Site{}))
	owner := createReserveTestUser(t, 7)
	const tenant = 112
	recipient := createReserveTestUser(t, 16)
	require.NoError(t, db.Model(&recipient).Update("site_id", tenant).Error)
	code := Redemption{Key: common.GetUUID(), SiteId: tenant, Quota: 23, Name: "recipient bound"}
	require.NoError(t, db.Create(&code).Error)
	_, err := RedeemForSite(code.Key, owner.Id, tenant)
	require.ErrorIs(t, err, ErrRedeemFailed)
	assert.Equal(t, 7, getUserQuotaFromDB(t, owner.Id))
	var intact Redemption
	require.NoError(t, db.First(&intact, code.Id).Error)
	assert.Equal(t, common.RedemptionCodeStatusEnabled, intact.Status)
	assert.Zero(t, intact.UsedUserId)
	quota, err := Redeem(code.Key, recipient.Id)
	require.NoError(t, err)
	assert.Equal(t, 23, quota)
	assert.Equal(t, 39, getUserQuotaFromDB(t, recipient.Id))

	for _, r := range []Redemption{
		{SiteId: tenant, Key: common.GetUUID(), Quota: 31, CostAmount: 9, UsedUserId: recipient.Id},
		{SiteId: tenant, Key: common.GetUUID(), Quota: 31, CostAmount: 9, RedeemedTime: 11},
	} {
		require.NoError(t, db.Create(&r).Error)
		_, err = RedeemForSite(r.Key, recipient.Id, tenant)
		require.ErrorIs(t, err, ErrRedeemFailed)
		require.Error(t, VoidRedemption(r.Id, tenant, 1))
	}
	var refunds int64
	require.NoError(t, db.Model(&SiteWalletLog{}).Count(&refunds).Error)
	assert.Zero(t, refunds)
	assert.Equal(t, 39, getUserQuotaFromDB(t, recipient.Id))
}

func TestRedemptionCleanupPreservesUnrefundedProcurement(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}, &Site{}, &SiteWalletLog{}))
	site := Site{Name: "refund cleanup", Status: SiteStatusNormal, WalletBalance: 20}
	require.NoError(t, db.Create(&site).Error)
	keys, err := GenerateRedemptions(site.Id, 1, "expired", 50, 2, common.GetTimestamp()-1, 4)
	require.NoError(t, err)
	require.Len(t, keys, 2)
	var codes []Redemption
	require.NoError(t, db.Where("site_id = ?", site.Id).Order("id ASC").Find(&codes).Error)
	require.Len(t, codes, 2)
	require.ErrorIs(t, DeleteRedemptionById(codes[0].Id), ErrRedemptionNeedsRefund)
	require.NoError(t, db.Model(&codes[1]).Update("status", common.RedemptionCodeStatusDisabled).Error)
	page, _, err := GetAllRedemptions(0, 10, site.Id)
	require.NoError(t, err)
	require.NoError(t, SetRedemptionVoidEligibility(t.Context(), site.Id, page))
	require.Len(t, page, 2)
	assert.Equal(t, codes[1].Id, page[0].Id)
	assert.True(t, *page[0].CanVoid)
	assert.True(t, *page[1].CanVoid)
	n, err := DeleteInvalidRedemptions()
	require.NoError(t, err)
	assert.Zero(t, n)
	// If later recharges have filled the wallet, neither the refund nor the
	// state transition can commit. Retrying once capacity exists must work.
	require.NoError(t, db.Model(&site).Update("wallet_balance", int64(math.MaxInt64-1)).Error)
	require.Error(t, VoidRedemption(codes[0].Id, site.Id, 1))
	var pending Redemption
	require.NoError(t, db.First(&pending, codes[0].Id).Error)
	assert.Equal(t, common.RedemptionCodeStatusEnabled, pending.Status)
	var refunds int64
	require.NoError(t, db.Model(&SiteWalletLog{}).Where("site_id = ? AND type = ?", site.Id, WalletLogTypeRedemptionVoid).Count(&refunds).Error)
	assert.Zero(t, refunds)
	require.NoError(t, db.Model(&site).Update("wallet_balance", int64(12)).Error)
	require.NoError(t, VoidRedemption(codes[0].Id, site.Id, 1))
	// A paused purchase needs no status change. Concurrent voids must still
	// make exactly one wallet credit and one terminal ledger entry.
	partial := make(chan error, 2)
	for range 2 {
		go func() { partial <- VoidRedemption(codes[1].Id, site.Id, 1) }()
	}
	first, second := <-partial, <-partial
	assert.NotEqual(t, first == nil, second == nil)
	require.ErrorIs(t, VoidRedemption(codes[1].Id, site.Id, 1), ErrRedemptionAlreadyRefunded)
	page, _, err = SearchRedemptions("expired", strconv.Itoa(common.RedemptionCodeStatusDisabled), 0, 10, site.Id)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.NoError(t, SetRedemptionVoidEligibility(t.Context(), site.Id, page))
	assert.False(t, *page[0].CanVoid)
	assert.False(t, *page[1].CanVoid)
	received, err := GetSiteWalletBalance(site.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 20, received)
	// Rows accidentally re-enabled by older versions still carry their refund.
	require.NoError(t, db.Model(&codes[0]).Updates(map[string]any{"status": common.RedemptionCodeStatusEnabled, "expired_time": 0}).Error)
	page, _, err = GetAllRedemptions(0, 10, site.Id)
	require.NoError(t, err)
	require.NoError(t, SetRedemptionVoidEligibility(t.Context(), site.Id, page))
	require.Len(t, page, 2)
	assert.False(t, *page[0].CanVoid)
	assert.False(t, *page[1].CanVoid)
	user := createReserveTestUser(t, 3)
	require.NoError(t, db.Model(&user).Update("site_id", site.Id).Error)
	_, err = RedeemForSite(codes[0].Key, user.Id, site.Id)
	require.ErrorIs(t, err, ErrRedeemFailed)
	require.Error(t, VoidRedemption(codes[0].Id, site.Id, 1))
	assert.Equal(t, 3, getUserQuotaFromDB(t, user.Id))
	received, err = GetSiteWalletBalance(site.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 20, received)
	require.NoError(t, DeleteRedemptionById(codes[0].Id))
	n, err = DeleteInvalidRedemptions()
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	var count int64
	require.NoError(t, db.Model(&Redemption{}).Count(&count).Error)
	assert.Zero(t, count)
	ledger, err := SumSiteWalletLogAmount(site.Id)
	require.NoError(t, err)
	assert.Zero(t, ledger)
}

func TestRedemptionSQLTracesExcludeBearerCodes(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Redemption{}))
	owner := createReserveTestUser(t, 1)
	var trace bytes.Buffer
	oldDebug := common.DebugEnabled
	common.DebugEnabled = true
	t.Cleanup(func() { common.DebugEnabled = oldDebug })
	DB = db.Session(&gorm.Session{Logger: newGormLogger(&trace).LogMode(gormlogger.Info)})
	codes, err := GenerateRedemptions(0, owner.Id, "gift", 3, 1, 0, 0)
	require.NoError(t, err)
	require.Len(t, codes, 1)
	_, err = RedeemForSite(codes[0], owner.Id, 0)
	require.NoError(t, err)
	assert.NotContains(t, trace.String(), codes[0])
}
