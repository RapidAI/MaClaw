package guiapp

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/experience/lifecycle"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/llm"
)

// Regression for Muse-Glimmer llama.cpp peg-native 500s: discover_tool reported
// BM25/deferred-template names as "granted for the next request" without writing
// a loop grant, and shared loops never projected loop grants onto tools. The
// model then called a name missing from tools and llama.cpp rejected the whole
// turn before tool_calls were ever produced.

func TestDiscoverToolPromisesOnlyRecordedLoopGrants(t *testing.T) {
	defs := []map[string]interface{}{
		toolDef("alpha_tool", "weather query helper", nil, nil),
		toolDef("beta_tool", "weather forecast helper", nil, nil),
	}
	registry := NewToolRegistry()
	for _, name := range []string{"alpha_tool", "beta_tool", "discover_tool"} {
		if err := registry.Register(RegisteredTool{Name: name, Description: "weather " + name, Category: ToolCategoryBuiltin, Status: RegToolAvailable}); err != nil {
			t.Fatal(err)
		}
	}
	gen := NewToolDefinitionGenerator(nil, defs)
	h := &IMMessageHandler{registry: registry, toolDefGen: gen, toolRouter: NewToolRouter(gen)}
	owner := "desktop-user"
	loop := &LoopContext{}
	h.setSessionLoopCtx(owner, loop)

	out := h.toolDiscoverToolForOwner(owner, map[string]interface{}{"need": "alpha_tool weather"})
	grants := loop.discoveredConditionalToolNames()
	hasLoopGrant := false
	for _, name := range grants {
		if name == "alpha_tool" {
			hasLoopGrant = true
		}
		if name == "beta_tool" {
			t.Fatalf("unmentioned BM25 match beta_tool must not be recorded as a loop grant: %v", grants)
		}
	}
	if !hasLoopGrant {
		t.Fatalf("mentioned alpha_tool was not recorded as a loop grant: out=%q grants=%v", out, grants)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "**alpha_tool**") && !strings.Contains(line, "(granted for the next request)") {
			t.Fatalf("recorded alpha_tool grant not reported: %q", line)
		}
		if strings.Contains(line, "**beta_tool**") && strings.Contains(line, "(granted for the next request)") {
			t.Fatalf("unrecorded beta_tool was falsely reported granted: %q", line)
		}
	}
}

func TestSharedLoopProjectsDiscoverGrantIntoSemanticAndLegacySurfaces(t *testing.T) {
	h := leftoverSSHCatalogHandler(t)
	owner := "desktop-user"
	loop := &LoopContext{}
	h.setSessionLoopCtx(owner, loop)

	out := h.toolDiscoverToolForOwner(owner, map[string]interface{}{"need": "ssh remote server"})
	if !strings.Contains(out, "**ssh** (granted for the next request)") {
		t.Fatalf("discover did not report ssh loop grant: %q", out)
	}

	// Semantic surface branch: the granted schema must land in tools,
	// semanticSurface.rendered, IsToolAllowed, and IsToolCallAllowed.
	surface := &semanticCallSurface{rendered: map[string]bool{}}
	cb := &sharedAgentLoopCallbacks{
		handler:         h,
		loopCtx:         loop,
		userID:          owner,
		semanticSurface: surface,
		phase:           agentLoopPhase{},
	}
	cb.projectDiscoveredConditionalGrants()
	cb.setVisibleToolDefinitions([]map[string]interface{}{toolDef("discover_tool", "discover tools", nil, nil)})
	cb.publishRequestSurface()

	if !toolListContainsName(cb.tools, "ssh") {
		t.Fatalf("loop grant did not land in semantic c.tools: %v", agentLoopToolNamesForLog(cb.tools))
	}
	if !surface.rendered["ssh"] {
		t.Fatal("granted tool missing from semanticSurface.rendered")
	}
	if !cb.IsToolAllowed("ssh") {
		t.Fatal("granted tool refused by IsToolAllowed on semantic surface")
	}
	if ok, reason := cb.IsToolCallAllowed("ssh", `{"action":"connect","host":"127.0.0.1"}`); !ok {
		t.Fatalf("granted tool refused by IsToolCallAllowed: %s", reason)
	}
	again := h.toolDiscoverToolForOwner(owner, map[string]interface{}{"need": "ssh remote server"})
	if !strings.Contains(again, "**ssh** (already in this turn's tools — call it now)") {
		t.Fatalf("landed grant was not recognized as on-surface: %q", again)
	}

	// Legacy surface branch (c.semanticSurface == nil) also receives the grant
	// even on loops where prepareAgentLoopTools skips legacy routing.
	loop2 := &LoopContext{}
	h.setSessionLoopCtx(owner, loop2)
	cbLegacy := &sharedAgentLoopCallbacks{handler: h, loopCtx: loop2, userID: owner, phase: agentLoopPhase{}}
	loop2.rememberDiscoveredConditionalTool("ssh")
	cbLegacy.projectDiscoveredConditionalGrants()
	cbLegacy.setVisibleToolDefinitions(cbLegacy.withRequestControlTools([]map[string]interface{}{toolDef("discover_tool", "discover tools", nil, nil)}))
	cbLegacy.legacySurface = cbLegacy.legacySurface.replaceDefinitions(cbLegacy.tools, nil)
	if !toolListContainsName(cbLegacy.tools, "ssh") || !cbLegacy.toolOnCurrentRequestSurface("ssh") {
		t.Fatalf("loop grant missing from legacy surface: %v", agentLoopToolNamesForLog(cbLegacy.tools))
	}
}

