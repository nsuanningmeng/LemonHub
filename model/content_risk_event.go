package model

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RiskEvent contains the decision and policy as they were when the request
// was processed. Historical counters are snapshots, not live account totals.
type RiskEvent struct {
	ID              int `json:"id" gorm:"primaryKey"`
	riskcfg.Event   `gorm:"embedded"`
	CreatedAt       int64  `json:"created_at" gorm:"index:idx_risk_retention,priority:2"`
	Status          string `json:"status" gorm:"size:32;index"`
	Count           int    `json:"count"`
	ConfirmedAt     int64  `json:"confirmed_at" gorm:"index"`
	LevelBefore     string `json:"level_before"`
	LevelAfter      string `json:"level_after"`
	EvidenceVersion int    `json:"-"`
	EvidenceStatus  string `json:"evidence_status" gorm:"size:16;index:idx_risk_retention,priority:1"`
	EvidenceBytes   int64  `json:"evidence_bytes"`
	EvidenceReason  string `json:"evidence_reason"`
	ReservedBytes   int64  `json:"-"`
	MailStatus      string `json:"mail_status"`
	Disabled        bool   `json:"disabled"`
	AutoPending     bool   `json:"-" gorm:"index"`
}

type RiskHistory struct {
	ID        int    `json:"id" gorm:"primaryKey"`
	SiteID    int    `json:"site_id"`
	UserID    int    `json:"user_id" gorm:"index"`
	EventID   int    `json:"event_id" gorm:"index"`
	ActorID   int    `json:"actor_id"`
	Action    string `json:"action"`
	Note      string `json:"note"`
	CreatedAt int64  `json:"created_at"`
}

func RiskEventTables() []any {
	return []any{&RiskEvent{}, &riskChunk{}, &RiskStorage{}, &RiskHistory{}, &RiskAccount{}, &riskConfirmation{}, &riskMail{}, &RiskOmniDaily{}}
}

// Start SQLite write transactions with a reservation rather than upgrading
// a stale read snapshot mid-transaction. SQLite grants a single writer, while
// MySQL and PostgreSQL serialize only the relevant user or event row.
func riskTransaction(db *gorm.DB, siteID int, run func(*gorm.DB) error) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&RiskStorage{SiteID: siteID}).Error; err != nil {
				return err
			}
		}
		return run(tx)
	})
}

func writeRiskHistory(tx *gorm.DB, e *RiskEvent, actorID int, action, note string) error {
	return tx.Create(&RiskHistory{SiteID: e.SiteID, UserID: e.UserID, EventID: e.ID, ActorID: actorID, Action: action, Note: note}).Error
}

func MarkRiskSent(requestID string, atMS int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return markRiskSent(DB.WithContext(ctx), requestID, atMS)
}

func markRiskSent(db *gorm.DB, requestID string, atMS int64) error {
	if atMS <= 0 {
		return nil
	}
	return db.Model(&RiskEvent{}).Where("request_id = ? AND (sent_at = 0 OR sent_at > ?)", requestID, atMS).Update("sent_at", atMS).Error
}

// Check the published site switch in the same transaction as the write.
// A queued worker can hold an older policy, or no policy at all if the
// initial lookup failed. Never infer permission to write from either.
func riskRecordingEnabled(tx *gorm.DB, siteID int) (bool, error) {
	version, err := RiskConfigVersionTx(tx, siteID)
	if err != nil {
		return false, err
	}
	key := riskSnapshotKey{DB, siteID}
	if cachedRiskVersion(key) > version {
		return false, ErrRiskConflict
	}
	if version == 0 {
		return true, nil // No published settings. Drafts have no effect.
	}
	if cached, ok := riskPolicyCache.Load(key); ok {
		cfg := cached.(riskPolicySnapshot).config
		if cfg.Version == version {
			return cfg.Enabled, nil
		}
	}
	cfg, err := riskConfigAt(tx.Statement.Context, tx, siteID, version)
	return err == nil && cfg.Version == version && cfg.Enabled, err
}

func recordRiskMetadata(db *gorm.DB, e *RiskEvent) error {
	return riskTransaction(db, e.SiteID, func(tx *gorm.DB) error {
		enabled, err := riskRecordingEnabled(tx, e.SiteID)
		if err != nil || !enabled {
			return err
		}
		return recordRiskMetadataTx(tx, e)
	})
}

// Release metadata and the evidence writer can complete in either order.
// Replays may fill in the earliest dispatch time but cannot replace evidence.
func recordRiskMetadataTx(db *gorm.DB, e *RiskEvent) error {
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(e)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.Error
	}
	stored := db.Where("site_id = ? AND user_id = ?", e.SiteID, e.UserID).Session(&gorm.Session{})
	if e.Reason != "" && (e.Result == "timeout" || e.Result == "fault") {
		if err := stored.Model(&RiskEvent{}).Where("request_id = ? AND result = ?", e.RequestID, "late_hit").Update("reason", e.Reason).Error; err != nil {
			return err
		}
	}
	return markRiskSent(stored, e.RequestID, e.SentAt)
}

