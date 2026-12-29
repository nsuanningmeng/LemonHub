package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/performance_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var optionWriterMu sync.RWMutex

var groupRatioOptionAliases = map[string]string{
	"group_ratio_setting.group_ratio":       "GroupRatio",
	"group_ratio_setting.group_group_ratio": "GroupGroupRatio",
}

const quotaDisplayOption = "general_setting.quota_display_type"

// Historical databases can contain both spellings. A snapshot must produce
// the same prices and display units regardless of the database scan order.
func shadowedOption(key string, snapshot map[string]string) bool {
	canonical, alias := groupRatioOptionAliases[key]
	if key == "DisplayInCurrencyEnabled" {
		canonical, alias = quotaDisplayOption, true
	}
	_, present := snapshot[canonical]
	return alias && present
}

func legacyQuotaDisplay(enabled string) string {
	if enabled == "true" {
		return operation_setting.QuotaDisplayTypeUSD
	}
	return operation_setting.QuotaDisplayTypeTokens
}

type Option struct {
	Key   string `json:"key" gorm:"primaryKey"`
	Value string `json:"value"`
}

// optionStorageError keeps driver details (which can embed option values) out
// of API responses and ordinary logs while preserving errors.Is/As internally.
type optionStorageError struct{ cause error }

func (e *optionStorageError) Error() string { return "failed to access option storage" }
func (e *optionStorageError) Unwrap() error { return e.cause }

func AllOption() ([]*Option, error) {
	var options []*Option
	if err := DB.Find(&options).Error; err != nil {
		return nil, &optionStorageError{cause: err}
	}
	return options, nil
}

