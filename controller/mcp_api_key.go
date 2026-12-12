package controller

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

var mcpAPIKeyTools = []mcpTool{
	{
		Name: "api_key_list", ReadOnly: true,
		Description: "List the connection owner's main-site relay API keys or read one by ID. Returns settings and the revision for edits. Secrets are available only in the owner's dashboard.",
		Properties:  map[string]mcpParam{"id": mcpManagementID, "limit": mcpManagementLimit, "offset": mcpManagementOffset},
		Run:         mcpListAPIKeys,
	},
	{
		Name:        "api_key_create",
		Description: "Create a relay API key for the connection owner. Reuse the same request_key and parameters on retry. Returns its ID. Defaults to unlimited quota and no expiry; retrieve the secret in the owner's API keys dashboard.",
		Properties:  mcpAPIKeyProperties(true),
		Required:    []string{"name", "group", "request_key"},
		Run:         mcpCreateAPIKey,
	},
	{
		Name:        "api_key_update",
		Description: "Patch one of the connection owner's relay API keys. Read the current revision using api_key_list, then send the changed settings. All unspecified settings and the key itself are retained.",
		Properties:  mcpAPIKeyProperties(false),
		Required:    []string{"id", "base_revision"},
		Run:         mcpUpdateAPIKey,
	},
}

func mcpAPIKeyProperties(create bool) map[string]mcpParam {
	p := map[string]mcpParam{
		"name":              {Type: "string", MaxLength: 50, Description: "Display name (up to 50 UTF-8 bytes)."},
		"group":             {Type: "string", MaxLength: 1024, Description: "Ordered comma-separated groups selectable by the owner. Use auto for automatic selection."},
		"remain_quota":      {Type: "integer", Minimum: 0, Description: "Remaining internal quota units. Setting this selects a finite quota."},
		"unlimited_quota":   {Type: "boolean", Description: "Whether this key has unlimited quota within the owner's balance."},
		"expired_time":      {Type: "integer", Minimum: -1, Maximum: 253402300799, Description: "Expiration Unix time in seconds, or -1 for no expiry."},
		"model_limits":      {Type: "string", MaxLength: 4096, Description: "Comma-separated allowed model names. Empty removes the model restriction."},
		"allow_ips":         {Type: "string", MaxLength: 4096, Description: "One IP address or CIDR per line. Empty removes the IP restriction."},
		"auto_groups":       {Type: "string", MaxLength: 1024, Description: "For group auto, a comma-separated ordered set of selectable groups. Empty inherits the site policy."},
		"cross_group_retry": {Type: "boolean", Description: "Retry across groups in automatic group mode."},
	}
	if create {
		p["request_key"] = mcpParam{Type: "string", MaxLength: 36, Description: "One lowercase UUID per create request; reuse on retry."}
	} else {
		p["id"] = mcpManagementID
		p["base_revision"] = mcpParam{Type: "string", MaxLength: 64}
		p["enabled"] = mcpParam{Type: "boolean", Description: "Enable or disable an existing key."}
	}
	return p
}

func mcpListAPIKeys(c *gin.Context, args map[string]any) (any, error) {
	id, _ := args["id"].(int)
	off, limit := mcpPageArgs(args)
	rows, err := model.ListMCPAPIKeys(c.Request.Context(), c.GetInt("id"), id, off, limit)
	return rows, mcpAPIKeyError(err)
}

func mcpCreateAPIKey(c *gin.Context, args map[string]any) (any, error) {
	groupWriteMu.RLock()
	defer groupWriteMu.RUnlock()
	key := args["request_key"].(string)
	if !model.ValidMCPRequestKey(key) {
		return nil, mcpError("request_key must be a lowercase UUID.")
	}
	v, _ := c.Get("mcp_credential")
	cred, _ := v.(*model.MCPCredential)
	id, replayed, err := model.CreateMCPAPIKey(c.Request.Context(), cred, key, args, mcpAPIKeyEdits(args))
	if err != nil {
		return nil, mcpAPIKeyError(err)
	}
	return gin.H{"id": id, "replayed": replayed}, nil
}

func mcpUpdateAPIKey(c *gin.Context, args map[string]any) (any, error) {
	groupWriteMu.RLock()
	defer groupWriteMu.RUnlock()
	v, _ := c.Get("mcp_credential")
	cred, _ := v.(*model.MCPCredential)
	row, err := model.UpdateMCPAPIKey(c.Request.Context(), cred, args["id"].(int), args["base_revision"].(string), mcpAPIKeyEdits(args))
	return row, mcpAPIKeyError(err)
}

func mcpAPIKeyError(err error) error {
	switch {
	case errors.Is(err, model.ErrTokenUpdateCacheUnconfirmed):
		return mcpError("API key settings were saved but the cache refresh could not be confirmed. Read the current settings before retrying.")
	case errors.Is(err, model.ErrQuotaCacheUnavailable):
		return mcpError("The API key has an unsettled billing operation. Read its current state before retrying.")
	case errors.Is(err, model.ErrUserTokenLimit):
		return mcpError("The account has reached its API key limit.")
	case errors.Is(err, model.ErrMCPAPIKeyRequestConflict):
		return mcpError("This request_key already belongs to a different API key creation request.")
	case errors.Is(err, model.ErrMCPRecordChanged):
		return mcpError("The API key changed. Read its current revision before editing.")
	case errors.Is(err, gorm.ErrRecordNotFound):
		return mcpError("API key not found.")
	case errors.Is(err, model.ErrMCPListTextTooLarge):
		return mcpError("The API key settings exceed the result limit. Request fewer rows or use the dashboard.")
	}
	return err
}

