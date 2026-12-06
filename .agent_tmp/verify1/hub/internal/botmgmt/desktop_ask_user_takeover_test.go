package botmgmt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// MaClawSrv marks the assistant message metadata ask_user_takeover when this
// turn needs a human to take over the desktop. Hub carries that bit into the
// reply it settles, so the client can trust the bit instead of reading the
// reply text. The bit may sit on the message metadata, or on the run metadata
// of a reply that was rebuilt after a restart.
func TestDesktopAskUserTakeoverReachesTheReply(t *testing.T) {
	cases := []struct {
		name, content    string
		msgMeta, runMeta map[string]string
		want             bool
	}{
		{name: "message metadata", content: "这一步需要你。", msgMeta: map[string]string{"ask_user_takeover": "1"}, want: true},
		{name: "message metadata true", content: "这一步需要你。", msgMeta: map[string]string{"ask_user_takeover": "true"}, want: true},
		{name: "run metadata of a rebuilt reply", content: "这一步需要你。", runMeta: map[string]string{"ask_user_takeover": "1"}, want: true},
		{name: "no bit", content: "已经做完了。"},
		{name: "a false value", content: "已经做完了。", msgMeta: map[string]string{"ask_user_takeover": "0"}},
		{name: "an unknown value", content: "已经做完了。", msgMeta: map[string]string{"ask_user_takeover": "maybe"}},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runID := fmt.Sprintf("run_takeover_%d", i)
			run := map[string]any{"id": runID, "status": "succeeded", "desktop_ready": true, "metadata": tc.runMeta, "message": map[string]any{"content": tc.content, "metadata": tc.msgMeta}}
			if tc.runMeta != nil {
				// a reply rebuilt after a srv restart: message without metadata
				run["message"] = map[string]any{"content": tc.content}
			}
			runJSON, _ := json.Marshal(run)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
					_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
				case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/runs/"):
					_, _ = w.Write(runJSON)
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
					writeInstanceSettings(w, r)
				case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
					w.WriteHeader(http.StatusOK)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/messages"):
					w.WriteHeader(http.StatusAccepted)
					_, _ = fmt.Fprintf(w, `{"async":true,"run":{"id":%q,"status":"running"}}`, runID)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			settings := &memSettings{}
			raw, _ := json.Marshal(record{
				BaseURL: srv.URL, AccessToken: "t", AdminSecret: "a",
				Principals: []ownerPrincipal{{HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "k", APISecret: "s"}},
				Bots:       []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
				Grants:     []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
			})
			if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
				t.Fatal(err)
			}
			svc := NewService(settings)
			svc.HTTP = srv.Client()
			svc.admitPollInterval = 10 * time.Millisecond
			svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}
			ctx := context.Background()
			if _, err := svc.AdmitDesktopMessage(ctx, "tenant-a", "alice", "bot_alice", "把文章发到 CSDN", "execute", "cm-"+runID); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for {
				reply, done, err := svc.DesktopRunResult(ctx, "tenant-a", "alice", "bot_alice", runID)
				if done {
					if err != nil {
						t.Fatal(err)
					}
					if reply.AskUserTakeover != tc.want {
						t.Fatalf("reply takeover %v, want %v", reply.AskUserTakeover, tc.want)
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("run did not settle")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
