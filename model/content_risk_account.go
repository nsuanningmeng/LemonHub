package model

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A confirmation survives evidence expiry. Its original effective clock and
// thresholds make a correction independent of when an operator clicked it.
type riskConfirmation struct {
	ID           int      `gorm:"primaryKey"`
	EventID      int      `gorm:"uniqueIndex"`
	SiteID       int      `gorm:"index:idx_risk_confirmations_user_time,priority:1"`
	UserID       int      `gorm:"index:idx_risk_confirmations_user_time,priority:2"`
	ConfirmedAt  int64    `gorm:"index:idx_risk_confirmations_user_time,priority:3"`
	Directions   []string `gorm:"serializer:json"`
	Revoked      bool
	WindowHours  int
	HighAt       int
	WatchMinutes int
	HighMinutes  int
}

type RiskAccount struct {
	SiteID            int            `json:"site_id" gorm:"primaryKey;autoIncrement:false"`
	UserID            int            `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Version           int64          `json:"version"`
	Count             int            `json:"count"`
	WindowHours       int            `json:"window_hours"`
	CountsByDirection map[string]int `json:"counts_by_direction" gorm:"-"`
	Level             string         `json:"level"`
	LevelSince        int64          `json:"level_since"`
	LevelUntil        int64          `json:"level_until"`
	WatchSince        int64          `json:"-"`
	WatchUntil        int64          `json:"-"`
	HighSince         int64          `json:"-"`
	HighUntil         int64          `json:"-"`
	DisabledEventID   int            `json:"disabled_event_id"`
	BanVersion        int64          `json:"-"`
	ReleasedThrough   int            `json:"-"`
	ReleasedAtMS      int64          `json:"-"`
	AuthPending       int64          `json:"-" gorm:"index"`
	ReviewUnban       bool           `json:"review_unban"`
	History           []RiskHistory  `json:"history" gorm:"-"`
}

func (a *RiskAccount) refreshLevel(now int64) {
	switch {
	case a.HighUntil > now:
		a.Level, a.LevelSince, a.LevelUntil = "high", a.HighSince, a.HighUntil
	case a.WatchUntil > now:
		a.Level, a.LevelSince, a.LevelUntil = "watch", a.WatchSince, a.WatchUntil
	default:
		a.Level, a.LevelSince, a.LevelUntil = "normal", 0, 0
	}
}

func (a *RiskAccount) applyConfirmation(c riskConfirmation, n int) {
	if n >= c.HighAt {
		until := c.ConfirmedAt + int64(c.HighMinutes)*60
		if until > a.HighUntil {
			a.HighSince, a.HighUntil = c.ConfirmedAt, until
		}
	} else {
		until := c.ConfirmedAt + int64(c.WatchMinutes)*60
		if until > a.WatchUntil {
			a.WatchSince, a.WatchUntil = c.ConfirmedAt, until
		}
	}
}

func (a *RiskAccount) recalculate(history []riskConfirmation, now int64) {
	a.HighSince, a.HighUntil, a.WatchSince, a.WatchUntil = 0, 0, 0, 0
	for i, c := range history {
		// IDs establish a stable order for confirmations in the same second.
		cutoff := c.ConfirmedAt - int64(c.WindowHours)*3600
		first := sort.Search(i+1, func(j int) bool { return history[j].ConfirmedAt > cutoff })
		a.applyConfirmation(c, i-first+1)
	}
	a.refreshLevel(now)
}

func (a *RiskAccount) windowCounts(tx *gorm.DB, now int64, hours int) error {
	if hours <= 0 {
		hours = a.WindowHours
	}
	if hours <= 0 {
		hours = 24
	}
	a.WindowHours = hours
	var active []riskConfirmation
	err := tx.Select("directions").Where("site_id = ? AND user_id = ? AND revoked = ? AND confirmed_at > ? AND confirmed_at <= ?", a.SiteID, a.UserID, false, now-int64(hours)*3600, now).Find(&active).Error
	if err != nil {
		return err
	}
	a.Count = len(active)
	a.CountsByDirection = make(map[string]int)
	for _, r := range active {
		for _, d := range r.Directions {
			a.CountsByDirection[d]++
		}
	}
	return nil
}

func loadRiskAccount(tx *gorm.DB, siteID, userID int) (RiskAccount, error) {
	a := RiskAccount{SiteID: siteID, UserID: userID}
	err := tx.Where("site_id = ? AND user_id = ?", siteID, userID).Limit(1).Find(&a).Error
	return a, err
}

func RiskAccountStatus(siteID, userID int, cfg riskcfg.Config) (RiskAccount, error) {
	a, err := loadRiskAccount(DB, siteID, userID)
	if err != nil {
		return a, err
	}
	now := time.Now().Unix()
	a.refreshLevel(now)
	if err = a.windowCounts(DB, now, cfg.WindowHours); err != nil {
		return a, err
	}
	err = DB.Where("site_id = ? AND user_id = ? AND action NOT IN ?", siteID, userID, []string{"view", "copy", "cleanup"}).Order("id DESC").Limit(50).Find(&a.History).Error
	return a, err
}

func (a *RiskAccount) beforeRelease(e *RiskEvent) bool {
	return e.ID <= a.ReleasedThrough || (e.StartedAt > 0 && e.StartedAt < a.ReleasedAtMS)
}

// A correction can affect a ban only if it concerns the triggering event
// itself, or a confirmation in the window that produced the automatic ban.
func (a *RiskAccount) affectsBan(tx *gorm.DB, e *RiskEvent) (bool, error) {
	if a.DisabledEventID == 0 || e.ID == a.DisabledEventID {
		return a.DisabledEventID != 0, nil
	}
	if e.Status != "confirmed" {
		return false, nil
	}
	var automatic int64
	if err := tx.Model(&RiskHistory{}).Where("site_id = ? AND user_id = ? AND event_id = ? AND action = ?", a.SiteID, a.UserID, a.DisabledEventID, "auto_disable").Count(&automatic).Error; err != nil || automatic == 0 {
		return false, err
	}
	var trigger riskConfirmation
	if err := tx.Where("site_id = ? AND user_id = ? AND event_id = ?", a.SiteID, a.UserID, a.DisabledEventID).Take(&trigger).Error; err != nil {
		return false, err
	}
	var affected int64
	err := tx.Model(&riskConfirmation{}).Where("site_id = ? AND user_id = ? AND event_id = ? AND id < ? AND confirmed_at > ? AND confirmed_at <= ?", a.SiteID, a.UserID, e.ID, trigger.ID, trigger.ConfirmedAt-int64(trigger.WindowHours)*3600, trigger.ConfirmedAt).Count(&affected).Error
	return affected > 0, err
}

func (a *RiskAccount) shouldDisable(e *RiskEvent, cfg riskcfg.Config, dirs []string) bool {
	if !cfg.AutoDisable {
		return false
	}
	if cfg.DisableAt > 0 && a.Count >= cfg.DisableAt {
		return true
	}
	for _, d := range e.Rules.Directions {
		for _, id := range dirs {
			if d.ID == id && d.DisableAt > 0 && a.CountsByDirection[id] >= d.DisableAt {
				return true
			}
		}
	}
	return false
}

func (a *RiskAccount) changeStatus(tx *gorm.DB, u *User, e *RiskEvent, disable bool, cfg riskcfg.Config) error {
	if u.Role >= common.RoleRootUser {
		return ErrRiskInvalid
	}
	if disable {
		if u.Status != common.UserStatusEnabled {
			return ErrRiskConflict
		}
		u.Status = common.UserStatusDisabled
	} else {
		// Never undo a different ban or a later security change.
		if u.Status != common.UserStatusDisabled || a.DisabledEventID != e.ID || u.AuthVersion != a.BanVersion {
			return ErrRiskConflict
		}
		u.Status = common.UserStatusEnabled
	}
	change := User{Id: u.Id, AuthVersion: u.AuthVersion, Status: u.Status}
	if err := change.UpdateWithTx(tx, false); err != nil {
		return err
	}
	a.AuthPending = change.AuthVersion
	a.ReviewUnban = false
	if disable {
		a.DisabledEventID, a.BanVersion = e.ID, change.AuthVersion
		e.Disabled = true
		return enqueueRiskMail(tx, u, e, cfg, "disabled", e.Count)
	}
	a.DisabledEventID, a.BanVersion = 0, 0
	// A detached worker may still hold an older job. Fence both existing
	// rows and requests admitted before this release but persisted later.
	var latest RiskEvent
	if err := tx.Select("id").Where("site_id = ? AND user_id = ?", a.SiteID, a.UserID).Order("id DESC").Take(&latest).Error; err != nil {
		return err
	}
	a.ReleasedThrough, a.ReleasedAtMS = latest.ID, time.Now().UnixMilli()
	if err := tx.Model(&RiskEvent{}).Where("site_id = ? AND user_id = ? AND id <= ? AND auto_pending = ?", a.SiteID, a.UserID, latest.ID, true).Update("auto_pending", false).Error; err != nil {
		return err
	}
	if strings.TrimSpace(cfg.UnbanMessage) != "" {
		if err := a.windowCounts(tx, time.Now().Unix(), cfg.WindowHours); err != nil {
			return err
		}
		return enqueueRiskMail(tx, u, e, cfg, "unban", a.Count)
	}
	return nil
}

// Finalization occurs after the committed auth version fence. A crashed
// worker leaves AuthPending set. A stale retry never clears a newer intent.
func finishRiskAuth(a RiskAccount) error {
	if a.AuthPending == 0 {
		return nil
	}
	if err := PublishUserAuthCache(a.UserID); err != nil {
		return err
	}
	if err := InvalidateUserTokensCache(a.UserID); err != nil {
		return err
	}
	if a.BanVersion == a.AuthPending {
		var user User
		if err := DB.Select("id", "status", "auth_version").Where("id = ? AND site_id = ?", a.UserID, a.SiteID).Take(&user).Error; err != nil {
			return err
		}
		if user.Status == common.UserStatusDisabled && user.AuthVersion == a.AuthPending {
			if _, err := RevokeAllUserSessions(a.UserID, "content_risk"); err != nil {
				return err
			}
		}
	}
	return DB.Model(&RiskAccount{}).Where("site_id = ? AND user_id = ? AND auth_pending = ?", a.SiteID, a.UserID, a.AuthPending).Update("auth_pending", 0).Error
}

func ActOnRiskEvent(siteID, id, actorID, actorRole int, action, note string, cfg riskcfg.Config) error {
	if actorID <= 0 || actorRole < common.RoleSubSiteAdmin || actorRole > common.RoleRootUser || action == "auto_confirm" {
		return ErrRiskInvalid
	}
	return actOnRiskEvent(context.Background(), siteID, id, actorID, actorRole, action, note, cfg)
}

func actOnRiskEvent(ctx context.Context, siteID, id, actorID, actorRole int, action, note string, cfg riskcfg.Config) error {
	note = strings.TrimSpace(note)
	if id <= 0 || siteID < 0 || len(note) > 2048 {
		return ErrRiskInvalid
	}
	db := DB.WithContext(ctx)
	var target RiskEvent
	if err := db.Select("user_id").Where("id = ? AND site_id = ?", id, siteID).Take(&target).Error; err != nil {
		return err
	}
	automatic := action == "auto_confirm"
	var updated RiskAccount
	err := riskTransaction(db, siteID, func(tx *gorm.DB) error {
		var u User
		if err := lockForUpdate(tx).Select("id", "role", "status", "auth_version", "email").Where("site_id = ? AND id = ?", siteID, target.UserID).Take(&u).Error; err != nil {
			if automatic && errors.Is(err, gorm.ErrRecordNotFound) {
				// A removed or transferred account cannot be actioned. Leave
				// the event for manual review without blocking newer jobs.
				return tx.Model(&RiskEvent{}).Where("site_id = ? AND user_id = ? AND id = ?", siteID, target.UserID, id).Update("auto_pending", false).Error
			}
			return err
		}
		if !automatic && (actorID == u.Id || actorRole <= u.Role) {
			return ErrRiskInvalid
		}
		var e RiskEvent
		if err := lockForUpdate(tx).Where("id = ? AND site_id = ? AND user_id = ?", id, siteID, u.Id).Take(&e).Error; err != nil {
			return err
		}
		if automatic && !e.AutoPending {
			return nil
		}
		a, err := loadRiskAccount(tx, siteID, u.Id)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		switch action {
		case "note":
			if note == "" {
				return ErrRiskInvalid
			}
			var old RiskHistory
			if err := tx.Where("event_id = ? AND actor_id = ? AND action = ? AND note = ?", id, actorID, action, note).Limit(1).Find(&old).Error; err != nil {
				return err
			}
			if old.ID != 0 {
				return nil
			}
			return writeRiskHistory(tx, &e, actorID, action, note)
		case "auto_confirm", "confirm", "disable":
			if action == "confirm" && e.Status == "confirmed" {
				return nil
			}
			if e.EvidenceStatus != "saved" || e.Result == "observe_hit" || e.Mode == "observe" || (e.Status != "pending" && !(action == "disable" && e.Status == "confirmed")) {
				if automatic {
					return tx.Model(&e).Update("auto_pending", false).Error
				}
				return ErrRiskInvalid
			}
			active, version, err := RiskWhitelistVersionTx(tx, siteID, e.UserID)
			if err != nil {
				return err
			}
			stale := active || version != e.ExemptionVersion
			if automatic {
				stale = stale || !e.eligibleForAutoConfirmation(cfg) || a.beforeRelease(&e)
				if !stale && cfg.Version > 0 {
					current, err := RiskConfigVersionTx(tx, siteID)
					if err != nil {
						return err
					}
					stale = current != cfg.Version
					// Channel switches and overrides do not advance the site's
					// policy version. Recheck both before consuming a queued hit.
					if !stale {
						var route Channel
						if err := lockForUpdate(tx).Select("content_risk_enabled", "content_risk_policy").Where("id = ?", e.ChannelID).Limit(1).Find(&route).Error; err != nil {
							return err
						}
						policy := cfg.DefaultPolicy
						if route.ContentRiskPolicy != nil && *route.ContentRiskPolicy != "" {
							policy = *route.ContentRiskPolicy
						}
						stale = route.ContentRiskEnabled == nil || !*route.ContentRiskEnabled || e.Policy != policy
					}
				}
			}
			if stale {
				if !automatic {
					return ErrRiskConflict
				}
				return tx.Model(&e).Update("auto_pending", false).Error
			}
			if _, err := authenticateRiskEvidence(tx, &e, 0, 0, false); err != nil {
				if !automatic || !errors.Is(err, ErrRiskEvidenceUnavailable) {
					return err
				}
				// Preserve the encrypted chunks for recovery or normal cleanup,
				// but never retry a penalty against unverifiable evidence.
				if err := tx.Model(&e).Updates(map[string]any{"auto_pending": false, "evidence_reason": "verification_failed"}).Error; err != nil {
					return err
				}
				return writeRiskHistory(tx, &e, 0, "evidence_unavailable", "")
			}
			if action == "disable" {
				if e.Disabled {
					return ErrRiskConflict
				}
				if err := a.changeStatus(tx, &u, &e, true, cfg); err != nil {
					return err
				}
				break
			}
			dirs := riskDirections(&e, automatic)
			if len(dirs) == 0 || cfg.WindowHours <= 0 || cfg.HighAt <= 0 || cfg.HighMinutes <= 0 || cfg.WatchMinutes <= 0 {
				return ErrRiskInvalid
			}
			c := riskConfirmation{EventID: e.ID, SiteID: e.SiteID, UserID: e.UserID, ConfirmedAt: now, Directions: dirs, WindowHours: cfg.WindowHours, HighAt: cfg.HighAt, WatchMinutes: cfg.WatchMinutes, HighMinutes: cfg.HighMinutes}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
			if err := a.windowCounts(tx, now, cfg.WindowHours); err != nil {
				return err
			}
			a.applyConfirmation(c, a.Count)
			a.refreshLevel(now)
			e.Count, e.Status, e.ConfirmedAt, e.LevelAfter = a.Count, "confirmed", now, a.Level
			if !e.Disabled && !a.beforeRelease(&e) && u.Role < common.RoleSubSiteAdmin && u.Status == common.UserStatusEnabled && a.shouldDisable(&e, cfg, dirs) {
				if err := a.changeStatus(tx, &u, &e, true, cfg); err != nil {
					return err
				}
				if err := writeRiskHistory(tx, &e, 0, "auto_disable", ""); err != nil {
					return err
				}
			} else if !a.beforeRelease(&e) && cfg.WarnAt > 0 && a.Count == cfg.WarnAt && u.Status == common.UserStatusEnabled {
				if err := enqueueRiskMail(tx, &u, &e, cfg, "warning", a.Count); err != nil {
					return err
				}
			}
		case "false_positive", "revoke":
			if e.Status == "false_positive" || e.Status == "revoked" {
				return nil
			}
			affected, err := a.affectsBan(tx, &e)
			if err != nil {
				return err
			}
			if e.Status == "confirmed" {
				result := tx.Model(&riskConfirmation{}).Where("site_id = ? AND user_id = ? AND event_id = ? AND revoked = ?", siteID, u.Id, id, false).Update("revoked", true)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrRiskConflict
				}
				var history []riskConfirmation
				if err := tx.Where("site_id = ? AND user_id = ? AND revoked = ?", siteID, u.Id, false).Order("confirmed_at ASC, id ASC").Find(&history).Error; err != nil {
					return err
				}
				a.recalculate(history, now)
				if err := a.windowCounts(tx, now, cfg.WindowHours); err != nil {
					return err
				}
			} else if e.Status != "pending" || action == "revoke" {
				return ErrRiskInvalid
			}
			e.Status = "false_positive"
			if action == "revoke" {
				e.Status = "revoked"
			}
			if affected {
				a.ReviewUnban = true
			}
		case "unban":
			if err := a.changeStatus(tx, &u, &e, false, cfg); err != nil {
				return err
			}
		default:
			return ErrRiskInvalid
		}
		a.Version++
		a.refreshLevel(now)
		e.AutoPending = false
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&a).Error; err != nil {
			return err
		}
		if err := tx.Save(&e).Error; err != nil {
			return err
		}
		if err := writeRiskHistory(tx, &e, actorID, action, note); err != nil {
			return err
		}
		updated = a
		return nil
	})
	if err != nil {
		return err
	}
	if err = finishRiskAuth(updated); err != nil {
		common.SysError("content risk auth finalization pending")
	}
	return nil
}