func InitOptionMap() error {
	optionWriterMu.Lock()
	defer optionWriterMu.Unlock()
	options, err := AllOption()
	if err != nil {
		return err
	}
	// A failed read must never look like a new installation. Validate the entire
	// snapshot before replacing the map or invoking any stateful setters.
	stored := make(map[string]string)
	for _, option := range options {
		stored[option.Key] = option.Value
	}
	if err := validateEmailOptions(stored); err != nil {
		return errors.New("invalid stored email delivery options")
	}
	for _, option := range options {
		if err := validateOptionValue(option.Key, option.Value); err != nil {
			return fmt.Errorf("invalid stored option %s", option.Key)
		}
	}
	common.OptionMapRWMutex.Lock()
	common.OptionMap = make(map[string]string)

	// 添加原有的系统配置
	common.OptionMap["FileUploadPermission"] = strconv.Itoa(common.FileUploadPermission)
	common.OptionMap["FileDownloadPermission"] = strconv.Itoa(common.FileDownloadPermission)
	common.OptionMap["ImageUploadPermission"] = strconv.Itoa(common.ImageUploadPermission)
	common.OptionMap["ImageDownloadPermission"] = strconv.Itoa(common.ImageDownloadPermission)
	common.OptionMap["PasswordLoginEnabled"] = strconv.FormatBool(common.PasswordLoginEnabled)
	common.OptionMap["PasswordRegisterEnabled"] = strconv.FormatBool(common.PasswordRegisterEnabled)
	common.OptionMap["EmailVerificationEnabled"] = strconv.FormatBool(common.EmailVerificationEnabled)
	common.OptionMap["GitHubOAuthEnabled"] = strconv.FormatBool(common.GitHubOAuthEnabled)
	common.OptionMap["LinuxDOOAuthEnabled"] = strconv.FormatBool(common.LinuxDOOAuthEnabled)
	common.OptionMap["TelegramOAuthEnabled"] = strconv.FormatBool(common.TelegramOAuthEnabled)
	common.OptionMap["WeChatAuthEnabled"] = strconv.FormatBool(common.WeChatAuthEnabled)
	common.OptionMap["TurnstileCheckEnabled"] = strconv.FormatBool(common.TurnstileCheckEnabled)
	common.OptionMap["RegisterEnabled"] = strconv.FormatBool(common.RegisterEnabled)
	common.OptionMap["AutomaticDisableChannelEnabled"] = strconv.FormatBool(common.AutomaticDisableChannelEnabled)
	common.OptionMap["AutomaticEnableChannelEnabled"] = strconv.FormatBool(common.AutomaticEnableChannelEnabled)
	common.OptionMap["LogConsumeEnabled"] = strconv.FormatBool(common.LogConsumeEnabled)
	common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(common.DisplayInCurrencyEnabled)
	common.OptionMap["DisplayTokenStatEnabled"] = strconv.FormatBool(common.DisplayTokenStatEnabled)
	common.OptionMap["DrawingEnabled"] = strconv.FormatBool(common.DrawingEnabled)
	common.OptionMap["TaskEnabled"] = strconv.FormatBool(common.TaskEnabled)
	common.OptionMap["DataExportEnabled"] = strconv.FormatBool(common.DataExportEnabled)
	common.OptionMap["ChannelDisableThreshold"] = strconv.FormatFloat(common.ChannelDisableThreshold, 'f', -1, 64)
	common.OptionMap["EmailDomainRestrictionEnabled"] = strconv.FormatBool(common.EmailDomainRestrictionEnabled)
	common.OptionMap["EmailAliasRestrictionEnabled"] = strconv.FormatBool(common.EmailAliasRestrictionEnabled)
	common.OptionMap["EmailDomainWhitelist"] = strings.Join(common.EmailDomainWhitelist, ",")
	common.OptionMap["SMTPServer"] = ""
	common.OptionMap["EmailProvider"] = "smtp"
	common.OptionMap["ResendApiKey"] = ""
	common.OptionMap["ResendFrom"] = ""
	common.OptionMap["SMTPFrom"] = ""
	common.OptionMap["SMTPPort"] = strconv.Itoa(common.SMTPPort)
	common.OptionMap["SMTPAccount"] = ""
	common.OptionMap["SMTPToken"] = ""
	common.OptionMap["SMTPSSLEnabled"] = strconv.FormatBool(common.SMTPSSLEnabled)
	common.OptionMap["SMTPStartTLSEnabled"] = strconv.FormatBool(common.SMTPStartTLSEnabled)
	common.OptionMap["SMTPInsecureSkipVerify"] = strconv.FormatBool(common.SMTPInsecureSkipVerify)
	common.OptionMap["SMTPForceAuthLogin"] = strconv.FormatBool(common.SMTPForceAuthLogin)
	common.OptionMap["MarketingSMTPServer"] = ""
	common.OptionMap["MarketingSMTPFrom"] = ""
	common.OptionMap["MarketingSMTPPort"] = strconv.Itoa(common.MarketingSMTPPort)
	common.OptionMap["MarketingSMTPAccount"] = ""
	common.OptionMap["MarketingSMTPToken"] = ""
	common.OptionMap["MarketingSMTPSSLEnabled"] = strconv.FormatBool(common.MarketingSMTPSSLEnabled)
	common.OptionMap["MarketingSMTPStartTLSEnabled"] = strconv.FormatBool(common.MarketingSMTPStartTLSEnabled)
	common.OptionMap["MarketingSMTPInsecureSkipVerify"] = strconv.FormatBool(common.MarketingSMTPInsecureSkipVerify)
	common.OptionMap["MarketingSMTPForceAuthLogin"] = strconv.FormatBool(common.MarketingSMTPForceAuthLogin)
	common.OptionMap["EmailDeliveryEventToken"] = ""
	common.OptionMap["UnsubscribeSecret"] = ""
	common.OptionMap["MediaSigningSecret"] = ""
	common.OptionMap["Notice"] = ""
	common.OptionMap["About"] = ""
	common.OptionMap["Contact"] = ""
	common.OptionMap["HomePageContent"] = ""
	common.OptionMap["Footer"] = common.Footer
	common.OptionMap["SystemName"] = common.SystemName
	common.OptionMap["Logo"] = common.Logo
	common.OptionMap["SeoDescription"] = common.SeoDescription
	common.OptionMap["SeoKeywords"] = common.SeoKeywords
	common.OptionMap["ServerAddress"] = ""
	common.OptionMap["TrustedRedirectDomains"] = ""
	common.OptionMap["WorkerUrl"] = system_setting.WorkerUrl
	common.OptionMap["WorkerValidKey"] = system_setting.WorkerValidKey
	common.OptionMap["WorkerAllowHttpImageRequestEnabled"] = strconv.FormatBool(system_setting.WorkerAllowHttpImageRequestEnabled)
	common.OptionMap["PayAddress"] = ""
	common.OptionMap["CustomCallbackAddress"] = ""
	common.OptionMap["EpayId"] = ""
	common.OptionMap["EpayKey"] = ""
	common.OptionMap["Price"] = strconv.FormatFloat(operation_setting.Price, 'f', -1, 64)
	common.OptionMap["USDExchangeRate"] = strconv.FormatFloat(operation_setting.USDExchangeRate, 'f', -1, 64)
	common.OptionMap["MinTopUp"] = strconv.Itoa(operation_setting.MinTopUp)
	common.OptionMap["StripeMinTopUp"] = strconv.Itoa(setting.StripeMinTopUp)
	common.OptionMap["StripeApiSecret"] = setting.StripeApiSecret
	common.OptionMap["StripeWebhookSecret"] = setting.StripeWebhookSecret
	common.OptionMap["StripePriceId"] = setting.StripePriceId
	common.OptionMap["StripeUnitPrice"] = strconv.FormatFloat(setting.StripeUnitPrice, 'f', -1, 64)
	common.OptionMap["StripePromotionCodesEnabled"] = strconv.FormatBool(setting.StripePromotionCodesEnabled)
	common.OptionMap["CreemApiKey"] = setting.CreemApiKey
	common.OptionMap["CreemProducts"] = setting.CreemProducts
	common.OptionMap["CreemTestMode"] = strconv.FormatBool(setting.CreemTestMode)
	common.OptionMap["CreemWebhookSecret"] = setting.CreemWebhookSecret
	common.OptionMap["WaffoEnabled"] = strconv.FormatBool(setting.WaffoEnabled)
	common.OptionMap["WaffoApiKey"] = setting.WaffoApiKey
	common.OptionMap["WaffoPrivateKey"] = setting.WaffoPrivateKey
	common.OptionMap["WaffoPublicCert"] = setting.WaffoPublicCert
	common.OptionMap["WaffoSandboxPublicCert"] = setting.WaffoSandboxPublicCert
	common.OptionMap["WaffoSandboxApiKey"] = setting.WaffoSandboxApiKey
	common.OptionMap["WaffoSandboxPrivateKey"] = setting.WaffoSandboxPrivateKey
	common.OptionMap["WaffoSandbox"] = strconv.FormatBool(setting.WaffoSandbox)
	common.OptionMap["WaffoMerchantId"] = setting.WaffoMerchantId
	common.OptionMap["WaffoNotifyUrl"] = setting.WaffoNotifyUrl
	common.OptionMap["WaffoReturnUrl"] = setting.WaffoReturnUrl
	common.OptionMap["WaffoSubscriptionReturnUrl"] = setting.WaffoSubscriptionReturnUrl
	common.OptionMap["WaffoCurrency"] = setting.WaffoCurrency
	common.OptionMap["WaffoUnitPrice"] = strconv.FormatFloat(setting.WaffoUnitPrice, 'f', -1, 64)
	common.OptionMap["WaffoMinTopUp"] = strconv.Itoa(setting.WaffoMinTopUp)
	common.OptionMap["WaffoPayMethods"] = setting.WaffoPayMethods2JsonString()
	common.OptionMap["WaffoPancakeMerchantID"] = setting.WaffoPancakeMerchantID
	common.OptionMap["WaffoPancakePrivateKey"] = setting.WaffoPancakePrivateKey
	common.OptionMap["WaffoPancakeReturnURL"] = setting.WaffoPancakeReturnURL
	common.OptionMap["WaffoPancakeUnitPrice"] = strconv.FormatFloat(setting.WaffoPancakeUnitPrice, 'f', -1, 64)
	common.OptionMap["WaffoPancakeMinTopUp"] = strconv.Itoa(setting.WaffoPancakeMinTopUp)
	common.OptionMap["WaffoPancakeStoreID"] = setting.WaffoPancakeStoreID
	common.OptionMap["WaffoPancakeProductID"] = setting.WaffoPancakeProductID
	common.OptionMap["TopupGroupRatio"] = common.TopupGroupRatio2JSONString()
	common.OptionMap["Chats"] = setting.Chats2JsonString()
	common.OptionMap["AutoGroups"] = setting.AutoGroups2JsonString()
	common.OptionMap["DefaultUseAutoGroup"] = strconv.FormatBool(setting.DefaultUseAutoGroup)
	common.OptionMap["MaxTokenAutoGroups"] = strconv.Itoa(setting.GetMaxTokenAutoGroups())
	common.OptionMap["PayMethods"] = operation_setting.PayMethods2JsonString()
	common.OptionMap["GitHubClientId"] = ""
	common.OptionMap["GitHubClientSecret"] = ""
	common.OptionMap["TelegramBotToken"] = ""
	common.OptionMap["TelegramBotName"] = ""
	common.OptionMap["WeChatServerAddress"] = ""
	common.OptionMap["WeChatServerToken"] = ""
	common.OptionMap["WeChatAccountQRCodeImageURL"] = ""
	common.OptionMap["TurnstileSiteKey"] = ""
	common.OptionMap["TurnstileSecretKey"] = ""
	common.OptionMap["CaptchaProvider"] = common.CaptchaProvider
	common.OptionMap["GeetestCaptchaId"] = ""
	common.OptionMap["GeetestCaptchaKey"] = ""
	common.OptionMap["TencentCaptchaAppId"] = ""
	common.OptionMap["TencentCaptchaAppSecretKey"] = ""
	common.OptionMap["TencentCloudSecretId"] = ""
	common.OptionMap["TencentCloudSecretKey"] = ""
	common.OptionMap["QuotaForNewUser"] = strconv.Itoa(common.QuotaForNewUser)
	common.OptionMap["QuotaForInviter"] = strconv.Itoa(common.QuotaForInviter)
	common.OptionMap["QuotaForInvitee"] = strconv.Itoa(common.QuotaForInvitee)
	common.OptionMap["AffRechargeCommissionPercent"] = strconv.FormatFloat(common.AffRechargeCommissionPercent, 'f', -1, 64)
	common.OptionMap["QuotaRemindEnabled"] = strconv.FormatBool(common.QuotaRemindEnabled)
	common.OptionMap["QuotaRemindThreshold"] = strconv.Itoa(common.QuotaRemindThreshold)
	common.OptionMap["PreConsumedQuota"] = strconv.Itoa(common.PreConsumedQuota)
	common.OptionMap["ModelRequestRateLimitCount"] = strconv.Itoa(setting.ModelRequestRateLimitCount)
	common.OptionMap["ModelRequestRateLimitDurationMinutes"] = strconv.Itoa(setting.ModelRequestRateLimitDurationMinutes)
	common.OptionMap["ModelRequestRateLimitSuccessCount"] = strconv.Itoa(setting.ModelRequestRateLimitSuccessCount)
	common.OptionMap["ModelRequestRateLimitGroup"] = setting.ModelRequestRateLimitGroup2JSONString()
	common.OptionMap["ModelRatio"] = ratio_setting.ModelRatio2JSONString()
	common.OptionMap["ModelPrice"] = ratio_setting.ModelPrice2JSONString()
	common.OptionMap["CacheRatio"] = ratio_setting.CacheRatio2JSONString()
	common.OptionMap["CreateCacheRatio"] = ratio_setting.CreateCacheRatio2JSONString()
	common.OptionMap["GroupRatio"] = ratio_setting.GroupRatio2JSONString()
	common.OptionMap["GroupGroupRatio"] = ratio_setting.GroupGroupRatio2JSONString()
	common.OptionMap["UserUsableGroups"] = setting.UserUsableGroups2JSONString()
	common.OptionMap["CompletionRatio"] = ratio_setting.CompletionRatio2JSONString()
	common.OptionMap["ImageRatio"] = ratio_setting.ImageRatio2JSONString()
	common.OptionMap["AudioRatio"] = ratio_setting.AudioRatio2JSONString()
	common.OptionMap["AudioCompletionRatio"] = ratio_setting.AudioCompletionRatio2JSONString()
	common.OptionMap["TopUpLink"] = common.TopUpLink
	//common.OptionMap["ChatLink"] = common.ChatLink
	//common.OptionMap["ChatLink2"] = common.ChatLink2
	common.OptionMap["QuotaPerUnit"] = strconv.FormatFloat(common.QuotaPerUnit, 'f', -1, 64)
	common.OptionMap["RetryTimes"] = strconv.Itoa(common.RetryTimes)
	common.OptionMap["DataExportInterval"] = strconv.Itoa(common.DataExportInterval)
	common.OptionMap["DataExportDefaultTime"] = common.DataExportDefaultTime
	common.OptionMap["DefaultCollapseSidebar"] = strconv.FormatBool(common.DefaultCollapseSidebar)
	common.OptionMap["MjNotifyEnabled"] = strconv.FormatBool(setting.MjNotifyEnabled)
	common.OptionMap["MjAccountFilterEnabled"] = strconv.FormatBool(setting.MjAccountFilterEnabled)
	common.OptionMap["MjModeClearEnabled"] = strconv.FormatBool(setting.MjModeClearEnabled)
	common.OptionMap["MjForwardUrlEnabled"] = strconv.FormatBool(setting.MjForwardUrlEnabled)
	common.OptionMap["MjActionCheckSuccessEnabled"] = strconv.FormatBool(setting.MjActionCheckSuccessEnabled)
	common.OptionMap["CheckSensitiveEnabled"] = strconv.FormatBool(setting.CheckSensitiveEnabled)
	common.OptionMap["DemoSiteEnabled"] = strconv.FormatBool(operation_setting.DemoSiteEnabled)
	common.OptionMap["SelfUseModeEnabled"] = strconv.FormatBool(operation_setting.SelfUseModeEnabled)
	common.OptionMap["ModelRequestRateLimitEnabled"] = strconv.FormatBool(setting.ModelRequestRateLimitEnabled)
	common.OptionMap["CheckSensitiveOnPromptEnabled"] = strconv.FormatBool(setting.CheckSensitiveOnPromptEnabled)
	common.OptionMap["SensitiveWordsWarnOnlyEnabled"] = strconv.FormatBool(setting.SensitiveWordsWarnOnlyEnabled.Load())
	common.OptionMap["SensitiveWordsWholeWordEnabled"] = strconv.FormatBool(setting.SensitiveWordsWholeWordEnabled)
	common.OptionMap["StopOnSensitiveEnabled"] = strconv.FormatBool(setting.StopOnSensitiveEnabled)
	common.OptionMap["SensitiveWords"] = setting.SensitiveWordsToString()
	common.OptionMap["StreamCacheQueueLength"] = strconv.Itoa(setting.StreamCacheQueueLength)
	common.OptionMap["AutomaticDisableKeywords"] = operation_setting.AutomaticDisableKeywordsToString()
	common.OptionMap["AutomaticDisableStatusCodes"] = operation_setting.AutomaticDisableStatusCodesToString()
	common.OptionMap["AutomaticRetryStatusCodes"] = operation_setting.AutomaticRetryStatusCodesToString()
	common.OptionMap["ErrorOverrideGlobalEnabled"] = strconv.FormatBool(operation_setting.ErrorOverrideGlobalEnabled)
	common.OptionMap["ErrorOverrideGlobalMessage"] = operation_setting.ErrorOverrideGlobalMessage
	common.OptionMap["ErrorOverrideKeywords"] = operation_setting.ErrorOverrideKeywordsToString()
	common.OptionMap["ExposeRatioEnabled"] = strconv.FormatBool(ratio_setting.IsExposeRatioEnabled())

	// 自动添加所有注册的模型配置
	modelConfigs := config.GlobalConfig.ExportAllConfigs()
	for k, v := range modelConfigs {
		common.OptionMap[k] = v
	}

	common.OptionMapRWMutex.Unlock()
	persistedSecrets := map[string]bool{"UnsubscribeSecret": false, "MediaSigningSecret": false}
	for _, option := range options {
		if isEmailDeliveryOption(option.Key) || shadowedOption(option.Key, stored) {
			continue
		}
		if err := updateOptionMap(option.Key, option.Value); err != nil {
			return err
		}
		if _, secret := persistedSecrets[option.Key]; secret && option.Value != "" {
			persistedSecrets[option.Key] = true
		}
	}
	publishEmailOptions(stored)
	for _, key := range []string{"UnsubscribeSecret", "MediaSigningSecret"} {
		if !persistedSecrets[key] {
			if err := ensurePersistedOptionSecret(key); err != nil {
				return err
			}
		}
	}
	return nil
}

