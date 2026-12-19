package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A publication commits the encrypted review policy and an independently
// readable admission snapshot together. A damaged reviewer credential can
// never turn off, or prevent use of, the mandatory account limits.
type RiskConfigState struct {
	SiteID    int `gorm:"primaryKey;autoIncrement:false"`
	Version   int64
	Admission []byte `gorm:"size:4194304"`
	Published []byte `gorm:"size:4194304"`
	Draft     []byte `gorm:"size:4194304"`
}

type RiskConfigRevision struct {
	SiteID    int    `json:"site_id" gorm:"primaryKey;autoIncrement:false"`
	Version   int64  `json:"version" gorm:"primaryKey;autoIncrement:false"`
	ActorID   int    `json:"actor_id"`
	CreatedAt int64  `json:"created_at"`
	Published []byte `json:"-" gorm:"size:4194304"`
}

type riskAdmission struct {
	Limits riskcfg.Limits
	Groups map[string]riskcfg.Limits
	Users  map[string]riskcfg.Limits
	// Older snapshots omit this hint. Only a positive stop skips the normal
	// route and policy checks. It can never authorize an external review.
	ReviewDisabled bool `json:",omitempty"`
}

func admissionForPolicy(cfg riskcfg.Config) riskAdmission {
	return riskAdmission{Limits: cfg.Limits, Groups: cfg.Groups, Users: cfg.Users, ReviewDisabled: !cfg.Enabled}
}

func RiskConfigTables() []any {
	return []any{&RiskConfigState{}, &RiskConfigRevision{}, &RiskConfigAudit{}, &RiskWhitelist{}}
}

func RiskSiteIDs(ctx context.Context) ([]int, error) {
	ids := []int{0}
	var subSites []int
	err := DB.WithContext(ctx).Model(&RiskConfigState{}).Where("site_id > 0 AND version > 0").Pluck("site_id", &subSites).Error
	return append(ids, subSites...), err
}

func firstRiskPublicationKey(siteID int) string {
	return "lemonhub:risk-publication:" + strconv.Itoa(siteID)
}

func RiskConfigVersionTx(tx *gorm.DB, siteID int) (int64, error) {
	var state RiskConfigState
	read := func() *gorm.DB {
		// Writers can share a read lock, but publication must wait for them.
		// SQLite riskTransaction already holds a write reservation.
		q := tx
		if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			q = tx.Clauses(clause.Locking{Strength: "SHARE"})
		}
		return q.Select("version").Where("site_id = ?", siteID).Limit(1).Find(&state)
	}
	result := read()
	if result.Error == nil && result.RowsAffected == 0 && common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		// PostgreSQL cannot lock a missing row. Pair with the first insert,
		// then check whether it committed between the read and this lock.
		if err := tx.Exec("SELECT pg_advisory_xact_lock_shared(hashtext(?))", firstRiskPublicationKey(siteID)).Error; err != nil {
			return 0, err
		}
		result = read()
	}
	return state.Version, result.Error
}

type riskSnapshotKey struct {
	DB     *gorm.DB
	SiteID int
}
type riskLimitsSnapshot struct {
	version   int64
	admission riskAdmission
}
type riskPolicySnapshot struct {
	config  riskcfg.Config
	keyring [sha256.Size]byte
}

// Only published sites have cache entries. Indexed version reads make writes
// visible on every instance even when a notification was dropped. Old cache
// entries are never sufficient proof of the current admission policy.
var riskLimitsCache sync.Map
var riskPolicyCache sync.Map
var riskSnapshotMu sync.Mutex

func cachedRiskVersion(key riskSnapshotKey) int64 {
	var known int64
	if v, ok := riskLimitsCache.Load(key); ok {
		known = v.(riskLimitsSnapshot).version
	}
	if v, ok := riskPolicyCache.Load(key); ok {
		known = max(known, v.(riskPolicySnapshot).config.Version)
	}
	return known
}

// Cold reads can finish out of order across the two pools. A late result
// cannot replace a newer publication or lower the known version.
func storeRiskSnapshot(cache *sync.Map, key riskSnapshotKey, version int64, snapshot any) error {
	riskSnapshotMu.Lock()
	defer riskSnapshotMu.Unlock()
	if cachedRiskVersion(key) > version {
		return ErrRiskConflict
	}
	cache.Store(key, snapshot)
	return nil
}

