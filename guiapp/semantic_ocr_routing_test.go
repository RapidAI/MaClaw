package guiapp

import (
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/intent"
)

func TestDiscoveryToolsSearchAdmitsOCRRecognizeEvenWhenOCREnabledFalse(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "识别这张图片里的文字", discovery)
	app := newOCRTestApp(corelib.AppConfig{OCREnabled: false, FormulaEnabled: false})
	cb.handler.app = app
	cb.llmCfg.SupportsVision = true
	registerOCRTools(cb.handler.registry, app)

	if status := semanticToolsSearchStatus(cb, "ocr_recognize"); status != "[可请愿]" {
		t.Fatalf("ocr_recognize status = %q, want [可请愿]", status)
	}
	got := cb.runSemanticToolsSearch(`{"query":"ocr","needs":["ocr_recognize"]}`)
	if !strings.Contains(got, "ocr_recognize") {
		t.Fatalf("tools_search response missing ocr_recognize:\n%s", got)
	}
	if strings.Contains(got, "本轮不可用") {
		t.Fatalf("ocr_recognize must not be marked unavailable:\n%s", got)
	}
	if !cb.legacyPetitionAllows("ocr_recognize") || !cb.IsToolAllowed("ocr_recognize") {
		t.Fatalf("ocr_recognize should be admitted after discovery petition regardless of ocr_enabled=false")
	}
	defs := cb.BuildToolsForModelRequest("识别这张图片里的文字", 2)
	have := turnDirectoryHave(defs)
	if !have["ocr_recognize"] {
		t.Fatalf("next request tool list missing ocr_recognize: %v", turnDirectoryNames(defs))
	}
}

func TestNonVisionLLMAutoOverlaysOCRRecognizeForImageInput(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	msg := "改为符合KBS风格的摘要：\n\n[用户选择的本地文件路径]\nC:\\Users\\ma139\\AppData\\Local\\Temp\\maclaw-paste\\paste_20261223_142058_2a63.png"
	_, _, cb := turnDirectoryPlannedSurface(t, msg, discovery)
	app := newOCRTestApp(corelib.AppConfig{OCREnabled: false})
	cb.handler.app = app
	cb.llmCfg.SupportsVision = false
	registerOCRTools(cb.handler.registry, app)

	defs := cb.BuildToolsForModelRequest(msg, 1)
	have := turnDirectoryHave(defs)
	if !have["ocr_recognize"] {
		t.Fatalf("non-vision LLM with image input must automatically expose ocr_recognize, got: %v", turnDirectoryNames(defs))
	}
	if !cb.IsToolAllowed("ocr_recognize") {
		t.Fatal("ocr_recognize must be allowed for non-vision LLM image fallback")
	}
}

func TestVisionLLMDoesNotAutoOverlayOCRRecognizeForImageInput(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	msg := "看一下这张图：C:\\tmp\\demo.png"
	_, _, cb := turnDirectoryPlannedSurface(t, msg, discovery)
	app := newOCRTestApp(corelib.AppConfig{OCREnabled: true})
	cb.handler.app = app
	cb.llmCfg.SupportsVision = true
	registerOCRTools(cb.handler.registry, app)

	defs := cb.BuildToolsForModelRequest(msg, 1)
	have := turnDirectoryHave(defs)
	if have["ocr_recognize"] {
		t.Fatalf("vision-capable LLM should not auto-overlay ocr_recognize without petition, got: %v", turnDirectoryNames(defs))
	}
}

