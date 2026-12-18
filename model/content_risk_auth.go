package model

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
)

// RelayAuthorized reads account and key status at a single database snapshot.
// Do not include the key in SQL or its logs. A pre-consume may have spent the
// last available token, so do not apply the entry balance check a second time.
func RelayAuthorized(ctx context.Context, site, user, token int, version int64, key string) (bool, error) {
	if site < 0 || user <= 0 || version <= 0 || token <= 0 || key == "" {
		return false, nil
	}
	db := admissionDB().WithContext(ctx)
	eligible := db.Model(&User{}).Where("id = ? AND site_id = ? AND status = ? AND auth_version = ?", user, site, common.UserStatusEnabled, version)
	var t Token
	err := db.Select("id", "status", "expired_time", commonKeyCol).
		Where("id = ? AND user_id = ? AND EXISTS (?)", token, user, eligible.Select("1")).Limit(1).Find(&t).Error
	if err != nil {
		return false, err
	}
	return t.Id == token && t.Status == common.TokenStatusEnabled && (t.ExpiredTime == -1 || t.ExpiredTime >= time.Now().Unix()) && t.Key == key, nil
}

// Revoking a single playground session need not bump the user's AuthVersion.
// Validate the session and account together on the authoritative primary.
func RelaySessionAuthorized(ctx context.Context, site, user int, authVersion int64, sid string, sessionVersion int64) (bool, error) {
	if site < 0 || user <= 0 || authVersion <= 0 || sid == "" || sessionVersion <= 0 {
		return false, nil
	}
	db := admissionDB().WithContext(ctx)
	eligible := db.Model(&User{}).Where("id = ? AND site_id = ? AND status = ? AND auth_version = ?", user, site, common.UserStatusEnabled, authVersion)
	var s UserSession
	err := db.Select("sid", "expires_at", "status").
		Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ? AND revoked_at = 0 AND EXISTS (?)",
			sid, user, sessionVersion, authVersion, eligible.Select("1")).Limit(1).Find(&s).Error
	return err == nil && s.SID == sid && s.Status == UserSessionStatusActive && s.ExpiresAt > time.Now().Unix(), err
}

// RiskRoute is an indexed, point-in-time projection for a single attempt.
// Reads are authoritative. No body or endpoint credentials enter the query.
type RiskRoute struct {
	ContentRiskEnabled  bool
	ContentRiskPolicy   string
	Version             int64
	GrantVersion        int64
	ExpiresAt           int64
	Revoked             bool
	site, user, channel int
}

type riskRouteKey struct {
	reader              *gorm.DB
	site, user, channel int
}

var routeReads = riskReadBatches[riskRouteKey, RiskRoute]{query: queryRiskRoute}

func queryRiskRoute(ctx context.Context, key riskRouteKey) (RiskRoute, error) {
	var current RiskRoute
	err := key.reader.WithContext(ctx).Model(&Channel{}).
		Select("channels.content_risk_enabled, channels.content_risk_policy, cfg.version, grant_row.version AS grant_version, grant_row.expires_at, grant_row.revoked").
		Joins("JOIN users AS risk_owner ON risk_owner.id = ? AND risk_owner.site_id = ? AND risk_owner.status = ? AND risk_owner.deleted_at IS NULL", key.user, key.site, common.UserStatusEnabled).
		Joins("LEFT JOIN risk_config_states AS cfg ON cfg.site_id = risk_owner.site_id").
		Joins("LEFT JOIN risk_whitelists AS grant_row ON grant_row.site_id = risk_owner.site_id AND grant_row.user_id = risk_owner.id").
		Where("channels.id = ?", key.channel).Take(&current).Error
	current.site, current.user, current.channel = key.site, key.user, key.channel
	return current, err
}

func ReadRiskRoute(ctx context.Context, e riskcfg.Event) (RiskRoute, error) {
	if e.SiteID < 0 || e.UserID <= 0 || e.ChannelID <= 0 {
		return RiskRoute{}, ErrRiskInvalid
	}
	current, err := routeReads.read(ctx, riskRouteKey{reviewDB(), e.SiteID, e.UserID, e.ChannelID})
	if err != nil {
		return RiskRoute{}, err
	}
	if cachedRiskVersion(riskSnapshotKey{DB, e.SiteID}) > current.Version {
		return RiskRoute{}, ErrRiskConflict
	}
	return current, nil
}

func (r RiskRoute) Config(ctx context.Context) (riskcfg.Config, error) {
	cfg, err := riskConfigAt(ctx, reviewDB(), r.site, r.Version)
	if err == nil && r.Version != cfg.Version {
		// A publication raced a cache miss. Never combine versions.
		return riskcfg.Config{}, ErrRiskConflict
	}
	return cfg, err
}

func (r RiskRoute) Exempt() bool {
	grant := RiskWhitelist{Version: r.GrantVersion, Revoked: r.Revoked, ExpiresAt: r.ExpiresAt}
	return grant.statusAt(time.Now().Unix()) == "active"
}

func (r RiskRoute) Applies(e riskcfg.Event, defaultPolicy string) bool {
	if r.ContentRiskPolicy == "" {
		r.ContentRiskPolicy = defaultPolicy
	}
	return r.site == e.SiteID && r.user == e.UserID && r.channel == e.ChannelID &&
		r.ContentRiskEnabled && r.Version > 0 && r.Version == e.Version &&
		r.GrantVersion == e.ExemptionVersion && !r.Exempt() && e.Policy == r.ContentRiskPolicy
}

// RiskDispatchAllowed is called before every external request, including
// shards. An unknown state must not disclose content to a provider.
func RiskDispatchAllowed(ctx context.Context, e riskcfg.Event, defaultPolicy string) bool {
	current, err := ReadRiskRoute(ctx, e)
	return err == nil && ctx.Err() == nil && current.Applies(e, defaultPolicy)
}
