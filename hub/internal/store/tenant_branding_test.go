package store

import "testing"

func TestValidTenantLogoURL(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", true}, // empty means "no logo", always valid
		{"https://cdn.example.com/logo.webp", true},
		{"https://cdn.example.com/logo.png", true},
		{"https://cdn.example.com/logo.jpg", true},
		{"https://cdn.example.com/logo.svg", true},
		{"https://cdn.example.com/logo.avif", true},
		{"https://cdn.example.com/a?b=c&d=e", true},
		{"http://cdn.example.com/logo.png", false},
		{"//cdn.example.com/logo.png", false},
		{"/assets/logo.svg", false},
		{"javascript:alert(1)", false},
		{"data:text/html;base64,PHNjcmlwdD4=", false},
		{"ftp://cdn.example.com/logo.png", false},
		{"https://user:pass@cdn.example.com/logo.png", false},
		{"https://cdn.example.com/bad\turl", false},
		{"https://cdn.example.com/" + string(make([]byte, 4096)), false},
	}
	for _, tc := range cases {
		if got := ValidTenantLogoURL(tc.value); got != tc.want {
			t.Fatalf("ValidTenantLogoURL(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestTenantLogoURLReadsAndValidates(t *testing.T) {
	tenant := &Tenant{SettingsJSON: `{"logo_url":"https://cdn.example.com/logo.webp"}`}
	if got := tenant.LogoURL(); got != "https://cdn.example.com/logo.webp" {
		t.Fatalf("LogoURL = %q", got)
	}
	cleared := &Tenant{SettingsJSON: `{}`}
	if got := cleared.LogoURL(); got != "" {
		t.Fatalf("LogoURL without setting = %q, want empty", got)
	}
	insecure := &Tenant{SettingsJSON: `{"logo_url":"http://cdn.example.com/logo.png"}`}
	if got := insecure.LogoURL(); got != "" {
		t.Fatalf("insecure LogoURL = %q, want empty", got)
	}
	var nilTenant *Tenant
	if got := nilTenant.LogoURL(); got != "" {
		t.Fatalf("nil tenant LogoURL = %q, want empty", got)
	}
}
