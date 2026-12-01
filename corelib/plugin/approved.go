package plugin

import (
	"encoding/json"
	"errors"
	"strings"
)

// ErrAdvancedPermissionNotApproved is the desktop refusal for a missing,
// non-array, or non-subset approval set. The text is the whole error.
var ErrAdvancedPermissionNotApproved = errors.New("advanced_permission_not_approved")

// ParseApprovedPermissions accepts only a JSON array.
// "[]" is an installable set with no advanced grants.
// An empty string, null, or an object (including permissions_json "{}") is refused.
func ParseApprovedPermissions(raw string) ([]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "[") {
		return nil, ErrAdvancedPermissionNotApproved
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return nil, ErrAdvancedPermissionNotApproved
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// IntersectDeclared returns the declared advanced names that the frozen set allows.
// A declared advanced name outside that set is an error and must not be granted.
// Empty and non-advanced names are skipped.
func IntersectDeclared(declared, approved []string) ([]string, error) {
	ok := map[string]bool{}
	for _, name := range approved {
		name = strings.TrimSpace(name)
		if advancedPermissionNames[name] {
			ok[name] = true
		}
	}
	out := []string{}
	seen := map[string]bool{}
	for _, name := range declared {
		name = strings.TrimSpace(name)
		if name == "" || !advancedPermissionNames[name] || seen[name] {
			continue
		}
		if !ok[name] {
			return nil, ErrAdvancedPermissionNotApproved
		}
		seen[name] = true
		out = append(out, name)
	}
	return out, nil
}
