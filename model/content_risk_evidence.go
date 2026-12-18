package model

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Chunks live exclusively in the main database. Neither LOG_DB nor a request
// body logging option participates in evidence durability or cleanup.
const riskChunkSize = 128 * 1024

type riskChunk struct {
	EventID    int `gorm:"primaryKey;autoIncrement:false"`
	Part       int `gorm:"primaryKey;autoIncrement:false"`
	Ciphertext []byte
}

type RiskStorage struct {
	SiteID            int    `json:"site_id" gorm:"primaryKey;autoIncrement:false"`
	UsedBytes         int64  `json:"used_bytes"`
	LastCleanup       int64  `json:"last_cleanup"`
	LastDeleted       int    `json:"last_deleted"`
	MissingCount      int64  `json:"missing_count"`
	LastWarning       int64  `json:"last_warning"`
	LastExpiryWarning int64  `json:"last_expiry_warning"`
	PendingExpiry     int64  `json:"pending_expiry"`
	EvidenceKeyReady  bool   `json:"evidence_key_ready" gorm:"-"`
	FreeBytes         uint64 `json:"free_bytes" gorm:"-"`
}

func RiskStorageStats(siteID int) (RiskStorage, error) {
	s := RiskStorage{SiteID: siteID}
	err := DB.Where("site_id = ?", siteID).Limit(1).Find(&s).Error
	s.FreeBytes = common.GetDiskSpaceInfo().Free
	s.EvidenceKeyReady = len(evidenceCiphers()) > 0
	return s, err
}

func lockRiskStorage(tx *gorm.DB, siteID int) (RiskStorage, error) {
	s := RiskStorage{SiteID: siteID}
	err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&s).Error
	if err != nil {
		return s, err
	}
	err = lockForUpdate(tx).Where("site_id = ?", siteID).Take(&s).Error
	return s, err
}

// A newly prepended secret immediately rotates writes. Keep the previous
// secrets through the retention window. Per-boot random keys are intentionally
// excluded: otherwise a restart could destroy already-counted evidence.
func evidenceCiphers() []cipher.AEAD {
	var keys []string
	if configured := os.Getenv("CONTENT_RISK_EVIDENCE_KEYS"); configured != "" {
		keys = strings.Split(configured, ",")
	} else if secret := os.Getenv("CRYPTO_SECRET"); secret != "" {
		keys = []string{secret}
	} else {
		keys = []string{os.Getenv("SESSION_SECRET")}
	}
	var result []cipher.AEAD
	for i, key := range keys {
		key = strings.TrimSpace(key)
		if len(key) < 32 {
			if i == 0 {
				return nil
			}
			continue
		}
		digest := sha256.Sum256([]byte("lemonhub/content-risk/evidence/v1\x00" + key))
		block, err := aes.NewCipher(digest[:])
		if err != nil {
			return nil
		}
		gcm, err := cipher.NewGCMWithRandomNonce(block)
		if err != nil {
			return nil
		}
		result = append(result, gcm)
	}
	return result
}

func evidenceAAD(e *RiskEvent, part int) []byte {
	// Existing rows predate the version column. New evidence additionally
	// binds the account and original request to the authenticated ciphertext.
	if e.EvidenceVersion == 0 {
		return fmt.Appendf(nil, "evidence:v1:%d:%d:%d:%d", e.SiteID, e.ID, part, e.EvidenceBytes)
	}
	return fmt.Appendf(nil, "evidence:v2:%d:%d:%d:%d:%d:%s", e.SiteID, e.ID, part, e.EvidenceBytes, e.UserID, e.RequestID)
}

func saveEvidence(tx *gorm.DB, s RiskStorage, e *RiskEvent, raw []byte, cfg riskcfg.Config) error {
	keys := evidenceCiphers()
	size := int64(len(raw))
	// Reserve extra space for each nonce, authentication tag, row and index,
	// plus one page per event, before issuing any chunk writes.
	reserve := size + ((size+riskChunkSize-1)/riskChunkSize)*512 + 4096
	switch {
	case e.EvidenceReason != "":
		// Preserve the reason supplied by the failed-write retry.
	case size == 0 || size > 128<<20:
		e.EvidenceReason = "snapshot_unavailable"
	case len(keys) == 0:
		e.EvidenceReason = "encryption_key_unavailable"
	case reserve > cfg.MaxStorageBytes-s.UsedBytes:
		e.EvidenceReason = "capacity_exceeded"
	case cfg.MinFreeBytes > 0 && common.GetDiskSpaceInfo().Free < uint64(cfg.MinFreeBytes)+uint64(reserve):
		e.EvidenceReason = "disk_low"
	}
	if e.EvidenceReason != "" {
		e.EvidenceStatus = "missing"
		s.MissingCount++
		if now := time.Now().Unix(); s.LastWarning+300 <= now {
			s.LastWarning = now
			common.SysError(fmt.Sprintf("risk evidence unavailable for site %d (%s), cumulative missing %d", e.SiteID, e.EvidenceReason, s.MissingCount))
		}
	} else {
		s.UsedBytes += reserve
		e.EvidenceStatus = "saved"
		e.EvidenceBytes = size
		e.EvidenceVersion = 2
		e.ReservedBytes = reserve
	}
	if err := tx.Model(&s).Where("site_id = ?", s.SiteID).Updates(map[string]any{"used_bytes": s.UsedBytes, "missing_count": s.MissingCount, "last_warning": s.LastWarning}).Error; err != nil {
		return err
	}
	if e.EvidenceStatus == "saved" {
		for part := 0; len(raw) > 0; part++ {
			n := min(len(raw), riskChunkSize)
			data := keys[0].Seal(nil, nil, raw[:n], evidenceAAD(e, part))
			if err := tx.Create(&riskChunk{EventID: e.ID, Part: part, Ciphertext: data}).Error; err != nil {
				return err
			}
			raw = raw[n:]
		}
	}
	return tx.Model(&RiskEvent{}).Where("id = ?", e.ID).Updates(map[string]any{
		"evidence_version": e.EvidenceVersion, "evidence_status": e.EvidenceStatus, "evidence_bytes": e.EvidenceBytes, "evidence_reason": e.EvidenceReason, "reserved_bytes": e.ReservedBytes,
	}).Error
}

