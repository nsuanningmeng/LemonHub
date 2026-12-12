package model

import (
	"context"
	"fmt"
	"slices"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"gorm.io/gorm"
)

const groupIdentityBatchSize = 256

type tokenGroupCacheChange struct {
	id                 int
	cacheKey, fenceKey string
	oldGroup, oldAuto  string
	newGroup, newAuto  string
}

func (token *Token) renameGroups(oldName, newName string) (bool, error) {
	next, err := renameGroupList(token.Group, oldName, newName)
	if err != nil {
		return false, err
	}
	groups, err := token.GetAutoGroups()
	if err != nil {
		return false, fmt.Errorf("invalid auto groups for token %d: %w", token.Id, err)
	}
	changed, err := renameAutoGroups(groups, oldName, newName)
	if err != nil {
		return false, err
	}
	if changed {
		if err := token.SetAutoGroups(groups); err != nil {
			return false, err
		}
	}
	if !changed && next == token.Group {
		return false, nil
	}
	// GORM maps the defaulted string to varchar(191) on MySQL. Non-strict
	// servers may silently truncate it or the TEXT snapshot during UPDATE.
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) && (utf8.RuneCountInString(next) > 191 || len(token.AutoGroups) > 65535) {
		return false, ErrGroupListTooLong
	}
	token.Group = next
	return true, nil
}

// Scan without write locks first. The group columns have no indexes, so
// locking a scan could stall unrelated billing writes for the whole migration.
// Re-read candidates under primary key locks before touching either field.
func renameGroupIdentities(tx *gorm.DB, oldName, newName string) (func() error, error) {
	var userIDs []int
	var users []User
	candidates := tx.Select("id").Where(commonGroupCol+" IN ?", []string{oldName, newName})
	err := candidates.FindInBatches(&users, groupIdentityBatchSize, func(tx *gorm.DB, _ int) error {
		ids := make([]int, 0, len(users))
		for _, user := range users {
			ids = append(ids, user.Id)
		}
		var locked []User
		if err := lockForUpdate(tx).Select("id", commonGroupCol).Order("id").Find(&locked, ids).Error; err != nil {
			return err
		}
		ids = ids[:0]
		for _, user := range locked {
			switch user.Group { // Exact match even under a case-insensitive collation.
			case newName:
				return ErrGroupNameConflict
			case oldName:
				ids = append(ids, user.Id)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		if err := tx.Model(&User{}).Where("id IN ?", ids).UpdateColumn("group", newName).Error; err != nil {
			return err
		}
		if common.RedisEnabled {
			userIDs = append(userIDs, ids...)
		}
		return nil
	}).Error
	if err != nil {
		return nil, err
	}

	var changes []tokenGroupCacheChange
	var tokens []Token
	columns := []string{"id", commonGroupCol, "auto_groups"}
	err = tx.Select(columns).FindInBatches(&tokens, groupIdentityBatchSize, func(tx *gorm.DB, _ int) error {
		ids := make([]int, 0, len(tokens))
		for _, token := range tokens {
			changed, err := token.renameGroups(oldName, newName)
			if err != nil {
				return err
			}
			if changed {
				ids = append(ids, token.Id)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		var locked []Token
		fields := columns
		if common.RedisEnabled {
			fields = append(fields, commonKeyCol)
		}
		if err := lockForUpdate(tx).Select(fields).Order("id").Find(&locked, ids).Error; err != nil {
			return err
		}
		for _, token := range locked {
			before := token
			changed, err := token.renameGroups(oldName, newName)
			if err != nil {
				return err
			}
			if !changed {
				continue
			}
			updates := make(map[string]any)
			if token.Group != before.Group {
				updates["group"] = token.Group
			}
			if token.AutoGroups != before.AutoGroups {
				updates["auto_groups"] = token.AutoGroups
			}
			if err := tx.Model(&token).UpdateColumns(updates).Error; err != nil {
				return err
			}
			if common.RedisEnabled && token.Key != "" {
				changes = append(changes, tokenGroupCacheChange{
					id: token.Id, cacheKey: getTokenCacheKey(token.Key), fenceKey: getTokenCacheFenceKey(token.Key),
					oldGroup: before.Group, oldAuto: before.AutoGroups,
					newGroup: token.Group, newAuto: token.AutoGroups,
				})
			}
		}
		return nil
	}).Error
	if err != nil {
		return nil, err
	}
	return func() error {
		firstErr := refreshRenamedTokenGroups(changes)
		// Skip cold users. RefreshUserGroupCache verifies every write against
		// the database and can otherwise create an auth version key per account.
		ctx := context.Background()
		for batch := range slices.Chunk(userIDs, groupIdentityBatchSize) {
			pipe := common.RDB.Pipeline()
			warm := make([]*redis.BoolCmd, len(batch))
			for i, id := range batch {
				warm[i] = pipe.HExists(ctx, getUserCacheKey(id), "Id")
			}
			if _, err := pipe.Exec(ctx); err != nil {
				return err
			}
			for i, result := range warm {
				if !result.Val() {
					continue
				}
				if err := RefreshUserGroupCache(batch[i]); err != nil && firstErr == nil {
					firstErr = err
				}
			}
		}
		return firstErr
	}, nil
}

// Token hashes hold the live spendable balance. Only patch an existing hash
// that still has the exact pre-rename metadata, preserving pending debits,
// expiry, and any newer changes written after the transaction committed.
// Also guard delayed cache fills (including task reconciliation) on both
// warm and cold keys without weakening an unrelated mutation fence.
func refreshRenamedTokenGroups(changes []tokenGroupCacheChange) error {
	const script = tokenGroupFenceLua + `
local matches = redis.call('HGET', KEYS[1], 'Id') == ARGV[1]
  and (redis.call('HGET', KEYS[1], 'Group') or '') == ARGV[2]
  and (redis.call('HGET', KEYS[1], 'AutoGroups') or '') == ARGV[3]
if (not fence and (matches or redis.call('EXISTS', KEYS[1]) == 0))
  or (fence and fence == groupFence(ARGV[2], ARGV[3])) then
  redis.call('SET', KEYS[2], groupFence(ARGV[4], ARGV[5]), 'EX', ARGV[6])
end
if matches then
  redis.call('HSET', KEYS[1], 'Group', ARGV[4], 'AutoGroups', ARGV[5])
end
return 1`
	ctx := context.Background()
	var firstErr error
	for batch := range slices.Chunk(changes, groupIdentityBatchSize) {
		pipe := common.RDB.Pipeline()
		for _, change := range batch {
			pipe.Eval(ctx, script, []string{change.cacheKey, change.fenceKey},
				change.id, change.oldGroup, change.oldAuto, change.newGroup, change.newAuto, tokenCacheFenceSeconds)
		}
		if _, err := pipe.Exec(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
