package model

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Channel struct {
	Id                 int     `json:"id"`
	Type               int     `json:"type" gorm:"default:0"`
	Key                string  `json:"key" gorm:"not null"`
	OpenAIOrganization *string `json:"openai_organization"`
	TestModel          *string `json:"test_model"`
	Status             int     `json:"status" gorm:"default:1"`
	Name               string  `json:"name" gorm:"index"`
	Weight             *uint   `json:"weight" gorm:"default:0"`
	CreatedTime        int64   `json:"created_time" gorm:"bigint"`
	TestTime           int64   `json:"test_time" gorm:"bigint"`
	NextToolCheckAt    int64   `json:"-" gorm:"->;type:bigint"` // Advanced only by ScheduleChannelToolCheck.
	ResponseTime       int     `json:"response_time"`           // in milliseconds
	BaseURL            *string `json:"base_url" gorm:"column:base_url;default:''"`
	Other              string  `json:"other"`
	Balance            float64 `json:"balance"` // in USD
	BalanceUpdatedTime int64   `json:"balance_updated_time" gorm:"bigint"`
	Models             string  `json:"models"`
	Group              string  `json:"group" gorm:"type:varchar(4096);default:'default'"`
	UsedQuota          int64   `json:"used_quota" gorm:"bigint;default:0"`
	ModelMapping       *string `json:"model_mapping" gorm:"type:text"`
	//MaxInputTokens     *int    `json:"max_input_tokens" gorm:"default:0"`
	StatusCodeMapping *string `json:"status_code_mapping" gorm:"type:varchar(1024);default:''"`
	Priority          *int64  `json:"priority" gorm:"bigint;default:0"`
	AutoBan           *int    `json:"auto_ban" gorm:"default:1"`
	OtherInfo         string  `json:"other_info"`
	Tag               *string `json:"tag" gorm:"index"`
	Setting           *string `json:"setting" gorm:"type:text"` // 渠道额外设置
	ParamOverride     *string `json:"param_override" gorm:"type:text"`
	HeaderOverride    *string `json:"header_override" gorm:"type:text"`
	Remark            *string `json:"remark" gorm:"type:varchar(255)" validate:"max=255"`
	// add after v0.8.5
	ChannelInfo ChannelInfo `json:"channel_info" gorm:"type:json"`

	OtherSettings string `json:"settings" gorm:"column:settings"` // 其他设置，存储azure版本等不需要检索的信息，详见dto.ChannelOtherSettings

	// NULL preserves the behavior of channels that predate content review.
	ContentRiskEnabled *bool   `json:"content_risk_enabled"`
	ContentRiskPolicy  *string `json:"content_risk_policy" gorm:"size:128"`

	// cache info
	Keys []string `json:"-" gorm:"-"`
}

type ChannelInfo struct {
	IsMultiKey             bool                  `json:"is_multi_key"`                        // 是否多Key模式
	MultiKeySize           int                   `json:"multi_key_size"`                      // 多Key模式下的Key数量
	MultiKeyStatusList     map[int]int           `json:"multi_key_status_list"`               // key状态列表，key index -> status
	MultiKeyDisabledReason map[int]string        `json:"multi_key_disabled_reason,omitempty"` // key禁用原因列表，key index -> reason
	MultiKeyDisabledTime   map[int]int64         `json:"multi_key_disabled_time,omitempty"`   // key禁用时间列表，key index -> time
	MultiKeyPollingIndex   int                   `json:"multi_key_polling_index"`             // 多Key模式下轮询的key索引
	MultiKeyMode           constant.MultiKeyMode `json:"multi_key_mode"`
}

type ChannelSortOptions struct {
	SortBy    string
	SortOrder string
	IDSort    bool
}

var channelSortColumns = map[string]string{
	"id":            "id",
	"name":          "name",
	"priority":      "priority",
	"balance":       "balance",
	"response_time": "response_time",
	"test_time":     "test_time",
}

func NewChannelSortOptions(sortBy string, sortOrder string, idSort bool) ChannelSortOptions {
	normalizedSortBy := strings.ToLower(strings.TrimSpace(sortBy))
	normalizedSortOrder := strings.ToLower(strings.TrimSpace(sortOrder))
	if _, ok := channelSortColumns[normalizedSortBy]; !ok {
		normalizedSortBy = ""
		normalizedSortOrder = ""
	} else if normalizedSortOrder != "asc" {
		normalizedSortOrder = "desc"
	}

	return ChannelSortOptions{
		SortBy:    normalizedSortBy,
		SortOrder: normalizedSortOrder,
		IDSort:    idSort,
	}
}

func (options ChannelSortOptions) Apply(query *gorm.DB) *gorm.DB {
	if columnName, ok := channelSortColumns[options.SortBy]; ok {
		column := clause.Column{Name: columnName}
		if columnName == "priority" {
			// Routing treats a missing priority as zero on every database.
			column = clause.Column{Name: "COALESCE(priority, 0)", Raw: true}
		}
		return query.Order(clause.OrderByColumn{
			Column: column,
			Desc:   options.SortOrder != "asc",
		}).Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true})
	}
	if options.IDSort {
		return query.Order(clause.OrderByColumn{
			Column: clause.Column{Name: "id"},
			Desc:   true,
		})
	}
	return query.Order(clause.OrderByColumn{
		Column: clause.Column{Name: "COALESCE(priority, 0)", Raw: true},
		Desc:   true,
	}).Order(clause.OrderByColumn{Column: clause.Column{Name: "id"}, Desc: true})
}

func resolveChannelSortOptions(idSort bool, sortOptions []ChannelSortOptions) ChannelSortOptions {
	if len(sortOptions) == 0 {
		return NewChannelSortOptions("", "", idSort)
	}
	options := sortOptions[0]
	options.IDSort = options.IDSort || idSort
	return options
}

func NormalizeChannelGroupFilter(group string) string {
	group = strings.TrimSpace(group)
	if group == "" || strings.EqualFold(group, "all") || strings.EqualFold(group, "null") {
		return ""
	}
	return group
}

func channelGroupFilterCondition() string {
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		return `CONCAT(',', ` + commonGroupCol + `, ',') LIKE ? ESCAPE '!'`
	}
	return `(',' || ` + commonGroupCol + ` || ',') LIKE ? ESCAPE '!'`
}

func channelGroupFilterPattern(group string) string {
	group = strings.NewReplacer(
		"!", "!!",
		"%", "!%",
		"_", "!_",
	).Replace(group)
	return "%," + group + ",%"
}

