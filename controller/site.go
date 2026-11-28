package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/gin-gonic/gin"
)

// SiteRequest is the create/update payload for a sub-site (white-label tenant).
type SiteRequest struct {
	Id                  int      `json:"id"`
	Name                string   `json:"name"`
	Logo                string   `json:"logo"`
	Notice              string   `json:"notice"`
	Footer              string   `json:"footer"`
	HomeBadge           string   `json:"home_badge"`
	HomeTitleLine1      string   `json:"home_title_line1"`
	HomeTitleLine2      string   `json:"home_title_line2"`
	OwnerUsername       string   `json:"owner_username"`
	Status              int      `json:"status"`
	DiscountRate        int      `json:"discount_rate"`
	WalletWarnThreshold int64    `json:"wallet_warn_threshold"`
	PayConfig           string   `json:"pay_config"`
	ModelPriceRate      int      `json:"model_price_rate"`     // 万分比, default 10000; sub-site model price markup
	ModelPriceRateMax   int      `json:"model_price_rate_max"` // 万分比 cap (0 = no cap)
	Domains             []string `json:"domains"`
}

func GetAllSites(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	sites, total, err := model.ListSites(model.DB.WithContext(c.Request.Context()), nil, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), isMCPAdminOperation(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(sites)
	common.ApiSuccess(c, pageInfo)
}

func SearchSites(c *gin.Context) {
	keyword := c.Query("keyword")
	pageInfo := common.GetPageQuery(c)
	sites, total, err := model.ListSites(model.DB.WithContext(c.Request.Context()), &keyword, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), isMCPAdminOperation(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(sites)
	common.ApiSuccess(c, pageInfo)
}

func GetSite(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	site, err := model.ReadSite(model.DB.WithContext(c.Request.Context()), id, isMCPAdminOperation(c))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, site)
}

// validateSiteRequest enforces field-level constraints shared by create/update.
func validateSiteRequest(req *SiteRequest, requireOwner bool) (string, bool) {
	if strings.TrimSpace(req.Name) == "" {
		return "子站名称不能为空", false
	}
	if len(req.Domains) == 0 {
		return "至少需要绑定一个域名", false
	}
	if requireOwner && strings.TrimSpace(req.OwnerUsername) == "" {
		return "归属代理账号不能为空", false
	}
	// DiscountRate: 0 means "use default (no discount)"; otherwise must be within (0, 10000].
	if req.DiscountRate < 0 || req.DiscountRate > model.DiscountRateBase {
		return "折扣率必须在 1 到 10000 之间（10000 表示原价）", false
	}
	if req.WalletWarnThreshold < 0 {
		return "钱包警戒线不能为负", false
	}
	// ModelPriceRate: 0 means "use default (= main retail)"; otherwise must be >= 10000 (a sub-site
	// may only mark prices UP, never below main retail). The cap, when set, must also be >= retail.
	if req.ModelPriceRate != 0 && req.ModelPriceRate < model.DiscountRateBase {
		return "模型加价率不能低于主站零售价（10000 表示与主站一致）", false
	}
	if req.ModelPriceRateMax != 0 && req.ModelPriceRateMax < model.DiscountRateBase {
		return "模型加价率上限不能低于 10000（主站零售价）", false
	}
	// Reject a contradictory cap below the default rate (would otherwise be silently widened).
	if req.ModelPriceRate != 0 && req.ModelPriceRateMax != 0 && req.ModelPriceRateMax < req.ModelPriceRate {
		return "模型加价率上限不能低于默认加价率", false
	}
	return "", true
}

func AddSite(c *gin.Context) {
	var req SiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if msg, ok := validateSiteRequest(&req, true); !ok {
		common.ApiErrorMsg(c, msg)
		return
	}

	site := &model.Site{
		Name:                strings.TrimSpace(req.Name),
		Logo:                req.Logo,
		Notice:              req.Notice,
		Footer:              req.Footer,
		HomeBadge:           strings.TrimSpace(req.HomeBadge),
		HomeTitleLine1:      strings.TrimSpace(req.HomeTitleLine1),
		HomeTitleLine2:      strings.TrimSpace(req.HomeTitleLine2),
		OwnerUsername:       strings.TrimSpace(req.OwnerUsername),
		Status:              req.Status,
		DiscountRate:        req.DiscountRate,
		WalletWarnThreshold: req.WalletWarnThreshold,
		PayConfig:           req.PayConfig,
		ModelPriceRate:      req.ModelPriceRate,
		ModelPriceRateMax:   req.ModelPriceRateMax,
		Domains:             req.Domains,
	}
	if err := model.CreateSite(site); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "site.create", map[string]interface{}{
		"name": site.Name,
		"id":   site.Id,
	})

	created, err := model.GetSiteById(site.Id)
	if err != nil {
		common.ApiSuccess(c, site)
		return
	}
	common.ApiSuccess(c, created)
}

