package guiapp

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/tool"
)

func trustedOfficeWriteSheets() map[string]interface{} {
	return map[string]interface{}{
		"sheets": []interface{}{
			map[string]interface{}{
				"name": "Sheet1",
				"rows": []interface{}{
					[]interface{}{map[string]interface{}{"value": "cell"}},
				},
			},
		},
	}
}

// The managed office write used to decide the outcome by searching the tool's
// prose for 缺少/错误/失败. An empty sheet set fails with none of those words,
// so the adapter announced a spreadsheet it had never created.
func TestTrustedOfficeWriteDoesNotAnnounceASpreadsheetItNeverWrote(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace

	got, err := h.writeTrustedOffice(principal, "book.xlsx", map[string]interface{}{"sheets": []interface{}{}})
	if err == nil {
		t.Fatalf("empty sheet set reported success=%q", got)
	}
	if !strings.Contains(err.Error(), "trusted_office_write_failed") {
		t.Fatalf("err=%v", err)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "book.xlsx")); statErr == nil {
		t.Fatal("a failed write must not leave a spreadsheet behind")
	}
}

// The success line carries the path, so scanning it for those same words let a
// filename overrule a write that had already happened.
func TestTrustedOfficeWriteJudgesTheWriteAndNotTheFilename(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace

	got, err := h.writeTrustedOffice(principal, "失败统计.xlsx", trustedOfficeWriteSheets())
	if err != nil {
		t.Fatalf("write=%q err=%v", got, err)
	}
	if !strings.Contains(got, "失败统计.xlsx") || strings.Contains(got, workspace) {
		t.Fatalf("write=%q", got)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "失败统计.xlsx")); statErr != nil {
		t.Fatalf("spreadsheet missing: %v", statErr)
	}
}

func TestTrustedOfficeWriteArgsAllowedAdmitsExactlyOneDocumentForm(t *testing.T) {
	// Presentation form: path + slides (+ optional title/subtitle).
	path, data, err := semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path":  "deck.pptx",
		"title": "生日会",
		"slides": []interface{}{
			map[string]interface{}{"title": "封面", "bullets": []interface{}{"第一条"}},
		},
	})
	if err != nil || path != "deck.pptx" || data["slides"] == nil || data["title"] != "生日会" {
		t.Fatalf("presentation form: path=%q data=%#v err=%v", path, data, err)
	}
	if _, data, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "deck.pptx", "theme": " warm ", "purpose": " 生日 ", "title": "生日会",
		"slides": []interface{}{map[string]interface{}{
			"title": "目录", "layout": "agenda", "kicker": "01",
			"bullets": []interface{}{"成长"},
		}},
	}); err != nil || data["theme"] != "warm" || data["purpose"] != "生日" {
		t.Fatalf("theme and purpose must pass through: data=%#v err=%v", data, err)
	}
	// Spreadsheet form still admitted.
	if _, data, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "book.xlsx", "sheets": []interface{}{},
	}); err != nil || data["sheets"] == nil {
		t.Fatalf("spreadsheet form: data=%#v err=%v", data, err)
	}
	// Mixed, missing, or smuggled forms are rejected before the adapter runs.
	for _, args := range []map[string]interface{}{
		{"path": "x", "sheets": []interface{}{}, "slides": []interface{}{}},
		{"path": "x"},
		{"path": "x", "slides": []interface{}{}, "action": "write_pptx"},
		{"path": 42, "slides": []interface{}{}},
	} {
		if _, _, err := semanticTrustedOfficeWriteArgsAllowed(args); err == nil {
			t.Fatalf("args %#v must be rejected", args)
		}
	}
}

