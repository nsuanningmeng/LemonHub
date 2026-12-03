package model

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	mcpOAuthCodePrefix    = "mcp_ac_"
	mcpOAuthAccessPrefix  = "mcp_at_"
	mcpOAuthRefreshPrefix = "mcp_rt_"
	mcpOAuthAccessSeconds = 15 * 60
	mcpOAuthCodeSeconds   = 5 * 60
)

var pkceVerifierPattern = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)

type MCPOAuthBinding struct {
	ClientID, RedirectURI, Resource, CodeChallenge string
	SessionID, ConsentRequest, CredentialRevision  string
	ConsentExpiresAt                               int64
	SessionVersion                                 int64
}

type MCPOAuthTokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

func mcpOAuthDigest(input string) string {
	digest := sha256.Sum256([]byte(input))
	return hex.EncodeToString(digest[:])
}

// Bind delegated permissions to the configured issuer and client registration.
// A changed redirect, client secret, or session signing key requires new consent.
func (cred *MCPCredential) delegationDigest(cfg common.MCPOAuthConfig) string {
	return common.GenerateHMACWithKey([]byte(common.SessionSecret), fmt.Sprintf("mcp-delegation-v1/%d/%d/%d/%d/%d/%d/%d/%q/%q/%q/%q/%q",
		cred.ID, cred.OwnerID, cred.OwnerRole, cred.OwnerAuthVersion, cred.ExpiresAt, cred.SurveyCampaignID,
		cred.SurveyGrantEndsAt, []string(cred.Scopes), cfg.Issuer, cfg.ClientID, cfg.RedirectURI, cfg.ClientSecret))
}

func (cred *MCPCredential) hasCurrentOAuthRegistration() bool {
	cfg, ok := common.GetMCPOAuthConfig()
	return ok && cfg.ClientID == cred.OAuthClientID && cfg.RedirectURI == cred.OAuthRedirectURI && cfg.Issuer+"/mcp" == cred.OAuthResource &&
		hmac.Equal([]byte(cred.OAuthDelegationHash), []byte(cred.delegationDigest(cfg)))
}

func claimMCPConsent(tx *gorm.DB, request string, expiresAt int64) error {
	nonce, err := base64.RawURLEncoding.Strict().DecodeString(request)
	if err != nil || len(request) != 43 || len(nonce) != 32 || expiresAt > common.GetTimestamp()+600 {
		return ErrMCPCredentialInvalid
	}
	err = ClaimExternalAuthAssertionWithTx(tx, "mcp_oauth_consent", request, time.Unix(expiresAt, 0))
	if errors.Is(err, ErrAuthFlowInvalid) || errors.Is(err, ErrAuthFlowConsumed) {
		return ErrMCPCredentialInvalid
	}
	return err
}

func DenyMCPOAuth(ctx context.Context, request string, expiresAt int64) error {
	return claimMCPConsent(DB.WithContext(ctx), request, expiresAt)
}

