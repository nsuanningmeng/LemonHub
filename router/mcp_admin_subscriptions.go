package router

import (
	"encoding/json"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
)

const subscriptionAdminPath = "/api/subscription/admin"

var subscriptionPlanFields = []string{
	"id", "title", "subtitle", "price_amount", "currency", "duration_unit", "duration_value", "custom_seconds", "enabled", "sort_order",
	"allow_balance_pay", "allow_wallet_overflow", "stripe_price_id", "creem_product_id", "waffo_pancake_product_id", "max_purchase_per_user",
	"upgrade_group", "downgrade_group", "total_amount", "quota_reset_period", "quota_reset_custom_seconds",
}

// The dashboard PUT replaces the plan, including product mappings and group
// assignments. Require all replacement fields so a partial edit cannot clear them.
func subscriptionPlanBody(replace bool) adminRule {
	const centurySeconds = 100 * 366 * 24 * 60 * 60
	fields := map[string]adminRule{
		"title": adminText(128, true), "subtitle": adminText(255, false), "price_amount": adminNumber(0, 9999), "currency": adminEnum("USD"),
		"duration_unit": adminEnum("year", "month", "day", "hour", "custom"), "duration_value": adminInt(0, 878400), "custom_seconds": adminInt(0, centurySeconds),
		"enabled": adminBool, "sort_order": adminInt(-2147483648, 2147483647), "allow_balance_pay": adminBool, "allow_wallet_overflow": adminBool,
		"stripe_price_id": adminText(128, false), "creem_product_id": adminText(128, false), "waffo_pancake_product_id": adminText(128, false),
		"max_purchase_per_user": adminInt(0, 2147483647), "total_amount": adminInt(0, common.MaxWalletQuota),
		"upgrade_group": adminText(64, false), "downgrade_group": adminText(64, false),
		"quota_reset_period": adminEnum("never", "daily", "weekly", "monthly", "custom"), "quota_reset_custom_seconds": adminInt(0, centurySeconds),
	}
	required := []string{"title", "price_amount", "total_amount", "enabled", "duration_unit", "duration_value"}
	if replace {
		required = subscriptionPlanFields[1:]
	}
	shape := adminObject(required, fields)
	plan := func(raw json.RawMessage) bool {
		var p model.SubscriptionPlan
		if !shape(raw) || common.Unmarshal(raw, &p) != nil {
			return false
		}
		if p.QuotaResetPeriod == model.SubscriptionResetCustom && p.QuotaResetCustomSeconds == 0 {
			return false
		}
		switch p.DurationUnit {
		case model.SubscriptionDurationCustom:
			return p.CustomSeconds > 0
		case model.SubscriptionDurationYear:
			return p.DurationValue > 0 && p.DurationValue <= 100
		case model.SubscriptionDurationMonth:
			return p.DurationValue > 0 && p.DurationValue <= 1200
		case model.SubscriptionDurationDay:
			return p.DurationValue > 0 && p.DurationValue <= 36600
		default:
			return p.DurationValue > 0
		}
	}
	return adminObject([]string{"plan"}, map[string]adminRule{"plan": plan})
}

func subscriptionRequestKey(raw json.RawMessage) bool {
	var key string
	return common.Unmarshal(raw, &key) == nil && model.ValidMCPSubscriptionRequestKey(key)
}

