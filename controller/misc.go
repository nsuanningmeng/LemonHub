package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/oauth"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/captcha"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/perf_metrics_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/semaphore"
)

func emailVerificationKey(email string, siteId int) string {
	return fmt.Sprintf("%d:%s", siteId, model.NormalizeEmail(email))
}

func passwordResetVerificationKey(email string, siteId int) string {
	// Older nodes must never redeem a bound code as an email-only reset.
	return "reset-v2:" + emailVerificationKey(email, siteId)
}

func passwordResetLink(baseURL, email, token string) string {
	query := url.Values{}
	query.Set("email", model.NormalizeEmail(email))
	query.Set("token", token)
	return strings.TrimRight(baseURL, "/") + "/user/reset?" + query.Encode()
}

func TestStatus(c *gin.Context) {
	err := model.PingDB()
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"success": false,
			"message": "数据库连接失败",
		})
		return
	}
	// 获取HTTP统计信息
	httpStats := middleware.GetStats()
	c.JSON(http.StatusOK, gin.H{
		"success":    true,
		"message":    "Server is running",
		"http_stats": httpStats,
	})
	return
}

func GetStatus(c *gin.Context) {

	cs := console_setting.GetConsoleSetting()
	perfSetting := perf_metrics_setting.GetSetting()
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()

	passkeySetting := system_setting.GetPasskeySettings()
	legalSetting := system_setting.GetLegalSettings()

	data := gin.H{
		"version":                     common.Version,
		"start_time":                  common.StartTime,
		"email_verification":          common.EmailVerificationEnabled,
		"github_oauth":                common.GitHubOAuthEnabled,
		"github_client_id":            common.GitHubClientId,
		"discord_oauth":               system_setting.GetDiscordSettings().Enabled,
		"discord_client_id":           system_setting.GetDiscordSettings().ClientId,
		"linuxdo_oauth":               common.LinuxDOOAuthEnabled,
		"linuxdo_client_id":           common.LinuxDOClientId,
		"linuxdo_minimum_trust_level": common.LinuxDOMinimumTrustLevel,
		"telegram_oauth":              common.TelegramOAuthEnabled,
		"telegram_bot_name":           common.TelegramBotName,
		"theme":                       "default",
		"system_name":                 common.SystemName,
		"logo":                        common.Logo,
		"footer_html":                 common.Footer,
		"seo_description":             common.SeoDescription,
		"seo_keywords":                common.SeoKeywords,

		// Model performance metrics display config (consumed by the dashboard /
		// model square success-rate indicators).
		"perf_success_rate_green_threshold":  perfSetting.SuccessRateGreenThreshold,
		"perf_success_rate_yellow_threshold": perfSetting.SuccessRateYellowThreshold,
		"perf_no_data_as_full":               perfSetting.NoDataAsFull,
		"wechat_qrcode":                      common.WeChatAccountQRCodeImageURL,
		"wechat_login":                       common.WeChatAuthEnabled,
		"server_address":                     system_setting.ServerAddress,
		"turnstile_check":                    common.TurnstileCheckEnabled,
		"turnstile_site_key":                 common.TurnstileSiteKey,
		"captcha_provider":                   captcha.Provider(),
		"geetest_captcha_id":                 common.GeetestCaptchaId,
		"tencent_captcha_app_id":             common.TencentCaptchaAppId,
		"docs_link":                          operation_setting.GetGeneralSetting().DocsLink,
		"quota_per_unit":                     common.QuotaPerUnit,
		// 兼容旧前端：保留 display_in_currency，同时提供新的 quota_display_type
		"display_in_currency":           operation_setting.IsCurrencyDisplay(),
		"quota_display_type":            operation_setting.GetQuotaDisplayType(),
		"custom_currency_symbol":        operation_setting.GetGeneralSetting().CustomCurrencySymbol,
		"custom_currency_exchange_rate": operation_setting.GetGeneralSetting().CustomCurrencyExchangeRate,
		"enable_batch_update":           common.BatchUpdateEnabled,
		"enable_drawing":                common.DrawingEnabled,
		"enable_task":                   common.TaskEnabled,
		"enable_data_export":            common.DataExportEnabled,
		"data_export_default_time":      common.DataExportDefaultTime,
		"default_collapse_sidebar":      common.DefaultCollapseSidebar,
		"mj_notify_enabled":             setting.MjNotifyEnabled,
		"chats":                         setting.Chats,
		"demo_site_enabled":             operation_setting.DemoSiteEnabled,
		"self_use_mode_enabled":         operation_setting.SelfUseModeEnabled,
		"register_enabled":              common.RegisterEnabled,
		"password_login_enabled":        common.PasswordLoginEnabled,
		"password_register_enabled":     common.PasswordRegisterEnabled,
		"default_use_auto_group":        setting.DefaultUseAutoGroup,

		"usd_exchange_rate": operation_setting.USDExchangeRate,
		"price":             operation_setting.Price,
		"stripe_unit_price": setting.StripeUnitPrice,

		// 面板启用开关
		"api_info_enabled":      cs.ApiInfoEnabled,
		"uptime_kuma_enabled":   cs.UptimeKumaEnabled,
		"announcements_enabled": cs.AnnouncementsEnabled,
		"faq_enabled":           cs.FAQEnabled,

		// 模块管理配置
		"HeaderNavModules":    common.OptionMap["HeaderNavModules"],
		"SidebarModulesAdmin": common.OptionMap["SidebarModulesAdmin"],

		"oidc_enabled":                system_setting.GetOIDCSettings().Enabled,
		"oidc_client_id":              system_setting.GetOIDCSettings().ClientId,
		"oidc_authorization_endpoint": system_setting.GetOIDCSettings().AuthorizationEndpoint,
		"oidc_display_name":           system_setting.GetOIDCSettings().GetEffectiveDisplayName(),
		"passkey_login":               passkeySetting.Enabled,
		"passkey_display_name":        passkeySetting.RPDisplayName,
		"passkey_rp_id":               passkeySetting.RPID,
		"passkey_origins":             passkeySetting.Origins,
		"passkey_allow_insecure":      passkeySetting.AllowInsecureOrigin,
		"passkey_user_verification":   passkeySetting.UserVerification,
		"passkey_attachment":          passkeySetting.AttachmentPreference,
		"setup":                       constant.Setup,
		"user_agreement_enabled":      legalSetting.UserAgreement != "",
		"privacy_policy_enabled":      legalSetting.PrivacyPolicy != "",
		"quota_remind_enabled":        common.QuotaRemindEnabled,
		"quota_remind_threshold":      common.QuotaRemindThreshold,
		"checkin_enabled":             operation_setting.GetCheckinSetting().Enabled,
	}

	// 根据启用状态注入可选内容
	if cs.ApiInfoEnabled {
		data["api_info"] = console_setting.GetApiInfo()
	}
	if cs.AnnouncementsEnabled {
		data["announcements"] = console_setting.GetAnnouncements()
	}
	if cs.FAQEnabled {
		data["faq"] = console_setting.GetFAQ()
	}

	// Add enabled custom OAuth providers
	customProviders := oauth.GetEnabledCustomProviders()
	if len(customProviders) > 0 {
		type CustomOAuthInfo struct {
			Id                    int    `json:"id"`
			Name                  string `json:"name"`
			Slug                  string `json:"slug"`
			Icon                  string `json:"icon"`
			ClientId              string `json:"client_id"`
			AuthorizationEndpoint string `json:"authorization_endpoint"`
			Scopes                string `json:"scopes"`
		}
		providersInfo := make([]CustomOAuthInfo, 0, len(customProviders))
		for _, p := range customProviders {
			config := p.GetConfig()
			providersInfo = append(providersInfo, CustomOAuthInfo{
				Id:                    config.Id,
				Name:                  config.Name,
				Slug:                  config.Slug,
				Icon:                  config.Icon,
				ClientId:              config.ClientId,
				AuthorizationEndpoint: config.AuthorizationEndpoint,
				Scopes:                config.Scopes,
			})
		}
		data["custom_oauth_providers"] = providersInfo
	}

	// White-label override: when the request resolves to a sub-site, return that
	// site's branding instead of the main site's. The main site (site_id=0) keeps
	// its original global branding untouched.
	if site := middleware.GetRequestSite(c); site != nil {
		data["system_name"] = site.Name
		data["logo"] = site.Logo
		data["footer_html"] = site.Footer
		data["home_badge"] = site.HomeBadge
		data["home_title_line1"] = site.HomeTitleLine1
		data["home_title_line2"] = site.HomeTitleLine2
		data["site_id"] = site.Id
		data["site_status"] = site.Status
		data["server_address"] = service.GetRequestBaseURL(c)
	} else {
		data["site_id"] = 0
		if service.IsRequestHostTrusted(c) {
			data["server_address"] = service.GetRequestBaseURL(c)
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    data,
	})
	return
}

