package model

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// MCPChannelStatus deliberately projects only routing and health fields. Using a
// dedicated result type keeps new Channel fields out of the delegated API.
type MCPChannelStatus struct {
	ID           int     `json:"id"`
	Name         string  `json:"name"`
	Type         int     `json:"type"`
	Status       int     `json:"status"`
	Priority     *int64  `json:"priority"`
	Weight       *uint   `json:"weight"`
	Tag          *string `json:"tag"`
	TestTime     int64   `json:"test_time"`
	ResponseTime int     `json:"response_time_ms"`
}

func GetMCPChannelStatus(ctx context.Context, id int) (int, error) {
	var row MCPChannelStatus
	err := DB.WithContext(ctx).Model(&Channel{}).Select("status").Where("id = ?", id).Take(&row).Error
	return row.Status, err
}

var ErrMCPListTextTooLarge = errors.New("a list entry exceeds the MCP text limit")

// List identifiers can be unbounded TEXT in existing databases. Read one extra
// byte/character so an oversized identifier can never masquerade as a real one.
// The column is always a schema constant, never a caller argument.
func mcpListTextColumn(column string, sqlite bool) string {
	if sqlite {
		return "SUBSTR(CAST(" + column + " AS BLOB),1,1025) AS " + column
	}
	return "SUBSTR(" + column + ",1,1025) AS " + column
}

func ListMCPChannels(ctx context.Context, id, offset, limit int) ([]MCPChannelStatus, error) {
	var channels []MCPChannelStatus
	sqlite := common.UsingMainDatabase(common.DatabaseTypeSQLite)
	columns := "id, type, status, priority, weight, test_time, response_time, " +
		mcpListTextColumn("name", sqlite) + ", " + mcpListTextColumn("tag", sqlite)
	query := DB.WithContext(ctx).Model(&Channel{}).Select(columns)
	if id > 0 {
		query = query.Where("id = ?", id)
	}
	err := query.Order("id").Offset(offset).Limit(limit).Find(&channels).Error
	if err != nil {
		return nil, err
	}
	for _, channel := range channels {
		if len(channel.Name) > 1024 || (channel.Tag != nil && len(*channel.Tag) > 1024) {
			return nil, ErrMCPListTextTooLarge
		}
	}
	return channels, nil
}

type MCPChannelRoutes struct {
	ID        int     `json:"id"`
	Models    string  `json:"models"`
	Group     string  `json:"groups"`
	TestModel *string `json:"test_model"`
	Revision  string  `json:"revision"`
}

// Only editable fields participate in optimistic locking. Usage counters and
// health probes can change independently without invalidating an operator's read.
type mcpChannelEditState struct {
	ID        int
	Name      string
	Weight    *uint
	Tag       *string
	Remark    *string
	Models    string
	Group     string
	TestModel *string
}

func readMCPChannelEditState(tx *gorm.DB, id int) (mcpChannelEditState, error) {
	var state mcpChannelEditState
	// Legacy channel fields may be TEXT. Check their combined byte length in
	// the database before transferring them to the process for revision checks.
	columns := []string{"models", commonGroupCol, "test_model", "name", "tag", "remark"}
	sizes := make([]string, 0, len(columns))
	for _, column := range columns {
		size := "OCTET_LENGTH(" + column + ")"
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			size = "LENGTH(CAST(" + column + " AS BLOB))"
		}
		sizes = append(sizes, "COALESCE("+size+",0)")
	}
	err := tx.Model(&Channel{}).Select("id", "name", "weight", "tag", "remark", "models", "group", "test_model").
		Where("id = ?", id).Where(strings.Join(sizes, "+")+" <= ?", 64<<10).Take(&state).Error
	return state, err
}

func GetMCPChannelRoutes(ctx context.Context, id int) (MCPChannelRoutes, error) {
	state, err := readMCPChannelEditState(DB.WithContext(ctx), id)
	if err != nil {
		return MCPChannelRoutes{}, err
	}
	revision, err := MCPRecordRevision(state)
	if err != nil {
		return MCPChannelRoutes{}, err
	}
	return MCPChannelRoutes{ID: state.ID, Models: state.Models, Group: state.Group, TestModel: state.TestModel, Revision: revision}, nil
}