// Regression for the 2026-08-26 birthday-deck turn: the rendered schema
// declares sheets and slides side by side, so the model sent the unused form
// as an empty array (and on retry, both forms as stringified JSON). The
// strict either/or admission burned the one-shot grant on that correctable
// shape, the tool vanished mid-turn, and the deck was never written. An
// empty unused form must be dropped, and stringified arrays unwrapped.
func TestTrustedOfficeWriteArgsAllowedDropsEmptyUnusedForm(t *testing.T) {
	slide := map[string]interface{}{"title": "封面", "bullets": []interface{}{"生日快乐"}}
	sheet := map[string]interface{}{"name": "s1", "rows": []interface{}{[]interface{}{"a"}}}

	// slides + empty sheets array → presentation.
	path, data, err := semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "deck.pptx", "slides": []interface{}{slide}, "sheets": []interface{}{},
	})
	if err != nil || path != "deck.pptx" || data["slides"] == nil {
		t.Fatalf("empty unused sheets: path=%q data=%#v err=%v", path, data, err)
	}
	// sheets + null slides → spreadsheet.
	if _, data, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "book.xlsx", "sheets": []interface{}{sheet}, "slides": nil,
	}); err != nil || data["sheets"] == nil {
		t.Fatalf("null unused slides: data=%#v err=%v", data, err)
	}
	// Both forms as stringified JSON (empty sheets string) → presentation,
	// with the slides string unwrapped into an array.
	_, data, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "deck.pptx", "slides": `[{"title":"封面","bullets":["快乐"]}]`, "sheets": "[]",
	})
	if err != nil {
		t.Fatalf("stringified forms: err=%v", err)
	}
	slides, ok := data["slides"].([]interface{})
	if !ok || len(slides) != 1 {
		t.Fatalf("stringified slides not unwrapped: %#v", data["slides"])
	}
	// Two non-empty forms stay a genuine mix and are rejected.
	if _, _, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{
		"path": "x", "slides": []interface{}{slide}, "sheets": []interface{}{sheet},
	}); err == nil {
		t.Fatal("two non-empty forms must be rejected")
	}
}

// The pre-canonicalization wash must turn the two shapes observed on
// 2026-08-26 into schema-valid arguments before validation can burn the
// one-shot grant, and must leave genuinely invalid content untouched.
func TestSemanticOfficeWriteInvocationArgsWashesUnusedAndStringifiedForms(t *testing.T) {
	parse := func(s string) map[string]interface{} {
		out := map[string]interface{}{}
		if err := json.Unmarshal([]byte(s), &out); err != nil {
			t.Fatalf("washed args are not JSON: %v", err)
		}
		return out
	}
	// slides + empty sheets array → sheets key dropped.
	got := semanticOfficeWriteInvocationArgs(`{"path":"deck.pptx","slides":[{"title":"封面"}],"sheets":[]}`)
	parsed := parse(got)
	if _, ok := parsed["sheets"]; ok {
		t.Fatalf("empty unused sheets must be dropped: %s", got)
	}
	if slides, ok := parsed["slides"].([]interface{}); !ok || len(slides) != 1 {
		t.Fatalf("slides lost: %s", got)
	}
	// Both forms stringified → slides unwrapped, empty sheets dropped.
	got = semanticOfficeWriteInvocationArgs(`{"path":"deck.pptx","slides":"[{\"title\":\"封面\"}]","sheets":"[]","title":"生日"}`)
	parsed = parse(got)
	if _, ok := parsed["sheets"]; ok {
		t.Fatalf("stringified empty sheets must be dropped: %s", got)
	}
	if _, ok := parsed["slides"].([]interface{}); !ok {
		t.Fatalf("stringified slides must be unwrapped: %s", got)
	}
	// sheets + null slides → slides key dropped, sheets kept.
	got = semanticOfficeWriteInvocationArgs(`{"path":"book.xlsx","sheets":[{"name":"s","rows":[["a"]]}],"slides":null}`)
	parsed = parse(got)
	if _, ok := parsed["slides"]; ok {
		t.Fatalf("null unused slides must be dropped: %s", got)
	}
	// Genuinely mixed content passes through untouched (fail closed later).
	mixed := `{"path":"x","slides":[{"title":"a"}],"sheets":[{"name":"s","rows":[["a"]]}]}`
	if got := semanticOfficeWriteInvocationArgs(mixed); got != mixed {
		t.Fatalf("genuine mix must pass through unchanged: %s", got)
	}
	// Garbage passes through untouched.
	garbage := `not json`
	if got := semanticOfficeWriteInvocationArgs(garbage); got != garbage {
		t.Fatalf("garbage must pass through unchanged: %s", got)
	}
}

