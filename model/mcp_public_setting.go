package model

import (
	"context"
	"errors"
	"slices"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type MCPPublicSetting struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Revision string `json:"revision"`
}

func MCPPublicSettingKeys() []string {
	return []string{"SystemName", "Notice", "About", "HomePageContent"}
}

var (
	ErrMCPSettingTooLarge = errors.New("public setting exceeds the MCP text limit")
	ErrMCPSettingBusy     = errors.New("another option write is in progress")
)

func ReadMCPPublicSetting(ctx context.Context, key string) (MCPPublicSetting, error) {
	setting, _, err := readMCPPublicSetting(DB.WithContext(ctx), key)
	return setting, err
}

// Absent settings are defaults, distinct from a concurrently inserted row
// containing the same text. Do not let the per-process OptionMap supply a revision.
func readMCPPublicSetting(db *gorm.DB, key string) (MCPPublicSetting, bool, error) {
	if !slices.Contains(MCPPublicSettingKeys(), key) {
		return MCPPublicSetting{}, false, errors.New("unknown public setting")
	}
	var stored Option
	column := "SUBSTR(?, 1, 32769) AS value"
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// SQLite's text SUBSTR stops at embedded NULs in legacy content.
		column = "SUBSTR(CAST(? AS BLOB), 1, 32769) AS value"
	}
	result := db.Model(&Option{}).Select(column, clause.Column{Name: "value"}).Where(map[string]any{"key": key}).Limit(1).Find(&stored)
	if result.Error != nil {
		return MCPPublicSetting{}, false, &optionStorageError{cause: result.Error}
	}
	if len(stored.Value) > 32768 || !utf8.ValidString(stored.Value) {
		return MCPPublicSetting{}, false, ErrMCPSettingTooLarge
	}
	exists := result.RowsAffected != 0
	if !exists && key == "SystemName" {
		stored.Value = common.DefaultSystemName
	}
	revision, err := MCPRecordRevision([]any{"public_setting", key, exists, stored.Value})
	return MCPPublicSetting{Key: key, Value: stored.Value, Revision: revision}, exists, err
}

func UpdateMCPPublicSetting(ctx context.Context, key, value, baseRevision string) (string, error) {
	if !optionWriterMu.TryLock() {
		return "", ErrMCPSettingBusy
	}
	defer optionWriterMu.Unlock()
	if err := validateOptionValue(key, value); err != nil {
		return "", err
	}
	var nextRevision string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		setting, exists, err := readMCPPublicSetting(lockForUpdate(tx), key)
		if err != nil {
			return err
		}
		if baseRevision != setting.Revision {
			return ErrMCPRecordChanged
		}
		if !exists {
			// The primary key also serializes competing first writes to a missing row.
			err = tx.Create(&Option{Key: key, Value: value}).Error
		} else if setting.Value != value {
			err = tx.Model(&Option{}).Where(map[string]any{"key": key}).Update("value", value).Error
		}
		if err != nil {
			return &optionStorageError{cause: err}
		}
		nextRevision, err = MCPRecordRevision([]any{"public_setting", key, true, value})
		return err
	})
	if err != nil {
		return "", err
	}
	if err := updateOptionMap(key, value); err != nil {
		return "", err
	}
	return nextRevision, nil
}
