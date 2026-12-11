package guiapp

// 画像跨端同步的**真 Hub 端到端**（§19.44 里「真实 Hub 端到端」那条未跑项的一半）。
//
// 以前的画像跨端用例都对着**假 Hub**：httptest 里手写一个处理器，回什么由自己
// 说了算 —— 认证、租户隔离、目录权限这三件事一件都没验过（假 Hub 不认证、
// 不分租户、也不落目录）。§19.43 步骤 3 那张表照着跑，跑的是假 Hub。
//
// 这里接的是**真的 Hub**：真的处理器、真的身份服务（真的 viewer token 认证）、
// 真的租户键、真的落盘目录（hub/profiletest）。客户端这一侧也是真的 guiapp.App
//（真的 ProfileSyncPush / ProfileSyncPull）。
//
// 还没覆盖的：Hub **进程**本身（配置、启动、部署）与真正的第二台机器 —— 那两件
// 要两台机器，见 §19.44。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
	"github.com/RapidAI/CodeClaw/hub/profiletest"
)

// newProfileHubE2E 起一份本地真画像 Hub（真处理器 + 真认证 + 真落盘目录）。
func newProfileHubE2E(t *testing.T) (*httptest.Server, *profiletest.Hub) {
	t.Helper()
	hub, err := profiletest.Start(t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatalf("start local profile hub: %v", err)
	}
	t.Cleanup(hub.Close)
	srv := httptest.NewServer(hub.Handler)
	t.Cleanup(srv.Close)
	return srv, hub
}

// profileHubE2ESeed 在这台机器上写一条画像（= 那边用户说过的话）。
func profileHubE2ESeed(t *testing.T, app *App, dimension string, value string) {
	t.Helper()
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	ev := user.Evidence{Observation: "用户明说: " + value, Timestamp: time.Now(), Source: "pattern"}
	if err := model.UpdateDimension(dimension, value, ev); err != nil {
		t.Fatalf("update dimension: %v", err)
	}
	if err := model.Save(); err != nil {
		t.Fatalf("save profile: %v", err)
	}
}

// profileHubE2EValue 读这台机器上某一维的值。
//
// **从磁盘重开一份**读，不读内存里那份：内存里那份合并完就在了，落盘没发生
// 它也读得到 —— 那样这条断言钉不住「拉回来要留住」（§10.3：立刻生效**且留住**）。
func profileHubE2EValue(t *testing.T, app *App, dimension string) string {
	t.Helper()
	model, err := user.NewModelForOwner(filepath.Join(app.GetDataDir(), "user_model.json"), user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("reopen profile model: %v", err)
	}
	dim, ok := user.ProfileDimension(model.GetProfile(), dimension)
	if !ok {
		return ""
	}
	return dim.DisplayValue()
}

