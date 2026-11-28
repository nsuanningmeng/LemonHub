package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// MissingModelNames leaves set membership in the database. Calling the legacy
// GetEnabledModels first would load every enabled name and generate an IN bind
// per name even for a one-row page.
func MissingModelNames(db *gorm.DB) ([]string, error) {
	comparison := "models.model_name = abilities.model"
	// SQL can use the indexed equality for candidates. Match the original Go
	// set comparison byte-for-byte even under MySQL case-insensitive collations.
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		comparison += " AND BINARY models.model_name = BINARY abilities.model"
	}
	existing := db.Session(&gorm.Session{NewDB: true}).Model(&Model{}).Select("1").Where(comparison)
	names := []string{}
	err := db.Table("abilities").Where("enabled = ? AND NOT EXISTS (?)", true, existing).
		Distinct("model").Order("model ASC").Pluck("model", &names).Error
	return names, err
}

// GetMissingModels returns model names that are referenced in the system
func GetMissingModels() ([]string, error) {
	// 1. 获取所有已启用模型（去重）
	models := GetEnabledModels()
	if len(models) == 0 {
		return []string{}, nil
	}

	// 2. 查询已有的元数据模型名
	var existing []string
	if err := DB.Model(&Model{}).Where("model_name IN ?", models).Pluck("model_name", &existing).Error; err != nil {
		return nil, err
	}

	existingSet := make(map[string]struct{}, len(existing))
	for _, e := range existing {
		existingSet[e] = struct{}{}
	}

	// 3. 收集缺失模型
	var missing []string
	for _, name := range models {
		if _, ok := existingSet[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing, nil
}