func TestStrictToolListPromptsNeverTellDirectUnlistedCall(t *testing.T) {
	var disc strings.Builder
	appendDiscoveryManagedSurfaceRulesForToolList(&disc, true)
	if strings.Contains(disc.String(), "直接调用那个名字来请愿") || !strings.Contains(disc.String(), "tools_search") {
		t.Fatalf("strict discovery managed rules still teach direct unlisted calls: %s", disc.String())
	}

	var managed strings.Builder
	appendManagedSemanticSurfaceRulesForToolList(&managed, true)
	if strings.Contains(managed.String(), "把它当普通工具**单独**调用一次") || !strings.Contains(managed.String(), "needs") {
		t.Fatalf("strict managed rules still teach direct unlisted calls: %s", managed.String())
	}

	discovery := intent.ModelDiscoveryClassification()
	if !intent.ClassificationIsModelDiscovery(discovery) {
		t.Fatal("ModelDiscoveryClassification helper not recognized as model discovery")
	}
	exposure := semanticDirectoryExposure{
		StrictToolList: true,
		Catalog:        []semanticTurnDirectoryEntry{{Name: "web_fetch", Summary: "Fetch page", Role: "petition"}},
	}
	prompt := semanticPromptWithTurnDirectory("base\n", discovery, exposure)
	for _, banned := range []string{"直接调用一次来申请", "直接调用那个名字来请愿"} {
		if strings.Contains(prompt, banned) {
			t.Fatalf("strict directory prompt still teaches direct unlisted calls (%q): %s", banned, prompt)
		}
	}
	if !strings.Contains(prompt, "不要直接调用未列出的名字") || !strings.Contains(prompt, "可请愿（用 tools_search 的 needs 加载）") {
		t.Fatalf("strict directory prompt missing tools_search loading guidance: %s", prompt)
	}
	// Mid-turn directory rewrite with the same exposure must stay strict.
	rewritten := semanticPromptWithTurnDirectory(prompt, discovery, exposure)
	if !strings.Contains(rewritten, "不要直接调用未列出的名字") || strings.Contains(rewritten, "直接调用一次来申请") {
		t.Fatalf("mid-turn directory rewrite reverted strict preface: %s", rewritten)
	}
	// Default exposure keeps the original behavior for non-strict providers.
	legacy := semanticPromptWithTurnDirectory("base\n", discovery, semanticDirectoryExposure{})
	if !strings.Contains(legacy, semanticDiscoveryDirectoryPreface) {
		t.Fatalf("non-strict provider directory preface changed unexpectedly: %s", legacy)
	}

}

