package guiapp

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/intent"
	"github.com/RapidAI/CodeClaw/corelib/tool"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

func TestIMSemanticUserProfileUsesClosedHostAdapter(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.closeSemanticInvocationStore()
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "on")

	h := &IMMessageHandler{
		app:               app,
		registry:          NewToolRegistry(),
		unifiedClassifier: semanticClassifierForLabel(t, intent.LabelConfigManage),
	}
	registerBuiltinTools(h.registry, h)

	defs, surface, handled, err := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-profile-1", "查看并修改我的用户画像", "lansenger", "root-profile", "turn-profile", configManageClassification(),
	)
	if err != nil || !handled || surface == nil || len(defs) < 2 {
		t.Fatalf("defs=%#v handled=%v surface=%#v err=%v", defs, handled, surface, err)
	}

	var profileSelection *tool.PlannedSelection
	var profileDef map[string]interface{}
	for i := range surface.plan.Selections {
		sel := surface.plan.Selections[i]
		if sel.AdapterName == semanticTrustedUserProfileAdapter {
			profileSelection = &sel
			profileDef = defs[i]
			break
		}
	}
	if profileSelection == nil || profileSelection.FitProof.MatchedCapability != tool.CapabilityProfileManageUser {
		t.Fatalf("expected semantic_manage_user_profile selection, got selections=%+v", surface.plan.Selections)
	}
	modelName := extractToolName(profileDef)
	cb := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface}

	// Direct adapter call must fail closed (does not consume the model grant).
	if got := cb.ExecuteTool(semanticTrustedUserProfileAdapter, `{"action":"view"}`); !strings.Contains(got, "selection_not_authorized") {
		t.Fatalf("direct adapter call=%q", got)
	}

	// Valid correct call executes end-to-end against principal's own profile.
	got := cb.ExecuteTool(modelName, `{"action":"correct","dimension":"preferred_languages","value":"Rust"}`)
	if !strings.Contains(got, "preferred_languages") || !strings.Contains(got, "Rust") {
		t.Fatalf("correct result=%q", got)
	}
	// Verify persisted under principal "user-profile-1" and NOT leaking to desktop-user.
	p1 := app.userModelForOwner("user-profile-1").GetProfile()
	if got := p1.PreferredLanguages.DisplayValue(); !strings.Contains(got, "Rust") {
		t.Fatalf("principal profile missing Rust: %q", got)
	}
	pDesk := app.userModelForOwner(desktopUserID).GetProfile()
	if got := pDesk.PreferredLanguages.DisplayValue(); strings.Contains(got, "Rust") {
		t.Fatalf("desktop profile leaked principal mutation: %q", got)
	}

	// Unknown field on a fresh surface must be rejected fail-closed.
	defs2, surface2, handled2, err2 := h.semanticCallSurfaceForSharedTurnWithIdentityAndClassification(
		"user-profile-1", "查看我的用户画像", "lansenger", "root-profile-2", "turn-profile-2", configManageClassification(),
	)
	if err2 != nil || !handled2 || surface2 == nil {
		t.Fatalf("surface2 err=%v handled=%v", err2, handled2)
	}
	var modelName2 string
	for i, sel := range surface2.plan.Selections {
		if sel.AdapterName == semanticTrustedUserProfileAdapter {
			modelName2 = extractToolName(defs2[i])
			break
		}
	}
	cb2 := &sharedAgentLoopCallbacks{handler: h, semanticSurface: surface2}
	if got := cb2.ExecuteTool(modelName2, `{"action":"view","provider":"zhipu"}`); !strings.Contains(got, "parameter_unknown_field") && !strings.Contains(got, "parameter_reserved_field") {
		t.Fatalf("forged field=%q", got)
	}
}

func TestIMSemanticUserProfileActionsAndKillSwitch(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	h := &IMMessageHandler{app: app}

	// Kill switch off must refuse without opening/mutating profile.
	t.Setenv(user.ProfileModeEnvVar, "off")
	offResp, err := h.administerTrustedUserProfile("user-off", "view", "", "")
	if err != nil || !strings.Contains(offResp, "关闭状态") {
		t.Fatalf("offResp=%q err=%v", offResp, err)
	}

	// Enable on-mode and exercise correct -> view -> remove -> reset.
	t.Setenv(user.ProfileModeEnvVar, "on")
	if out, err := h.administerTrustedUserProfile("user-ops", "correct", user.DimensionTaboos, "生成 PDF"); err != nil || !strings.Contains(out, "PDF") {
		t.Fatalf("correct taboo=%q err=%v", out, err)
	}
	if out, err := h.administerTrustedUserProfile("user-ops", "view", "", ""); err != nil || !strings.Contains(out, "PDF") {
		t.Fatalf("view=%q err=%v", out, err)
	}
	if out, err := h.administerTrustedUserProfile("user-ops", "remove", user.DimensionTaboos, "PDF"); err != nil || !strings.Contains(out, "已从") {
		t.Fatalf("remove=%q err=%v", out, err)
	}
	if out, err := h.administerTrustedUserProfile("user-ops", "reset", user.DimensionTaboos, ""); err != nil || !strings.Contains(out, "已重置") {
		t.Fatalf("reset=%q err=%v", out, err)
	}
	if _, err := h.administerTrustedUserProfile("", "view", "", ""); err == nil || !strings.Contains(err.Error(), "trusted_user_profile_principal_required") {
		t.Fatalf("missing principal err=%v", err)
	}
}