var ErrRiskEvidenceUnavailable = errors.New("risk evidence unavailable")

// Reserve independent slots for review reads. A large export must not fill
// the gateway's request handler or database pools.
var riskEvidenceReaders = make(chan struct{}, 4)

// RiskEvidence authenticates chunk position and total length. Do not return
// even a prefix when the audit insert, verification or a concurrent read fails.
func RiskEvidence(siteID, id, actorID int, copying bool) ([]byte, error) {
	raw, _, err := readRiskEvidence(siteID, id, actorID, copying, 0, 0)
	return raw, err
}

// RiskEvidenceRange accepts a byte cursor returned by the previous page. A
// page may end slightly early to keep the next cursor on a UTF-8 boundary.
func RiskEvidenceRange(siteID, id, actorID, offset, limit int) (text string, next, total int, err error) {
	if offset < 0 || limit < utf8.UTFMax || limit > 1<<20 {
		return "", 0, 0, ErrRiskInvalid
	}
	raw, total, err := readRiskEvidence(siteID, id, actorID, false, offset, limit)
	if err != nil {
		return "", 0, 0, err
	}
	if !utf8.RuneStart(raw[0]) {
		return "", 0, 0, ErrRiskInvalid
	}
	if offset+len(raw) < total {
		end := len(raw) - 1
		for end > 0 && !utf8.RuneStart(raw[end]) {
			end--
		}
		if !utf8.FullRune(raw[end:]) {
			raw = raw[:end]
		}
	}
	if !utf8.Valid(raw) {
		return "", 0, 0, ErrRiskEvidenceUnavailable
	}
	return string(raw), offset + len(raw), total, nil
}

