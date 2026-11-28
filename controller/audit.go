package controller

import (
	"fmt"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// auditContentTemplates 将稳定的操作标识 action 映射为英文兜底模板，渲染后写入
// Log.Content（供导出等非本地化消费者使用）。占位符为 ${name}，由该
// action 的 params 填充。本地化展示文案在前端 i18n 模板中维护，本表是语言中立的
// 英文基线——调用方因此无需在每个埋点处手写句子（避免与 params 重复书写同一份值）。
var auditContentTemplates = map[string]string{
	"user.create":              "Created user ${username} (role ${role})",
	"user.update":              "Updated user ${username} (ID: ${id})",
	"user.delete":              "Deleted user ${username} (ID: ${id})",
	"user.manage":              "Performed ${action} on user ${username} (ID: ${id})",
	"user.quota_add":           "Increased user quota by ${quota}",
	"user.quota_subtract":      "Decreased user quota by ${quota}",
	"user.quota_override":      "Overrode user quota from ${from} to ${to}",
	"user.binding_clear":       "Cleared ${bindingType} binding for user ${username}",
	"user.2fa_disable":         "Force-disabled two-factor authentication for the user",
	"user.passkey_register":    "Registered a passkey",
	"user.passkey_delete":      "Deleted a passkey",
	"user.reset_passkey":       "Reset the user passkey",
	"user.request_body_record": "${state} request body recording for user ${username} (ID: ${id})",
	"log.request_body_view":    "Viewed the recorded request body for request ${request_id}",
	"log.request_body_clear":   "Cleared all recorded request bodies (${deleted} removed)",
	"option.update":            "Updated system setting ${key}",

	"channel.create":             "Created channel ${name} (type ${type}, count ${count})",
	"channel.update":             "Updated channel ${name} (ID: ${id})",
	"channel.delete":             "Deleted channel ${name} (ID: ${id})",
	"channel.delete_batch":       "Batch deleted ${count} channels",
	"channel.delete_disabled":    "Deleted all disabled channels (${count})",
	"channel.key_view":           "Viewed channel key ${name} (ID: ${id})",
	"channel.tag_disable":        "Disabled channels with tag ${tag}",
	"channel.tag_enable":         "Enabled channels with tag ${tag}",
	"channel.tag_edit":           "Edited channels with tag ${tag}",
	"channel.tag_batch_set":      "Batch set tag for ${count} channels",
	"channel.copy":               "Copied channel (source ID: ${sourceId}) to ${name} (new ID: ${id})",
	"channel.multi_key_manage":   "Multi-key management ${action} on channel (ID: ${id})",
	"channel.upstream_apply":     "Applied upstream model changes to channel (ID: ${id})",
	"channel.upstream_apply_all": "Applied upstream model changes to ${count} channels",

	"redemption.create": "Created ${count} redemption codes named ${name} (${quota} each)",

	"site.create":          "Created sub-site ${name} (ID: ${id})",
	"site.update":          "Updated sub-site ${name} (ID: ${id})",
	"site.delete":          "Deleted sub-site (ID: ${id})",
	"site.wallet_recharge": "Recharged sub-site ${id} wallet by ${amount} (厘)",
	"site.wallet_adjust":   "Adjusted sub-site ${id} wallet by ${amount} (厘)",

	"redemption.void": "Voided redemption (ID: ${id}) and refunded its cost",

	"site_admin.branding_update":   "Sub-site admin updated branding for site ${id} (name ${name})",
	"site_admin.redemption_create": "Sub-site admin created ${count} redemption codes named ${name} (${quota} each)",
	"site_admin.redemption_void":   "Sub-site admin voided redemption (ID: ${id})",
	"site_admin.warn_threshold":    "Sub-site admin set wallet warn threshold to ${threshold} (厘) for site ${id}",
	"site_admin.pay_config":        "Sub-site admin updated payment (收款) config for site ${id}",

	"topup.retry_settlement": "Retried settlement of top-up ${trade_no} (result ${status})",

	"subscription.plan_reset":      "Reset active subscriptions for plan ${plan_id}",
	"subscription.user_plan_reset": "Reset active plan ${plan_id} subscriptions for user ${target_user_id}",
}

// auditContentEN 按 action 模板渲染英文兜底文本；未登记的 action 退回 action 本身。
func auditContentEN(action string, params map[string]interface{}) string {
	tmpl, ok := auditContentTemplates[action]
	if !ok {
		return action
	}
	return os.Expand(tmpl, func(key string) string {
		if v, ok := params[key]; ok {
			return fmt.Sprintf("%v", v)
		}
		return ""
	})
}

// auditOperatorInfo 从上下文构建操作者身份信息（管理员 id/用户名/角色）。
func auditOperatorInfo(c *gin.Context) map[string]interface{} {
	info := map[string]interface{}{
		"admin_id":       c.GetInt("id"),
		"admin_username": c.GetString("username"),
		"admin_role":     c.GetInt("role"),
		"auth_method":    auditAuthMethod(c),
	}
	if id := common.GetContextKeyInt(c, constant.ContextKeyMCPAdminCredentialID); id > 0 {
		info["credential_id"] = id
	}
	return info
}

func auditAuthMethod(c *gin.Context) string {
	if common.GetContextKeyInt(c, constant.ContextKeyMCPAdminCredentialID) > 0 {
		return "mcp"
	}
	if c.GetBool("use_access_token") {
		return "access_token"
	}
	return "session"
}

// markAuditLogged 标记当前请求已在 handler 内手动记录审计日志，
// 使鉴权链路中的审计兜底（finishAdminAudit）跳过兜底记录，避免重复。
func markAuditLogged(c *gin.Context) {
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
}

// recordManageAudit 记录一条由操作者本人归属的管理/高危审计日志（资源类操作：
// 渠道 / 系统设置 / 兑换码等）。content 由 action+params 自动渲染。
func recordManageAudit(c *gin.Context, action string, params map[string]interface{}) {
	recordManageAuditFor(c, c.GetInt("id"), action, params)
}

// recordManageAuditFor 记录一条管理审计日志，日志归属于操作者；targetUserId
// 只表示被操作用户，用于在结构化参数中保留目标上下文。
func recordManageAuditFor(c *gin.Context, targetUserId int, action string, params map[string]interface{}) {
	if params == nil {
		params = map[string]interface{}{}
	}
	operatorUserId := c.GetInt("id")
	if _, ok := params["target_user_id"]; !ok && targetUserId > 0 && targetUserId != operatorUserId {
		params["target_user_id"] = targetUserId
	}
	content := auditContentEN(action, params)
	if middleware.UsesMCPAudit(c) {
		model.RecordMCPOperationAuditLog(c.Request.Context(), operatorUserId, c.GetString("username"), content, c.ClientIP(), action, params, auditOperatorInfo(c), nil)
	} else {
		model.RecordOperationAuditLog(operatorUserId, content, c.ClientIP(), action, params, auditOperatorInfo(c), nil)
	}
	markAuditLogged(c)
}

// recordUserSecurityAudit 记录普通用户自己的安全敏感操作（如 passkey 绑定/解绑）。
// 这类日志没有管理员操作者，不写 admin_info；同时不依赖 AdminAuth/RootAuth 的兜底。
func recordUserSecurityAudit(c *gin.Context, userId int, action string, params map[string]interface{}) {
	model.RecordOperationAuditLog(userId, auditContentEN(action, params), c.ClientIP(), action, params, nil, nil)
}