// Only ingress shares concurrent version reads. Administrative and background
// work remains independent of the admission lane.
var admissionVersions = riskReadBatches[riskSnapshotKey, int64]{query: readRiskVersion}

func readRiskVersion(ctx context.Context, key riskSnapshotKey) (int64, error) {
	var state RiskConfigState
	err := key.DB.WithContext(ctx).Select("version").Where("site_id = ?", key.SiteID).Limit(1).Find(&state).Error
	return state.Version, err
}

func RiskVersion(ctx context.Context, siteID int) (int64, error) {
	version, err := readRiskVersion(ctx, riskSnapshotKey{DB, siteID})
	return checkedRiskVersion(siteID, version, err)
}

func checkedRiskVersion(siteID int, version int64, err error) (int64, error) {
	known := cachedRiskVersion(riskSnapshotKey{DB, siteID})
	if err != nil {
		// Compatibility with a database awaiting first migration. Never
		// downgrade an operational failure or lose a previously known limit.
		msg := strings.ToLower(err.Error())
		if known == 0 && (strings.Contains(msg, "no such table: risk_config_states") ||
			strings.Contains(msg, "error 1146") && strings.Contains(msg, ".risk_config_states' doesn't exist") ||
			strings.Contains(msg, `relation "risk_config_states" does not exist`)) {
			return 0, nil
		}
		return 0, err
	}
	// A confirmed rollback is a new, higher version. A smaller version
	// indicates a replica rollback or missing row, not a limit reset.
	if known > version {
		return 0, ErrRiskConflict
	}
	return version, nil
}

func GetRiskLimits(ctx context.Context, siteID, userID int, group string) (riskcfg.Limits, string, error) {
	limits, source, _, err := GetRiskAdmission(ctx, siteID, userID, group)
	return limits, source, err
}

// GetRiskAdmission resolves the business limits and the site-wide stop from
// the same publication. Disabled review never bypasses business admission.
func GetRiskAdmission(ctx context.Context, siteID, userID int, group string) (riskcfg.Limits, string, bool, error) {
	db := admissionDB()
	version, err := admissionVersions.read(ctx, riskSnapshotKey{db, siteID})
	version, err = checkedRiskVersion(siteID, version, err)
	if err != nil {
		return riskcfg.Limits{}, "", false, err
	}
	if version == 0 {
		return riskcfg.Limits{Mode: "disabled"}, "site", false, nil
	}
	key := riskSnapshotKey{DB, siteID}
	var snapshot riskLimitsSnapshot
	if cached, ok := riskLimitsCache.Load(key); ok {
		snapshot = cached.(riskLimitsSnapshot)
	}
	if snapshot.version != version {
		var state RiskConfigState
		if err := db.WithContext(ctx).Select("version", "admission").Where("site_id = ?", siteID).Take(&state).Error; err != nil {
			return riskcfg.Limits{}, "", false, err
		}
		snapshot = riskLimitsSnapshot{version: state.Version}
		if err := common.Unmarshal(state.Admission, &snapshot.admission); err != nil {
			return riskcfg.Limits{}, "", false, err
		}
		if state.Version < version || snapshot.admission.Limits.Mode == "" {
			return riskcfg.Limits{}, "", false, ErrRiskInvalid
		}
		if err := storeRiskSnapshot(&riskLimitsCache, key, snapshot.version, snapshot); err != nil {
			return riskcfg.Limits{}, "", false, err
		}
	}
	limit, source := snapshot.admission.resolve(userID, group)
	return limit, source, snapshot.admission.ReviewDisabled, nil
}

// RiskAccountLimits lets the administrative account view use the same
// publication as the rest of its response without occupying an ingress slot.
func RiskAccountLimits(cfg riskcfg.Config, userID int, group string) (riskcfg.Limits, string) {
	return admissionForPolicy(cfg).resolve(userID, group)
}

