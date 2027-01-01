package guiapp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
)

// 布宝的配置全量管理、运维执行循环与异常台账。
//
// 这些测试钉住的机制：
//   - 配置字段来自 Schema（所有字段可见、可写性与密钥有标记）；
//   - 配置读完脱敏；写后读回核对，不对就改回去并记异常；
//   - 密钥类配置改动过确认门；
//   - 运维循环只执行登记过的动作、有界、模型自己写的 confirm 不算数；
//   - 确认门停下 → 用户点头后执行一次；
//   - 异常台账落盘、去重、可解决。

// newBubaoOpsTestApp 造一个落在临时 home 的 App：模型与配置都不碰真实用户目录。
func newBubaoOpsTestApp(t *testing.T) *App {
	t.Helper()
	tmpHome := t.TempDir()
	t.Setenv("USERPROFILE", tmpHome)
	t.Setenv("HOME", tmpHome)
	return &App{testHomeDir: tmpHome}
}

// stubBubaoOpsLLM 把运维循环的模型配置与模型调用替成脚本。
func stubBubaoOpsLLM(t *testing.T, replies []string) {
	t.Helper()
	origConfig := bubaoOpsLLMConfigFn
	origAsk := bubaoOpsAskLLM
	calls := 0
	t.Cleanup(func() {
		bubaoOpsLLMConfigFn = origConfig
		bubaoOpsAskLLM = origAsk
	})
	bubaoOpsLLMConfigFn = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://test.local/v1", Model: "test-model"}, true
	}
	bubaoOpsAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}) (string, error) {
		idx := calls
		calls++
		if idx >= len(replies) {
			return `{"handled":true,"reply":"做完了。","actions":[]}`, nil
		}
		return replies[idx], nil
	}
}

func bubaoOpsLastUserMessage(messages []interface{}) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if m, ok := messages[i].(map[string]string); ok && m["role"] == "user" {
			return m["content"]
		}
	}
	return ""
}

func TestBubaoDataConfigSchemaListsAllFieldsWithPatchabilityAndSecrets(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	out, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "config.schema"})
	if err != nil {
		t.Fatalf("config.schema error = %v", err)
	}
	items, ok := out["items"].([]map[string]interface{})
	if !ok || len(items) == 0 {
		t.Fatalf("config.schema items = %#v", out["items"])
	}
	byKey := map[string]map[string]interface{}{}
	for _, item := range items {
		key, _ := item["key"].(string)
		byKey[key] = item
	}
	if item := byKey["hide_startup_popup"]; item == nil {
		t.Fatalf("hide_startup_popup missing from schema")
	} else if patchable, _ := item["patchable"].(bool); !patchable {
		t.Fatalf("hide_startup_popup should be patchable: %#v", item)
	}
	if item := byKey["data_dir"]; item == nil {
		t.Fatalf("data_dir missing from schema")
	} else if patchable, _ := item["patchable"].(bool); patchable {
		t.Fatalf("data_dir must not be patchable: %#v", item)
	}
	if item := byKey["telegram_bot_token"]; item == nil {
		t.Fatalf("telegram_bot_token missing from schema")
	} else if secret, _ := item["secret"].(bool); !secret {
		t.Fatalf("telegram_bot_token should be marked secret: %#v", item)
	}
	if item := byKey["language"]; item == nil {
		t.Fatalf("language missing from schema")
	} else if tab, _ := item["tab"].(string); tab != "general" {
		t.Fatalf("language tab = %q, want general", tab)
	}
}

func TestBubaoDataConfigReadRedactsSecretsAndFiltersByQuery(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	if _, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action:  "config.patch",
		Fields:  map[string]interface{}{"telegram_bot_token": "secret-token-1"},
		Confirm: true,
	}); err != nil {
		t.Fatalf("seed secret patch error = %v", err)
	}
	out, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "config.read", Query: "telegram_bot_token"})
	if err != nil {
		t.Fatalf("config.read error = %v", err)
	}
	cfg, _ := out["config"].(map[string]interface{})
	if len(cfg) != 1 {
		t.Fatalf("query should keep one key, got %#v", cfg)
	}
	if got, _ := cfg["telegram_bot_token"].(string); got != "***" {
		t.Fatalf("secret read back = %q, want ***", got)
	}
	if strings.Contains(string(mustJSON(t, out)), "secret-token-1") {
		t.Fatalf("config.read leaked secret value")
	}
}

