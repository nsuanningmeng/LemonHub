package model

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

const (
	MCPUserSetGroup  = "user_set_group"
	MCPUserSetStatus = "user_set_status"
)

var (
	ErrMCPUserGroup       = errors.New("unknown routing group")
	ErrMCPDisableRoot     = errors.New("cannot disable a root account")
	ErrMCPUserAuthPublish = errors.New("account change committed; authentication cache refresh unavailable")
)

// This projection belongs to administrative reads. Existing profile lookup
// delegations retain their original fields and revisions.
type MCPAdminUser struct {
	ID          int    `json:"id"`
	SiteID      int    `json:"site_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Group       string `json:"group"`
	Role        int    `json:"role"`
	Status      int    `json:"status"`
	AuthVersion int64  `json:"-"`
	Revision    string `json:"revision" gorm:"-"`
}

func mcpAdminUserColumns(db *gorm.DB) *gorm.DB {
	return db.Select("id, site_id, role, status, auth_version, " + boundedCatalogText("username", 64*utf8.UTFMax) + ", " +
		boundedCatalogText("display_name", 20*utf8.UTFMax) + ", " + boundedCatalogText(commonGroupCol, 64*utf8.UTFMax))
}

func (user *MCPAdminUser) setRevision() error {
	if err := validateMCPAdminCatalogText(user.Username, user.DisplayName, user.Group); err != nil {
		return err
	}
	// Including the security generation catches a disable/enable cycle even
	// when all publicly visible fields have returned to their previous values.
	revision, err := MCPRecordRevision([]any{"user_admin", user.ID, user.SiteID, user.Username, user.DisplayName,
		user.Group, user.Role, user.Status, user.AuthVersion})
	user.Revision = revision
	return err
}

func readMCPAdminUser(query *gorm.DB, id int) (*MCPAdminUser, error) {
	var user MCPAdminUser
	result := mcpAdminUserColumns(query).Where("id = ?", id).Limit(1).Find(&user)
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	if err := user.setRevision(); err != nil {
		return nil, err
	}
	return &user, nil
}

func ReadMCPAdminUser(ctx context.Context, role, siteScope, id int) (*MCPAdminUser, error) {
	return readMCPAdminUser(mcpManageableUsers(DB.WithContext(ctx), role, siteScope), id)
}

type MCPAdminUserPage struct {
	Users   []MCPAdminUser `json:"users"`
	HasMore bool           `json:"has_more"`
}

func ListMCPAdminUsers(ctx context.Context, role, siteScope, afterID, limit int) (*MCPAdminUserPage, error) {
	if afterID < 0 || limit < 1 || limit > 100 {
		return nil, errors.New("invalid account page")
	}
	users := make([]MCPAdminUser, 0, limit+1)
	query := mcpManageableUsers(DB.WithContext(ctx), role, siteScope)
	if err := mcpAdminUserColumns(query).Where("id > ?", afterID).Order("id ASC").Limit(limit + 1).Find(&users).Error; err != nil {
		return nil, err
	}
	more := len(users) > limit
	if more {
		users = users[:limit]
	}
	// Leave room for the page wrapper and separators. Clients advance by the
	// last returned ID, so a large page can end early without skipping a row.
	budget := MCPAdminMaxResponseBytes - 64
	for i := range users {
		if err := users[i].setRevision(); err != nil {
			return nil, err
		}
		data, err := common.Marshal(users[i])
		if err != nil {
			return nil, err
		}
		budget -= len(data) + 1
		if budget < 0 {
			users, more = users[:i], true
			break
		}
	}
	return &MCPAdminUserPage{Users: users, HasMore: more}, nil
}

// A single-field command cannot write a caller-supplied account snapshot,
// authorization role, login binding or wallet column.
type MCPUserAccessChange struct {
	Group        *string
	Enabled      *bool
	BaseRevision string
}

func (change MCPUserAccessChange) Apply(ctx context.Context, principal *MCPCredential, siteScope, id int) (*MCPAdminUser, error) {
	if id <= 0 || len(change.BaseRevision) != 64 || (change.Group == nil) == (change.Enabled == nil) {
		return nil, errors.New("invalid account change")
	}
	scope := MCPUserSetStatus
	if change.Group != nil {
		name := *change.Group
		if name == "" || strings.TrimSpace(name) != name || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 ||
			strings.IndexFunc(name, unicode.IsControl) >= 0 || !ratio_setting.ContainsGroupRatio(name) {
			return nil, ErrMCPUserGroup
		}
		scope = MCPUserSetGroup
	}
	var current *MCPAdminUser
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		grant, err := lockMCPToolGrant(tx, principal, scope)
		if err != nil {
			return err
		}
		query := mcpManageableUsers(tx, grant.OwnerRole, siteScope)
		current, err = readMCPAdminUser(lockForUpdate(query), id)
		if err != nil {
			return err
		}
		if grant.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		if current.Revision != change.BaseRevision {
			return ErrMCPRecordChanged
		}
		field := "status"
		var value any
		if change.Group != nil {
			if *change.Group == current.Group {
				return nil
			}
			field, current.Group, value = "group", *change.Group, *change.Group
		} else {
			status := common.UserStatusEnabled
			if !*change.Enabled {
				if current.Role == common.RoleRootUser {
					return ErrMCPDisableRoot
				}
				status = common.UserStatusDisabled
			}
			if status == current.Status {
				return nil
			}
			current.Status, value = status, status
		}
		current.AuthVersion, err = IncrementUserAuthVersionWithTx(tx, id)
		if err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", id).UpdateColumn(field, value).Error; err != nil {
			return err
		}
		// Old login sessions, cached tokens, and refresh attempts also verify the
		// account version. Mark only the old sessions revoked in the same commit;
		// a later login must never be taken down by post-commit session cleanup.
		now := common.GetTimestamp()
		if err := tx.Model(&UserSession{}).Where("user_id = ? AND user_auth_version < ? AND status = ? AND expires_at > ?",
			id, current.AuthVersion, UserSessionStatusActive, now).Updates(map[string]any{
			"status": UserSessionStatusRevoked, "revoked_at": now, "revoked_reason": "admin_user_security_changed",
		}).Error; err != nil {
			return err
		}
		if grant.accessExpired() {
			return ErrMCPCredentialInvalid
		}
		return current.setRevision()
	})
	if err != nil {
		return nil, err
	}
	// A replay with a freshly read revision also repairs a post-commit cache
	// outage. The publisher uses the current DB state and preserves live quota.
	if common.RedisEnabled {
		// A committed restrictive change remains effective if the client
		// disconnects or a pending wallet settlement blocks metadata writes.
		publishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := publishCommittedUserAuthVersionContext(publishCtx, id, current.AuthVersion); err != nil {
			return nil, ErrMCPUserAuthPublish
		}
		query := DB.WithContext(publishCtx)
		// Old notification settings may contain large user-controlled TEXT.
		// Keep that data out of this request. The normal account reader can
		// hydrate it after seeing the durable version floor.
		lengths := make([]string, 0, 4)
		for _, column := range []string{"username", commonGroupCol, "email", "setting"} {
			lengths = append(lengths, "COALESCE("+catalogByteLength(column, false)+",0)")
		}
		query = query.Where(strings.Join(lengths, "+")+" <= ?", MCPAdminMaxResponseBytes)
		if err := publishUserAuthCache(query, id); err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMCPUserAuthPublish
		}
	}
	return current, nil
}
