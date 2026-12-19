package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

var (
	ErrToolProbeDisabled = errors.New("tool probes disabled")
	ErrToolProbeChanged  = errors.New("tool strategy or probe changed")
	ErrToolProbeRunning  = errors.New("tool probe already running")
	ErrToolProbeCooldown = errors.New("tool probe cooling down")
	ErrToolProbeBudget   = errors.New("tool probe budget exhausted")
)

// Both switches and a positive budget are required to send paid challenges.
// Learning from normal requests is independent of these settings.
type ToolProbeSettings struct {
	ID                 int   `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Enabled            bool  `json:"enabled"`
	ProbesEnabled      bool  `json:"probes_enabled"`
	GeminiOnly         bool  `json:"gemini_only"`
	DailyTokens        int64 `json:"daily_tokens"`
	ChannelDailyTokens int64 `json:"channel_daily_tokens"`
	CooldownHours      int   `json:"cooldown_hours"`
}

// ToolProbe stores only test metadata. It never contains user input or credentials.
type ToolProbe struct {
	ID               int    `json:"id" gorm:"primaryKey"`
	UpstreamHash     string `json:"-" gorm:"size:64;index"`
	ChannelID        int    `json:"channel_id"`
	Reason           string `json:"reason" gorm:"size:24"`
	UpstreamProtocol string `json:"upstream_protocol" gorm:"size:16"`
	Result           string `json:"result" gorm:"size:32"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	ReservedTokens   int    `json:"reserved_tokens"`
	Tokens           int    `json:"tokens"`
	StartedAt        int64  `json:"started_at" gorm:"index"`
	FinishedAt       int64  `json:"finished_at"`
}

// The former shared tables retain operator consent and all charges from the
// current UTC day. Unused columns on upgraded databases are left untouched.
func (ToolProbeSettings) TableName(namer schema.Namer) string {
	return namer.TableName("CapabilitySettings")
}

func (ToolProbe) TableName(namer schema.Namer) string {
	return namer.TableName("CapabilityProbe")
}

func defaultToolProbeSettings() ToolProbeSettings {
	return ToolProbeSettings{ID: 1, Enabled: true, CooldownHours: 24}
}

func GetToolProbeSettings() (ToolProbeSettings, error) {
	var settings ToolProbeSettings
	res := DB.Limit(1).Find(&settings, 1)
	if res.Error != nil {
		return ToolProbeSettings{}, res.Error
	}
	if res.RowsAffected == 0 {
		return defaultToolProbeSettings(), nil
	}
	return settings, nil
}

func SaveToolProbeSettings(settings ToolProbeSettings) error {
	settings.ID = 1
	return DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&settings).Error
}

// Compare the exact scope and budget that the administrator reviewed. The
// initial insert also serializes first saves and takes SQLite's writer lock.
func ReplaceToolProbeSettings(ctx context.Context, expected, next ToolProbeSettings) error {
	expected.ID, next.ID = 1, 1
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		initial := defaultToolProbeSettings()
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
			return err
		}
		var current ToolProbeSettings
		if err := lockForUpdate(tx).First(&current, 1).Error; err != nil {
			return err
		}
		if current != expected {
			return ErrToolProbeChanged
		}
		return tx.Model(&current).Select("*").Omit("id").Updates(next).Error
	})
}

// A crash, timeout or missing usage leaves the full reservation in the ledger.
// A completed probe with known usage is charged for the actual tokens instead.
const toolProbeCharge = "CASE WHEN tokens > 0 THEN tokens ELSE reserved_tokens END"

func toolProbeUsageToday(tx *gorm.DB, now int64) (int64, map[int]int64, error) {
	var rows []struct {
		ChannelID  int
		UsedTokens int64
	}
	utcMidnight := now - now%86400
	err := tx.Model(&ToolProbe{}).Where("started_at >= ?", utcMidnight).
		Select("channel_id, SUM(" + toolProbeCharge + ") AS used_tokens").
		Group("channel_id").Scan(&rows).Error
	if err != nil {
		return 0, nil, err
	}
	byChannel := make(map[int]int64, len(rows))
	var total int64
	for _, row := range rows {
		byChannel[row.ChannelID] = row.UsedTokens
		total = common.SumTokenCountsForStatistics(total, row.UsedTokens)
	}
	return total, byChannel, nil
}

func ToolProbeUsageToday() (int64, map[int]int64, error) {
	return toolProbeUsageToday(DB, GetDBTimestamp())
}

// Probe admission needs two numbers, not a map of all participating channels.
// Use one snapshot for the global and channel totals, including active leases.
func toolProbeUsage(tx *gorm.DB, now int64, channelID int) (int64, int64, error) {
	var usage struct {
		Total         int64
		ChannelTokens int64
	}
	err := tx.Model(&ToolProbe{}).Where("started_at >= ?", now-now%86400).
		Select("COALESCE(SUM("+toolProbeCharge+"), 0) AS total, "+
			"COALESCE(SUM(CASE WHEN channel_id = ? THEN "+toolProbeCharge+" ELSE 0 END), 0) AS channel_tokens", channelID).
		Scan(&usage).Error
	return usage.Total, usage.ChannelTokens, err
}

// Keep the original lease length so reservations made before an upgrade
// remain exclusive across workers, including at UTC midnight.
const toolProbeLeaseSeconds = 660

func RecentToolProbes() ([]ToolProbe, error) {
	var probes []ToolProbe
	if err := DB.Where("reason = ?", "tool").Order("id DESC").Limit(50).Find(&probes).Error; err != nil {
		return nil, err
	}
	now := GetDBTimestamp()
	for i := range probes {
		if probes[i].FinishedAt == 0 && probes[i].StartedAt+toolProbeLeaseSeconds <= now {
			probes[i].Result = "expired"
		}
	}
	return probes, nil
}
