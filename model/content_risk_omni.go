package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RiskOmniDaily aggregates provider calls per site, UTC day and credential.
// The caller supplies a site-scoped digest. No credential or input is stored.
type RiskOmniDaily struct {
	SiteID          int    `json:"-" gorm:"primaryKey;autoIncrement:false;not null"`
	Day             int64  `json:"day" gorm:"primaryKey;autoIncrement:false;not null"`
	KeyHash         string `json:"-" gorm:"type:char(64);primaryKey;not null"`
	ReportedTokens  int64  `json:"reported_tokens" gorm:"not null"`
	EstimatedTokens int64  `json:"estimated_tokens" gorm:"not null"`
	Calls           int64  `json:"calls" gorm:"not null"`
	ReportedCalls   int64  `json:"reported_calls" gorm:"not null"`
	FailedCalls     int64  `json:"failed_calls" gorm:"not null"`
	FailedTokens    int64  `json:"failed_tokens" gorm:"not null"`
	UncountedCalls  int64  `json:"uncounted_calls" gorm:"not null"`
}

// Keep the update atomic across instances. SQLite would otherwise promote
// overflowing sums to floating point, losing the integer counter.
func riskOmniIncrement(name string, delta int64) clause.Assignment {
	column := clause.Column{Table: clause.CurrentTable, Name: name}
	return clause.Assignment{
		Column: clause.Column{Name: name},
		Value:  gorm.Expr("CASE WHEN ? > ? THEN ? ELSE ? + ? END", column, math.MaxInt64-delta, int64(math.MaxInt64), column, delta),
	}
}

func AddRiskOmniDaily(ctx context.Context, row RiskOmniDaily) error {
	if row.SiteID < 0 || row.Day < 0 || row.Day%86400 != 0 || len(row.KeyHash) != 2*sha256.Size {
		return ErrRiskInvalid
	}
	if _, err := hex.DecodeString(row.KeyHash); err != nil {
		return ErrRiskInvalid
	}
	if row.Calls <= 0 || min(row.ReportedTokens, row.EstimatedTokens, row.FailedTokens, row.ReportedCalls, row.FailedCalls, row.UncountedCalls) < 0 {
		return ErrRiskInvalid
	}
	// Subtract each class only after checking it fits the remaining count.
	if row.FailedCalls > row.Calls || row.ReportedCalls > row.Calls-row.FailedCalls {
		return ErrRiskInvalid
	}
	unreported := row.Calls - row.FailedCalls - row.ReportedCalls
	if row.UncountedCalls > unreported || row.EstimatedTokens > 0 && row.UncountedCalls == unreported ||
		row.ReportedTokens > 0 && row.ReportedCalls == 0 || row.FailedTokens > 0 && row.FailedCalls == 0 {
		return ErrRiskInvalid
	}
	row.KeyHash = strings.ToLower(row.KeyHash)
	return DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "site_id"}, {Name: "day"}, {Name: "key_hash"}},
		DoUpdates: clause.Set{
			riskOmniIncrement("reported_tokens", row.ReportedTokens),
			riskOmniIncrement("estimated_tokens", row.EstimatedTokens),
			riskOmniIncrement("calls", row.Calls),
			riskOmniIncrement("reported_calls", row.ReportedCalls),
			riskOmniIncrement("failed_calls", row.FailedCalls),
			riskOmniIncrement("failed_tokens", row.FailedTokens),
			riskOmniIncrement("uncounted_calls", row.UncountedCalls),
		},
	}).Create(&row).Error
}

func ListRiskOmniDaily(ctx context.Context, site int, day int64) ([]RiskOmniDaily, error) {
	if site < 0 || day < 0 || day%86400 != 0 {
		return nil, ErrRiskInvalid
	}
	var rows []RiskOmniDaily
	err := DB.WithContext(ctx).Where(map[string]any{"site_id": site, "day": day}).Order("key_hash").Find(&rows).Error
	return rows, err
}