func TestContentRetrievalOrderPromptReflectsWebSearchStep(t *testing.T) {
	cr := ensureContentRetrievalOrderPrompt("base", "查询上海天气", true, false)
	if strings.Contains(cr, "不要自己调用网络") || strings.Contains(cr, "直接抓取该地址") {
		t.Fatalf("content retrieval prompt still contradicts host web_search or unlisted web_fetch: %s", cr)
	}
	if !strings.Contains(cr, "公开网络搜索") || !strings.Contains(cr, "tools_search") || !strings.Contains(cr, "web_fetch") {
		t.Fatalf("content retrieval prompt missing accurate ladder/loading contract: %s", cr)
	}
	crSave := contentRetrievalSavePrompt
	if strings.Contains(crSave, "直接抓取该地址") || !strings.Contains(crSave, "tools_search") {
		t.Fatalf("save prompt still instructs unguarded direct fetch: %s", crSave)
	}
}

func TestDiscoveryGrantProjectionStaysMonotonicAndStrictBlocksRewrite(t *testing.T) {
	var raw strings.Builder
	appendDiscoveryManagedSurfaceRulesForToolList(&raw, false)
	appendManagedSemanticSurfaceRulesForToolList(&raw, false)
	rewritten := rewriteManagedRulesForStrictToolList(raw.String())
	if strings.Contains(rewritten, "直接调用那个名字来请愿") || !strings.Contains(rewritten, "当前模型服务严格按本次函数列表解析工具调用") {
		t.Fatalf("rewrite did not install strict surface rules: %s", rewritten)
	}
	if again := rewriteManagedRulesForStrictToolList(rewritten); again != rewritten {
		t.Fatal("strict rewrite is not idempotent")
	}

	h := leftoverSSHCatalogHandler(t)
	owner := "desktop-user"
	loop := &LoopContext{}
	loop.rememberDiscoveredConditionalTool("ssh")
	h.setSessionLoopCtx(owner, loop)
	cb := &sharedAgentLoopCallbacks{handler: h, loopCtx: loop, userID: owner}
	cb.projectDiscoveredConditionalGrants()
	if !cb.legacyPetitionTools["ssh"] {
		t.Fatal("ssh loop grant was not projected initially")
	}
	// Once projected onto legacyPetitionTools, the grant stays monotonic for the
	// loop (matching legacyPetitionTools admission), so surface and execution
	// admission never disagree mid-turn.
	cb.phase = agentLoopPhase{ForceSkillPreference: true, SkillMode: skillPreferenceRemoteRequired}
	cb.projectDiscoveredConditionalGrants()
	if !cb.legacyPetitionTools["ssh"] || !cb.IsToolAllowed("ssh") {
		t.Fatal("projected grant flipped between overlay and admission")
	}
}

// Legacy run_skill is registered with an empty description/schema for handler
// compatibility only; DynamicToolBuilder.BuildAll deliberately skips it. Offering
// or synthesizing a closed empty-properties schema for it makes llama.cpp reject
// any call carrying arguments (muse-spark arg_rules empty). The real skill-run
// surface is manage_skill(action="run").
func TestDiscoverToolSkipsSchemaLessRunSkillAlias(t *testing.T) {
	registry := NewToolRegistry()
	for _, tool := range []RegisteredTool{
		{Name: "run_skill", Description: "", Category: ToolCategoryBuiltin, Status: RegToolAvailable},
		{
			Name:        "manage_skill",
			Description: "manage installed skills",
			Category:    ToolCategoryBuiltin,
			Status:      RegToolAvailable,
			InputSchema: map[string]interface{}{"action": map[string]interface{}{"type": "string"}},
			Required:    []string{"action"},
		},
		{Name: "discover_tool", Description: "discover tools", Category: ToolCategoryBuiltin, Status: RegToolAvailable},
	} {
		if err := registry.Register(tool); err != nil {
			t.Fatal(err)
		}
	}
	defs := []map[string]interface{}{
		toolDef("discover_tool", "discover tools", nil, nil),
	}
	gen := NewToolDefinitionGenerator(nil, defs)
	h := &IMMessageHandler{registry: registry, toolDefGen: gen, toolRouter: NewToolRouter(gen)}
	owner := "desktop-user"
	loop := &LoopContext{}
	h.setSessionLoopCtx(owner, loop)

	out := h.toolDiscoverToolForOwner(owner, map[string]interface{}{"need": "run_skill run skill manage_skill"})
	for _, name := range loop.discoveredConditionalToolNames() {
		if name == "run_skill" {
			t.Fatalf("schema-less run_skill alias was granted a loop grant: %v", name)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "**run_skill**") {
			t.Fatalf("schema-less run_skill alias still listed in discovery output: %q", line)
		}
	}
	if def := h.discoveryGrantDefinitionByName("run_skill"); def != nil {
		t.Fatalf("discoveryGrantDefinitionByName synthesized a stub for run_skill: %v", def)
	}

	if def := h.discoveryGrantDefinitionByName("manage_skill"); def == nil {
		t.Fatal("manage_skill definition missing from discoveryGrantDefinitionByName")
	}
	loop.rememberDiscoveredConditionalTool("manage_skill")
	cb := &sharedAgentLoopCallbacks{handler: h, loopCtx: loop, userID: owner, phase: agentLoopPhase{}}
	cb.projectDiscoveredConditionalGrants()
	rendered := cb.appendLegacyPetitionedDatabaseTools(nil)
	var msDef map[string]interface{}
	for _, def := range rendered {
		if extractToolName(def) == "manage_skill" {
			msDef = def
		}
	}
	if msDef == nil {
		t.Fatalf("projected manage_skill not rendered by appendLegacyPetitionedDatabaseTools: %v", rendered)
	}
	fn, _ := msDef["function"].(map[string]interface{})
	params, _ := fn["parameters"].(map[string]interface{})
	props, _ := params["properties"].(map[string]interface{})
	for _, key := range []string{"action", "name", "args"} {
		if props[key] == nil {
			t.Fatalf("narrowed manage_skill schema missing property %q: %v", key, params)
		}
	}
}

