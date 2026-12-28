package controller

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type tokenAutoGroupsInput struct {
	Set    bool
	Groups []string
}

func (input *tokenAutoGroupsInput) UnmarshalJSON(data []byte) error {
	input.Set = true
	if strings.TrimSpace(string(data)) == "null" {
		input.Groups = nil
		return nil
	}
	return common.Unmarshal(data, &input.Groups)
}

type tokenRequest struct {
	ExpectedRemainQuota *int `json:"expected_remain_quota"`
	model.Token
	AutoGroups tokenAutoGroupsInput `json:"auto_groups"`
}

type tokenResponse struct {
	*model.Token
	AutoGroups      []string `json:"auto_groups"`
	EffectiveStatus int      `json:"effective_status"`
}

func buildMaskedTokenResponse(token *model.Token) *tokenResponse {
	return buildMaskedTokenResponseAt(token, common.GetTimestamp())
}

func buildMaskedTokenResponseAt(token *model.Token, now int64) *tokenResponse {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	autoGroups, err := token.GetAutoGroups()
	if err != nil {
		common.SysError(fmt.Sprintf("failed to parse auto groups for token %d: %v", token.Id, err))
		autoGroups = nil
	}
	if len(autoGroups) == 0 {
		autoGroups = nil
	}
	return &tokenResponse{Token: &maskedToken, AutoGroups: autoGroups, EffectiveStatus: token.EffectiveStatus(now)}
}

func buildMaskedTokenResponses(tokens []*model.Token, now int64) []*tokenResponse {
	maskedTokens := make([]*tokenResponse, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponseAt(token, now))
	}
	return maskedTokens
}

func getTokenRequestUserGroup(c *gin.Context) (string, error) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	if userGroup == "" {
		userGroup = c.GetString("group")
	}
	if userGroup != "" && ratio_setting.ContainsGroupRatio(userGroup) {
		return userGroup, nil
	}
	// Authentication may have run before a concurrent rename.
	return model.GetUserGroup(c.GetInt("id"), true)
}

func setTokenAutoGroups(c *gin.Context, token *model.Token, groups []string) bool {
	if len(groups) == 0 {
		if err := token.SetAutoGroups(nil); err != nil {
			common.ApiError(c, err)
			return false
		}
		return true
	}

	maxCount := setting.GetMaxTokenAutoGroups()
	if len(groups) > maxCount {
		common.ApiErrorI18n(c, i18n.MsgTokenAutoGroupsTooMany, map[string]any{"Max": maxCount})
		return false
	}

	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	seen := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if _, ok := seen[group]; ok {
			common.ApiErrorI18n(c, i18n.MsgTokenAutoGroupsDuplicate, map[string]any{"Group": group})
			return false
		}
		seen[group] = struct{}{}
		if !service.IsUserSelectableGroup(userGroup, group) {
			common.ApiErrorI18n(c, i18n.MsgTokenAutoGroupsInvalid, map[string]any{"Group": group})
			return false
		}
	}

	if err := token.SetAutoGroups(groups); err != nil {
		common.ApiError(c, err)
		return false
	}
	return true
}

func getTokenStatusFilter(c *gin.Context) (model.TokenStatusFilter, bool) {
	filter := model.TokenStatusFilter{Now: common.GetTimestamp()}
	values, exists := c.Request.URL.Query()["status"]
	if !exists {
		return filter, true
	}
	if len(values) != 1 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return filter, false
	}
	status, err := strconv.Atoi(values[0])
	if err != nil || status < common.TokenStatusEnabled || status > common.TokenStatusExhausted {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return filter, false
	}
	filter.Status = status
	return filter, true
}

