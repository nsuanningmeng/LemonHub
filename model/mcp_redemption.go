package model

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MCPRedemptionCreateScope = "redemption_create"
	MCPRedemptionReadScope   = "redemption_read"
	MCPRedemptionUpdateScope = "redemption_update"
)

var (
	ErrMCPRedemptionInput      = errors.New("invalid redemption name, amount, expiry, status or request parameters")
	ErrMCPRedemptionConflict   = errors.New("redemption request key already used with different parameters or delegation")
	ErrMCPRedemptionUsed       = errors.New("only unused main-site redemption codes can be edited")
	ErrMCPRedemptionCompliance = errors.New("payment compliance confirmation required")
)

// Retain the IDs, not bearer codes. Even a delayed retry after a code is
// redeemed or deleted must never mint a second batch for the same operation.
type MCPRedemptionReceipt struct {
	OwnerID               int    `gorm:"primaryKey;autoIncrement:false"`
	RequestKey            string `gorm:"primaryKey;type:char(36)"`
	CredentialID          int    `gorm:"not null"`
	DelegationFingerprint string `gorm:"type:char(64);not null"`
	Name                  string `gorm:"type:varchar(80);not null"`
	QuotaUnits            int    `gorm:"type:bigint;not null"`
	Count                 int    `gorm:"not null"`
	ExpiredTime           int64  `gorm:"type:bigint;not null"`
	IssuedIDs             string `gorm:"type:text;not null"`
	CreatedAt             int64  `gorm:"autoCreateTime"`
}

type MCPRedemptionCode struct {
	ID  int    `json:"id"`
	Key string `json:"key,omitempty"`
}

type MCPRedemptionBatch struct {
	Codes    []MCPRedemptionCode `json:"codes"`
	Replayed bool                `json:"replayed"`
}

func validMCPRedemptionName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 20 &&
		strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}