func TestSemanticDirectoryExposureMarksDiscoveryOverlayGranted(t *testing.T) {
	surface := &semanticCallSurface{
		replan:   &semanticReplanInput{Classification: intent.ModelDiscoveryClassification()},
		rendered: map[string]bool{},
	}
	overlayDef := toolDef("manage_skill", "run skill", map[string]interface{}{
		"action": map[string]interface{}{"type": "string"},
	}, []string{"action"})
	cb := &sharedAgentLoopCallbacks{
		loopCtx:                &LoopContext{},
		semanticSurface:        surface,
		tools:                  []map[string]interface{}{overlayDef, toolDef("tools_search", "search tools", nil, nil)},
		discoveryOverlayDefs:   map[string]map[string]interface{}{"manage_skill": overlayDef},
		discoveryCatalogLoaded: true,
	}
	exposure := cb.semanticDirectoryExposure()
	if !exposure.Granted["manage_skill"] {
		t.Fatalf("projected discoveryOverlayDefs entry rendered on tools was not marked granted: %+v", exposure.Granted)
	}
}

// On non-modelDiscovery managed surfaces needs previously did nothing (only
// direct unlisted petition calls worked). On llama.cpp an unlisted call is 500'd
// before it reaches the host, so strict-list turns must load via needs through
// the same PetitionToolCall funnel and keep tools_search output consistent.
func TestStrictToolListManagedTurnLoadsNeedsAndNeverSuggestsUnlistedCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","model":"muse","system_fingerprint":"b13493-f0f7823a7","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	cfg := corelib.MaclawLLMConfig{URL: srv.URL + "/v1", Model: "muse", Protocol: "openai"}
	if _, err := llm.DoOpenAIRequestWithOptions(t.Context(), cfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), llm.OpenAIChatRequestOptions{}); err != nil {
		t.Fatalf("learn llama.cpp endpoint: %v", err)
	}

	_, _, cb := turnDirectoryPlannedSurface(t, "查一下网页内容", intent.ClassificationResult{Primary: intent.LabelSearch, Confidence: .92})
	cb.llmCfg = cfg
	if !cb.strictToolListModelParser() || !cb.strictManagedSearchNeedsEnabled() {
		t.Fatal("expected strict managed needs loading enabled on confirmed llama.cpp non-discovery surface")
	}

	target := ""
	for _, name := range []string{"web_fetch", "download_file", "web_search"} {
		if semanticToolsSearchStatus(cb, name) == "[可请愿]" {
			target = name
			break
		}
	}
	if target == "" {
		t.Fatal("expected at least one petitionable row on search surface")
	}
	if st := semanticToolsSearchStatus(cb, target); st != "[可请愿]" {
		t.Fatalf("strict surface row status = %q, want [可请愿]", st)
	}

	needsJSON := fmt.Sprintf(`{"query":"%s","needs":[%q]}`, target, target)
	page := semanticToolsSearchRun(cb, needsJSON)
	if !cb.semanticGrantNamed(target) {
		t.Fatalf("tools_search needs did not load %q on strict non-discovery surface:\n%s", target, page)
	}
	// The promise to the model is that the next request carries the tool.
	nextTools := cb.BuildToolsForModelRequest("继续处理", 1)
	foundOnNext := false
	for _, def := range nextTools {
		if extractToolName(def) == target {
			foundOnNext = true
		}
	}
	if !foundOnNext || !toolListContainsName(cb.tools, target) {
		t.Fatalf("needs-loaded tool %q not present on next model request tools: %v", target, agentLoopToolNamesForLog(nextTools))
	}
	for _, banned := range []string{"直接调用一次请愿", "单独调用一次", "直接调用一次来申请", "参数不变"} {
		if strings.Contains(page, banned) {
			t.Fatalf("tools_search needs page still carries misleading instruction (%q):\n%s", banned, page)
		}
	}
	if !strings.Contains(page, "按它的 schema") {
		t.Fatalf("loaded needs page missing schema-driven call instruction:\n%s", page)
	}

	// Generic acks rewrite while custom/URL/write_file notes stay intact.
	grantNote := semanticPetitionGrantedMessage("bash")
	sshCustom := "工具 ssh 已由主机授权并加入当前工具面，请立即重新发起调用：必须带 action 参数"
	skillBody := "这是某个 skill 的正文说明，请按步骤执行"
	mixed := rewriteNeedsLoadGrantAcks(strings.Join([]string{grantNote, sshCustom, skillBody}, "\n"))
	if strings.Contains(mixed, "（参数不变）") || !strings.Contains(mixed, "按它的 schema") {
		t.Fatalf("generic grant note was not rewritten: %s", mixed)
	}
	if !strings.Contains(mixed, sshCustom) || !strings.Contains(mixed, skillBody) {
		t.Fatalf("custom ssh note or skill body was clobbered: %s", mixed)
	}

	unmatched := semanticToolsSearchUnmatchedDecision(cb)
	if strings.Contains(unmatched.text, "单独调用一次") || strings.Contains(unmatched.text, "直接调用一次") {
		t.Fatalf("strict unmatched decision still suggests direct call: %q", unmatched.text)
	}
	nearMiss := semanticToolsSearchNearMissDecision([]string{"web_fetc"}, true)
	if strings.Contains(nearMiss.text, "直接调用一次") {
		t.Fatalf("strict near-miss decision still suggests direct call: %q", nearMiss.text)
	}
}

