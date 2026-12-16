package llmservice

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The hub admin console (hub/web/admin/builtin-group-names.js) localizes the
// built-in service group names/descriptions at render time by GROUP ID, but
// only while the stored value still equals one of the seed spellings listed
// in that file. If a Go seed spelling changes without updating the JS table,
// seed detection silently stops matching and every admin language starts
// showing the new raw seed string. This guard keeps the two in sync: the JS
// file must contain every seed literal (its CJK is \uXXXX-escaped, decoded
// here before matching).
func TestBuiltinServiceGroupSeedSpellingsMatchFrontendTable(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "web", "admin", "builtin-group-names.js"))
	if err != nil {
		t.Fatalf("read builtin-group-names.js: %v", err)
	}
	decoded := decodeJSUnicodeEscapes(string(data))

	required := map[string]string{
		// Group IDs the JS table is keyed by.
		MaClawOfficialServiceGroupID: "official group id missing from the frontend table",
		SystemFreeServiceGroupID:     "system-free id missing from the frontend table",
		DefaultModelServiceGroupID:   "default group id missing from the frontend table",
		// Seed spellings the render-time match relies on.
		MaClawOfficialServiceGroupName: "official group seed name",
		MaClawOfficialServiceGroupDesc: "official group seed description",
		SystemFreeServiceGroupName:     "system-free seed name",
		SystemFreeServiceGroupDesc:     "system-free seed description",
		DefaultModelServiceGroupName:   "default group seed name",
		DefaultModelServiceGroupDesc:   "default group seed description",
	}
	for literal, what := range required {
		if !strings.Contains(decoded, literal) {
			t.Errorf("builtin-group-names.js is missing the %s %q; update its seed table when the Go seed changes", what, literal)
		}
	}
}

var jsUnicodeEscape = regexp.MustCompile(`\\u([0-9a-fA-F]{4})`)

// decodeJSUnicodeEscapes turns \uXXXX escapes into their runes so Go literals
// can be matched against the ASCII-only JS source.
func decodeJSUnicodeEscapes(s string) string {
	return jsUnicodeEscape.ReplaceAllStringFunc(s, func(match string) string {
		value, err := strconv.ParseUint(match[2:], 16, 32)
		if err != nil {
			return match
		}
		return string(rune(value))
	})
}