// ensureUnsubscribeSecret bootstraps the persisted secret that signs one-click
// unsubscribe tokens. It must live in the options table (not a per-boot random
// like SessionSecret): unsubscribe links are embedded in already-delivered mail
// and must keep verifying across restarts and on every node.
func ensureUnsubscribeSecret() error {
	return ensurePersistedOptionSecret("UnsubscribeSecret")
}

// ensurePersistedOptionSecret publishes only the database winner. Both media
// capabilities and delivered unsubscribe links must survive restarts and must
// verify on every node, including concurrent first startup.
func ensurePersistedOptionSecret(key string) error {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return err
	}
	candidate := hex.EncodeToString(buf)
	var persisted Option
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Another node may have bootstrapped after the startup snapshot. Never
		// overwrite its nonempty secret: read the winner under a fresh row lock.
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: key, Value: candidate}).Error; err != nil {
			return err
		}
		if err := lockForUpdate(tx).Where(&Option{Key: key}).First(&persisted).Error; err != nil {
			return err
		}
		if persisted.Value == "" {
			if err := tx.Model(&persisted).Update("value", candidate).Error; err != nil {
				return err
			}
			persisted.Value = candidate
		}
		return nil
	})
	if err != nil {
		return &optionStorageError{cause: err}
	}
	return updateOptionMap(key, persisted.Value)
}