func TestBubaoDataConfigPatchSecretRequiresConfirm(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	_, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "config.patch",
		Fields: map[string]interface{}{"telegram_bot_token": "tok-without-confirm"},
	})
	if err == nil || !strings.Contains(err.Error(), "确认") {
		t.Fatalf("secret config patch without confirm err = %v, want confirmation error", err)
	}
	cfg, _ := app.LoadConfig()
	if cfg.TelegramBotToken == "tok-without-confirm" {
		t.Fatalf("secret was written without confirmation")
	}
}

func TestBubaoDataConfigPatchGenericSchemaFieldAndReadback(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	res, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "config.patch",
		Fields: map[string]interface{}{"hide_startup_popup": true},
	})
	if err != nil {
		t.Fatalf("config.patch generic field error = %v", err)
	}
	if res.Changed["hide_startup_popup"] != true {
		t.Fatalf("changed = %#v", res.Changed)
	}
	cfg, err := app.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig error = %v", err)
	}
	if !cfg.HideStartupPopup {
		t.Fatalf("hide_startup_popup did not persist")
	}
}

func TestBubaoDataConfigPatchReadbackMismatchRollsBackAndRecordsIncident(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	orig := bubaoConfigPatchApplyFn
	t.Cleanup(func() { bubaoConfigPatchApplyFn = orig })
	// 模拟「接口说写成功了，实际没改」：读回校验必须发现并回报。
	bubaoConfigPatchApplyFn = func(a *App, fields map[string]interface{}) (corelib.AppConfig, error) {
		return corelib.AppConfig{}, nil
	}
	_, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "config.patch",
		Fields: map[string]interface{}{"hide_startup_popup": true},
	})
	if err == nil {
		t.Fatalf("readback mismatch was reported as success")
	}
	if !strings.Contains(err.Error(), "读回来") {
		t.Fatalf("error does not explain readback mismatch: %v", err)
	}
	items := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10)
	if len(items) != 1 || items[0].Kind != bubaoConfigPatchIncidentKind {
		t.Fatalf("incident not recorded: %#v", items)
	}
	if items[0].Target != "hide_startup_popup" {
		t.Fatalf("incident target = %q", items[0].Target)
	}
}

func TestBubaoOpsTurnRunsReadPatchThenFinalReply(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	replies := []string{
		`{"handled":true,"reply":"我先看看当前设置","actions":[{"mode":"read","action":"config.read","query":"hide_startup_popup"}]}`,
		`{"handled":true,"reply":"","actions":[{"mode":"write","action":"config.patch","fields":{"hide_startup_popup":true}}]}`,
		`{"handled":true,"reply":"设置改好了，启动弹窗以后不再出现。","actions":[]}`,
	}
	origConfig := bubaoOpsLLMConfigFn
	origAsk := bubaoOpsAskLLM
	t.Cleanup(func() {
		bubaoOpsLLMConfigFn = origConfig
		bubaoOpsAskLLM = origAsk
	})
	calls := 0
	bubaoOpsLLMConfigFn = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://test.local/v1", Model: "test-model"}, true
	}
	bubaoOpsAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}) (string, error) {
		if calls == 0 {
			sys, _ := messages[0].(map[string]string)
			if !strings.Contains(sys["content"], "config.patch") || !strings.Contains(sys["content"], "incident.list") {
				t.Fatalf("system prompt does not carry the catalog: %s", sys["content"])
			}
		}
		if calls == 2 {
			if last := bubaoOpsLastUserMessage(messages); !strings.Contains(last, "动作执行结果") {
				t.Fatalf("observations were not fed back: %q", last)
			}
		}
		reply := replies[calls]
		calls++
		return reply, nil
	}
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把启动弹窗关掉", Lang: "zh"})
	if !res.Handled || res.Status != bubaoOpsStatusDone {
		t.Fatalf("ops result = %#v", res)
	}
	if !strings.Contains(res.Reply, "设置改好了") {
		t.Fatalf("reply = %q", res.Reply)
	}
	if len(res.Steps) != 2 || !res.Steps[0].OK || !res.Steps[1].OK {
		t.Fatalf("steps = %#v", res.Steps)
	}
	cfg, _ := app.LoadConfig()
	if !cfg.HideStartupPopup {
		t.Fatalf("config was not changed by the ops turn")
	}
}

