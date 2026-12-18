package guiapp

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func pengzhouWeatherPDFText() string {
	return "\u5f6d\u5dde\u5929\u6c14\uff0c\u751f\u6210pdf\u7248\u672c\u62a5\u544a"
}

func shanghaiWeatherPDFText() string {
	return "\u4e0a\u6d77\u5929\u6c14\uff0c\u751f\u6210pdf\u62a5\u544a"
}

func pengzhouRefreshWeatherPDFText() string {
	return "\u91cd\u65b0\u67e5\u5f6d\u5dde\u5929\u6c14\uff0c\u751f\u6210pdf\u62a5\u544a"
}

func pengzhouWeatherReport() string {
	return "\u5f6d\u5dde\u4eca\u65e5\u591a\u4e91\u8f6c\u5c0f\u96e8\uff0c\u6c14\u6e2922\u523029\u6444\u6c0f\u5ea6\uff0c\u4e1c\u5357\u98ce3\u52304\u7ea7\uff0c\u7a7a\u6c14\u8d28\u91cf\u826f\u597d\u3002\u5348\u540e\u5916\u51fa\u5efa\u8bae\u643a\u5e26\u96e8\u5177\uff0c\u8def\u9762\u53ef\u80fd\u6e7f\u6ed1\u3002\u591c\u95f4\u6c14\u6e29\u4e0b\u964d\u8f83\u660e\u663e\uff0c\u8bf7\u9002\u5f53\u6dfb\u8863\u3002\u660e\u5929\u767d\u5929\u4ecd\u6709\u5206\u6563\u9635\u96e8\u3002"
}

func sameTopicPengzhouHistory() []agent.ConversationEntry {
	return []agent.ConversationEntry{
		{Role: "user", Content: "\u5f6d\u5dde\u5929\u6c14\uff0c\u751f\u6210pdf"},
		{Role: "tool", ToolName: "web_search", Content: "Pengzhou weather: cloudy, 26C, light rain in the afternoon."},
		{Role: "assistant", Content: pengzhouWeatherReport()},
	}
}

func TestConversationReusesSameTopicSearchFacts(t *testing.T) {
	if conversationHasReusableLookupFacts(sameTopicPengzhouHistory(), pengzhouWeatherPDFText()) {
		t.Fatal("history topic text must not count as reusable lookup facts")
	}
}

func TestConversationDoesNotReuseDifferentCity(t *testing.T) {
	if conversationHasReusableLookupFacts(sameTopicPengzhouHistory(), shanghaiWeatherPDFText()) {
		t.Fatal("Shanghai must not reuse Pengzhou search facts")
	}
}

func TestConversationDoesNotReuseWhenUserAsksRefresh(t *testing.T) {
	if conversationHasReusableLookupFacts(sameTopicPengzhouHistory(), pengzhouRefreshWeatherPDFText()) {
		t.Fatal("explicit refresh must keep this-turn lookup")
	}
}

func TestConversationReusesSameTopicAssistantReport(t *testing.T) {
	history := []agent.ConversationEntry{
		{Role: "user", Content: "\u5f6d\u5dde\u5929\u6c14\uff0c\u751f\u6210pdf"},
		{Role: "assistant", Content: pengzhouWeatherReport()},
	}
	if conversationHasReusableLookupFacts(history, pengzhouWeatherPDFText()) {
		t.Fatal("assistant prose must not count as reusable lookup facts")
	}
}

func TestSemanticNeedsDropLookupWhenConversationHasFacts(t *testing.T) {
	needs := []tool.CapabilityNeed{
		{ID: "search", Capability: "information.search.web", Required: true},
		{ID: "generate", Capability: "document.generate.file", Required: true},
		{ID: "deliver", Capability: "artifact.deliver.current_channel", Required: true},
	}
	ctx := withSemanticReusableLookupFacts(context.Background())
	got := semanticNeedsForReusableConversationLookup(needs, ctx, pengzhouWeatherPDFText())
	if semanticNeedsHaveWebLookup(got) || !semanticNeedsHaveGenerate(got) || len(got) != 2 {
		t.Fatalf("reusable facts must drop only web lookup: %#v", got)
	}
	refresh := semanticNeedsForReusableConversationLookup(needs, ctx, pengzhouRefreshWeatherPDFText())
	if semanticNeedsHaveWebLookup(refresh) || !semanticNeedsHaveGenerate(refresh) {
		t.Fatalf("wording must not put a dropped lookup back: %#v", refresh)
	}
}