var ErrMCPChannelStatusChanged = errors.New("channel configuration has changed")
var ErrMCPChannelRouteLimit = errors.New("too many channel routing entries")

// MCPChannelPatch applies a partial update without serializing a full Channel,
// which also holds credentials and the independently changing key state.
type MCPChannelPatch struct {
	Revision  string
	Name      *string
	Weight    *int
	Tag       *string
	Remark    *string
	Models    *string
	Groups    *string
	TestModel *string
}

func UpdateMCPChannelRouting(ctx context.Context, id int, patch MCPChannelPatch) error {
	_, err := patch.Apply(ctx, id)
	return err
}

// Apply checks the caller's revision and commits the routing copies in the same
// transaction. The result indicates whether the local cache needs a refresh.
func (patch MCPChannelPatch) Apply(ctx context.Context, id int) (bool, error) {
	updates := make(map[string]any)
	abilities := make(map[string]any)
	if patch.Name != nil {
		updates["name"] = *patch.Name
	}
	if patch.Weight != nil {
		updates["weight"] = *patch.Weight
		abilities["weight"] = *patch.Weight
	}
	if patch.Tag != nil {
		updates["tag"] = *patch.Tag
		abilities["tag"] = *patch.Tag
	}
	if patch.Remark != nil {
		updates["remark"] = *patch.Remark
	}
	var routes Channel
	if patch.Models != nil {
		routes.Models = *patch.Models
		updates["models"] = routes.Models
	}
	if patch.Groups != nil {
		routes.Group = *patch.Groups
		updates["group"] = routes.Group
	}
	if err := routes.ValidateRoutes(); err != nil {
		return false, err
	}
	if patch.TestModel != nil {
		updates["test_model"] = *patch.TestModel
	}
	if len(updates) == 0 {
		return false, errors.New("no channel fields specified")
	}
	refresh := true
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		stored, err := readMCPChannelEditState(lockForUpdate(tx), id)
		if err != nil {
			return err
		}
		if err := CheckMCPRecordRevision(WithMCPRecordRevision(ctx, patch.Revision), stored); err != nil {
			return err
		}
		// A metadata-only retry needs no writes or full routing rebuild when
		// both the database and the local cache already match. Routing/weight
		// patches still reconcile the separately stored ability copies.
		if patch.Weight == nil && patch.Tag == nil && patch.Models == nil && patch.Groups == nil {
			storedMetadata := Channel{Name: stored.Name, Remark: stored.Remark, TestModel: stored.TestModel}
			if patch.matchesMetadata(&storedMetadata) {
				refresh = false
				return nil
			}
		}
		if err := tx.Model(&Channel{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if patch.Models != nil || patch.Groups != nil {
			var routing Channel
			if err := tx.Select("id", "models", "group", "priority", "weight", "tag", "status").First(&routing, id).Error; err != nil {
				return err
			}
			// Bound the number of generated abilities, including values saved by older clients.
			nModels, nGroups := strings.Count(routing.Models, ",")+1, strings.Count(routing.Group, ",")+1
			if nModels > 4096/nGroups {
				return ErrMCPChannelRouteLimit
			}
			return routing.UpdateAbilities(tx)
		}
		if len(abilities) > 0 {
			return tx.Model(&Ability{}).Where("channel_id = ?", id).Updates(abilities).Error
		}
		return nil
	})
	if err == nil && !refresh && common.MemoryCacheEnabled {
		// Never take the cache lock while holding a DB connection. The status
		// publisher reads committed rows while holding this same lock.
		channelSyncLock.RLock()
		refresh = !patch.matchesMetadata(channelsIDM[id])
		channelSyncLock.RUnlock()
	}
	return refresh, err
}

func (patch MCPChannelPatch) matchesMetadata(ch *Channel) bool {
	return ch != nil && (patch.Name == nil || *patch.Name == ch.Name) &&
		(patch.TestModel == nil || (ch.TestModel != nil && *patch.TestModel == *ch.TestModel)) &&
		(patch.Remark == nil || (ch.Remark != nil && *patch.Remark == *ch.Remark))
}

