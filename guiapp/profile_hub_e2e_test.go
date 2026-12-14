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
// 跑的是 §19.43 步骤 3 的**数据面**（推 → 云端落盘 → 另一台机器拉回来；不同维度
// 合并；同一维度 `user_confirmed` 胜出；删除跟着画像跨端走），加上认证/租户/
// 每日额度那三件（§19.55、§19.56）。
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

// profileHubE2EReopen 从**磁盘**重开这台机器的画像模型。
//
// 不读内存里那份：内存里那份合并完就在了，落盘没发生它也读得到 —— 那样这条
// 断言钉不住「拉回来要留住」（§10.3：立刻生效**且留住**）。
func profileHubE2EReopen(t *testing.T, app *App) *user.Model {
	t.Helper()
	model, err := user.NewModelForOwner(filepath.Join(app.GetDataDir(), "user_model.json"), user.DesktopOwnerID)
	if err != nil {
		t.Fatalf("reopen profile model: %v", err)
	}
	return model
}

// profileHubE2EValue 读这台机器上某一维的值。
func profileHubE2EValue(t *testing.T, app *App, dimension string) string {
	t.Helper()
	dim, ok := user.ProfileDimension(profileHubE2EReopen(t, app).GetProfile(), dimension)
	if !ok {
		return ""
	}
	return dim.DisplayValue()
}

// profileHubE2EDimension 读这台机器上某一维的**完整**内容。
//
// 完整内容里才有「用户确认过」这个标记与置信度 —— 只看值那一项看不出这一条
// 结论是用户亲口说的，还是机器猜的（§4.5：用户亲口说的那条最大）。
func profileHubE2EDimension(t *testing.T, app *App, dimension string) user.Dimension {
	t.Helper()
	dim, ok := user.ProfileDimension(profileHubE2EReopen(t, app).GetProfile(), dimension)
	if !ok {
		t.Fatalf("the profile has no dimension %q", dimension)
	}
	return dim
}

