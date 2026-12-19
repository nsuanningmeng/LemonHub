package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type Token struct {
	Id                 int            `json:"id"`
	SiteId             int            `json:"site_id" gorm:"type:int;default:0;index"` // white-label sub-site (0 = main site)
	UserId             int            `json:"user_id" gorm:"index"`
	Key                string         `json:"key" gorm:"type:varchar(128);uniqueIndex"`
	Status             int            `json:"status" gorm:"default:1"`
	Name               string         `json:"name" gorm:"index" `
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	AccessedTime       int64          `json:"accessed_time" gorm:"bigint"`
	ExpiredTime        int64          `json:"expired_time" gorm:"bigint;default:-1"` // -1 means never expired
	RemainQuota        int            `json:"remain_quota" gorm:"default:0"`
	UnlimitedQuota     bool           `json:"unlimited_quota"`
	ModelLimitsEnabled bool           `json:"model_limits_enabled"`
	ModelLimits        string         `json:"model_limits" gorm:"type:text"`
	AllowIps           *string        `json:"allow_ips" gorm:"default:''"`
	UsedQuota          int            `json:"used_quota" gorm:"default:0"` // used quota
	Group              string         `json:"group" gorm:"default:''"`
	CrossGroupRetry    bool           `json:"cross_group_retry"` // 跨分组重试，仅auto分组有效
	AutoGroups         string         `json:"-" gorm:"type:text"`
	DeletedAt          gorm.DeletedAt `gorm:"index"`
	CacheExpiresAt     int64          `json:"-" gorm:"-"`
	CacheMAC           string         `json:"-" gorm:"-"`
}

