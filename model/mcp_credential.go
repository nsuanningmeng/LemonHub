package model

import (
	"context"
	"crypto/hmac"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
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
	ErrMCPCredentialEdit    = errors.New("invalid connection edit")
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
	ID      int `json:"id" gorm:"primaryKey"`
	OwnerID int `json:"owner_id" gorm:"not null;index"`
	// An absent version on an existing OAuth row is generation zero.
	EditVersion      int64         `json:"-" gorm:"type:bigint"`
	Revision         string        `json:"revision,omitempty" gorm:"-"`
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
	// Only OAuth delegations are enabled. Upgrade marks retired static rows false.
	OAuthEnabled         bool    `json:"oauth_enabled" gorm:"column:oauth_enabled;index:idx_mcp_oauth_enabled"`
	OAuthDelegationHash  string  `json:"-" gorm:"column:oauth_delegation_hash;type:char(64)"`
	OAuthClientID        string  `json:"-" gorm:"column:oauth_client_id;type:varchar(255)"`
	OAuthRedirectURI     string  `json:"-" gorm:"column:oauth_redirect_uri;type:text"`
	OAuthResource        string  `json:"-" gorm:"column:oauth_resource;type:text"`
	OAuthCodeHash        *string `json:"-" gorm:"column:oauth_code_hash;type:char(64);uniqueIndex"`
	OAuthCodeChallenge   string  `json:"-" gorm:"column:oauth_code_challenge;type:varchar(43)"`
	OAuthCodeExpiresAt   int64   `json:"-" gorm:"column:oauth_code_expires_at;type:bigint"`
	OAuthCodeUsed        bool    `json:"-" gorm:"column:oauth_code_used"`
	OAuthFamilyHash      *string `json:"-" gorm:"column:oauth_family_hash;type:char(64);uniqueIndex"`
	OAuthRefreshHash     string  `json:"-" gorm:"column:oauth_refresh_hash;type:varchar(64)"`
	OAuthAccessHash      *string `json:"-" gorm:"column:oauth_access_hash;type:char(64);uniqueIndex"`
	OAuthAccessExpiresAt int64   `json:"-" gorm:"column:oauth_access_expires_at;type:bigint"`
	accessProof          string  // Set only by successful OAuth access token resolution.
}