func loadOptionsFromDatabase() error {
	optionWriterMu.Lock()
	defer optionWriterMu.Unlock()
	options, err := AllOption()
	if err != nil {
		return err
	}
	// Preflight all parseable options so one malformed row cannot clear an
	// existing setting or leave a partially applied snapshot.
	stored := make(map[string]string)
	for _, option := range options {
		stored[option.Key] = option.Value
	}
	if err := validateEmailOptions(stored); err != nil {
		return errors.New("invalid stored email delivery options")
	}
	for _, option := range options {
		if err := validateOptionValue(option.Key, option.Value); err != nil {
			return fmt.Errorf("invalid stored option %s", option.Key)
		}
	}
	// Publish membership after special prices and access rules. A node that
	// sees an unfamiliar user group waits here via GroupPolicyReady.
	var membership []*Option
	for _, option := range options {
		if isEmailDeliveryOption(option.Key) || shadowedOption(option.Key, stored) {
			continue
		}
		if option.Key == "GroupRatio" || option.Key == "group_ratio_setting.group_ratio" {
			membership = append(membership, option)
			continue
		}
		if err := updateOptionMap(option.Key, option.Value); err != nil {
			return err
		}
	}
	for _, option := range membership {
		if err := updateOptionMap(option.Key, option.Value); err != nil {
			return err
		}
	}
	publishEmailOptions(stored)
	return nil
}

func SyncOptions(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog("syncing options from database")
		if err := loadOptionsFromDatabase(); err != nil {
			common.SysError("failed to synchronize options from database")
		}
	}
}