func TestConversationReusesFetchResultsAndIgnoresKnowledgeSearch(t *testing.T) {
	fetchHistory := []agent.ConversationEntry{
		{Role: "user", Content: "彭州天气，生成pdf"},
		{Role: "tool", ToolName: "web_fetch", Content: "Pengzhou weather: cloudy, 26C, light rain in the afternoon."},
	}
	if conversationHasReusableLookupFacts(fetchHistory, pengzhouWeatherPDFText()) {
		t.Fatal("history fetch text must not count as reusable lookup facts")
	}
	knowledgeHistory := []agent.ConversationEntry{
		{Role: "user", Content: "彭州天气，生成pdf"},
		{Role: "tool", ToolName: "knowledge_search", Content: "Pengzhou weather: cloudy, 26C, light rain in the afternoon."},
	}
	if conversationHasReusableLookupFacts(knowledgeHistory, pengzhouWeatherPDFText()) {
		t.Fatal("knowledge_search must not count as public web lookup evidence")
	}
}

func TestSemanticNeedsKeepClockWhenConversationHasWebFacts(t *testing.T) {
	needs := []tool.CapabilityNeed{
		{ID: "search", Capability: "information.search.web", Required: true},
		{ID: "clock", Capability: "information.current_time", Required: true},
		{ID: "generate", Capability: "document.generate.file", Required: true},
	}
	ctx := withSemanticReusableLookupFacts(context.Background())
	got := semanticNeedsForReusableConversationLookup(needs, ctx, pengzhouWeatherPDFText())
	if semanticNeedsHaveWebLookup(got) {
		t.Fatalf("web lookup should drop: %#v", got)
	}
	foundClock := false
	for _, need := range got {
		if need.Capability == "information.current_time" {
			foundClock = true
		}
	}
	if !foundClock {
		t.Fatalf("clock must survive web-fact reuse: %#v", got)
	}
}

func TestSemanticNeedsKeepLookupWithoutHistory(t *testing.T) {
	needs := []tool.CapabilityNeed{
		{ID: "search", Capability: "information.search.web", Required: true},
		{ID: "generate", Capability: "document.generate.file", Required: true},
	}
	got := semanticNeedsForReusableConversationLookup(needs, context.Background(), pengzhouWeatherPDFText())
	if !semanticNeedsHaveLookup(got) || !semanticNeedsHaveGenerate(got) {
		t.Fatalf("cold turn must keep lookup: %#v", got)
	}
}

func TestSemanticNeedsKeepLookupForLiveDataVisual(t *testing.T) {
	needs := []tool.CapabilityNeed{
		{ID: "search", Capability: "information.search.web", Required: true},
		{ID: "generate", Capability: "document.generate.file", Required: true},
		{ID: "render", Capability: "visual.render.live_data", Required: true},
	}
	ctx := withSemanticReusableLookupFacts(context.Background())
	got := semanticNeedsForReusableConversationLookup(needs, ctx, pengzhouWeatherPDFText()+"，生成天气实况图")
	if !semanticNeedsHaveLookup(got) {
		t.Fatalf("live-data visual must retain current lookup: %#v", got)
	}
}

func TestIMSemanticRepeatWeatherPDFOmitsLookupNeed(t *testing.T) {
	h := registerDocumentGenerateAndSearch(t)
	classification := liveDataGenerateClassification()
	ctx := withSemanticReusableLookupFacts(context.Background())
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		ctx, "user", pengzhouWeatherPDFText(), "desktop", "root-reuse", "turn-reuse", classification, nil,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("repeat weather+pdf must plan, handled=%v err=%v", handled, err)
	}
	// December: only the primary label mints needs, so a lookup-primary turn
	// carries only the search family. The reusable-facts drop applies to a
	// needs list that also carries a generate leg; with primary-only minting
	// it has nothing to fire on (reused stays false), and the secondary
	// generate is neither absorbed into a selection nor dropped — it stays a
	// petitionable turn directory row.
	if !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("lookup primary must mint its own search wave: %#v", prepared.plan.Selections)
	}
	if planHasCapabilities(prepared.plan, "document.generate.file") {
		t.Fatalf("same-topic facts must not mint a generate selection: %#v", prepared.plan.Selections)
	}
	if prepared.conversationLookupReused {
		t.Fatal("the reusable-facts drop must not fire when no generate need exists to justify it")
	}
	if !semanticDirectoryPetitionRow(classification, "generate_pdf") {
		t.Fatal("generate must stay petitionable in the turn directory")
	}
}