func (e *RiskEvent) eligibleForAutoConfirmation(cfg riskcfg.Config) bool {
	return cfg.Enabled && cfg.Mode == "block" && e.Mode == "block" && e.Result == "block" && e.Details.Result == "block" &&
		cfg.Version == e.Version && !e.Disabled && e.SentAt == 0 && len(e.Details.Missing) == 0 && len(riskDirections(e, true)) > 0
}

func riskDirections(e *RiskEvent, automatic bool) []string {
	var ids []string
	for _, d := range e.Rules.Directions {
		if !d.Enabled || !d.Count || !slices.Contains(e.Details.Hits, d.ID) || slices.Contains(ids, d.ID) {
			continue
		}
		if automatic && (d.Proxy || !d.AutoPenalty || d.Action != "block" || !slices.Contains(e.Details.Penalties, d.ID)) {
			continue
		}
		ids = append(ids, d.ID)
	}
	return ids
}

// RecordRiskEvent commits the evidence before attempting enforcement. A
// temporary authentication/cache failure leaves a durable pending event that
// can be retried by RunRiskJobs with another policy and exemption check.
func RecordRiskEvent(ctx context.Context, input *riskcfg.Event, raw []byte, cfg riskcfg.Config) error {
	if input == nil || input.SiteID < 0 || input.UserID <= 0 || input.RequestID == "" {
		return errors.New("invalid risk event")
	}
	e := RiskEvent{Event: *input, Status: "recorded", MailStatus: "none", EvidenceStatus: "none", LevelBefore: "normal", LevelAfter: "normal"}
	db := DB.WithContext(ctx)
	switch e.Result {
	case "block", "review", "observe_hit", "late_hit":
	case "fault", "timeout":
		if len(e.Details.Hits) == 0 {
			return recordRiskMetadata(db, &e)
		}
	default:
		// Even if a caller accidentally provides a body, never store one on a pass.
		return recordRiskMetadata(db, &e)
	}
	e.Status = "pending"
	e.AutoPending = e.eligibleForAutoConfirmation(cfg)
	original := e
	if err := persistRiskHit(db, &e, raw, cfg); err != nil {
		// Rollback releases all capacity and removes any partial chunks. Use
		// the normal locks and exemption checks for a small diagnostic retry.
		// An uncertain commit can never overwrite already durable evidence.
		if e.ID != 0 && ctx.Err() == nil && len(raw) > 0 {
			original.AutoPending = false
			original.EvidenceReason = "storage_failed"
			return errors.Join(err, persistRiskHit(db, &original, nil, cfg))
		}
		return err
	}
	if e.AutoPending {
		return actOnRiskEvent(ctx, e.SiteID, e.ID, 0, 0, "auto_confirm", "", cfg)
	}
	return nil
}

func persistRiskHit(db *gorm.DB, e *RiskEvent, raw []byte, cfg riskcfg.Config) error {
	// Lock the authoritative user before the exemption and account rows. A
	// previously queued task cannot write evidence for a newer exemption.
	return riskTransaction(db, e.SiteID, func(tx *gorm.DB) error {
		var u User
		if err := lockForUpdate(tx).Select("id").Where("id = ? AND site_id = ?", e.UserID, e.SiteID).Take(&u).Error; err != nil {
			return err
		}
		active, version, err := RiskWhitelistVersionTx(tx, e.SiteID, e.UserID)
		if err != nil {
			return err
		}
		if active || version != e.ExemptionVersion {
			e.AutoPending = false
			return nil
		}
		enabled, err := riskRecordingEnabled(tx, e.SiteID)
		if err != nil || !enabled {
			e.AutoPending = false
			return err
		}
		// Take the storage lock before the event, in the same order as cleanup.
		// Reserve the unique ID before reading so a simultaneous telemetry
		// insert cannot race the first write and cause the evidence to be lost.
		storage, err := lockRiskStorage(tx, e.SiteID)
		if err != nil {
			return err
		}
		placeholder := RiskEvent{Event: riskcfg.Event{SiteID: e.SiteID, UserID: e.UserID, RequestID: e.RequestID}, EvidenceStatus: "none"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&placeholder).Error; err != nil {
			return err
		}
		var previous RiskEvent
		if err := lockForUpdate(tx).Where("request_id = ?", e.RequestID).Take(&previous).Error; err != nil {
			return err
		}
		if previous.UserID != e.UserID || previous.SiteID != e.SiteID {
			return errors.New("risk event identity conflict")
		}
		if previous.EvidenceStatus != "none" {
			e.AutoPending = false
			return markRiskSent(tx, e.RequestID, e.SentAt)
		}
		e.ID = previous.ID
		e.CreatedAt = previous.CreatedAt
		if previous.SentAt > 0 && (e.SentAt == 0 || previous.SentAt < e.SentAt) {
			e.SentAt = previous.SentAt
		}
		if previous.Result != "" || e.SentAt > 0 {
			e.AutoPending = false
			if previous.Result == "timeout" || previous.Result == "fault" {
				e.Result = "late_hit"
				e.Reason = previous.Reason
			}
		}
		a, err := loadRiskAccount(tx, e.SiteID, e.UserID)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		a.refreshLevel(now)
		if a.Count > 0 || a.WindowHours > 0 && a.WindowHours != cfg.WindowHours {
			if err := a.windowCounts(tx, now, cfg.WindowHours); err != nil {
				return err
			}
		}
		e.LevelBefore, e.LevelAfter = a.Level, a.Level
		e.Count = a.Count
		if err := tx.Save(e).Error; err != nil {
			return err
		}
		if err := saveEvidence(tx, storage, e, raw, cfg); err != nil {
			return err
		}
		if e.EvidenceStatus != "saved" {
			e.AutoPending = false
			return tx.Model(e).Update("auto_pending", false).Error
		}
		return nil
	})
}

