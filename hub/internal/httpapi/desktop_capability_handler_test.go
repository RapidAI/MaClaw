package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/hub/internal/botmgmt"
)

func TestPostDesktopCapabilitiesHandlerInstallsAndRedacts(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "test-token")
	bots := botmgmt.NewService(&botSettingsMem{})

	body := `{"tenant_id":"tenant-a","user_id":"alice","instance_id":"bot1",` +
		`"upsert_mcp":[{"name":"search","transport":"http","url":"https://mcp.example/mcp","auth_secret":"sekret"}],` +
		`"upsert_skills":[{"name":"draft","description":"save","body":"Write the draft."}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/capabilities", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	PostDesktopCapabilitiesHandler(bots).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "sekret") {
		t.Fatalf("secret leaked into the answer: %s", rec.Body.String())
	}
	var out struct {
		OK   bool `json:"ok"`
		View struct {
			MCP []struct {
				Name      string `json:"name"`
				SecretSet bool   `json:"secret_set"`
			} `json:"mcp"`
			Skills []struct {
				Name string `json:"name"`
			} `json:"skills"`
		} `json:"view"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || len(out.View.MCP) != 2 || out.View.MCP[0].Name != "MaClaw" || out.View.MCP[1].Name != "search" || !out.View.MCP[1].SecretSet {
		t.Fatalf("view: %s", rec.Body.String())
	}
	if len(out.View.Skills) != 1 || out.View.Skills[0].Name != "draft" {
		t.Fatalf("skills: %s", rec.Body.String())
	}

	// The settings page reads the same document: the install is visible there.
	view, err := bots.GetOwnerCapabilities(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.MCP) != 2 || view.MCP[0].ID != "maclaw" || view.MCP[1].Name != "search" || len(view.Skills) != 1 {
		t.Fatalf("stored doc: %#v", view)
	}

	// Removal by the bot leaves the store empty again.
	rm := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/capabilities", strings.NewReader(
		`{"tenant_id":"tenant-a","user_id":"alice","remove_mcp":["search"],"remove_skills":["draft"]}`))
	rm.Header.Set("Authorization", "Bearer test-token")
	rec2 := httptest.NewRecorder()
	PostDesktopCapabilitiesHandler(bots).ServeHTTP(rec2, rm)
	if rec2.Code != http.StatusOK {
		t.Fatalf("remove status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	view, err = bots.GetOwnerCapabilities(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(view.MCP) != 1 || view.MCP[0].ID != "maclaw" || len(view.Skills) != 0 {
		t.Fatalf("after remove: %#v", view)
	}
}

func TestPostDesktopCapabilitiesHandlerRequiresToken(t *testing.T) {
	t.Setenv("MACLAW_DESKTOP_API_TOKEN", "test-token")
	bots := botmgmt.NewService(&botSettingsMem{})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/desktop-services/capabilities", strings.NewReader(`{"tenant_id":"t","user_id":"u"}`))
	rec := httptest.NewRecorder()
	PostDesktopCapabilitiesHandler(bots).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", rec.Code)
	}
}