func TestBubaoOpsTurnStopsAtConfirmGateThenExecutesOnce(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	origConfig := bubaoOpsLLMConfigFn
	origAsk := bubaoOpsAskLLM
	t.Cleanup(func() {
		bubaoOpsLLMConfigFn = origConfig
		bubaoOpsAskLLM = origAsk
	})
	bubaoOpsLLMConfigFn = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
		return corelib.MaclawLLMConfig{URL: "http://test.local/v1", Model: "test-model"}, true
	}
	// 模型自己写 confirm:true 也不算数：密钥改动仍然要停下来问人。
	bubaoOpsAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}) (string, error) {
		return `{"handled":true,"reply":"我要改一下机器人令牌","actions":[{"action":"config.patch","confirm":true,"fields":{"telegram_bot_token":"tok-after-confirm"}}]}`, nil
	}
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把机器人令牌换成新的"})
	if res.Status != bubaoOpsStatusNeedsConfirm || res.PendingToken == "" {
		t.Fatalf("ops result = %#v", res)
	}
	if len(res.Steps) != 0 {
		t.Fatalf("risky action ran before confirmation: %#v", res.Steps)
	}
	cfg, _ := app.LoadConfig()
	if cfg.TelegramBotToken == "tok-after-confirm" {
		t.Fatalf("secret was written before confirmation")
	}
	done := app.BubaoOpsConfirm(res.PendingToken)
	if done.Status != bubaoOpsStatusDone || !strings.Contains(done.Reply, "照你点头的办了") {
		t.Fatalf("confirm result = %#v", done)
	}
	cfg, _ = app.LoadConfig()
	if cfg.TelegramBotToken != "tok-after-confirm" {
		t.Fatalf("secret was not written after confirmation: %q", cfg.TelegramBotToken)
	}
	again := app.BubaoOpsConfirm(res.PendingToken)
	if again.Status != bubaoOpsStatusFailed {
		t.Fatalf("token was reusable: %#v", again)
	}
}

func TestBubaoOpsTurnNotHandledWhenModelUnavailableOrDeclines(t *testing.T) {
	t.Run("declines", func(t *testing.T) {
		app := newBubaoOpsTestApp(t)
		stubBubaoOpsLLM(t, []string{`{"handled":false,"reply":"","actions":[]}`})
		res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "帮我写一个网站"})
		if res.Handled || res.Status != bubaoOpsStatusNotHandled {
			t.Fatalf("ops result = %#v, want not_handled", res)
		}
	})
	t.Run("model error", func(t *testing.T) {
		app := newBubaoOpsTestApp(t)
		origConfig := bubaoOpsLLMConfigFn
		origAsk := bubaoOpsAskLLM
		t.Cleanup(func() {
			bubaoOpsLLMConfigFn = origConfig
			bubaoOpsAskLLM = origAsk
		})
		bubaoOpsLLMConfigFn = func(a *App, availability string) (corelib.MaclawLLMConfig, bool) {
			return corelib.MaclawLLMConfig{URL: "http://test.local/v1", Model: "test-model"}, true
		}
		bubaoOpsAskLLM = func(ctx context.Context, a *App, cfg corelib.MaclawLLMConfig, messages []interface{}) (string, error) {
			return "", context.DeadlineExceeded
		}
		res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "改一下字体"})
		if res.Handled || res.Status != bubaoOpsStatusNotHandled {
			t.Fatalf("ops result = %#v, want not_handled", res)
		}
	})
}