func ApplyChannelGroupFilter(query *gorm.DB, group string) *gorm.DB {
	group = NormalizeChannelGroupFilter(group)
	if group == "" {
		return query
	}
	return query.Where(channelGroupFilterCondition(), channelGroupFilterPattern(group))
}

// Value implements driver.Valuer interface
func (c ChannelInfo) Value() (driver.Value, error) {
	return common.Marshal(&c)
}

// Scan implements sql.Scanner interface
func (c *ChannelInfo) Scan(value interface{}) error {
	bytesValue, _ := value.([]byte)
	return common.Unmarshal(bytesValue, c)
}

func (channel *Channel) GetKeys() []string {
	if channel.Key == "" {
		return []string{}
	}
	if len(channel.Keys) > 0 {
		return channel.Keys
	}
	trimmed := strings.TrimSpace(channel.Key)
	// If the key starts with '[', try to parse it as a JSON array (e.g., for Vertex AI scenarios)
	if strings.HasPrefix(trimmed, "[") {
		var arr []json.RawMessage
		if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
			res := make([]string, len(arr))
			for i, v := range arr {
				res[i] = string(v)
			}
			return res
		}
	}
	// Otherwise, fall back to splitting by newline
	keys := strings.Split(strings.Trim(channel.Key, "\n"), "\n")
	return keys
}

// GetAutoDisabledKeyForProbe selects a unique credential only for internal health
// recovery. Ordinary requests must continue using GetNextEnabledKey.
func (channel *Channel) GetAutoDisabledKeyForProbe(identity string) (string, int, *types.NewAPIError) {
	if channel == nil || !channel.ChannelInfo.IsMultiKey || channel.Status == common.ChannelStatusManuallyDisabled {
		return "", 0, types.NewError(errors.New("channel is not eligible for key recovery"), types.ErrorCodeChannelNoAvailableKey, types.ErrOptionWithSkipRetry())
	}
	index := -1
	for i, key := range channel.GetKeys() {
		if key == identity {
			if index >= 0 {
				return "", 0, types.NewError(errors.New("ambiguous recovery key"), types.ErrorCodeChannelNoAvailableKey, types.ErrOptionWithSkipRetry())
			}
			index = i
		}
	}
	if index < 0 || channel.ChannelInfo.MultiKeyStatusList[index] != common.ChannelStatusAutoDisabled {
		return "", 0, types.NewError(errors.New("key is not eligible for recovery"), types.ErrorCodeChannelNoAvailableKey, types.ErrOptionWithSkipRetry())
	}
	return identity, index, nil
}

func (channel *Channel) AutoDisabledKeyProbeIdentities() []string {
	if channel == nil || !channel.ChannelInfo.IsMultiKey || channel.Status == common.ChannelStatusManuallyDisabled {
		return nil
	}
	var identities []string
	for _, key := range channel.GetKeys() {
		if _, _, err := channel.GetAutoDisabledKeyForProbe(key); err == nil {
			identities = append(identities, key)
		}
	}
	return identities
}

func (channel *Channel) GetNextEnabledKey() (string, int, *types.NewAPIError) {
	// If not in multi-key mode, return the original key string directly.
	if !channel.ChannelInfo.IsMultiKey {
		return channel.Key, 0, nil
	}

	// Obtain all keys (split by \n)
	keys := channel.GetKeys()
	if len(keys) == 0 {
		// No keys available, return error, should disable the channel
		return "", 0, types.NewError(errors.New("no keys available"), types.ErrorCodeChannelNoAvailableKey)
	}

	lock := GetChannelPollingLock(channel.Id)
	lock.Lock()
	defer lock.Unlock()

	statusList := channel.ChannelInfo.MultiKeyStatusList
	// helper to get key status, default to enabled when missing
	getStatus := func(idx int) int {
		if statusList == nil {
			return common.ChannelStatusEnabled
		}
		if status, ok := statusList[idx]; ok {
			return status
		}
		return common.ChannelStatusEnabled
	}

	// Collect indexes of enabled keys
	enabledIdx := make([]int, 0, len(keys))
	for i := range keys {
		if getStatus(i) == common.ChannelStatusEnabled {
			enabledIdx = append(enabledIdx, i)
		}
	}
	// If no specific status list or none enabled, return an explicit error so caller can
	// properly handle a channel with no available keys (e.g. mark channel disabled).
	// Returning the first key here caused requests to keep using an already-disabled key.
	if len(enabledIdx) == 0 {
		return "", 0, types.NewError(errors.New("no enabled keys"), types.ErrorCodeChannelNoAvailableKey)
	}

	switch channel.ChannelInfo.MultiKeyMode {
	case constant.MultiKeyModeRandom:
		// Randomly pick one enabled key
		selectedIdx := enabledIdx[rand.Intn(len(enabledIdx))]
		return keys[selectedIdx], selectedIdx, nil
	case constant.MultiKeyModePolling:
		channelInfo, err := CacheGetChannelInfo(channel.Id)
		if err != nil {
			return "", 0, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		defer func() {
			if common.DebugEnabled {
				logger.LogDebug(nil, "channel %d polling index: %d", channel.Id, channel.ChannelInfo.MultiKeyPollingIndex)
			}
			if !common.MemoryCacheEnabled {
				_ = channel.SaveChannelInfo()
			} else {
				// CacheUpdateChannel(channel)
			}
		}()
		// Start from the saved polling index and look for the next enabled key
		start := channelInfo.MultiKeyPollingIndex
		if start < 0 || start >= len(keys) {
			start = 0
		}
		for i := 0; i < len(keys); i++ {
			idx := (start + i) % len(keys)
			if getStatus(idx) == common.ChannelStatusEnabled {
				// update polling index for next call (point to the next position)
				channel.ChannelInfo.MultiKeyPollingIndex = (idx + 1) % len(keys)
				return keys[idx], idx, nil
			}
		}
		// Fallback – should not happen, but return first enabled key
		return keys[enabledIdx[0]], enabledIdx[0], nil
	default:
		// Unknown mode, default to first enabled key (or original key string)
		return keys[enabledIdx[0]], enabledIdx[0], nil
	}
}

func (channel *Channel) SaveChannelInfo() error {
	return DB.Model(channel).Update("channel_info", channel.ChannelInfo).Error
}

func (channel *Channel) GetModels() []string {
	if channel.Models == "" {
		return []string{}
	}
	return strings.Split(strings.Trim(channel.Models, ","), ",")
}

func (channel *Channel) GetGroups() []string {
	if channel.Group == "" {
		return []string{}
	}
	groups := strings.Split(strings.Trim(channel.Group, ","), ",")
	for i, group := range groups {
		groups[i] = strings.TrimSpace(group)
	}
	return groups
}

func (channel *Channel) GetOtherInfo() map[string]interface{} {
	otherInfo := make(map[string]interface{})
	if channel.OtherInfo != "" {
		err := common.Unmarshal([]byte(channel.OtherInfo), &otherInfo)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		}
	}
	return otherInfo
}