func (a riskAdmission) resolve(userID int, group string) (riskcfg.Limits, string) {
	if limit, ok := a.Users[strconv.Itoa(userID)]; ok {
		return limit, "user"
	}
	if limit, ok := a.Groups[group]; ok {
		return limit, "group"
	}
	return a.Limits, "site"
}

func (state RiskConfigState) config(tx *gorm.DB) (riskcfg.Config, error) {
	if state.Version == 0 {
		return riskcfg.Default(), nil
	}
	cfg, err := openRiskSettings(state.SiteID, state.Version, state.Published, false)
	if err == nil {
		return cfg, nil
	}
	// Never silently switch external providers. Only a second, immutable
	// copy of the exact currently authorized version is eligible for recovery.
	var revision RiskConfigRevision
	if tx.Where("site_id = ? AND version = ?", state.SiteID, state.Version).Take(&revision).Error != nil {
		return riskcfg.Config{}, err
	}
	return openRiskSettings(state.SiteID, state.Version, revision.Published, false)
}

// Return independent mutable collections even when the version is cached.
// A caller may safely redact a response or edit a draft without changing
// the policy used by an in-flight request.
func cloneRiskConfig(cfg riskcfg.Config) riskcfg.Config {
	cfg.Groups = maps.Clone(cfg.Groups)
	cfg.Users = maps.Clone(cfg.Users)
	cfg.ChannelErrors = maps.Clone(cfg.ChannelErrors)
	cfg.Nodes = slices.Clone(cfg.Nodes)
	for i, n := range cfg.Nodes {
		cfg.Nodes[i].Keys = slices.Clone(n.Keys)
		cfg.Nodes[i].Extensions = slices.Clone(n.Extensions)
	}
	cfg.Policies = slices.Clone(cfg.Policies)
	for i, p := range cfg.Policies {
		cfg.Policies[i].Nodes = slices.Clone(p.Nodes)
		cfg.Policies[i].Directions = slices.Clone(p.Directions)
		for j, d := range p.Directions {
			cfg.Policies[i].Directions[j].Categories = slices.Clone(d.Categories)
		}
	}
	return cfg
}

func GetRiskConfig(ctx context.Context, siteID int) (riskcfg.Config, error) {
	version, err := RiskVersion(ctx, siteID)
	if err != nil {
		return riskcfg.Config{}, err
	}
	return riskConfigAt(ctx, DB, siteID, version)
}

func riskConfigAt(ctx context.Context, db *gorm.DB, siteID int, version int64) (riskcfg.Config, error) {
	if version == 0 {
		return riskcfg.Default(), nil
	}
	key := riskSnapshotKey{DB, siteID}
	// A rotated or withdrawn decryption key must take effect even on a
	// cache hit. Environment variables cannot contain the NUL separator.
	keyring := sha256.Sum256([]byte(strings.Join(riskConfigSecrets(), "\x00")))
	if cached, ok := riskPolicyCache.Load(key); ok {
		snapshot := cached.(riskPolicySnapshot)
		if snapshot.config.Version == version && snapshot.keyring == keyring {
			return cloneRiskConfig(snapshot.config), nil
		}
		if snapshot.config.Version > version {
			return riskcfg.Config{}, ErrRiskConflict
		}
	}
	var state RiskConfigState
	tx := db.WithContext(ctx)
	if err := tx.Select("site_id", "version", "published").Where("site_id = ?", siteID).Take(&state).Error; err != nil {
		return riskcfg.Config{}, err
	}
	if state.Version < version {
		return riskcfg.Config{}, ErrRiskConflict
	}
	cfg, err := state.config(tx)
	if err != nil {
		return riskcfg.Config{}, err
	}
	if err := storeRiskSnapshot(&riskPolicyCache, key, cfg.Version, riskPolicySnapshot{cfg, keyring}); err != nil {
		return riskcfg.Config{}, err
	}
	return cloneRiskConfig(cfg), nil
}

type RiskConfigView struct {
	SiteID         int                  `json:"site_id"`
	Config         riskcfg.Config       `json:"config"`
	Draft          *riskcfg.Config      `json:"draft,omitempty"`
	Versions       []RiskConfigRevision `json:"versions"`
	Channels       int64                `json:"channels"`
	LegacyChannels int64                `json:"legacy_channels"`
	Users          int64                `json:"users"`
}