func CreateMCPRedemptions(ctx context.Context, principal *MCPCredential, requestKey, name string, quota, count int, expiredTime int64) (*MCPRedemptionBatch, error) {
	if !ValidMCPRequestKey(requestKey) || !validMCPRedemptionName(name) ||
		count < 1 || count > MaxRedemptionBatchSize || quota < 1 || quota > common.MaxWalletQuota || expiredTime < 0 || expiredTime > common.MaxWalletQuota {
		return nil, ErrMCPRedemptionInput
	}
	var batch MCPRedemptionBatch
	// SQL traces of successful or failed inserts must not contain spendable keys.
	db := redemptionSecretDB(DB.WithContext(ctx))
	err := db.Transaction(func(tx *gorm.DB) error {
		grant, err := lockMCPToolGrant(tx, principal, MCPRedemptionCreateScope)
		if err != nil {
			return err
		}
		if !operation_setting.IsPaymentComplianceConfirmed() {
			return ErrMCPRedemptionCompliance
		}
		// Legacy engines can recycle deleted numeric IDs. The server-only random
		// credential identity survives OAuth rotation but changes on a new grant.
		fingerprint := mcpOAuthDigest("redemption-receipt-issuer/v1:" + grant.SecretHash)
		claim := MCPRedemptionReceipt{
			OwnerID: grant.OwnerID, CredentialID: grant.ID, DelegationFingerprint: fingerprint,
			RequestKey: requestKey, Name: name, QuotaUnits: quota, Count: count, ExpiredTime: expiredTime,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim).Error; err != nil {
			return err
		}
		var receipt MCPRedemptionReceipt
		if err := lockForUpdate(tx).Where("owner_id = ? AND request_key = ?", grant.OwnerID, requestKey).Take(&receipt).Error; err != nil {
			return err
		}
		if receipt.CredentialID != grant.ID || receipt.DelegationFingerprint != fingerprint ||
			receipt.Name != name || receipt.QuotaUnits != quota || receipt.Count != count || receipt.ExpiredTime != expiredTime {
			return ErrMCPRedemptionConflict
		}
		if receipt.IssuedIDs != "" {
			batch.Replayed = true
			batch.Codes, err = receipt.usableCodes(tx)
			if err != nil {
				return err
			}
		} else {
			if expiredTime != 0 && expiredTime < common.GetTimestamp() {
				return ErrMCPRedemptionInput
			}
			issued, err := generateRedemptionsTx(tx, 0, grant.OwnerID, name, quota, count, expiredTime, 0)
			if err != nil {
				return err
			}
			ids := make([]int, len(issued))
			for i, record := range issued {
				ids[i] = record.Id
				batch.Codes = append(batch.Codes, MCPRedemptionCode{ID: record.Id, Key: record.Key})
			}
			data, err := common.Marshal(ids)
			if err != nil {
				return err
			}
			persist := tx.Model(&receipt).Where("issued_ids = ?", "").Update("issued_ids", string(data))
			if persist.Error != nil {
				return persist.Error
			}
			if persist.RowsAffected != 1 {
				return errors.New("redemption receipt could not be confirmed")
			}
		}
		if grant.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &batch, nil
}

// Return each original ID in issuance order. A consumed, disabled, expired or
// deleted code remains in the receipt without exposing a bearer key.
func (r *MCPRedemptionReceipt) usableCodes(tx *gorm.DB) ([]MCPRedemptionCode, error) {
	var ids []int
	if len(r.IssuedIDs) > MaxRedemptionBatchSize*21+1 || common.UnmarshalJsonStr(r.IssuedIDs, &ids) != nil || len(ids) != r.Count {
		return nil, errors.New("invalid persisted redemption receipt")
	}
	var available []MCPRedemptionCode
	if err := lockForUpdate(tx).Model(&Redemption{}).Select("id", "key").
		Where("id IN ? AND site_id = 0 AND user_id = ? AND status = ?", ids, r.OwnerID, common.RedemptionCodeStatusEnabled).
		Where("COALESCE(cost_amount, 0) = 0 AND COALESCE(redeemed_time, 0) = 0 AND COALESCE(used_user_id, 0) = 0").
		Where("(COALESCE(expired_time, 0) = 0 OR expired_time >= ?)", common.GetTimestamp()).Find(&available).Error; err != nil {
		return nil, err
	}
	keys := make(map[int]string, len(available))
	for _, code := range available {
		keys[code.ID] = code.Key
	}
	codes := make([]MCPRedemptionCode, len(ids))
	for i, id := range ids {
		codes[i] = MCPRedemptionCode{ID: id, Key: keys[id]}
	}
	return codes, nil
}

type MCPRedemptionInfo struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	QuotaUnits   int    `json:"quota_units" gorm:"column:quota"`
	Status       int    `json:"status"`
	CreatedTime  int64  `json:"created_time"`
	ExpiredTime  int64  `json:"expired_time"`
	RedeemedTime int64  `json:"redeemed_time"`
	UsedUserID   int    `json:"used_user_id"`
	Revision     string `json:"revision,omitempty" gorm:"-"`
}

func mcpRedemptionMetadataQuery(db *gorm.DB) *gorm.DB {
	return db.Model(&Redemption{}).
		Select("id, quota, status, created_time, expired_time, redeemed_time, used_user_id, " + boundedCatalogText("name", 512)).
		Where("site_id = 0 AND COALESCE(cost_amount, 0) = 0")
}

func (r *MCPRedemptionInfo) setRevision() error {
	if err := validateMCPAdminCatalogText(r.Name); err != nil {
		return err
	}
	var err error
	r.Revision, err = MCPRecordRevision([]any{"redemption", r.ID, r.Name, r.QuotaUnits, r.Status, r.CreatedTime, r.ExpiredTime, r.RedeemedTime, r.UsedUserID})
	return err
}

func readMCPRedemption(db *gorm.DB, id int) (*MCPRedemptionInfo, error) {
	var info MCPRedemptionInfo
	if err := mcpRedemptionMetadataQuery(db).Where("id = ?", id).Take(&info).Error; err != nil {
		return nil, err
	}
	return &info, info.setRevision()
}

func GetMCPRedemption(ctx context.Context, id int) (*MCPRedemptionInfo, error) {
	return readMCPRedemption(DB.WithContext(ctx), id)
}

type MCPRedemptionPage struct {
	Codes   []MCPRedemptionInfo `json:"codes"`
	HasMore bool                `json:"has_more"`
}

func ListMCPRedemptions(ctx context.Context, afterID, limit int) (*MCPRedemptionPage, error) {
	if afterID < 0 || limit < 1 || limit > 100 {
		return nil, ErrMCPRedemptionInput
	}
	codes := make([]MCPRedemptionInfo, 0, limit+1)
	if err := mcpRedemptionMetadataQuery(DB.WithContext(ctx)).Where("id > ?", afterID).
		Order("id ASC").Limit(limit + 1).Find(&codes).Error; err != nil {
		return nil, err
	}
	more := len(codes) > limit
	if more {
		codes = codes[:limit]
	}
	budget := MCPAdminMaxResponseBytes - 64
	for i := range codes {
		if err := codes[i].setRevision(); err != nil {
			return nil, err
		}
		data, err := common.Marshal(codes[i])
		if err != nil {
			return nil, err
		}
		budget -= len(data) + 1
		if budget < 0 {
			codes, more = codes[:i], true
			break
		}
	}
	return &MCPRedemptionPage{Codes: codes, HasMore: more}, nil
}

type MCPRedemptionPatch struct {
	Name        *string
	QuotaUnits  *int
	Status      *int
	ExpiredTime *int
}

func UpdateMCPRedemption(ctx context.Context, principal *MCPCredential, id int, revision string, patch MCPRedemptionPatch) (*MCPRedemptionInfo, error) {
	values := map[string]any{}
	if patch.Name != nil {
		if !validMCPRedemptionName(*patch.Name) {
			return nil, ErrMCPRedemptionInput
		}
		values["name"] = *patch.Name
	}
	if patch.QuotaUnits != nil {
		if *patch.QuotaUnits < 1 || *patch.QuotaUnits > common.MaxWalletQuota {
			return nil, ErrMCPRedemptionInput
		}
		values["quota"] = *patch.QuotaUnits
	}
	if patch.Status != nil {
		if *patch.Status != common.RedemptionCodeStatusEnabled && *patch.Status != common.RedemptionCodeStatusDisabled {
			return nil, ErrMCPRedemptionInput
		}
		values["status"] = *patch.Status
	}
	if patch.ExpiredTime != nil {
		if *patch.ExpiredTime < 0 || *patch.ExpiredTime > common.MaxWalletQuota {
			return nil, ErrMCPRedemptionInput
		}
		values["expired_time"] = *patch.ExpiredTime
	}
	if id <= 0 || len(revision) != 64 || len(values) == 0 {
		return nil, ErrMCPRedemptionInput
	}
	var updated *MCPRedemptionInfo
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, err := lockMCPToolGrant(tx, principal, MCPRedemptionUpdateScope)
		if err != nil {
			return err
		}
		if !operation_setting.IsPaymentComplianceConfirmed() {
			return ErrMCPRedemptionCompliance
		}
		if patch.ExpiredTime != nil && *patch.ExpiredTime != 0 && int64(*patch.ExpiredTime) < common.GetTimestamp() {
			return ErrMCPRedemptionInput
		}
		stored, err := readMCPRedemption(lockForUpdate(tx), id)
		if err != nil {
			return err
		}
		if !hmac.Equal([]byte(revision), []byte(stored.Revision)) {
			return ErrMCPRecordChanged
		}
		if (stored.Status != common.RedemptionCodeStatusEnabled && stored.Status != common.RedemptionCodeStatusDisabled) ||
			stored.RedeemedTime != 0 || stored.UsedUserID != 0 {
			return ErrMCPRedemptionUsed
		}
		// The row lock serializes edits with redemption and void. Never write
		// redemption history or untouched fields back from a prior read.
		if err = tx.Model(&Redemption{}).Where("id = ?", id).Updates(values).Error; err != nil {
			return err
		}
		updated, err = readMCPRedemption(tx, id)
		if err != nil {
			return err
		}
		if grant.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}