func GetAllTokens(c *gin.Context) {
	filter, ok := getTokenStatusFilter(c)
	if !ok {
		return
	}
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, err := model.CountUserTokens(userId, filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens, filter.Now))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	filter, ok := getTokenStatusFilter(c)
	if !ok {
		return
	}
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), filter)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens, filter.Now))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenAutoGroups(c *gin.Context) {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"groups":          service.GetUserAutoGroup(userGroup),
		"max_count":       setting.GetMaxTokenAutoGroups(),
		"max_user_tokens": operation_setting.GetMaxUserTokens(),
	})
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError("failed to get token by key: " + err.Error())
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data": gin.H{
			"object":               "token_usage",
			"name":                 token.Name,
			"total_granted":        token.RemainQuota + token.UsedQuota,
			"total_used":           token.UsedQuota,
			"total_available":      token.RemainQuota,
			"unlimited_quota":      token.UnlimitedQuota,
			"model_limits":         token.GetModelLimitsMap(),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"expires_at":           expiredAt,
		},
	})
}

const (
	// maxTokenGroups 限制单个令牌可绑定的分组数量上限。
	// 多分组失败转移会让总尝试次数变为 分组数 × (RetryTimes+1)，需有界以避免请求放大。
	maxTokenGroups = 8

	// maxTokenQuotaAmount is the historical business limit expressed in the
	// base currency before it is converted into internal quota units.
	maxTokenQuotaAmount = 1_000_000_000
)

func validateTokenQuota(c *gin.Context, token *model.Token) bool {
	if token.UnlimitedQuota {
		return true
	}
	if token.RemainQuota < 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
		return false
	}

	maxQuotaValue := tokenQuotaLimit()

	if decimal.NewFromInt(int64(token.RemainQuota)).GreaterThan(maxQuotaValue) {
		common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{
			"Max": maxQuotaValue.String(),
		})
		return false
	}
	return true
}

func tokenQuotaLimit() decimal.Decimal {
	maxQuotaValue := decimal.NewFromInt(int64(^uint(0) >> 1))
	switch {
	case math.IsNaN(common.QuotaPerUnit), math.IsInf(common.QuotaPerUnit, -1), common.QuotaPerUnit <= 0:
		maxQuotaValue = decimal.Zero
	case !math.IsInf(common.QuotaPerUnit, 1):
		configuredLimit := decimal.NewFromInt(maxTokenQuotaAmount).
			Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Truncate(0)
		if configuredLimit.LessThan(maxQuotaValue) {
			maxQuotaValue = configuredLimit
		}
	}

	return maxQuotaValue
}

// validateTokenGroups requires an explicit group selection and bounds retry fan-out.
func validateTokenGroups(c *gin.Context, token *model.Token) bool {
	userGroup, err := getTokenRequestUserGroup(c)
	if err != nil {
		common.ApiError(c, err)
		return false
	}
	return validateTokenGroupSelection(c, token, userGroup)
}

func validateTokenGroupSelection(c *gin.Context, token *model.Token, userGroup string) bool {
	groups := token.GetGroups()
	if len(groups) == 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenGroupRequired)
		return false
	}
	if len(groups) > maxTokenGroups {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("分组数量不能超过 %d 个", maxTokenGroups),
		})
		return false
	}
	for _, group := range groups {
		// Auto expands through the existing per-user permission filter at relay time.
		if group != "auto" && !service.IsUserSelectableGroup(userGroup, group) {
			common.ApiErrorI18n(c, i18n.MsgDistributorGroupAccessDenied)
			return false
		}
	}
	token.Group = strings.Join(groups, ",")
	return true
}

