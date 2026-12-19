package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCenterTokenBankAutoStatsExportsCountersAndEmergencySwitchState(t *testing.T) {
	_, centerSvc, st, _ := newCenterSkillMarketAuthTestServices(t)
	if centerSvc == nil {
		t.Fatal("center service is nil")
	}
	if err := st.System.Set(context.Background(), "token_bank_auto_withdraw", `{"enabled":false,"service_group_id":"paid","max_per_withdraw_micro":2500000}`); err != nil {
		t.Fatal(err)
	}
	handler := GetCenterTokenBankAutoStatsHandler(centerSvc, st.System)
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodGet, "/api/admin/center/token-bank-auto/stats", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Stats    map[string]uint64 `json:"stats"`
		Settings struct {
			Enabled             bool   `json:"enabled"`
			MaxPerWithdrawMicro int64  `json:"max_per_withdraw_micro"`
			ServiceGroupID      string `json:"service_group_id"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"passes", "confirms", "debits", "registry_loads"} {
		if _, ok := body.Stats[key]; !ok {
			t.Fatalf("stats missing %q: %v", key, body.Stats)
		}
	}
	if body.Settings.Enabled || body.Settings.MaxPerWithdrawMicro != 2_500_000 || body.Settings.ServiceGroupID != "paid" {
		t.Fatalf("settings = %+v", body.Settings)
	}

	// A disabled switch must be reported as disabled regardless of counters.
	if err := st.System.Set(context.Background(), "token_bank_auto_withdraw", `{"enabled":true,"service_group_id":"paid"}`); err != nil {
		t.Fatal(err)
	}
	enabledRec := httptest.NewRecorder()
	handler(enabledRec, httptest.NewRequest(http.MethodGet, "/api/admin/center/token-bank-auto/stats", nil))
	if enabledRec.Code != http.StatusOK {
		t.Fatalf("enabled status = %d, body %s", enabledRec.Code, enabledRec.Body.String())
	}
	var enabledBody struct {
		Settings struct {
			Enabled bool `json:"enabled"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(enabledRec.Body.Bytes(), &enabledBody); err != nil {
		t.Fatal(err)
	}
	if !enabledBody.Settings.Enabled {
		t.Fatal("settings.enabled = false, want true")
	}

	nilRec := httptest.NewRecorder()
	GetCenterTokenBankAutoStatsHandler(nil, st.System)(nilRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if nilRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil center status = %d, want 503", nilRec.Code)
	}
}
