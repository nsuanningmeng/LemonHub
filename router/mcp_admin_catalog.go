package router

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
)

var (
	adminCatalogID     = adminInt(1, 2147483647)
	adminCatalogStatus = adminInt(0, 1)
	adminIconName      = regexp.MustCompile("^[a-zA-Z0-9_.-]{0,128}$")
	vendorFields       = []string{"id", "name", "description", "icon", "status", "created_time", "updated_time"}
	modelFields        = []string{"id", "model_name", "description", "icon", "tags", "vendor_id", "status", "sync_official", "name_rule", "created_time", "updated_time"}
	prefillFields      = []string{"id", "name", "type", "description", "created_time", "updated_time"}
	siteFields         = []string{"id", "name", "owner_user_id", "status", "wallet_balance", "wallet_warn_threshold", "discount_rate", "model_price_rate", "model_price_rate_max", "created_time", "updated_time"}
	systemTaskFields   = []string{"id", "task_id", "type", "status", "created_at", "updated_at"}
	adminEndpointTypes = []string{"openai", "openai-response", "openai-response-compact", "openai-alpha-search", "deepseek-tools-search", "deepseek-tools-fetch", "anthropic", "gemini", "jina-rerank", "image-generation", "embeddings", "openai-video"}
)

type catalogQuery map[string]func(string) bool

func queryRange(min, max int64) func(string) bool {
	return func(s string) bool {
		n, err := strconv.ParseInt(s, 10, 64)
		return err == nil && strconv.FormatInt(n, 10) == s && n >= min && n <= max
	}
}

func queryChoice(values ...string) func(string) bool {
	return func(s string) bool { return slices.Contains(values, s) }
}

func queryKeyword(s string) bool {
	b, err := common.Marshal(s)
	return err == nil && adminText(128, true)(b)
}

func adminRead(queryRules catalogQuery, required ...string) func(url.Values, []byte) error {
	return func(q url.Values, b []byte) error {
		if len(b) > 0 {
			return errAdminFields
		}
		for _, k := range required {
			if !q.Has(k) {
				return errAdminFields
			}
		}
		for k, values := range q {
			rule := queryRules[k]
			if rule == nil || len(values) != 1 || !rule(values[0]) {
				return errAdminFields
			}
		}
		return nil
	}
}

func pagedRead(filters catalogQuery) func(url.Values, []byte) error {
	rules := catalogQuery{"p": queryRange(1, 1000), "page_size": queryRange(1, 100)}
	maps.Copy(rules, filters)
	return adminRead(rules)
}

func catalogIcon(raw json.RawMessage) bool {
	var icon string
	return common.GetJsonType(raw) == "string" && common.Unmarshal(raw, &icon) == nil && adminIconName.MatchString(icon)
}

// Model endpoints are stored as a JSON string. Only named built-in API surfaces
// are writable here. Custom paths, headers and URLs require dashboard review.
func catalogEndpoints(raw json.RawMessage) bool {
	var encoded string
	if common.GetJsonType(raw) != "string" || common.Unmarshal(raw, &encoded) != nil || len(encoded) > 1024 {
		return false
	}
	if encoded == "" {
		return true
	}
	var values []string
	if common.UnmarshalJsonStr(encoded, &values) != nil || values == nil || len(values) > len(adminEndpointTypes) {
		return false
	}
	for _, v := range values {
		if !slices.Contains(adminEndpointTypes, v) {
			return false
		}
	}
	return true
}

func catalogObject(fields map[string]adminRule, required []string, replace bool) adminRule {
	if replace {
		fields = maps.Clone(fields)
		fields["id"] = adminCatalogID
		required = slices.Collect(maps.Keys(fields))
	}
	return adminObject(required, fields)
}

func vendorBody(replace bool) func(url.Values, []byte) error {
	status := adminCatalogStatus
	// The dashboard enables newly created vendors.
	if !replace {
		status = adminInt(1, 1)
	}
	return adminBody(catalogObject(map[string]adminRule{
		"name": adminText(128, true), "description": adminText(2048, false), "icon": catalogIcon, "status": status,
	}, []string{"name"}, replace))
}

