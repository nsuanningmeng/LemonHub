package model

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrInvalidGroupName  = errors.New("invalid or reserved group name")
	ErrGroupNameConflict = errors.New("destination group already in use")
	ErrGroupNotFound     = errors.New("source group not found")
	ErrGroupListTooLong  = errors.New("renamed group list exceeds storage capacity")
	ErrGroupInUse        = errors.New("an in-flight operation still depends on this group name")
	ErrGroupPendingOrder = errors.New("a pending subscription order references the group")
	ErrGroupCacheRefresh = errors.New("group renamed but cache refresh failed")
)

// "default" is used for new accounts and channels, and "auto" expands at request time.
// A group must also fit task.group (50 characters) and must not be interpreted as a
// special access rule or a channel filter sentinel.
func validateGroupRename(oldName, newName string) error {
	if oldName == "" || oldName != strings.TrimSpace(oldName) || newName == "" || oldName == newName ||
		oldName == "default" || oldName == "auto" || strings.EqualFold(newName, "default") || strings.EqualFold(newName, "auto") ||
		strings.Contains(oldName, ",") || strings.Contains(newName, ",") || strings.IndexFunc(newName, unicode.IsControl) >= 0 ||
		!utf8.ValidString(newName) || utf8.RuneCountInString(newName) > 50 ||
		strings.HasPrefix(oldName, "+:") || strings.HasPrefix(oldName, "-:") ||
		strings.HasPrefix(newName, "+:") || strings.HasPrefix(newName, "-:") ||
		newName == "__proto__" || NormalizeChannelGroupFilter(newName) == "" {
		return ErrInvalidGroupName
	}
	return nil
}

// Never infer a merge. A stale reference to the destination could give an
// unrelated key access to the renamed channel pool.
func renameGroupList(raw, oldName, newName string) (string, error) {
	parts := strings.Split(raw, ",")
	changed := false
	for i, part := range parts {
		switch strings.TrimSpace(part) {
		case newName:
			return "", ErrGroupNameConflict
		case oldName:
			parts[i] = newName
			changed = true
		}
	}
	if !changed {
		return raw, nil
	}
	return strings.Join(parts, ","), nil
}

// RenameGroup is an explicit operation, never inferred from unrelated option
// additions and deletions. Logs, usage aggregates and task billing snapshots
// retain the name in effect when the request was made.
func RenameGroup(oldName, newName string) error {
	newName = strings.TrimSpace(newName)
	if err := validateGroupRename(oldName, newName); err != nil {
		return err
	}

	optionWriterMu.Lock()
	defer optionWriterMu.Unlock()
	channelRefreshMu.Lock()
	defer channelRefreshMu.Unlock()

	// On MySQL a snapshot taken before locking the plans could hide a user
	// upgrade that committed while the rename was waiting for a plan lock.
	txOptions := &sql.TxOptions{}
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		txOptions.Isolation = sql.LevelReadCommitted
	}
	var options map[string]string
	var snapshot *channelCacheSnapshot
	var planIDs []int
	var refreshIdentities func() error
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		var otherGroups []string
		options, otherGroups, err = persistGroupRenameOptions(tx, oldName, newName)
		if err != nil {
			return err
		}
		if err := checkGroupRenameActivity(tx, oldName, newName); err != nil {
			return err
		}
		// Checkout locks the plan before the user. Acquire channel locks
		// last, as in task settlement.
		planIDs, err = renameGroupPlans(tx, oldName, newName)
		if err != nil {
			return err
		}
		if err := checkGroupRenameOrders(tx, oldName, newName, planIDs); err != nil {
			return err
		}
		refreshIdentities, err = renameGroupIdentities(tx, oldName, newName)
		if err != nil {
			return err
		}
		if err := renameGroupSubscriptions(tx, oldName, newName); err != nil {
			return err
		}
		snapshot, err = renameGroupChannels(tx, oldName, newName, otherGroups)
		return err
	}, txOptions)
	if err != nil {
		return err
	}

	// Only a confirmed commit may change live caches. A refresh error does not
	// mean that callers should replay the transaction.
	var cacheErr error
	// Publish membership last so the first request under the new name sees
	// the new access rules and special prices. Both aliases are mirrored.
	for key, value := range options {
		if key == "GroupRatio" || key == "group_ratio_setting.group_ratio" {
			continue
		}
		if err := updateOptionMap(key, value); err != nil {
			cacheErr = ErrGroupCacheRefresh
		}
	}
	if err := updateOptionMap("GroupRatio", options["GroupRatio"]); err != nil {
		cacheErr = ErrGroupCacheRefresh
	}
	publishChannelCache(snapshot)
	for _, id := range planIDs {
		InvalidateSubscriptionPlanCache(id)
	}
	if err := refreshIdentities(); err != nil {
		cacheErr = ErrGroupCacheRefresh
	}
	return cacheErr
}

