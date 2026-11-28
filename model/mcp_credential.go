package model

import (
	"context"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	mcpSecretPrefix      = "mcp_"
	mcpSecretLength      = 48
	mcpGrantScope        = "survey_reward_grant"
	mcpMaxOwnerKeys      = 64
	mcpDaySeconds        = int64(24 * time.Hour / time.Second)
	MCPDashboardAPIScope = "dashboard_admin_api"
)

var (
	ErrMCPCredentialInvalid = errors.New("invalid or expired MCP credential")
	ErrMCPName              = errors.New("credential name must contain 1 to 80 printable characters")
	ErrMCPScopes            = errors.New("choose distinct, permitted MCP tools")
	ErrMCPExpiry            = errors.New("credential expiration must be in the next 90 days")
	ErrMCPCampaign          = errors.New("a survey reward credential requires an active campaign and root access")
	ErrMCPCredentialLimit   = errors.New("credential limit reached")
)

type MCPToolScopes []string

func (s MCPToolScopes) Value() (driver.Value, error) {
	data, err := common.Marshal(s)
	return string(data), err
}

func (s *MCPToolScopes) Scan(value any) error {
	switch data := value.(type) {
	case []byte:
		return common.Unmarshal(data, s)
	case string:
		return common.UnmarshalJsonStr(data, s)
	default:
		return ErrMCPScopes
	}
}

// MCPCredential binds a delegated tool set to the account security state at issuance.
type MCPCredential struct {
	ID               int           `json:"id" gorm:"primaryKey"`
	OwnerID          int           `json:"owner_id" gorm:"not null;index"`
	Name             string        `json:"name" gorm:"type:varchar(80);not null"`
	Scopes           MCPToolScopes `json:"scopes" gorm:"type:text;not null"`
	SurveyCampaignID int           `json:"survey_campaign_id,omitempty" gorm:"not null"`
	// Legacy credentials have no deadline binding. Only newly issued credentials
	// can grant rewards when their campaign is explicitly activated.
	SurveyGrantEndsAt int64  `json:"-" gorm:"type:bigint"`
	CreatedAt         int64  `json:"created_at" gorm:"autoCreateTime"`
	ExpiresAt         int64  `json:"expires_at" gorm:"type:bigint;not null"`
	SecretHash        string `json:"-" gorm:"type:char(64);uniqueIndex;not null"`
	OwnerRole         int    `json:"-" gorm:"not null"`
	OwnerAuthVersion  int64  `json:"-" gorm:"type:bigint;not null"`
}

func (credential *MCPCredential) Allows(name string) bool {
	return credential != nil && slices.Contains(credential.Scopes, name) &&
		(name != mcpGrantScope || credential.SurveyGrantEndsAt > common.GetTimestamp())
}

func (credential *MCPCredential) IsDashboardAPI() bool {
	return credential != nil && len(credential.Scopes) == 1 && credential.Scopes[0] == MCPDashboardAPIScope && credential.SurveyCampaignID == 0
}

// ContainsMCPAuthSecret reserves the MCP namespace in authentication fields.
// Also reject a complete secret embedded in a malformed header: drivers can
// otherwise log the full bound parameter, including the misplaced secret.
func ContainsMCPAuthSecret(value string) bool {
	before, after, found := strings.Cut(value, mcpSecretPrefix)
	if !found {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(before)) {
	case "", "sk-", "bearer", "bearer sk-":
		return true
	default:
		return len(after) >= mcpSecretLength
	}
}

// The owner lookup always uses the primary database and includes the soft-delete guard.
func mcpOwner(db *gorm.DB, id, role int, version int64) (*UserBase, error) {
	if id <= 0 || version <= 0 || (role != common.RoleAdminUser && role != common.RoleRootUser) {
		return nil, ErrMCPCredentialInvalid
	}
	var user User
	lookup := db.Select("id", "site_id", "username", "role", "status", "auth_version").
		Where("id = ? AND role = ? AND site_id = 0 AND status = ? AND auth_version = ?", id, role, common.UserStatusEnabled, version).
		Limit(1).Find(&user)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, ErrMCPCredentialInvalid
	}
	// Restrictive account changes publish a fence before their DB transaction
	// commits. Honor it just like the dashboard session resolver.
	floor, err := getUserAuthVersionFloorContext(db.Statement.Context, id)
	if err != nil {
		return nil, err
	}
	if floor > version {
		return nil, ErrMCPCredentialInvalid
	}
	return user.ToBaseUser(), nil
}