func modelBody(replace bool) func(url.Values, []byte) error {
	full := adminBody(catalogObject(map[string]adminRule{
		"model_name": adminText(128, true), "description": adminText(2048, false), "icon": catalogIcon,
		"tags": adminText(255, false), "vendor_id": adminInt(0, 2147483647), "endpoints": catalogEndpoints,
		"status": adminCatalogStatus, "sync_official": adminCatalogStatus, "name_rule": adminInt(0, 3),
	}, []string{"model_name", "status", "sync_official"}, replace))
	statusOnly := adminObject([]string{"id", "status"}, map[string]adminRule{"id": adminCatalogID, "status": adminCatalogStatus})
	return func(q url.Values, b []byte) error {
		if replace && len(q) == 1 && len(q["status_only"]) == 1 && q.Get("status_only") == "true" && statusOnly(b) {
			return nil
		}
		return full(q, b)
	}
}

func catalogModel(raw json.RawMessage) (any, error) {
	var object map[string]json.RawMessage
	if common.Unmarshal(raw, &object) != nil {
		return nil, errAdminFields
	}
	endpoints, present := object["endpoints"]
	if present && !catalogEndpoints(endpoints) {
		row, err := adminRecord(modelFields...)(raw)
		if err != nil {
			return nil, err
		}
		// The editable view cannot represent this custom mapping. Without
		// a revision, it cannot be replaced by an empty or guessed value.
		row.(map[string]json.RawMessage)["custom_endpoints"] = json.RawMessage("true")
		return row, nil
	}
	row, err := adminRecordWithRevision[model.Model](modelFields...)(raw)
	if err == nil && present {
		row.(map[string]json.RawMessage)["endpoints"] = endpoints
	}
	return row, err
}

func prefillBody(replace bool) func(url.Values, []byte) error {
	shape := catalogObject(map[string]adminRule{
		"name": adminText(64, true), "description": adminText(255, false), "type": adminEnum("model", "tag", "endpoint"), "items": adminStrings(100, 128),
	}, []string{"name", "type", "items"}, replace)
	return adminBody(func(raw json.RawMessage) bool {
		var group struct {
			Type  string
			Items []string
		}
		if !shape(raw) || common.Unmarshal(raw, &group) != nil {
			return false
		}
		if group.Type == "endpoint" {
			for _, name := range group.Items {
				if !slices.Contains(adminEndpointTypes, name) {
					return false
				}
			}
		}
		return true
	})
}

// This projection also supports historical endpoint groups with arbitrary
// nested configuration. Those records expose metadata only.
func prefillList(raw json.RawMessage) (any, error) {
	var groups []json.RawMessage
	if common.Unmarshal(raw, &groups) != nil || len(groups) > controller.MCPAdminMaxListRows {
		return nil, errAdminFields
	}
	result := make([]any, 0, len(groups))
	for _, data := range groups {
		row, err := adminRecord(prefillFields...)(data)
		if err != nil {
			return nil, err
		}
		var extra struct {
			Type  string
			Items json.RawMessage
		}
		if err := common.Unmarshal(data, &extra); err != nil {
			return nil, errAdminFields
		}
		fields := row.(map[string]json.RawMessage)
		if (extra.Type == "model" || extra.Type == "tag") && adminStrings(100, 128)(extra.Items) {
			fields["items"] = extra.Items
		}
		if extra.Type == "endpoint" {
			encoded, err := common.Marshal(string(extra.Items))
			if err == nil && len(extra.Items) > 0 && catalogEndpoints(encoded) {
				fields["items"] = extra.Items
			}
		}
		if _, visible := fields["items"]; visible {
			projected, err := adminRecordWithRevision[model.PrefillGroup](prefillFields...)(data)
			if err != nil {
				return nil, err
			}
			fields["revision"] = projected.(map[string]json.RawMessage)["revision"]
		}
		result = append(result, fields)
	}
	return result, nil
}

func catalogStringList(raw json.RawMessage) (any, error) {
	var values []string
	if common.GetJsonType(raw) == "null" {
		return []string{}, nil
	}
	if !adminStrings(500, 255)(raw) || common.Unmarshal(raw, &values) != nil {
		return nil, errAdminFields
	}
	return values, nil
}

func currentSystemTask(raw json.RawMessage) (any, error) {
	if common.GetJsonType(raw) == "null" {
		return nil, nil
	}
	return adminRecord(systemTaskFields...)(raw)
}