// Initialized defaults may not have an options row. Prefer locked persisted
// values so another node's changes are not lost between synchronization ticks.
func persistGroupRenameOptions(tx *gorm.DB, oldName, newName string) (map[string]string, []string, error) {
	values := map[string]string{
		"GroupRatio":                 ratio_setting.GroupRatio2JSONString(),
		"GroupGroupRatio":            ratio_setting.GroupGroupRatio2JSONString(),
		"TopupGroupRatio":            common.TopupGroupRatio2JSONString(),
		"UserUsableGroups":           setting.UserUsableGroups2JSONString(),
		"AutoGroups":                 setting.AutoGroups2JsonString(),
		"ModelRequestRateLimitGroup": setting.ModelRequestRateLimitGroup2JSONString(),
		groupSpecialUsableOption:     ratio_setting.GetGroupRatioSetting().GroupSpecialUsableGroup.MarshalJSONString(),
	}
	// Both spellings write the same live ratio maps. Conflicting definitions
	// would make the effective rate depend on database read order.
	aliases := groupRatioOptionAliases
	keys := make([]string, 0, len(values)+len(aliases))
	for key := range values {
		keys = append(keys, key)
	}
	for key := range aliases {
		keys = append(keys, key)
	}
	var rows []Option
	if err := lockForUpdate(tx).Where(map[string]any{"key": keys}).
		Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		stored[row.Key] = row.Value
		if _, ok := values[row.Key]; ok {
			values[row.Key] = row.Value
		}
	}
	for alias, key := range aliases {
		value, exists := stored[alias]
		if !exists {
			continue
		}
		if canonical, ok := stored[key]; ok {
			var a, b any
			if common.UnmarshalJsonStr(canonical, &a) != nil || common.UnmarshalJsonStr(value, &b) != nil || !reflect.DeepEqual(a, b) {
				return nil, nil, errors.New("conflicting stored group ratios")
			}
			continue
		}
		values[key] = value
	}

	updates, err := renamedGroupOptions(values, oldName, newName)
	if err != nil {
		return nil, nil, err
	}
	var otherGroups []string
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		otherGroups, err = groupRenameRoutingNames(values, oldName, newName)
		if err != nil {
			return nil, nil, err
		}
		// An account can use its own group in the playground even without
		// a registered ratio. Check the column's collation before updating.
		var matches []string
		if err := tx.Model(&User{}).Where(commonGroupCol+" = ?", newName).Pluck("group", &matches).Error; err != nil {
			return nil, nil, err
		}
		for _, name := range matches {
			if name != oldName {
				return nil, nil, ErrGroupNameConflict
			}
		}
	}
	for key, value := range updates {
		if _, exists := stored[key]; exists {
			if err := tx.Model(&Option{Key: key}).UpdateColumn("value", value).Error; err != nil {
				return nil, nil, err
			}
		} else {
			// Do not overwrite a concurrent insert into a previously absent row.
			if err := tx.Create(&Option{Key: key, Value: value}).Error; err != nil {
				return nil, nil, err
			}
		}
	}
	// Keep a single durable value per setting. Leaving an old alias in the
	// database could undo the next UI edit when the options are reloaded.
	for alias, key := range aliases {
		if value, changed := updates[key]; changed {
			if _, exists := stored[alias]; exists {
				if err := tx.Delete(&Option{Key: alias}).Error; err != nil {
					return nil, nil, err
				}
			}
			updates[alias] = value
		}
	}
	return updates, otherGroups, nil
}