func TestDiscoveryToolsSearchDualBudgetAllowsProgressiveLoadsAndCapsIdleLookups(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "查资料并运行命令", discovery)
	// Six distinct productive needs loads must all succeed under the
	// separate discovery load budget (semanticToolsSearchMaxDiscoveryLoads=10),
	// rather than locking out bash on call 5.
	progressive := []string{"web_search", "read_file", "memory", "write_file", "bash", "web_fetch"}
	for i, name := range progressive {
		got := cb.runSemanticToolsSearch(fmt.Sprintf(`{"query":"step %d","needs":[%q]}`, i, name))
		if strings.Contains(got, "reached its limit") {
			t.Fatalf("productive load %d (%s) hit limit unexpectedly: %s", i+1, name, got)
		}
	}
	if cb.semanticToolsSearchLoadCalls != len(progressive) {
		t.Fatalf("load calls = %d, want %d", cb.semanticToolsSearchLoadCalls, len(progressive))
	}
	if cb.semanticToolsSearchCalls != 0 {
		t.Fatalf("idle calls = %d, want 0 after productive loads", cb.semanticToolsSearchCalls)
	}
	// Asking for an already-loaded tool must count as idle, not a new load.
	_ = cb.runSemanticToolsSearch(`{"query":"repeat loaded","needs":["web_search"]}`)
	if cb.semanticToolsSearchLoadCalls != len(progressive) {
		t.Fatalf("already-loaded tool bumped loadCalls to %d, want %d", cb.semanticToolsSearchLoadCalls, len(progressive))
	}
	if cb.semanticToolsSearchCalls != 1 {
		t.Fatalf("already-loaded tool should increment idle calls to 1, got %d", cb.semanticToolsSearchCalls)
	}

	// Idle/unproductive lookups still hit semanticToolsSearchMaxPerTurn (4)
	// and report the limit honestly without lying "already returned this directory".
	_, _, idleCB := turnDirectoryPlannedSurface(t, "随便看看", discovery)
	for i := 0; i < semanticToolsSearchMaxPerTurn; i++ {
		_ = idleCB.runSemanticToolsSearch(fmt.Sprintf(`{"query":"idle %d","needs":["nonexistent_tool_%d"]}`, i, i))
	}
	over := idleCB.runSemanticToolsSearch(`{"query":"idle over","needs":["bash"]}`)
	if !strings.Contains(over, "reached its limit") {
		t.Fatalf("over-budget discovery call must report limit, got: %s", over)
	}
	if strings.Contains(over, "already returned this directory") {
		t.Fatalf("over-budget discovery call must not claim directory was already returned, got: %s", over)
	}
}

func TestHostBuiltinSpecsAdmitManagementToolsAndRespectGroupPolicy(t *testing.T) {
	discovery := intent.ModelDiscoveryClassification()
	_, _, cb := turnDirectoryPlannedSurface(t, "配置 MCP 和技能", discovery)
	for _, name := range []string{"manage_mcp", "manage_skill", "list_mcp_tools", "import_mcp_servers"} {
		cb.handler.registry.Register(RegisteredTool{
			Name: name, Description: "test " + name, Category: ToolCategoryBuiltin, Status: RegToolAvailable,
		})
	}
	for _, name := range []string{"manage_mcp", "manage_skill", "list_mcp_tools", "import_mcp_servers"} {
		if status := semanticToolsSearchStatus(cb, name); status != "[可请愿]" {
			t.Fatalf("%s status = %q, want [可请愿]", name, status)
		}
		if granted, _ := cb.PetitionToolCall(name); !granted {
			t.Fatalf("%s should be petitionable in private session", name)
		}
		if !cb.legacyPetitionAllows(name) || !cb.IsToolAllowed(name) {
			t.Fatalf("%s should be allowed after petition", name)
		}
	}

	// Group-restricted context: effectful management tools must fail closed,
	// while read-only list_mcp_tools remains allowed.
	_, _, grpCB := turnDirectoryPlannedSurface(t, "群里查 MCP", discovery)
	grpCB.loopCtx.LansengerGroupPermissions = &lansengerGroupPermissionPolicy{}
	for _, name := range []string{"manage_mcp", "manage_skill", "list_mcp_tools", "import_mcp_servers"} {
		grpCB.handler.registry.Register(RegisteredTool{
			Name: name, Description: "test " + name, Category: ToolCategoryBuiltin, Status: RegToolAvailable,
		})
	}
	for _, eff := range []string{"manage_mcp", "manage_skill", "import_mcp_servers"} {
		if granted, _ := grpCB.PetitionToolCall(eff); granted {
			t.Fatalf("effectful %s must be denied in group context", eff)
		}
	}
	if granted, _ := grpCB.PetitionToolCall("list_mcp_tools"); !granted {
		t.Fatalf("read-only list_mcp_tools should remain petitionable in group context")
	}
}