func TestTrustedOfficeWriteRendersPresentationNatively(t *testing.T) {
	h := &IMMessageHandler{}
	workspace := t.TempDir()
	principal := desktopUserID + ":" + workspace

	got, err := h.writeTrustedOffice(principal, "生日会.pptx", map[string]interface{}{
		"title": "庆祝布偶宝宝5岁生日",
		"slides": []interface{}{
			map[string]interface{}{"title": "关于布偶宝宝", "bullets": []interface{}{"温顺粘人", "蓝眼睛长毛"}},
		},
	})
	if err != nil {
		t.Fatalf("write=%q err=%v", got, err)
	}
	if !strings.Contains(got, "Wrote presentation") || !strings.Contains(got, "生日会.pptx") {
		t.Fatalf("write=%q", got)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "生日会.pptx")); statErr != nil {
		t.Fatalf("presentation missing: %v", statErr)
	}
}

// Regression for the 2026-08-25 production failure "office pptx 生成失败:
// trusted_file_write_path_unavailable" on the main local tab. The tab's
// 切换目录 choice is stored in the global working_directory config, not in the
// per-owner binding map, so a plain desktop-user principal resolved to an
// empty workspace and every managed office write was rejected.
func TestTrustedOfficeWriteUsesConfiguredMainTabWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workspace := filepath.Join(t.TempDir(), "个人介绍")
	if err := app.SetTabWorkingDir("", workspace); err != nil {
		t.Fatalf("SetTabWorkingDir main tab: %v", err)
	}
	h := &IMMessageHandler{app: app}

	if got := trustedPrincipalBoundWorkspace(h, desktopUserID); got != filepath.Clean(workspace) {
		t.Fatalf("main tab trusted workspace = %q, want %q", got, workspace)
	}
	got, err := h.writeTrustedOffice(desktopUserID, "布偶宝宝5岁生日.pptx", map[string]interface{}{
		"title": "我家布偶宝宝5岁生日",
		"slides": []interface{}{
			map[string]interface{}{"title": "封面", "bullets": []interface{}{"生日快乐"}},
		},
	})
	if err != nil {
		t.Fatalf("write=%q err=%v", got, err)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "布偶宝宝5岁生日.pptx")); statErr != nil {
		t.Fatalf("presentation missing in the configured tab directory: %v", statErr)
	}
}

