package guiapp

import (
	"strings"
	"testing"
)

// 布宝的数据管理面。
//
// 三条规矩，各钉一条：
//
//  1. 目录是**静态**的：布宝知道自己能管什么，不靠现读各域拼出来。
//  2. 没登记的动作调不动：这是这个面唯一的准入规则。
//  3. 要确认的动作没有确认就不做 —— 确认是**人**给的。

func TestBubaoDataCatalogCoversEveryDomain(t *testing.T) {
	domains := BubaoDataCatalog()
	if len(domains) == 0 {
		t.Fatalf("catalog is empty")
	}
	want := map[string]bool{
		"task":      false,
		"schedule":  false,
		"config":    false,
		"skill":     false,
		"mcp":       false,
		"session":   false,
		"memory":    false,
		"knowledge": false,
		"incident":  false,
	}
	seen := map[string]bool{}
	for _, domain := range domains {
		if domain.ID == "" {
			t.Fatalf("domain without id: %+v", domain)
		}
		if seen[domain.ID] {
			t.Fatalf("duplicate domain: %s", domain.ID)
		}
		seen[domain.ID] = true
		if _, ok := want[domain.ID]; !ok {
			t.Fatalf("unexpected domain: %s", domain.ID)
		}
		want[domain.ID] = true
		if len(domain.Actions) == 0 {
			t.Fatalf("domain %s has no actions", domain.ID)
		}
		for _, action := range domain.Actions {
			if action.ID == "" {
				t.Fatalf("action without id in domain %s", domain.ID)
			}
			if action.Domain != domain.ID {
				t.Fatalf("action %s claims domain %s but lives in %s", action.ID, action.Domain, domain.ID)
			}
		}
	}
	for id, found := range want {
		if !found {
			t.Fatalf("catalog is missing domain %s", id)
		}
	}
}

func TestBubaoDataActionLookupRejectsUnregisteredActions(t *testing.T) {
	if _, ok := bubaoDataAction("task.rename"); !ok {
		t.Fatalf("registered action not found")
	}
	if _, ok := bubaoDataAction("task.explode"); ok {
		t.Fatalf("unregistered action was accepted")
	}
	if _, ok := bubaoDataAction(""); ok {
		t.Fatalf("empty action was accepted")
	}
}

// 目录里登记的动作，一个都不许重名：重名的话分派看的是哪一个就不确定。
func TestBubaoDataActionIDsAreUnique(t *testing.T) {
	seen := map[string]string{}
	for _, domain := range BubaoDataCatalog() {
		for _, action := range domain.Actions {
			if previous, ok := seen[action.ID]; ok {
				t.Fatalf("action id %s used by both %s and %s", action.ID, previous, domain.ID)
			}
			seen[action.ID] = domain.ID
		}
	}
}

// 要人点头的动作：删除那一类，以及改动密钥的那一类。
func TestBubaoDataDestructiveActionsRequireConfirm(t *testing.T) {
	for _, domain := range BubaoDataCatalog() {
		for _, action := range domain.Actions {
			if !strings.Contains(action.ID, "delete") && !strings.Contains(action.ID, "unregister") {
				continue
			}
			if !action.RequiresConfirm {
				t.Fatalf("action %s destroys something but does not require confirm", action.ID)
			}
		}
	}
}

// 改配置不毁东西，但也不该由布宝自己拍板改掉用户的设置口径：
// 配置这一域是「读 + 按白名单改」，改完面板上就反映出来。
func TestBubaoDataConfigPatchIsRegistered(t *testing.T) {
	action, ok := bubaoDataAction("config.patch")
	if !ok {
		t.Fatalf("config.patch is not registered")
	}
	if action.Domain != "config" {
		t.Fatalf("config.patch lives in %s", action.Domain)
	}
	if action.RequiresConfirm {
		t.Fatalf("config.patch should not need a confirmation gate")
	}
}

// 没确认就不做 —— 这条要在**写入口**上钉住，不是只在目录里标个旗。
func TestBubaoDataWriteRefusesUnconfirmedDestructiveAction(t *testing.T) {
	app := &App{}
	_, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "task.delete",
		ID:     "C:/tmp/whatever",
	})
	if err == nil {
		t.Fatalf("unconfirmed delete was allowed")
	}
	if !strings.Contains(err.Error(), "确认") {
		t.Fatalf("error does not say the step needs a confirmation: %v", err)
	}
}

