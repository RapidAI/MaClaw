package guiapp

// 推送失败不许变成死循环（§4.4 软失败 / §18.2 反馈回路）。
//
// 上一轮给「推送期间发生的改动不许被这次推送的『成功』清掉」加了个尾随
// 重投：推完之后如果还脏就再推一次。那句「还脏」把两件事混成了一件 ——
//
//   - 「推送期间又来了新改动」（推成了，但那部分改动不在这份文档里）；
//   - 「这次推送根本没推上去」（Hub 不可达、老 Hub、冲突解不开）。
//
// 后者会立刻再推一次：一次失败、立刻再推、还是失败 …… 永远停不下来，Hub
// 上一轮无谓往返接一轮。失败那条路本来就不该走「立刻再推」—— 尾随定时器
// 才是给「等窗口到期」用的，而且要有上限。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// profileSyncFailingHub 是一个会失败的假 Hub：前 failLimit 次 PUT 回 500，
// 之后改成成功。
//
// 「之后改成成功」是为了给测试兜底：万一重推链没被掐住，它也会自己停下来
// （不会在测试里跑出一条 endless 的链）。
type profileSyncFailingHub struct {
	server *httptest.Server

	mu        sync.Mutex
	puts      int
	failLimit int
}

func newProfileSyncFailingHub(t *testing.T, failLimit int) *profileSyncFailingHub {
	t.Helper()
	hub := &profileSyncFailingHub{failLimit: failLimit}
	hub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		hub.mu.Lock()
		hub.puts++
		failing := hub.puts <= hub.failLimit
		hub.mu.Unlock()
		if failing {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    "PROFILE_SAVE_FAILED",
				"message": "hub is down",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"scope":        "desktop-user",
			"has_document": true,
			"revision":     "rev-1",
		})
	}))
	t.Cleanup(hub.server.Close)
	return hub
}

// putCount 读回这个假 Hub 收到过几次推送。
func (h *profileSyncFailingHub) putCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.puts
}

// newProfileSyncTestApp 起一个能真的连假 Hub 的应用。
//
// 后台推送走的是「从应用配置里取 Hub 地址」那条路（不是显式传 URL），所以
// 假 Hub 的地址得进配置里。
func newProfileSyncTestApp(t *testing.T, hubURL string) *App {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	t.Cleanup(func() { corelib.SetMaclawBaseDir(filepath.Join(tmpHome, ".maclaw")) })
	return &App{
		testHomeDir:      tmpHome,
		configCacheValid: true,
		configCache: corelib.AppConfig{
			RemoteHubURL:      hubURL,
			RemoteViewerToken: "viewer-token",
			RemoteTenantID:    "tenant-a",
			RemoteEmail:       "user@example.com",
		},
	}
}

// enableProfileSyncNetworkInTests 打开「测试里也真的发请求」这个开关。
func enableProfileSyncNetworkInTests(t *testing.T) {
	t.Helper()
	prev := profileSyncNetworkInTests
	profileSyncNetworkInTests = true
	t.Cleanup(func() { profileSyncNetworkInTests = prev })
}

// 推送失败不许立刻再推：那会变成「失败一次、立刻再推、还是失败」的死循环。
func TestProfilePushFailureDoesNotRetryImmediately(t *testing.T) {
	hub := newProfileSyncFailingHub(t, 3)
	app := newProfileSyncTestApp(t, hub.server.URL)
	defer app.saveAndCloseUserModel("test")
	enableProfileSyncNetworkInTests(t)

	app.pushProfileToHub(user.DesktopOwnerID)

	// 给那条「失败了就立刻再推」的链留出时间：它是在后台 goroutine 里跑的。
	time.Sleep(400 * time.Millisecond)

	if got := hub.putCount(); got != 1 {
		t.Fatalf("推送失败后又推了 %d 次（want 1）—— 失败一次、立刻再推、还是失败，永远停不下来", got)
	}
	// 失败要看得见：画像还停在本机上，doctor 得说「有改动还没上云」。
	if !app.profileSyncPendingPush() {
		t.Fatal("推送失败后没有留下「有改动还没上云」的痕迹")
	}
}

// 自动重试要有上限：不是无限重推，也不是一次都不重试。
func TestProfilePushFailureRetriesAreBounded(t *testing.T) {
	hub := newProfileSyncFailingHub(t, 20)
	app := newProfileSyncTestApp(t, hub.server.URL)
	defer app.saveAndCloseUserModel("test")
	enableProfileSyncNetworkInTests(t)

	// 把防抖窗口缩到 20ms：尾随重投那条路要在测试里真的走一遍。
	prev := profileSyncDebounce
	profileSyncDebounce = 20 * time.Millisecond
	defer func() { profileSyncDebounce = prev }()

	app.pushProfileToHub(user.DesktopOwnerID)
	time.Sleep(700 * time.Millisecond)

	got := hub.putCount()
	if got > 1+profileSyncMaxAutoRetries {
		t.Fatalf("推送失败后自动重试了 %d 次（want ≤ %d）—— 重试没有上限", got, 1+profileSyncMaxAutoRetries)
	}
	if got < 2 {
		t.Fatalf("推送失败后一次都没重试（puts=%d）—— 网络抖一下，画像就永远停在本机上了", got)
	}
	// 停下来之后不许再涨。
	time.Sleep(200 * time.Millisecond)
	if again := hub.putCount(); again != got {
		t.Fatalf("重试链没有停下来：%d → %d", got, again)
	}
}