// Expert tabs without a private override dynamically follow the main
// assistant directory (the chip shows "默认"). Writes must land there —
// 2026-09-20: 完全控制 + working dir F:\个人介绍 still rejected
// write_file(F:\个人介绍\*.svg) with trusted_file_write_path_rejected
// because the expert was sandboxed under session-workspaces.
func TestTrustedPrincipalBoundWorkspaceMatchesDisplayedExpertWorkingDir(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workspace := filepath.Join(t.TempDir(), "个人介绍")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.SetTabWorkingDir("", workspace); err != nil {
		t.Fatalf("SetTabWorkingDir main tab: %v", err)
	}
	h := &IMMessageHandler{app: app}

	expert := expertSessionUserID("pkgexp-ccdd9894551b33e7cf2c1055fa61f5b5")
	got := trustedPrincipalBoundWorkspace(h, expert)
	if got != filepath.Clean(workspace) {
		t.Fatalf("expert trusted workspace = %q, want displayed dir %q", got, workspace)
	}
	if displayed := app.EffectiveWorkingDirForOwner(expert); got != displayed {
		t.Fatalf("trusted workspace %q must match EffectiveWorkingDirForOwner %q", got, displayed)
	}
	if cwd := h.resolveToolWorkDirForOwner("", expert); cwd != got {
		t.Fatalf("prompt/cwd %q must match trusted writes %q", cwd, got)
	}
	if trimmed := trustedPrincipalBoundWorkspace(h, "  "+expert+"  "); trimmed != got {
		t.Fatalf("whitespace-padded principal must resolve identically: %q vs %q", trimmed, got)
	}
	if other := trustedPrincipalBoundWorkspace(h, expertSessionUserID("pptx-maker")); other != got {
		t.Fatalf("unset expert tabs inherit the same displayed dir, got %q vs %q", other, got)
	}
	if got := trustedPrincipalBoundWorkspace(h, ""); got != "" {
		t.Fatalf("empty principal must stay unavailable, got %q", got)
	}

	absSVG := filepath.Join(workspace, "laya_vs_bert_architecture.svg")
	written, err := h.writeTrustedFile(expert, absSVG, "<svg xmlns='http://www.w3.org/2000/svg'/>", "")
	if err != nil {
		t.Fatalf("absolute advertised path write=%q err=%v", written, err)
	}
	if _, statErr := os.Stat(absSVG); statErr != nil {
		t.Fatalf("svg missing in displayed dir: %v", statErr)
	}
	scratch := filepath.Join(workspace, ".maclaw-tmp", "laya_vs_bert_architecture.svg")
	if _, err := h.writeTrustedFile(expert, scratch, "<svg/>", ""); err != nil {
		t.Fatalf("scratch under displayed dir err=%v", err)
	}
	outside := filepath.Join(filepath.Dir(workspace), "escape.svg")
	_, outsideErr := h.writeTrustedFile(expert, outside, "nope", "")
	if outsideErr == nil || !strings.Contains(outsideErr.Error(), "trusted_file_write_path_rejected") {
		t.Fatalf("path outside displayed dir err=%v", outsideErr)
	}
	wantBase, absErr := filepath.Abs(workspace)
	if absErr != nil {
		t.Fatal(absErr)
	}
	wantBase = normalizeProjectSessionPath(wantBase)
	if !strings.Contains(outsideErr.Error(), wantBase) {
		t.Fatalf("rejection must name the writable dir %q: %v", wantBase, outsideErr)
	}

	expertDir := filepath.Join(t.TempDir(), "expert-private")
	if err := os.MkdirAll(expertDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.SetTabWorkingDir("expert-pkgexp-ccdd9894551b33e7cf2c1055fa61f5b5", expertDir); err != nil {
		t.Fatalf("SetTabWorkingDir expert: %v", err)
	}
	if got := trustedPrincipalBoundWorkspace(h, expert); got != filepath.Clean(expertDir) {
		t.Fatalf("explicit expert override = %q, want %q", got, expertDir)
	}
	if cwd := h.resolveToolWorkDirForOwner("", expert); cwd != filepath.Clean(expertDir) {
		t.Fatalf("prompt/cwd after override = %q, want %q", cwd, expertDir)
	}
	if got := trustedPrincipalBoundWorkspace(h, desktopUserID); got != filepath.Clean(workspace) {
		t.Fatalf("main tab dir changed by expert override: got %q, want %q", got, workspace)
	}
}

// Regression for the 2026-09-15 production failure: an expert session
// (desktop-user:expert:builtin-pptx-maker) has no explicit tab bind and no
// project path in its owner id, so write_file failed with
// trusted_file_write_path_unavailable while the turn injection told the
// model "bash, write_file 可用". The write must land in the displayed
// working directory the expert tab inherits.
func TestTrustedFileWriteWorksForExpertSessionOwner(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workspace := filepath.Join(t.TempDir(), "个人介绍")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := app.SetTabWorkingDir("", workspace); err != nil {
		t.Fatalf("SetTabWorkingDir main tab: %v", err)
	}
	h := &IMMessageHandler{app: app}
	principal := expertSessionUserID("builtin-pptx-maker")

	written, err := h.writeTrustedFile(principal, "notes.txt", "hello expert", "")
	if err != nil {
		t.Fatalf("write=%q err=%v", written, err)
	}
	if trustedPrincipalBoundWorkspace(h, principal) != filepath.Clean(workspace) {
		t.Fatalf("expert write workspace = %q, want %q", trustedPrincipalBoundWorkspace(h, principal), workspace)
	}
	if _, statErr := os.Stat(filepath.Join(workspace, "notes.txt")); statErr != nil {
		t.Fatalf("file missing in the displayed workspace: %v", statErr)
	}
}

func TestTrustedOwnerWorkspaceDirNameSanitizesAndDisambiguates(t *testing.T) {
	a := trustedOwnerWorkspaceDirName("desktop-user:expert:builtin-pptx-maker")
	if strings.ContainsAny(a, `:`) {
		t.Fatalf("dir name must not contain Windows-illegal characters: %q", a)
	}
	if a == "desktop-user:expert:builtin-pptx-maker" {
		t.Fatalf("dir name must differ from the raw owner id")
	}
	if got := trustedOwnerWorkspaceDirName("a:b"); got == trustedOwnerWorkspaceDirName("a_b") {
		t.Fatalf("distinct owner ids must not collide: %q", got)
	}
	if got := trustedOwnerWorkspaceDirName("same"); got != trustedOwnerWorkspaceDirName("same") {
		t.Fatalf("dir name must be deterministic: %q vs %q", got, trustedOwnerWorkspaceDirName("same"))
	}
}

// The managed office write produces a real workspace file but no file_base64
// marker, so without host registration the chat showed nothing and the user
// asked "ppt在哪？" after the assistant announced the deck. A successful write
// must record the produced artifact as a delivered path.
func TestTrustedOfficeWriteRegistersProducedArtifactForDelivery(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workspace := filepath.Join(t.TempDir(), "个人介绍")
	if err := app.SetTabWorkingDir("", workspace); err != nil {
		t.Fatalf("SetTabWorkingDir main tab: %v", err)
	}
	h := &IMMessageHandler{app: app}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: desktopUserID}

	got := callbacks.executeTrustedOfficeWrite(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"path":"布偶宝宝5岁生日.pptx","title":"生日","slides":[{"title":"封面","bullets":["快乐"]}]}`),
	}, false)
	if !strings.Contains(got, "Wrote presentation") {
		t.Fatalf("write=%q", got)
	}
	want := filepath.Join(workspace, "布偶宝宝5岁生日.pptx")
	abs, err := filepath.Abs(want)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range callbacks.deliveredPaths {
		if p == abs {
			found = true
		}
	}
	if !found {
		t.Fatalf("produced deck not registered for delivery: deliveredPaths=%v want %q", callbacks.deliveredPaths, abs)
	}
}

// A path-only office call is schema-legal (path is the only required field)
// and used to be rejected inside the adapter, after Admit. That stored a
// failed execution, so the Word file written afterwards could not discharge
// the office need. The refusal belongs to canonicalization, before Admit.
func TestOfficeFormRefusalIsPreAdmission(t *testing.T) {
	if err := semanticOfficeWriteFormAdmission(nil); err == nil || !strings.Contains(err.Error(), "arguments must be an object") || !strings.Contains(err.Error(), "refused before execution") {
		t.Fatalf("nil office arguments err=%v", err)
	}
	if err := semanticOfficeWriteFormAdmission([]byte("null")); err == nil || !strings.Contains(err.Error(), "arguments must be an object") {
		t.Fatalf("null office arguments err=%v", err)
	}
	if err := semanticOfficeWriteFormAdmission([]byte("[]")); err == nil || !strings.Contains(err.Error(), "arguments must be an object") {
		t.Fatalf("array office arguments err=%v", err)
	}
	schema := semanticTrustedOfficeWriteInvocationSchema()
	auth, err := tool.NewParameterAuthorization(schema)
	if err != nil {
		t.Fatal(err)
	}
	cb := &sharedAgentLoopCallbacks{semanticSurface: &semanticCallSurface{
		parameterSchemas: map[string]map[string]interface{}{
			semanticTrustedOfficeWriteAdapter: schema,
		},
	}}
	selection := tool.PlannedSelection{
		AdapterName:            semanticTrustedOfficeWriteAdapter,
		FitProof:               tool.FitProof{MatchedCapability: tool.CapabilityDocumentWriteOffice},
		ParameterAuthorization: auth,
	}
	// The same .docx call that used to be refused (the adapter had no Word
	// form, 2026-12-21 resume incident) is now a legal Word write. Only the
	// document-less shape is still refused, before Admit, with a Word hint.
	_, err = cb.semanticCanonicalArguments(selection, `{"path":"F:\\resume\\resume-inference-engine.docx","title":"马勇 简历","purpose":"工作简历 Word 版","subtitle":""}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_office_write_arguments_rejected") || !strings.Contains(err.Error(), "a .docx path needs document") || !strings.Contains(err.Error(), "refused before execution") {
		t.Fatalf("path-only office call err=%v", err)
	}
	resumed, err := cb.semanticCanonicalArguments(selection, `{"path":"F:\\resume\\resume-inference-engine.docx","document":{"title":"马勇 简历","blocks":[{"type":"heading1","text":"马勇"},{"type":"para","text":"工作经历"}]}}`)
	if err != nil {
		t.Fatalf("word document form rejected: %v", err)
	}
	if !strings.Contains(string(resumed.CanonicalJSON), `"document"`) {
		t.Fatalf("canonical=%s", resumed.CanonicalJSON)
	}
	_, err = cb.semanticCanonicalArguments(selection, `{"path":"F:\\resume\\resume-inference-engine.docx","slides":[{"title":"封面"}]}`)
	if err == nil || !strings.Contains(err.Error(), "slides writes a .pptx presentation, not .docx") {
		t.Fatalf("docx path with slides err=%v", err)
	}
	_, err = cb.semanticCanonicalArguments(selection, `{"path":"resume.docx","sheets":[{"name":"S","rows":[["a"]]}]}`)
	if err == nil || !strings.Contains(err.Error(), "sheets writes an .xlsx spreadsheet, not .docx") {
		t.Fatalf("docx path with sheets err=%v", err)
	}
	if _, _, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{"path": "resume.ppt"}); err == nil || !strings.Contains(err.Error(), ".ppt is not a spreadsheet, presentation, or Word document") {
		t.Fatalf("legacy presentation path err=%v", err)
	}
	if _, _, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{"path": "deck.pptx"}); err == nil || !strings.Contains(err.Error(), "a .pptx path needs slides") {
		t.Fatalf("pptx path without slides err=%v", err)
	}
	if _, _, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{"path": "book.xlsx"}); err == nil || !strings.Contains(err.Error(), "an .xlsx path needs sheets") {
		t.Fatalf("xlsx path without sheets err=%v", err)
	}
	if _, _, err = semanticTrustedOfficeWriteArgsAllowed(map[string]interface{}{"path": "essay.docx"}); err == nil || !strings.Contains(err.Error(), "a .docx path needs document") {
		t.Fatalf("docx path without document err=%v", err)
	}
	_, err = cb.semanticCanonicalArguments(selection, `{"path":"deck.pptx","sheets":[{"name":"S","rows":[["a"]]}],"slides":[{"title":"封面"}]}`)
	if err == nil || !strings.Contains(err.Error(), "trusted_office_write_arguments_rejected") {
		t.Fatalf("mixed office call err=%v", err)
	}
	washed, err := cb.semanticCanonicalArguments(selection, `{"path":"deck.pptx","slides":[{"title":"封面"}],"sheets":[]}`)
	if err != nil {
		t.Fatalf("empty unused sheets rejected before admission: %v", err)
	}
	if strings.Contains(string(washed.CanonicalJSON), `"sheets"`) {
		t.Fatalf("empty sheets survived wash: %s", washed.CanonicalJSON)
	}
	got, err := cb.semanticCanonicalArguments(selection, `{"path":"deck.pptx","slides":[{"title":"封面"}]}`)
	if err != nil {
		t.Fatalf("slides form rejected: %v", err)
	}
	if !strings.Contains(string(got.CanonicalJSON), `"slides"`) {
		t.Fatalf("canonical=%s", got.CanonicalJSON)
	}
}

