package model

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCatalogMetadataReplacementPreservesCreationAndNeverCreatesOrRestores(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Vendor{}, &PrefillGroup{}))
	vendor := Vendor{Name: "old vendor", CreatedTime: 10}
	group := PrefillGroup{Name: "old group", Type: "model", Items: JSONValue(`["old"]`), CreatedTime: 20}
	require.NoError(t, db.Create(&vendor).Error)
	require.NoError(t, db.Create(&group).Error)

	vendorReplacement := Vendor{Id: vendor.Id, Name: "new vendor", Status: 0}
	groupReplacement := PrefillGroup{Id: group.Id, Name: "new group", Type: "tag", Items: JSONValue(`[]`)}
	require.NoError(t, vendorReplacement.Update())
	require.NoError(t, groupReplacement.Update())
	require.NoError(t, db.First(&vendor, vendor.Id).Error)
	require.NoError(t, db.First(&group, group.Id).Error)
	assert.Equal(t, "new vendor", vendor.Name)
	assert.Equal(t, 0, vendor.Status)
	assert.Equal(t, int64(10), vendor.CreatedTime)
	assert.Equal(t, "new group", group.Name)
	assert.Equal(t, "[]", string(group.Items))
	assert.Equal(t, int64(20), group.CreatedTime)

	require.NoError(t, db.Delete(&vendor).Error)
	require.NoError(t, db.Delete(&group).Error)
	for _, id := range []int{vendor.Id, 999} {
		row := Vendor{Id: id, Name: "must not exist"}
		require.ErrorIs(t, row.Update(), gorm.ErrRecordNotFound)
		assert.ErrorIs(t, db.First(&Vendor{}, id).Error, gorm.ErrRecordNotFound)
	}
	for _, id := range []int{group.Id, 999} {
		row := PrefillGroup{Id: id, Name: "must not exist"}
		require.ErrorIs(t, row.Update(), gorm.ErrRecordNotFound)
		assert.ErrorIs(t, db.First(&PrefillGroup{}, id).Error, gorm.ErrRecordNotFound)
	}
}

func TestCatalogModelCreationCommitsRequestedFlagsTogether(t *testing.T) {
	db := setupModelSafetyDB(t)
	require.NoError(t, db.AutoMigrate(&Model{}))
	entry := Model{ModelName: "manual only", Status: 0, SyncOfficial: 0}
	require.NoError(t, entry.Insert())
	assert.Zero(t, entry.Status)
	assert.Zero(t, entry.SyncOfficial)
	var stored Model
	require.NoError(t, db.First(&stored, entry.Id).Error)
	assert.Zero(t, stored.Status)
	assert.Zero(t, stored.SyncOfficial)
	entry.Status = 1
	require.NoError(t, entry.UpdateStatus())
	require.NoError(t, db.First(&stored, entry.Id).Error)
	assert.Equal(t, 1, stored.Status)
	assert.Zero(t, stored.SyncOfficial)
	assert.Equal(t, "manual only", stored.ModelName)
	missing := Model{Id: 99, Status: 1}
	assert.ErrorIs(t, missing.UpdateStatus(), gorm.ErrRecordNotFound)
	assert.ErrorIs(t, missing.Update(), gorm.ErrRecordNotFound)

	forced := errors.New("unable to persist requested flags")
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail_model_flags", func(tx *gorm.DB) { tx.AddError(forced) }))
	failed := Model{ModelName: "failed", Status: 0, SyncOfficial: 0}
	require.ErrorIs(t, failed.Insert(), forced)
	assert.ErrorIs(t, db.Where("model_name = ?", "failed").First(&Model{}).Error, gorm.ErrRecordNotFound)
}