func GetNotice(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	notice := common.OptionMap["Notice"]
	// White-label override: a sub-site shows its own notice (homepage announcement).
	if site := middleware.GetRequestSite(c); site != nil {
		notice = site.Notice
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    notice,
	})
	return
}

func GetAbout(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["About"],
	})
	return
}

func GetContact(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Contact"],
	})
	return
}

func GetUserAgreement(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    system_setting.GetLegalSettings().UserAgreement,
	})
	return
}

func GetPrivacyPolicy(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    system_setting.GetLegalSettings().PrivacyPolicy,
	})
	return
}

func GetMidjourney(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["Midjourney"],
	})
	return
}

func GetHomePageContent(c *gin.Context) {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    common.OptionMap["HomePageContent"],
	})
	return
}

const maxAccountEmails = 32

var accountEmailSlots = semaphore.NewWeighted(maxAccountEmails)

// WaitForAccountEmails drains accepted deliveries after HTTP shutdown and before SQL closes.
func WaitForAccountEmails(ctx context.Context) error {
	if err := accountEmailSlots.Acquire(ctx, maxAccountEmails); err != nil {
		return err
	}
	accountEmailSlots.Release(maxAccountEmails)
	return nil
}

// Both account lookup and provider latency must stay out of the response.
// Workers capture immutable request values only, never Gin contexts.
func dispatchAccountEmail(c *gin.Context, deliver func()) {
	if !accountEmailSlots.TryAcquire(1) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": common.TranslateMessage(c, i18n.MsgRetryLater)})
		return
	}
	go func() {
		defer accountEmailSlots.Release(1)
		defer func() {
			if recover() != nil {
				common.SysError("account email worker panicked")
			}
		}()
		deliver()
	}()
	c.JSON(http.StatusOK, gin.H{"success": true, "message": ""})
}