// The 2026-12-21 incident: a Word-essay request produced an improvised xlsx
// "备份" and later a PDF because the host had no Word writer anywhere in the
// document surface. The managed adapter now writes the .docx the document
// form names, registers it for delivery, and publishes the WordprocessingML
// artifact the dependent send_file grant consumes.
func TestTrustedOfficeWriteRendersWordDocumentNatively(t *testing.T) {
	app := newProjectSearchTestApp(t)
	workspace := filepath.Join(t.TempDir(), "实践小论文")
	if err := app.SetTabWorkingDir("", workspace); err != nil {
		t.Fatalf("SetTabWorkingDir main tab: %v", err)
	}
	h := &IMMessageHandler{app: app}
	callbacks := &sharedAgentLoopCallbacks{handler: h, userID: desktopUserID}

	got := callbacks.executeTrustedOfficeWrite(tool.PlannedSelection{}, tool.CanonicalRequest{
		CanonicalJSON: []byte(`{"path":"党史馆观后感.docx","document":{"title":"在历史现场汲取前行力量","byline":"马克思主义学院　学号：26371126","blocks":[{"type":"heading2","text":"参观的第一展区"},{"type":"para","text":"展厅里的光线被调得很柔和。"}]}}`),
	}, false)
	if !strings.Contains(got, "Wrote Word document") {
		t.Fatalf("write=%q", got)
	}
	want := filepath.Join(workspace, "党史馆观后感.docx")
	abs, err := filepath.Abs(want)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range callbacks.deliveredPaths {
		if p == abs {
			found = true
		}
	}
	if !found {
		t.Fatalf("produced Word document not registered for delivery: deliveredPaths=%v want %q", callbacks.deliveredPaths, abs)
	}
	if mime, ok := semanticOfficeArtifactMIME(abs); !ok || mime != "application/vnd.openxmlformats-officedocument.wordprocessingml.document" {
		t.Fatalf("artifact mime=%q ok=%v", mime, ok)
	}
	// The written file is a real WordprocessingML package.
	document, readErr := os.ReadFile(abs)
	if readErr != nil {
		t.Fatalf("read written docx: %v", readErr)
	}
	reader, zipErr := zip.NewReader(bytes.NewReader(document), int64(len(document)))
	if zipErr != nil {
		t.Fatalf("written file is not a zip package: %v", zipErr)
	}
	names := map[string]bool{}
	for _, file := range reader.File {
		names[file.Name] = true
	}
	if !names["word/document.xml"] || !names["[Content_Types].xml"] {
		t.Fatalf("docx parts missing: %v", names)
	}
}