// AuthorizeMCPOAuth binds one explicit browser approval to one delegated tool
// set. Reconsenting replaces that delegation's previous code and token family.
func AuthorizeMCPOAuth(ctx context.Context, ownerID, role int, authVersion int64, credentialID int, binding MCPOAuthBinding) (string, error) {
	challenge, err := base64.RawURLEncoding.Strict().DecodeString(binding.CodeChallenge)
	if err != nil || len(challenge) != sha256.Size || len(binding.CodeChallenge) != 43 ||
		binding.SessionID == "" || binding.SessionVersion <= 0 || binding.ClientID == "" || len(binding.ClientID) > 255 ||
		binding.RedirectURI == "" || len(binding.RedirectURI) > 2048 || binding.Resource == "" || len(binding.Resource) > 2048 || credentialID <= 0 {
		return "", ErrMCPCredentialInvalid
	}
	cfg, ok := common.GetMCPOAuthConfig()
	if !ok || cfg.ClientID != binding.ClientID || cfg.RedirectURI != binding.RedirectURI || cfg.Issuer+"/mcp" != binding.Resource {
		return "", ErrMCPCredentialInvalid
	}
	random, err := common.GenerateRandomCharsKey(mcpSecretLength)
	if err != nil {
		return "", err
	}
	code := mcpOAuthCodePrefix + random
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := claimMCPConsent(tx, binding.ConsentRequest, binding.ConsentExpiresAt); err != nil {
			return err
		}
		if _, err := mcpOwner(lockForUpdate(tx), ownerID, role, authVersion); err != nil {
			return err
		}
		var session UserSession
		now := common.GetTimestamp()
		check := lockForUpdate(tx).Select("sid", "expires_at").Where("sid = ? AND user_id = ? AND version = ? AND user_auth_version = ?",
			binding.SessionID, ownerID, binding.SessionVersion, authVersion).
			Where("status = ? AND revoked_at = 0 AND expires_at > ?", UserSessionStatusActive, now).Limit(1).Find(&session)
		if check.Error != nil {
			return check.Error
		}
		if check.RowsAffected == 0 {
			return ErrMCPCredentialInvalid
		}
		var cred MCPCredential
		check = lockForUpdate(tx).Where("id = ? AND owner_id = ? AND owner_role = ? AND owner_auth_version = ? AND oauth_enabled = ?",
			credentialID, ownerID, role, authVersion, true).Limit(1).Find(&cred)
		if check.Error != nil {
			return check.Error
		}
		now = common.GetTimestamp()
		if check.RowsAffected == 0 || min(cred.ExpiresAt, session.ExpiresAt, binding.ConsentExpiresAt) <= now {
			return ErrMCPCredentialInvalid
		}
		// Approval applies only to the delegation shown to this browser. Check
		// the locked row before replacing a pending code or active token family.
		if len(binding.CredentialRevision) != 2*sha256.Size ||
			!hmac.Equal([]byte(binding.CredentialRevision), []byte(cred.ManagementRevision())) {
			return ErrMCPRecordChanged
		}
		res := tx.Model(&cred).Updates(map[string]any{
			"oauth_delegation_hash": cred.delegationDigest(cfg),
			"oauth_client_id":       binding.ClientID, "oauth_redirect_uri": binding.RedirectURI, "oauth_resource": binding.Resource,
			"oauth_code_hash": mcpOAuthDigest(code), "oauth_code_challenge": binding.CodeChallenge,
			"oauth_code_expires_at": now + mcpOAuthCodeSeconds, "oauth_code_used": false,
			"oauth_access_hash": nil, "oauth_access_expires_at": 0, "oauth_refresh_hash": "", "oauth_family_hash": nil,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 || min(cred.ExpiresAt, session.ExpiresAt, binding.ConsentExpiresAt) <= common.GetTimestamp() {
			return ErrMCPCredentialInvalid
		}
		return checkMCPBrowserSessionFence(ctx, binding.SessionID)
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

func ExchangeMCPOAuthCode(ctx context.Context, code, verifier, clientID, redirectURI, resource string) (*MCPOAuthTokenPair, error) {
	if len(code) != len(mcpOAuthCodePrefix)+mcpSecretLength || !strings.HasPrefix(code, mcpOAuthCodePrefix) || !pkceVerifierPattern.MatchString(verifier) {
		return nil, ErrMCPCredentialInvalid
	}
	codeHash := mcpOAuthDigest(code)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	return rotateMCPOAuthTokens(ctx, "oauth_code_hash", codeHash, clientID, resource,
		func(cred *MCPCredential) (family string, replay bool, err error) {
			if cred.OAuthRedirectURI != redirectURI || !hmac.Equal([]byte(cred.OAuthCodeChallenge), []byte(challenge)) {
				return "", false, ErrMCPCredentialInvalid
			}
			if cred.OAuthCodeUsed {
				return "", true, nil
			}
			if cred.OAuthCodeExpiresAt <= common.GetTimestamp() {
				return "", false, ErrMCPCredentialInvalid
			}
			family, err = common.GenerateRandomCharsKey(mcpSecretLength)
			return family, false, err
		})
}

func RefreshMCPOAuth(ctx context.Context, refresh, clientID, resource string) (*MCPOAuthTokenPair, error) {
	if len(refresh) != len(mcpOAuthRefreshPrefix)+2*mcpSecretLength+2+2*sha256.Size || !strings.HasPrefix(refresh, mcpOAuthRefreshPrefix) {
		return nil, ErrMCPCredentialInvalid
	}
	fields := strings.Split(refresh[len(mcpOAuthRefreshPrefix):], ".")
	if len(fields) != 3 || len(fields[0]) != mcpSecretLength || len(fields[1]) != mcpSecretLength || len(fields[2]) != 2*sha256.Size {
		return nil, ErrMCPCredentialInvalid
	}
	family := fields[0]
	return rotateMCPOAuthTokens(ctx, "oauth_family_hash", mcpOAuthDigest(family), clientID, resource,
		func(cred *MCPCredential) (string, bool, error) {
			// A known family identifier alone cannot invalidate a connection.
			// Only a token actually signed for this family is replay evidence.
			mac := common.GenerateHMACWithKey([]byte(cred.SecretHash), refresh[:len(refresh)-2*sha256.Size-1])
			if !hmac.Equal([]byte(mac), []byte(fields[2])) {
				return "", false, ErrMCPCredentialInvalid
			}
			return family, !hmac.Equal([]byte(cred.OAuthRefreshHash), []byte(mcpOAuthDigest(refresh))), nil
		})
}

// The indexed selector is a digest of a random secret. Acquire the owner lock
// before the credential lock, using the same order as MCP financial operations.
func rotateMCPOAuthTokens(ctx context.Context, column, selector, clientID, resource string, verify func(*MCPCredential) (string, bool, error)) (*MCPOAuthTokenPair, error) {
	if clientID == "" || resource == "" {
		return nil, ErrMCPCredentialInvalid
	}
	db := DB.WithContext(ctx)
	var owner MCPCredential
	lookup := db.Select("id", "owner_id", "owner_role", "owner_auth_version").Where(map[string]any{column: selector, "oauth_enabled": true}).Where("expires_at > ?", common.GetTimestamp()).Limit(1).Find(&owner)
	if lookup.Error != nil {
		return nil, lookup.Error
	}
	if lookup.RowsAffected == 0 {
		return nil, ErrMCPCredentialInvalid
	}

	var pair *MCPOAuthTokenPair
	err := db.Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			// A deferred SQLite transaction must acquire its writer lock before
			// reading the current token, so simultaneous deliveries see rotations.
			if err := tx.Model(&MCPCredential{}).Where("id = ?", owner.ID).
				UpdateColumn("oauth_enabled", gorm.Expr("oauth_enabled")).Error; err != nil {
				return err
			}
		}
		if _, err := mcpOwner(lockForUpdate(tx), owner.OwnerID, owner.OwnerRole, owner.OwnerAuthVersion); err != nil {
			return err
		}
		var cred MCPCredential
		check := lockForUpdate(tx).Where("id = ? AND owner_id = ? AND owner_role = ? AND owner_auth_version = ? AND oauth_enabled = ?",
			owner.ID, owner.OwnerID, owner.OwnerRole, owner.OwnerAuthVersion, true).
			Where(map[string]any{column: selector}).Limit(1).Find(&cred)
		if check.Error != nil {
			return check.Error
		}
		if check.RowsAffected == 0 || cred.ExpiresAt <= common.GetTimestamp() || cred.OAuthClientID != clientID || cred.OAuthResource != resource || !cred.hasCurrentOAuthRegistration() ||
			(cred.Allows(MCPDashboardAPIScope) && !cred.IsDashboardAPI()) {
			return ErrMCPCredentialInvalid
		}
		family, replay, err := verify(&cred)
		if err != nil {
			return err
		}
		if replay {
			// Commit the invalidation before replying invalid_grant.
			return tx.Model(&cred).Updates(map[string]any{
				"oauth_access_hash": nil, "oauth_access_expires_at": 0, "oauth_refresh_hash": "",
				"oauth_family_hash": nil, "oauth_code_hash": nil,
			}).Error
		}
		token, err := common.GenerateRandomCharsKey(mcpSecretLength)
		if err != nil {
			return err
		}
		nonce, err := common.GenerateRandomCharsKey(mcpSecretLength)
		if err != nil {
			return err
		}
		now := common.GetTimestamp()
		deadline := min(cred.ExpiresAt, now+mcpOAuthAccessSeconds)
		if deadline <= now {
			return ErrMCPCredentialInvalid
		}
		unsigned := mcpOAuthRefreshPrefix + family + "." + nonce
		pair = &MCPOAuthTokenPair{
			AccessToken:  mcpOAuthAccessPrefix + token,
			RefreshToken: unsigned + "." + common.GenerateHMACWithKey([]byte(cred.SecretHash), unsigned),
			ExpiresIn:    deadline - now,
		}
		return tx.Model(&cred).Updates(map[string]any{
			"oauth_access_hash": mcpOAuthDigest(pair.AccessToken), "oauth_access_expires_at": deadline,
			"oauth_family_hash": mcpOAuthDigest(family), "oauth_refresh_hash": mcpOAuthDigest(pair.RefreshToken),
			"oauth_code_used": true,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	if pair == nil {
		return nil, ErrMCPCredentialInvalid
	}
	return pair, nil
}

func ResolveMCPOAuthAccess(ctx context.Context, token, resource string) (*MCPCredential, *UserBase, error) {
	if len(token) != len(mcpOAuthAccessPrefix)+mcpSecretLength || !strings.HasPrefix(token, mcpOAuthAccessPrefix) {
		return nil, nil, ErrMCPCredentialInvalid
	}
	db := DB.WithContext(ctx)
	credential, err := mcpLiveAccess(db, mcpOAuthDigest(token), resource)
	if err != nil {
		return nil, nil, err
	}
	owner, err := mcpOwner(db, credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion)
	if err != nil {
		return nil, nil, err
	}
	if credential.accessExpired() {
		return nil, nil, ErrMCPCredentialInvalid
	}
	return credential, owner, nil
}

// Long-running DB/cache lookups can cross the token deadline after a query
// selected the row. Recheck at every point that returns an effective grant.
func (credential *MCPCredential) accessExpired() bool {
	return min(credential.ExpiresAt, credential.OAuthAccessExpiresAt) <= common.GetTimestamp()
}

func mcpLiveAccess(db *gorm.DB, proof, resource string) (*MCPCredential, error) {
	if proof == "" || resource == "" {
		return nil, ErrMCPCredentialInvalid
	}
	now := common.GetTimestamp()
	var credential MCPCredential
	result := db.Where("oauth_access_hash = ? AND oauth_enabled = ? AND oauth_access_expires_at > ? AND expires_at > ?", proof, true, now, now).Limit(1).Find(&credential)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 || credential.accessExpired() || credential.OAuthResource != resource || !credential.hasCurrentOAuthRegistration() || (credential.Allows(MCPDashboardAPIScope) && !credential.IsDashboardAPI()) {
		return nil, ErrMCPCredentialInvalid
	}
	credential.accessProof = proof
	return &credential, nil
}

func (credential *MCPCredential) liveAccess(db *gorm.DB) (*MCPCredential, error) {
	if credential == nil || credential.ID <= 0 {
		return nil, ErrMCPCredentialInvalid
	}
	current, err := mcpLiveAccess(db, credential.accessProof, credential.OAuthResource)
	if err != nil {
		return nil, err
	}
	if current.ID != credential.ID || current.OwnerID != credential.OwnerID || current.OwnerRole != credential.OwnerRole ||
		current.OwnerAuthVersion != credential.OwnerAuthVersion || current.ExpiresAt != credential.ExpiresAt || current.OAuthAccessExpiresAt != credential.OAuthAccessExpiresAt ||
		current.SurveyCampaignID != credential.SurveyCampaignID ||
		current.SurveyGrantEndsAt != credential.SurveyGrantEndsAt || !slices.Equal(current.Scopes, credential.Scopes) {
		return nil, ErrMCPCredentialInvalid
	}
	return current, nil
}

// Hold the operator and the delegated tool grant through a management write.
// Callers check the access deadline again before committing the transaction.
func lockMCPToolGrant(tx *gorm.DB, credential *MCPCredential, scope string) (*MCPCredential, error) {
	if credential == nil || credential.ID <= 0 || !credential.Allows(scope) {
		return nil, ErrMCPCredentialInvalid
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		// SQLite has no SELECT FOR UPDATE. Take the writer lock before reading
		// the grant so rotation or revocation cannot race a deferred snapshot.
		if err := tx.Model(&MCPCredential{}).Where("id = ?", credential.ID).
			UpdateColumn("oauth_enabled", gorm.Expr("oauth_enabled")).Error; err != nil {
			return nil, err
		}
	}
	if _, err := mcpOwner(lockForUpdate(tx), credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion); err != nil {
		return nil, err
	}
	return credential.liveAccess(lockForUpdate(tx))
}

func RevalidateMCPCredential(ctx context.Context, credential *MCPCredential) error {
	if credential == nil || credential.accessProof == "" || credential.ID <= 0 {
		return ErrMCPCredentialInvalid
	}
	db := DB.WithContext(ctx)
	if _, err := mcpOwner(db, credential.OwnerID, credential.OwnerRole, credential.OwnerAuthVersion); err != nil {
		return err
	}
	// Rotation or revocation can commit while the owner lookup is waiting.
	_, err := credential.liveAccess(db)
	return err
}