func ListRiskEvents(siteID int, q url.Values, offset, limit int) ([]RiskEvent, int64, error) {
	db := DB.Model(&RiskEvent{}).Where("site_id = ?", siteID)
	for _, name := range []string{"result", "status", "mail_status", "channel_id", "user_id"} {
		if v := q.Get(name); v != "" {
			db = db.Where(name+" = ?", v)
		}
	}
	for _, name := range []string{"node", "direction"} {
		if v := q.Get(name); v != "" {
			db = db.Where(name+" LIKE ?", "%"+v+"%")
		}
	}
	if v := q.Get("level"); v != "" {
		db = db.Where("level_after = ?", v)
	}
	if v := strings.TrimSpace(q.Get("search")); v != "" {
		pattern := "%" + v + "%"
		db = db.Where("(username LIKE ? OR request_id LIKE ? OR model LIKE ?)", pattern, pattern, pattern)
	}
	for _, key := range []string{"start", "end"} {
		if n, err := strconv.ParseInt(q.Get(key), 10, 64); err == nil && n > 0 {
			if n > 1e12 {
				n /= 1000
			}
			if key == "start" {
				db = db.Where("created_at >= ?", n)
			} else {
				db = db.Where("created_at <= ?", n)
			}
		}
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var events []RiskEvent
	err := db.Omit("rules").Order("created_at DESC, id DESC").Offset(max(offset, 0)).Limit(min(max(limit, 1), 100)).Find(&events).Error
	return events, total, err
}

func RiskEventDetail(siteID, id int) (map[string]any, error) {
	var e RiskEvent
	if err := DB.Where("site_id = ? AND id = ?", siteID, id).Take(&e).Error; err != nil {
		return nil, err
	}
	var history []RiskHistory
	if err := DB.Where("event_id = ? AND site_id = ?", id, siteID).Order("id ASC").Find(&history).Error; err != nil {
		return nil, err
	}
	var mail []riskMail
	if err := DB.Where("event_id = ? AND site_id = ?", id, siteID).Order("id ASC").Find(&mail).Error; err != nil {
		return nil, err
	}
	account, err := RiskAccountStatus(siteID, e.UserID, riskcfg.Config{})
	if err != nil {
		return nil, err
	}
	return map[string]any{"event": e, "history": history, "mail": mail, "account": account}, nil
}

// Routine telemetry has a separate seven-day horizon. Never delete evidence,
// upstream signals, operator notes, adjudicated events or historical counters.
// Recheck all eligibility conditions at DELETE in case a late hit was attached.
func expireRiskTelemetry(ctx context.Context, siteID int) error {
	db := DB.WithContext(ctx)
	cutoff := time.Now().Add(-7 * 24 * time.Hour).Unix()
	eligible := func(tx *gorm.DB) *gorm.DB {
		return tx.Where("site_id = ? AND created_at <= ? AND status = ? AND evidence_status = ? AND disabled = ? AND auto_pending = ? AND confirmed_at = 0", siteID, cutoff, "recorded", "none", false, false).
			Where("result IN ?", []string{"pass", "fault", "timeout", "observe", "cancelled"}).
			Where("NOT EXISTS (?)", db.Model(&RiskHistory{}).Select("1").Where("event_id = risk_events.id"))
	}
	for range 4 {
		var ids []int
		if err := eligible(db.Model(&RiskEvent{})).Order("created_at, id").Limit(256).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := eligible(db.Where("id IN ?", ids)).Delete(&RiskEvent{}).Error; err != nil {
			return err
		}
		if len(ids) < 256 {
			return nil
		}
	}
	return nil
}