func TestRealManagedAndDiscoveryPromptsRewriteAfterLateLlamaCppLearning(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"r1","model":"muse","system_fingerprint":"b13493-f0f7823a7","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer srv.Close()

	classifications := []intent.ClassificationResult{
		intent.ModelDiscoveryClassification(),
		{Primary: intent.LabelDocumentGenerate, Confidence: 0.95},
	}
	for i, cls := range classifications {
		loopCtx := &LoopContext{
			UserID:  "u",
			Runtime: RuntimeContext{SemanticIntent: &cls, Execution: ExecutionProfile{Reason: shortContinuationReason}},
		}
		if !loopContextIsSemanticManaged(loopCtx) {
			t.Fatalf("classification %v is not managed in this fixture", cls.Primary)
		}
		subCfg := corelib.MaclawLLMConfig{URL: fmt.Sprintf("%s/sub%d/v1", srv.URL, i), Model: "muse", Protocol: "openai"}
		h := &IMMessageHandler{standaloneConfig: &StandaloneConfig{LLMConfigFunc: func() corelib.MaclawLLMConfig { return subCfg }}}
		before := h.buildSystemPromptBaseWithExperienceContextLang("zh-Hans", false, lifecycle.EventContext{}, loopCtx, "帮我查资料整理文档")
		if strings.Contains(before, "当前模型服务严格按本次函数列表解析工具调用") || strings.Contains(before, "当前模型服务严格按函数列表解析工具调用") {
			t.Fatalf("unlearned endpoint prompt already strict for %v", cls.Primary)
		}
		wantDirectPhrase := "把它当普通工具**单独**调用一次"
		if intent.ClassificationIsModelDiscovery(cls) {
			wantDirectPhrase = "直接调用那个名字来请愿"
		}
		if !strings.Contains(before, wantDirectPhrase) {
			t.Fatalf("pre-learn fixture prompt lacks expected non-strict block (%q)", wantDirectPhrase)
		}

		if _, err := llm.DoOpenAIRequestWithOptions(t.Context(), subCfg, []interface{}{map[string]interface{}{"role": "user", "content": "hi"}}, nil, srv.Client(), llm.OpenAIChatRequestOptions{}); err != nil {
			t.Fatalf("learn endpoint %s: %v", subCfg.URL, err)
		}
		if !llm.LlamaCppStrictToolListParser(subCfg) {
			t.Fatalf("sub path base URL %s not learned via response fingerprint", subCfg.URL)
		}

		// Mid-turn path: BuildSystemPrompt rewrites the already-built prompt
		// (including the appended full Governed tools grant fence).
		withFence := ensureTurnGrantPromptFence(before, cls)
		if intent.ClassificationIsModelDiscovery(cls) {
			// Discovery uses modelDiscoveryGrantPromptFence (already needs-only).
			if !strings.Contains(withFence, "Governed tools:") && strings.Contains(withFence, "may be called once even though unlisted") {
				t.Fatal("unexpected unlisted direct call in discovery fence")
			}
		} else if !strings.Contains(withFence, "may be called once even though unlisted") {
			t.Fatalf("non-discovery full fence fixture missing unlisted petition clause")
		}
		cb := &sharedAgentLoopCallbacks{systemPrompt: withFence, llmCfg: subCfg}
		rewritten := cb.BuildSystemPrompt("帮我查资料整理文档", false)
		if strings.Contains(rewritten, "直接调用那个名字来请愿") || strings.Contains(rewritten, "把它当普通工具**单独**调用一次") {
			t.Fatalf("mid-turn rewritten prompt still teaches unlisted direct call (cls=%v):\n%s", cls.Primary, rewritten)
		}
		if strings.Contains(rewritten, "may be called once even though unlisted") || strings.Contains(rewritten, "An untried petitionable name is available: call it") {
			t.Fatalf("mid-turn rewritten prompt still contains direct-call grant fence (cls=%v)", cls.Primary)
		}
		if !strings.Contains(rewritten, "当前模型服务严格按本次函数列表解析工具调用") && !strings.Contains(rewritten, "当前模型服务严格按函数列表解析工具调用") {
			t.Fatalf("mid-turn rewritten prompt missing strict guidance (cls=%v):\n%s", cls.Primary, rewritten)
		}

		// Fresh prompt build after learning is strict from build time too.
		after := h.buildSystemPromptBaseWithExperienceContextLang("zh-Hans", false, lifecycle.EventContext{}, loopCtx, "帮我查资料整理文档")
		if strings.Contains(after, "直接调用那个名字来请愿") || strings.Contains(after, "把它当普通工具**单独**调用一次") {
			t.Fatalf("post-learn rebuilt prompt still non-strict (cls=%v)", cls.Primary)
		}

		// Mid-turn failover from llama.cpp (strict) to a non-strict model:
		// BuildSystemPrompt must return the standard prompt for the new endpoint
		// instead of leaving stale strict blocks (and their needs-only promise)
		// over a surface where non-discovery needs loading is now off.
		cloudCfg := corelib.MaclawLLMConfig{URL: fmt.Sprintf("http://cloud-%d.example.invalid/v1", i), Model: "cloud", Protocol: "openai"}
		cb.llmCfg = cloudCfg
		if cb.strictToolListModelParser() || cb.strictManagedSearchNeedsEnabled() {
			t.Fatal("non-strict cloud endpoint must not report strict parser")
		}
		failedOver := cb.BuildSystemPrompt("继续", false)
		if strings.Contains(failedOver, "严格按") || strings.Contains(failedOver, "current function list, so an unlisted call is rejected") {
			t.Fatalf("failover to non-strict model kept strict prompt blocks (cls=%v)", cls.Primary)
		}
		if !strings.Contains(failedOver, wantDirectPhrase) {
			t.Fatalf("failover to non-strict model did not restore standard petition rules (%q)", wantDirectPhrase)
		}
	}
}