func registrationEmailEnabled() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.RegisterEnabled && common.PasswordRegisterEnabled && common.EmailVerificationEnabled
}

func SendEmailVerification(c *gin.Context) {
	// Account settings reuse this endpoint even when public registration is closed.
	binding := c.GetInt("id") > 0
	if !binding && !registrationEmailEnabled() {
		common.ApiErrorMsg(c, "注册邮箱验证未开启")
		return
	}
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的邮箱地址",
		})
		return
	}
	localPart := parts[0]
	domainPart := parts[1]
	common.OptionMapRWMutex.RLock()
	restrictDomain, restrictAlias, domains := common.EmailDomainRestrictionEnabled, common.EmailAliasRestrictionEnabled, common.EmailDomainWhitelist
	common.OptionMapRWMutex.RUnlock()
	if restrictDomain {
		allowed := false
		for _, domain := range domains {
			if strings.EqualFold(domainPart, domain) {
				allowed = true
				break
			}
		}
		if !allowed {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "The administrator has enabled the email domain name whitelist, and your email address is not allowed due to special symbols or it's not in the whitelist.",
			})
			return
		}
	}
	if restrictAlias {
		containsSpecialSymbols := strings.Contains(localPart, "+") || strings.Contains(localPart, ".")
		if containsSpecialSymbols {
			c.JSON(http.StatusOK, gin.H{
				"success": false,
				"message": "管理员已启用邮箱地址别名限制，您的邮箱地址由于包含特殊符号而被拒绝。",
			})
			return
		}
	}

	siteID := middleware.GetRequestSiteId(c)
	dispatchAccountEmail(c, func() {
		deliverVerificationEmail(email, siteID, binding)
	})
}

func deliverVerificationEmail(email string, siteID int, binding bool) {
	taken, err := model.EmailAlreadyTaken(email, siteID)
	if err != nil {
		common.SysError("registration email lookup failed")
		return
	}
	if taken || model.IsEmailHardBounced(email) || (!binding && !registrationEmailEnabled()) {
		return
	}
	code := common.GenerateVerificationCode(6)
	verificationKey := emailVerificationKey(email, siteID)
	if err := common.RegisterVerificationCodeWithKey(verificationKey, code, common.EmailVerificationPurpose); err != nil {
		common.SysError("failed to store email verification code")
		return
	}
	systemName := common.EmailSystemName()
	subject := fmt.Sprintf("%s邮箱验证邮件", systemName)
	content := fmt.Sprintf("<p>您好，你正在进行%s邮箱验证。</p>"+
		"<p>您的验证码为: <strong>%s</strong></p>"+
		"<p>验证码 %d 分钟内有效，如果不是本人操作，请忽略。</p>", systemName, code, common.VerificationValidMinutes)
	err = common.SendEmail(subject, email, content)
	if err != nil {
		// Compare-and-consume only this send's code, preserving a concurrent resend.
		if _, cleanupErr := common.VerifyCodeWithKey(verificationKey, code, common.EmailVerificationPurpose); cleanupErr != nil {
			common.SysError("failed to revoke undelivered email verification code")
		}
		service.RecordEmailSendFailure(email, err)
		common.SysError("failed to send email verification code")
	}
}

