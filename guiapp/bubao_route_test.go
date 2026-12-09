package guiapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBubaoInspectFilesReadsTextAndUsesPrefilledDigest(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(path, []byte("# 报错\n登录空指针"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	got := app.BubaoInspectFiles(BubaoInspectRequest{Files: []BubaoRouteFile{
		{Name: "notes.md", Path: path, Kind: "document"},
	}})
	if len(got) != 1 {
		t.Fatalf("digests = %d", len(got))
	}
	if got[0].Kind != "text" || !strings.Contains(got[0].Text, "登录空指针") || got[0].Error != "" {
		t.Fatalf("text digest = %+v", got[0])
	}

	// The workbench may already hold the digest; a missing file must not
	// erase it.
	missing := filepath.Join(dir, "gone.md")
	got = app.BubaoInspectFiles(BubaoInspectRequest{Files: []BubaoRouteFile{
		{Name: "gone.md", Path: missing, Text: "已经识别过的正文"},
	}})
	if got[0].Text != "已经识别过的正文" || got[0].Error != "" {
		t.Fatalf("prefilled digest = %+v", got[0])
	}

	blank := app.BubaoInspectFiles(BubaoInspectRequest{Files: []BubaoRouteFile{
		{Name: "gone.md", Path: missing},
	}})
	if blank[0].Error == "" {
		t.Fatalf("missing file must carry an error: %+v", blank[0])
	}
}

func TestParseBubaoRouteReplyNormalizesAliases(t *testing.T) {
	raw := "```json\n{\"place\":\"云上\",\"mode\":\"编程\",\"mbot_action\":\"新建\",\"confidence\":\"0.9\",\"reason\":\"ok\"}\n```"
	parsed, ok := parseBubaoRouteReply(raw)
	if !ok {
		t.Fatal("route reply was rejected")
	}
	if parsed.Place != "cloud" || parsed.Mode != "coding" || parsed.MBotAction != "create" {
		t.Fatalf("parsed = %+v", parsed)
	}
	if got := bubaoRouteConfidence(parsed.Confidence); got != 0.9 {
		t.Fatalf("confidence = %v", got)
	}
	if _, ok := parseBubaoRouteReply(`{"place":"moon"}`); ok {
		t.Fatal("an unknown place must be rejected")
	}
}

func TestBubaoExplicitMBotCreateDoesNotMistakeANewTaskForANewBot(t *testing.T) {
	if !bubaoExplicitMBotCreate("创建一个小助 mbot") {
		t.Fatal("a named create must be a new bot")
	}
	if bubaoExplicitMBotCreate("新建一个任务让 mbot 去做") {
		t.Fatal("a new task for an existing bot is not a new bot")
	}
	if !bubaoExplicitMBotCreate("create a new bot for the task") {
		t.Fatal("an explicit English create must be a new bot")
	}
	if bubaoExplicitMBotCreate("create a new task for the bot") {
		t.Fatal("a new task for an existing bot is not a new bot")
	}
}

func TestBubaoHostRouteKeepsQueriesLocal(t *testing.T) {
	inv := bubaoRouteInventory{
		bots: []DesktopBotInfo{
			{ID: "b1", Title: "小助"},
			{ID: "b2", Title: "阿福"},
		},
		grants: []RemoteControlGrant{{
			ID: "g1", MachineName: "家里的电脑", Status: "active", Permission: "operate", Online: true,
		}},
		agents:     []CloudAgentRow{{ID: "a1", Name: "云A", Kind: "session", Status: "running"}},
		cloudReady: true,
	}
	cases := []struct {
		text  string
		place string
	}{
		{"帮我看一下 mbot", "local"},
		{"看看云端 Agent 的状态", "local"},
		{"看看远程电脑的状态", "local"},
		{"在云端跑这个任务", "cloud"},
		{"在远程电脑上跑这个任务", "remote"},
		{"让 MBot 去做", "mbot"},
		{"创建一个小助 MBot", "mbot"},
	}
	for _, tc := range cases {
		got := bubaoHostRoute(BubaoIntentRequest{Text: tc.text, HostMode: "chat"}, "", inv)
		if got.Place != tc.place {
			t.Fatalf("%q -> %s, want %s (%+v)", tc.text, got.Place, tc.place, got)
		}
	}
}

func TestBubaoTextAllowsPlaceRequiresTheOperatorsCue(t *testing.T) {
	if bubaoTextAllowsPlace("整理这张发票", "cloud") {
		t.Fatal("a document's words must not choose the cloud")
	}
	if bubaoTextAllowsPlace("整理这张发票", "mbot") {
		t.Fatal("a document's words must not choose an MBot")
	}
	if !bubaoTextAllowsPlace("在云端跑这个任务", "cloud") {
		t.Fatal("the operator's own cloud cue must be accepted")
	}
	if !bubaoTextAllowsPlace("让 MBot 去做", "mbot") {
		t.Fatal("the operator's own MBot cue must be accepted")
	}
	if !bubaoTextAllowsPlace("run it in the cloud", "cloud") {
		t.Fatal("the English cloud cue must be accepted")
	}
	if !bubaoTextAllowsPlace("run it on my other machine", "remote") {
		t.Fatal("the English remote cue must be accepted")
	}
}

func TestBubaoExtractRejectsUnsupportedImageFormat(t *testing.T) {
	for _, ext := range []string{".bmp", ".webp", ".gif"} {
		if _, _, _, err := bubaoExtractFileText(nil, "C:/tmp/shot"+ext, "image"); err == nil || !strings.Contains(err.Error(), "png/jpg") {
			t.Fatalf("%s error = %v", ext, err)
		}
	}
}

func TestBubaoFinalizeCloudReusesOnlyTheAgentTheOperatorNamed(t *testing.T) {
	inv := bubaoRouteInventory{
		cloudReady: true,
		agents: []CloudAgentRow{
			{ID: "a-weather", Name: "北京天气，生成pdf", Kind: "coding", Status: "running"},
			{ID: "a-report", Name: "周报整理", Kind: "coding", Status: "idle"},
			{ID: "a-chat", Name: "天气问答", Kind: "session", Status: "idle"},
		},
	}
	// 2026-12-07 incident: 「在云端开发一个c++贪吃蛇游戏」 was sent into the
	// running 「北京天气，生成pdf」 agent. A new task must create its own
	// agent even when the route model names one — the operator never did.
	got := bubaoFinalizeCloud(
		BubaoIntentResult{Place: "cloud", Mode: "coding", CloudAgentName: "北京天气，生成pdf"},
		inv,
		"在云端开发一个c++贪吃蛇游戏。",
	)
	if got.CloudAgentID != "" || got.CloudAgentName != "" {
		t.Fatalf("unnamed agent must create a new one: %+v", got)
	}
	// Naming the agent's own title is the reuse signal.
	got = bubaoFinalizeCloud(
		BubaoIntentResult{Place: "cloud", Mode: "coding"},
		inv,
		"在云端用「周报整理」把这个也跑一遍",
	)
	if got.CloudAgentID != "a-report" || got.CloudAgentName != "周报整理" {
		t.Fatalf("named reuse = %+v", got)
	}
	// A named agent of the wrong kind is still not a target.
	got = bubaoFinalizeCloud(
		BubaoIntentResult{Place: "cloud", Mode: "coding"},
		inv,
		"在云端用「天气问答」改这个程序",
	)
	if got.CloudAgentID != "" {
		t.Fatalf("wrong-kind reuse = %+v", got)
	}
	// A row without an id cannot be a reuse target: the dispatch would create
	// a new agent while the confirm named the old one.
	inv.agents = append(inv.agents, CloudAgentRow{Name: "无编号", Kind: "coding", Status: "idle"})
	got = bubaoFinalizeCloud(
		BubaoIntentResult{Place: "cloud", Mode: "coding"},
		inv,
		"在云端用「无编号」跑一下",
	)
	if got.CloudAgentID != "" || got.CloudAgentName != "" {
		t.Fatalf("id-less reuse = %+v", got)
	}
	// Two agents can share a prefix; the longer (more specific) name wins even
	// when the shorter one comes first in the inventory.
	inv.agents = []CloudAgentRow{
		{ID: "a-short", Name: "周报", Kind: "coding", Status: "idle"},
		{ID: "a-long", Name: "周报整理", Kind: "coding", Status: "idle"},
	}
	got = bubaoFinalizeCloud(
		BubaoIntentResult{Place: "cloud", Mode: "coding"},
		inv,
		"在云端用「周报整理」跑一遍",
	)
	if got.CloudAgentID != "a-long" {
		t.Fatalf("most specific name = %+v", got)
	}
}

func TestBubaoFinalizeCloudDistinguishesListFailure(t *testing.T) {
	got := bubaoFinalizeRoute(BubaoIntentResult{Place: "cloud"}, BubaoIntentRequest{}, bubaoRouteInventory{
		cloudReady: false,
		agentsErr:  errors.New("hub down"),
	})
	if got.Question != bubaoQuestionCloudListFailed {
		t.Fatalf("list failure question = %q (%+v)", got.Question, got)
	}
	got = bubaoFinalizeRoute(BubaoIntentResult{Place: "cloud"}, BubaoIntentRequest{}, bubaoRouteInventory{})
	if got.Question != bubaoQuestionCloudUnavailable {
		t.Fatalf("unavailable question = %q (%+v)", got.Question, got)
	}
}

func TestBubaoFinalizeRemoteDistinguishesListFailure(t *testing.T) {
	got := bubaoFinalizeRoute(BubaoIntentResult{Place: "remote"}, BubaoIntentRequest{}, bubaoRouteInventory{
		grantsErr: errors.New("hub down"),
	})
	if got.Question != bubaoQuestionRemoteListFailed {
		t.Fatalf("list failure question = %q (%+v)", got.Question, got)
	}
}

func TestBubaoFinalizeMBotDoesNotInventAName(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{{ID: "b1", Title: "小助"}}}
	got := bubaoFinalizeRoute(
		BubaoIntentResult{Place: "mbot", MBotAction: "create", MBotName: "模型编的"},
		BubaoIntentRequest{Text: "创建一个 MBot"},
		inv,
	)
	if got.MBotAction != "create" || got.MBotName != "布宝助手" {
		t.Fatalf("invented name = %+v", got)
	}
}

func TestBubaoFinalizeMBotKeepsTheNameTheOperatorSaid(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{{ID: "b1", Title: "小助"}}}
	got := bubaoFinalizeRoute(
		BubaoIntentResult{Place: "mbot", MBotAction: "create", MBotName: "模型编的"},
		BubaoIntentRequest{Text: "创建一个 MBot 叫小助"},
		inv,
	)
	if got.MBotAction != "create" || got.MBotName != "小助" {
		t.Fatalf("operator's name = %+v", got)
	}
}