func validateOptionValue(key string, value string) error {
	if err := config.GlobalConfig.ValidateOptions(map[string]string{key: value}); err != nil {
		return err
	}
	switch key {
	case operation_setting.ModelSquareOrderKey:
		_, err := operation_setting.ParseModelSquareSetting(value)
		return err
	case "EmailProvider":
		if value != "smtp" && value != "resend" {
			return errors.New("Email sending method must be SMTP or Resend")
		}
	case "ResendKeyConfigured":
		return errors.New("Resend key configuration status is read-only")
	case operation_setting.ToolPriceOptionKey:
		return operation_setting.ValidateToolPricesJSON(value)
	case operation_setting.ChannelTestConcurrencyOptionKey:
		return operation_setting.ValidateChannelTestConcurrency(value)
	case "MaxTokenAutoGroups":
		return setting.ValidateMaxTokenAutoGroups(value)
	case "Chats", "PayMethods":
		var parsed []map[string]string
		return common.UnmarshalJsonStr(value, &parsed)
	case "AutoGroups":
		var parsed []string
		return common.UnmarshalJsonStr(value, &parsed)
	case "UserUsableGroups":
		var parsed map[string]string
		return common.UnmarshalJsonStr(value, &parsed)
	case "ModelRequestRateLimitGroup":
		var parsed map[string][2]int
		return common.UnmarshalJsonStr(value, &parsed)
	case "GroupGroupRatio":
		var parsed map[string]map[string]float64
		return common.UnmarshalJsonStr(value, &parsed)
	case "TopupGroupRatio", "ModelRatio", "GroupRatio", "CompletionRatio", "ModelPrice", "CacheRatio", "CreateCacheRatio", "ImageRatio", "AudioRatio", "AudioCompletionRatio":
		var parsed map[string]float64
		return common.UnmarshalJsonStr(value, &parsed)
	case "AutomaticDisableStatusCodes", "AutomaticRetryStatusCodes":
		_, err := operation_setting.ParseHTTPStatusCodeRanges(value)
		return err
	}
	return nil
}

func UpdateOption(key string, value string) error {
	return UpdateOptionsBulk(map[string]string{key: value})
}