func (channel *Channel) SetOtherInfo(otherInfo map[string]interface{}) {
	otherInfoBytes, err := json.Marshal(otherInfo)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal other info: channel_id=%d, tag=%s, name=%s, error=%v", channel.Id, channel.GetTag(), channel.Name, err))
		return
	}
	channel.OtherInfo = string(otherInfoBytes)
}

func (channel *Channel) GetTag() string {
	if channel.Tag == nil {
		return ""
	}
	return *channel.Tag
}

func (channel *Channel) SetTag(tag string) {
	channel.Tag = &tag
}

func (channel *Channel) GetAutoBan() bool {
	if channel.AutoBan == nil {
		return false
	}
	return *channel.AutoBan == 1
}

// channels.group stores a comma-separated list. Each entry must still fit
// abilities.group, including on non-strict MySQL which can truncate on write.
const maxChannelGroupChars = 4096

// ValidateRoutes checks new channel writes before the database can truncate
// the comma-separated list or its individual ability keys.
func (channel *Channel) ValidateRoutes() error {
	if utf8.RuneCountInString(channel.Group) > maxChannelGroupChars {
		return fmt.Errorf("渠道分组列表不能超过 %d 个字符", maxChannelGroupChars)
	}
	return channel.validateAbilityKeys()
}

// Existing custom wide channel columns can hold a longer list. Rebuilding
// their abilities only requires each key to fit the destination column.
func (channel *Channel) validateAbilityKeys() error {
	for name := range strings.SplitSeq(channel.Models, ",") {
		if utf8.RuneCountInString(name) > 255 {
			return errors.New("单个渠道模型名称不能超过 255 个字符")
		}
	}
	for group := range strings.SplitSeq(channel.Group, ",") {
		if utf8.RuneCountInString(group) > 64 {
			return errors.New("单个渠道分组名称不能超过 64 个字符")
		}
	}
	return nil
}

func (channel *Channel) Save() error {
	if err := channel.ValidateRoutes(); err != nil {
		return err
	}
	return DB.Save(channel).Error
}

// saveStatusState persists only the fields owned by the channel status flow.
// Keeping this allowlist here prevents a stale channel snapshot from
// overwriting credentials, accounting counters, or channel configuration.
func (channel *Channel) saveStatusState(tx *gorm.DB, automatic bool) (bool, error) {
	if channel.Id == 0 {
		return false, errors.New("channel ID is 0")
	}
	updates := map[string]any{
		"status":     channel.Status,
		"other_info": channel.OtherInfo,
	}
	if channel.ChannelInfo.IsMultiKey {
		updates["channel_info"] = channel.ChannelInfo
	}
	query := tx.Model(&Channel{}).Where("id = ?", channel.Id)
	if automatic {
		// A queued health check must never replace an administrator's decision.
		query = query.Where("status <> ?", common.ChannelStatusManuallyDisabled)
	}
	result := query.Updates(updates)
	return result.RowsAffected > 0, result.Error
}

func GetAllChannels(startIdx int, num int, selectAll bool, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	var err error
	order := resolveChannelSortOptions(idSort, sortOptions)
	if selectAll {
		err = order.Apply(DB).Find(&channels).Error
	} else {
		err = order.Apply(DB).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	}
	return channels, err
}

func GetChannelsByTag(tag string, idSort bool, selectAll bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	order := resolveChannelSortOptions(idSort, sortOptions)
	query := order.Apply(DB.Where("tag = ?", tag))
	if !selectAll {
		query = query.Omit("key")
	}
	err := query.Find(&channels).Error
	return channels, err
}

func SearchChannels(keyword string, group string, model string, idSort bool, sortOptions ...ChannelSortOptions) ([]*Channel, error) {
	var channels []*Channel
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		baseURLCol = `"base_url"`
	}

	order := resolveChannelSortOptions(idSort, sortOptions)

	// 构造基础查询
	baseQuery := DB.Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + model + "%"}
	baseQuery = ApplyChannelGroupFilter(baseQuery.Where(whereClause, args...), group)

	// 执行查询
	err := order.Apply(baseQuery).Find(&channels).Error
	if err != nil {
		return nil, err
	}
	return channels, nil
}

func GetChannelById(id int, selectAll bool) (*Channel, error) {
	channel := &Channel{Id: id}
	var err error = nil
	if selectAll {
		err = DB.First(channel, "id = ?", id).Error
	} else {
		err = DB.Omit("key").First(channel, "id = ?", id).Error
	}
	if err != nil {
		return nil, err
	}
	return channel, nil
}

func BatchInsertChannels(channels []Channel) error {
	if len(channels) == 0 {
		return nil
	}
	for i := range channels {
		if err := channels[i].ValidateRoutes(); err != nil {
			return err
		}
	}
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
			panic(r)
		}
	}()

	chunkSize := 50
	// GORM infers consecutive IDs from the first MySQL insert ID. Multi-primary
	// sessions may allocate sparse IDs, which would attach routes to other rows.
	if len(channels) > 1 && common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		var increment int
		if err := tx.Raw("SELECT @@SESSION.auto_increment_increment").Row().Scan(&increment); err != nil {
			tx.Rollback()
			return err
		}
		if increment != 1 {
			chunkSize = 1
		}
	}

	// Keep generated IDs in the caller's input slice across batch boundaries.
	for chunk := range slices.Chunk(channels, chunkSize) {
		if err := tx.Create(&chunk).Error; err != nil {
			tx.Rollback()
			return err
		}
		for _, channel_ := range chunk {
			if err := channel_.AddAbilities(tx); err != nil {
				tx.Rollback()
				return err
			}
		}
	}
	return tx.Commit().Error
}

func BatchDeleteChannels(ids []int) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	var count int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		count, err = deleteChannelRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