func SendPasswordResetEmail(c *gin.Context) {
	if !passwordLoginEnabled() {
		common.ApiErrorI18n(c, i18n.MsgUserPasswordLoginDisabled)
		return
	}
	email := model.NormalizeEmail(c.Query("email"))
	if err := common.Validate.Var(email, "required,email"); err != nil {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	// Skip hard-bounced (known-invalid) addresses silently: the response must not
	// reveal whether the account exists, and mailing a dead address only damages
	// SMTP sender reputation.
	siteId := middleware.GetRequestSiteId(c)
	baseURL := service.GetRequestBaseURL(c)
	dispatchAccountEmail(c, func() {
		deliverPasswordResetEmail(email, siteId, baseURL)
	})
}

func deliverPasswordResetEmail(email string, siteId int, baseURL string) {
	if !passwordLoginEnabled() {
		return
	}
	user := model.User{Email: email}
	if err := user.FillUserByEmail(siteId); err == nil && !model.IsEmailHardBounced(email) {
		email = model.NormalizeEmail(user.Email)
		code := user.PasswordResetToken(common.GenerateVerificationCode(0))
		verificationKey := passwordResetVerificationKey(email, siteId)
		if err := common.RegisterVerificationCodeWithKey(verificationKey, code, common.PasswordResetPurpose); err != nil {
			// Preserve the existing account-enumeration protection while refusing to
			// send a reset link whose storage has not been confirmed.
			common.SysError("failed to store password reset verification code")
			return
		}
		link := passwordResetLink(baseURL, email, code)
		systemName := common.EmailSystemName()
		subject := fmt.Sprintf("%s密码重置", systemName)
		content := fmt.Sprintf("<p>您好，你正在进行%s密码重置。</p>"+
			"<p>点击 <a href='%s'>此处</a> 进行密码重置。</p>"+
			"<p>如果链接无法点击，请尝试点击下面的链接或将其复制到浏览器中打开：<br> %s </p>"+
			"<p>重置链接 %d 分钟内有效，如果不是本人操作，请忽略。</p>", systemName, link, link, common.VerificationValidMinutes)
		// Honor the stored spelling of legacy case-sensitive local parts.
		err := common.SendEmail(subject, strings.TrimSpace(user.Email), content)
		if err != nil {
			if _, cleanupErr := common.VerifyCodeWithKey(verificationKey, code, common.PasswordResetPurpose); cleanupErr != nil {
				common.SysError("failed to revoke undelivered password reset verification code")
			}
			service.RecordEmailSendFailure(email, err)
			common.SysError("failed to send password reset email")
		}
	} else if err != nil && !errors.Is(err, model.ErrEmailNotFound) {
		common.SysError("unable to resolve a unique password reset recipient")
	}
}

type PasswordResetRequest struct {
	Email string `json:"email"`
	Token string `json:"token"`
}

func ResetPassword(c *gin.Context) {
	if !passwordLoginEnabled() {
		common.ApiErrorI18n(c, i18n.MsgUserPasswordLoginDisabled)
		return
	}
	var req PasswordResetRequest
	err := common.DecodeJsonBody(c.Request.Body, &req)
	req.Email = model.NormalizeEmail(req.Email)
	if err != nil || req.Email == "" || req.Token == "" {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "无效的参数",
		})
		return
	}
	siteId := middleware.GetRequestSiteId(c)
	verificationKey := passwordResetVerificationKey(req.Email, siteId)
	verified, err := common.VerifyCodeWithKey(verificationKey, req.Token, common.PasswordResetPurpose)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var password string
	if verified {
		password = common.GenerateVerificationCode(12)
		err = model.ResetUserPasswordWithVerifiedToken(req.Email, password, siteId, req.Token)
	}
	if !verified || errors.Is(err, model.ErrEmailNotFound) || errors.Is(err, model.ErrEmailAmbiguous) {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "重置链接非法或已过期",
		})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    password,
	})
	return
}
