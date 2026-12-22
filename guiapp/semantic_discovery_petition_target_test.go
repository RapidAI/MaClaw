package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func TestDiscoveryPetitionRenderRelaxesSiblingObligations(t *testing.T) {
	_, _, cb := turnDirectoryPlannedSurface(t, "北京天气。", intent.ModelDiscoveryClassification())
	cb.userText = "北京天气。"
	cb.contentRetrievalMemoryDone = true
	cb.contentRetrievalKnowledgeDone = true

	granted, message := cb.PetitionToolCall(semanticTrustedLiveDataVisualAdapter)
	surface := cb.semanticSurface
	if surface == nil {
		t.Fatal("petition left no surface")
	}
	if granted {
		t.Fatalf("renderer must wait for its lookup prerequisite before it is listed: granted=%v message=%q", granted, message)
	}
	if !strings.Contains(message, `"web_search"`) || strings.Contains(message, `"send_file"`) {
		t.Fatalf("petition message must name only the real lookup predecessor: %q", message)
	}

	var renderSel, searchSel *tool.PlannedSelection
	var deliverSel *tool.PlannedSelection
	for i := range surface.plan.Selections {
		selection := &surface.plan.Selections[i]
		switch selection.FitProof.MatchedCapability {
		case "visual.render.live_data":
			renderSel = selection
		case "information.search.web":
			searchSel = selection
		case agentservice.CapabilityArtifactDeliverCurrent:
			deliverSel = selection
		}
	}
	if renderSel == nil || searchSel == nil {
		t.Fatalf("render target and its search prerequisite must both be planned: selections=%#v", surface.plan.Selections)
	}
	requiresSearch := false
	for _, req := range renderSel.Requires {
		if req == searchSel.ID {
			requiresSearch = true
		}
	}
	if !requiresSearch {
		t.Fatalf("planner lookup→render Requires edge lost: render.Requires=%v search.ID=%s", renderSel.Requires, searchSel.ID)
	}
	if !searchSel.Optional {
		t.Fatal("prerequisite-only search must not be an independent required task obligation")
	}
	if deliverSel != nil && !deliverSel.Optional {
		t.Fatal("unpetitioned label-template delivery must not be a required task obligation")
	}
	if renderSel.Optional {
		t.Fatal("petitioned contract render target keeps its template obligation")
	}

	snapshot := cb.hopRunSnapshot()
	if snapshot == nil {
		t.Fatal("hop snapshot missing")
	}
	for _, step := range snapshot.Steps {
		if (step.SelectionID == searchSel.ID || (deliverSel != nil && step.SelectionID == deliverSel.ID)) && step.Required {
			t.Fatalf("optional sibling selection reported as a required step: %+v", step)
		}
	}

	searchName := semanticGrantNameForAdapter(surface, semanticTrustedWebSearchAdapter)
	if searchName == "" {
		t.Fatalf("ready search grant missing on first face after petition: grants=%#v", surface.grants)
	}
	if name := semanticGrantNameForAdapter(surface, semanticTrustedLiveDataVisualAdapter); name != "" {
		t.Fatalf("renderer granted before search ran: %q", name)
	}
	if got := cb.ExecuteTool(searchName, `{"query":"北京天气"}`); strings.Contains(got, "[system rejected]") {
		t.Fatalf("search execution failed: %q", got)
	}
	renderName, renderGrant := soleLiveSemanticGrantByAdapter(cb.semanticSurface, semanticTrustedLiveDataVisualAdapter)
	if renderName == "" || renderGrant.Token == "" {
		t.Fatalf("renderer did not unlock after prerequisite search ran: grants=%#v", cb.semanticSurface.grants)
	}
	if got := cb.ExecuteTool(renderName, `{}`); !strings.Contains(got, "PNG artifact published") {
		t.Fatalf("render execution failed: %q", got)
	}
	if cb.RequiredEffectUnsettled() {
		t.Fatalf("finished render left unrequested sibling obligations open: %+v", cb.hopRunSnapshot())
	}
}

func TestDiscoveryPetitionToolsSearchRenderKeepsSendFileOutOfBlockedPlans(t *testing.T) {
	_, _, cb := turnDirectoryPlannedSurface(t, "北京天气。", intent.ModelDiscoveryClassification())
	cb.userText = "北京天气。"

	out := semanticToolsSearchRun(cb, `{"query":"天气渲染成图","needs":["semantic_render_trusted_live_data"]}`)
	if strings.Contains(out, "send_file") {
		t.Fatalf("render-only petition must not drag send_file into planned/blocked rows: %s", out)
	}
	if strings.Contains(out, "已装载 semantic_render_trusted_live_data") {
		t.Fatalf("renderer cannot be callable before its lookup prerequisite: %s", out)
	}
	if !strings.Contains(out, "web_search") {
		t.Fatalf("tools_search result must point at the prerequisite web_search: %s", out)
	}
}