func UpdateSite(c *gin.Context) {
	var req SiteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if req.Id == 0 {
		common.ApiErrorMsg(c, "无效的子站 ID")
		return
	}
	// Owner is optional on update (empty keeps the existing owner).
	if msg, ok := validateSiteRequest(&req, false); !ok {
		common.ApiErrorMsg(c, msg)
		return
	}

	site := &model.Site{
		Id:                  req.Id,
		Name:                strings.TrimSpace(req.Name),
		Logo:                req.Logo,
		Notice:              req.Notice,
		Footer:              req.Footer,
		HomeBadge:           strings.TrimSpace(req.HomeBadge),
		HomeTitleLine1:      strings.TrimSpace(req.HomeTitleLine1),
		HomeTitleLine2:      strings.TrimSpace(req.HomeTitleLine2),
		OwnerUsername:       strings.TrimSpace(req.OwnerUsername),
		Status:              req.Status,
		DiscountRate:        req.DiscountRate,
		WalletWarnThreshold: req.WalletWarnThreshold,
		PayConfig:           req.PayConfig,
		ModelPriceRate:      req.ModelPriceRate,
		ModelPriceRateMax:   req.ModelPriceRateMax,
		Domains:             req.Domains,
	}
	if err := model.UpdateSite(site); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "site.update", map[string]interface{}{
		"name": site.Name,
		"id":   site.Id,
	})

	updated, err := model.GetSiteById(site.Id)
	if err != nil {
		common.ApiSuccess(c, site)
		return
	}
	common.ApiSuccess(c, updated)
}

func DeleteSite(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.DeleteSite(id); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "site.delete", map[string]interface{}{
		"id": id,
	})
	common.ApiSuccess(c, nil)
}

// ---- Main-site admin wallet operations (procurement wallet settlement) ----

// WalletAmountRequest carries a 厘-denominated amount and a remark for wallet ops.
type WalletAmountRequest struct {
	Amount int64  `json:"amount"` // 厘 (0.001 CNY); signed for adjust, positive for recharge
	Remark string `json:"remark"`
}

// RechargeSiteWallet credits a sub-site's procurement wallet (platform → agent, type=1).
func RechargeSiteWallet(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var req WalletAmountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.RechargeSiteWallet(id, req.Amount, req.Remark, c.GetInt("id")); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "site.wallet_recharge", map[string]interface{}{"id": id, "amount": req.Amount})
	balance, _ := model.GetSiteWalletBalance(id)
	common.ApiSuccess(c, gin.H{"wallet_balance": balance})
}

// AdjustSiteWallet applies a signed manual wallet adjustment (type=5, remark required).
func AdjustSiteWallet(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var req WalletAmountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.AdjustSiteWallet(id, req.Amount, req.Remark, c.GetInt("id")); err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	recordManageAudit(c, "site.wallet_adjust", map[string]interface{}{"id": id, "amount": req.Amount})
	balance, _ := model.GetSiteWalletBalance(id)
	common.ApiSuccess(c, gin.H{"wallet_balance": balance})
}

// GetSiteWalletLogs returns a page of a sub-site's wallet flow records (main admin view).
func GetSiteWalletLogs(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	logType, _ := strconv.Atoi(c.Query("type"))
	pageInfo := common.GetPageQuery(c)
	logs, total, err := model.GetSiteWalletLogs(id, logType, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
}

// ReconcileSiteWallets returns, for every sub-site, whether wallet_balance equals the
// sum of its wallet flow records (zero discrepancy = consistent).
func ReconcileSiteWallets(c *gin.Context) {
	results, err := model.ReconcileSiteWallets()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, results)
}