func TestBubaoOpsTurnRejectsUnregisteredActionAndRecordsIncident(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	replies := []string{
		`{"handled":true,"reply":"","actions":[{"action":"task.explode","id":"x"}]}`,
		`{"handled":true,"reply":"这个动作我做不了。","actions":[]}`,
	}
	stubBubaoOpsLLM(t, replies)
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "炸掉这个任务"})
	if res.Status != bubaoOpsStatusDone {
		t.Fatalf("ops result = %#v", res)
	}
	if len(res.Steps) != 1 || res.Steps[0].OK {
		t.Fatalf("unregistered action should fail: %#v", res.Steps)
	}
	if !strings.Contains(res.Steps[0].Error, "不认识") {
		t.Fatalf("step error = %q", res.Steps[0].Error)
	}
	items := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10)
	if len(items) != 1 || items[0].Kind != bubaoOpsIncidentActionFailed {
		t.Fatalf("incident = %#v", items)
	}
}

func TestBubaoIncidentLedgerPersistsDedupesAndResolves(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	app.bubaoIncidentRecord("task_failed", "D:/tasks/one", "任务没跑成", "编译失败")
	app.bubaoIncidentRecord("task_failed", "D:/tasks/one", "任务没跑成", "还是编译失败")
	items := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10)
	if len(items) != 1 {
		t.Fatalf("same incident should dedupe: %#v", items)
	}
	if items[0].Attempts != 2 || !strings.Contains(items[0].Detail, "还是编译失败") {
		t.Fatalf("incident not updated: %#v", items[0])
	}
	path := filepath.Join(app.GetDataDir(), "guiapp_aux_state.db")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("incident ledger not persisted at %s: %v", path, err)
	}
	// 数据面读得到、标得掉。
	read, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "incident.read", ID: items[0].ID})
	if err != nil || read["kind"] != "task_failed" {
		t.Fatalf("incident.read = %#v, err = %v", read, err)
	}
	list, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "incident.list", Query: "open"})
	if err != nil {
		t.Fatalf("incident.list error = %v", err)
	}
	if count, _ := list["count"].(int); count != 1 {
		t.Fatalf("incident.list count = %#v", list["count"])
	}
	if _, err := app.BubaoDataWrite(BubaoDataWriteRequest{Action: "incident.resolve", ID: items[0].ID}); err != nil {
		t.Fatalf("incident.resolve error = %v", err)
	}
	if open := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10); len(open) != 0 {
		t.Fatalf("open incidents after resolve = %#v", open)
	}
	resolved := app.bubaoIncidentList(bubaoIncidentStatusResolved, 10)
	if len(resolved) != 1 || resolved[0].ResolvedAt == "" {
		t.Fatalf("resolved incidents = %#v", resolved)
	}
}

func TestBubaoDataConfigPatchAcceptsNormalizedDuplicateListValues(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	// 后端会把列表去重、去前导点、转小写并排序：读回比较不能把这种归一化误判成没生效。
	res, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "config.patch",
		Fields: map[string]interface{}{"office_read_formats": []interface{}{".XLS", "doc", "xls"}},
	})
	if err != nil {
		t.Fatalf("normalized list patch error = %v", err)
	}
	if _, ok := res.Changed["office_read_formats"]; !ok {
		t.Fatalf("changed = %#v", res.Changed)
	}
	if open := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10); len(open) != 0 {
		t.Fatalf("normalization mismatch should not record incident: %#v", open)
	}
}

func TestBubaoOpsTurnRoundOneWithoutActionsIsNotHandled(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	// 第一轮没做任何动作却声称办好了：没有宿主执行过的事实，不能当成办完。
	stubBubaoOpsLLM(t, []string{`{"handled":true,"reply":"已经改好了。","actions":[]}`})
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把设置里的启动弹窗关掉"})
	if res.Handled || res.Status != bubaoOpsStatusNotHandled {
		t.Fatalf("ops result = %#v, want not_handled", res)
	}
}