type MCPUserProfile struct {
	ID          int    `json:"id"`
	SiteID      int    `json:"site_id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Status      int    `json:"status"`
	Role        int    `json:"role"`
	Revision    string `json:"revision" gorm:"-"`
	Remark      string `json:"-"`
}

// The remark participates in conflict detection without being returned to a lookup caller.
func (p *MCPUserProfile) revision() (string, error) {
	// An oversized legacy field must not turn its truncated prefix into a
	// writable revision. Bound all text before it enters a page of profiles.
	if !utf8.ValidString(p.Username) || utf8.RuneCountInString(p.Username) > 64 ||
		!utf8.ValidString(p.DisplayName) || utf8.RuneCountInString(p.DisplayName) > 20 ||
		!utf8.ValidString(p.Remark) || utf8.RuneCountInString(p.Remark) > 255 {
		return "", errors.New("user profile exceeds MCP field limits")
	}
	return MCPRecordRevision([]any{"user_profile", p.ID, p.SiteID, p.Username, p.DisplayName, p.Status, p.Role, p.Remark})
}

func mcpManageableUsers(db *gorm.DB, operatorRole, siteScope int) *gorm.DB {
	users := db.Model(&User{})
	if operatorRole != common.RoleAdminUser && operatorRole != common.RoleRootUser {
		return users.Where("1 = 0")
	}
	if operatorRole != common.RoleRootUser {
		users = users.Where("role < ?", operatorRole)
	}
	if siteScope != SiteScopeAll {
		users = users.Where("site_id = ?", siteScope)
	}
	return users
}

func mcpUserProfileColumns(db *gorm.DB) *gorm.DB {
	const fields = "id, site_id, status, role, "
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return db.Select(fields+"SUBSTR(CAST(username AS BLOB),1,?) AS username, SUBSTR(CAST(display_name AS BLOB),1,?) AS display_name, SUBSTR(CAST(remark AS BLOB),1,?) AS remark",
			64*utf8.UTFMax+1, 20*utf8.UTFMax+1, 255*utf8.UTFMax+1)
	}
	return db.Select(fields + "SUBSTR(username,1,65) AS username, SUBSTR(display_name,1,21) AS display_name, SUBSTR(remark,1,256) AS remark")
}

func FindMCPUsers(ctx context.Context, operatorRole, siteScope, id int, username string) ([]MCPUserProfile, error) {
	var profiles []MCPUserProfile
	query := mcpManageableUsers(DB.WithContext(ctx), operatorRole, siteScope)
	if id > 0 {
		query = query.Where("id = ?", id)
	} else {
		query = query.Where("username = ?", username)
	}
	// Usernames can be duplicated across sites. Return the site and stable user ID.
	if err := mcpUserProfileColumns(query).Order("id").Limit(100).Find(&profiles).Error; err != nil {
		return nil, err
	}
	for i := range profiles {
		revision, err := profiles[i].revision()
		if err != nil {
			return nil, err
		}
		profiles[i].Revision = revision
		profiles[i].Remark = ""
	}
	return profiles, nil
}

func EditMCPUserProfile(ctx context.Context, operatorRole, siteScope, id int, displayName, remark *string, baseRevision string) (string, error) {
	if displayName == nil && remark == nil {
		return "", errors.New("no profile fields specified")
	}
	var nextRevision string
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var profile MCPUserProfile
		user := mcpManageableUsers(tx, operatorRole, siteScope).Where("id = ?", id)
		if err := mcpUserProfileColumns(lockForUpdate(user)).Take(&profile).Error; err != nil {
			return err
		}
		current, err := profile.revision()
		if err != nil {
			return err
		}
		if current != baseRevision {
			return ErrMCPRecordChanged
		}
		updates := make(map[string]any, 2)
		if displayName != nil && profile.DisplayName != *displayName {
			profile.DisplayName = *displayName
			updates["display_name"] = *displayName
		}
		if remark != nil && profile.Remark != *remark {
			profile.Remark = *remark
			updates["remark"] = *remark
		}
		if len(updates) != 0 {
			if err := mcpManageableUsers(tx, operatorRole, siteScope).Where("id = ?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		nextRevision, err = profile.revision()
		return err
	})
	if err != nil {
		return "", err
	}
	return nextRevision, nil
}

type MCPUsageLog struct {
	ID               int    `json:"id,omitempty"`
	RequestID        string `json:"request_id"`
	SiteID           int    `json:"site_id"`
	UserID           int    `json:"user_id"`
	ChannelID        int    `json:"channel_id"`
	ModelName        string `json:"model"`
	CreatedAt        int64  `json:"created_at"`
	Type             int    `json:"type"`
	Quota            int    `json:"quota"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
}