// SQLite cannot ADD COLUMN with an inline UNIQUE clause. Add the nullable
// digest columns and their indexes separately before AutoMigrate inspects them.
func prepareMCPOAuthSQLiteColumns(db *gorm.DB) error {
	if !common.UsingMainDatabase(common.DatabaseTypeSQLite) || !db.Migrator().HasTable(&MCPCredential{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		for _, digest := range []struct{ column, field string }{
			{"oauth_code_hash", "OAuthCodeHash"}, {"oauth_family_hash", "OAuthFamilyHash"}, {"oauth_access_hash", "OAuthAccessHash"},
		} {
			if !tx.Migrator().HasColumn(&MCPCredential{}, digest.column) {
				if err := tx.Exec("ALTER TABLE mcp_credentials ADD COLUMN `" + digest.column + "` char(64)").Error; err != nil {
					return err
				}
			}
			if !tx.Migrator().HasIndex(&MCPCredential{}, digest.field) {
				if err := tx.Migrator().CreateIndex(&MCPCredential{}, digest.field); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// The old server authenticated by secret_hash alone. Retire its digests on
// upgrade so rolling the executable back cannot reactivate static bearers.
// Pre-OAuth inserts omit oauth_enabled; OAuth inserts always set it to true.
// The indexed NULL marker limits each batch and makes interrupted work resumable.
func retireLegacyMCPSecrets(db *gorm.DB) error {
	retiredHash := gorm.Expr("'retired:' || CAST(id AS TEXT)")
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		retiredHash = gorm.Expr("CONCAT('retired:', id)")
	}
	const batchSize = 256
	for {
		var ids []int
		if err := db.Model(&MCPCredential{}).Where("oauth_enabled IS NULL").Order("id").Limit(batchSize).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		if err := db.Model(&MCPCredential{}).Where("id IN ? AND oauth_enabled IS NULL", ids).
			UpdateColumns(map[string]any{"secret_hash": retiredHash, "oauth_enabled": false}).Error; err != nil {
			return err
		}
		if len(ids) < batchSize {
			return nil
		}
	}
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

// A sign-out can publish a deny fence before its SQL transaction commits.
// This cache read can deny authorization; approval always requires a live DB row.
func checkMCPBrowserSessionFence(ctx context.Context, sid string) error {
	if !common.RedisEnabled {
		return nil
	}
	status, err := common.RDB.HMGet(ctx, userSessionCacheKey(sid), "Status").Result()
	if err != nil {
		return err
	}
	if len(status) != 1 || (status[0] != nil && status[0] != UserSessionStatusActive) {
		return ErrMCPCredentialInvalid
	}
	return nil
}

// ValidateMCPBrowserSession checks the committed session and its revocation
// fences after the management request body has been read.
func ValidateMCPBrowserSession(ctx context.Context, id, role int, version int64, sid string, sessionVersion int64) error {
	if sid == "" || sessionVersion <= 0 {
		return ErrMCPCredentialInvalid
	}
	db := DB.WithContext(ctx)
	liveSession := db.Model(&UserSession{}).Select("user_id").
		Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ?", sid, id, sessionVersion, version).
		Where("status = ? AND revoked_at = 0 AND expires_at > ?", UserSessionStatusActive, time.Now().Unix())
	if _, err := mcpOwner(db.Where("id IN (?)", liveSession), id, role, version); err != nil {
		return err
	}
	return checkMCPBrowserSessionFence(ctx, sid)
}

// ManagementRevision changes only when the saved connection configuration
// changes. OAuth refresh and reauthorization do not invalidate an open editor.
func (credential *MCPCredential) ManagementRevision() string {
	if credential.SecretHash == "" {
		// Only the sanitized management response carries a precomputed revision.
		return credential.Revision
	}
	// The per-connection random identity also protects old consent views if
	// a restored database reuses an ID, creation second and configuration.
	return common.GenerateHMACWithKey([]byte(common.SessionSecret), fmt.Sprintf("mcp-connection-v1/%q/%d/%d/%d/%d/%d/%d/%q/%q/%d/%d/%d",
		credential.SecretHash, credential.ID, credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion, credential.CreatedAt, credential.EditVersion, credential.Name,
		[]string(credential.Scopes), credential.ExpiresAt, credential.SurveyCampaignID, credential.SurveyGrantEndsAt))
}

func validMCPConnectionName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 80 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validMCPConnectionExpiry(expiresAt, now int64) bool {
	return expiresAt > now && expiresAt <= now+90*mcpDaySeconds
}

func (credential *MCPCredential) validateDelegationScopes(available []string) error {
	if len(credential.Scopes) == 0 || len(credential.Scopes) > len(available) ||
		(slices.Contains(credential.Scopes, MCPDashboardAPIScope) && !credential.IsDashboardAPI()) {
		return ErrMCPScopes
	}
	for i, scope := range credential.Scopes {
		if !slices.Contains(available, scope) || slices.Contains(credential.Scopes[:i], scope) {
			return ErrMCPScopes
		}
	}
	canGrant := slices.Contains(credential.Scopes, mcpGrantScope)
	if (canGrant && (credential.OwnerRole != common.RoleRootUser || credential.SurveyCampaignID <= 0)) || (!canGrant && credential.SurveyCampaignID != 0) {
		return ErrMCPCampaign
	}
	return nil
}

func CreateMCPOAuthDelegation(ctx context.Context, credential *MCPCredential, available []string) error {
	if credential == nil {
		return ErrMCPCredentialInvalid
	}
	// Only delegation inputs may seed a new row. Tokens and approval state
	// are exclusively populated by a successfully committed OAuth exchange.
	*credential = MCPCredential{
		OwnerID: credential.OwnerID, OwnerRole: credential.OwnerRole, OwnerAuthVersion: credential.OwnerAuthVersion,
		Name: strings.TrimSpace(credential.Name), Scopes: credential.Scopes,
		SurveyCampaignID: credential.SurveyCampaignID, ExpiresAt: credential.ExpiresAt,
	}
	now := time.Now().Unix()
	if !validMCPConnectionName(credential.Name) {
		return ErrMCPName
	}
	if credential.ExpiresAt == 0 {
		credential.ExpiresAt = now + 30*mcpDaySeconds
	}
	if !validMCPConnectionExpiry(credential.ExpiresAt, now) {
		return ErrMCPExpiry
	}
	if err := credential.validateDelegationScopes(available); err != nil {
		return err
	}
	canGrant := slices.Contains(credential.Scopes, mcpGrantScope)

	random, err := common.GenerateRandomCharsKey(mcpSecretLength)
	if err != nil {
		return err
	}
	// For OAuth rows secret_hash is a server-only random MAC key for refresh
	// replay detection. It is never an access token or returned to the client.
	credential.SecretHash = mcpOAuthDigest(random)
	credential.OAuthEnabled = true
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
		if err := tx.Model(&MCPCredential{}).Where("owner_id = ? AND oauth_enabled = ?", credential.OwnerID, true).Count(&count).Error; err != nil {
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
	if err == nil {
		credential.Revision = credential.ManagementRevision()
	}
	return err
}

type MCPManagerSession struct {
	OwnerID        int
	Role           int
	AuthVersion    int64
	SessionID      string
	SessionVersion int64
}

type MCPCredentialEdit struct {
	BaseRevision string    `json:"base_revision"`
	Name         *string   `json:"name"`
	Scopes       *[]string `json:"scopes"`
	ExpiresAt    *int64    `json:"expires_at"`
}

// UpdateMCPOAuthDelegation keeps business receipts bound to the original
// connection identity. Changes to granted scopes or lifetime require new consent.
func UpdateMCPOAuthDelegation(ctx context.Context, manager MCPManagerSession, id int, edit MCPCredentialEdit, available []string) (*MCPCredential, bool, error) {
	if id <= 0 || (edit.Name == nil && edit.Scopes == nil && edit.ExpiresAt == nil) || len(edit.BaseRevision) != 64 {
		return nil, false, ErrMCPCredentialEdit
	}
	if _, err := hex.DecodeString(edit.BaseRevision); err != nil {
		return nil, false, ErrMCPCredentialEdit
	}
	if manager.SessionID == "" || manager.SessionVersion <= 0 {
		return nil, false, ErrMCPCredentialInvalid
	}
	var record MCPCredential
	var reauthorize bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// On SQLite reserve the writer before taking a snapshot. All backends
		// then lock the owner, login session and connection in consent order.
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&MCPCredential{}).Where("id = ? AND owner_id = ?", id, manager.OwnerID).
				UpdateColumn("oauth_enabled", gorm.Expr("oauth_enabled")).Error; err != nil {
				return err
			}
		}
		if _, err := mcpOwner(lockForUpdate(tx), manager.OwnerID, manager.Role, manager.AuthVersion); err != nil {
			return err
		}
		var session UserSession
		lookup := lockForUpdate(tx).Select("expires_at").Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ? AND status = ? AND revoked_at = 0",
			manager.SessionID, manager.OwnerID, manager.SessionVersion, manager.AuthVersion, UserSessionStatusActive).Limit(1).Find(&session)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || session.ExpiresAt <= common.GetTimestamp() {
			return ErrMCPCredentialInvalid
		}
		lookup = mcpConnectionManagementColumns(lockForUpdate(tx)).Where("id = ? AND owner_id = ? AND owner_role = ? AND owner_auth_version = ? AND oauth_enabled = ?",
			id, manager.OwnerID, manager.Role, manager.AuthVersion, true).Limit(1).Find(&record)
		if lookup.Error != nil {
			return lookup.Error
		}
		now := common.GetTimestamp()
		originalExpiry := record.ExpiresAt
		if lookup.RowsAffected == 0 || originalExpiry <= now {
			return gorm.ErrRecordNotFound
		}
		if !hmac.Equal([]byte(record.ManagementRevision()), []byte(edit.BaseRevision)) {
			return ErrMCPRecordChanged
		}
		updates := make(map[string]any)
		if edit.Name != nil {
			name := strings.TrimSpace(*edit.Name)
			if !validMCPConnectionName(name) {
				return ErrMCPName
			}
			if record.Name != name {
				record.Name = name
				updates["name"] = name
			}
		}
		if edit.ExpiresAt != nil {
			if !validMCPConnectionExpiry(*edit.ExpiresAt, now) {
				return ErrMCPExpiry
			}
			if record.ExpiresAt != *edit.ExpiresAt {
				record.ExpiresAt = *edit.ExpiresAt
				updates["expires_at"] = record.ExpiresAt
				reauthorize = true
			}
		}
		if edit.Scopes != nil {
			previous := record.Scopes
			record.Scopes = MCPToolScopes(slices.Clone(*edit.Scopes))
			if err := record.validateDelegationScopes(available); err != nil {
				return err
			}
			// Order is not a permission. Keep the exact original signed order
			// when the set is unchanged, including for older unsorted grants.
			same := len(previous) == len(record.Scopes)
			for _, scope := range record.Scopes {
				same = same && slices.Contains(previous, scope)
			}
			if same {
				record.Scopes = previous
			} else {
				updates["scopes"] = record.Scopes
				reauthorize = true
			}
		}
		if reauthorize {
			updates["oauth_delegation_hash"] = ""
			updates["oauth_client_id"] = ""
			updates["oauth_redirect_uri"] = ""
			updates["oauth_resource"] = ""
			updates["oauth_code_hash"] = nil
			updates["oauth_code_challenge"] = ""
			updates["oauth_code_expires_at"] = 0
			updates["oauth_code_used"] = false
			updates["oauth_family_hash"] = nil
			updates["oauth_refresh_hash"] = ""
			updates["oauth_access_hash"] = nil
			updates["oauth_access_expires_at"] = 0
		}
		if len(updates) != 0 {
			if record.EditVersion == math.MaxInt64 {
				return ErrMCPCredentialEdit
			}
			record.EditVersion++
			updates["edit_version"] = record.EditVersion
			saved := tx.Model(&MCPCredential{}).Where("id = ?", record.ID).UpdateColumns(updates)
			if saved.Error != nil {
				return saved.Error
			}
			if saved.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
		}
		now = common.GetTimestamp()
		if originalExpiry <= now {
			return gorm.ErrRecordNotFound
		}
		if record.ExpiresAt <= now {
			return ErrMCPExpiry
		}
		if session.ExpiresAt <= now {
			return ErrMCPCredentialInvalid
		}
		return checkMCPBrowserSessionFence(ctx, manager.SessionID)
	})
	if err != nil {
		return nil, false, err
	}
	record.Revision = record.ManagementRevision()
	record.SecretHash = ""
	return &record, reauthorize, nil
}

// MCPDashboardOwner revalidates the originating OAuth access proof; IDs alone
// do not authorize an in-process dashboard operation.
func MCPDashboardOwner(ctx context.Context, cred *MCPCredential) (*UserBase, error) {
	if !cred.IsDashboardAPI() || cred.accessProof == "" || cred.accessExpired() || cred.OwnerID <= 0 {
		return nil, ErrMCPCredentialInvalid
	}
	user, err := GetUserCache(cred.OwnerID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrMCPCredentialInvalid
	}
	if err != nil {
		return nil, err
	}
	if user.AuthVersion != cred.OwnerAuthVersion || user.Role != cred.OwnerRole || user.Status != common.UserStatusEnabled || user.SiteId != 0 {
		return nil, ErrMCPCredentialInvalid
	}
	// Loading the dashboard snapshot can wait for quota reconciliation. Verify
	// the access proof after that work, immediately before dispatch.
	if err := RevalidateMCPCredential(ctx, cred); err != nil {
		return nil, err
	}
	return user, nil
}

func mcpConnectionManagementColumns(db *gorm.DB) *gorm.DB {
	return db.Select("id", "owner_id", "owner_role", "owner_auth_version", "name", "scopes", "survey_campaign_id",
		"survey_grant_ends_at", "oauth_enabled", "created_at", "expires_at", "edit_version", "secret_hash")
}

func ListMCPCredentials(ctx context.Context, ownerID int) ([]MCPCredential, error) {
	credentials := []MCPCredential{}
	err := mcpConnectionManagementColumns(DB.WithContext(ctx)).Where("owner_id = ? AND expires_at > ?", ownerID, time.Now().Unix()).
		Order("id DESC").Find(&credentials).Error
	if err != nil {
		return nil, err
	}
	for i := range credentials {
		if credentials[i].OAuthEnabled {
			credentials[i].Revision = credentials[i].ManagementRevision()
		}
		credentials[i].SecretHash = ""
	}
	return credentials, nil
}

// Revocation is owner-scoped and idempotent, including when the ID is unknown.
func RevokeMCPCredential(ctx context.Context, ownerID, id int) error {
	return DB.WithContext(ctx).Where("owner_id = ? AND id = ?", ownerID, id).Delete(&MCPCredential{}).Error
}