// A Word request must not be answered by producing the wrong office format.
// The mixed-form rejection happens before any grant is consumed, and a
// genuine mix (document + sheets, both non-empty) is refused as ambiguous.
func TestOfficeWordFormRejectsSpreadsheetMix(t *testing.T) {
	err := semanticOfficeWriteFormAdmission([]byte(`{"path":"党史馆观后感.docx","document":{"blocks":[{"type":"para","text":"正文"}]},"sheets":[{"name":"观后感","rows":[["全文已排版为 Word 文档"]]}]}`))
	if err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("mixed forms err=%v", err)
	}
	// The improvised "备份" call from the incident — a spreadsheet body on a
	// .docx path — can never be admitted as a Word write.
	err = semanticOfficeWriteFormAdmission([]byte(`{"path":"党史馆观后感.docx","sheets":[{"name":"观后感","rows":[["全文已排版为 Word 文档：党史馆观后感.docx"]]}]}`))
	if err == nil || !strings.Contains(err.Error(), "sheets writes an .xlsx spreadsheet, not .docx") {
		t.Fatalf("docx path with sheets err=%v", err)
	}
}

// A weak model stringifies the whole document object the same way it once
// stringified slide arrays (2026-08-26). The wash unwraps it before the
// canonical schema would reject the string shape.
func TestOfficeWriteWashUnwrapsStringifiedDocument(t *testing.T) {
	washed := semanticOfficeWriteInvocationArgs(`{"path":"党史馆观后感.docx","document":"{\"title\":\"触摸信仰的温度\",\"blocks\":[{\"type\":\"para\",\"text\":\"正文\"}]}"}`)
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(washed), &args); err != nil {
		t.Fatalf("wash output not json: %v", err)
	}
	document, ok := args["document"].(map[string]interface{})
	if !ok {
		t.Fatalf("document still a string after wash: %s", washed)
	}
	if _, ok := document["blocks"].([]interface{}); !ok {
		t.Fatalf("document.blocks not an array after wash: %s", washed)
	}
	// A null document carries no intent and is dropped outright.
	washed = semanticOfficeWriteInvocationArgs(`{"path":"essay.docx","document":null}`)
	if strings.Contains(washed, `"document"`) {
		t.Fatalf("null document survived wash: %s", washed)
	}
}
