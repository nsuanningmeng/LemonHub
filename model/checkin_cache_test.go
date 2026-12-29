package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setCheckinReward(t *testing.T, minQuota, maxQuota int) {
	t.Helper()
	settings := operation_setting.GetCheckinSetting()
	original := *settings
	t.Cleanup(func() { *settings = original })
	*settings = operation_setting.CheckinSetting{Enabled: true, MinQuota: minQuota, MaxQuota: maxQuota}
}

func TestCheckinRejectsUnsafeRewardRange(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Checkin{}, &User{}))
	user := createReserveTestUser(t, 100)
	t.Cleanup(func() {
		_ = DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error
		_ = DB.Unscoped().Delete(&user).Error
	})
	for _, bounds := range [][2]int{{10, 5}, {-1, 20}, {0, common.MaxWalletQuota + 1}} {
		setCheckinReward(t, bounds[0], bounds[1])
		_, err := UserCheckin(user.Id)
		require.Error(t, err)
	}
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	var count int64
	require.NoError(t, DB.Model(&Checkin{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTransactionalCheckinCreditIsSynchronouslyVisibleInCache(t *testing.T) {
	useUserCacheMiniRedis(t)
	require.NoError(t, DB.AutoMigrate(&Checkin{}, &User{}))
	user := createReserveTestUser(t, 100)
	require.NoError(t, populateUserCache(user))
	setCheckinReward(t, 25, 25)
	t.Cleanup(func() {
		_ = DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error
		_ = DB.Unscoped().Delete(&user).Error
	})

	_, err := UserCheckin(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 125, getUserQuotaFromDB(t, user.Id))
	cached, cacheErr := cacheGetUserBase(user.Id)
	require.NoError(t, cacheErr)
	assert.Equal(t, 125, cached.Quota)
}

func TestCheckinCreditRejectsWalletOverflowAtomically(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Checkin{}, &User{}))

	setCheckinReward(t, 10, 10)
	user := createReserveTestUser(t, common.MaxWalletQuota-5)
	t.Cleanup(func() {
		_ = DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error
		_ = DB.Unscoped().Delete(&user).Error
	})

	_, err := UserCheckin(user.Id)
	require.Error(t, err)
	assert.Equal(t, common.MaxWalletQuota-5, getUserQuotaFromDB(t, user.Id))
	var count int64
	require.NoError(t, DB.Model(&Checkin{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
}

func TestUserCheckinSQLiteCreditErrorCannotLeaveRetryableDoubleCredit(t *testing.T) {
	useUserCacheMiniRedis(t)
	require.NoError(t, DB.AutoMigrate(&Checkin{}))
	setCheckinReward(t, 25, 25)
	user := createReserveTestUser(t, 100)
	t.Cleanup(func() {
		_ = DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error
		_ = DB.Unscoped().Delete(&user).Error
	})
	require.NoError(t, populateUserCache(user))

	// A driver error after the wallet UPDATE must not commit a credit and
	// then delete the daily receipt, which would make another credit possible.
	injectPostCommitUpdateError(t, "users")
	_, err := UserCheckin(user.Id)
	require.Error(t, err)
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	var count int64
	require.NoError(t, DB.Model(&Checkin{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
	cached, err := cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 100, cached.Quota)

	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			_, err := UserCheckin(user.Id)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	_, err = UserCheckin(user.Id)
	require.Error(t, err)
	var receipts []Checkin
	require.NoError(t, DB.Where("user_id = ?", user.Id).Find(&receipts).Error)
	require.Len(t, receipts, 1)
	assert.Equal(t, 25, receipts[0].QuotaAwarded)
	assert.Equal(t, 125, getUserQuotaFromDB(t, user.Id))
	cached, err = cacheGetUserBase(user.Id)
	require.NoError(t, err)
	assert.Equal(t, 125, cached.Quota)
}

func TestCheckinZeroRewardRequiresExistingUserAndDailyReceipt(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Checkin{}, &User{}))
	user := createReserveTestUser(t, 100)
	t.Cleanup(func() {
		_ = DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error
		_ = DB.Unscoped().Delete(&user).Error
	})
	setCheckinReward(t, 0, 0)
	receipt, err := UserCheckin(user.Id)
	require.NoError(t, err)
	assert.Zero(t, receipt.QuotaAwarded)
	assert.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	_, err = UserCheckin(user.Id)
	require.Error(t, err)
	require.NoError(t, DB.Where("user_id = ?", user.Id).Delete(&Checkin{}).Error)
	require.NoError(t, DB.Delete(&user).Error)
	_, err = UserCheckin(user.Id)
	require.Error(t, err)
	var count int64
	require.NoError(t, DB.Model(&Checkin{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)
}
