package common

import (
	"crypto/tls"
	//"os"
	//"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
)

var StartTime = time.Now().Unix() // unit: second
var Version = "v0.0.0"            // this hard coding will be replaced automatically when building, no need to manually change
const DefaultSystemName = "New API"
const MCPMaxRequestBodyBytes = 64 << 10

var SystemName = DefaultSystemName
var Footer = ""
var Logo = ""
var SeoDescription = "" // <meta name="description"> for SEO, editable in system settings
var SeoKeywords = ""    // <meta name="keywords"> for SEO, editable in system settings
var TopUpLink = ""

// var ChatLink = ""
// var ChatLink2 = ""
var QuotaPerUnit = 500 * 1000.0 // $0.002 / 1K tokens
// 保留旧变量以兼容历史逻辑，实际展示由 general_setting.quota_display_type 控制
var DisplayInCurrencyEnabled = true
var DisplayTokenStatEnabled = true
var DrawingEnabled = true
var TaskEnabled = true
var DataExportEnabled = true
var DataExportInterval = 5         // unit: minute
var DataExportDefaultTime = "hour" // unit: minute
var DefaultCollapseSidebar = false // default value of collapse sidebar

// Any options with "Secret", "Token" in its key won't be return by GetOptions

var SessionSecret = uuid.New().String()
var CryptoSecret = uuid.New().String()
var SessionCookieSecure = false
var SessionCookieTrustedURLs []string

const (
	DefaultUserSessionActiveLimit           = 50
	DefaultUserSessionIssuanceLimit         = 100
	DefaultUserSessionIssuanceWindowSeconds = 24 * 60 * 60
	DefaultUserSessionRevokedRetentionDays  = 7
	DefaultUserSessionHourlyAlertThreshold  = 5000
)

var (
	UserSessionActiveLimit           = DefaultUserSessionActiveLimit
	UserSessionIssuanceLimit         = DefaultUserSessionIssuanceLimit
	UserSessionIssuanceWindowSeconds = int64(DefaultUserSessionIssuanceWindowSeconds)
	UserSessionRevokedRetentionDays  = DefaultUserSessionRevokedRetentionDays
	UserSessionHourlyAlertThreshold  = DefaultUserSessionHourlyAlertThreshold
)

var OptionMap map[string]string
var OptionMapRWMutex sync.RWMutex

var ItemsPerPage = 10
var MaxRecentItems = 1000

var PasswordLoginEnabled = true
var PasswordRegisterEnabled = true
var EmailVerificationEnabled = false
var GitHubOAuthEnabled = false
var LinuxDOOAuthEnabled = false
var WeChatAuthEnabled = false
var TelegramOAuthEnabled = false
var TurnstileCheckEnabled = false
var RegisterEnabled = true

var EmailDomainRestrictionEnabled = false // 是否启用邮箱域名限制
var EmailAliasRestrictionEnabled = false  // 是否启用邮箱别名限制
var EmailDomainWhitelist = []string{
	"gmail.com",
	"163.com",
	"126.com",
	"qq.com",
	"outlook.com",
	"hotmail.com",
	"icloud.com",
	"yahoo.com",
	"foxmail.com",
}
var EmailLoginAuthServerList = []string{
	"smtp.sendcloud.net",
	"smtp.azurecomm.net",
}

var DebugEnabled bool
var MemoryCacheEnabled bool

var LogConsumeEnabled = true

var TLSInsecureSkipVerify bool
var InsecureTLSConfig = &tls.Config{InsecureSkipVerify: true}

var SMTPServer = ""
var SMTPPort = 587
var SMTPSSLEnabled = false
var SMTPStartTLSEnabled = false
var SMTPInsecureSkipVerify = false
var SMTPForceAuthLogin = false
var SMTPAccount = ""
var SMTPFrom = ""
var SMTPToken = ""

// Dedicated SMTP for marketing/bulk email (campaigns, announcement blasts).
// Providers like Aliyun DirectMail require separating the transactional
// (verification-code) sender from the bulk sender. When MarketingSMTPServer is
// empty the bulk path falls back to the main SMTP settings above.
var MarketingSMTPServer = ""
var MarketingSMTPPort = 587
var MarketingSMTPSSLEnabled = false
var MarketingSMTPStartTLSEnabled = false
var MarketingSMTPInsecureSkipVerify = false
var MarketingSMTPForceAuthLogin = false
var MarketingSMTPAccount = ""
var MarketingSMTPFrom = ""
var MarketingSMTPToken = ""