func renameGroupChannels(tx *gorm.DB, oldName, newName string, otherGroups []string) (*channelCacheSnapshot, error) {
	var channels []*Channel
	if err := lockForUpdate(tx).Order("id").Find(&channels).Error; err != nil {
		return nil, err
	}
	// A case-insensitive SQL collation can route a new name to an unrelated
	// channel even when the strings differ in Go. A case-only rename is safe
	// when the only matching abilities belong to the original group.
	var existing []string
	if err := tx.Model(&Ability{}).Where(commonGroupCol+" = ?", newName).Pluck("group", &existing).Error; err != nil {
		return nil, err
	}
	for _, group := range existing {
		if group != oldName {
			return nil, ErrGroupNameConflict
		}
	}
	for _, channel := range channels {
		groups, err := renameGroupList(channel.Group, oldName, newName)
		if err != nil {
			return nil, err
		}
		if groups == channel.Group {
			continue
		}
		if utf8.RuneCountInString(groups) > maxChannelGroupChars {
			return nil, ErrGroupListTooLong
		}
		channel.Group = groups
		if err := tx.Model(channel).UpdateColumn("group", groups).Error; err != nil {
			return nil, err
		}
		if err := channel.UpdateAbilities(tx); err != nil {
			return nil, err
		}
	}
	if len(otherGroups) > 0 {
		// Include grants that have no price or channel of their own.
		var collisions []string
		if err := tx.Model(&Ability{}).Where(commonGroupCol+" = ? AND "+commonGroupCol+" IN ?", newName, otherGroups).
			Limit(1).Pluck("group", &collisions).Error; err != nil {
			return nil, err
		}
		if len(collisions) > 0 {
			return nil, ErrGroupNameConflict
		}
	}
	if !common.MemoryCacheEnabled {
		return nil, nil
	}
	var abilities []*Ability
	if err := tx.Find(&abilities).Error; err != nil {
		return nil, err
	}
	return prepareChannelCache(channels, abilities), nil
}

// A running campaign keeps its recipient filter in memory between batches.
// Only legacy unfinished tasks without a billing snapshot look up current
// prices at settlement. Never rewrite a campaign, task or consumption record.
func checkGroupRenameActivity(tx *gorm.DB, oldName, newName string) error {
	names := []string{oldName, newName}
	var campaigns []int
	if err := tx.Model(&EmailCampaign{}).Where("status IN ? AND target_group IN ?",
		[]string{EmailCampaignStatusPending, EmailCampaignStatusSending}, names).
		Limit(1).Pluck("id", &campaigns).Error; err != nil {
		return err
	}
	if len(campaigns) != 0 {
		return ErrGroupInUse
	}
	var tasks []Task
	return taskBillingReadyScope(tx).Select("id", commonGroupCol, "private_data").
		Where(commonGroupCol+" IN ? AND status NOT IN ?", names, []string{TaskStatusSuccess, TaskStatusFailure}).
		FindInBatches(&tasks, 256, func(_ *gorm.DB, _ int) error {
			for _, task := range tasks {
				if (task.Group == oldName || task.Group == newName) && task.PrivateData.BillingContext == nil {
					return ErrGroupInUse
				}
			}
			return nil
		}).Error
}

// GroupPolicyReady prevents an unchanged key from bypassing account-specific
// restrictions when a different node has committed a rename. A legacy account
// without a base price is valid if it is also unpriced in the shared options.
func GroupPolicyReady(group string) bool {
	if group == "" || ratio_setting.ContainsGroupRatio(group) {
		return true
	}
	optionWriterMu.RLock()
	defer optionWriterMu.RUnlock()
	if ratio_setting.ContainsGroupRatio(group) {
		return true
	}
	var rows []Option
	if err := DB.Where(map[string]any{"key": []string{"GroupRatio", "group_ratio_setting.group_ratio"}}).Find(&rows).Error; err != nil {
		return false
	}
	// Match startup and option synchronization even when a legacy alias
	// still lists a group omitted from the authoritative price table.
	stored := make(map[string]string, len(rows))
	for _, row := range rows {
		stored[row.Key] = row.Value
	}
	for _, row := range rows {
		if shadowedOption(row.Key, stored) {
			continue
		}
		var groups map[string]float64
		if common.UnmarshalJsonStr(row.Value, &groups) != nil {
			return false
		}
		if _, registered := groups[group]; registered {
			return false
		}
	}
	return true
}