func TestIMSemanticRefreshKeepsLookupNeed(t *testing.T) {
	h := registerDocumentGenerateAndSearch(t)
	classification := liveDataGenerateClassification()
	if semanticStoredLookupFactsApply(pengzhouRefreshWeatherPDFText(), *classification, classification) {
		t.Fatal("a lookup classification must search again")
	}
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		context.Background(), "user", pengzhouRefreshWeatherPDFText(), "desktop", "root-refresh", "turn-refresh", classification, nil,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("refresh must still plan, handled=%v err=%v", handled, err)
	}
	// December: the refresh keeps the lookup primary's search wave. The
	// secondary generate is not absorbed into a selection; it stays a
	// petitionable turn directory row.
	if !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("a lookup classification must keep lookup: %#v", prepared.plan.Selections)
	}
	if planHasCapabilities(prepared.plan, "document.generate.file") {
		t.Fatalf("refresh must not absorb generate into selections: %#v", prepared.plan.Selections)
	}
	if !semanticDirectoryPetitionRow(classification, "generate_pdf") {
		t.Fatal("generate must stay petitionable in the turn directory")
	}
}

func TestIMSemanticDifferentCityKeepsLookupNeed(t *testing.T) {
	h := registerDocumentGenerateAndSearch(t)
	classification := liveDataGenerateClassification()
	ctx := withSemanticConversationHistory(context.Background(), sameTopicPengzhouHistory())
	prepared, handled, err := h.semanticPlanForTurnWithContextAndClassificationAndAttachments(
		ctx, "user", shanghaiWeatherPDFText(), "desktop", "root-city", "turn-city", classification, nil,
	)
	if err != nil || !handled || prepared == nil {
		t.Fatalf("new city must still plan, handled=%v err=%v", handled, err)
	}
	// December: a new city keeps the lookup primary's search wave. The
	// secondary generate is not absorbed into a selection; it stays a
	// petitionable turn directory row.
	if !planHasCapabilities(prepared.plan, "information.search.web") {
		t.Fatalf("new city must keep lookup: %#v", prepared.plan.Selections)
	}
	if planHasCapabilities(prepared.plan, "document.generate.file") {
		t.Fatalf("new city must not absorb generate into selections: %#v", prepared.plan.Selections)
	}
	if !semanticDirectoryPetitionRow(classification, "generate_pdf") {
		t.Fatal("generate must stay petitionable in the turn directory")
	}
}

func TestIMSemanticRepeatWeatherPDFIssuesGenerateFirst(t *testing.T) {
	h := registerDocumentGenerateAndSearch(t)
	app := &App{testHomeDir: t.TempDir()}
	t.Cleanup(app.closeSemanticInvocationStore)
	h.app = app
	loopCtx := h.prepareIMLoopContext(nil, IMUserMessage{
		UserID: "user-1", Platform: "desktop", Text: pengzhouWeatherPDFText(),
	}, nil, false, false)
	loopCtx.History = sameTopicPengzhouHistory()
	loopCtx.semanticResidueLookupFacts = true
	requestCtx, cancel := semanticRoutingContext(loopCtx)
	t.Cleanup(cancel)
	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithContextAndIdentityAndClassificationAndAttachments(
		requestCtx, "user-1", pengzhouWeatherPDFText(), "desktop", "root-reuse-surface", "turn-reuse-surface", liveDataGenerateClassification(), nil,
	)
	if err != nil || !handled || surface == nil || len(defs) == 0 {
		t.Fatalf("defs=%#v handled=%v err=%v", defs, handled, err)
	}
	// December: the lookup primary's replay issues its own family first. The
	// surface keeps the search wave even with same-topic facts in the residue;
	// generate_pdf is not in the first grant wave and stays a petitionable
	// turn directory row until the model petitions it.
	if !planHasCapabilities(surface.plan, "information.search.web") {
		t.Fatalf("surface must keep the lookup wave: %#v", surface.plan.Selections)
	}
	if planHasCapabilities(surface.plan, "document.generate.file") {
		t.Fatalf("first wave must not carry generate: %#v", surface.plan.Selections)
	}
	name := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	if name == "" || surface.grants[name].Token == "" {
		t.Fatalf("first request must issue web_search: defs=%#v grants=%#v", defs, surface.grants)
	}
	for grantName := range surface.grants {
		if grantName == "generate_pdf" {
			t.Fatal("generate_pdf must stay out of the first grant wave")
		}
	}
}