// profileHubE2ECloudValue 读云端那份文档里某一维的值。
func profileHubE2ECloudValue(t *testing.T, path string, dimension string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cloud document: %v", err)
	}
	var doc struct {
		Dimensions map[string]struct {
			Value string `json:"value"`
		} `json:"dimensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode cloud document: %v", err)
	}
	return doc.Dimensions[dimension].Value
}

// 推上去 → 云端真的落盘 → 另一台机器真的拉回来（§19.43 步骤 3 的第一条）。
func TestProfileSyncEndToEndAgainstTheRealHub(t *testing.T) {
	srv, hub := newProfileHubE2E(t)
	token, err := hub.IssueViewerToken("tenant-a", "e2e@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	profileHubE2ESeed(t, appA, user.DimensionPreferredLanguages, "Go")

	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "e2e@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push error: %s", status.Error)
	}
	if !status.HasDocument {
		t.Fatalf("hub reports no document: %+v", status)
	}

	// 云端真的落了盘 —— 目录权限这一层以前只有假 Hub 在跑。
	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
	if got := profileHubE2ECloudValue(t, paths[0], user.DimensionPreferredLanguages); !strings.Contains(got, "Go") {
		t.Fatalf("cloud document value = %q, want Go", got)
	}

	// 另一台机器（另一个数据目录）拉回来。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	status, err = appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "e2e@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("pull: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("pull error: %s", status.Error)
	}
	if got := profileHubE2EValue(t, appB, user.DimensionPreferredLanguages); !strings.Contains(got, "Go") {
		t.Fatalf("the other machine did not get the profile back: %q", got)
	}
}

// 同一个 email 在两个租户里各有一份，互不可见（§4.6 / §19.39）。
func TestProfileSyncKeepsTheSameEmailApartAcrossTenants(t *testing.T) {
	srv, hub := newProfileHubE2E(t)
	tokenA, err := hub.IssueViewerToken("tenant-a", "same@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}
	tokenB, err := hub.IssueViewerToken("tenant-b", "same@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	profileHubE2ESeed(t, appA, user.DimensionPreferredLanguages, "Go")
	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: tokenA,
		TenantID: "tenant-a",
		Email:    "same@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push error: %s", status.Error)
	}

	// 另一个租户里的同一个 email：看不见那份。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	status, err = appB.ProfileSyncStatusOf(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: tokenB,
		TenantID: "tenant-b",
		Email:    "same@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.HasDocument {
		t.Fatalf("the other tenant sees the document: %+v", status)
	}
	if got := profileHubE2EValue(t, appB, user.DimensionPreferredLanguages); got != "" {
		t.Fatalf("the other tenant's machine has the profile: %q", got)
	}
	// 另一个租户拉回去也拉不到东西。
	if _, err := appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: tokenB,
		TenantID: "tenant-b",
		Email:    "same@example.com",
		Scope:    user.DesktopOwnerID,
	}); err != nil {
		t.Fatalf("pull in the other tenant: %v", err)
	}
	if got := profileHubE2EValue(t, appB, user.DimensionPreferredLanguages); got != "" {
		t.Fatalf("the other tenant pulled the profile: %q", got)
	}
	// 云端只落了一份（另一个租户那份根本没写上去）。
	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
}

// 两台机器各改**不同**的维度 → 冲突链自己走完（拉回来合并 → 再推），
// 云端那份最后两个维度都在（§19.43 步骤 3 的第二条）。
func TestProfileSyncConflictChainAgainstTheRealHub(t *testing.T) {
	srv, hub := newProfileHubE2E(t)
	token, err := hub.IssueViewerToken("tenant-a", "conflict@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	profileHubE2ESeed(t, appA, user.DimensionPreferredLanguages, "Go")
	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "conflict@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push A: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push A error: %s", status.Error)
	}

	// 第二台机器没拉过云端那份，本机有另一条 → 推的时候吃 409，客户端自己
	// 走「拉回来合并 → 再推一次」。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	profileHubE2ESeed(t, appB, user.DimensionToolPreferences, "Rust")
	status, err = appB.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "conflict@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push B: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push B error: %s", status.Error)
	}

	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
	if got := profileHubE2ECloudValue(t, paths[0], user.DimensionPreferredLanguages); !strings.Contains(got, "Go") {
		t.Fatalf("cloud document lost A's dimension: %q", got)
	}
	if got := profileHubE2ECloudValue(t, paths[0], user.DimensionToolPreferences); !strings.Contains(got, "Rust") {
		t.Fatalf("cloud document did not get B's dimension: %q", got)
	}
	// 第二台机器自己也拿到了 A 那条（合并是真的合并，不是覆盖）。
	if got := profileHubE2EValue(t, appB, user.DimensionPreferredLanguages); !strings.Contains(got, "Go") {
		t.Fatalf("the second machine did not get A's dimension back: %q", got)
	}
}

// 认证与每日额度（§15.2 的总闸）：假的 token 必须被拒，真的 token 领到第 9 次
// 就不再给了 —— 这一条以前只有假 Hub 在跑（假 Hub 不认证，也不数额度）。
func TestProfileHubRejectsABogusTokenAndCapsTheDailyBudget(t *testing.T) {
	srv, hub := newProfileHubE2E(t)
	token, err := hub.IssueViewerToken("tenant-a", "budget@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	// 假 token：真的身份服务必须把它挡下来。
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/profile/status?scope=desktop-user", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bogus token status = %d, want 401", resp.StatusCode)
	}

	// 额度：一天 9 次（D17），第 10 次不再给。
	for i := 0; i < profileModelCallDailyLimitForTest; i++ {
		body := strings.NewReader(`{"calls":1}`)
		claim, err := http.NewRequest(http.MethodPost, srv.URL+"/api/profile/budget", body)
		if err != nil {
			t.Fatalf("build claim: %v", err)
		}
		claim.Header.Set("Authorization", "Bearer "+token)
		claim.Header.Set("Content-Type", "application/json")
		claimResp, err := http.DefaultClient.Do(claim)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		var view struct {
			Granted int `json:"granted"`
			Used    int `json:"used"`
			Limit   int `json:"limit"`
		}
		decodeErr := json.NewDecoder(claimResp.Body).Decode(&view)
		claimResp.Body.Close()
		if decodeErr != nil {
			t.Fatalf("decode claim: %v", decodeErr)
		}
		if view.Granted != 1 {
			t.Fatalf("claim %d granted = %d, want 1", i+1, view.Granted)
		}
		// 服务端回的上限就核在这里：D17 的额度是 9，客户端与服务端各有一份
		// 常量，谁改小了/改大了这条用例都会红（只靠「领第 10 次被拒」间接地
		// 钉住上限，额度变大时会红，变小时反而测不出来）。
		if view.Limit != profileModelCallDailyLimitForTest {
			t.Fatalf("claim %d limit = %d, want %d (D17)", i+1, view.Limit, profileModelCallDailyLimitForTest)
		}
		if view.Used != i+1 {
			t.Fatalf("claim %d used = %d, want %d", i+1, view.Used, i+1)
		}
	}
	claim, err := http.NewRequest(http.MethodPost, srv.URL+"/api/profile/budget", strings.NewReader(`{"calls":1}`))
	if err != nil {
		t.Fatalf("build claim: %v", err)
	}
	claim.Header.Set("Authorization", "Bearer "+token)
	claim.Header.Set("Content-Type", "application/json")
	claimResp, err := http.DefaultClient.Do(claim)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	defer claimResp.Body.Close()
	var view struct {
		Granted int `json:"granted"`
		Used    int `json:"used"`
		Limit   int `json:"limit"`
	}
	if err := json.NewDecoder(claimResp.Body).Decode(&view); err != nil {
		t.Fatalf("decode claim: %v", err)
	}
	if view.Granted != 0 {
		t.Fatalf("the tenth claim granted = %d, want 0 (daily budget)", view.Granted)
	}
	if view.Used != profileModelCallDailyLimitForTest {
		t.Fatalf("used = %d, want %d", view.Used, profileModelCallDailyLimitForTest)
	}
}

// profileModelCallDailyLimitForTest 是 D17 的每日总额（9 次）。
//
// 这个数是 Hub 那边定的（hub/internal/httpapi 的 profileModelCallDailyLimit），
// 这里写一份是**故意的**：客户端与服务端各有一份上限时，两边都要知道对方的上限
// 是多少 —— 写死一份常量，测试才知道自己领第几次会被拒。Hub 那边把它回在
// `limit` 字段里，用例每领一次都核一遍，所以这份副本不会悄悄跑偏。
const profileModelCallDailyLimitForTest = 9