func AddToken(c *gin.Context) {
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if !validateTokenQuota(c, &token) {
		return
	}
	groupWriteMu.RLock()
	defer groupWriteMu.RUnlock()
	if !validateTokenGroups(c, &token) {
		return
	}
	if token.Group == "auto" {
		if !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	} else {
		token.CrossGroupRetry = false
		_ = token.SetAutoGroups(nil)
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
		common.SysLog("failed to generate token key: " + err.Error())
		return
	}
	cleanToken := model.Token{
		SiteId:             middleware.GetRequestSiteId(c),
		UserId:             c.GetInt("id"),
		Name:               token.Name,
		Key:                key,
		CreatedTime:        common.GetTimestamp(),
		AccessedTime:       common.GetTimestamp(),
		ExpiredTime:        token.ExpiredTime,
		RemainQuota:        token.RemainQuota,
		UnlimitedQuota:     token.UnlimitedQuota,
		ModelLimitsEnabled: token.ModelLimitsEnabled,
		ModelLimits:        token.ModelLimits,
		AllowIps:           token.AllowIps,
		Group:              token.Group,
		CrossGroupRetry:    token.CrossGroupRetry,
		AutoGroups:         token.AutoGroups,
	}
	err = model.CreateOwnedToken(c.Request.Context(), &cleanToken)
	if errors.Is(err, model.ErrUserTokenLimit) {
		c.JSON(http.StatusOK, gin.H{"success": false, "message": fmt.Sprintf("已达到最大令牌数量限制 (%d)", operation_setting.GetMaxUserTokens())})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	err := model.DeleteTokenById(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenRequest{}
	err := c.ShouldBindJSON(&request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token := request.Token
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if !validateTokenQuota(c, &token) {
		return
	}
	groupWriteMu.RLock()
	defer groupWriteMu.RUnlock()
	var enablingGroup string
	if statusOnly != "" {
		if token.Status < common.TokenStatusEnabled || token.Status > common.TokenStatusExhausted {
			common.ApiErrorI18n(c, i18n.MsgInvalidParams)
			return
		}
		if token.Status == common.TokenStatusEnabled {
			enablingGroup, err = getTokenRequestUserGroup(c)
			if err != nil {
				common.ApiError(c, err)
				return
			}
		}
	} else {
		if !validateTokenGroups(c, &token) {
			return
		}
		if token.Group != "auto" {
			token.CrossGroupRetry = false
			_ = token.SetAutoGroups(nil)
		} else if request.AutoGroups.Set && !setTokenAutoGroups(c, &token, request.AutoGroups.Groups) {
			return
		}
	}
	cleanToken, err := model.UpdateOwnedToken(c.Request.Context(), token.Id, userId, func(stored *model.Token) ([]string, error) {
		if statusOnly != "" {
			if token.Status == common.TokenStatusEnabled {
				if stored.ExpiredTime != -1 && stored.ExpiredTime < common.GetTimestamp() {
					common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
					return nil, model.ErrTokenInvalid
				}
				if stored.RemainQuota <= 0 && !stored.UnlimitedQuota {
					common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
					return nil, model.ErrTokenInvalid
				}
				check := *stored
				if !validateTokenGroupSelection(c, &check, enablingGroup) {
					return nil, model.ErrTokenInvalid
				}
			}
			stored.Status = token.Status
			return []string{"status"}, nil
		}
		fields := []string{"name", "expired_time", "unlimited_quota", "model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry"}
		switchingToFinite := stored.UnlimitedQuota && !token.UnlimitedQuota
		if expected := request.ExpectedRemainQuota; expected == nil || token.RemainQuota != *expected || switchingToFinite {
			if expected != nil && stored.RemainQuota != *expected {
				return nil, model.ErrTokenQuotaChanged
			}
			stored.RemainQuota = token.RemainQuota
			fields = append(fields, "remain_quota")
		}
		stored.Name = token.Name
		stored.ExpiredTime = token.ExpiredTime
		stored.UnlimitedQuota = token.UnlimitedQuota
		stored.ModelLimitsEnabled = token.ModelLimitsEnabled
		stored.ModelLimits = token.ModelLimits
		stored.AllowIps = token.AllowIps
		stored.Group = token.Group
		stored.CrossGroupRetry = token.CrossGroupRetry
		if token.Group != "auto" || request.AutoGroups.Set {
			stored.AutoGroups = token.AutoGroups
			fields = append(fields, "auto_groups")
		}
		return fields, nil
	})
	if err != nil {
		if c.Writer.Written() {
			return
		}
		if errors.Is(err, model.ErrTokenUpdateCacheUnconfirmed) {
			c.JSON(http.StatusOK, gin.H{"success": false, "code": i18n.MsgTokenCacheUnconfirmed, "message": common.TranslateMessage(c, i18n.MsgTokenCacheUnconfirmed)})
			return
		}
		if errors.Is(err, model.ErrTokenQuotaChanged) {
			c.JSON(http.StatusOK, gin.H{"success": false, "code": i18n.MsgTokenQuotaConflict, "message": common.TranslateMessage(c, i18n.MsgTokenQuotaConflict)})
			return
		}
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
	}
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
