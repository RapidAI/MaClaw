package botmgmt

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The srv's late decision has to reach Hub. When the first pass missed,
// the late answer is still the model's own, and the window has to be open
// long enough for it to arrive: a decision that lands after the deadline
// is a decision nobody reads.
func TestHubKeepsTheLateIntakeAnswer(t *testing.T) {
	fake := &intakeSrv{intake: `{"kind":"new","run":0,"instruction":"把剩下的照片补上","ack":"简历还在整理，我把剩下的照片补上。","pace":"direct"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/bot-intake") {
			// The answer comes late, as it does after a missed first pass.
			time.Sleep(300 * time.Millisecond)
		}
		fake.handle(w, r)
	}))
	defer srv.Close()
	svc := newTurnKeyService(t, srv)
	adm, err := svc.AdmitDesktopMessage(context.Background(), "tenant-a", "alice", "bot_alice", "继续", "execute", "turn-late")
	if err != nil {
		t.Fatal(err)
	}
	// The line is the srv's own answer, not the fallback that names the
	// person's own words.
	if !strings.Contains(adm.Ack, "简历") {
		t.Fatalf("the late answer was dropped: %+v", adm)
	}
}

// Hub's window has to cover both of srv's passes: its first one (8s) and
// the late one it makes when the first did not come back (5s). A late
// answer that arrives after this deadline is a decision nobody reads, so
// the wait is wider than the sum of both passes.
func TestHubIntakeBudgetCoversTheLateDecision(t *testing.T) {
	if desktopIntakeBudget < 14*time.Second {
		t.Fatalf("the intake window is %s; srv's first pass (8s) plus its late pass (5s) must fit inside it", desktopIntakeBudget)
	}
}