var mcpAdminCatalog = slices.Concat([]mcpAdminRoute{
	{
		Name:        "vendor_list",
		Description: "List vendor metadata. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/vendors/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetAllVendors,
		Validate:    pagedRead(nil),
		Project:     adminPage(vendorFields...),
	},
	{
		Name:        "vendor_search",
		Description: "Search vendors by name or description. Optional query keyword (up to 128 characters), p (1-1000), page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/vendors/search",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.SearchVendors,
		Validate:    pagedRead(catalogQuery{"keyword": queryKeyword}),
		Project:     adminPage(vendorFields...),
	},
	{
		Name:        "vendor_get",
		Description: "Read a vendor by path id and obtain the revision required for changes.",
		Method:      http.MethodGet,
		Path:        "/api/vendors/:id",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetVendorMeta,
		Project:     adminRecordWithRevision[model.Vendor](vendorFields...),
	},
	{
		Name:        "vendor_create",
		Description: "Create a vendor. Body requires name (up to 128 characters). Optional description (2048), icon (128, identifier), status (1).",
		Method:      http.MethodPost,
		Path:        "/api/vendors/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.CreateVendorMeta,
		Validate:    vendorBody(false),
		Project:     adminRecord("id", "name", "status"),
	},
	{
		Name:             "vendor_replace",
		RequiresRevision: true,
		Description:      "Replace a vendor. Body requires id, name (1-128 characters), description (up to 2048), icon (identifier, up to 128), status (0 or 1).",
		Method:           http.MethodPut,
		Path:             "/api/vendors/",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.UpdateVendorMeta,
		Validate:         vendorBody(true),
	},
	{
		Name:             "vendor_delete",
		RequiresRevision: true,
		Description:      "Soft-delete one vendor by path id.",
		Method:           http.MethodDelete,
		Path:             "/api/vendors/:id",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.DeleteVendorMeta,
	},
	{
		Name:        "model_catalog_list",
		Description: "List model metadata. Optional status (enabled/disabled) and sync_official (yes/no). Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/models/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetAllModelsMeta,
		Validate:    pagedRead(catalogQuery{"status": queryChoice("enabled", "disabled", "0", "1"), "sync_official": queryChoice("yes", "no", "0", "1")}),
		Project:     adminPage(modelFields...),
	},
	{
		Name:        "model_catalog_search",
		Description: "Search model metadata. Optional vendor (name or id), status (enabled/disabled), sync_official (yes/no). Optional query keyword (up to 128 characters), p (1-1000), page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/models/search",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.SearchModelsMeta,
		Validate:    pagedRead(catalogQuery{"keyword": queryKeyword, "vendor": queryKeyword, "status": queryChoice("enabled", "disabled", "0", "1"), "sync_official": queryChoice("yes", "no", "0", "1")}),
		Project:     adminPage(modelFields...),
	},
	{
		Name:        "model_catalog_get",
		Description: "Read model metadata by path id, including built-in endpoints or a custom_endpoints flag for dashboard-only mappings.",
		Method:      http.MethodGet,
		Path:        "/api/models/:id",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetModelMeta,
		Project:     catalogModel,
	},
	{
		Name:        "model_catalog_missing",
		Description: "List up to 500 model names referenced by channels but missing from the model catalog. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/models/missing",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetMissingModels,
		Validate:    pagedRead(nil),
		Project:     catalogStringList,
	},
	{
		Name:             "model_catalog_create",
		Description:      "Create model metadata. Body requires model_name (1-128), integer status and sync_official (0/1). Optional description (2048), icon (128, identifier), tags (255), vendor_id (0 or positive), name_rule (0-3), endpoints (empty string or JSON-encoded list of built-in endpoint names).",
		Method:           http.MethodPost,
		Path:             "/api/models/",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.CreateModelMeta,
		RefreshesPricing: true,
		Validate:         modelBody(false),
		Project:          adminRecord("id", "model_name"),
	},
	{
		Name:             "model_catalog_update",
		RequiresRevision: true,
		Description:      "To change only status, set query status_only=true and body {id,status}. For full replacement omit query and provide id, model_name, description, icon, tags, vendor_id, status, sync_official, name_rule and endpoints. Endpoints explicitly replace existing mappings with built-in names or an empty string.",
		Method:           http.MethodPut,
		Path:             "/api/models/",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.UpdateModelMeta,
		RefreshesPricing: true,
		Validate:         modelBody(true),
	},
	{
		Name:             "model_catalog_delete",
		RequiresRevision: true,
		Description:      "Soft-delete model metadata by path id.",
		Method:           http.MethodDelete,
		Path:             "/api/models/:id",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.DeleteModelMeta,
		RefreshesPricing: true,
	},
	{
		Name:        "routing_group_list",
		Description: "List up to 500 configured routing group names.",
		Method:      http.MethodGet,
		Path:        "/api/group/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetGroups,
		Project:     catalogStringList,
	},
	{
		Name:        "prefill_group_list",
		Description: "List reusable prefill groups. Optional query type is model, tag or endpoint. Custom endpoint mappings return metadata only. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/prefill_group/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetPrefillGroups,
		Validate:    pagedRead(catalogQuery{"type": queryChoice("model", "tag", "endpoint")}),
		Project:     prefillList,
	},
	{
		Name:        "prefill_group_create",
		Description: "Create a prefill group. Body requires name (1-64), type (model/tag/endpoint) and items (up to 100 names of 1-128 characters). Endpoint groups accept built-in endpoint names. Optional description (255).",
		Method:      http.MethodPost,
		Path:        "/api/prefill_group/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.CreatePrefillGroup,
		Validate:    prefillBody(false),
		Project:     adminRecord("id", "name", "type"),
	},
	{
		Name:             "prefill_group_replace",
		RequiresRevision: true,
		Description:      "Replace a prefill group. Body requires id, name, type, description and items. Uses the same bounds as create. Only groups with fully readable items can be replaced.",
		Method:           http.MethodPut,
		Path:             "/api/prefill_group/",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.UpdatePrefillGroup,
		Validate:         prefillBody(true),
	},
	{
		Name:             "prefill_group_delete",
		RequiresRevision: true,
		Description:      "Soft-delete a prefill group by path id.",
		Method:           http.MethodDelete,
		Path:             "/api/prefill_group/:id",
		MinRole:          common.RoleAdminUser,
		Handler:          controller.DeletePrefillGroup,
	},
	{
		Name:        "tenant_site_list",
		Description: "List sub-site owners, status, wallet balances and configured rates. Rates are basis points and balances are thousandths of CNY. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/site/",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetAllSites,
		Validate:    pagedRead(nil),
		Project:     adminPage(siteFields...),
	},
	{
		Name:        "tenant_site_search",
		Description: "Search sub-sites. Optional query keyword (up to 128 characters), p (1-1000), page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/site/search",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.SearchSites,
		Validate:    pagedRead(catalogQuery{"keyword": queryKeyword}),
		Project:     adminPage(siteFields...),
	},
	{
		Name:        "tenant_site_get",
		Description: "Read a sub-site's operating and wallet status by path id.",
		Method:      http.MethodGet,
		Path:        "/api/site/:id",
		MinRole:     common.RoleAdminUser,
		Handler:     controller.GetSite,
		Project:     adminRecord(siteFields...),
	},
	{
		Name:        "system_task_list",
		Description: "List background job types, execution status and timestamps. Optional query limit (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/system-task/list",
		MinRole:     common.RoleRootUser,
		Handler:     controller.ListSystemTasks,
		Validate:    adminRead(catalogQuery{"limit": queryRange(1, 100)}),
		Project:     adminRecords(systemTaskFields...),
	},
	{
		Name:        "system_task_current",
		Description: "Read the active job for a required query type (log_cleanup, channel_test, model_update, midjourney_poll, async_task_poll or epay_topup_reconcile).",
		Method:      http.MethodGet,
		Path:        "/api/system-task/current",
		MinRole:     common.RoleRootUser,
		Handler:     controller.GetCurrentSystemTask,
		Validate:    adminRead(catalogQuery{"type": queryChoice(model.SystemTaskTypeLogCleanup, model.SystemTaskTypeChannelTest, model.SystemTaskTypeModelUpdate, model.SystemTaskTypeMidjourneyPoll, model.SystemTaskTypeAsyncTaskPoll, model.SystemTaskTypeEpayTopupReconcile)}, "type"),
		Project:     currentSystemTask,
	},
	{
		Name:        "system_instance_list",
		Description: "List node names, health and heartbeat timestamps. Optional query p (1-1000) and page_size (1-100).",
		Method:      http.MethodGet,
		Path:        "/api/system-info/instances",
		MinRole:     common.RoleRootUser,
		Handler:     controller.ListSystemInstances,
		Validate:    pagedRead(nil),
		Project:     adminRecords("node_name", "status", "started_at", "last_seen_at", "stale_after_seconds"),
	},
}, mcpSubscriptionCatalog)