type MCPUsageFilter struct {
	Start, End int
	SiteScope  int
	UserID     int
	ChannelID  int
	Model      string
	RequestID  string
	ErrorsOnly bool
}

func (filter MCPUsageFilter) query(ctx context.Context) *gorm.DB {
	query := LOG_DB.WithContext(ctx).Model(&Log{}).Where("created_at >= ? AND created_at <= ?", filter.Start, filter.End)
	if filter.SiteScope != SiteScopeAll {
		query = query.Where("site_id = ?", filter.SiteScope)
	}
	if filter.UserID > 0 {
		query = query.Where("user_id = ?", filter.UserID)
	}
	if filter.ChannelID > 0 {
		query = query.Where("channel_id = ?", filter.ChannelID)
	}
	if filter.Model != "" {
		query = query.Where("model_name = ?", filter.Model)
	}
	return query
}

func (filter MCPUsageFilter) Logs(ctx context.Context, offset, limit int) ([]MCPUsageLog, error) {
	var rows []MCPUsageLog
	order := "created_at DESC, id DESC"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	sqlite := common.UsingLogDatabase(common.DatabaseTypeSQLite)
	columns := "site_id, user_id, channel_id, created_at, type, quota, prompt_tokens, completion_tokens, " +
		mcpListTextColumn("request_id", sqlite) + ", " + mcpListTextColumn("model_name", sqlite)
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		columns = "id, " + columns
	}
	query := filter.query(ctx)
	if filter.RequestID != "" {
		if !ValidMCPLogRequestID(filter.RequestID) {
			return nil, ErrMCPLogLookup
		}
		query = matchMCPLogRequestID(query, filter.RequestID)
	}
	if filter.ErrorsOnly {
		query = query.Where("type = ?", LogTypeError)
	} else {
		query = query.Where("type IN ?", []int{LogTypeConsume, LogTypeError})
	}
	err := query.
		Select(columns).
		Order(order).Offset(offset).Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if len(row.RequestID) > 1024 || len(row.ModelName) > 1024 {
			return nil, ErrMCPListTextTooLarge
		}
	}
	return rows, nil
}

type MCPUsageTotal struct {
	Requests int64 `json:"requests"`
	Quota    int64 `json:"quota,string"`
}

type MCPUsageSummary struct {
	MCPUsageTotal
	Tokens int64 `json:"tokens,string"`
}

func (filter MCPUsageFilter) Summary(ctx context.Context) (MCPUsageSummary, error) {
	var total MCPUsageSummary
	query := filter.query(ctx).Where("type = ?", LogTypeConsume)
	const billing = "COUNT(*) AS requests, COALESCE(SUM(quota), 0) AS quota"
	err := query.Session(&gorm.Session{}).Select(billing + ", " + tokenStatisticsSumSQL() + " AS tokens").Scan(&total).Error
	if sqliteTokenStatisticsOverflow(err) {
		// Preserve the dashboard's normalized, saturated token semantics even on SQLite.
		total.Tokens, _, err = sumTokenStatisticsRows(query.Session(&gorm.Session{}))
		if err == nil {
			err = query.Select(billing).Scan(&total.MCPUsageTotal).Error
		}
	}
	return total, err
}

type MCPUserUsage struct {
	SiteID int `json:"site_id"`
	UserID int `json:"user_id"`
	MCPUsageTotal
}

func (filter MCPUsageFilter) TopUsers(ctx context.Context, limit int) ([]MCPUserUsage, error) {
	var users []MCPUserUsage
	err := filter.query(ctx).Where("type = ?", LogTypeConsume).
		Select("site_id, user_id, COUNT(*) AS requests, SUM(quota) AS quota").Group("site_id, user_id").
		Order("quota DESC, site_id ASC, user_id ASC").Limit(limit).Scan(&users).Error
	return users, err
}