func TestRelaxUnpetitionedDiscoveryPetitionSiblingsPreservesParentBits(t *testing.T) {
	deliverCap := tool.CapabilityID("artifact.deliver.current_channel")
	plan := tool.ToolPlan{Selections: []tool.PlannedSelection{
		{ID: "search", NeedID: "need:search", Optional: false, FitProof: tool.FitProof{MatchedCapability: "information.search.web"}},
		{ID: "render", NeedID: "need:render", Optional: false, AdapterName: semanticTrustedLiveDataVisualAdapter, FitProof: tool.FitProof{MatchedCapability: "visual.render.live_data"}, Requires: []string{"search"}},
		{ID: "deliver_image", NeedID: "need:img", Optional: false, FitProof: tool.FitProof{MatchedCapability: deliverCap, QualifierBindings: map[string]string{"format": "image"}}, Requires: []string{"render"}},
		{ID: "parent_write", NeedID: "need:pw", Optional: false, FitProof: tool.FitProof{MatchedCapability: tool.CapabilityFSWriteLocal}},
	}}
	parent := tool.ToolPlan{Selections: []tool.PlannedSelection{plan.Selections[3]}}
	relaxUnpetitionedDiscoveryPetitionSiblings(&plan, parent, semanticPetitionTargetFor(semanticTrustedLiveDataVisualAdapter, "visual.render.live_data"))

	byID := map[string]tool.PlannedSelection{}
	for _, sel := range plan.Selections {
		byID[sel.ID] = sel
	}
	if len(byID) != 4 {
		t.Fatalf("sibling relaxation must not drop selections: %d", len(byID))
	}
	if !byID["search"].Optional || !byID["deliver_image"].Optional {
		t.Fatalf("unrequested siblings must become optional: %+v", plan.Selections)
	}
	if byID["render"].Optional || byID["parent_write"].Optional {
		t.Fatalf("target or parent obligation bit changed: %+v", plan.Selections)
	}
}

func TestPetitionSuccessorAndPlanCheckDistinguishDeliverFormat(t *testing.T) {
	deliverCap := tool.CapabilityID("artifact.deliver.current_channel")
	surface := &semanticCallSurface{
		completed: map[string]bool{},
		grants:    map[string]tool.InvocationGrant{"web_search": {SelectionID: "search", Token: "live"}},
		plan: tool.ToolPlan{Selections: []tool.PlannedSelection{
			{ID: "search", AdapterName: semanticTrustedWebSearchAdapter, FitProof: tool.FitProof{MatchedCapability: "information.search.web", QualifierBindings: map[string]string{"freshness": "current"}}},
			{ID: "render", AdapterName: semanticTrustedLiveDataVisualAdapter, FitProof: tool.FitProof{MatchedCapability: "visual.render.live_data"}, Requires: []string{"search"}},
			{ID: "deliver_image", AdapterName: "semantic_deliver_current_image", FitProof: tool.FitProof{MatchedCapability: deliverCap, QualifierBindings: map[string]string{"format": "image"}}, Requires: []string{"render"}},
		}},
	}
	cb := &sharedAgentLoopCallbacks{semanticSurface: surface}

	if !semanticPlanHasPetitionTarget(surface.plan, semanticPetitionTargetFor("send_image", deliverCap)) {
		t.Fatal("image deliver selection should match send_image target")
	}
	if semanticPlanHasPetitionTarget(surface.plan, semanticPetitionTargetFor("send_file", deliverCap)) {
		t.Fatal("image deliver selection must not count as send_file already planned")
	}
	if msg := cb.plannedSuccessorDenial("send_file", deliverCap); msg != "" {
		t.Fatalf("send_file must not inherit send_image predecessor wait: %q", msg)
	}
	if msg := cb.plannedSuccessorDenial("send_image", deliverCap); msg == "" || !strings.Contains(msg, `"web_search"`) {
		t.Fatalf("send_image must still report its own predecessor chain: %q", msg)
	}
}

func TestSemanticLookupEvidenceAcceptsWebFetchAndKeepsUntrustedOut(t *testing.T) {
	cb := &sharedAgentLoopCallbacks{}
	fetch := tool.PlannedSelection{FitProof: tool.FitProof{MatchedCapability: tool.CapabilityInformationFetchWeb}}
	body := "Fetched web evidence.\nTitle: weather\n\nBeijing clear -6.6C"
	cb.recordSemanticLookupEvidence(fetch, body)
	if cb.semanticLookupEvidence != body {
		t.Fatalf("web_fetch body not recorded as lookup evidence: %q", cb.semanticLookupEvidence)
	}
	worklog := tool.PlannedSelection{FitProof: tool.FitProof{MatchedCapability: tool.CapabilityRecordReadWorklog}}
	cb.recordSemanticLookupEvidence(worklog, "non web body")
	if cb.semanticLookupEvidence != body {
		t.Fatalf("non-web capability overwrote lookup evidence: %q", cb.semanticLookupEvidence)
	}
}
