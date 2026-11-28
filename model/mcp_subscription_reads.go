package model

import (
	"strings"

	"gorm.io/gorm"
)

// A valid declared subscription field fits in 255 Unicode characters. SQLite
// does not enforce VARCHAR lengths. Bound each text value before driver transfer.
func mcpSubscriptionColumns(db *gorm.DB, numeric, text string) *gorm.DB {
	fields := []string{numeric}
	for _, name := range strings.Fields(text) {
		fields = append(fields, boundedCatalogText(name, 1024))
	}
	return db.Select(strings.Join(fields, ", "))
}

func mcpSubscriptionPlanColumns(db *gorm.DB) *gorm.DB {
	return mcpSubscriptionColumns(db,
		"id, price_amount, duration_value, custom_seconds, enabled, sort_order, allow_balance_pay, allow_wallet_overflow, max_purchase_per_user, total_amount, quota_reset_custom_seconds, created_at, updated_at",
		"title subtitle currency duration_unit stripe_price_id creem_product_id waffo_pancake_product_id upgrade_group downgrade_group quota_reset_period")
}

func mcpUserSubscriptionColumns(db *gorm.DB) *gorm.DB {
	return mcpSubscriptionColumns(db,
		"id, user_id, plan_id, amount_total, amount_used, start_time, end_time, last_reset_time, next_reset_time, allow_wallet_overflow, created_at, updated_at",
		"status source upgrade_group prev_user_group downgrade_group")
}

func readMCPSubscriptionPlan(query *gorm.DB, id int) (*SubscriptionPlan, error) {
	var plan SubscriptionPlan
	if err := mcpSubscriptionPlanColumns(query).First(&plan, id).Error; err != nil {
		return nil, err
	}
	if err := ValidateMCPAdminCatalogRow(&plan); err != nil {
		return nil, err
	}
	plan.NormalizeDefaults()
	return &plan, nil
}

func ListAdminSubscriptionPlans(db *gorm.DB, mcp bool) ([]*SubscriptionPlan, error) {
	query := db.Order("sort_order desc, id desc")
	if mcp {
		return readMCPAdminRows[SubscriptionPlan](mcpSubscriptionPlanColumns(query))
	}
	var plans []*SubscriptionPlan
	err := query.Find(&plans).Error
	return plans, err
}
