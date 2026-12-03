package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrMCPAPIKeyRequestConflict = errors.New("API key request already used with different settings")

// Keep the receipt across OAuth rotation and token deletion. A lost response
// can be replayed without minting a second usable relay credential.
type MCPAPIKeyCreateReceipt struct {
	OwnerID      int    `gorm:"primaryKey;autoIncrement:false"`
	RequestKey   string `gorm:"primaryKey;type:char(36)"`
	SettingsHash string `gorm:"type:char(64);not null"`
	TokenID      int    `gorm:"not null"`
}

// MCPAPIKey is the complete agent-visible record. No token credential or key
// fragment is present, even for newly created records.
type MCPAPIKey struct {
	ID                 int    `json:"id"`
	Name               string `json:"name"`
	Group              string `json:"group"`
	Status             int    `json:"status"`
	ExpiredTime        int64  `json:"expired_time"`
	RemainQuota        int    `json:"remain_quota"`
	UnlimitedQuota     bool   `json:"unlimited_quota"`
	ModelLimitsEnabled bool   `json:"model_limits_enabled"`
	ModelLimits        string `json:"model_limits"`
	AllowIPs           string `json:"allow_ips"`
	AutoGroups         string `json:"auto_groups" gorm:"-"`
	CrossGroupRetry    bool   `json:"cross_group_retry"`
	Revision           string `json:"revision" gorm:"-"`
}

func mcpAPIKeyRecord(t *Token) (MCPAPIKey, error) {
	ip := ""
	if t.AllowIps != nil {
		ip = *t.AllowIps
	}
	if err := validateMCPAdminCatalogText(t.Name, t.Group, t.ModelLimits, ip, t.AutoGroups); err != nil {
		return MCPAPIKey{}, ErrMCPListTextTooLarge
	}
	groups, err := t.GetAutoGroups()
	if err != nil {
		return MCPAPIKey{}, err
	}
	row := MCPAPIKey{
		ID: t.Id, Name: t.Name, Group: t.Group, Status: t.Status, ExpiredTime: t.ExpiredTime,
		RemainQuota: t.RemainQuota, UnlimitedQuota: t.UnlimitedQuota, ModelLimitsEnabled: t.ModelLimitsEnabled,
		ModelLimits: t.ModelLimits, AllowIPs: ip, AutoGroups: strings.Join(groups, ","), CrossGroupRetry: t.CrossGroupRetry,
	}
	// Row changes to limits, status and balance all invalidate this snapshot.
	row.Revision, err = MCPRecordRevision([]any{"api_key", t.UserId, row, t.AutoGroups})
	return row, err
}

func mcpAPIKeyQuery(tx *gorm.DB, owner int) *gorm.DB {
	columns := []string{
		"id,user_id,status,expired_time,remain_quota,used_quota,unlimited_quota,model_limits_enabled,cross_group_retry",
		boundedCatalogText("name", 256), boundedCatalogText("tokens."+commonGroupCol, 1024),
		boundedCatalogText("model_limits", 4096), boundedCatalogText("allow_ips", 4096), boundedCatalogText("auto_groups", 4096),
	}
	return tx.Model(&Token{}).Where("user_id = ? AND site_id = 0", owner).Select(strings.Join(columns, ","))
}

func ListMCPAPIKeys(ctx context.Context, owner, id, offset, limit int) ([]MCPAPIKey, error) {
	if owner <= 0 || id < 0 || offset < 0 || limit < 1 || limit > 100 {
		return nil, ErrMCPCredentialInvalid
	}
	query := mcpAPIKeyQuery(DB.WithContext(ctx), owner)
	if id > 0 {
		query = query.Where("id = ?", id)
	}
	var tokens []Token
	if err := query.Order("id DESC").Offset(offset).Limit(limit).Find(&tokens).Error; err != nil {
		return nil, err
	}
	out := make([]MCPAPIKey, 0, len(tokens))
	budget := MCPAdminMaxResponseBytes - 2
	for _, t := range tokens {
		row, err := mcpAPIKeyRecord(&t)
		if err != nil {
			return nil, err
		}
		data, err := common.Marshal(row)
		if err != nil {
			return nil, err
		}
		budget -= len(data) + 1
		if budget < 0 {
			return nil, ErrMCPListTextTooLarge
		}
		out = append(out, row)
	}
	return out, nil
}

