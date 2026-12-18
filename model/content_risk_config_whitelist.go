package model

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Revoked and expired rows remain as version fences. Re-adding an exemption
// never lets an old review or delayed penalty reuse an earlier generation.
type RiskWhitelist struct {
	SiteID    int    `json:"site_id" gorm:"primaryKey;autoIncrement:false"`
	UserID    int    `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Username  string `json:"username" gorm:"->;-:migration"`
	ActorID   int    `json:"actor_id"`
	Reason    string `json:"reason" gorm:"type:text"`
	ExpiresAt int64  `json:"expires_at" gorm:"index"`
	Revoked   bool   `json:"revoked"`
	UpdatedAt int64  `json:"updated_at" gorm:"autoUpdateTime:false"`
	Version   int64  `json:"version"`
	Status    string `json:"status" gorm:"-"`
}

type RiskWhitelistChange struct {
	UserID    int    `json:"user_id"`
	Version   int64  `json:"version"`
	Reason    string `json:"reason"`
	ExpiresAt int64  `json:"expires_at"`
	Permanent bool   `json:"permanent"`
	Revoke    bool   `json:"revoke"`
}

type RiskConfigAudit struct {
	ID        int    `json:"id"`
	SiteID    int    `json:"site_id" gorm:"index:idx_risk_config_audit_account;index:idx_risk_cache_epoch"`
	UserID    int    `json:"user_id" gorm:"index:idx_risk_config_audit_account"`
	ActorID   int    `json:"actor_id"`
	Action    string `json:"action" gorm:"size:48;index:idx_risk_cache_epoch"`
	Before    string `json:"before" gorm:"column:previous_value;size:262144"`
	After     string `json:"after" gorm:"column:new_value;type:text"`
	Reason    string `json:"reason" gorm:"type:text"`
	CreatedAt int64  `json:"created_at"`
}

var ErrRiskConflict = errors.New("content risk settings changed, refresh before saving")
var ErrRiskInvalid = errors.New("invalid content risk settings")

func (w RiskWhitelist) statusAt(now int64) string {
	switch {
	case w.Version == 0:
		return "none"
	case w.Revoked:
		return "revoked"
	case w.ExpiresAt != 0 && w.ExpiresAt <= now:
		return "expired"
	default:
		return "active"
	}
}

// Use a primary-key projection on the authoritative database for each
// authorization fence. No cache invalidation or listener can revive a grant.
func GetRiskExemption(ctx context.Context, siteID, userID int) (bool, int64, error) {
	if siteID < 0 || userID <= 0 {
		return false, 0, ErrRiskInvalid
	}
	db := DB.WithContext(ctx)
	owner := db.Model(&User{}).Select("1").Where("id = ? AND site_id = ? AND status = ?", userID, siteID, common.UserStatusEnabled)
	return readRiskExemption(db.Where("EXISTS (?)", owner), siteID, userID)
}

// Called after locking the user row, in the same transaction as the penalty.
func RiskWhitelistVersionTx(tx *gorm.DB, siteID, userID int) (bool, int64, error) {
	return readRiskExemption(lockForUpdate(tx), siteID, userID)
}

func readRiskExemption(tx *gorm.DB, siteID, userID int) (bool, int64, error) {
	var grant RiskWhitelist
	err := tx.Select("version", "expires_at", "revoked").Where("site_id = ? AND user_id = ?", siteID, userID).Limit(1).Find(&grant).Error
	if err != nil {
		return false, 0, err
	}
	return grant.statusAt(time.Now().Unix()) == "active", grant.Version, nil
}

func ChangeRiskWhitelist(ctx context.Context, siteID, actorID, actorRole int, change RiskWhitelistChange) error {
	reason := strings.TrimSpace(change.Reason)
	if siteID < 0 || actorID <= 0 || actorRole != common.RoleAdminUser && actorRole != common.RoleRootUser || change.UserID <= 0 || reason == "" || len(reason) > 2048 {
		return ErrRiskInvalid
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target User
		if err := lockForUpdate(tx).Select("id", "role").Where("id = ? AND site_id = ?", change.UserID, siteID).Take(&target).Error; err != nil {
			return err
		}
		if actorRole != common.RoleRootUser && actorRole <= target.Role {
			return ErrRiskInvalid
		}
		var old RiskWhitelist
		if err := lockForUpdate(tx).Where("site_id = ? AND user_id = ?", siteID, target.Id).Limit(1).Find(&old).Error; err != nil {
			return err
		}
		if old.Version != change.Version {
			return ErrRiskConflict
		}
		now := time.Now().Unix()
		grant := RiskWhitelist{SiteID: siteID, UserID: target.Id, ActorID: actorID, Reason: reason, ExpiresAt: change.ExpiresAt, Revoked: change.Revoke, UpdatedAt: now, Version: old.Version + 1}
		action := "grant"
		if change.Revoke {
			if old.Version == 0 || old.Revoked {
				return ErrRiskConflict
			}
			grant.ExpiresAt = old.ExpiresAt
			action = "revoke"
		} else {
			if change.Permanent && change.ExpiresAt != 0 || !change.Permanent && (change.ExpiresAt <= now || change.ExpiresAt > 253402300799) {
				return ErrRiskInvalid
			}
			if old.statusAt(now) == "active" {
				action = "renew"
			}
		}
		if old.Version == 0 {
			if err := tx.Create(&grant).Error; err != nil {
				return err
			}
		} else {
			update := tx.Model(&RiskWhitelist{}).Where("site_id = ? AND user_id = ? AND version = ?", siteID, target.Id, old.Version).
				Select("actor_id", "reason", "expires_at", "revoked", "updated_at", "version").Updates(&grant)
			if update.Error != nil {
				return update.Error
			}
			if update.RowsAffected != 1 {
				return ErrRiskConflict
			}
		}
		old.Status = old.statusAt(now)
		grant.Status = grant.statusAt(now)
		before, err := common.Marshal(old)
		if err != nil {
			return err
		}
		after, err := common.Marshal(grant)
		if err != nil {
			return err
		}
		return tx.Create(&RiskConfigAudit{SiteID: siteID, ActorID: actorID, UserID: target.Id, Action: action, Reason: reason, Before: string(before), After: string(after)}).Error
	})
}

func ListRiskWhitelist(ctx context.Context, siteID, userID int, username, status string, offset, limit int) ([]RiskWhitelist, int64, error) {
	now := time.Now().Unix()
	query := DB.WithContext(ctx).Table("risk_whitelists AS w").Joins("JOIN users AS u ON u.id = w.user_id AND u.site_id = w.site_id AND u.deleted_at IS NULL").Where("w.site_id = ?", siteID)
	if userID > 0 {
		query = query.Where("w.user_id = ?", userID)
	}
	if username != "" {
		query = query.Where("u.username LIKE ?", "%"+username+"%")
	}
	switch status {
	case "", "all":
	case "active":
		query = query.Where("w.revoked = ? AND (w.expires_at = 0 OR w.expires_at > ?)", false, now)
	case "expired":
		query = query.Where("w.revoked = ? AND w.expires_at > 0 AND w.expires_at <= ?", false, now)
	case "revoked":
		query = query.Where("w.revoked = ?", true)
	default:
		return nil, 0, ErrRiskInvalid
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var grants []RiskWhitelist
	err := query.Select("w.*, u.username").Order("w.updated_at DESC, w.user_id DESC").Offset(offset).Limit(limit).Find(&grants).Error
	for i := range grants {
		grants[i].Status = grants[i].statusAt(now)
	}
	return grants, total, err
}

type RiskTarget struct {
	ID       int    `json:"id"`
	SiteID   int    `json:"site_id"`
	Username string `json:"username"`
}

func SearchRiskAccounts(ctx context.Context, siteID, actorRole int, search string) ([]RiskTarget, error) {
	query := DB.WithContext(ctx).Model(&User{}).Select("id", "site_id", "username").Where("site_id = ?", siteID)
	if actorRole < common.RoleRootUser {
		query = query.Where("role < ?", actorRole)
	}
	if search != "" {
		id, _ := strconv.Atoi(search)
		query = query.Where("(id = ? OR username LIKE ?)", id, "%"+search+"%")
	}
	var targets []RiskTarget
	err := query.Order("id DESC").Limit(25).Find(&targets).Error
	return targets, err
}

func ListRiskConfigAudit(ctx context.Context, siteID, userID int) ([]RiskConfigAudit, error) {
	var audits []RiskConfigAudit
	err := DB.WithContext(ctx).Where("site_id = ? AND user_id = ?", siteID, userID).Order("id DESC").Limit(100).Find(&audits).Error
	return audits, err
}

// Cache clears are durable even if another gateway never receives a
// notification. An in-flight completion writes only to its original epoch.
// Never use a cached pass when the epoch cannot be read.
func RiskCacheEpoch(ctx context.Context, siteID int, policy string) (int64, error) {
	var epoch int64
	err := reviewDB().WithContext(ctx).Model(&RiskConfigAudit{}).
		Select("COALESCE(MAX(id), 0)").
		Where("site_id = ? AND action = ? AND reason IN ?", siteID, "clear_cache", []string{"", policy}).
		Scan(&epoch).Error
	return epoch, err
}
