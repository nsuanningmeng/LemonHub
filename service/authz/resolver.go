package authz

import (
	"context"

	"github.com/QuantumNous/new-api/model"
	"github.com/casbin/casbin/v2"
	"gorm.io/gorm"
)

// Can reports whether the subject may perform the permission. A superuser role
// short-circuits to allow. Otherwise a per-user override wins, then the union of
// the subject's role baselines applies.
func Can(userID int, systemRole int, permission Permission) bool {
	subjects, allowed := permissionSubjects(userID, systemRole, permission)
	if len(subjects) == 0 {
		return allowed
	}
	e := currentEnforcer()
	if e == nil {
		return false
	}
	return allowsSubjectEffects(subjects, func(subject string) string {
		effect, _ := explicitSubjectEffect(e, subject, permission)
		return effect
	})
}

// CanCurrent evaluates the same rule precedence as Can against committed
// policy rows on the primary database, without waiting for a node's next sync.
func CanCurrent(ctx context.Context, db *gorm.DB, userID, systemRole int, permission Permission) bool {
	if db == nil || userID <= 0 || ctx.Err() != nil {
		return false
	}
	subjects, allowed := permissionSubjects(userID, systemRole, permission)
	if len(subjects) == 0 {
		return allowed
	}
	// A canonical subject can have at most three distinct effects: the legacy
	// empty effect, allow and deny. Never partially evaluate an oversized set.
	maxRules := 3 * len(subjects)
	var rules []model.CasbinRule
	err := db.WithContext(ctx).Where("ptype = ? AND v0 IN ? AND v1 = ? AND v2 = ?", "p", subjects, permission.Resource, permission.Action).
		Limit(maxRules + 1).Find(&rules).Error
	if err != nil || len(rules) > maxRules {
		return false
	}
	effects := make(map[string]string, len(subjects))
	for _, rule := range rules {
		// MySQL collations can match differently cased strings. Apply the
		// same exact resource/action matching as Casbin in memory.
		if rule.Ptype != "p" || rule.V1 != permission.Resource || rule.V2 != permission.Action {
			continue
		}
		if rule.V4 != "" || rule.V5 != "" || (rule.V3 != "" && rule.V3 != EffectAllow && rule.V3 != EffectDeny) {
			return false
		}
		effects[rule.V0] = combinePolicyEffect(effects[rule.V0], rule.V3)
	}
	return allowsSubjectEffects(subjects, func(subject string) string { return effects[subject] })
}

// If policy rows are required, return the user subject followed by its role
// subjects. Otherwise the role or the permission catalog determines the result.
func permissionSubjects(userID, systemRole int, permission Permission) ([]string, bool) {
	roles := resolveSubjectRoles(userID, systemRole)
	if len(roles) == 0 {
		return nil, false
	}
	for _, role := range roles {
		if isSuperuserRole(role) {
			return nil, true
		}
	}
	if !isKnownPermission(permission) {
		return nil, false
	}
	subjects := []string{UserSubject(userID)}
	for _, role := range roles {
		subjects = append(subjects, RoleSubject(role))
	}
	return subjects, false
}

func allowsSubjectEffects(subjects []string, effect func(string) string) bool {
	if userEffect := effect(subjects[0]); userEffect != "" {
		return userEffect == EffectAllow
	}
	for _, subject := range subjects[1:] {
		if effect(subject) == EffectAllow {
			return true
		}
	}
	return false
}

// Capabilities returns the full resource/action matrix the subject is allowed.
func Capabilities(userID int, systemRole int) PermissionsMap {
	result := make(PermissionsMap, len(registry))
	for _, resource := range registry {
		actions := make(map[string]bool, len(resource.Actions))
		for _, action := range resource.Actions {
			actions[action.Action] = Can(userID, systemRole, Permission{
				Resource: resource.Resource,
				Action:   action.Action,
			})
		}
		result[resource.Resource] = actions
	}
	return result
}

func roleBaselineAllows(e *casbin.SyncedEnforcer, roleKey string, permission Permission) bool {
	effect, ok := explicitSubjectEffect(e, RoleSubject(roleKey), permission)
	return ok && effect == EffectAllow
}

func explicitSubjectEffect(e *casbin.SyncedEnforcer, subject string, permission Permission) (string, bool) {
	policies, err := e.GetFilteredPolicy(0, subject, permission.Resource, permission.Action)
	if err != nil {
		return "", false
	}
	var effect string
	for _, policy := range policies {
		effect = combinePolicyEffect(effect, policyEffect(policy))
	}
	return effect, effect != ""
}

func combinePolicyEffect(current, next string) string {
	if current == EffectDeny || next == EffectDeny {
		return EffectDeny
	}
	if next == "" || next == EffectAllow {
		return EffectAllow
	}
	return current
}

func policyEffect(policy []string) string {
	if len(policy) < 4 || policy[3] == "" {
		return EffectAllow
	}
	return policy[3]
}
