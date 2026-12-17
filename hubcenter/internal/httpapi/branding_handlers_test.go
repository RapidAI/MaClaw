package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/hubcenter/internal/store"
)

func seedBrandingHub(t *testing.T, svc *hubCenterHTTPTestServices, id, name, status string, capabilitiesJSON string) {
	t.Helper()
	now := time.Now().UTC()
	if err := svc.store.Hubs.Create(context.Background(), &store.HubInstance{
		ID:                     id,
		InstallationID:         "install-" + id,
		OwnerEmail:             "owner@example.com",
		Name:                   name,
		BaseURL:                "https://" + id + ".example.com",
		Host:                   id + ".example.com",
		Port:                   443,
		Visibility:             "shared",
		EnrollmentMode:         "open",
		Status:                 status,
		CapabilitiesJSON:       capabilitiesJSON,
		RegistrationPolicyJSON: "{}",
		HubSecretHash:          "hash",
		LastSeenAt:             &now,
		CreatedAt:              now,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("create hub %s: %v", id, err)
	}
}

func TestPublicBrandingServesReportedTenantLogo(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	seedBrandingHub(t, svc, "hub_branded", "Branded Hub", "online", `{"tenant_names":{"tenant_default":"CallPro"},"tenant_logos":{"tenant_default":"https://cdn.example.com/logo.webp"}}`)

	resp := doJSONRequest(t, svc.handler, http.MethodGet, "/api/v1/branding", nil, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("branding status=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Branding hubsBrandingPayload `json:"branding"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode branding: %v body=%s", err, resp.Body.String())
	}
	if payload.Branding.LogoURL != "https://cdn.example.com/logo.webp" {
		t.Fatalf("logo_url = %q", payload.Branding.LogoURL)
	}
	if payload.Branding.TenantName != "CallPro" || payload.Branding.TenantID != "tenant_default" {
		t.Fatalf("tenant = %q/%q", payload.Branding.TenantID, payload.Branding.TenantName)
	}
	if payload.Branding.HubID != "hub_branded" {
		t.Fatalf("hub_id = %q", payload.Branding.HubID)
	}
}

func TestPublicBrandingPrefersOfficialPublicFallbackHub(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	token := issueAdminToken(t, svc)
	seedBrandingHub(t, svc, "hub_a", "Hub A", "online", `{"tenant_logos":{"tenant_default":"https://cdn.example.com/a.png"}}`)
	seedBrandingHub(t, svc, "hub_official", "Official Hub", "online", `{"tenant_logos":{"tenant_default":"https://cdn.example.com/official.webp"}}`)

	// Mark the official hub as the public fallback, mirroring the admin
	// console's preferred-hub ranking.
	policyResp := doJSONRequest(t, svc.handler, http.MethodPost, "/api/admin/hubs/registration-policy", map[string]any{
		"hub_id":               "hub_official",
		"hub_origin":           "official",
		"default_signup_scope": "public",
		"tenant": map[string]any{
			"tenant_id":          "tenant_default",
			"signup_scope":       "inherit",
			"is_public_fallback": true,
		},
	}, token)
	if policyResp.Code != http.StatusOK {
		t.Fatalf("registration policy status=%d body=%s", policyResp.Code, policyResp.Body.String())
	}

	resp := doJSONRequest(t, svc.handler, http.MethodGet, "/api/v1/branding", nil, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("branding status=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Branding hubsBrandingPayload `json:"branding"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode branding: %v", err)
	}
	if payload.Branding.HubID != "hub_official" || payload.Branding.LogoURL != "https://cdn.example.com/official.webp" {
		t.Fatalf("branding = %#v, want hub_official logo", payload.Branding)
	}
}

func TestPublicBrandingRejectsNonHTTPSLogoAndStaysEmptyWithoutBrand(t *testing.T) {
	svc := newHubCenterHTTPTestServices(t)
	seedBrandingHub(t, svc, "hub_insecure", "Insecure Hub", "online", `{"tenant_logos":{"tenant_default":"http://cdn.example.com/logo.png"}}`)

	resp := doJSONRequest(t, svc.handler, http.MethodGet, "/api/v1/branding", nil, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("branding status=%d body=%s", resp.Code, resp.Body.String())
	}
	var payload struct {
		Branding hubsBrandingPayload `json:"branding"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode branding: %v", err)
	}
	if payload.Branding.LogoURL != "" {
		t.Fatalf("logo_url = %q, want empty for non-https source", payload.Branding.LogoURL)
	}
}

type hubsBrandingPayload struct {
	TenantID   string `json:"tenant_id"`
	TenantName string `json:"tenant_name"`
	LogoURL    string `json:"logo_url"`
	HubID      string `json:"hub_id"`
	HubName    string `json:"hub_name"`
}
