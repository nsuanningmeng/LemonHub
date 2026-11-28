package router

import (
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
)

type adminRule func(json.RawMessage) bool

var errAdminFields = errors.New("fields do not match the operation schema")

func adminText(maxRunes int, nonempty bool) adminRule {
	return func(raw json.RawMessage) bool {
		var value string
		if common.GetJsonType(raw) != "string" || common.Unmarshal(raw, &value) != nil || utf8.RuneCountInString(value) > maxRunes || (nonempty && strings.TrimSpace(value) == "") {
			return false
		}
		return strings.IndexFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }) < 0
	}
}

func adminInt(min, max int64) adminRule {
	return func(raw json.RawMessage) bool {
		var value int64
		return common.GetJsonType(raw) == "number" && common.Unmarshal(raw, &value) == nil && value >= min && value <= max
	}
}

func adminNumber(min, max float64) adminRule {
	return func(raw json.RawMessage) bool {
		var value float64
		return common.GetJsonType(raw) == "number" && common.Unmarshal(raw, &value) == nil && value >= min && value <= max
	}
}

func adminEnum(values ...string) adminRule {
	return func(raw json.RawMessage) bool {
		var value string
		return common.GetJsonType(raw) == "string" && common.Unmarshal(raw, &value) == nil && slices.Contains(values, value)
	}
}

func adminBool(raw json.RawMessage) bool {
	return string(raw) == "true" || string(raw) == "false"
}

func adminStrings(maxItems, maxRunes int) adminRule {
	return func(raw json.RawMessage) bool {
		var values []json.RawMessage
		if common.Unmarshal(raw, &values) != nil || values == nil || len(values) > maxItems {
			return false
		}
		validate := adminText(maxRunes, true)
		for _, value := range values {
			if !validate(value) {
				return false
			}
		}
		return true
	}
}

func adminObject(required []string, fields map[string]adminRule) adminRule {
	return func(raw json.RawMessage) bool {
		var object map[string]json.RawMessage
		if common.Unmarshal(raw, &object) != nil || object == nil {
			return false
		}
		for _, name := range required {
			if _, ok := object[name]; !ok {
				return false
			}
		}
		for name, value := range object {
			rule := fields[name]
			if rule == nil || !rule(value) {
				return false
			}
		}
		return true
	}
}

func adminBody(rule adminRule) func(url.Values, []byte) error {
	return func(query url.Values, body []byte) error {
		if len(query) != 0 || !rule(body) {
			return errAdminFields
		}
		return nil
	}
}

func adminRecord(fields ...string) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var object map[string]json.RawMessage
		if common.Unmarshal(raw, &object) != nil || object == nil {
			return nil, errAdminFields
		}
		safe := make(map[string]json.RawMessage, len(fields))
		for _, field := range fields {
			value, ok := object[field]
			if !ok {
				continue
			}
			switch common.GetJsonType(value) {
			case "string", "number", "boolean", "null":
				safe[field] = value
			default:
				// A backend DTO change must not expose nested fields.
				return nil, errAdminFields
			}
		}
		return safe, nil
	}
}

func adminRecords(fields ...string) func(json.RawMessage) (any, error) {
	return adminRecordList("", fields...)
}

// Hash the entire typed record, including fields not returned to the agent.
// A change to a hidden field still invalidates an earlier read.
func adminRecordWithRevision[T any](fields ...string) func(json.RawMessage) (any, error) {
	project := adminRecord(fields...)
	return func(raw json.RawMessage) (any, error) {
		row, err := project(raw)
		if err != nil {
			return nil, err
		}
		var record T
		if err := common.Unmarshal(raw, &record); err != nil {
			return nil, err
		}
		revision, err := model.MCPRecordRevision(&record)
		if err != nil {
			return nil, err
		}
		value, err := common.Marshal(revision)
		if err != nil {
			return nil, err
		}
		row.(map[string]json.RawMessage)["revision"] = value
		return row, nil
	}
}

func adminRecordList(wrapper string, fields ...string) func(json.RawMessage) (any, error) {
	return adminProjectedList(wrapper, adminRecord(fields...))
}

func adminProjectedList(wrapper string, project func(json.RawMessage) (any, error)) func(json.RawMessage) (any, error) {
	return func(raw json.RawMessage) (any, error) {
		var items []json.RawMessage
		if common.Unmarshal(raw, &items) != nil || len(items) > controller.MCPAdminMaxListRows {
			return nil, errAdminFields
		}
		safe := make([]any, 0, len(items))
		for _, item := range items {
			if wrapper != "" {
				var object map[string]json.RawMessage
				if common.Unmarshal(item, &object) != nil {
					return nil, errAdminFields
				}
				item = object[wrapper]
			}
			row, err := project(item)
			if err != nil {
				return nil, err
			}
			safe = append(safe, row)
		}
		return safe, nil
	}
}

func adminPage(fields ...string) func(json.RawMessage) (any, error) {
	rows := adminRecords(fields...)
	return func(raw json.RawMessage) (any, error) {
		var page struct {
			Page  int             `json:"page"`
			Size  int             `json:"page_size"`
			Total int64           `json:"total"`
			Items json.RawMessage `json:"items"`
		}
		if common.Unmarshal(raw, &page) != nil || page.Page <= 0 || page.Size <= 0 || page.Size > 100 || page.Total < 0 {
			return nil, errAdminFields
		}
		items, err := rows(page.Items)
		if err != nil {
			return nil, err
		}
		return common.PageInfo{Page: page.Page, PageSize: page.Size, Total: int(page.Total), Items: items}, nil
	}
}