func TestBubaoFinalizeMBotAsksOnAmbiguousDescription(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{
		{ID: "b1", Title: "小助", Description: "整理资料"},
		{ID: "b2", Title: "阿福", Description: "整理资料和报表"},
	}}
	got := bubaoFinalizeRoute(
		BubaoIntentResult{Place: "mbot", MBotAction: "reuse", MBotName: "整理资料"},
		BubaoIntentRequest{Text: "交给整理资料"},
		inv,
	)
	if got.MBotAction != "ask" || got.Question != bubaoQuestionMBotChoose || len(got.MBotCandidates) != 2 {
		t.Fatalf("ambiguous description = %+v", got)
	}
}

func TestBubaoFinalizeMBotAsksWhenUnnamed(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{
		{ID: "b1", Title: "小助"},
		{ID: "b2", Title: "阿福"},
	}}
	got := bubaoFinalizeRoute(BubaoIntentResult{Place: "mbot", MBotAction: "reuse"}, BubaoIntentRequest{}, inv)
	if got.MBotAction != "ask" || got.Question != bubaoQuestionMBotChoose {
		t.Fatalf("unnamed reuse = %+v", got)
	}
	if len(got.MBotCandidates) != 2 || got.MBotTotal != 2 {
		t.Fatalf("candidates = %+v total=%d", got.MBotCandidates, got.MBotTotal)
	}
}