// Only delete the live routing records. Historical consumption logs and
// tasks keep their original channel IDs even after the channel is removed.
func deleteChannelRows(tx *gorm.DB, ids []int) (int64, error) {
	var count int64
	for chunk := range slices.Chunk(ids, 200) {
		result := tx.Where("id IN ?", chunk).Delete(&Channel{})
		if result.Error != nil {
			return 0, result.Error
		}
		if err := tx.Where("channel_id IN ?", chunk).Delete(&Ability{}).Error; err != nil {
			return 0, err
		}
		count += result.RowsAffected
	}
	return count, nil
}

func (channel *Channel) GetPriority() int64 {
	if channel.Priority == nil {
		return 0
	}
	return *channel.Priority
}

func (channel *Channel) GetWeight() int {
	if channel.Weight == nil {
		return 0
	}
	return int(*channel.Weight)
}

func (channel *Channel) GetBaseURL() string {
	if channel.BaseURL == nil {
		return ""
	}
	url := *channel.BaseURL
	if url == "" {
		url = constant.ChannelBaseURLs[channel.Type]
	}
	return url
}

func (channel *Channel) GetModelMapping() string {
	if channel.ModelMapping == nil {
		return ""
	}
	return *channel.ModelMapping
}

func (channel *Channel) GetStatusCodeMapping() string {
	if channel.StatusCodeMapping == nil {
		return ""
	}
	return *channel.StatusCodeMapping
}

func (channel *Channel) Insert() error {
	if err := channel.ValidateRoutes(); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(channel).Error; err != nil {
			return err
		}
		return channel.AddAbilities(tx)
	})
}

func (channel *Channel) Update() error {
	if err := channel.ValidateRoutes(); err != nil {
		return err
	}
	// If this is a multi-key channel, recalculate MultiKeySize based on the current key list to avoid inconsistency after editing keys
	if channel.ChannelInfo.IsMultiKey {
		var keyStr string
		if channel.Key != "" {
			keyStr = channel.Key
		} else {
			// If key is not provided, read the existing key from the database
			existing, err := GetChannelById(channel.Id, true)
			if err != nil {
				return err
			}
			keyStr = existing.Key
		}
		// Parse the key list (supports newline separation or JSON array)
		keys := []string{}
		if keyStr != "" {
			trimmed := strings.TrimSpace(keyStr)
			if strings.HasPrefix(trimmed, "[") {
				var arr []json.RawMessage
				if err := common.Unmarshal([]byte(trimmed), &arr); err == nil {
					keys = make([]string, len(arr))
					for i, v := range arr {
						keys[i] = string(v)
					}
				}
			}
			if len(keys) == 0 { // fallback to newline split
				keys = strings.Split(strings.Trim(keyStr, "\n"), "\n")
			}
		}
		channel.ChannelInfo.MultiKeySize = len(keys)
		// Clean up status data that exceeds the new key count to prevent index out of range
		if channel.ChannelInfo.MultiKeyStatusList != nil {
			for idx := range channel.ChannelInfo.MultiKeyStatusList {
				if idx >= channel.ChannelInfo.MultiKeySize {
					delete(channel.ChannelInfo.MultiKeyStatusList, idx)
				}
			}
		}
	}
	var stored Channel
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(channel).Updates(channel).Error; err != nil {
			return err
		}
		if err := tx.First(&stored, channel.Id).Error; err != nil {
			return err
		}
		return stored.UpdateAbilities(tx)
	})
	if err == nil {
		*channel = stored
	}
	return err
}

// ApplyUpstreamModelSettings publishes detection results only if their source
// configuration survived the network request. Keep the original snapshot on
// failure so callers cannot mistake the attempted models for committed ones.
func (channel *Channel) ApplyUpstreamModelSettings(settings dto.ChannelOtherSettings, models *string) error {
	encoded, err := common.Marshal(settings)
	if err != nil {
		return err
	}
	updates := map[string]any{"settings": string(encoded)}
	if models != nil {
		updates["models"] = *models
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var stored Channel
		if err := lockForUpdate(tx).Select(
			"id", "type", "key", "base_url", "setting", "settings", "other", "header_override",
			"models", "model_mapping", "group", "priority", "weight", "tag", "status",
		).First(&stored, channel.Id).Error; err != nil {
			return err
		}
		if stored.Type != channel.Type || stored.Key != channel.Key || stored.Other != channel.Other ||
			lo.FromPtr(stored.BaseURL) != lo.FromPtr(channel.BaseURL) ||
			lo.FromPtr(stored.Setting) != lo.FromPtr(channel.Setting) ||
			lo.FromPtr(stored.HeaderOverride) != lo.FromPtr(channel.HeaderOverride) ||
			stored.Models != channel.Models || stored.OtherSettings != channel.OtherSettings ||
			stored.GetModelMapping() != channel.GetModelMapping() {
			return errors.New("渠道配置已更新，请重新检测上游模型")
		}
		if models != nil {
			stored.Models = *models
			if err := stored.validateAbilityKeys(); err != nil {
				return err
			}
		}
		if err := tx.Model(&stored).Updates(updates).Error; err != nil {
			return err
		}
		if models != nil {
			return stored.UpdateAbilities(tx)
		}
		return nil
	})
	if err == nil {
		channel.OtherSettings = string(encoded)
		if models != nil {
			channel.Models = *models
		}
	}
	return err
}

func (channel *Channel) UpdateResponseTime(responseTime int64) {
	err := DB.Model(channel).Select("response_time", "test_time").Updates(Channel{
		TestTime:     common.GetTimestamp(),
		ResponseTime: int(responseTime),
	}).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update response time: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) UpdateBalance(balance float64) {
	err := DB.Model(channel).Select("balance_updated_time", "balance").Updates(Channel{
		BalanceUpdatedTime: common.GetTimestamp(),
		Balance:            balance,
	}).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update balance: channel_id=%d, error=%v", channel.Id, err))
	}
}

func (channel *Channel) Delete() error {
	if channel.Id == 0 {
		return gorm.ErrMissingWhereClause
	}
	_, err := BatchDeleteChannels([]int{channel.Id})
	return err
}

var channelStatusLock sync.Mutex

// channelPollingLocks stores locks for each channel.id to ensure thread-safe polling
var channelPollingLocks sync.Map

