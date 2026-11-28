package model

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPPublicSettingCompareAndSetUsesCommittedText(t *testing.T) {
	db := setupModelSafetyDB(t)
	ctx := context.Background()
	first, err := ReadMCPPublicSetting(ctx, "Notice")
	require.NoError(t, err)
	require.Empty(t, first.Value)
	optionWriterMu.Lock()
	_, busy := UpdateMCPPublicSetting(ctx, "Notice", "overlap", first.Revision)
	optionWriterMu.Unlock()
	require.ErrorIs(t, busy, ErrMCPSettingBusy)
	_, err = UpdateMCPPublicSetting(ctx, "Notice", "missing precondition", "")
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	rev, err := UpdateMCPPublicSetting(ctx, "Notice", "first draft", first.Revision)
	require.NoError(t, err)
	assert.Equal(t, "first draft", common.OptionMap["Notice"])

	// Another node committed an edit and this node still serves its old cache.
	require.NoError(t, db.Model(&Option{}).Where(map[string]any{"key": "Notice"}).Update("value", "remote edit").Error)
	_, err = UpdateMCPPublicSetting(ctx, "Notice", "stale draft", rev)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	current, err := ReadMCPPublicSetting(ctx, "Notice")
	require.NoError(t, err)
	assert.Equal(t, "remote edit", current.Value)
	assert.NotEqual(t, rev, current.Revision)
	assert.Equal(t, "first draft", common.OptionMap["Notice"])

	forced := errors.New("write canceled")
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:mcp_setting_write_error", func(tx *gorm.DB) { tx.AddError(forced) }))
	receipt, err := UpdateMCPPublicSetting(ctx, "Notice", "new draft", current.Revision)
	require.ErrorIs(t, err, forced)
	assert.Empty(t, receipt)
	after, err := ReadMCPPublicSetting(ctx, "Notice")
	require.NoError(t, err)
	assert.Equal(t, current, after)
	assert.Equal(t, "first draft", common.OptionMap["Notice"])
}

func TestMCPPublicSettingSeparatesAbsentDefaultsAndLimitsOldValues(t *testing.T) {
	db := setupModelSafetyDB(t)
	ctx := context.Background()
	before, err := ReadMCPPublicSetting(ctx, "SystemName")
	require.NoError(t, err)
	require.Equal(t, common.DefaultSystemName, before.Value)
	require.NoError(t, db.Create(&Option{Key: "SystemName", Value: before.Value}).Error)
	_, err = UpdateMCPPublicSetting(ctx, "SystemName", "replacement", before.Revision)
	require.ErrorIs(t, err, ErrMCPRecordChanged)
	require.NoError(t, db.Create(&Option{Key: "About", Value: strings.Repeat("界", 11000)}).Error)
	_, err = ReadMCPPublicSetting(ctx, "About")
	require.ErrorIs(t, err, ErrMCPSettingTooLarge)
	require.NoError(t, db.Create(&Option{Key: "Notice", Value: "legacy\x00suffix"}).Error)
	nul, err := ReadMCPPublicSetting(ctx, "Notice")
	require.NoError(t, err)
	assert.Equal(t, "legacy\x00suffix", nul.Value)
	_, err = ReadMCPPublicSetting(ctx, "SMTPToken")
	require.Error(t, err)
}