func mcpAPIKeyCSV(raw string, maxCount, maxBytes int) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	values := strings.Split(raw, ",")
	if len(values) > maxCount || len(raw) > maxBytes {
		return nil, mcpError("Too many entries or an overlong API key setting.")
	}
	for i, s := range values {
		s = strings.TrimSpace(s)
		if s == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 || slices.Contains(values[:i], s) {
			return nil, mcpError("API key lists require distinct nonempty values.")
		}
		values[i] = s
	}
	return values, nil
}

// The model invokes this callback with the locked target and the current account
// group, and writes only the selected columns. Balances on unrelated edits are preserved.
func mcpAPIKeyEdits(args map[string]any) model.MCPAPIKeyEdit {
	return func(t *model.Token, userGroup string) ([]string, error) {
		var fields []string
		if name, ok := args["name"].(string); ok {
			name = strings.TrimSpace(name)
			if name == "" || len(name) > 50 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return nil, mcpError("An API key name must contain 1 to 50 printable UTF-8 bytes.")
			}
			t.Name = name
			fields = append(fields, "name")
		}
		group, groupChanged := args["group"].(string)
		enabled, setEnabled := args["enabled"].(bool)
		if groupChanged || (enabled && setEnabled) {
			if !groupChanged {
				group = t.Group
			}
			groups, err := mcpAPIKeyCSV(group, maxTokenGroups, 1024)
			if err != nil {
				return nil, err
			}
			if len(groups) == 0 {
				return nil, mcpError("Select at least one group.")
			}
			for _, g := range groups {
				if g != "auto" && !service.IsUserSelectableGroup(userGroup, g) {
					return nil, mcpError("The requested group is unavailable to this account.")
				}
			}
			if groupChanged {
				t.Group = strings.Join(groups, ",")
				fields = append(fields, "group")
				if t.Group != "auto" {
					t.CrossGroupRetry = false
					_ = t.SetAutoGroups(nil)
					fields = append(fields, "cross_group_retry", "auto_groups")
				}
			}
		}
		if raw, ok := args["auto_groups"].(string); ok {
			groups, err := mcpAPIKeyCSV(raw, setting.GetMaxTokenAutoGroups(), 1024)
			if err != nil {
				return nil, err
			}
			if len(groups) > 0 && t.Group != "auto" {
				return nil, mcpError("auto_groups requires group auto.")
			}
			for _, g := range groups {
				if !service.IsUserSelectableGroup(userGroup, g) {
					return nil, mcpError("An automatic group is unavailable to this account.")
				}
			}
			if err := t.SetAutoGroups(groups); err != nil {
				return nil, err
			}
			fields = append(fields, "auto_groups")
		}
		if cross, ok := args["cross_group_retry"].(bool); ok {
			if cross && t.Group != "auto" {
				return nil, mcpError("cross_group_retry requires group auto.")
			}
			t.CrossGroupRetry = cross
			fields = append(fields, "cross_group_retry")
		}
		quota, hasQuota := args["remain_quota"].(int)
		unlimited, hasUnlimited := args["unlimited_quota"].(bool)
		if hasQuota {
			if quota < 0 || int64(quota) > tokenQuotaLimit().IntPart() || (hasUnlimited && unlimited && quota != 0) {
				return nil, mcpError("Invalid remaining quota for this API key.")
			}
			t.RemainQuota = quota
			t.UnlimitedQuota = false
			fields = append(fields, "remain_quota", "unlimited_quota")
		}
		if hasUnlimited {
			if !unlimited && (t.RemainQuota < 0 || int64(t.RemainQuota) > tokenQuotaLimit().IntPart()) {
				return nil, mcpError("Set a valid remaining quota when switching to finite quota.")
			}
			t.UnlimitedQuota = unlimited
			fields = append(fields, "unlimited_quota")
		}
		if expiry, ok := args["expired_time"].(int); ok {
			if expiry != -1 && expiry <= 0 {
				return nil, mcpError("Expiry must be a positive Unix timestamp or -1.")
			}
			t.ExpiredTime = int64(expiry)
			fields = append(fields, "expired_time")
		}
		if raw, ok := args["model_limits"].(string); ok {
			models, err := mcpAPIKeyCSV(raw, 256, 4096)
			if err != nil {
				return nil, err
			}
			t.ModelLimits = strings.Join(models, ",")
			t.ModelLimitsEnabled = len(models) > 0
			fields = append(fields, "model_limits", "model_limits_enabled")
		}
		if raw, ok := args["allow_ips"].(string); ok {
			if len(raw) > 4096 {
				return nil, mcpError("IP restriction is too long.")
			}
			if raw != "" {
				ips := strings.Split(raw, "\n")
				for i, ip := range ips {
					ip = strings.TrimSpace(ip)
					addr, err := netip.ParseAddr(ip)
					if err != nil || addr.Zone() != "" {
						if _, err := netip.ParsePrefix(ip); err != nil {
							return nil, mcpError("Expected one IP address or CIDR per line.")
						}
					}
					ips[i] = ip
				}
				raw = strings.Join(ips, "\n")
			}
			t.AllowIps = &raw
			fields = append(fields, "allow_ips")
		}
		if setEnabled {
			t.Status = common.TokenStatusDisabled
			if enabled {
				t.Status = common.TokenStatusEnabled
				if t.EffectiveStatus(common.GetTimestamp()) != common.TokenStatusEnabled {
					return nil, mcpError("An expired or exhausted API key cannot be enabled.")
				}
			}
			fields = append(fields, "status")
		}
		if len(fields) == 0 {
			return nil, mcpError("Specify at least one API key setting to update.")
		}
		return fields, nil
	}
}
