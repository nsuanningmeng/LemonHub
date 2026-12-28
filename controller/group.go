package controller

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func GetGroups(c *gin.Context) {
	limit := 0
	if isMCPAdminOperation(c) {
		limit = MCPAdminMaxListRows
	}
	groupNames, ok := ratio_setting.GroupNames(limit)
	if !ok {
		common.ApiErrorMsg(c, "too many routing groups")
		return
	}
	if limit > 0 {
		budget := MCPAdminMaxResponseBytes
		for _, name := range groupNames {
			budget -= len(name) + 1
			if budget < 0 {
				common.ApiErrorMsg(c, "routing group response exceeds budget")
				return
			}
		}
	}
	if limit == 0 && c.Query("scope") == "users" {
		names := make(map[string]struct{}, len(groupNames))
		for _, name := range groupNames {
			names[name] = struct{}{}
		}
		// Rule sources identify user groups. Their target groups do not
		// become assignable to users or API keys through these rules.
		settings := ratio_setting.GetGroupRatioSetting()
		for name := range settings.GroupGroupRatio.ReadAll() {
			names[name] = struct{}{}
		}
		for name := range settings.GroupSpecialUsableGroup.ReadAll() {
			names[name] = struct{}{}
		}
		groupNames = make([]string, 0, len(names))
		for name := range names {
			if strings.TrimSpace(name) != "" {
				groupNames = append(groupNames, name)
			}
		}
		slices.Sort(groupNames)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    groupNames,
	})
}

func GetUserGroups(c *gin.Context) {
	usableGroups := make(map[string]map[string]interface{})
	// The public route has no dashboard identity. UserAuth supplies the
	// authoritative group on /self/groups without another database lookup.
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	userUsableGroups := service.GetUserUsableGroups(userGroup)
	for groupName, _ := range ratio_setting.GetGroupRatioCopy() {
		// UserUsableGroups contains the groups that the user can use
		if desc, ok := userUsableGroups[groupName]; ok {
			usableGroups[groupName] = map[string]interface{}{
				"ratio": service.GetUserGroupRatio(userGroup, groupName),
				"desc":  desc,
			}
		}
	}
	if _, ok := userUsableGroups["auto"]; ok {
		usableGroups["auto"] = map[string]interface{}{
			"ratio": "自动",
			"desc":  setting.GetUsableGroupDescription("auto"),
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    usableGroups,
	})
}

// Serialize renaming with read-modify-write operations that can restore a
// stale group or validate a new assignment against the previous policy.
// Acquire after reading request bodies, before reading group-dependent state.
var groupWriteMu sync.RWMutex

func RenameGroup(c *gin.Context) {
	var request struct {
		OldName string `json:"old_name"`
		NewName string `json:"new_name"`
	}
	if err := common.DecodeJson(c.Request.Body, &request); err != nil {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	groupWriteMu.Lock()
	defer groupWriteMu.Unlock()
	err := model.RenameGroup(request.OldName, request.NewName)
	switch {
	case err == nil:
		common.ApiSuccess(c, nil)
	case errors.Is(err, model.ErrInvalidGroupName):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameInvalid)
	case errors.Is(err, model.ErrGroupNotFound):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameMissing)
	case errors.Is(err, model.ErrGroupNameConflict):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameConflict)
	case errors.Is(err, model.ErrGroupListTooLong):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameTooLong)
	case errors.Is(err, model.ErrGroupInUse):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameInUse)
	case errors.Is(err, model.ErrSubscriptionOrderPlanSnapshot):
		common.ApiErrorI18n(c, i18n.MsgGroupRenameInvalidOrder)
	case errors.Is(err, model.ErrGroupPendingOrder):
		common.ApiErrorI18n(c, i18n.MsgGroupRenamePending)
	case errors.Is(err, model.ErrGroupCacheRefresh):
		common.SysError("group rename committed with cache refresh errors")
		common.ApiSuccessI18n(c, i18n.MsgGroupRenameCache, nil)
	default:
		// Driver errors may include sensitive option values and token data.
		common.SysError("group rename transaction failed")
		common.ApiErrorI18n(c, i18n.MsgGroupRenameFailed)
	}
}