func LoadRiskConfigView(ctx context.Context, siteID int) (RiskConfigView, error) {
	view := RiskConfigView{SiteID: siteID}
	var state RiskConfigState
	db := DB.WithContext(ctx)
	if err := db.Where("site_id = ?", siteID).Limit(1).Find(&state).Error; err != nil {
		return view, err
	}
	cfg, err := state.config(db)
	if err != nil {
		return view, err
	}
	view.Config = ScrubRiskKeys(cfg)
	if len(state.Draft) > 0 {
		draft, err := openRiskSettings(siteID, state.Version, state.Draft, true)
		if err != nil {
			return view, err
		}
		safe := ScrubRiskKeys(draft)
		view.Draft = &safe
	}
	if err := db.Omit("published").Where("site_id = ?", siteID).Order("version DESC").Limit(100).Find(&view.Versions).Error; err != nil {
		return view, err
	}
	if err := db.Model(&Channel{}).Count(&view.Channels).Error; err != nil {
		return view, err
	}
	if err := db.Model(&Channel{}).Where("content_risk_enabled IS NULL").Count(&view.LegacyChannels).Error; err != nil {
		return view, err
	}
	if err := db.Model(&User{}).Where("site_id = ?", siteID).Count(&view.Users).Error; err != nil {
		return view, err
	}
	return view, nil
}

func WriteRiskConfig(ctx context.Context, siteID, actorID int, action string, cfg riskcfg.Config, version int64) error {
	if siteID < 0 || actorID <= 0 {
		return ErrRiskInvalid
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if siteID != 0 {
			var site Site
			if err := tx.Select("id").Where("id = ?", siteID).Take(&site).Error; err != nil {
				return err
			}
		}
		state := RiskConfigState{SiteID: siteID}
		result := lockForUpdate(tx).Where("site_id = ?", siteID).Limit(1).Find(&state)
		if result.Error != nil {
			return result.Error
		}
		audit := RiskConfigAudit{SiteID: siteID, ActorID: actorID, Action: action, Before: strconv.FormatInt(state.Version, 10)}
		switch action {
		case "rollback":
			if cfg.Version != state.Version {
				return ErrRiskConflict
			}
			var source RiskConfigRevision
			if err := tx.Where("site_id = ? AND version = ?", siteID, version).Take(&source).Error; err != nil {
				return err
			}
			old, err := openRiskSettings(siteID, version, source.Published, false)
			if err != nil {
				return err
			}
			cfg = old
			audit.Reason = fmt.Sprintf("restore version %d", version)
		case "draft", "publish", "preview":
			if cfg.Version != state.Version {
				return ErrRiskConflict
			}
			if err := state.restoreKeys(&cfg); err != nil {
				return err
			}
		default:
			return ErrRiskInvalid
		}
		if action != "draft" {
			if err := riskcfg.Validate(cfg); err != nil {
				return errors.Join(ErrRiskInvalid, err)
			}
			if action == "preview" {
				return nil
			}
			cfg.Version = state.Version + 1
			state.Version = cfg.Version
			data, err := sealRiskSettings(siteID, cfg, false)
			if err != nil {
				return err
			}
			state.Published = data
			state.Draft = nil
			state.Admission, err = common.Marshal(admissionForPolicy(cfg))
			if err != nil {
				return err
			}
			if err := tx.Create(&RiskConfigRevision{SiteID: siteID, ActorID: actorID, Version: cfg.Version, Published: data}).Error; err != nil {
				return err
			}
		} else {
			data, err := sealRiskSettings(siteID, cfg, true)
			if err != nil {
				return err
			}
			state.Draft = data
		}
		audit.After = strconv.FormatInt(state.Version, 10)
		if result.RowsAffected == 0 {
			if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
				if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(?))", firstRiskPublicationKey(siteID)).Error; err != nil {
					return err
				}
			}
			if err := tx.Create(&state).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Model(&RiskConfigState{}).Where("site_id = ?", siteID).Select("version", "admission", "published", "draft").Updates(state).Error; err != nil {
				return err
			}
		}
		return tx.Create(&audit).Error
	})
}