// 没登记的动作，写入口和读入口都不接。
func TestBubaoDataWriteRejectsUnregisteredAction(t *testing.T) {
	app := &App{}
	_, err := app.BubaoDataWrite(BubaoDataWriteRequest{
		Action: "task.explode",
		ID:     "C:/tmp/whatever",
	})
	if err == nil {
		t.Fatalf("unregistered action was allowed")
	}
	if !strings.Contains(err.Error(), "不认识") {
		t.Fatalf("error does not name the problem: %v", err)
	}
}

func TestBubaoDataReadRejectsUnregisteredAction(t *testing.T) {
	app := &App{}
	_, err := app.BubaoDataRead(BubaoDataReadRequest{Action: "task.explode"})
	if err == nil {
		t.Fatalf("unregistered action was allowed")
	}
}

// 目录里的动作，读入口和写入口都要接得上 —— 登记了却调不到，
// 布宝会以为自己管得了那件事。
func TestBubaoDataCatalogActionsAreAllReachable(t *testing.T) {
	for _, domain := range BubaoDataCatalog() {
		for _, action := range domain.Actions {
			switch action.ID {
			case "task.list", "task.read", "task.progress", "schedule.list", "config.read", "config.schema",
				"skill.list", "mcp.list", "session.list", "session.read",
				"session.search", "session.history.list", "session.history.read",
				"memory.list", "knowledge.list",
				"incident.list", "incident.read":
				continue
			}
			// 其余都是写动作：写入口必须认得它。
			if _, err := (&App{}).bubaoDataApply(action, BubaoDataWriteRequest{}); err != nil &&
				strings.Contains(err.Error(), "没有落到后端") {
				t.Fatalf("action %s is registered but not wired", action.ID)
			}
		}
	}
}

// 小工具：从各种形状的入口里取字符串。
func TestBubaoDataStringReadsShapes(t *testing.T) {
	entry := map[string]interface{}{
		"name":    "  一个名字  ",
		"port":    float64(22),
		"enabled": true,
		"broken":  []string{"x"},
	}
	if got := bubaoDataString(entry, "name"); got != "一个名字" {
		t.Fatalf("name = %q", got)
	}
	if got := bubaoDataString(entry, "port"); got != "22" {
		t.Fatalf("port = %q", got)
	}
	if got := bubaoDataString(entry, "enabled"); got != "true" {
		t.Fatalf("enabled = %q", got)
	}
	if got := bubaoDataString(entry, "broken"); got != "" {
		t.Fatalf("broken = %q", got)
	}
	if got := bubaoDataString(entry, "missing"); got != "" {
		t.Fatalf("missing = %q", got)
	}
}

func TestBubaoDataBoolReadsShapes(t *testing.T) {
	entry := map[string]interface{}{
		"yes":    true,
		"text":   "TRUE",
		"no":     false,
		"number": float64(1),
	}
	if !bubaoDataBool(entry, "yes") {
		t.Fatalf("yes should read true")
	}
	if !bubaoDataBool(entry, "text") {
		t.Fatalf("text should read true")
	}
	if bubaoDataBool(entry, "no") {
		t.Fatalf("no should read false")
	}
	if bubaoDataBool(entry, "number") {
		t.Fatalf("number should read false")
	}
}

func TestBubaoDataStringsReadsBothShapes(t *testing.T) {
	entry := map[string]interface{}{
		"typed":  []string{"a", "b"},
		"loose":  []interface{}{"a", 3, "b"},
		"broken": "not a list",
	}
	if got := bubaoDataStrings(entry, "typed"); len(got) != 2 {
		t.Fatalf("typed = %v", got)
	}
	if got := bubaoDataStrings(entry, "loose"); len(got) != 2 || got[1] != "b" {
		t.Fatalf("loose = %v", got)
	}
	if got := bubaoDataStrings(entry, "broken"); got != nil {
		t.Fatalf("broken = %v", got)
	}
}
