package desktoppool

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestComputerOpsCallDesktopdWithAssignedSpec(t *testing.T) {
	var gotPath string
	var got map[string]any
	status := http.StatusOK
	oldDesktopd := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		if oldDesktopd && gotPath == "/v1/desktops/reset" {
			_, _ = w.Write([]byte(`{"action":"reset","container":"c","status":"running"}`))
			return
		}
		switch status {
		case http.StatusConflict:
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"desktop is busy"}`))
		case http.StatusNotFound:
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":"desktop does not exist"}`))
		default:
			kind, _ := got["kind"].(string)
			_, _ = w.Write([]byte(`{"action":"reset","container":"c","status":"running","backup":"img:prev","kind":"` + kind + `"}`))
		}
	}))
	defer srv.Close()
	pool := assignedPool(t, srv.URL)
	ctx := context.Background()
	out, err := pool.ResetDesktop(ctx, "tenant-a", "alice", true, "")
	if err != nil || gotPath != "/v1/desktops/reset" || out.Backup != "img:prev" {
		t.Fatalf("out=%+v err=%v path=%s", out, err, gotPath)
	}
	if got["user_id"] != "alice" || got["memory"] != "3g" || got["force"] != true || got["kind"] != "software" {
		t.Fatalf("body=%v", got)
	}
	for _, kind := range []string{"system", "factory"} {
		if _, err := pool.ResetDesktop(ctx, "tenant-a", "alice", false, kind); err != nil || got["kind"] != kind {
			t.Fatalf("kind %s err=%v body=%v", kind, err, got)
		}
	}
	// An older desktopd ignores kind (no kind in the answer): software is
	// fine, system and factory must not be reported as done.
	oldDesktopd = true
	if _, err := pool.ResetDesktop(ctx, "tenant-a", "alice", false, "software"); err != nil {
		t.Fatalf("software on old desktopd: %v", err)
	}
	for _, kind := range []string{"system", "factory"} {
		if _, err := pool.ResetDesktop(ctx, "tenant-a", "alice", false, kind); !errors.Is(err, ErrComputerKindUnsupported) {
			t.Fatalf("%s on old desktopd err=%v", kind, err)
		}
	}
	oldDesktopd = false
	gotPath = ""
	if _, err := pool.ResetDesktop(ctx, "tenant-a", "alice", false, "hard"); !errors.Is(err, ErrComputerInvalidKind) || gotPath != "" {
		t.Fatalf("invalid kind err=%v path=%s", err, gotPath)
	}
	got = nil // Decode merges into an existing map
	if _, err := pool.RestartDesktop(ctx, "tenant-a", "alice", false); err != nil || gotPath != "/v1/desktops/restart" {
		t.Fatalf("restart err=%v path=%s", err, gotPath)
	}
	if _, has := got["kind"]; has {
		t.Fatalf("restart must not send kind: %v", got)
	}
	status = http.StatusConflict
	if _, err := pool.RestartDesktop(ctx, "tenant-a", "alice", false); !errors.Is(err, ErrComputerBusy) {
		t.Fatalf("busy err=%v", err)
	}
	status = http.StatusNotFound
	if _, err := pool.RestartDesktop(ctx, "tenant-a", "alice", false); !errors.Is(err, ErrComputerMissing) {
		t.Fatalf("missing err=%v", err)
	}
	status = http.StatusOK
	if _, err := pool.SetTenantComputerPolicy(ctx, "tenant-a", ComputerPolicy{ResetDisabled: true}); err != nil {
		t.Fatal(err)
	}
	gotPath = ""
	if _, err := pool.ResetDesktop(ctx, "tenant-a", "alice", false, "factory"); !errors.Is(err, ErrComputerResetDisabled) || gotPath != "" {
		t.Fatalf("disabled reset err=%v path=%s", err, gotPath)
	}
	if _, err := pool.RestartDesktop(ctx, "tenant-a", "alice", false); err != nil {
		t.Fatalf("restart must stay allowed: %v", err)
	}
}
