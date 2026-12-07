package botmgmt

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The run MaClawSrv recorded keeps the name the task list shows. A Hub that
// rebuilt its ledger from MaClawSrv used to drop that name, so a status
// question could not match the run: the answer fell back to the run id
// (2026-12-07, Bot 9 asked about a game build and was told "我没对上你说的
// 那件" plus a row of ids).
func TestDesktopRunResultKeepsTheRunName(t *testing.T) {
	const gameTask = "目标：用 Flutter 开发一个愤怒的小鸟（Angry Birds）游戏，产出可安装的 APK，交付给 bot2 测试。"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_game"):
			_, _ = w.Write([]byte(`{"id":"run_game","status":"succeeded","desktop_ready":true,"metadata":{"bot_task":"` + gameTask + `"},"message":{"content":"APK 已经发给你了。","metadata":{"send_to_user":"APK 已经发给你了。"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	if _, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_game"); err != nil {
		t.Fatal(err)
	}
	text, items, err := svc.DesktopTaskQuery(context.Background(), "tenant-a", "alice", "bot_alice", "游戏开发进度", "zh-Hans")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("items = %#v", items)
	}
	if !strings.Contains(items[0].Task, "愤怒的小鸟") {
		t.Fatalf("the rebuilt entry lost the name: %#v", items[0])
	}
	if strings.Contains(text, "我没对上") {
		t.Fatalf("the named task was not found: %q", text)
	}
}

// The same name has to reach the ledger while the run is still going, not
// only after it finished. A running run the Hub rebuilds is the one a status
// question asks about.
func TestDesktopRunResultKeepsTheNameOfARunningRun(t *testing.T) {
	const gameTask = "目标：用 Flutter 开发一个愤怒的小鸟（Angry Birds）游戏，产出可安装的 APK。"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/runs/run_live"):
			_, _ = w.Write([]byte(`{"id":"run_live","status":"running","desktop_ready":true,"metadata":{"bot_task":"` + gameTask + `"},"message":{"content":""}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	settings := &memSettings{}
	raw, err := json.Marshal(record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   []Bot{{ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice"}},
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	svc.Desktop = &desktopCounter{url: "http://dockerd.example:6081/vnc.html?autoconnect=1"}

	if _, _, err := svc.DesktopRunResult(context.Background(), "tenant-a", "alice", "bot_alice", "run_live"); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	state := svc.desktopAdmits[desktopAdmitKey("tenant-a", "alice", "bot_alice", "run_live")]
	svc.mu.Unlock()
	if state == nil {
		t.Fatal("the running run was not adopted")
	}
	state.mu.Lock()
	task := state.task
	state.mu.Unlock()
	if !strings.Contains(task, "愤怒的小鸟") {
		t.Fatalf("the adopted run lost the name: %q", task)
	}
}

// A question that names a task and asks for its progress glues the two
// together (「游戏开发进度」). The name alone is what the task list holds, so
// the question word is tried on its own too.
func TestDesktopTaskFindsTheNameBehindTheQuestionWord(t *testing.T) {
	const game = "目标：用 Flutter 开发一个愤怒的小鸟（Angry Birds）游戏，产出可安装的 APK，交付给 bot2 测试。"
	const weather = "查询北京天气，并生成 PDF 文件。"
	if got := desktopTaskShortenedNeedle("游戏开发进度"); got != "游戏开发" {
		t.Fatalf("shortened = %q", got)
	}
	if desktopTaskMatches("游戏开发进度", game) {
		t.Fatal("the glued name is not a task name")
	}
	if !desktopTaskNeedleMatches(desktopTaskShortenedNeedle("游戏开发进度"), game) {
		t.Fatal("the named task was not found")
	}
	if desktopTaskNeedleMatches(desktopTaskShortenedNeedle("游戏开发进度"), weather) {
		t.Fatal("another task matched")
	}
	// A task that really is called 项目进度 is found by its full name, and
	// the shortened name must not pull in a different task.
	if got := desktopTaskShortenedNeedle("项目进度怎么样了"); got != "项目" {
		t.Fatalf("shortened = %q", got)
	}
	if !desktopTaskMatches("项目进度怎么样了", "项目进度") {
		t.Fatal("the full name must still match")
	}
	if desktopTaskMatches("项目进度怎么样了", "项目计划") {
		t.Fatal("a shortened name matched a different task")
	}
	// The pieces of a Chinese name may sit apart in the task text.
	if !desktopTaskNeedleMatches("游戏开发", game) {
		t.Fatal("the pieces of the name were not looked for")
	}
	if desktopTaskNeedleMatches("游戏开发", weather) {
		t.Fatal("an unrelated task matched")
	}
}
