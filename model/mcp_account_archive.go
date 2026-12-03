package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A successful migration is recorded only after all orphan batches commit.
// Interrupted or concurrent master startups can safely repeat each batch.
type mcpAccountArchiveMigration struct {
	ID int `gorm:"primaryKey;autoIncrement:false"`
}

type mcpAccountBinding struct {
	model   any
	column  string
	archive bool
}

// Redemption receipts are retained: replay also requires the original live
// delegation and a matching fingerprint. Identity-only business bindings keep
// their audit fields and once-only keys when the account is permanently gone.
var mcpAccountBindings = []mcpAccountBinding{
	{&MCPCredential{}, "owner_id", false},
	{&MCPAPIKeyCreateReceipt{}, "owner_id", false},
	{&MCPSubscriptionReceipt{}, "owner_id", true},
	{&MCPSubscriptionReceipt{}, "user_id", true},
	{&MCPSurveyEvidence{}, "user_id", true},
}

func (b mcpAccountBinding) records(db *gorm.DB) *gorm.DB {
	q := db.Model(b.model)
	if b.archive {
		q = q.Where("archived_at = 0")
	}
	return q
}

func (b mcpAccountBinding) retire(q *gorm.DB, now int64) error {
	if b.archive {
		return q.UpdateColumn("archived_at", now).Error
	}
	return q.Delete(b.model).Error
}

func archiveMCPOrphanAccounts(db *gorm.DB) error {
	var completed int64
	if err := db.Model(&mcpAccountArchiveMigration{}).Where("id = ?", 1).Count(&completed).Error; err != nil || completed != 0 {
		return err
	}
	now := common.GetTimestamp()
	for _, binding := range mcpAccountBindings {
		if err := binding.retireOrphans(db, now); err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&mcpAccountArchiveMigration{ID: 1}).Error
}

func (b mcpAccountBinding) retireOrphans(db *gorm.DB, now int64) error {
	col := clause.Column{Name: b.column}
	// Soft-deleted users still own their history and can be restored.
	accounts := db.Unscoped().Model(&User{}).Select("id")
	orphan := b.records(db).Where("? NOT IN (?)", col, accounts)
	// Limit actual writes, including when one orphan account owns a large
	// ledger. Recheck the orphan predicate at mutation time.
	var afterID int
	var afterKey string
	for {
		query := orphan.Session(&gorm.Session{})
		write := orphan.Session(&gorm.Session{})
		switch b.model.(type) {
		case *MCPCredential, *MCPSurveyEvidence:
			var ids []int
			if err := query.Where("id > ?", afterID).Order("id").Limit(128).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			afterID = ids[len(ids)-1]
			if err := b.retire(write.Where("id IN ?", ids), now); err != nil {
				return err
			}
		default:
			var receipts []struct {
				OwnerID    int
				RequestKey string
			}
			if afterKey != "" {
				query = query.Where("owner_id > ? OR (owner_id = ? AND request_key > ?)", afterID, afterID, afterKey)
			}
			if err := query.Select("owner_id, request_key").Order("owner_id, request_key").Limit(128).Find(&receipts).Error; err != nil {
				return err
			}
			if len(receipts) == 0 {
				return nil
			}
			keys := make([][]any, 0, len(receipts))
			for _, receipt := range receipts {
				keys = append(keys, []any{receipt.OwnerID, receipt.RequestKey})
			}
			last := receipts[len(receipts)-1]
			afterID, afterKey = last.OwnerID, last.RequestKey
			if err := b.retire(write.Where("(owner_id, request_key) IN ?", keys), now); err != nil {
				return err
			}
		}
	}
}
