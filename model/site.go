package model

import (
	"errors"
	"net"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

// Site represents a white-label sub-site (tenant). Id 0 is reserved for the main
// site and is never persisted as an actual row.
//
// Amounts (WalletBalance, WalletWarnThreshold) are stored as integers in 厘
// (0.001 CNY) — never floats. DiscountRate is a basis-of-10000 integer where
// 10000 means no discount and 7000 means 70% (七折). Cost = face * DiscountRate / 10000.
type Site struct {
	Id                  int    `json:"id" gorm:"primaryKey"`
	Name                string `json:"name" gorm:"type:varchar(128)"`
	Logo                string `json:"logo" gorm:"type:varchar(512)"`
	Notice              string `json:"notice" gorm:"type:text"`
	Footer              string `json:"footer" gorm:"type:text"`
	HomeBadge           string `json:"home_badge" gorm:"type:varchar(255);default:''"`
	HomeTitleLine1      string `json:"home_title_line1" gorm:"type:varchar(255);default:''"`
	HomeTitleLine2      string `json:"home_title_line2" gorm:"type:varchar(255);default:''"`
	OwnerUserId         int    `json:"owner_user_id" gorm:"index"`
	Status              int    `json:"status" gorm:"type:int;default:1"`            // 1 normal, 2 disabled
	WalletBalance       int64  `json:"wallet_balance" gorm:"type:bigint;default:0"` // 厘
	DiscountRate        int    `json:"discount_rate" gorm:"type:int;default:10000"` // 万分比, 10000 = 原价
	WalletWarnThreshold int64  `json:"wallet_warn_threshold" gorm:"type:bigint;default:0"`
	// ModelPriceRate is the sub-site's per-call model price MARKUP, as a 万分比 of the platform
	// retail price (10000 = same as main retail, the default; 13000 = +30%). A sub-site may only
	// mark UP (>= 10000), never below main retail — so the platform's wholesale revenue is never
	// undercut (route A). Applied as a uniform multiplier folded into the group ratio at billing.
	ModelPriceRate int `json:"model_price_rate" gorm:"type:int;default:10000"`
	// ModelPriceRateMax is the upper cap (万分比) the MAIN admin sets for this sub-site's markup.
	// 0 means "no cap" (sub-site may set any value >= 10000). When > 0 it must be >= 10000.
	ModelPriceRateMax int    `json:"model_price_rate_max" gorm:"type:int;default:0"`
	PayConfig         string `json:"pay_config" gorm:"type:text"` // JSON, per-site payment config (used from phase 4)
	CreatedTime       int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime       int64  `json:"updated_time" gorm:"bigint"`

	// Transient fields, never persisted by GORM.
	Domains       []string `json:"domains" gorm:"-"`
	OwnerUsername string   `json:"owner_username" gorm:"-"`
}

// SiteDomain binds a domain to a sub-site. A domain belongs to at most one site
// (enforced by the unique index).
type SiteDomain struct {
	Id     int    `json:"id" gorm:"primaryKey"`
	SiteId int    `json:"site_id" gorm:"index"`
	Domain string `json:"domain" gorm:"type:varchar(255);uniqueIndex"`
}

const (
	SiteStatusNormal   = 1
	SiteStatusDisabled = 2

	// DiscountRateBase is the denominator for DiscountRate (万分比).
	DiscountRateBase = 10000

	// SiteScopeAll is the sentinel passed to site-aware admin query helpers to mean
	// "no site filter" (main-site admins see every sub-site). A value >= 0 restricts
	// the query to that specific site_id (0 = main site).
	SiteScopeAll = -1
	// SiteScopeDenied is the fail-closed sentinel for a scoped operator whose own site
	// could not be determined. It is filtered as `site_id = -2`, which matches no rows,
	// so a request can never widen to the main site by accident.
	SiteScopeDenied = -2
)

// ---- In-memory cache: domain -> *Site and id -> *Site ----

var (
	siteCacheMutex  sync.RWMutex
	siteDomainCache = map[string]*Site{}
	siteIdCache     = map[int]*Site{}
)

// NormalizeDomain reduces a Host header (or an admin-entered domain) to a bare,
// comparable hostname: lowercased, scheme/userinfo/path/port stripped, IPv6
// brackets and a trailing FQDN dot removed. This keeps admin-configured domains
// and incoming Host headers matching consistently.
func NormalizeDomain(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	if host == "" {
		return ""
	}
	// Strip scheme if an admin pasted a full URL (e.g. https://example.com/).
	if i := strings.Index(host, "://"); i != -1 {
		host = host[i+3:]
	}
	// Strip any path/query/fragment.
	if i := strings.IndexAny(host, "/?#"); i != -1 {
		host = host[:i]
	}
	// Strip userinfo (user:pass@host).
	if i := strings.LastIndex(host, "@"); i != -1 {
		host = host[i+1:]
	}
	// Strip port (also unwraps bracketed IPv6 with a port, e.g. [::1]:443 -> ::1).
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	// Unwrap bracketed IPv6 that had no port, then drop a trailing FQDN dot.
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	host = strings.TrimSuffix(host, ".")
	return host
}

// ReloadSiteCache rebuilds the domain/id caches from the database. Call on startup
// and after any site/domain mutation. It swaps the maps atomically.
func ReloadSiteCache() error {
	var sites []*Site
	if err := DB.Find(&sites).Error; err != nil {
		return err
	}
	var domains []SiteDomain
	if err := DB.Find(&domains).Error; err != nil {
		return err
	}

	idCache := make(map[int]*Site, len(sites))
	for _, s := range sites {
		idCache[s.Id] = s
	}
	domainCache := make(map[string]*Site, len(domains))
	for _, d := range domains {
		if s, ok := idCache[d.SiteId]; ok {
			s.Domains = append(s.Domains, d.Domain)
			domainCache[NormalizeDomain(d.Domain)] = s
		}
	}

	siteCacheMutex.Lock()
	siteDomainCache = domainCache
	siteIdCache = idCache
	siteCacheMutex.Unlock()
	return nil
}

// GetSiteByDomainCached returns the sub-site bound to a host, or nil for the main site.
func GetSiteByDomainCached(host string) *Site {
	domain := NormalizeDomain(host)
	if domain == "" {
		return nil
	}
	siteCacheMutex.RLock()
	defer siteCacheMutex.RUnlock()
	return siteDomainCache[domain]
}

// GetSiteByIdCached returns a cached *Site by id, or nil if not found / main site.
func GetSiteByIdCached(id int) *Site {
	if id == 0 {
		return nil
	}
	siteCacheMutex.RLock()
	defer siteCacheMutex.RUnlock()
	return siteIdCache[id]
}

// reloadSiteCacheSoft refreshes the domain cache after a committed mutation. The
// DB write already succeeded and is durable, so a transient reload failure is
// logged (the cache self-heals on the next mutation or restart) rather than
// surfaced as a misleading operation error to the admin.
func reloadSiteCacheSoft() {
	if err := ReloadSiteCache(); err != nil {
		common.SysError("failed to reload sub-site cache after mutation: " + err.Error())
	}
}

// ---- Persistence / CRUD ----

// fillSiteAux fills transient fields (Domains, OwnerUsername) for the given sites.
// It returns an error so callers never present an admin a "successful" response
// built on a silently-failed read.
func fillSiteAux(db *gorm.DB, sites []*Site) error {
	if len(sites) == 0 {
		return nil
	}
	siteIds := make([]int, 0, len(sites))
	ownerIds := make([]int, 0, len(sites))
	byId := make(map[int]*Site, len(sites))
	for _, s := range sites {
		s.Domains = []string{}
		siteIds = append(siteIds, s.Id)
		ownerIds = append(ownerIds, s.OwnerUserId)
		byId[s.Id] = s
	}

	var domains []SiteDomain
	if err := db.Where("site_id IN ?", siteIds).Find(&domains).Error; err != nil {
		return err
	}
	for _, d := range domains {
		if s, ok := byId[d.SiteId]; ok {
			s.Domains = append(s.Domains, d.Domain)
		}
	}

	type ownerRow struct {
		Id       int
		Username string
	}
	var owners []ownerRow
	if err := db.Model(&User{}).Select("id, username").Where("id IN ?", ownerIds).Find(&owners).Error; err != nil {
		return err
	}
	ownerMap := make(map[int]string, len(owners))
	for _, o := range owners {
		ownerMap[o.Id] = o.Username
	}
	for _, s := range sites {
		s.OwnerUsername = ownerMap[s.OwnerUserId]
	}
	return nil
}

// GetAllSites returns a page of sites ordered by id desc, with total count.
func GetAllSites(startIdx int, num int) ([]*Site, int64, error) {
	return ListSites(DB, nil, startIdx, num, false)
}

func SearchSites(keyword string, startIdx int, num int) ([]*Site, int64, error) {
	return ListSites(DB, &keyword, startIdx, num, false)
}

const siteSummaryColumns = "id, name, owner_user_id, status, wallet_balance, wallet_warn_threshold, discount_rate, model_price_rate, model_price_rate_max, created_time, updated_time"

func ListSites(db *gorm.DB, keyword *string, startIdx, num int, summaryOnly bool) ([]*Site, int64, error) {
	var sites []*Site
	var total int64
	query := db.Model(&Site{})
	if keyword != nil {
		escaped, err := sanitizeLikePattern(strings.TrimSpace(*keyword))
		if err != nil {
			return nil, 0, err
		}
		like := "%" + escaped + "%"
		sub := db.Model(&SiteDomain{}).Select("site_id").Where("domain LIKE ? ESCAPE '!'", like)
		query = query.Where("name LIKE ? ESCAPE '!' OR id IN (?)", like, sub)
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if summaryOnly {
		query = query.Select(siteSummaryColumns)
	}
	if err := query.Order("id desc").Limit(num).Offset(startIdx).Find(&sites).Error; err != nil {
		return nil, 0, err
	}
	if !summaryOnly {
		if err := fillSiteAux(db, sites); err != nil {
			return nil, 0, err
		}
	}
	return sites, total, nil
}

// GetSiteById returns a single site with transient fields populated.
func GetSiteById(id int) (*Site, error) { return ReadSite(DB, id, false) }

func ReadSite(db *gorm.DB, id int, summaryOnly bool) (*Site, error) {
	if id == 0 {
		return nil, errors.New("invalid site id")
	}
	var site Site
	query := db
	if summaryOnly {
		query = query.Select(siteSummaryColumns)
	}
	if err := query.First(&site, "id = ?", id).Error; err != nil {
		return nil, err
	}
	if !summaryOnly {
		if err := fillSiteAux(db, []*Site{&site}); err != nil {
			return nil, err
		}
	}
	return &site, nil
}

// normalizeDomains cleans a domain list: lowercases, strips ports, trims, dedupes
// while preserving order, and drops blanks.
func normalizeDomains(domains []string) []string {
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for _, d := range domains {
		n := NormalizeDomain(d)
		if n == "" {
			continue
		}
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	return out
}

// checkDomainConflict ensures none of the domains are already bound to a different site.
// excludeSiteId is the site being updated (0 when creating).
func checkDomainConflict(tx *gorm.DB, domains []string, excludeSiteId int) error {
	if len(domains) == 0 {
		return nil
	}
	var existing []SiteDomain
	if err := tx.Where("domain IN ?", domains).Find(&existing).Error; err != nil {
		return err
	}
	for _, e := range existing {
		if e.SiteId != excludeSiteId {
			return errors.New("域名已被其他子站绑定: " + e.Domain)
		}
	}
	return nil
}

// resolveOwner looks up a sub-site owner by username among MAIN-SITE accounts
// (site_id = 0). Since usernames are only unique per-site now, a global lookup would be
// ambiguous; a sub-site owner is always a main-site agent account. Platform admins/root
// are rejected — their main-site privileges must not be scoped down to a sub-site.
func resolveOwner(tx *gorm.DB, username string) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, errors.New("归属代理账号不能为空")
	}
	var user User
	// Serialize site ownership transfer with concurrent OAuth claims and with a
	// second CreateSite request for the same main-site account. Every identity
	// claim takes this same user-row lock before deriving its site scope.
	if err := lockForUpdate(tx).Where("username = ? AND site_id = ?", username, 0).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errors.New("归属代理账号不存在（须为主站账号）: " + username)
		}
		return nil, err
	}
	if user.Role >= common.RoleAdminUser {
		return nil, errors.New("归属账号不能是平台管理员")
	}
	return &user, nil
}