// ValidateMCPBrowserSession checks the committed session and operator after the
// management request body has been read. Dashboard authentication also checks
// its revocation fences, while its account and session snapshots may be cached.
func ValidateMCPBrowserSession(ctx context.Context, id, role int, version int64, sid string, sessionVersion int64) error {
	if sid == "" || sessionVersion <= 0 {
		return ErrMCPCredentialInvalid
	}
	db := DB.WithContext(ctx)
	liveSession := db.Model(&UserSession{}).Select("user_id").
		Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ?", sid, id, sessionVersion, version).
		Where("status = ? AND revoked_at = 0 AND expires_at > ?", UserSessionStatusActive, time.Now().Unix())
	_, err := mcpOwner(db.Where("id IN (?)", liveSession), id, role, version)
	return err
}

func IssueMCPCredential(ctx context.Context, credential *MCPCredential, available []string) (string, error) {
	now := time.Now().Unix()
	credential.Name = strings.TrimSpace(credential.Name)
	if credential.Name == "" || utf8.RuneCountInString(credential.Name) > 80 || strings.IndexFunc(credential.Name, unicode.IsControl) >= 0 {
		return "", ErrMCPName
	}
	if credential.ExpiresAt == 0 {
		credential.ExpiresAt = now + 30*mcpDaySeconds
	}
	if credential.ExpiresAt <= now || credential.ExpiresAt > now+90*mcpDaySeconds {
		return "", ErrMCPExpiry
	}
	if len(credential.Scopes) == 0 || len(credential.Scopes) > len(available) {
		return "", ErrMCPScopes
	}
	if credential.Allows(MCPDashboardAPIScope) && !credential.IsDashboardAPI() {
		return "", ErrMCPScopes
	}
	for i, scope := range credential.Scopes {
		if !slices.Contains(available, scope) || slices.Contains(credential.Scopes[:i], scope) {
			return "", ErrMCPScopes
		}
	}

	canGrant := slices.Contains(credential.Scopes, mcpGrantScope)
	if (canGrant && (credential.OwnerRole != common.RoleRootUser || credential.SurveyCampaignID <= 0)) || (!canGrant && credential.SurveyCampaignID != 0) {
		return "", ErrMCPCampaign
	}

	random, err := common.GenerateRandomCharsKey(mcpSecretLength)
	if err != nil {
		return "", err
	}
	secret := mcpSecretPrefix + random
	credential.SecretHash = hex.EncodeToString(common.Sha256Raw([]byte(secret)))
	credential.SurveyGrantEndsAt = 0
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := mcpOwner(lockForUpdate(tx), credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion); err != nil {
			return err
		}
		if canGrant {
			var campaign MCPSurveyCampaign
			if err := lockForUpdate(tx).Select("ends_at", "closed_at").Where("id = ?", credential.SurveyCampaignID).
				Limit(1).Find(&campaign).Error; err != nil {
				return err
			}
			if !campaign.active(common.GetTimestamp()) {
				return ErrMCPCampaign
			}
			credential.SurveyGrantEndsAt = campaign.EndsAt
		}
		if err := tx.Where("owner_id = ? AND expires_at <= ?", credential.OwnerID, now).Delete(&MCPCredential{}).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&MCPCredential{}).Where("owner_id = ?", credential.OwnerID).Count(&count).Error; err != nil {
			return err
		}
		if count >= mcpMaxOwnerKeys {
			return ErrMCPCredentialLimit
		}
		if err := tx.Create(credential).Error; err != nil {
			return err
		}
		if canGrant && !credential.Allows(mcpGrantScope) {
			return ErrMCPCampaign
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

func ResolveMCPCredential(ctx context.Context, secret string) (*MCPCredential, *UserBase, error) {
	if len(secret) != len(mcpSecretPrefix)+mcpSecretLength || !strings.HasPrefix(secret, mcpSecretPrefix) {
		return nil, nil, ErrMCPCredentialInvalid
	}
	return resolveMCPCredentialHash(ctx, hex.EncodeToString(common.Sha256Raw([]byte(secret))))
}

// RevalidateMCPCredential catches changes between HTTP authentication and tool
// dispatch, including revocation while the client was sending the request.
func RevalidateMCPCredential(ctx context.Context, credential *MCPCredential) error {
	if credential == nil || credential.ID <= 0 {
		return ErrMCPCredentialInvalid
	}
	current, _, err := resolveMCPCredentialHash(ctx, credential.SecretHash)
	if err != nil {
		return err
	}
	if current.ID != credential.ID || current.OwnerID != credential.OwnerID || current.OwnerRole != credential.OwnerRole ||
		current.OwnerAuthVersion != credential.OwnerAuthVersion || current.SurveyCampaignID != credential.SurveyCampaignID ||
		current.SurveyGrantEndsAt != credential.SurveyGrantEndsAt || !slices.Equal(current.Scopes, credential.Scopes) {
		return ErrMCPCredentialInvalid
	}
	return nil
}

func resolveMCPCredentialHash(ctx context.Context, hash string) (*MCPCredential, *UserBase, error) {
	var credential MCPCredential
	db := DB.WithContext(ctx)
	// Unknown bearer tokens are expected on a public authentication endpoint.
	// A lookup miss must not produce a GORM "record not found" error log.
	lookup := db.Where("secret_hash = ? AND expires_at > ?", hash, time.Now().Unix()).Limit(1).Find(&credential)
	if lookup.Error != nil {
		return nil, nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, nil, ErrMCPCredentialInvalid
	}
	if credential.Allows(MCPDashboardAPIScope) && !credential.IsDashboardAPI() {
		return nil, nil, ErrMCPCredentialInvalid
	}
	user, err := mcpOwner(db, credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion)
	if err != nil {
		return nil, nil, err
	}
	return &credential, user, nil
}

// MCPDashboardOwner resolves an internal operation by its credential and owner
// IDs. A delegate carries neither the raw bearer nor its database hash.
func MCPDashboardOwner(ctx context.Context, credentialID, ownerID int) (*UserBase, error) {
	db := DB.WithContext(ctx)
	var credential MCPCredential
	err := db.Omit("secret_hash").Where("id = ? AND owner_id = ? AND expires_at > ?", credentialID, ownerID, time.Now().Unix()).Take(&credential).Error
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !credential.IsDashboardAPI()) {
		return nil, ErrMCPCredentialInvalid
	}
	if err != nil {
		return nil, err
	}
	owner, err := mcpOwner(db, ownerID, credential.OwnerRole, credential.OwnerAuthVersion)
	if err != nil {
		return nil, err
	}
	// Populate the same dashboard fields as the normal session and PAT paths,
	// including the cache-authoritative wallet and user settings.
	user, err := GetUserCache(ownerID)
	if err != nil {
		return nil, err
	}
	if user.AuthVersion != owner.AuthVersion || user.Role != owner.Role || user.Status != owner.Status || user.SiteId != owner.SiteId {
		return nil, ErrMCPCredentialInvalid
	}
	return user, nil
}

func ListMCPCredentials(ctx context.Context, ownerID int) ([]MCPCredential, error) {
	credentials := []MCPCredential{}
	err := DB.WithContext(ctx).Omit("secret_hash").Where("owner_id = ? AND expires_at > ?", ownerID, time.Now().Unix()).
		Order("id DESC").Find(&credentials).Error
	return credentials, err
}

// Revocation is owner-scoped and idempotent, including when the ID is unknown.
func RevokeMCPCredential(ctx context.Context, ownerID, id int) error {
	return DB.WithContext(ctx).Where("owner_id = ? AND id = ?", ownerID, id).Delete(&MCPCredential{}).Error
}