func readRiskEvidence(siteID, id, actorID int, copying bool, offset, limit int) ([]byte, int, error) {
	if actorID <= 0 || id <= 0 {
		return nil, 0, ErrRiskEvidenceUnavailable
	}
	select {
	case riskEvidenceReaders <- struct{}{}:
		defer func() { <-riskEvidenceReaders }()
	default:
		return nil, 0, ErrRiskEvidenceUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var raw []byte
	var total int
	err := riskTransaction(DB.WithContext(ctx), siteID, func(tx *gorm.DB) error {
		var e RiskEvent
		err := lockForUpdate(tx).Select("id", "site_id", "user_id", "request_id", "evidence_bytes", "evidence_version").Where("site_id = ? AND id = ? AND evidence_status = ?", siteID, id, "saved").Take(&e).Error
		if err != nil {
			return err
		}
		total = int(e.EvidenceBytes)
		raw, err = authenticateRiskEvidence(tx, &e, offset, limit, true)
		if err != nil {
			return err
		}
		action := "view"
		if copying {
			action = "copy"
		}
		return writeRiskHistory(tx, &e, actorID, action, "")
	})
	if err != nil {
		return nil, 0, err
	}
	return raw, total, nil
}

// The caller holds the event row lock to exclude cleanup. Enforcement reads
// every chunk, but retains at most one chunk of plaintext at a time.
func authenticateRiskEvidence(tx *gorm.DB, e *RiskEvent, offset, limit int, collect bool) ([]byte, error) {
	keys := evidenceCiphers()
	if len(keys) == 0 || e.EvidenceBytes <= 0 || e.EvidenceBytes > 128<<20 || (e.EvidenceVersion != 0 && e.EvidenceVersion != 2) {
		return nil, ErrRiskEvidenceUnavailable
	}
	total := int(e.EvidenceBytes)
	if offset < 0 || offset >= total {
		return nil, ErrRiskInvalid
	}
	size := total - offset
	if limit > 0 {
		size = min(limit, size)
	}
	var raw []byte
	if collect {
		raw = make([]byte, 0, size)
	}
	first, last := offset/riskChunkSize, (offset+size-1)/riskChunkSize
	rows, err := tx.Model(&riskChunk{}).Where("event_id = ? AND part BETWEEN ? AND ?", e.ID, first, last).Order("part ASC").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	part := first
	for rows.Next() {
		var chunk riskChunk
		if err := tx.ScanRows(rows, &chunk); err != nil {
			return nil, err
		}
		pos := part * riskChunkSize
		want := min(riskChunkSize, total-pos)
		if chunk.Part != part || len(chunk.Ciphertext) != want+keys[0].Overhead() {
			return nil, ErrRiskEvidenceUnavailable
		}
		var clear []byte
		for _, k := range keys {
			clear, err = k.Open(nil, nil, chunk.Ciphertext, evidenceAAD(e, part))
			if err == nil {
				break
			}
		}
		if err != nil || len(clear) != want {
			return nil, ErrRiskEvidenceUnavailable
		}
		if collect {
			start := max(0, offset-pos)
			end := min(len(clear), offset+size-pos)
			raw = append(raw, clear[start:end]...)
		}
		part++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if part != last+1 {
		return nil, ErrRiskEvidenceUnavailable
	}
	return raw, nil
}

func CleanRiskEvidence(ctx context.Context, siteID, actorID int, cfg riskcfg.Config) (int, error) {
	if cfg.RetentionDays <= 0 || cfg.MaxStorageBytes <= 0 || cfg.LowWater < 1 || cfg.LowWater >= cfg.HighWater || cfg.HighWater > 100 {
		return 0, ErrRiskInvalid
	}
	now := time.Now().Unix()
	cutoff := now - int64(cfg.RetentionDays)*86400
	target := cfg.MaxStorageBytes * int64(cfg.LowWater) / 100
	total := 0
	pressure := false
	for {
		deleted := 0
		var more bool
		err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			s, err := lockRiskStorage(tx, siteID)
			if err != nil {
				return err
			}
			pressure = pressure || s.UsedBytes >= cfg.MaxStorageBytes*int64(cfg.HighWater)/100
			if total == 0 {
				if err := tx.Model(&RiskEvent{}).Where("site_id = ? AND evidence_status = ? AND status = ? AND created_at <= ?", siteID, "saved", "pending", cutoff+86400).Count(&s.PendingExpiry).Error; err != nil {
					return err
				}
				if s.PendingExpiry > 0 && s.LastExpiryWarning+86400 <= now {
					s.LastExpiryWarning = now
					common.SysError(fmt.Sprintf("risk evidence nearing expiry on site %d, %d pending reviews", siteID, s.PendingExpiry))
				}
			}
			// Always expire aged records first. Under capacity pressure prefer
			// completed reviews, but never bypass the storage limit.
			q := lockForUpdate(tx).Select("id", "site_id", "user_id", "status", "created_at", "reserved_bytes").
				Where("site_id = ? AND evidence_status = ?", siteID, "saved").
				Order("created_at ASC,id ASC").Limit(32).Session(&gorm.Session{})
			var candidates []RiskEvent
			if err := q.Where("created_at <= ?", cutoff).Find(&candidates).Error; err != nil {
				return err
			}
			if len(candidates) == 0 && pressure && s.UsedBytes > target {
				if err := q.Where("status <> ?", "pending").Find(&candidates).Error; err != nil {
					return err
				}
				if len(candidates) == 0 {
					if err := q.Find(&candidates).Error; err != nil {
						return err
					}
				}
			}
			for _, e := range candidates {
				if e.CreatedAt > cutoff && (!pressure || s.UsedBytes <= target) {
					break
				}
				if err := tx.Where("event_id = ?", e.ID).Delete(&riskChunk{}).Error; err != nil {
					return err
				}
				if err := tx.Model(&e).Updates(map[string]any{"evidence_status": "expired", "auto_pending": false}).Error; err != nil {
					return err
				}
				if err := writeRiskHistory(tx, &e, actorID, "cleanup", ""); err != nil {
					return err
				}
				s.UsedBytes -= e.ReservedBytes
				if e.Status == "pending" && e.CreatedAt <= cutoff+86400 && s.PendingExpiry > 0 {
					s.PendingExpiry--
				}
				deleted++
			}
			if s.UsedBytes < 0 {
				return errors.New("inconsistent risk evidence usage")
			}
			more = deleted == 32 || deleted > 0 && pressure && s.UsedBytes > target
			return tx.Model(&s).Where("site_id = ?", siteID).Updates(map[string]any{
				"used_bytes": s.UsedBytes, "last_cleanup": now, "last_deleted": total + deleted,
				"pending_expiry": s.PendingExpiry, "last_expiry_warning": s.LastExpiryWarning,
			}).Error
		})
		if err != nil {
			return total, err
		}
		total += deleted
		if !more {
			return total, nil
		}
	}
}