// CreateSite creates a sub-site and its domains atomically, then reloads the cache.
// site.Domains and site.OwnerUsername drive the domain bindings and owner resolution.
func CreateSite(site *Site) error {
	domains := normalizeDomains(site.Domains)
	if site.Name == "" {
		return errors.New("子站名称不能为空")
	}
	if len(domains) == 0 {
		return errors.New("至少需要绑定一个域名")
	}
	if site.Status != SiteStatusNormal && site.Status != SiteStatusDisabled {
		site.Status = SiteStatusNormal
	}
	if site.DiscountRate <= 0 {
		site.DiscountRate = DiscountRateBase
	}
	normalizeSiteModelPriceRate(site)

	var ownerId int
	err := DB.Transaction(func(tx *gorm.DB) error {
		owner, err := resolveOwner(tx, site.OwnerUsername)
		if err != nil {
			return err
		}
		if err := checkDomainConflict(tx, domains, 0); err != nil {
			return err
		}
		site.OwnerUserId = owner.Id
		ownerId = owner.Id
		site.CreatedTime = common.GetTimestamp()
		site.UpdatedTime = site.CreatedTime
		// Persist core row (transient Domains/OwnerUsername are gorm:"-").
		if err := tx.Create(site).Error; err != nil {
			return err
		}
		for _, d := range domains {
			if err := tx.Create(&SiteDomain{SiteId: site.Id, Domain: d}).Error; err != nil {
				return err
			}
		}
		// Promote the owner to a sub-site admin and bind their account to this sub-site,
		// so they administer it via SiteAdminAuth-gated endpoints. Role is only raised
		// (never lowered) for a common user; site_id is repointed to the new sub-site
		// (the brand-new site has no users, so the composite (site_id,username) is free).
		if _, err := IncrementUserAuthVersionWithTx(tx, owner.Id); err != nil {
			return err
		}
		ownerUpdates := map[string]interface{}{"site_id": site.Id}
		if owner.Role < common.RoleSubSiteAdmin {
			ownerUpdates["role"] = common.RoleSubSiteAdmin
		}
		if err := tx.Model(&User{}).Where("id = ?", owner.Id).Updates(ownerUpdates).Error; err != nil {
			return err
		}
		// External identities and custom OAuth lookups use the same tenant scope
		// as their owner. Moving the owner without these rows would strand login
		// ownership in the main site and allow a second account to claim it.
		if err := tx.Model(&ExternalIdentityClaim{}).Where("user_id = ?", owner.Id).
			Update("site_id", site.Id).Error; err != nil {
			return err
		}
		if err := tx.Model(&UserOAuthBinding{}).Where("user_id = ?", owner.Id).
			Update("site_id", site.Id).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := PublishUserAuthCache(ownerId); err != nil {
		return err
	}
	site.Domains = domains
	reloadSiteCacheSoft()
	return nil
}

// UpdateSite updates a site's mutable fields and (optionally) re-binds its domains.
func UpdateSite(site *Site) error {
	if site.Id == 0 {
		return errors.New("invalid site id")
	}
	domains := normalizeDomains(site.Domains)
	if len(domains) == 0 {
		return errors.New("至少需要绑定一个域名")
	}
	if site.Status != SiteStatusNormal && site.Status != SiteStatusDisabled {
		site.Status = SiteStatusNormal
	}
	if site.DiscountRate <= 0 {
		site.DiscountRate = DiscountRateBase
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing Site
		if err := tx.First(&existing, "id = ?", site.Id).Error; err != nil {
			return err
		}
		// Preserve the sub-site's self-set model markup when the request OMITS it (sends 0): a
		// partial admin update (e.g. only changing the discount) must not silently reset the
		// agent's chosen model_price_rate back to retail. model_price_rate_max keeps its
		// "0 = no cap" semantics (an admin may intentionally clear a cap). Then floor the rate to
		// retail and keep a non-zero cap >= rate.
		if site.ModelPriceRate <= 0 {
			site.ModelPriceRate = existing.ModelPriceRate
		}
		if site.ModelPriceRate < DiscountRateBase {
			site.ModelPriceRate = DiscountRateBase
		}
		if site.ModelPriceRateMax != 0 && site.ModelPriceRateMax < site.ModelPriceRate {
			site.ModelPriceRateMax = site.ModelPriceRate
		}
		// The owner is fixed at creation (it carries a role+site_id promotion that is not
		// safe to flip in an update); branding/status/discount edits keep the same owner.
		if err := checkDomainConflict(tx, domains, site.Id); err != nil {
			return err
		}

		updates := map[string]interface{}{
			"name":                  site.Name,
			"logo":                  site.Logo,
			"notice":                site.Notice,
			"footer":                site.Footer,
			"home_badge":            site.HomeBadge,
			"home_title_line1":      site.HomeTitleLine1,
			"home_title_line2":      site.HomeTitleLine2,
			"status":                site.Status,
			"discount_rate":         site.DiscountRate,
			"wallet_warn_threshold": site.WalletWarnThreshold,
			"pay_config":            site.PayConfig,
			"model_price_rate":      site.ModelPriceRate,
			"model_price_rate_max":  site.ModelPriceRateMax,
			"updated_time":          common.GetTimestamp(),
		}
		if err := tx.Model(&Site{}).Where("id = ?", site.Id).Updates(updates).Error; err != nil {
			return err
		}
		// Re-bind domains: delete then recreate (small set, simplest correct approach).
		if err := tx.Where("site_id = ?", site.Id).Delete(&SiteDomain{}).Error; err != nil {
			return err
		}
		for _, d := range domains {
			if err := tx.Create(&SiteDomain{SiteId: site.Id, Domain: d}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	reloadSiteCacheSoft()
	return nil
}

// UpdateSiteBranding updates ONLY a sub-site's four brand fields (name/logo/notice/footer)
// plus updated_time, then refreshes the cache. A sub-site admin may edit branding but never
// domains/discount_rate/owner/status/pay_config, so this helper deliberately touches no other
// columns. A column map (not a struct) is used so that clearing notice/footer to empty strings
// is actually persisted — GORM struct Updates would skip those zero values.
func UpdateSiteBranding(siteId int, name, logo, notice, footer, homeBadge, homeTitleLine1, homeTitleLine2 string) error {
	if siteId <= 0 {
		return errors.New("无效的子站")
	}
	if name == "" {
		return errors.New("子站名称不能为空")
	}
	updates := map[string]interface{}{
		"name":             name,
		"logo":             logo,
		"notice":           notice,
		"footer":           footer,
		"home_badge":       homeBadge,
		"home_title_line1": homeTitleLine1,
		"home_title_line2": homeTitleLine2,
		"updated_time":     common.GetTimestamp(),
	}
	res := DB.Model(&Site{}).Where("id = ?", siteId).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("子站不存在")
	}
	reloadSiteCacheSoft()
	return nil
}

// UpdateSitePayConfig stores a sub-site's own payment (收款) configuration JSON. Only the
// pay_config column is touched; the cache is reloaded so callbacks/recharge see it.
func UpdateSitePayConfig(siteId int, payConfig string) error {
	if siteId <= 0 {
		return errors.New("无效的子站")
	}
	res := DB.Model(&Site{}).Where("id = ?", siteId).Update("pay_config", payConfig)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("子站不存在")
	}
	reloadSiteCacheSoft()
	return nil
}

// normalizeSiteModelPriceRate floors the per-call model price markup to the platform retail
// (>= 10000 — a sub-site may only mark UP, never undercut the platform) and keeps the cap
// consistent (a non-zero cap is never below the rate it bounds).
func normalizeSiteModelPriceRate(site *Site) {
	if site.ModelPriceRate < DiscountRateBase {
		site.ModelPriceRate = DiscountRateBase
	}
	if site.ModelPriceRateMax != 0 && site.ModelPriceRateMax < site.ModelPriceRate {
		site.ModelPriceRateMax = site.ModelPriceRate
	}
}

// GetSiteModelPriceMultiplier returns the per-site model price markup as a float multiplier
// (>= 1.0). The main site (id 0) and unknown sites use 1.0 (platform retail). The value is
// CLAMPED to >= 1.0 as defense-in-depth: a sub-site can only mark prices UP, so the platform's
// wholesale revenue can never be undercut even if a smaller value were somehow persisted.
func GetSiteModelPriceMultiplier(siteId int) float64 {
	if siteId <= 0 {
		return 1.0
	}
	s := GetSiteByIdCached(siteId)
	if s == nil {
		return 1.0
	}
	rate := s.ModelPriceRate
	if rate < DiscountRateBase {
		rate = DiscountRateBase
	}
	return float64(rate) / float64(DiscountRateBase)
}

// UpdateSiteModelPriceRate lets a sub-site admin set ONLY their own per-call model price markup
// (model_price_rate). It is floored at the platform retail (10000) and capped by the main-admin
// ModelPriceRateMax (when set). Only that one column is written; the cache is reloaded so billing
// sees it. A sub-site admin can never price below retail or exceed the admin-set cap.
func UpdateSiteModelPriceRate(siteId int, rate int) error {
	if siteId <= 0 {
		return errors.New("无效的子站")
	}
	site, err := GetSiteById(siteId)
	if err != nil {
		return err
	}
	if rate < DiscountRateBase {
		return errors.New("模型加价率不能低于主站零售价（10000）")
	}
	if site.ModelPriceRateMax > 0 && rate > site.ModelPriceRateMax {
		return errors.New("模型加价率超过主站允许的上限")
	}
	res := DB.Model(&Site{}).Where("id = ?", siteId).Update("model_price_rate", rate)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errors.New("子站不存在")
	}
	reloadSiteCacheSoft()
	return nil
}

// DeleteSite removes a site and its domain bindings, then reloads the cache.
func DeleteSite(id int) error {
	if id == 0 {
		return errors.New("invalid site id")
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		// Lock/delete the sites row FIRST (same Site-then-Domain order as UpdateSite) so
		// concurrent Update/Delete on the same site id cannot ABBA-deadlock on MySQL/PG.
		res := tx.Delete(&Site{}, "id = ?", id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errors.New("子站不存在")
		}
		if err := tx.Where("site_id = ?", id).Delete(&SiteDomain{}).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	reloadSiteCacheSoft()
	return nil
}