var mcpSubscriptionCatalog = []mcpAdminRoute{
	{
		Name:        "subscription_payment_status",
		Description: "Read payment compliance status and terms version. No parameters.",
		Method:      http.MethodGet,
		Path:        subscriptionAdminPath + "/payment-compliance",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetSubscriptionPaymentCompliance,
		Project:     adminRecord("confirmed", "terms_version"),
	},
	{
		Name:        "subscription_plan_list",
		Description: "List plans including inactive plans and the fields needed for a full plan edit. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        subscriptionAdminPath + "/plans",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.AdminListSubscriptionPlans,
		Validate:    pagedRead(nil),
		Project:     adminProjectedList("plan", adminRecordWithRevision[model.SubscriptionPlan](subscriptionPlanFields...)),
	},
	{
		Name:        "subscription_plan_create",
		Description: "Create a plan. Body contains plan with title, price_amount (USD), total_amount (wallet units, zero is unlimited), enabled, duration_unit (year/month/day/hour/custom), duration_value and custom_seconds for custom duration. Additional fields appear in plan list.",
		Method:      http.MethodPost,
		Path:        subscriptionAdminPath + "/plans",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.AdminCreateSubscriptionPlan,
		Validate:    adminBody(subscriptionPlanBody(false)),
		Project:     adminRecord(subscriptionPlanFields...),
	},
	{
		Name:             "subscription_plan_replace",
		RequiresRevision: true,
		Description:      "Replace a plan by path id. Read plan list first. Pass its revision in base_revision. Body contains plan with all listed fields except id and revision.",
		Method:           http.MethodPut,
		Path:             subscriptionAdminPath + "/plans/:id",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.AdminUpdateSubscriptionPlan,
		Validate:         adminBody(subscriptionPlanBody(true)),
	},
	{
		Name:             "subscription_plan_set_status",
		RequiresRevision: true,
		Description:      "Enable or disable a plan by path id using base_revision from the plan list. Body requires a boolean enabled.",
		Method:           http.MethodPatch,
		Path:             subscriptionAdminPath + "/plans/:id",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.AdminUpdateSubscriptionPlanStatus,
		Validate:         adminBody(adminObject([]string{"enabled"}, map[string]adminRule{"enabled": adminBool})),
	},
	{
		Name:        "user_subscription_list",
		Description: "List subscriptions for user id (path parameter id), including status, quota units and expiry. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        subscriptionAdminPath + "/users/:id/subscriptions",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.AdminListUserSubscriptions,
		Validate:    pagedRead(nil),
		Project:     adminProjectedList("subscription", adminRecordWithRevision[model.UserSubscription]("id", "user_id", "plan_id", "amount_total", "amount_used", "start_time", "end_time", "status", "source", "last_reset_time", "next_reset_time", "allow_wallet_overflow")),
	},
	{
		Name:        "user_subscription_assign",
		Description: "Assign one plan to the user in path id, without charging. Body requires plan_id and request_key. Generate a lowercase UUID for each new assignment and reuse it on every retry.",
		Method:      http.MethodPost,
		Path:        subscriptionAdminPath + "/users/:id/subscriptions",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.AdminCreateUserSubscription,
		Validate:    adminBody(adminObject([]string{"plan_id", "request_key"}, map[string]adminRule{"plan_id": adminInt(1, 2147483647), "request_key": subscriptionRequestKey})),
	},
	{
		Name:        "user_subscription_reset",
		Description: "Reset one user's subscriptions for one plan. Path id is the user. Body requires plan_id, boolean advance_reset_time, and request_key. Generate a lowercase UUID for each new reset and reuse it on every retry. Pending billing must settle first.",
		Method:      http.MethodPost,
		Path:        subscriptionAdminPath + "/users/:id/subscriptions/reset",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.AdminResetUserSubscriptionsByPlan,
		Validate:    adminBody(adminObject([]string{"plan_id", "advance_reset_time", "request_key"}, map[string]adminRule{"plan_id": adminInt(1, 2147483647), "advance_reset_time": adminBool, "request_key": subscriptionRequestKey})),
		Project:     adminRecord("plan_id", "matched_count", "reset_count", "user_count", "advance_reset_time"),
	},
	{
		Name:             "user_subscription_cancel",
		RequiresRevision: true,
		Description:      "Cancel one assigned subscription immediately. Path id is the subscription id. Pass its revision from user_subscription_list in base_revision.",
		Method:           http.MethodPost,
		Path:             subscriptionAdminPath + "/user_subscriptions/:id/invalidate",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.AdminInvalidateUserSubscription,
	},
}