func TestBubaoFinalizeMBotReusesNamed(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{{ID: "b1", Title: "小助"}}}
	got := bubaoFinalizeRoute(
		BubaoIntentResult{Place: "mbot", MBotAction: "reuse", MBotName: "小助"},
		BubaoIntentRequest{Text: "交给小助"},
		inv,
	)
	if got.MBotAction != "reuse" || got.MBotID != "b1" || got.MBotName != "小助" {
		t.Fatalf("named reuse = %+v", got)
	}
}

func TestBubaoFinalizeMBotCreatesNamedWhenMissing(t *testing.T) {
	inv := bubaoRouteInventory{bots: []DesktopBotInfo{{ID: "b1", Title: "小助"}}}
	got := bubaoFinalizeRoute(
		BubaoIntentResult{Place: "mbot", MBotAction: "reuse", MBotName: "新助手"},
		BubaoIntentRequest{Text: "让新助手做"},
		inv,
	)
	if got.MBotAction != "create" || got.MBotName != "新助手" || got.MBotID != "" {
		t.Fatalf("missing named bot = %+v", got)
	}
}

func TestBubaoFinalizeRemotePicksTheOnlyGrant(t *testing.T) {
	inv := bubaoRouteInventory{grants: []RemoteControlGrant{{
		ID: "g1", MachineName: "家里的电脑", Status: "active", Permission: "operate", Online: true,
	}}}
	got := bubaoFinalizeRoute(BubaoIntentResult{Place: "remote"}, BubaoIntentRequest{}, inv)
	if got.RemoteGrantID != "g1" || got.RemoteMachine != "家里的电脑" || got.Question != "" {
		t.Fatalf("single grant = %+v", got)
	}
}

