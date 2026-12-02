package botmgmt

import "testing"

func TestHelpUserEmail(t *testing.T) {
	if got := HelpUserEmail("tenant_default"); got != "maclaw-help+tenant-default@help.invalid" {
		t.Fatalf("tenant_default email = %q", got)
	}
	if got := HelpUserEmail("tenant-a"); got != "maclaw-help+tenant-a@help.invalid" {
		t.Fatalf("tenant-a email = %q", got)
	}
	if got := HelpUserEmail(""); got != "maclaw-help+tenant@help.invalid" {
		t.Fatalf("empty tenant email = %q", got)
	}
	if got := SanitizeHelpLocalPart("a_b"); got != "a-b" {
		t.Fatalf("underscore sanitize = %q", got)
	}
	if got := SanitizeHelpLocalPart("a--b"); got != "a--b" {
		t.Fatalf("consecutive hyphens were collapsed: %q", got)
	}
	if HelpUserEmail("tenant-a") == HelpUserEmail("tenant-b") {
		t.Fatal("two hub tenants produced one help email")
	}
}