func (token *Token) GetAutoGroups() ([]string, error) {
	if token.AutoGroups == "" {
		return nil, nil
	}
	var groups []string
	if err := common.UnmarshalJsonStr(token.AutoGroups, &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func (token *Token) SetAutoGroups(groups []string) error {
	if len(groups) == 0 {
		token.AutoGroups = ""
		return nil
	}
	data, err := common.Marshal(groups)
	if err != nil {
		return err
	}
	token.AutoGroups = string(data)
	return nil
}

func (token *Token) Clean() {
	token.Key = ""
}

func MaskTokenKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= 4 {
		return strings.Repeat("*", len(key))
	}
	if len(key) <= 8 {
		return key[:2] + "****" + key[len(key)-2:]
	}
	return key[:4] + "**********" + key[len(key)-4:]
}

func (token *Token) GetFullKey() string {
	return token.Key
}

func (token *Token) GetMaskedKey() string {
	return MaskTokenKey(token.Key)
}

func (token *Token) GetIpLimits() []string {
	// delete empty spaces
	//split with \n
	ipLimits := make([]string, 0)
	if token.AllowIps == nil {
		return ipLimits
	}
	cleanIps := strings.ReplaceAll(*token.AllowIps, " ", "")
	if cleanIps == "" {
		return ipLimits
	}
	ips := strings.Split(cleanIps, "\n")
	for _, ip := range ips {
		ip = strings.TrimSpace(ip)
		ip = strings.ReplaceAll(ip, ",", "")
		if ip != "" {
			ipLimits = append(ipLimits, ip)
		}
	}
	return ipLimits
}

// GetGroups 解析令牌的逗号分隔有序分组列表（去空格、去重、保序）。
// 空分组返回 nil。单分组令牌返回单元素切片，与旧行为完全兼容。
func (token *Token) GetGroups() []string {
	if token.Group == "" {
		return nil
	}
	parts := strings.Split(strings.Trim(token.Group, ","), ",")
	groups := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, p := range parts {
		g := strings.TrimSpace(p)
		if g == "" || seen[g] {
			continue
		}
		seen[g] = true
		groups = append(groups, g)
	}
	return groups
}

// NormalizeGroupString 清洗入库的分组字符串（trim/去空/去重/保序后用 "," 重新拼接）。
func NormalizeGroupString(s string) string {
	t := &Token{Group: s}
	return strings.Join(t.GetGroups(), ",")
}

// EffectiveStatus reports current availability without overwriting stored enable/disable intent.
// Legacy system-disabled states remain disabled until an explicit enable operation.
func (token *Token) EffectiveStatus(now int64) int {
	if token.Status != common.TokenStatusEnabled {
		return token.Status
	}
	if token.ExpiredTime != -1 && token.ExpiredTime < now {
		return common.TokenStatusExpired
	}
	if !token.UnlimitedQuota && token.RemainQuota <= 0 {
		return common.TokenStatusExhausted
	}
	return common.TokenStatusEnabled
}

// TokenStatusFilter shares one time boundary between page rows, totals and response status.
// A zero Status means no availability filter.
type TokenStatusFilter struct {
	Status int
	Now    int64
}

func applyTokenStatusFilter(query *gorm.DB, filters []TokenStatusFilter) *gorm.DB {
	if len(filters) == 0 || filters[0].Status == 0 {
		return query
	}
	filter := filters[0]
	// Nullable legacy fields scan into Go zero values; SQL must use the same semantics.
	switch filter.Status {
	case common.TokenStatusEnabled:
		return query.Where("status = ? AND (COALESCE(expired_time, 0) = -1 OR COALESCE(expired_time, 0) >= ?) AND (unlimited_quota = ? OR remain_quota > 0)", common.TokenStatusEnabled, filter.Now, true)
	case common.TokenStatusDisabled:
		return query.Where("status = ?", common.TokenStatusDisabled)
	case common.TokenStatusExpired:
		return query.Where("(status = ? OR (status = ? AND COALESCE(expired_time, 0) != -1 AND COALESCE(expired_time, 0) < ?))", common.TokenStatusExpired, common.TokenStatusEnabled, filter.Now)
	case common.TokenStatusExhausted:
		return query.Where("(status = ? OR (status = ? AND (COALESCE(expired_time, 0) = -1 OR COALESCE(expired_time, 0) >= ?) AND (unlimited_quota = ? OR unlimited_quota IS NULL) AND (remain_quota <= 0 OR remain_quota IS NULL)))", common.TokenStatusExhausted, common.TokenStatusEnabled, filter.Now, false)
	default:
		return query.Where("1 = 0")
	}
}

func GetAllUserTokens(userId int, startIdx int, num int, filters ...TokenStatusFilter) ([]*Token, error) {
	var tokens []*Token
	var err error
	err = applyTokenStatusFilter(DB.Where("user_id = ?", userId), filters).Order("id desc").Limit(num).Offset(startIdx).Find(&tokens).Error
	return tokens, err
}

// sanitizeLikePattern 校验并清洗用户输入的 LIKE 搜索模式。
// 规则：
//  1. 转义 ! 和 _（使用 ! 作为 ESCAPE 字符，兼容 MySQL/PostgreSQL/SQLite）
//  2. 连续的 % 合并为单个 %
//  3. 最多允许 2 个 %
//  4. 含 % 时（模糊搜索），去掉 % 后关键词长度必须 >= 2
//  5. 不含 % 时按精确匹配
func sanitizeLikePattern(input string) (string, error) {
	// 1. 先转义 ESCAPE 字符 ! 自身，再转义 _
	//    使用 ! 而非 \ 作为 ESCAPE 字符，避免 MySQL 中反斜杠的字符串转义问题
	input = strings.ReplaceAll(input, "!", "!!")
	input = strings.ReplaceAll(input, `_`, `!_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}

	// 5. 无 % 时，精确全匹配
	return input, nil
}

func validateLikePattern(input string) error {
	// 1. 连续的 % 直接拒绝
	if strings.Contains(input, "%%") {
		return errors.New("搜索模式中不允许包含连续的 % 通配符")
	}

	// 2. 统计 % 数量，不得超过 2
	count := strings.Count(input, "%")
	if count > 2 {
		return errors.New("搜索模式中最多允许包含 2 个 % 通配符")
	}

	// 3. 含 % 时，去掉 % 后关键词长度必须 >= 2
	if count > 0 {
		stripped := strings.ReplaceAll(input, "%", "")
		if len(stripped) < 2 {
			return errors.New("使用模糊搜索时，关键词长度至少为 2 个字符")
		}
	}

	return nil
}

const searchHardLimit = 100

func SearchUserTokens(userId int, keyword string, token string, offset int, limit int, filters ...TokenStatusFilter) (tokens []*Token, total int64, err error) {
	if ContainsMCPAuthSecret(token) {
		return []*Token{}, 0, nil
	}
	// model 层强制截断
	if limit <= 0 || limit > searchHardLimit {
		limit = searchHardLimit
	}
	if offset < 0 {
		offset = 0
	}

	if token != "" {
		token = strings.TrimPrefix(token, "sk-")
	}

	// 超量用户（令牌数超过上限）只允许精确搜索，禁止模糊搜索
	maxTokens := operation_setting.GetMaxUserTokens()
	hasFuzzy := strings.Contains(keyword, "%") || strings.Contains(token, "%")
	if hasFuzzy {
		count, err := CountUserTokens(userId)
		if err != nil {
			common.SysLog("failed to count user tokens: " + err.Error())
			return nil, 0, errors.New("获取令牌数量失败")
		}
		if int(count) > maxTokens {
			return nil, 0, errors.New("令牌数量超过上限，仅允许精确搜索，请勿使用 % 通配符")
		}
	}

	baseQuery := applyTokenStatusFilter(DB.Model(&Token{}).Where("user_id = ?", userId), filters)

	// 非空才加 LIKE 条件，空则跳过（不过滤该字段）
	if keyword != "" {
		keywordPattern, err := sanitizeLikePattern(keyword)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where("name LIKE ? ESCAPE '!'", keywordPattern)
	}
	if token != "" {
		tokenPattern, err := sanitizeLikePattern(token)
		if err != nil {
			return nil, 0, err
		}
		baseQuery = baseQuery.Where(commonKeyCol+" LIKE ? ESCAPE '!'", tokenPattern)
	}

	// 先查匹配总数（用于分页，受 maxTokens 上限保护，避免全表 COUNT）
	err = baseQuery.Limit(maxTokens).Count(&total).Error
	if err != nil {
		common.SysError("failed to count search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}

	// 再分页查数据
	err = baseQuery.Order("id desc").Offset(offset).Limit(limit).Find(&tokens).Error
	if err != nil {
		common.SysError("failed to search tokens: " + err.Error())
		return nil, 0, errors.New("搜索令牌失败")
	}
	return tokens, total, nil
}

func ValidateUserToken(key string) (token *Token, err error) {
	if key == "" {
		return nil, ErrTokenNotProvided
	}
	if ContainsMCPAuthSecret(key) {
		return nil, ErrTokenInvalid
	}
	token, err = GetTokenByKey(key, false)
	if err == nil {
		if token.Status == common.TokenStatusExhausted ||
			token.Status == common.TokenStatusExpired ||
			token.Status != common.TokenStatusEnabled {
			return token, ErrTokenInvalid
		}
		if token.ExpiredTime != -1 && token.ExpiredTime < common.GetTimestamp() {
			return token, ErrTokenInvalid
		}
		if !token.UnlimitedQuota && token.RemainQuota <= 0 {
			return token, ErrTokenInvalid
		}
		return token, nil
	}
	common.SysLog("ValidateUserToken: failed to get token: " + err.Error())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrTokenInvalid
	}
	return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
}

func GetTokenByIds(id int, userId int) (*Token, error) {
	if id == 0 || userId == 0 {
		return nil, errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	var err error = nil
	err = DB.First(&token, "id = ? and user_id = ?", id, userId).Error
	return &token, err
}

func GetTokenById(id int) (*Token, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	token := Token{Id: id}
	var err error = nil
	err = DB.First(&token, "id = ?", id).Error
	return &token, err
}

func GetTokenByKey(key string, fromDB bool) (token *Token, err error) {
	return afterQuotaSettlement(0, key, func() (*Token, error) { return getTokenByKey(key, fromDB) })
}

func getTokenByKey(key string, fromDB bool) (token *Token, err error) {
	if ContainsMCPAuthSecret(key) {
		return nil, gorm.ErrRecordNotFound
	}
	if common.RedisEnabled {
		if err := resolveTaskBillingTokenQuotaFences(key, 0); err != nil {
			return nil, err
		}
	}
	if !fromDB && common.RedisEnabled {
		// Try Redis first
		token, err := cacheGetTokenByKey(key)
		if err == nil || errors.Is(err, errQuotaMutationPending) {
			return token, err
		}
		// Don't return error - fall through to DB
	}
	// Use the cache server's clock at both ends of the database read. A
	// stalled reader must not re-enable a key after its mutation fences expire.
	var snapshotAt time.Time
	if common.RedisEnabled {
		snapshotAt, err = common.RDB.Time(context.Background()).Result()
		if err != nil {
			return nil, ErrQuotaCacheUnavailable
		}
	}
	token = &Token{}
	if err = DB.Session(&gorm.Session{Logger: logger.Discard}).Where(commonKeyCol+" = ?", key).First(token).Error; err != nil {
		return nil, err
	}
	// Account credentials are byte-exact even when the database uses a
	// case-insensitive collation. Never populate Redis from an inexact match.
	if token.Key != key {
		return nil, gorm.ErrRecordNotFound
	}
	if common.RedisEnabled {
		// Repair preserves live quota counters. An authenticated read must use
		// those counters even on the first request after a cache repair.
		if initialized, cacheErr := cacheInitToken(*token, snapshotAt); cacheErr != nil {
			return nil, fmt.Errorf("%w: could not verify token cache", ErrQuotaCacheUnavailable)
		} else if initialized == tokenCacheQuotaFenced {
			return nil, errQuotaMutationPending
		} else if initialized == tokenCacheEditRecoveryNeeded {
			if err := recoverTokenEditFence(token); err != nil {
				return nil, err
			}
			// Recovery can wait for a newer SQL state. Discard this snapshot.
			return nil, ErrQuotaCacheUnavailable
		} else if initialized == tokenCacheSnapshotExpired || initialized == tokenCacheEditInProgress {
			return nil, ErrQuotaCacheUnavailable
		} else if !fromDB && initialized == 2 {
			return cacheGetTokenByKey(key)
		}
	}
	return token, nil
}

func (token *Token) Insert() error {
	var err error
	err = DB.Create(token).Error
	return err
}

var ErrUserTokenLimit = errors.New("account API key limit reached")
var ErrTokenUpdateCacheUnconfirmed = errors.New("API key settings were saved but their cache refresh could not be confirmed; read the current state")
var ErrTokenQuotaChanged = errors.New("API key balance changed")

// writeOwnedTokenFields saves only validated metadata on the locked target.
// A caller can paste a secret into a name or restriction; prevent failed
// writes and debug traces from reflecting these parameters.
func writeOwnedTokenFields(tx *gorm.DB, id, owner int, token *Token, fields []string) error {
	err := tx.Session(&gorm.Session{Logger: logger.Discard}).Model(&Token{}).
		Where("id = ? AND user_id = ?", id, owner).Select(fields).Updates(token).Error
	if err != nil {
		return ErrDatabase
	}
	return nil
}

// The MCP and dashboard create paths both serialize per-owner limits on the
// same account row. Insert only after all validation and permission checks.
func insertOwnedTokenLocked(tx *gorm.DB, token *Token) error {
	var count int64
	if err := tx.Model(&Token{}).Where("user_id = ?", token.UserId).Count(&count).Error; err != nil {
		return err
	}
	if count >= int64(operation_setting.GetMaxUserTokens()) {
		return ErrUserTokenLimit
	}
	// The generated relay secret is bound to this INSERT. Hide driver values
	// from both verbose SQL logging and errors returned to callers.
	if err := tx.Session(&gorm.Session{Logger: logger.Discard}).Create(token).Error; err != nil {
		return ErrDatabase
	}
	return nil
}

func CreateOwnedToken(ctx context.Context, token *Token) error {
	if token == nil || token.UserId <= 0 {
		return ErrTokenInvalid
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&User{}).Where("id = ?", token.UserId).UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
				return err
			}
		}
		var owner User
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND status = ?", token.UserId, common.UserStatusEnabled).Take(&owner).Error; err != nil {
			return err
		}
		return insertOwnedTokenLocked(tx, token)
	})
}

// UpdateOwnedToken edits a current, owner-bound token snapshot and persists
// only the columns selected by the dashboard operation.
func UpdateOwnedToken(ctx context.Context, id, owner int, edit func(*Token) ([]string, error)) (*Token, error) {
	if id <= 0 || owner <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var current Token
	err := updateTokenMetadata(ctx, func(tx *gorm.DB, fence func(*Token) error) error {
		query := tx.Model(&Token{}).Where("id = ? AND user_id = ?", id, owner)
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// Acquire the SQLite writer lock before checking eligibility or balance.
			if err := query.Session(&gorm.Session{}).UpdateColumn("status", gorm.Expr("status")).Error; err != nil {
				return err
			}
		}
		if err := lockForUpdate(query).Take(&current).Error; err != nil {
			return err
		}
		previous := current
		fields, err := edit(&current)
		if err != nil {
			return err
		}
		if err := fence(&previous); err != nil {
			return err
		}
		return writeOwnedTokenFields(tx, id, owner, &current, fields)
	})
	if err != nil {
		return nil, err
	}
	return &current, nil
}

func (token *Token) Update() (err error) {
	// 写库前失效缓存并设置 fence，防止并发读者把过期快照重新写回缓存。
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		return fmt.Errorf("failed to invalidate token cache before update: %w", cacheErr)
	}
	return DB.Model(token).Select("name", "status", "expired_time", "remain_quota", "unlimited_quota",
		"model_limits_enabled", "model_limits", "allow_ips", "group", "cross_group_retry", "auto_groups").Updates(token).Error
}

func (token *Token) SelectUpdate() (err error) {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		return fmt.Errorf("failed to invalidate token cache before status update: %w", cacheErr)
	}
	// This can update zero values
	return DB.Model(token).Select("accessed_time", "status").Updates(token).Error
}

func (token *Token) Delete() (err error) {
	if cacheErr := invalidateTokenCacheForMutation(token.Key); cacheErr != nil {
		return fmt.Errorf("failed to invalidate token cache before delete: %w", cacheErr)
	}
	return DB.Delete(token).Error
}

func (token *Token) IsModelLimitsEnabled() bool {
	return token.ModelLimitsEnabled
}

func (token *Token) GetModelLimits() []string {
	if token.ModelLimits == "" {
		return []string{}
	}
	return strings.Split(token.ModelLimits, ",")
}

func (token *Token) GetModelLimitsMap() map[string]bool {
	limits := token.GetModelLimits()
	limitsMap := make(map[string]bool)
	for _, limit := range limits {
		limitsMap[limit] = true
	}
	return limitsMap
}

func DisableModelLimits(tokenId int) error {
	token, err := GetTokenById(tokenId)
	if err != nil {
		return err
	}
	token.ModelLimitsEnabled = false
	token.ModelLimits = ""
	return token.Update()
}

func DeleteTokenById(id int, userId int) (err error) {
	// Why we need userId here? In case user want to delete other's token.
	if id == 0 || userId == 0 {
		return errors.New("id 或 userId 为空！")
	}
	token := Token{Id: id, UserId: userId}
	err = DB.Where(token).First(&token).Error
	if err != nil {
		return err
	}
	return token.Delete()
}

func IncreaseTokenQuota(tokenId int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	return applyTokenQuotaDelta(tokenId, key, quota)
}

func increaseTokenQuota(db *gorm.DB, id int, quota int) (err error) {
	err = db.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota + ?", quota),
			"used_quota":    gorm.Expr("used_quota - ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

func DecreaseTokenQuota(id int, key string, quota int) (err error) {
	if quota < 0 {
		return errors.New("quota 不能为负数！")
	}
	return applyTokenQuotaDelta(id, key, -quota)
}

func decreaseTokenQuota(id int, quota int) (err error) {
	err = DB.Model(&Token{}).Where("id = ?", id).Updates(
		map[string]interface{}{
			"remain_quota":  gorm.Expr("remain_quota - ?", quota),
			"used_quota":    gorm.Expr("used_quota + ?", quota),
			"accessed_time": common.GetTimestamp(),
		},
	).Error
	return err
}

// CountUserTokens returns total number of tokens for the given user, used for pagination
func CountUserTokens(userId int, filters ...TokenStatusFilter) (int64, error) {
	var total int64
	err := applyTokenStatusFilter(DB.Model(&Token{}).Where("user_id = ?", userId), filters).Count(&total).Error
	return total, err
}

// BatchDeleteTokens 删除指定用户的一组令牌，返回成功删除数量
func BatchDeleteTokens(ids []int, userId int) (int, error) {
	if len(ids) == 0 {
		return 0, errors.New("ids 不能为空！")
	}

	tx := DB.Begin()

	var tokens []Token
	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Find(&tokens).Error; err != nil {
		tx.Rollback()
		return 0, err
	}
	if err := invalidateTokensCache(tokens); err != nil {
		tx.Rollback()
		return 0, fmt.Errorf("failed to invalidate token cache before batch delete: %w", err)
	}

	if err := tx.Where("user_id = ? AND id IN (?)", userId, ids).Delete(&Token{}).Error; err != nil {
		tx.Rollback()
		return 0, err
	}

	if err := tx.Commit().Error; err != nil {
		return 0, err
	}

	return len(tokens), nil
}

func GetTokenKeysByIds(ids []int, userId int) ([]Token, error) {
	var tokens []Token
	err := DB.Select("id", commonKeyCol).
		Where("user_id = ? AND id IN (?)", userId, ids).
		Find(&tokens).Error
	return tokens, err
}

// InvalidateUserTokensCache 清理指定用户所有令牌在 Redis 中的缓存，
// 配合 InvalidateUserCache 使用，可在用户被禁用/删除时立即阻断其令牌的请求。
// 下一次请求将从数据库重新加载令牌及用户状态，从而立即识别出被禁用的用户。
func InvalidateUserTokensCache(userId int) error {
	if !common.RedisEnabled {
		return nil
	}
	if userId <= 0 {
		return errors.New("userId 无效")
	}
	var tokens []Token
	if err := DB.Unscoped().
		Select("id", commonKeyCol).
		Where("user_id = ?", userId).
		Find(&tokens).Error; err != nil {
		return err
	}
	return invalidateTokensCache(tokens)
}

func invalidateTokensCache(tokens []Token) error {
	if !common.RedisEnabled {
		return nil
	}
	var firstErr error
	for _, t := range tokens {
		if t.Key == "" {
			continue
		}
		if err := invalidateTokenCacheForMutation(t.Key); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
