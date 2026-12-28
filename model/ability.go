package model

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

func GetGroupEnabledModels(group string) []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where(commonGroupCol+" = ? and enabled = ?", group, true).Distinct("model").Pluck("model", &models)
	return models
}

// IsModelConfiguredForGroups checks enabled and disabled channel abilities for
// the requested model and its routing name.
func IsModelConfiguredForGroups(groups []string, modelName string) (bool, error) {
	names := []string{modelName}
	if normalized := ratio_setting.FormatMatchingModelName(modelName); normalized != "" && normalized != modelName {
		names = append(names, normalized)
	}
	var ability Ability
	result := abilityQuery(groups, names).Select("channel_id").Limit(1).Find(&ability)
	return result.RowsAffected > 0, result.Error
}

func abilityQuery(groups, names []string) *gorm.DB {
	query := DB.Model(&Ability{}).Where(map[string]any{"group": groups, "model": names})
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		// Keep the indexed predicate, then match the exact names used by the cache.
		query = query.Where(mysqlExactColumn(commonGroupCol)+" IN ? AND "+mysqlExactColumn("model")+" IN ?", groups, names)
	}
	return query
}

func enabledAbilityQuery(group, model string) *gorm.DB {
	return abilityQuery([]string{group}, []string{model}).Where("enabled = ?", true)
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func GetChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	return ChannelSelection{Retry: retry}.selectFromDB(group, model, requestPath)
}

func (selection ChannelSelection) selectFromDB(group, modelName, requestPath string) (*Channel, error) {
	candidates, err := channelCandidatesFromDB(group, modelName, requestPath, modelName)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		if normalized := ratio_setting.FormatMatchingModelName(modelName); normalized != "" && normalized != modelName {
			candidates, err = channelCandidatesFromDB(group, normalized, requestPath, modelName)
			if err != nil {
				return nil, err
			}
		}
	}
	id, err := selection.pick(candidates, rand.Uint64N)
	if err != nil || id == 0 {
		return nil, err
	}
	var channel Channel
	if err := DB.Where("id = ? AND status = ?", id, common.ChannelStatusEnabled).First(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &channel, nil
}

func channelCandidatesFromDB(group, modelName, requestPath, requestModel string) ([]channelCandidate, error) {
	// Fetch only routing metadata. Do not load every channel key to check
	// Advanced Custom paths. A missing priority has the same value as in cache.
	var rows []struct {
		ChannelID int
		Priority  int64
		Weight    uint64
		Type      int
		Settings  string
	}
	query := DB.Model(&Ability{}).
		Select("abilities.channel_id, COALESCE(abilities.priority, 0) AS priority, abilities.weight, channels.type, CASE WHEN channels.type = ? THEN channels.settings ELSE '' END AS settings", constant.ChannelTypeAdvancedCustom).
		Joins("JOIN channels ON channels.id = abilities.channel_id").
		Where("abilities."+commonGroupCol+" = ? AND abilities.model = ? AND abilities.enabled = ? AND channels.status = ?", group, modelName, true, common.ChannelStatusEnabled).
		Order("COALESCE(abilities.priority, 0) DESC")
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		// Keep the indexed predicates but never route across group or model
		// names that compare equal under a case/accent-insensitive collation.
		query = query.Where(mysqlExactColumn("abilities."+commonGroupCol)+" = ? AND "+mysqlExactColumn("abilities.model")+" = ?", group, modelName)
	}
	if err := query.Find(&rows).Error; err != nil {
		return nil, err
	}
	candidates := make([]channelCandidate, 0, len(rows))
	for _, row := range rows {
		if requestPath != "" && row.Type == constant.ChannelTypeAdvancedCustom {
			channel := Channel{Id: row.ChannelID, OtherSettings: row.Settings}
			config := channel.GetOtherSettings().AdvancedCustom
			if config == nil || !config.SupportsPathForModel(requestPath, requestModel) {
				continue
			}
		}
		candidates = append(candidates, channelCandidate{id: row.ChannelID, priority: row.Priority, weight: row.Weight})
	}
	return candidates, nil
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[[2]string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := [2]string{group, model}
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[[2]string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := [2]string{group, model}
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	updates := make(map[string]any)
	if newTag != nil {
		updates["tag"] = *newTag
	}
	if priority != nil {
		updates["priority"] = *priority
	}
	if weight != nil {
		updates["weight"] = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(updates).Error
}

var fixLock = sync.Mutex{}

// FixAbility is an explicit administrator repair. Never call it automatically
// after a cache read failure. Transactional DML preserves the old table on a
// confirmed rollback; an uncertain commit returns an error without replay.
func FixAbility() (int, int, error) {
	if !fixLock.TryLock() {
		return 0, 0, errors.New("已经有一个修复任务在运行中，请稍后再试")
	}
	defer fixLock.Unlock()
	channelRefreshMu.Lock()
	defer channelRefreshMu.Unlock()
	var prepared *channelCacheSnapshot
	var count int
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channels []*Channel
		if err := lockForUpdate(tx).Find(&channels).Error; err != nil {
			return err
		}
		if err := tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&Ability{}).Error; err != nil {
			return err
		}
		for _, channel := range channels {
			if err := channel.AddAbilities(tx); err != nil {
				return err
			}
		}
		var abilities []*Ability
		if err := tx.Find(&abilities).Error; err != nil {
			return err
		}
		prepared = prepareChannelCache(channels, abilities)
		count = len(channels)
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("ability repair transaction failed: %w", err)
	}
	publishChannelCache(prepared)
	return count, 0, nil
}
