package guiapp

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// WatchDesktopBot must wait at least one redroid first boot. A 60s poll
// cancels adb connect and the next poll starts the container again.
func TestWatchDesktopBotWaitsOutRedroidBoot(t *testing.T) {
	prev := desktopBotExchangeOverride
	t.Cleanup(func() { desktopBotExchangeOverride = prev })
	var got time.Duration
	desktopBotExchangeOverride = func(_ context.Context, method, path string, _ any, _ any, timeout time.Duration, _ map[string]string) (int, error) {
		got = timeout
		if method != http.MethodPost || path != "/api/v1/bots/bot_1/desktop" {
			t.Errorf("watch call %s %s", method, path)
		}
		return http.StatusOK, nil
	}
	watch, err := (&App{}).WatchDesktopBot("bot_1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if watch == nil {
		t.Fatal("nil watch")
	}
	if got < desktop.RedroidFirstBootWait || got != desktop.RedroidOpenBudget {
		t.Fatalf("watch timeout %s, want %s (boot %s)", got, desktop.RedroidOpenBudget, desktop.RedroidFirstBootWait)
	}
	// The exchange timeout is not the dialer. DefaultClient is 2 minutes and
	// would cancel the POST before Hub sees the open budget.
	if desktopBotHTTP == nil || desktopBotHTTP.Timeout < desktop.RedroidFirstBootWait || desktopBotHTTP.Timeout != desktop.RedroidOpenBudget {
		t.Fatalf("hub client timeout %s, want %s", desktopBotHTTP.Timeout, desktop.RedroidOpenBudget)
	}
}

// A material upload's last chunk waits for the whole file, which legitimately
// outlives the desktop-open budget. It must not ride the shared client, or a
// large video dies at four minutes while the request context still has time.
func TestDesktopMaterialUploadUsesItsOwnClient(t *testing.T) {
	if desktopBotUploadHTTP == nil || desktopBotUploadHTTP.Timeout != 0 {
		t.Fatalf("upload client timeout %v", desktopBotUploadHTTP)
	}
	material, _ := http.NewRequest(http.MethodPost, "https://hub.example/api/v1/bots/bot_1/desktop/files", nil)
	if !desktopMaterialUploadRequest(material) {
		t.Fatal("material upload request not recognized")
	}
	other, _ := http.NewRequest(http.MethodGet, "https://hub.example/api/v1/bots", nil)
	if desktopMaterialUploadRequest(other) {
		t.Fatal("an ordinary bot call was treated as a material upload")
	}
	if desktopMaterialUploadRequest(nil) {
		t.Fatal("nil request treated as a material upload")
	}
}