// EmailDeliveryEventToken authenticates the provider delivery-event callback
// endpoint (/api/email/delivery-events). Empty = endpoint disabled.
var EmailDeliveryEventToken = ""

// UnsubscribeSecret signs one-click unsubscribe tokens. Bootstrapped once into
// the options table so tokens survive restarts and are valid on every node.
var UnsubscribeSecret = ""

// MediaSigningSecret signs expiring media links. Persisted in the options
// table so image updates and additional nodes retain outstanding links.
var MediaSigningSecret = ""

var GitHubClientId = ""
var GitHubClientSecret = ""
var LinuxDOClientId = ""
var LinuxDOClientSecret = ""
var LinuxDOMinimumTrustLevel = 0

var WeChatServerAddress = ""
var WeChatServerToken = ""
var WeChatAccountQRCodeImageURL = ""

var TurnstileSiteKey = ""
var TurnstileSecretKey = ""

// CaptchaProvider selects which human-verification channel guards the
// anonymous auth endpoints when TurnstileCheckEnabled is on.
// Valid values: turnstile | geetest | altcha | tencent
var CaptchaProvider = "turnstile"

var GeetestCaptchaId = ""
var GeetestCaptchaKey = ""

var TencentCaptchaAppId = ""
var TencentCaptchaAppSecretKey = ""
var TencentCloudSecretId = ""
var TencentCloudSecretKey = ""

var TelegramBotToken = ""
var TelegramBotName = ""

var QuotaForNewUser = 0
var QuotaForInviter = 0
var QuotaForInvitee = 0

// AffRechargeCommissionPercent is the percentage (0-100) of an invited user's top-up
// credited to the inviter on every successful real-payment recharge. Default 5.
var AffRechargeCommissionPercent = 5.0
var ChannelDisableThreshold = 5.0
var AutomaticDisableChannelEnabled = false
var AutomaticEnableChannelEnabled = false
var QuotaRemindEnabled = true
var QuotaRemindThreshold = 1000
var PreConsumedQuota = 500

var RetryTimes = 0

//var RootUserEmail = ""

var IsMasterNode bool

const (
	NodeNameSourceManual   = "manual"
	NodeNameSourceHostname = "hostname"
)

// NodeName 节点名称，优先从 NODE_NAME 环境变量读取，未配置时回退主机名。
// 用于审计日志和后台任务中标识节点身份；多实例部署时建议显式配置稳定 NODE_NAME。
var NodeName = ""

// NodeNameSource records how NodeName was chosen so future instance-management
// reporting can distinguish operator-configured names from automatic fallback.
var NodeNameSource = NodeNameSourceHostname

var NodeNameManuallyConfigured bool

// SystemInstanceRetentionSeconds controls how long a system instance row is kept
// after its last heartbeat before the master node prunes it. This reclaims rows
// left behind by replaced containers (e.g. an image update changes the auto
// hostname used as node_name). 0 (or negative) disables pruning entirely.
var SystemInstanceRetentionSeconds int64 = 3600

var requestInterval int
var RequestInterval time.Duration

var SyncFrequency int // unit is second

var BatchUpdateEnabled = false
var BatchUpdateInterval int

var RelayTimeout int // unit is second

var RelayIdleConnTimeout int // unit is second

var RelayHTTP2PingIdleTimeout int // seconds without incoming frames before probing; 0 disables probes
var RelayHTTP2PingTimeout int     // seconds to wait for a PING acknowledgement

// RelayResponseHeaderTimeout bounds the wait for upstream response headers,
// without limiting streaming after the headers arrive. Zero disables it.
var RelayResponseHeaderTimeout int // unit is second
var RelayMaxIdleConns int
var RelayMaxIdleConnsPerHost int

var GeminiSafetySetting string

// https://docs.cohere.com/docs/safety-modes Type; NONE/CONTEXTUAL/STRICT
var CohereSafetySetting string

