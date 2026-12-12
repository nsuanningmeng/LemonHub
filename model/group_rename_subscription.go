package model

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Lock plans before users, matching checkout and payment fulfillment. Updating
// only the group pointers preserves UpdatedAt, which legacy pending orders use
// to reject changes to their price or terms.
func renameGroupPlans(tx *gorm.DB, oldName, newName string) ([]int, error) {
	names := []string{oldName, newName}
	var plans []SubscriptionPlan
	if err := lockForUpdate(tx).Select("id", "upgrade_group", "downgrade_group").
		Where("upgrade_group IN ? OR downgrade_group IN ?", names, names).
		Order("id").Find(&plans).Error; err != nil {
		return nil, err
	}
	var changed []int
	for _, plan := range plans {
		// MySQL may return case- or accent-insensitive matches.
		if plan.UpgradeGroup == newName || plan.DowngradeGroup == newName {
			return nil, ErrGroupNameConflict
		}
		updates := make(map[string]any)
		if plan.UpgradeGroup == oldName {
			updates["upgrade_group"] = newName
		}
		if plan.DowngradeGroup == oldName {
			updates["downgrade_group"] = newName
		}
		if len(updates) == 0 {
			continue
		}
		if err := tx.Model(&plan).UpdateColumns(updates).Error; err != nil {
			return nil, err
		}
		changed = append(changed, plan.Id)
	}
	return changed, nil
}

// Check immutable payment contracts after locking the plans and before reading
// users. A payment in progress is either still pending here or the user scan
// will see the committed grant. Locking orders first would invert settlement's
// user-before-order lock order. Legacy orders read the renamed plan directly.
func checkGroupRenameOrders(tx *gorm.DB, oldName, newName string) error {
	var orders []SubscriptionOrder
	return tx.Select("id", "plan_snapshot").
		Where("status = ? AND plan_snapshot <> ''", common.TopUpStatusPending).
		FindInBatches(&orders, 500, func(_ *gorm.DB, _ int) error {
			for _, order := range orders {
				if strings.TrimSpace(order.PlanSnapshot) == "" {
					continue
				}
				var snapshot subscriptionOrderPlanSnapshot
				if err := common.UnmarshalJsonStr(order.PlanSnapshot, &snapshot); err != nil {
					return ErrGroupPendingOrder
				}
				for _, group := range []string{snapshot.UpgradeGroup, snapshot.DowngradeGroup} {
					switch strings.TrimSpace(group) {
					case oldName, newName:
						return ErrGroupPendingOrder
					}
				}
			}
			return nil
		}).Error
}

func renameGroupSubscriptions(tx *gorm.DB, oldName, newName string) error {
	// Renewal and expiry recover the original group from earlier subscriptions,
	// including expired rows. Reusing an old destination could also merge two
	// unrelated expiry chains. Leave balances, dates and order snapshots intact.
	names := []string{oldName, newName}
	var subscriptions []UserSubscription
	return lockForUpdate(tx).Select("id", "upgrade_group", "downgrade_group", "prev_user_group").
		Where("upgrade_group IN ? OR downgrade_group IN ? OR prev_user_group IN ?", names, names, names).
		FindInBatches(&subscriptions, 500, func(batch *gorm.DB, _ int) error {
			updates := make(map[string][]int)
			for _, sub := range subscriptions {
				for column, group := range map[string]string{
					"upgrade_group":   sub.UpgradeGroup,
					"downgrade_group": sub.DowngradeGroup,
					"prev_user_group": sub.PrevUserGroup,
				} {
					if group == newName {
						return ErrGroupNameConflict
					}
					if group == oldName {
						updates[column] = append(updates[column], sub.Id)
					}
				}
			}
			for column, ids := range updates {
				if err := batch.Model(&UserSubscription{}).Where("id IN ?", ids).UpdateColumn(column, newName).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
}