func TestBubaoOpsTurnRoundTwoDeclinesAfterReadOnlyProbeReturnsNotHandled(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	// 第一轮只做了只读查询，第二轮明确返回 handled=false：应交回宿主创建新任务。
	stubBubaoOpsLLM(t, []string{
		`{"handled":true,"reply":"","actions":[{"action":"config.read","query":"check_update"}]}`,
		`{"handled":false,"reply":"开发贪吃蛇小游戏需要新开任务。","actions":[]}`,
	})
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "帮我开发个贪吃蛇小游戏?"})
	if res.Handled || res.Status != bubaoOpsStatusNotHandled {
		t.Fatalf("ops result = %#v, want not_handled", res)
	}
}

func TestBubaoOpsTurnRoundTwoDeclinesAfterWriteStaysHandled(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	// 已经执行过写动作后不能再交回宿主新建业务任务。
	stubBubaoOpsLLM(t, []string{
		`{"handled":true,"reply":"","actions":[{"action":"config.patch","fields":{"check_update_on_startup":false}}]}`,
		`{"handled":false,"reply":"已经改完。","actions":[]}`,
	})
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把启动检查关掉"})
	if !res.Handled || res.Status != bubaoOpsStatusDone {
		t.Fatalf("ops result = %#v, want handled done", res)
	}
}

func TestBubaoWatchEmitRecordsAndResolvesTaskIncident(t *testing.T) {
	app, _ := newBubaoTestApp(t)
	path := "D:/tasks/watch-incident"
	norm := normalizeProjectSessionPath(path)
	app.emitBubaoTaskStatus(mcpTaskView{ProjectPath: path, Name: "编译任务", Status: mcpStatusFailed, Error: "编译失败"}, bubaoReasonFailed, nil)
	items := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10)
	if len(items) != 1 || items[0].Kind != "task_failed" || items[0].Target != norm {
		t.Fatalf("incident after failed report = %#v", items)
	}
	// 接管是同一处失败的下一次上报：累加次数，不另开一条。
	app.emitBubaoTaskStatus(mcpTaskView{ProjectPath: path, Name: "编译任务", Status: mcpStatusFailed, Error: "编译失败"}, bubaoReasonTakeover, nil)
	items = app.bubaoIncidentList(bubaoIncidentStatusOpen, 10)
	if len(items) != 1 || items[0].Attempts != 2 {
		t.Fatalf("incident after takeover report = %#v", items)
	}
	// 任务后来跑成了：台账结案。
	app.emitBubaoTaskStatus(mcpTaskView{ProjectPath: path, Name: "编译任务", Status: mcpStatusCompleted, Text: "好了"}, bubaoReasonCompleted, nil)
	if open := app.bubaoIncidentList(bubaoIncidentStatusOpen, 10); len(open) != 0 {
		t.Fatalf("open incidents after completion = %#v", open)
	}
	resolved := app.bubaoIncidentList(bubaoIncidentStatusResolved, 10)
	if len(resolved) != 1 || resolved[0].ResolvedAt == "" {
		t.Fatalf("resolved incidents = %#v", resolved)
	}
}
func TestBubaoDataConfigSchemaDeniesStructuredFieldsWithoutExplicitHandler(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	out, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "config.schema"})
	if err != nil {
		t.Fatalf("config.schema error = %v", err)
	}
	items, _ := out["items"].([]map[string]interface{})
	byKey := map[string]map[string]interface{}{}
	for _, item := range items {
		key, _ := item["key"].(string)
		byKey[key] = item
	}
	// 结构化字段没有显式 PatchConfigFields 分支时，通用写入一律拒绝：
	// 它们有各自的后端保存入口，不能被整块 JSON 绕过。
	for _, key := range []string{
		"database_profiles", "mailbox_accounts", "mailbox_signatures",
		"maclaw_llm_providers", "maclaw_llm_profiles", "ssh_hosts",
		"mcp_servers", "local_mcp_servers", "web_search_providers",
		"skill_hub_urls", "desktop_bot_llm_accounts", "nl_skills",
		"hub_role_models", "maclaw_hub_bot_roles",
	} {
		item := byKey[key]
		if item == nil {
			t.Fatalf("%s missing from schema", key)
		}
		if patchable, _ := item["patchable"].(bool); patchable {
			t.Fatalf("%s must not be generically patchable: %#v", key, item)
		}
	}
	// 有显式分支的结构化字段仍在 Schema 里标成可改。
	if item := byKey["office_read_formats"]; item == nil {
		t.Fatalf("office_read_formats missing from schema")
	} else if patchable, _ := item["patchable"].(bool); !patchable {
		t.Fatalf("office_read_formats should stay patchable: %#v", item)
	}
	// 写入入口本身也必须拒绝，而不是只在字段表上标红。
	_, err = app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "config.patch",
		Fields: map[string]interface{}{"mcp_servers": []interface{}{}},
	})
	if err == nil || !strings.Contains(err.Error(), "unsupported config patch field") {
		t.Fatalf("structured config patch err = %v, want unsupported config patch field", err)
	}
}