func TestBubaoFinalizeRemoteAsksWhenMultiple(t *testing.T) {
	inv := bubaoRouteInventory{grants: []RemoteControlGrant{
		{ID: "g1", MachineName: "电脑一", Status: "active", Permission: "operate", Online: true},
		{ID: "g2", MachineName: "电脑二", Status: "active", Permission: "operate", Online: true},
	}}
	got := bubaoFinalizeRoute(BubaoIntentResult{Place: "remote"}, BubaoIntentRequest{}, inv)
	if got.Question != bubaoQuestionRemoteMultiple || got.RemoteGrantID != "" || len(got.RemoteCandidates) != 2 {
		t.Fatalf("multiple grants = %+v", got)
	}
}

func TestBubaoRouteKeepsAnUnnamedCloudTaskOnANewAgent(t *testing.T) {
	prevAsk := bubaoRouteAskLLM
	prevMode := bubaoModeForFn
	prevInv := bubaoLoadInventoryFn
	t.Cleanup(func() {
		bubaoRouteAskLLM = prevAsk
		bubaoModeForFn = prevMode
		bubaoLoadInventoryFn = prevInv
	})
	inv := bubaoRouteInventory{
		agents:     []CloudAgentRow{{ID: "a1", Name: "云A", Kind: "session", Status: "running"}},
		cloudReady: true,
	}
	bubaoLoadInventoryFn = func(a *App, text, digest string) bubaoRouteInventory { return inv }
	bubaoModeForFn = func(a *App, text, digest string) string {
		t.Fatal("the mode model must not run when the route model already returned a mode")
		return ""
	}
	bubaoRouteAskLLM = func(ctx context.Context, a *App, req BubaoIntentRequest, digest string, got bubaoRouteInventory) (string, error) {
		return `{"place":"cloud","mode":"coding","confidence":0.9,"reason":"cloud work"}`, nil
	}
	got := (&App{}).BubaoAnalyzeIntent(BubaoIntentRequest{
		Text:     "在云端把这个 bug 修了",
		HostKind: "create_task",
		HostMode: "chat",
	})
	// The route model never names an agent here, and the operator did not
	// either: the work goes to a NEW agent, not to 云A's workspace.
	if got.Place != "cloud" || got.CloudAgentID != "" || got.CloudAgentName != "" {
		t.Fatalf("cloud route = %+v", got)
	}
	if got.Mode != "coding" || got.Source != "model" {
		t.Fatalf("mode/source = %+v", got)
	}
}

func TestBubaoRouteReusesTheCloudAgentTheOperatorNamed(t *testing.T) {
	prevAsk := bubaoRouteAskLLM
	prevMode := bubaoModeForFn
	prevInv := bubaoLoadInventoryFn
	t.Cleanup(func() {
		bubaoRouteAskLLM = prevAsk
		bubaoModeForFn = prevMode
		bubaoLoadInventoryFn = prevInv
	})
	inv := bubaoRouteInventory{
		agents:     []CloudAgentRow{{ID: "a1", Name: "云A", Kind: "coding", Status: "running"}},
		cloudReady: true,
	}
	bubaoLoadInventoryFn = func(a *App, text, digest string) bubaoRouteInventory { return inv }
	bubaoModeForFn = func(a *App, text, digest string) string { return "" }
	bubaoRouteAskLLM = func(ctx context.Context, a *App, req BubaoIntentRequest, digest string, got bubaoRouteInventory) (string, error) {
		return `{"place":"cloud","mode":"coding","cloud_agent":"云A","confidence":0.9}`, nil
	}
	got := (&App{}).BubaoAnalyzeIntent(BubaoIntentRequest{
		Text:     "在云端用云A把这个 bug 修了",
		HostKind: "create_task",
		HostMode: "chat",
	})
	if got.CloudAgentID != "a1" || got.CloudAgentName != "云A" {
		t.Fatalf("named reuse = %+v", got)
	}
}

