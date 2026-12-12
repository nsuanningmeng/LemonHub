package model

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const groupSpecialUsableOption = "group_ratio_setting.group_special_usable_group"

// Both the global Auto chain and token snapshots carry routing priority.
func renameAutoGroups(groups []string, oldName, newName string) (bool, error) {
	if slices.Contains(groups, newName) {
		return false, ErrGroupNameConflict
	}
	changed := false
	for i, name := range groups {
		if name == oldName {
			groups[i] = newName
			changed = true
		}
	}
	return changed, nil
}

// The pricing editor displays rows in stored key order. Walk a validated
// flat object and replace only matching key tokens, including escaped keys.
func renameFlatGroupOption(raw, oldName, newName string) (string, error) {
	quoted, err := common.Marshal(newName)
	if err != nil {
		return "", err
	}
	var result strings.Builder
	start := 0
	gjson.Parse(raw).ForEach(func(key, _ gjson.Result) bool {
		switch key.Str {
		case newName:
			err = ErrGroupNameConflict
			return false
		case oldName:
			result.WriteString(raw[start:key.Index])
			result.Write(quoted)
			start = key.Index + len(key.Raw)
		}
		return true
	})
	if err != nil || start == 0 {
		return raw, err
	}
	result.WriteString(raw[start:])
	return result.String(), nil
}

// A stale destination rule could otherwise grant access or change a price,
// even in a map that has no entry for the source.
func renameGroupMapKey[V any](entries map[string]V, oldName, newName string) (bool, error) {
	if _, exists := entries[newName]; exists {
		return false, ErrGroupNameConflict
	}
	value, exists := entries[oldName]
	if exists {
		entries[newName] = value
		delete(entries, oldName)
	}
	return exists, nil
}

// The outer key is the user's group and the inner key is a routing group.
// Only special access rules support the +: and -: operators.
func renameGroupRules(rules map[string]map[string]json.RawMessage, oldName, newName string, special bool) (bool, error) {
	changed, err := renameGroupMapKey(rules, oldName, newName)
	if err != nil {
		return false, err
	}
	prefixes := []string{""}
	if special {
		prefixes = []string{"", "+:", "-:"}
	}
	for _, entries := range rules {
		for _, prefix := range prefixes {
			renamed, err := renameGroupMapKey(entries, prefix+oldName, prefix+newName)
			if err != nil {
				return false, err
			}
			changed = changed || renamed
		}
	}
	return changed, nil
}

// Return only changed options. Keep prices, limits and descriptions as raw
// values so that only group references are rewritten.
func renamedGroupOptions(values map[string]string, oldName, newName string) (map[string]string, error) {
	if _, ok := values["GroupRatio"]; !ok {
		return nil, ErrGroupNotFound
	}
	updates := make(map[string]string)
	for key, raw := range values {
		if err := validateOptionValue(key, raw); err != nil {
			return nil, fmt.Errorf("invalid group option %s: %w", key, err)
		}
		var next any
		var changed bool
		var err error
		switch key {
		case "GroupRatio", "TopupGroupRatio", "UserUsableGroups", "ModelRequestRateLimitGroup":
			updated, err := renameFlatGroupOption(raw, oldName, newName)
			if err != nil {
				return nil, err
			}
			if updated != raw {
				updates[key] = updated
			} else if key == "GroupRatio" {
				return nil, ErrGroupNotFound
			}
			continue
		case "GroupGroupRatio", groupSpecialUsableOption:
			var rules map[string]map[string]json.RawMessage
			if err := common.UnmarshalJsonStr(raw, &rules); err != nil {
				return nil, err
			}
			changed, err = renameGroupRules(rules, oldName, newName, key == groupSpecialUsableOption)
			next = rules
		case "AutoGroups":
			var groups []string
			if err := common.UnmarshalJsonStr(raw, &groups); err != nil {
				return nil, err
			}
			changed, err = renameAutoGroups(groups, oldName, newName)
			next = groups
		default:
			continue
		}
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		encoded, err := common.Marshal(next)
		if err != nil {
			return nil, err
		}
		updates[key] = string(encoded)
	}
	return updates, nil
}