func TestBubaoDataRedactConfigRedactsNestedCredentials(t *testing.T) {
	cfg := map[string]interface{}{
		"mcp_servers": []interface{}{
			map[string]interface{}{
				"name": "weather",
				"headers": map[string]interface{}{
					"Authorization": "Bearer header-secret",
					"X-Title":       "demo",
					"Empty":         "",
				},
				"env": map[string]interface{}{"API_KEY": "env-secret"},
				"url": "https://user:pass@example.com/api?x=1",
			},
		},
		"acp_agent_env":      "GEMINI_API_KEY=acp-secret",
		"telegram_bot_token": "bot-secret",
		"language":           "zh",
	}
	bubaoDataRedactConfigMap(cfg)
	raw := string(mustJSON(t, cfg))
	for _, leaked := range []string{"header-secret", "env-secret", "user:pass", "acp-secret", "bot-secret"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("redaction leaked %q: %s", leaked, raw)
		}
	}
	if !strings.Contains(raw, "redacted@example.com") {
		t.Fatalf("url credentials were not redacted: %s", raw)
	}
	if !strings.Contains(raw, `"language":"zh"`) {
		t.Fatalf("non-secret field was changed: %s", raw)
	}
}

func TestBubaoOpsTurnPendingActionsRedactSecretsButConfirmStillWrites(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	stubBubaoOpsLLM(t, []string{
		`{"handled":true,"reply":"我要改一下机器人令牌","actions":[{"action":"config.patch","fields":{"telegram_bot_token":"tok-pending-secret"}}]}`,
	})
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把机器人令牌换成新的"})
	if res.Status != bubaoOpsStatusNeedsConfirm || len(res.PendingActions) != 1 {
		t.Fatalf("ops result = %#v", res)
	}
	if got, _ := res.PendingActions[0].Fields["telegram_bot_token"].(string); got != "***" {
		t.Fatalf("pending action fields = %#v, want redacted", res.PendingActions[0].Fields)
	}
	if strings.Contains(string(mustJSON(t, res)), "tok-pending-secret") {
		t.Fatalf("pending result leaked secret: %s", string(mustJSON(t, res)))
	}
	done := app.BubaoOpsConfirm(res.PendingToken)
	if done.Status != bubaoOpsStatusDone {
		t.Fatalf("confirm result = %#v", done)
	}
	cfg, _ := app.LoadConfig()
	if cfg.TelegramBotToken != "tok-pending-secret" {
		t.Fatalf("confirmed secret not written: %q", cfg.TelegramBotToken)
	}
}