// profileHubE2ECloudDimensions 读云端那份文档里的维度表（整张）。
func profileHubE2ECloudDimensions(t *testing.T, path string) map[string]user.Dimension {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cloud document: %v", err)
	}
	var doc struct {
		Dimensions map[string]user.Dimension `json:"dimensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode cloud document: %v", err)
	}
	return doc.Dimensions
}

// profileHubE2ECloudValue 读云端那份文档里某一维的值。
func profileHubE2ECloudValue(t *testing.T, path string, dimension string) string {
	t.Helper()
	return profileHubE2ECloudDimensions(t, path)[dimension].Value
}

// profileHubE2ECloudDimension 读云端那份文档里某一维的**完整**内容。
//
// 完整内容里才有删除标记（cleared_at）—— 只看值那一项看不出「删过」。
func profileHubE2ECloudDimension(t *testing.T, path string, dimension string) user.Dimension {
	t.Helper()
	dim, ok := profileHubE2ECloudDimensions(t, path)[dimension]
	if !ok {
		t.Fatalf("the cloud document has no dimension %q", dimension)
	}
	return dim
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

// 同一维度冲突 → 用户确认的那条胜出（§19.43 步骤 3 的第三条）。
//
// 这条以前只在**假 Hub** 上验过（guiapp/profile_sync_confirmed_roundtrip_test.go）。
// 假 Hub 把文档原样存回来，合并规则是在客户端做的 —— 合并规则本身没被假 Hub
// 改坏，但「真 Hub 存下来的那份还是不是那一份」没人验过。这一轮对着真 Hub 再跑
// 一遍：A 那边是用户亲口确认的，B 那边是自动推断出来的。
func TestProfileSyncKeepsTheUserConfirmedValueAgainstTheRealHub(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	srv, hub := newProfileHubE2E(t)
	token, err := hub.IssueViewerToken("tenant-a", "confirmed@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	// A：用户亲口确认的沟通方式（user_confirmed）。
	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	modelA := appA.userModelForOwner(user.DesktopOwnerID)
	if modelA == nil {
		t.Fatal("profile model missing")
	}
	if err := modelA.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("correct dimension: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "confirmed@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push A: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push A error: %s", status.Error)
	}

	// B：自动推断出来的沟通方式（不是 user_confirmed）。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	modelB := appB.userModelForOwner(user.DesktopOwnerID)
	if modelB == nil {
		t.Fatal("profile model missing")
	}
	if err := modelB.UpdateDimension(user.DimensionCommunicationStyle, "详细", user.Evidence{
		Observation: "自动推断出来的",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatalf("update dimension: %v", err)
	}
	if err := modelB.Save(); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	// B 推 → 409 → 拉回合并 → 再推（客户端自己走完冲突链）。
	status, err = appB.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "confirmed@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push B: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push B error: %s", status.Error)
	}

	// B 上留下的必须是用户确认的那条 —— 自动推断的那条不能盖掉它。
	if got := profileHubE2EValue(t, appB, user.DimensionCommunicationStyle); got != "简短" {
		t.Fatalf("the confirmed value lost on the other machine: %q —— 用户确认的那条被自动推断盖掉了", got)
	}
	// 而且**赢的那份还带着「用户确认过」这个标记**：只保住值不够 —— 标记没了，
	// 以后任何一条机器推断都能盖掉它（§4.5：用户亲口说的永不被自动推断覆盖）。
	merged := profileHubE2EDimension(t, appB, user.DimensionCommunicationStyle)
	if !merged.UserConfirmed {
		t.Fatalf("the winning value is no longer marked user-confirmed: %+v", merged)
	}
	if merged.Confidence != 1.0 {
		t.Fatalf("the confirmed value lost its confidence: %v", merged.Confidence)
	}
	// 云端那份也一样（合并完重推上去的那份）。
	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
	if got := profileHubE2ECloudValue(t, paths[0], user.DimensionCommunicationStyle); !strings.Contains(got, "简短") {
		t.Fatalf("the cloud document lost the confirmed value: %q", got)
	}
}

// 删除跟着画像跨端走（§19.43 步骤 3 的第四条 / §4.5）。
//
// 以前这条也只在假 Hub 上验过。删除标记（cleared_at）要**原样**走到云端、
// 再原样走回来 —— 真 Hub 那一侧存的是客户端发过去的字节，中间任何一层把它
// 规范化一遍，这个标记就没了（「删了」与「这台机器不知道」又分不开）。
func TestProfileSyncPropagatesTheDeletionAgainstTheRealHub(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	srv, hub := newProfileHubE2E(t)
	token, err := hub.IssueViewerToken("tenant-a", "deleted@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	// A：用户亲口确认了沟通方式 → 推上云。
	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	modelA := appA.userModelForOwner(user.DesktopOwnerID)
	if modelA == nil {
		t.Fatal("profile model missing")
	}
	if err := modelA.CorrectDimension(user.DimensionCommunicationStyle, "简短"); err != nil {
		t.Fatalf("correct dimension: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("save profile: %v", err)
	}
	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "deleted@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push A: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push A error: %s", status.Error)
	}

	// B：拉回来 —— B 上有那条偏好。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	status, err = appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "deleted@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("pull B: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("pull B error: %s", status.Error)
	}
	if got := profileHubE2EValue(t, appB, user.DimensionCommunicationStyle); got != "简短" {
		t.Fatalf("the other machine did not get the value: %q", got)
	}

	// 用户在 A 上把它删了（manage_user_model reset 那条路），并推上云。
	if err := modelA.ResetDimension(user.DimensionCommunicationStyle); err != nil {
		t.Fatalf("reset dimension: %v", err)
	}
	if err := modelA.Save(); err != nil {
		t.Fatalf("save profile after reset: %v", err)
	}
	status, err = appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "deleted@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push A after reset: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push A after reset error: %s", status.Error)
	}

	// 云端那份里这一维还在 —— 空的，但有删除标记。整个省掉就分不清
	// 「用户删了」与「这台机器不知道这一维」。
	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
	dim := profileHubE2ECloudDimension(t, paths[0], user.DimensionCommunicationStyle)
	if dim.DisplayValue() != "" {
		t.Fatalf("the deleted dimension still carries a value: %q", dim.DisplayValue())
	}
	if dim.ClearedAt == nil {
		t.Fatalf("the deletion marker did not reach the cloud: %+v", dim)
	}

	// B 再拉一次：那条偏好在 B 上也要没了。
	status, err = appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   srv.URL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "deleted@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("second pull B: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("second pull B error: %s", status.Error)
	}
	if got := profileHubE2EValue(t, appB, user.DimensionCommunicationStyle); got != "" {
		t.Fatalf("the deleted value is still on the other machine: %q —— 用户删掉的偏好继续活在另一台机器上", got)
	}
	// 提示词里也不能再有它。
	handlerB := &IMMessageHandler{app: appB}
	if section := handlerB.userProfilePromptSection(user.DesktopOwnerID, false); section != nil {
		if payload := section(); strings.Contains(payload, "简短") {
			t.Fatalf("the deleted value is still in the prompt: %q", payload)
		}
	}
}

// 真 Hub **进程**：真配置 + 真 Bootstrap + 真路由表 + 真 socket。
//
// 前面那几条对着真 Hub 的用例，走的是 hub/profiletest 手接的五条路由 —— 它们
// 验的是处理器、认证、租户、落盘，**没验路由表**：router.go 里那五条画像
// 路由要是改了路径，手接那一份照绿（它自己注册了自己那五条），产品却已经坏了
// （客户端打过去是 404）。这一条走的是真路由表：真的配置文件 → 真的 Bootstrap
// → 真的 mux → 真的监听端口。
func TestProfileSyncAgainstTheRealHubProcess(t *testing.T) {
	t.Setenv(user.ProfileModeEnvVar, "on")

	// 真进程开着好几个 sqlite（mobile/state.db 等），Windows 上文件锁要等进程
	// 收干净才松开 —— 数据目录不用 t.TempDir()：删不掉也不让测试红。
	dataDir, err := os.MkdirTemp("", "maclaw-profile-hub-*")
	if err != nil {
		t.Fatalf("make hub data dir: %v", err)
	}
	t.Cleanup(func() {
		for i := 0; i < 5; i++ {
			if err := os.RemoveAll(dataDir); err == nil {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
	})
	hub, err := profiletest.StartProcess(dataDir)
	if err != nil {
		t.Fatalf("start the real hub process: %v", err)
	}
	t.Cleanup(hub.Close)

	// token 走真的身份服务（真的建号 + 真的铸造），不是往库里手写一行。
	token, err := hub.IssueViewerToken("tenant-a", "process@example.com")
	if err != nil {
		t.Fatalf("issue viewer token: %v", err)
	}

	appA := newProfileTestApp(t)
	defer appA.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appA)
	profileHubE2ESeed(t, appA, user.DimensionPreferredLanguages, "Go")

	status, err := appA.ProfileSyncPush(ProfileSyncRequest{
		HubURL:   hub.BaseURL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "process@example.com",
		Scope:    user.DesktopOwnerID,
	})
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	if status.Error != "" {
		t.Fatalf("push error: %s", status.Error)
	}

	// 云端落在**真布局**里：<数据目录>/profile-sync/_email/<账号键>/<助手键>/document.json
	// （真进程模式下落盘目录是配置文件算出来的，不是测试硬塞的）。
	paths, err := hub.DocumentPaths()
	if err != nil {
		t.Fatalf("list cloud documents: %v", err)
	}
	if len(paths) != 1 {
		t.Fatalf("cloud documents = %v, want one", paths)
	}
	if !strings.HasPrefix(paths[0], filepath.Join(dataDir, "profile-sync")) {
		t.Fatalf("the cloud document is not in the production layout: %s", paths[0])
	}
	if got := profileHubE2ECloudValue(t, paths[0], user.DimensionPreferredLanguages); !strings.Contains(got, "Go") {
		t.Fatalf("cloud document value = %q, want Go", got)
	}

	// 另一台机器（另一个数据目录）拉回来。
	appB := newProfileTestApp(t)
	defer appB.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(appB)
	status, err = appB.ProfileSyncPull(ProfileSyncRequest{
		HubURL:   hub.BaseURL,
		HubToken: token,
		TenantID: "tenant-a",
		Email:    "process@example.com",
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

// profileModelCallDailyLimitForTest 是 D17 的每日总额（9 次）。
//
// 这个数是 Hub 那边定的（hub/internal/httpapi 的 profileModelCallDailyLimit），
// 这里写一份是**故意的**：客户端与服务端各有一份上限时，两边都要知道对方的上限
// 是多少 —— 写死一份常量，测试才知道自己领第几次会被拒。Hub 那边把它回在
// `limit` 字段里，用例每领一次都核一遍，所以这份副本不会悄悄跑偏。
const profileModelCallDailyLimitForTest = 9