// GetChannelPollingLock returns or creates a mutex for the given channel ID
func GetChannelPollingLock(channelId int) *sync.Mutex {
	if lock, exists := channelPollingLocks.Load(channelId); exists {
		return lock.(*sync.Mutex)
	}
	// Create new lock for this channel
	newLock := &sync.Mutex{}
	actual, _ := channelPollingLocks.LoadOrStore(channelId, newLock)
	return actual.(*sync.Mutex)
}

// CleanupChannelPollingLocks removes locks for channels that no longer exist
// This is optional and can be called periodically to prevent memory leaks
func CleanupChannelPollingLocks() {
	var activeChannelIds []int
	DB.Model(&Channel{}).Pluck("id", &activeChannelIds)

	activeChannelSet := make(map[int]bool)
	for _, id := range activeChannelIds {
		activeChannelSet[id] = true
	}

	channelPollingLocks.Range(func(key, value interface{}) bool {
		channelId := key.(int)
		if !activeChannelSet[channelId] {
			channelPollingLocks.Delete(channelId)
		}
		return true
	})
}

func handlerMultiKeyUpdate(channel *Channel, usingKey string, status int, reason string) {
	keys := channel.GetKeys()
	if len(keys) == 0 {
		channel.Status = status
	} else {
		keyIndex := -1
		for i, key := range keys {
			if key == usingKey {
				keyIndex = i
				break
			}
		}
		if keyIndex < 0 {
			if usingKey != "" {
				common.SysLog(fmt.Sprintf("failed to update multi-key status: channel_id=%d, using key not found", channel.Id))
				return
			}
			channel.Status = status
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			return
		}
		if channel.ChannelInfo.MultiKeyStatusList == nil {
			channel.ChannelInfo.MultiKeyStatusList = make(map[int]int)
		}
		if status == common.ChannelStatusEnabled {
			delete(channel.ChannelInfo.MultiKeyStatusList, keyIndex)
		} else {
			channel.ChannelInfo.MultiKeyStatusList[keyIndex] = status
			if channel.ChannelInfo.MultiKeyDisabledReason == nil {
				channel.ChannelInfo.MultiKeyDisabledReason = make(map[int]string)
			}
			if channel.ChannelInfo.MultiKeyDisabledTime == nil {
				channel.ChannelInfo.MultiKeyDisabledTime = make(map[int]int64)
			}
			channel.ChannelInfo.MultiKeyDisabledReason[keyIndex] = reason
			channel.ChannelInfo.MultiKeyDisabledTime[keyIndex] = common.GetTimestamp()
		}
		if !hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
			channel.Status = common.ChannelStatusAutoDisabled
			info := channel.GetOtherInfo()
			info["status_reason"] = "All keys are disabled"
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
		} else if status == common.ChannelStatusEnabled {
			channel.Status = common.ChannelStatusEnabled
		}
	}
}

func hasEnabledMultiKey(keys []string, statusList map[int]int) bool {
	for i := range keys {
		if statusList == nil {
			return true
		}
		status, ok := statusList[i]
		if !ok || status == common.ChannelStatusEnabled {
			return true
		}
	}
	return false
}

// RecoverAutoDisabledChannelKey applies only a successful health probe. Resolve
// credential identity against a fresh row locked within the update transaction.
// Concurrent administrator updates serialize on that row; SQLite write conflicts
// fail closed. Administrator status updates keep their separate contract.
func RecoverAutoDisabledChannelKey(channelId int, identity string, probeContext ...context.Context) bool {
	ctx := context.Background()
	if len(probeContext) > 0 && probeContext[0] != nil {
		ctx = probeContext[0]
	}
	if ctx.Err() != nil {
		return false
	}
	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()
	}
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	changed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelId).Error; err != nil {
			return err
		}
		if channel.Status == common.ChannelStatusManuallyDisabled {
			return nil
		}
		recoveredIndex := -1
		if channel.ChannelInfo.IsMultiKey {
			var probeErr *types.NewAPIError
			_, recoveredIndex, probeErr = channel.GetAutoDisabledKeyForProbe(identity)
			if probeErr != nil {
				return nil
			}
		} else if channel.Status != common.ChannelStatusAutoDisabled || channel.Key != identity {
			return nil
		}
		oldKey, oldStatus := channel.Key, channel.Status
		if channel.ChannelInfo.IsMultiKey {
			handlerMultiKeyUpdate(&channel, identity, common.ChannelStatusEnabled, "")
			delete(channel.ChannelInfo.MultiKeyDisabledReason, recoveredIndex)
			delete(channel.ChannelInfo.MultiKeyDisabledTime, recoveredIndex)
		} else {
			channel.Status = common.ChannelStatusEnabled
			info := channel.GetOtherInfo()
			info["status_reason"] = ""
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
		}
		query := tx.Model(&Channel{}).Where(map[string]any{"id": channelId, "key": oldKey, "status": oldStatus})
		updates := map[string]any{"status": channel.Status}
		if channel.ChannelInfo.IsMultiKey {
			updates["channel_info"] = channel.ChannelInfo
		} else {
			updates["other_info"] = channel.OtherInfo
		}
		result := query.Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		changed = result.RowsAffected > 0
		if changed && oldStatus != channel.Status {
			return tx.Model(&Ability{}).Where("channel_id = ?", channelId).Update("enabled", channel.Status == common.ChannelStatusEnabled).Error
		}
		return nil
	})
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to recover channel key: channel_id=%d", channelId))
		return false
	}
	if common.MemoryCacheEnabled {
		refreshChannelStatusCache(context.Background(), channelId)
	}
	return changed
}