func TestBubaoIncidentLedgerCapsFieldsAndValidatesFilter(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	app.bubaoIncidentRecord("task_failed", strings.Repeat("t", 2000), strings.Repeat("标", 500), strings.Repeat("错", 5000))
	items := app.bubaoIncidentList("", 10)
	if len(items) != 1 {
		t.Fatalf("incident list = %#v", items)
	}
	if got := len([]rune(items[0].Target)); got != bubaoIncidentTargetMaxRunes {
		t.Fatalf("target rune length = %d, want %d", got, bubaoIncidentTargetMaxRunes)
	}
	if got := len([]rune(items[0].Title)); got != bubaoIncidentTitleMaxRunes {
		t.Fatalf("title rune length = %d, want %d", got, bubaoIncidentTitleMaxRunes)
	}
	if got := len([]rune(items[0].Detail)); got != bubaoIncidentDetailMaxRunes {
		t.Fatalf("detail rune length = %d, want %d", got, bubaoIncidentDetailMaxRunes)
	}
	if _, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "incident.list", Query: "bogus"}); err == nil {
		t.Fatalf("invalid incident status filter was accepted")
	}
	all, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "incident.list", Query: "all"})
	if err != nil {
		t.Fatalf("incident.list all error = %v", err)
	}
	if count, _ := all["count"].(int); count != 1 {
		t.Fatalf("incident.list all count = %#v", all["count"])
	}
}

func TestBubaoOpsTurnStopsAtActionBudget(t *testing.T) {
	app := newBubaoOpsTestApp(t)
	const readAction = `{"action":"config.read","query":"language"}`
	actions := "[" + strings.TrimSuffix(strings.Repeat(readAction+",", bubaoOpsMaxActionsPerRound), ",") + "]"
	reply := `{"handled":true,"reply":"继续读。","actions":` + actions + "}"
	stubBubaoOpsLLM(t, []string{reply, reply, reply, reply})
	res := app.BubaoOpsTurn(BubaoOpsTurnRequest{Text: "把设置读一遍"})
	if !res.Handled {
		t.Fatalf("ops result = %#v, want handled", res)
	}
	if len(res.Steps) != bubaoOpsMaxActionsTotal {
		t.Fatalf("steps = %d, want budget %d", len(res.Steps), bubaoOpsMaxActionsTotal)
	}
	if res.Status != bubaoOpsStatusDone {
		t.Fatalf("status = %q, want done after budget stop with all actions ok", res.Status)
	}
}

func TestBubaoDataTaskRetryAndImproveValidateTarget(t *testing.T) {
	app := &App{}
	if _, err := app.BubaoDataWrite(BubaoDataWriteRequest{Action: "task.retry"}); err == nil {
		t.Fatalf("task.retry with empty id succeeded")
	}
	if _, err := app.BubaoDataWrite(BubaoDataWriteRequest{Action: "task.improve"}); err == nil {
		t.Fatalf("task.improve with empty id succeeded")
	}
}

func TestBubaoOpsCompactTaskListObsFormatsEmptyChatAndMetadata(t *testing.T) {
	obs := bubaoOpsCompactTaskListObs(map[string]interface{}{
		"items": []map[string]interface{}{
			{
				"id":            "/tasks/empty-1",
				"name":          "新建任务",
				"status":        "待处理",
				"message_count": 0,
				"pinned":        false,
				"created_at":    "2026-12-20T10:00:00Z",
				"working_dir":   "/workspace/aicoder",
			},
			{
				"id":            "/tasks/weather-1",
				"name":          "北京天气",
				"status":        "已完成",
				"message_count": 4,
				"pinned":        true,
				"last_activity": "2026-12-25T11:00:00Z",
			},
		},
	})
	for _, want := range []string{
		"共 2 件任务",
		"id=/tasks/empty-1 | name=新建任务 | status=待处理 | messages=0 | empty_chat=true",
		"project=aicoder",
		"id=/tasks/weather-1 | name=北京天气 | status=已完成 | messages=4 | empty_chat=false",
		"pinned=true",
	} {
		if !strings.Contains(obs, want) {
			t.Fatalf("compact task.list obs missing %q:\n%s", want, obs)
		}
	}
}