func TestBubaoHostRouteReusesTheCloudAgentNamedInText(t *testing.T) {
	inv := bubaoRouteInventory{
		agents:     []CloudAgentRow{{ID: "a1", Name: "云A", Kind: "session", Status: "running"}},
		cloudReady: true,
	}
	req := BubaoIntentRequest{Text: "在云端用云A跑这个", HostMode: "chat"}
	got := bubaoFinalizeRoute(bubaoHostRoute(req, "", inv), req, inv)
	if got.Place != "cloud" || got.CloudAgentID != "a1" || got.CloudAgentName != "云A" {
		t.Fatalf("host named reuse = %+v", got)
	}
	req = BubaoIntentRequest{Text: "在云端跑这个", HostMode: "chat"}
	got = bubaoFinalizeRoute(bubaoHostRoute(req, "", inv), req, inv)
	if got.Place != "cloud" || got.CloudAgentID != "" {
		t.Fatalf("host unnamed must create a new one = %+v", got)
	}
}

func TestBubaoNamedTargetsPreferTheLongestName(t *testing.T) {
	bots := []DesktopBotInfo{{ID: "b1", Title: "小助"}, {ID: "b2", Title: "小助理"}}
	if bot, ok := bubaoNamedBotInText("让小助理整理", bots); !ok || bot.ID != "b2" {
		t.Fatalf("bot longest name = %+v ok=%v", bot, ok)
	}
	grants := []RemoteControlGrant{
		{ID: "g1", MachineName: "办公室"},
		{ID: "g2", MachineName: "办公室电脑"},
	}
	if grant, ok := bubaoNamedRemoteInText("用办公室电脑跑", grants); !ok || grant.ID != "g2" {
		t.Fatalf("remote longest name = %+v ok=%v", grant, ok)
	}
	agents := []CloudAgentRow{
		{ID: "a1", Name: "周报"},
		{ID: "a2", Name: "周报整理"},
	}
	if agent, ok := bubaoNamedCloudAgentInText("在云端用周报整理跑", agents); !ok || agent.ID != "a2" {
		t.Fatalf("cloud longest name = %+v ok=%v", agent, ok)
	}
}

func TestBubaoRouteFallsBackWhenModelIsUnsure(t *testing.T) {
	prevAsk := bubaoRouteAskLLM
	prevMode := bubaoModeForFn
	prevInv := bubaoLoadInventoryFn
	t.Cleanup(func() {
		bubaoRouteAskLLM = prevAsk
		bubaoModeForFn = prevMode
		bubaoLoadInventoryFn = prevInv
	})
	bubaoLoadInventoryFn = func(a *App, text, digest string) bubaoRouteInventory {
		return bubaoRouteInventory{cloudReady: true}
	}
	bubaoModeForFn = func(a *App, text, digest string) string { return "" }
	bubaoRouteAskLLM = func(ctx context.Context, a *App, req BubaoIntentRequest, digest string, inv bubaoRouteInventory) (string, error) {
		return `{"place":"mbot","mode":"chat","confidence":0.2}`, nil
	}
	got := (&App{}).BubaoAnalyzeIntent(BubaoIntentRequest{
		Text:     "在云端跑这个",
		HostKind: "create_task",
		HostMode: "chat",
	})
	if got.Place != "cloud" || got.Source != "host" {
		t.Fatalf("low-confidence model must fall back to the host: %+v", got)
	}
}

// 管理类问句不进路由：布宝自己数板面回答，不建任务。
//
// 后端只对「真的要开一件事」的 kind 调路由模型；件数问句（status_census）、
// 状态问句（status_query）和清单问句（status_list）都由工作台自己回答。
func TestBubaoKindOpensTaskKeepsCensusAndStatusTurnsOut(t *testing.T) {
	for _, kind := range []string{"status_census", "status_query", "status_list", "delete", "secret", "pause", "command", "resume", "improve", "config", "schedule", "spend"} {
		if bubaoKindOpensTask(kind) {
			t.Fatalf("kind %q must not open a task", kind)
		}
	}
	for _, kind := range []string{"", "create_task", "manage_local", "manage_cloud", "manage_mbot", "deploy"} {
		if !bubaoKindOpensTask(kind) {
			t.Fatalf("kind %q must open a task", kind)
		}
	}
}