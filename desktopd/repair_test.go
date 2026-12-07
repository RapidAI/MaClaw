package desktopd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The repair runs on the API the Hub authenticates with, so an admin can
// fix a service from the Hub admin panel.
func TestRepairRouteNeedsTheTokenAndRepairsTheHost(t *testing.T) {
	mounts := filepath.Join(t.TempDir(), "mounts")
	if err := os.WriteFile(mounts, []byte("sysfs /sys sysfs rw 0 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	previous := binderFSMountsFile
	binderFSMountsFile = mounts
	defer func() { binderFSMountsFile = previous }()

	var ran []string
	svc := &Service{RunHost: func(ctx context.Context, args ...string) (string, error) {
		ran = append(ran, strings.Join(args, " "))
		return "", nil
	}}
	srv := httptest.NewServer(Handler(svc, "desk-key", "", nil, nil))
	defer srv.Close()

	post := func(body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/repair", strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		srv.Config.Handler.ServeHTTP(rec, req)
		return rec
	}

	if rec := post(`{"target":"binder"}`, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the repair without a token got %d", rec.Code)
	}
	rec := post(`{"target":"binder"}`, "desk-key")
	if rec.Code != http.StatusOK {
		t.Fatalf("the binder repair got %d %s", rec.Code, rec.Body.String())
	}
	if len(ran) != 1 || !strings.Contains(ran[0], "mount") {
		t.Fatalf("the binderfs was not mounted: %v", ran)
	}
	if !strings.Contains(rec.Body.String(), binderFSPath) {
		t.Fatalf("the repair did not name the mount point: %s", rec.Body.String())
	}
	if rec := post(`{"target":"nuke"}`, "desk-key"); rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown target got %d", rec.Code)
	}
	if rec := post(`{"target":"image","image":"alpine:latest"}`, "desk-key"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a foreign image got %d", rec.Code)
	}
}