// EnableChannelKeys changes only key availability and its routing eligibility.
// The key snapshot prevents a stale caller snapshot from enabling a replacement key.
func EnableChannelKeys(channelId int, expectedKey string, keyIndex *int) (int, error) {
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()
	enabled := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelId).Error; err != nil {
			return err
		}
		if !channel.ChannelInfo.IsMultiKey || channel.Key != expectedKey {
			return errors.New("channel keys changed; reload before enabling keys")
		}
		keys := channel.GetKeys()
		if keyIndex != nil && (*keyIndex < 0 || *keyIndex >= len(keys)) {
			return errors.New("channel key index is out of range")
		}
		for i := range keys {
			if keyIndex != nil && i != *keyIndex {
				continue
			}
			if status, exists := channel.ChannelInfo.MultiKeyStatusList[i]; exists && status != common.ChannelStatusEnabled {
				enabled++
			}
			delete(channel.ChannelInfo.MultiKeyStatusList, i)
			delete(channel.ChannelInfo.MultiKeyDisabledTime, i)
			delete(channel.ChannelInfo.MultiKeyDisabledReason, i)
		}
		if keyIndex == nil {
			channel.ChannelInfo.MultiKeyStatusList = map[int]int{}
			channel.ChannelInfo.MultiKeyDisabledTime = map[int]int64{}
			channel.ChannelInfo.MultiKeyDisabledReason = map[int]string{}
		}
		updates := map[string]any{"channel_info": channel.ChannelInfo}
		info := channel.GetOtherInfo()
		if channel.Status == common.ChannelStatusAutoDisabled && info["status_reason"] == "All keys are disabled" && hasEnabledMultiKey(keys, channel.ChannelInfo.MultiKeyStatusList) {
			channel.Status = common.ChannelStatusEnabled
			info["status_reason"] = ""
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			updates["status"] = channel.Status
			updates["other_info"] = channel.OtherInfo
		}
		if err := tx.Model(&Channel{}).Where("id = ?", channelId).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Model(&Ability{}).Where("channel_id = ?", channelId).
			Update("enabled", channel.Status == common.ChannelStatusEnabled).Error
	})
	return enabled, err
}

func UpdateChannelStatus(channelId int, usingKey string, status int, reason string) bool {
	changed, _ := updateChannelStatus(context.Background(), channelId, usingKey, status, reason, false, 0)
	return changed
}

// UpdateChannelStatusAutomatically applies health-check and relay outcomes while
// preserving a manual disable, including one made after the probe completed.
func UpdateChannelStatusAutomatically(channelId int, usingKey string, status int, reason string) bool {
	if status != common.ChannelStatusEnabled && status != common.ChannelStatusAutoDisabled {
		return false
	}
	changed, _ := updateChannelStatus(context.Background(), channelId, usingKey, status, reason, true, 0)
	return changed
}

func UpdateMCPChannelStatus(ctx context.Context, id, expected, status int) (bool, error) {
	if (expected != common.ChannelStatusEnabled && expected != common.ChannelStatusManuallyDisabled && expected != common.ChannelStatusAutoDisabled) ||
		(status != common.ChannelStatusEnabled && status != common.ChannelStatusManuallyDisabled) {
		return false, ErrMCPChannelStatusChanged
	}
	// GetChannelPollingLock registers per-channel state. Only allow existing
	// channel IDs to reach it, including when a bot sends repeated invalid IDs.
	if err := DB.WithContext(ctx).Select("id").First(&Channel{}, id).Error; err != nil {
		return false, err
	}
	return updateChannelStatus(ctx, id, "", status, "manual MCP operation", false, expected)
}

func updateChannelStatus(ctx context.Context, channelId int, usingKey string, status int, reason string, automatic bool, expected int) (bool, error) {
	if common.MemoryCacheEnabled {
		channelStatusLock.Lock()
		defer channelStatusLock.Unlock()
	}

	// ChannelInfo stores both multi-key status and the polling cursor. Hold the
	// same per-channel lock from the first read through persistence so neither
	// writer can save a stale JSON snapshot over the other.
	pollingLock := GetChannelPollingLock(channelId)
	pollingLock.Lock()
	defer pollingLock.Unlock()

	changed := false
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, channelId).Error; err != nil {
			return err
		}
		if (automatic && channel.Status == common.ChannelStatusManuallyDisabled) || channel.Status == status {
			return nil
		}

		if expected != 0 && expected != channel.Status {
			return ErrMCPChannelStatusChanged
		}
		beforeStatus := channel.Status
		if channel.ChannelInfo.IsMultiKey {
			handlerMultiKeyUpdate(&channel, usingKey, status, reason)
		} else {
			info := channel.GetOtherInfo()
			info["status_reason"] = reason
			info["status_time"] = common.GetTimestamp()
			channel.SetOtherInfo(info)
			channel.Status = status
		}
		var err error
		changed, err = channel.saveStatusState(tx, automatic)
		if err != nil {
			return err
		}
		if !changed || beforeStatus == channel.Status {
			return nil
		}
		// Commit routing eligibility with the channel state while its row is locked.
		// A separate deferred update could re-enable abilities after a manual disable.
		return tx.Model(&Ability{}).Where("channel_id = ?", channelId).
			Update("enabled", channel.Status == common.ChannelStatusEnabled).Error
	})
	if err != nil {
		if errors.Is(err, ErrMCPChannelStatusChanged) {
			return false, err
		}
		common.SysLog(fmt.Sprintf("failed to update channel status: channel_id=%d, status=%d, error=%v", channelId, status, err))
		return false, err
	}
	if common.MemoryCacheEnabled {
		cacheCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		refreshChannelStatusCache(cacheCtx, channelId)
	}
	return changed, nil
}

// refreshChannelStatusCache reads committed state under the cache lock. Publishing
// the pre-commit snapshot could overwrite a manual disable that finished first.
// The caller holds the per-channel polling lock so its in-memory cursor is stable.
func refreshChannelStatusCache(ctx context.Context, channelId int) {
	defer InvalidatePricingCache()
	// Finish any full snapshot that read the previous state before publishing
	// this update. Use the same lock order as group rename and ability repair.
	channelRefreshMu.Lock()
	defer channelRefreshMu.Unlock()
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	cached := channelsIDM[channelId]
	if cached == nil {
		return
	}
	var channel Channel
	if err := DB.WithContext(ctx).First(&channel, channelId).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to refresh channel status cache: channel_id=%d, error=%v", channelId, err))
		return
	}
	if channel.ChannelInfo.IsMultiKey {
		channel.Keys = channel.GetKeys()
		if cached.ChannelInfo.IsMultiKey && cached.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling && channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
			channel.ChannelInfo.MultiKeyPollingIndex = cached.ChannelInfo.MultiKeyPollingIndex
		}
	}
	replaceCachedChannelLocked(&channel)
}

func EnableChannelByTag(tag string) error {
	return setChannelStatusByTag(tag, common.ChannelStatusEnabled)
}

func DisableChannelByTag(tag string) error {
	return setChannelStatusByTag(tag, common.ChannelStatusManuallyDisabled)
}

// Lock the source of tag membership before updating either table. A second
// lookup by abilities.tag can pick up stale rows or a concurrent tag change.
func lockedChannelIDsByTag(tx *gorm.DB, tag string) ([]int, error) {
	var ids []int
	err := lockForUpdate(tx).Model(&Channel{}).Where("tag = ?", tag).Order("id").Pluck("id", &ids).Error
	return ids, err
}

