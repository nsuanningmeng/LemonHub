package model

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
)

const groupSpecialUsableOption = "group_ratio_setting.group_special_usable_group"

// A usable group or an explicit grant can expose a route even when it has
// no base price. Check all these names under the database's collation.
func groupRenameRoutingNames(values map[string]string, oldName, newName string) ([]string, error) {
	names := map[string]bool{"default": true, "auto": true}
	for _, key := range []string{"GroupRatio", "UserUsableGroups"} {
		var entries map[string]json.RawMessage
		if err := common.UnmarshalJsonStr(values[key], &entries); err != nil {
			return nil, err
		}
		for name := range entries {
			names[strings.TrimSpace(name)] = true
		}
	}
	var rules map[string]map[string]string
	if err := common.UnmarshalJsonStr(values[groupSpecialUsableOption], &rules); err != nil {
		return nil, err
	}
	for _, grants := range rules {
		for target := range grants {
			target = strings.TrimSpace(target)
			if !strings.HasPrefix(target, "-:") {
				names[strings.TrimSpace(strings.TrimPrefix(target, "+:"))] = true
			}
		}
	}
	delete(names, "")
	delete(names, oldName)
	delete(names, newName)
	return slices.Sorted(maps.Keys(names)), nil
}

// Legacy JSON keys can have padding which the editor trims on its next
// save. Moving such a key can turn a stale grant or price into a live one.
func groupRenameConflict(raw, oldName, newName string, special bool) bool {
	name := strings.TrimSpace(raw)
	prefix := ""
	if special && (strings.HasPrefix(name, "+:") || strings.HasPrefix(name, "-:")) {
		prefix, name = name[:2], strings.TrimSpace(name[2:])
	}
	return name == newName || (name == oldName && raw != prefix+oldName)
}

// Both the global Auto chain and token snapshots carry routing priority.
func renameAutoGroups(groups []string, oldName, newName string) (bool, error) {
	changed := false
	for i, name := range groups {
		if groupRenameConflict(name, oldName, newName, false) {
			return false, ErrGroupNameConflict
		}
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
		if groupRenameConflict(key.Str, oldName, newName, false) {
			err = ErrGroupNameConflict
			return false
		}
		if key.Str == oldName {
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
func renameGroupMapKeys[V any](entries map[string]V, oldName, newName string, special bool) (bool, error) {
	for key := range entries {
		if groupRenameConflict(key, oldName, newName, special) {
			return false, ErrGroupNameConflict
		}
	}
	prefixes := []string{""}
	if special {
		prefixes = []string{"", "+:", "-:"}
	}
	changed := false
	for _, prefix := range prefixes {
		if value, exists := entries[prefix+oldName]; exists {
			entries[prefix+newName] = value
			delete(entries, prefix+oldName)
			changed = true
		}
	}
	return changed, nil
}

// The outer key is the user's group and the inner key is a routing group.
// Only special access rules support the +: and -: operators.
func renameGroupRules(rules map[string]map[string]json.RawMessage, oldName, newName string, special bool) (bool, error) {
	changed, err := renameGroupMapKeys(rules, oldName, newName, false)
	if err != nil {
		return false, err
	}
	for _, entries := range rules {
		renamed, err := renameGroupMapKeys(entries, oldName, newName, special)
		if err != nil {
			return false, err
		}
		changed = changed || renamed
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