// UpdateOptionsBulk persists multiple key/value pairs in a single database
// transaction, then dispatches them through updateOptionMap in one pass. If
// any DB write fails the whole transaction rolls back and no in-memory state
// is touched — safe for callers that must commit a set of related options
// atomically (e.g. payment gateway binding).
func UpdateOptionsBulk(values map[string]string) error {
	optionWriterMu.Lock()
	defer optionWriterMu.Unlock()
	if len(values) == 0 {
		return nil
	}
	// Older clients use the registered spelling. Write through the same
	// canonical key as the pricing editor, without changing caller-owned maps.
	for alias, key := range groupRatioOptionAliases {
		if raw, ok := values[alias]; ok {
			if other, exists := values[key]; exists && other != raw {
				return errors.New("conflicting group ratio settings")
			}
			values = maps.Clone(values)
			values[key] = raw
			delete(values, alias)
		}
	}
	// An older admin client can still change display units. Save the new
	// spelling too so a subsequent reload cannot undo that edit.
	if raw, ok := values["DisplayInCurrencyEnabled"]; ok {
		if raw != "true" && raw != "false" {
			return errors.New("invalid legacy currency display value")
		}
		if _, explicit := values[quotaDisplayOption]; !explicit {
			values = maps.Clone(values)
			values[quotaDisplayOption] = legacyQuotaDisplay(raw)
		}
	}
	keys := make([]string, 0, len(values))
	updatesEmail := false
	for key, value := range values {
		if err := validateOptionValue(key, value); err != nil {
			return err
		}
		keys = append(keys, key)
		updatesEmail = updatesEmail || isEmailDeliveryOption(key)
	}
	sort.Strings(keys)
	var emailValues map[string]string
	var validationErr error
	err := DB.Transaction(func(tx *gorm.DB) error {
		if updatesEmail {
			// Establish and lock the complete bundle in a fixed order, including
			// previously absent defaults. A process mutex and OptionMap cannot
			// protect writes from another node during the sync interval.
			defaults := []Option{
				{Key: "EmailProvider", Value: "smtp"},
				{Key: "ResendApiKey"},
				{Key: "ResendFrom"},
			}
			for _, option := range defaults {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&option).Error; err != nil {
					return err
				}
			}
			var current []Option
			if err := lockForUpdate(tx).
				Where(map[string]any{"key": []string{"EmailProvider", "ResendApiKey", "ResendFrom"}}).
				Order(clause.OrderByColumn{Column: clause.Column{Name: "key"}}).
				Find(&current).Error; err != nil {
				return err
			}
			emailValues = make(map[string]string, len(current))
			for _, option := range current {
				emailValues[option.Key] = option.Value
			}
			for key, value := range values {
				if isEmailDeliveryOption(key) {
					emailValues[key] = value
				}
			}
			if validationErr = validateEmailOptions(emailValues); validationErr != nil {
				return validationErr
			}
		}
		for _, k := range keys {
			option := Option{Key: k}
			if err := tx.FirstOrCreate(&option, Option{Key: k}).Error; err != nil {
				return err
			}
			option.Value = values[k]
			if err := tx.Save(&option).Error; err != nil {
				return err
			}
		}
		// Keep any legacy rows in sync until an explicit rename consolidates
		// them. Do not create extra aliases on sites that have none.
		for alias, key := range groupRatioOptionAliases {
			if raw, ok := values[key]; ok {
				if err := tx.Model(&Option{Key: alias}).UpdateColumn("value", raw).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		if validationErr != nil {
			return validationErr
		}
		return &optionStorageError{cause: err}
	}
	for k, v := range values {
		if isEmailDeliveryOption(k) || shadowedOption(k, values) {
			continue
		}
		if err := updateOptionMap(k, v); err != nil {
			return err
		}
	}
	publishEmailOptions(emailValues)
	return nil
}

func updateOptionMap(key string, value string) (err error) {
	if key == retiredThemeOptionKey {
		common.OptionMapRWMutex.Lock()
		delete(common.OptionMap, key)
		common.OptionMapRWMutex.Unlock()
		return nil
	}
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	// Both spellings address the same RWMap. Publish them together on load
	// and on save, so the pricing editor cannot show a stale default.
	for alias, canonical := range groupRatioOptionAliases {
		if key != alias && key != canonical {
			continue
		}
		if _, err := handleConfigUpdate(alias, value); err != nil {
			return err
		}
		common.OptionMap[canonical], common.OptionMap[alias] = value, value
		return nil
	}
	// Publish the raw value only after a layered setter succeeds.
	if handled, configErr := handleConfigUpdate(key, value); handled {
		if configErr != nil {
			return configErr
		}
		common.OptionMap[key] = value
		if key == quotaDisplayOption {
			common.OptionMap["DisplayInCurrencyEnabled"] = strconv.FormatBool(value != operation_setting.QuotaDisplayTypeTokens)
		}
		return nil
	}
	common.OptionMap[key] = value

	// 处理传统配置项...
	if strings.HasSuffix(key, "Permission") {
		intValue, _ := strconv.Atoi(value)
		switch key {
		case "FileUploadPermission":
			common.FileUploadPermission = intValue
		case "FileDownloadPermission":
			common.FileDownloadPermission = intValue
		case "ImageUploadPermission":
			common.ImageUploadPermission = intValue
		case "ImageDownloadPermission":
			common.ImageDownloadPermission = intValue
		}
	}
	if strings.HasSuffix(key, "Enabled") || key == "DefaultCollapseSidebar" || key == "DefaultUseAutoGroup" || strings.HasSuffix(key, "SMTPForceAuthLogin") || strings.HasSuffix(key, "SMTPInsecureSkipVerify") {
		boolValue := value == "true"
		switch key {
		case "PasswordRegisterEnabled":
			common.PasswordRegisterEnabled = boolValue
		case "PasswordLoginEnabled":
			common.PasswordLoginEnabled = boolValue
		case "EmailVerificationEnabled":
			common.EmailVerificationEnabled = boolValue
		case "GitHubOAuthEnabled":
			common.GitHubOAuthEnabled = boolValue
		case "LinuxDOOAuthEnabled":
			common.LinuxDOOAuthEnabled = boolValue
		case "WeChatAuthEnabled":
			common.WeChatAuthEnabled = boolValue
		case "TelegramOAuthEnabled":
			common.TelegramOAuthEnabled = boolValue
		case "TurnstileCheckEnabled":
			common.TurnstileCheckEnabled = boolValue
		case "RegisterEnabled":
			common.RegisterEnabled = boolValue
		case "EmailDomainRestrictionEnabled":
			common.EmailDomainRestrictionEnabled = boolValue
		case "EmailAliasRestrictionEnabled":
			common.EmailAliasRestrictionEnabled = boolValue
		case "AutomaticDisableChannelEnabled":
			common.AutomaticDisableChannelEnabled = boolValue
		case "AutomaticEnableChannelEnabled":
			common.AutomaticEnableChannelEnabled = boolValue
		case "QuotaRemindEnabled":
			common.QuotaRemindEnabled = boolValue
		case "ErrorOverrideGlobalEnabled":
			operation_setting.ErrorOverrideGlobalEnabled = boolValue
		case "LogConsumeEnabled":
			common.LogConsumeEnabled = boolValue
		case "DisplayInCurrencyEnabled":
			display := legacyQuotaDisplay(value)
			if _, err := handleConfigUpdate(quotaDisplayOption, display); err != nil {
				return err
			}
			common.OptionMap[quotaDisplayOption] = display
		case "DisplayTokenStatEnabled":
			common.DisplayTokenStatEnabled = boolValue
		case "DrawingEnabled":
			common.DrawingEnabled = boolValue
		case "TaskEnabled":
			common.TaskEnabled = boolValue
		case "DataExportEnabled":
			common.DataExportEnabled = boolValue
		case "DefaultCollapseSidebar":
			common.DefaultCollapseSidebar = boolValue
		case "MjNotifyEnabled":
			setting.MjNotifyEnabled = boolValue
		case "MjAccountFilterEnabled":
			setting.MjAccountFilterEnabled = boolValue
		case "MjModeClearEnabled":
			setting.MjModeClearEnabled = boolValue
		case "MjForwardUrlEnabled":
			setting.MjForwardUrlEnabled = boolValue
		case "MjActionCheckSuccessEnabled":
			setting.MjActionCheckSuccessEnabled = boolValue
		case "CheckSensitiveEnabled":
			setting.CheckSensitiveEnabled = boolValue
		case "DemoSiteEnabled":
			operation_setting.DemoSiteEnabled = boolValue
		case "SelfUseModeEnabled":
			operation_setting.SelfUseModeEnabled = boolValue
		case "CheckSensitiveOnPromptEnabled":
			setting.CheckSensitiveOnPromptEnabled = boolValue
		case "ModelRequestRateLimitEnabled":
			setting.ModelRequestRateLimitEnabled = boolValue
		case "SensitiveWordsWarnOnlyEnabled":
			setting.SensitiveWordsWarnOnlyEnabled.Store(boolValue)
		case "SensitiveWordsWholeWordEnabled":
			setting.SensitiveWordsWholeWordEnabled = boolValue
		case "StopOnSensitiveEnabled":
			setting.StopOnSensitiveEnabled = boolValue
		case "SMTPSSLEnabled":
			common.SMTPSSLEnabled = boolValue
		case "SMTPStartTLSEnabled":
			common.SMTPStartTLSEnabled = boolValue
		case "SMTPInsecureSkipVerify":
			common.SMTPInsecureSkipVerify = boolValue
		case "SMTPForceAuthLogin":
			common.SMTPForceAuthLogin = boolValue
		case "MarketingSMTPSSLEnabled":
			common.MarketingSMTPSSLEnabled = boolValue
		case "MarketingSMTPStartTLSEnabled":
			common.MarketingSMTPStartTLSEnabled = boolValue
		case "MarketingSMTPInsecureSkipVerify":
			common.MarketingSMTPInsecureSkipVerify = boolValue
		case "MarketingSMTPForceAuthLogin":
			common.MarketingSMTPForceAuthLogin = boolValue
		case "WorkerAllowHttpImageRequestEnabled":
			system_setting.WorkerAllowHttpImageRequestEnabled = boolValue
		case "DefaultUseAutoGroup":
			setting.DefaultUseAutoGroup = boolValue
		case "ExposeRatioEnabled":
			ratio_setting.SetExposeRatioEnabled(boolValue)
		}
	}
	switch key {
	case "EmailDomainWhitelist":
		common.EmailDomainWhitelist = strings.Split(value, ",")
	case "SMTPServer":
		common.SMTPServer = value
	case "SMTPPort":
		intValue, _ := strconv.Atoi(value)
		common.SMTPPort = intValue
	case "SMTPAccount":
		common.SMTPAccount = value
	case "SMTPFrom":
		common.SMTPFrom = value
	case "SMTPToken":
		common.SMTPToken = value
	case "MarketingSMTPServer":
		common.MarketingSMTPServer = value
	case "MarketingSMTPPort":
		intValue, _ := strconv.Atoi(value)
		common.MarketingSMTPPort = intValue
	case "MarketingSMTPAccount":
		common.MarketingSMTPAccount = value
	case "MarketingSMTPFrom":
		common.MarketingSMTPFrom = value
	case "MarketingSMTPToken":
		common.MarketingSMTPToken = value
	case "EmailDeliveryEventToken":
		common.EmailDeliveryEventToken = value
	case "UnsubscribeSecret":
		common.UnsubscribeSecret = value
	case "MediaSigningSecret":
		common.MediaSigningSecret = value
	case "ServerAddress":
		system_setting.ServerAddress = value
	case "TrustedRedirectDomains":
		constant.SetTrustedRedirectDomainsFromOption(common.ParseDomainList(value))
	case "WorkerUrl":
		system_setting.WorkerUrl = value
	case "WorkerValidKey":
		system_setting.WorkerValidKey = value
	case "PayAddress":
		operation_setting.PayAddress = value
	case "Chats":
		err = setting.UpdateChatsByJsonString(value)
	case "AutoGroups":
		err = setting.UpdateAutoGroupsByJsonString(value)
	case "MaxTokenAutoGroups":
		err = setting.UpdateMaxTokenAutoGroups(value)
	case "CustomCallbackAddress":
		operation_setting.CustomCallbackAddress = value
	case "EpayId":
		operation_setting.EpayId = value
	case "EpayKey":
		operation_setting.EpayKey = value
	case "Price":
		operation_setting.Price, _ = strconv.ParseFloat(value, 64)
	case "USDExchangeRate":
		operation_setting.USDExchangeRate, _ = strconv.ParseFloat(value, 64)
	case "MinTopUp":
		operation_setting.MinTopUp, _ = strconv.Atoi(value)
	case "StripeApiSecret":
		setting.StripeApiSecret = value
	case "StripeWebhookSecret":
		setting.StripeWebhookSecret = value
	case "StripePriceId":
		setting.StripePriceId = value
	case "StripeUnitPrice":
		setting.StripeUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "StripeMinTopUp":
		setting.StripeMinTopUp, _ = strconv.Atoi(value)
	case "StripePromotionCodesEnabled":
		setting.StripePromotionCodesEnabled = value == "true"
	case "CreemApiKey":
		setting.CreemApiKey = value
	case "CreemProducts":
		setting.CreemProducts = value
	case "CreemTestMode":
		setting.CreemTestMode = value == "true"
	case "CreemWebhookSecret":
		setting.CreemWebhookSecret = value
	case "WaffoEnabled":
		setting.WaffoEnabled = value == "true"
	case "WaffoApiKey":
		setting.WaffoApiKey = value
	case "WaffoPrivateKey":
		setting.WaffoPrivateKey = value
	case "WaffoPublicCert":
		setting.WaffoPublicCert = value
	case "WaffoSandboxPublicCert":
		setting.WaffoSandboxPublicCert = value
	case "WaffoSandboxApiKey":
		setting.WaffoSandboxApiKey = value
	case "WaffoSandboxPrivateKey":
		setting.WaffoSandboxPrivateKey = value
	case "WaffoSandbox":
		setting.WaffoSandbox = value == "true"
	case "WaffoMerchantId":
		setting.WaffoMerchantId = value
	case "WaffoNotifyUrl":
		setting.WaffoNotifyUrl = value
	case "WaffoReturnUrl":
		setting.WaffoReturnUrl = value
	case "WaffoSubscriptionReturnUrl":
		setting.WaffoSubscriptionReturnUrl = value
	case "WaffoCurrency":
		setting.WaffoCurrency = value
	case "WaffoUnitPrice":
		setting.WaffoUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "WaffoMinTopUp":
		setting.WaffoMinTopUp, _ = strconv.Atoi(value)
	case "WaffoPancakeMerchantID":
		setting.WaffoPancakeMerchantID = value
	case "WaffoPancakePrivateKey":
		setting.WaffoPancakePrivateKey = value
	case "WaffoPancakeReturnURL":
		setting.WaffoPancakeReturnURL = value
	case "WaffoPancakeStoreID":
		setting.WaffoPancakeStoreID = value
	case "WaffoPancakeProductID":
		setting.WaffoPancakeProductID = value
	case "WaffoPancakeUnitPrice":
		setting.WaffoPancakeUnitPrice, _ = strconv.ParseFloat(value, 64)
	case "WaffoPancakeMinTopUp":
		setting.WaffoPancakeMinTopUp, _ = strconv.Atoi(value)
	case "TopupGroupRatio":
		err = common.UpdateTopupGroupRatioByJSONString(value)
	case "GitHubClientId":
		common.GitHubClientId = value
	case "GitHubClientSecret":
		common.GitHubClientSecret = value
	case "LinuxDOClientId":
		common.LinuxDOClientId = value
	case "LinuxDOClientSecret":
		common.LinuxDOClientSecret = value
	case "LinuxDOMinimumTrustLevel":
		common.LinuxDOMinimumTrustLevel, _ = strconv.Atoi(value)
	case "Footer":
		common.Footer = value
	case "SystemName":
		common.SystemName = value
	case "Logo":
		common.Logo = value
	case "SeoDescription":
		common.SeoDescription = value
	case "SeoKeywords":
		common.SeoKeywords = value
	case "WeChatServerAddress":
		common.WeChatServerAddress = value
	case "WeChatServerToken":
		common.WeChatServerToken = value
	case "WeChatAccountQRCodeImageURL":
		common.WeChatAccountQRCodeImageURL = value
	case "TelegramBotToken":
		common.TelegramBotToken = value
	case "TelegramBotName":
		common.TelegramBotName = value
	case "TurnstileSiteKey":
		common.TurnstileSiteKey = value
	case "TurnstileSecretKey":
		common.TurnstileSecretKey = value
	case "CaptchaProvider":
		common.CaptchaProvider = value
	case "GeetestCaptchaId":
		common.GeetestCaptchaId = value
	case "GeetestCaptchaKey":
		common.GeetestCaptchaKey = value
	case "TencentCaptchaAppId":
		common.TencentCaptchaAppId = value
	case "TencentCaptchaAppSecretKey":
		common.TencentCaptchaAppSecretKey = value
	case "TencentCloudSecretId":
		common.TencentCloudSecretId = value
	case "TencentCloudSecretKey":
		common.TencentCloudSecretKey = value
	case "QuotaForNewUser":
		common.QuotaForNewUser, _ = strconv.Atoi(value)
	case "QuotaForInviter":
		common.QuotaForInviter, _ = strconv.Atoi(value)
	case "QuotaForInvitee":
		common.QuotaForInvitee, _ = strconv.Atoi(value)
	case "AffRechargeCommissionPercent":
		if v, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
			if v < 0 {
				v = 0
			} else if v > 100 {
				v = 100
			}
			common.AffRechargeCommissionPercent = v
		}
	case "QuotaRemindThreshold":
		common.QuotaRemindThreshold, _ = strconv.Atoi(value)
	case "PreConsumedQuota":
		common.PreConsumedQuota, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitCount":
		setting.ModelRequestRateLimitCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitDurationMinutes":
		setting.ModelRequestRateLimitDurationMinutes, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitSuccessCount":
		setting.ModelRequestRateLimitSuccessCount, _ = strconv.Atoi(value)
	case "ModelRequestRateLimitGroup":
		err = setting.UpdateModelRequestRateLimitGroupByJSONString(value)
	case "RetryTimes":
		common.RetryTimes, _ = strconv.Atoi(value)
	case "DataExportInterval":
		common.DataExportInterval, _ = strconv.Atoi(value)
	case "DataExportDefaultTime":
		common.DataExportDefaultTime = value
	case "ModelRatio":
		err = ratio_setting.UpdateModelRatioByJSONString(value)
	case "UserUsableGroups":
		err = setting.UpdateUserUsableGroupsByJSONString(value)
	case "CompletionRatio":
		err = ratio_setting.UpdateCompletionRatioByJSONString(value)
	case "ModelPrice":
		err = ratio_setting.UpdateModelPriceByJSONString(value)
	case "CacheRatio":
		err = ratio_setting.UpdateCacheRatioByJSONString(value)
	case "CreateCacheRatio":
		err = ratio_setting.UpdateCreateCacheRatioByJSONString(value)
	case "ImageRatio":
		err = ratio_setting.UpdateImageRatioByJSONString(value)
	case "AudioRatio":
		err = ratio_setting.UpdateAudioRatioByJSONString(value)
	case "AudioCompletionRatio":
		err = ratio_setting.UpdateAudioCompletionRatioByJSONString(value)
	case "TopUpLink":
		common.TopUpLink = value
	//case "ChatLink":
	//	common.ChatLink = value
	//case "ChatLink2":
	//	common.ChatLink2 = value
	case "ChannelDisableThreshold":
		common.ChannelDisableThreshold, _ = strconv.ParseFloat(value, 64)
	case "QuotaPerUnit":
		common.QuotaPerUnit, _ = strconv.ParseFloat(value, 64)
	case "SensitiveWords":
		setting.SensitiveWordsFromString(value)
	case "AutomaticDisableKeywords":
		operation_setting.AutomaticDisableKeywordsFromString(value)
	case "AutomaticDisableStatusCodes":
		err = operation_setting.AutomaticDisableStatusCodesFromString(value)
	case "AutomaticRetryStatusCodes":
		err = operation_setting.AutomaticRetryStatusCodesFromString(value)
	case "ErrorOverrideGlobalMessage":
		operation_setting.ErrorOverrideGlobalMessage = value
	case "ErrorOverrideKeywords":
		operation_setting.ErrorOverrideKeywordsFromString(value)
	case "StreamCacheQueueLength":
		setting.StreamCacheQueueLength, _ = strconv.Atoi(value)
	case "PayMethods":
		err = operation_setting.UpdatePayMethodsByJsonString(value)
	case "WaffoPayMethods":
		// WaffoPayMethods is read directly from OptionMap via setting.GetWaffoPayMethods().
		// The value is already stored in OptionMap at the top of this function (line: common.OptionMap[key] = value).
		// No additional in-memory variable to update.
	}
	return err
}

// handleConfigUpdate 处理分层配置更新，返回是否已处理
func handleConfigUpdate(key, value string) (bool, error) {
	if key == operation_setting.ToolPriceOptionKey {
		operation_setting.LoadToolPricesFromJSONString(value)
		return true, nil
	}

	parts := strings.SplitN(key, ".", 2)
	if len(parts) != 2 {
		return false, nil // 不是分层配置
	}

	configName := parts[0]
	configKey := parts[1]

	// 获取配置对象
	cfg := config.GlobalConfig.Get(configName)
	if cfg == nil {
		return false, nil // 未注册的配置
	}

	// 更新配置
	configMap := map[string]string{
		configKey: value,
	}
	if err := config.UpdateConfigFromMap(cfg, configMap); err != nil {
		return true, err
	}

	// 特定配置的后处理
	if configName == "performance_setting" {
		performance_setting.UpdateAndSync()
	} else if configName == "billing_setting" {
		InvalidatePricingCache()
		ratio_setting.InvalidateExposedDataCache()
	}

	return true, nil // 已处理
}

// validateEmailOptions accepts a complete database snapshot, including any
// pending edits. Missing options retain the default SMTP provider.
func validateEmailOptions(values map[string]string) error {
	if values["EmailProvider"] == "resend" {
		return common.ValidateResendConfiguration(values["ResendApiKey"], values["ResendFrom"])
	}
	return nil
}

func isEmailDeliveryOption(key string) bool {
	return key == "EmailProvider" || key == "ResendApiKey" || key == "ResendFrom"
}

// Publish related delivery settings together so senders cannot observe a new
// provider paired with old credentials during a bulk update or periodic reload.
func publishEmailOptions(values map[string]string) {
	common.OptionMapRWMutex.Lock()
	defer common.OptionMapRWMutex.Unlock()
	for key, value := range values {
		if isEmailDeliveryOption(key) {
			common.OptionMap[key] = value
		}
	}
}