func setChannelStatusByTag(tag string, status int) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		ids, err := lockedChannelIDsByTag(tx, tag)
		if err != nil {
			return err
		}
		for chunk := range slices.Chunk(ids, 200) {
			if err := tx.Model(&Channel{}).Where("id IN ?", chunk).Update("status", status).Error; err != nil {
				return err
			}
			if err := tx.Model(&Ability{}).Where("channel_id IN ?", chunk).Update("enabled", status == common.ChannelStatusEnabled).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func EditChannelByTag(tag string, newTag *string, modelMapping *string, models *string, group *string, priority *int64, weight *uint, paramOverride *string, headerOverride *string) error {
	updateData := Channel{}
	shouldReCreateAbilities := false
	// 如果 newTag 不为空且不等于 tag，则更新 tag
	if newTag != nil && *newTag != tag {
		updateData.Tag = newTag
	}
	if modelMapping != nil {
		updateData.ModelMapping = modelMapping
	}
	if models != nil && *models != "" {
		shouldReCreateAbilities = true
		updateData.Models = *models
	}
	if group != nil && *group != "" {
		shouldReCreateAbilities = true
		updateData.Group = *group
	}
	if priority != nil {
		updateData.Priority = priority
	}
	if weight != nil {
		updateData.Weight = weight
	}
	if paramOverride != nil {
		updateData.ParamOverride = paramOverride
	}
	if headerOverride != nil {
		updateData.HeaderOverride = headerOverride
	}

	if err := updateData.ValidateRoutes(); err != nil {
		return err
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		ids, err := lockedChannelIDsByTag(tx, tag)
		if err != nil {
			return err
		}
		for chunk := range slices.Chunk(ids, 200) {
			if err := tx.Model(&Channel{}).Where("id IN ?", chunk).Updates(updateData).Error; err != nil {
				return err
			}
			if !shouldReCreateAbilities {
				if err := updateChannelAbilityFields(tx, chunk, newTag, priority, weight); err != nil {
					return err
				}
				continue
			}
			var channels []Channel
			if err := tx.Select("id", "models", "group", "priority", "weight", "tag", "status").Where("id IN ?", chunk).Find(&channels).Error; err != nil {
				return err
			}
			for i := range channels {
				if err := channels[i].UpdateAbilities(tx); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func UpdateChannelUsedQuota(id int, quota int) {
	if common.BatchUpdateEnabled {
		addNewRecord(BatchUpdateTypeChannelUsedQuota, id, quota)
		return
	}
	defer channelUsageWrites.lock(DB, id)()
	_ = updateChannelUsedQuota(DB, id, quota)
}

func updateChannelUsedQuota(db *gorm.DB, id int, quota int) error {
	err := db.Model(&Channel{}).Where("id = ?", id).Update("used_quota", gorm.Expr("used_quota + ?", quota)).Error
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to update channel used quota: channel_id=%d, delta_quota=%d, error=%v", id, quota, err))
	}
	return err
}

func DeleteChannelByStatus(status int64) (int64, error) {
	return deleteChannelsByStatus(status)
}

func DeleteDisabledChannel() (int64, error) {
	return deleteChannelsByStatus(common.ChannelStatusAutoDisabled, common.ChannelStatusManuallyDisabled)
}

func deleteChannelsByStatus(statuses ...int64) (int64, error) {
	var count int64
	err := DB.Transaction(func(tx *gorm.DB) error {
		var ids []int
		if err := lockForUpdate(tx).Model(&Channel{}).Where("status IN ?", statuses).Order("id").Pluck("id", &ids).Error; err != nil {
			return err
		}
		var err error
		count, err = deleteChannelRows(tx, ids)
		return err
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func GetPaginatedTags(offset int, limit int) ([]*string, error) {
	return GetPaginatedChannelTags(DB.Model(&Channel{}), offset, limit)
}

func GetPaginatedChannelTags(query *gorm.DB, offset int, limit int) ([]*string, error) {
	var tags []*string
	err := query.
		Select("DISTINCT tag").
		Where("tag is not null AND tag != ''").
		Order(clause.OrderByColumn{Column: clause.Column{Name: "tag"}}).
		Offset(offset).
		Limit(limit).
		Find(&tags).Error
	return tags, err
}

func SearchTags(keyword string, group string, model string, idSort bool) ([]*string, error) {
	var tags []*string
	modelsCol := "`models`"

	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		modelsCol = `"models"`
	}

	baseURLCol := "`base_url`"
	// 如果是 PostgreSQL，使用双引号
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		baseURLCol = `"base_url"`
	}

	order := "priority desc"
	if idSort {
		order = "id desc"
	}

	// 构造基础查询
	baseQuery := DB.Model(&Channel{}).Omit("key")

	// 构造WHERE子句
	whereClause := "(id = ? OR name LIKE ? OR " + commonKeyCol + " = ? OR " + baseURLCol + " LIKE ?) AND " + modelsCol + " LIKE ?"
	args := []any{common.String2Int(keyword), "%" + keyword + "%", keyword, "%" + keyword + "%", "%" + model + "%"}
	baseQuery = ApplyChannelGroupFilter(baseQuery.Where(whereClause, args...), group)

	subQuery := baseQuery.
		Select("tag").
		Where("tag != ''").
		Order(order)

	err := DB.Table("(?) as sub", subQuery).
		Select("DISTINCT tag").
		Find(&tags).Error

	if err != nil {
		return nil, err
	}

	return tags, nil
}

// CompileIgnoredModelRules validates saved settings and legacy rules before
// upstream model sync. Only entries with the regex: prefix are expressions.
func CompileIgnoredModelRules(rules []string) (map[string]bool, []*regexp.Regexp, error) {
	names := make(map[string]bool)
	var patterns []*regexp.Regexp
	for _, rule := range rules {
		rule = strings.TrimSpace(rule)
		pattern, ok := strings.CutPrefix(rule, "regex:")
		if !ok {
			names[rule] = true
			continue
		}
		re, err := regexp.Compile(strings.TrimSpace(pattern))
		if err != nil {
			return nil, nil, fmt.Errorf("invalid upstream_model_update_ignored_models regex: %w", err)
		}
		patterns = append(patterns, re)
	}
	return names, patterns, nil
}

func (channel *Channel) ValidateSettings() error {
	channelParams := &dto.ChannelSettings{}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), channelParams)
		if err != nil {
			return err
		}
	}
	if _, err := common.ParseProxyURLStrict(channelParams.Proxy); err != nil {
		return fmt.Errorf("invalid channel proxy: %w", err)
	}
	if err := channelParams.ValidateHTTPTransport(); err != nil {
		return err
	}
	channelOtherSettings := &dto.ChannelOtherSettings{}
	if channel.OtherSettings != "" {
		err := common.UnmarshalJsonStr(channel.OtherSettings, channelOtherSettings)
		if err != nil {
			return err
		}
	}
	if _, _, err := CompileIgnoredModelRules(channelOtherSettings.UpstreamModelUpdateIgnoredModels); err != nil {
		return err
	}
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if channelOtherSettings.AdvancedCustom == nil {
			return fmt.Errorf("advanced_custom is required")
		}
	}
	if channelOtherSettings.AdvancedCustom != nil {
		if err := channelOtherSettings.AdvancedCustom.Validate(); err != nil {
			return err
		}
	}
	if channel.Type == constant.ChannelTypeAdvancedCustom && channelOtherSettings.UpstreamModelUpdateCheckEnabled {
		if _, ok := channelOtherSettings.AdvancedCustom.ModelListRoute(); !ok {
			return fmt.Errorf("advanced custom channels require a %s route when upstream model update checks are enabled", dto.AdvancedCustomModelListPath)
		}
	}
	return nil
}

func (channel *Channel) GetSetting() dto.ChannelSettings {
	// Seed the default before decoding so existing channels need no backfill
	// and an explicit false remains authoritative.
	setting := dto.ChannelSettings{ToolCallCompatibilityEnabled: channel.Type == constant.ChannelTypeGemini}
	if channel.Setting != nil && *channel.Setting != "" {
		err := common.Unmarshal([]byte(*channel.Setting), &setting)
		if err != nil {
			common.SysError(fmt.Sprintf("invalid persisted channel setting: channel_id=%d; original value preserved", channel.Id))
			return dto.ChannelSettings{}
		}
	}
	return setting
}

func (channel *Channel) SetSetting(setting dto.ChannelSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.Setting = common.GetPointer[string](string(settingBytes))
}

func (channel *Channel) GetOtherSettings() dto.ChannelOtherSettings {
	setting := dto.ChannelOtherSettings{}
	if channel.OtherSettings != "" {
		err := common.UnmarshalJsonStr(channel.OtherSettings, &setting)
		if err != nil {
			common.SysError(fmt.Sprintf("invalid persisted channel settings: channel_id=%d; original value preserved", channel.Id))
			return dto.ChannelOtherSettings{}
		}
	}
	return setting
}

func (channel *Channel) SetOtherSettings(setting dto.ChannelOtherSettings) {
	settingBytes, err := common.Marshal(setting)
	if err != nil {
		common.SysLog(fmt.Sprintf("failed to marshal setting: channel_id=%d, error=%v", channel.Id, err))
		return
	}
	channel.OtherSettings = string(settingBytes)
}

func (channel *Channel) GetParamOverride() map[string]interface{} {
	paramOverride := make(map[string]interface{})
	if channel.ParamOverride != nil && *channel.ParamOverride != "" {
		err := common.Unmarshal([]byte(*channel.ParamOverride), &paramOverride)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal param override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return paramOverride
}

func (channel *Channel) GetHeaderOverride() map[string]interface{} {
	headerOverride := make(map[string]interface{})
	if channel.HeaderOverride != nil && *channel.HeaderOverride != "" {
		err := common.Unmarshal([]byte(*channel.HeaderOverride), &headerOverride)
		if err != nil {
			common.SysLog(fmt.Sprintf("failed to unmarshal header override: channel_id=%d, error=%v", channel.Id, err))
		}
	}
	return headerOverride
}

func GetChannelsByIds(ids []int) ([]*Channel, error) {
	var channels []*Channel
	err := DB.Where("id in (?)", ids).Find(&channels).Error
	return channels, err
}

func BatchSetChannelTag(ids []int, tag *string) error {
	// 开启事务
	tx := DB.Begin()
	if tx.Error != nil {
		return tx.Error
	}

	// 更新标签
	err := tx.Model(&Channel{}).Where("id in (?)", ids).Update("tag", tag).Error
	if err != nil {
		tx.Rollback()
		return err
	}

	// Read our uncommitted tag changes before rebuilding abilities.
	var channels []*Channel
	err = tx.Where("id in (?)", ids).Find(&channels).Error
	if err != nil {
		tx.Rollback()
		return err
	}

	for _, channel := range channels {
		err = channel.UpdateAbilities(tx)
		if err != nil {
			tx.Rollback()
			return err
		}
	}

	// 提交事务
	return tx.Commit().Error
}

// CountAllChannels returns total channels in DB
func CountAllChannels() (int64, error) {
	var total int64
	err := DB.Model(&Channel{}).Count(&total).Error
	return total, err
}

// CountAllTags returns number of non-empty distinct tags
func CountAllTags() (int64, error) {
	return CountChannelTags(DB.Model(&Channel{}))
}

func CountChannelTags(query *gorm.DB) (int64, error) {
	var total int64
	err := query.Where("tag is not null AND tag != ''").Distinct("tag").Count(&total).Error
	return total, err
}

// Get channels of specified type with pagination
func GetChannelsByType(startIdx int, num int, idSort bool, channelType int) ([]*Channel, error) {
	var channels []*Channel
	order := "priority desc"
	if idSort {
		order = "id desc"
	}
	err := DB.Where("type = ?", channelType).Order(order).Limit(num).Offset(startIdx).Omit("key").Find(&channels).Error
	return channels, err
}

// Count channels of specific type
func CountChannelsByType(channelType int) (int64, error) {
	var count int64
	err := DB.Model(&Channel{}).Where("type = ?", channelType).Count(&count).Error
	return count, err
}

// Return map[type]count for all channels
func CountChannelsGroupByType() (map[int64]int64, error) {
	type result struct {
		Type  int64 `gorm:"column:type"`
		Count int64 `gorm:"column:count"`
	}
	var results []result
	err := DB.Model(&Channel{}).Select("type, count(*) as count").Group("type").Find(&results).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[int64]int64)
	for _, r := range results {
		counts[r.Type] = r.Count
	}
	return counts, nil
}
