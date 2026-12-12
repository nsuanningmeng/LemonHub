package model

import (
	"fmt"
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
func checkGroupRenameOrders(tx *gorm.DB, oldName, newName string, planIDs []int) error {
	renamedPlans := make(map[int]bool, len(planIDs))
	for _, id := range planIDs {
		renamedPlans[id] = true
	}
	var orders []SubscriptionOrder
	return tx.Select("id", "plan_id", "money", "plan_snapshot").
		Where("status = ? AND plan_snapshot <> ''", common.TopUpStatusPending).
		FindInBatches(&orders, 500, func(_ *gorm.DB, _ int) error {
			for _, order := range orders {
				if strings.TrimSpace(order.PlanSnapshot) == "" {
					continue
				}
				// A plan can change after checkout. Check the contract itself even
				// when the current plan no longer references either group.
				var snapshot subscriptionOrderPlanSnapshot
				err := common.UnmarshalJsonStr(order.PlanSnapshot, &snapshot)
				upgrade := strings.TrimSpace(snapshot.UpgradeGroup)
				downgrade := strings.TrimSpace(snapshot.DowngradeGroup)
				referenced := upgrade == oldName || upgrade == newName || downgrade == oldName || downgrade == newName
				if !referenced && !renamedPlans[order.PlanId] {
					continue
				}
				// A corrupt contract cannot be fulfilled. Only block a related
				// rename, and identify it to operators without logging its payload.
				if err == nil {
					_, err = subscriptionPlanFromOrderSnapshot(&order)
				}
				if err != nil {
					common.SysError(fmt.Sprintf("group rename blocked by invalid plan snapshot on pending subscription order %d", order.Id))
					return ErrSubscriptionOrderPlanSnapshot
				}
				if referenced {
					return ErrGroupPendingOrder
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
	err := lockForUpdate(tx).Select("id", "user_id", "upgrade_group", "downgrade_group", "prev_user_group").
		Where("upgrade_group IN ? OR downgrade_group IN ? OR prev_user_group IN ?", names, names, names).
		FindInBatches(&subscriptions, 500, func(batch *gorm.DB, _ int) error {
			updates := make(map[string][]int)
			var ownerIDs []int
			for _, sub := range subscriptions {
				affected := false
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
						affected = true
					}
				}
				if affected && sub.UserId > 0 {
					ownerIDs = append(ownerIDs, sub.UserId)
				}
			}
			// A renewal may have an empty baseline and recover it from an
			// older row. Serialize that lookup even if the expiring row itself
			// did not mention either group.
			if len(ownerIDs) > 0 {
				var owners []User
				if err := lockForUpdate(batch).Select("id").Order("id").Find(&owners, ownerIDs).Error; err != nil {
					return err
				}
			}
			for column, ids := range updates {
				if err := batch.Model(&UserSubscription{}).Where("id IN ?", ids).UpdateColumn(column, newName).Error; err != nil {
					return err
				}
			}
			return nil
		}).Error
	if err != nil {
		return err
	}
	// A renewal can inherit the original baseline and insert a row while we
	// wait for its owner lock. It will not be part of the batch already read.
	err = tx.Select("id", "prev_user_group").Where("prev_user_group = ?", oldName).
		FindInBatches(&subscriptions, 500, func(_ *gorm.DB, _ int) error {
			for _, sub := range subscriptions {
				if sub.PrevUserGroup == oldName {
					return ErrGroupInUse
				}
			}
			return nil
		}).Error
	if err != nil {
		return err
	}
	// A cancellation, deletion or expiry could have restored the old group
	// between the user scan and these locks. Roll back so the retry also
	// refreshes the affected user's cache. Compare exactly under MySQL too.
	var users []User
	return tx.Select("id", commonGroupCol).Where(commonGroupCol+" = ?", oldName).
		FindInBatches(&users, groupIdentityBatchSize, func(_ *gorm.DB, _ int) error {
			for _, user := range users {
				if user.Group == oldName {
					return ErrGroupInUse
				}
			}
			return nil
		}).Error
}
