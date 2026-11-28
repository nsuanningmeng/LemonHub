package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MCPSubscriptionAssign = "assign"
	MCPSubscriptionReset  = "reset"
)

var ErrMCPSubscriptionRequestConflict = errors.New("subscription request key already used with different parameters")

func ValidMCPSubscriptionRequestKey(key string) bool {
	id, err := uuid.Parse(key)
	return len(key) == 36 && err == nil && id != uuid.Nil && id.String() == key
}

// Successful grants and resets are permanent business events. Keep their request
// keys across credential rotation so a delayed retry cannot repeat the event.
type MCPSubscriptionReceipt struct {
	OwnerID          int    `gorm:"primaryKey;autoIncrement:false"`
	RequestKey       string `gorm:"primaryKey;type:char(36)"`
	Operation        string `gorm:"type:varchar(8);not null"`
	UserID           int    `gorm:"not null"`
	PlanID           int    `gorm:"not null"`
	AdvanceResetTime bool   `gorm:"not null"`
	SubscriptionID   int    `gorm:"not null"`
	ResetCount       int    `gorm:"not null"`
	PlanTitle        string `gorm:"type:varchar(128);not null"`
	RefreshGroup     bool   `gorm:"not null"`
	CreatedAt        int64  `gorm:"autoCreateTime"`
}

func (r *MCPSubscriptionReceipt) ResetResult() *SubscriptionResetResult {
	return &SubscriptionResetResult{
		PlanId: r.PlanID, PlanTitle: r.PlanTitle, MatchedCount: r.ResetCount, ResetCount: r.ResetCount,
		UserCount: 1, AffectedUserIds: []int{r.UserID}, AdvanceResetTime: r.AdvanceResetTime,
	}
}

func ApplyMCPSubscription(ctx context.Context, principal MCPCredential, operation, key string, userID, planID int, advance bool) (*MCPSubscriptionReceipt, bool, error) {
	if !ValidMCPSubscriptionRequestKey(key) || userID <= 0 || planID <= 0 ||
		(operation != MCPSubscriptionReset && operation != MCPSubscriptionAssign) || (operation == MCPSubscriptionAssign && advance) {
		return nil, false, errors.New("invalid subscription request")
	}
	if principal.OwnerID <= 0 || principal.ID <= 0 {
		return nil, false, ErrMCPCredentialInvalid
	}
	var receipt MCPSubscriptionReceipt
	var replay bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// An insert takes SQLite's writer lock before any snapshot read. On the
		// other backends the unique index serializes concurrent uses of this key.
		incoming := MCPSubscriptionReceipt{OwnerID: principal.OwnerID, RequestKey: key, Operation: operation, UserID: userID, PlanID: planID, AdvanceResetTime: advance}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&incoming).Error; err != nil {
			return err
		}
		if _, err := mcpOwner(lockForUpdate(tx), principal.OwnerID, principal.OwnerRole, principal.OwnerAuthVersion); err != nil {
			return err
		}
		var credential MCPCredential
		check := lockForUpdate(tx).Select("scopes", "survey_campaign_id", "expires_at").Where("id = ? AND owner_id = ? AND owner_role = ? AND owner_auth_version = ?",
			principal.ID, principal.OwnerID, principal.OwnerRole, principal.OwnerAuthVersion).Limit(1).Find(&credential)
		if check.Error != nil {
			return check.Error
		}
		if check.RowsAffected != 1 || !credential.IsDashboardAPI() || credential.ExpiresAt <= common.GetTimestamp() {
			return ErrMCPCredentialInvalid
		}
		if err := lockForUpdate(tx).Where("owner_id = ? AND request_key = ?", principal.OwnerID, key).Take(&receipt).Error; err != nil {
			return err
		}
		if receipt.Operation != operation || receipt.UserID != userID || receipt.PlanID != planID || receipt.AdvanceResetTime != advance {
			return ErrMCPSubscriptionRequestConflict
		}
		if receipt.SubscriptionID > 0 || receipt.ResetCount > 0 {
			replay = true
			return nil
		}
		// Read the committed plan under lock. A node's plan cache may predate
		// price, group, quota or reset-period changes by another administrator.
		plan, err := readMCPSubscriptionPlan(lockForUpdate(tx), planID)
		if err != nil {
			return err
		}
		receipt.PlanTitle = plan.Title
		if operation == MCPSubscriptionAssign {
			sub, err := adminBindSubscriptionTx(tx, userID, plan)
			if err != nil {
				return err
			}
			receipt.SubscriptionID, receipt.RefreshGroup = sub.Id, sub.UpgradeGroup != ""
		} else {
			result, err := adminResetUserSubscriptionsByPlanTx(tx, userID, plan, GetDBTimestampTx(tx), advance, 100)
			if err != nil {
				return err
			}
			receipt.ResetCount = result.ResetCount
		}
		if credential.ExpiresAt <= common.GetTimestamp() {
			return ErrMCPCredentialInvalid
		}
		return tx.Model(&receipt).Select("subscription_id", "refresh_group", "plan_title", "reset_count").Updates(&receipt).Error
	})
	if err != nil {
		return nil, false, err
	}
	// Refreshes use the authoritative current group, including when recovering
	// from a lost response or restart between commit and the first refresh.
	if receipt.RefreshGroup {
		refreshSubscriptionUserGroupCache(userID, "MCP subscription creation")
	}
	return &receipt, replay, nil
}