const (
	RequestIdKey         = "X-Oneapi-Request-Id"
	UpstreamRequestIdKey = "X-Upstream-Request-Id"
)

const (
	RoleGuestUser  = 0
	RoleCommonUser = 1
	// RoleSubSiteAdmin is the sub-site (white-label tenant) administrator role. It sits
	// between common users and platform admins: a sub-site admin manages only their own
	// sub-site's users/logs/redemptions/branding/wallet and can never access channels,
	// global settings, or other sub-sites' data.
	RoleSubSiteAdmin = 5
	RoleAdminUser    = 10
	RoleRootUser     = 100
)

// CanManageTargetRole is the existing account-management role hierarchy. Route
// guards must first establish the operator's permission to manage accounts.
func CanManageTargetRole(operatorRole, targetRole int) bool {
	return operatorRole == RoleRootUser || operatorRole > targetRole
}

func IsValidateRole(role int) bool {
	return role == RoleGuestUser || role == RoleCommonUser || role == RoleSubSiteAdmin || role == RoleAdminUser || role == RoleRootUser
}

var (
	FileUploadPermission    = RoleGuestUser
	FileDownloadPermission  = RoleGuestUser
	ImageUploadPermission   = RoleGuestUser
	ImageDownloadPermission = RoleGuestUser
)

// All duration's unit is seconds
// Shouldn't larger then RateLimitKeyExpirationDuration
var (
	GlobalApiRateLimitEnable   bool
	GlobalApiRateLimitNum      int
	GlobalApiRateLimitDuration int64

	// Payment provider notify webhooks (epay) are intentionally exempt from the global API
	// rate limit (a 429 would strand a paid order), but must still keep a GENEROUS per-IP
	// backstop so a flood of bogus callbacks cannot exhaust the DB connection pool (each
	// EpayNotify does an indexed order lookup before signature verification). Sized far above
	// any real epay callback volume; raise via env for extreme-volume deployments.
	PaymentWebhookRateLimitNum      = 1800
	PaymentWebhookRateLimitDuration = int64(60)

	GlobalWebRateLimitEnable   bool
	GlobalWebRateLimitNum      int
	GlobalWebRateLimitDuration int64

	GlobalStaticRateLimitEnable   bool
	GlobalStaticRateLimitNum      int
	GlobalStaticRateLimitDuration int64

	CriticalRateLimitEnable   bool
	CriticalRateLimitNum            = 20
	CriticalRateLimitDuration int64 = 20 * 60

	UploadRateLimitNum            = 10
	UploadRateLimitDuration int64 = 60

	DownloadRateLimitNum            = 10
	DownloadRateLimitDuration int64 = 60

	// Per-user search rate limit (applies after authentication, keyed by user ID)
	SearchRateLimitEnable         = true
	SearchRateLimitNum            = 10
	SearchRateLimitDuration int64 = 60
)

var RateLimitKeyExpirationDuration = 20 * time.Minute

const (
	UserStatusEnabled  = 1 // don't use 0, 0 is the default value!
	UserStatusDisabled = 2 // also don't use 0
)

const (
	TokenStatusEnabled   = 1 // don't use 0, 0 is the default value!
	TokenStatusDisabled  = 2 // also don't use 0
	TokenStatusExpired   = 3
	TokenStatusExhausted = 4
)

const (
	RedemptionCodeStatusEnabled  = 1 // don't use 0, 0 is the default value!
	RedemptionCodeStatusDisabled = 2 // also don't use 0
	RedemptionCodeStatusUsed     = 3 // also don't use 0
)

const (
	ChannelStatusUnknown          = 0
	ChannelStatusEnabled          = 1 // don't use 0, 0 is the default value!
	ChannelStatusManuallyDisabled = 2 // also don't use 0
	ChannelStatusAutoDisabled     = 3
)

const (
	TopUpStatusPending  = "pending"
	TopUpStatusSuccess  = "success"
	TopUpStatusFailed   = "failed"
	TopUpStatusExpired  = "expired"
	TopUpStatusRefunded = "refunded" // credited order later refunded (full clawback)
	TopUpStatusDisputed = "disputed" // chargeback/dispute opened; quota reversed, flagged for admin review
)