// The caller supplies settings validation shared with the dashboard. It sees
// only the owner group and non-secret target fields, inside the locked write.
type MCPAPIKeyEdit func(*Token, string) ([]string, error)

func mcpAPIKeyOwnerGroup(tx *gorm.DB, owner int) (string, error) {
	var u User
	err := tx.Select(commonGroupCol).First(&u, owner).Error
	return u.Group, err
}

func CreateMCPAPIKey(ctx context.Context, principal *MCPCredential, requestKey string, arguments map[string]any, edit MCPAPIKeyEdit) (id int, replayed bool, err error) {
	if !ValidMCPRequestKey(requestKey) {
		return 0, false, errors.New("invalid API key request identifier")
	}
	payload, err := common.Marshal(arguments)
	if err != nil {
		return 0, false, err
	}
	fingerprint := sha256.Sum256(payload)
	hash := hex.EncodeToString(fingerprint[:])
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		cred, err := lockMCPToolGrant(tx, principal, "api_key_create")
		if err != nil {
			return err
		}
		var receipt MCPAPIKeyCreateReceipt
		found := lockForUpdate(tx).Where("owner_id = ? AND request_key = ?", cred.OwnerID, requestKey).Limit(1).Find(&receipt)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected > 0 {
			if receipt.SettingsHash != hash {
				return ErrMCPAPIKeyRequestConflict
			}
			if cred.accessExpired() {
				return ErrMCPCredentialInvalid
			}
			id, replayed = receipt.TokenID, true
			return nil
		}
		userGroup, err := mcpAPIKeyOwnerGroup(tx, cred.OwnerID)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		token := Token{UserId: cred.OwnerID, CreatedTime: now, AccessedTime: now, ExpiredTime: -1, UnlimitedQuota: true, Status: common.TokenStatusEnabled}
		if _, err = edit(&token, userGroup); err != nil {
			return err
		}
		token.Key, err = common.GenerateKey()
		if err != nil {
			return err
		}
		if err := insertOwnedTokenLocked(tx, &token); err != nil {
			return err
		}
		id = token.Id
		receipt = MCPAPIKeyCreateReceipt{OwnerID: cred.OwnerID, RequestKey: requestKey, SettingsHash: hash, TokenID: id}
		if err := tx.Create(&receipt).Error; err != nil {
			return err
		}
		if cred.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		return nil
	})
	return
}

func UpdateMCPAPIKey(ctx context.Context, principal *MCPCredential, id int, revision string, edit MCPAPIKeyEdit) (MCPAPIKey, error) {
	var result MCPAPIKey
	err := updateTokenMetadata(ctx, func(tx *gorm.DB, fence func(*Token) error) error {
		cred, err := lockMCPToolGrant(tx, principal, "api_key_update")
		if err != nil {
			return err
		}
		var token Token
		if err := mcpAPIKeyQuery(lockForUpdate(tx), cred.OwnerID).Where("id = ?", id).Take(&token).Error; err != nil {
			return err
		}
		row, err := mcpAPIKeyRecord(&token)
		if err != nil {
			return err
		}
		if row.Revision != revision {
			return ErrMCPRecordChanged
		}
		group, err := mcpAPIKeyOwnerGroup(tx, cred.OwnerID)
		if err != nil {
			return err
		}
		previous := token
		fields, err := edit(&token, group)
		if err != nil {
			return err
		}
		// Cache invalidation requires the key internally. Do not pass it to the edit callback.
		if common.RedisEnabled {
			if err := tx.Select(commonKeyCol).Where("id = ? AND user_id = ?", id, cred.OwnerID).Take(&previous).Error; err != nil {
				return err
			}
			if err := fence(&previous); err != nil {
				return err
			}
		}
		if err := writeOwnedTokenFields(tx, id, cred.OwnerID, &token, fields); err != nil {
			return err
		}
		result, err = mcpAPIKeyRecord(&token)
		if err != nil {
			return err
		}
		if cred.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		return nil
	})
	return result, err
}
