package agent

import (
	"strings"
	"testing"
)

func TestWorkingStateRecoveryOpenSettledByAlternativeTool(t *testing.T) {
	state := NewWorkingState("北京天气。")
	var firstFail workingStateBatch
	firstFail.note(state, "skill_open_meteo_api", `{"place":"Beijing","country":"China"}`, ToolExecutionOutcomeError)
	_ = firstFail.apply(state)
	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("setup open missing: %+v", state.Open)
	}
	var retryOK workingStateBatch
	retryOK.note(state, "skill_open_meteo_api", `{"lat":"39.9042","lon":"116.4074"}`, ToolExecutionOutcomeOK)
	_ = retryOK.apply(state)
	if UnclosedOpenCount(state) != 0 {
		t.Fatalf("same-tool retry success must close its open: %+v", state.Open)
	}

	var skillFail workingStateBatch
	skillFail.note(state, "skill_weather", `{"args":{"city":"北京"}}`, ToolExecutionOutcomeError)
	_ = skillFail.apply(state)
	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("failed skill open missing: %+v", state.Open)
	}

	var scriptOK workingStateBatch
	scriptOK.note(state, "craft_tool", `{"task":"query open-meteo weather and air quality"}`, ToolExecutionOutcomeOK)
	_ = scriptOK.apply(state)
	if UnclosedOpenCount(state) != 0 {
		t.Fatalf("alternative script success left recovery open unclosed: %+v", state.Open)
	}
	if ShouldBlockFinish(state, "北京天气。", true) {
		t.Fatal("done-check must not fire after the goal was already satisfied by another tool")
	}
}

func TestWorkingStateUserReplyOpenSurvivesToolSuccessAndHintNamesOpen(t *testing.T) {
	state := NewWorkingState("整理报告")
	if err := AddOpen(state, OpenItem{
		Tool:     "ask_user",
		Question: "需要用户补充格式",
		SettleBy: openSettleByUserReply,
	}); err != nil {
		t.Fatal(err)
	}
	state.LastAction = ActionSeekUser
	state.Next = nextSeekUser()

	var ok workingStateBatch
	ok.note(state, "craft_tool", `{"task":"prepare draft"}`, ToolExecutionOutcomeOK)
	_ = ok.apply(state)

	if UnclosedOpenCount(state) != 1 {
		t.Fatalf("user-reply open must not be closed by a tool success: %+v", state.Open)
	}
	hint := AppendNextHint(FinishNudgeMessage(), state)
	if strings.Contains(hint, "craft_tool") {
		t.Fatalf("nudge pointed at the already-succeeded tool instead of the open: %q", hint)
	}
	if !strings.Contains(hint, "询问用户") {
		t.Fatalf("nudge did not name the user-reply open: %q", hint)
	}
}

func TestWorkingStateFileMutationOpenSurvivesUnrelatedScriptSuccess(t *testing.T) {
	state := NewWorkingState("修改配置")
	var fileFail workingStateBatch
	fileFail.note(state, "edit_file", `{"path":"config/app.yaml"}`, ToolExecutionOutcomeError)
	_ = fileFail.apply(state)

	var scriptOK workingStateBatch
	scriptOK.note(state, "craft_tool", `{"task":"render summary"}`, ToolExecutionOutcomeOK)
	_ = scriptOK.apply(state)

	if UnclosedOpenCount(state) != 1 || state.Open[0].Tool != "edit_file" {
		t.Fatalf("file-edit open must not be closed by an unrelated script: %+v", state.Open)
	}
	if strings.Contains(state.Next, "根据工具 craft_tool 的 ok") {
		t.Fatalf("Next attributed the open to a successful unrelated tool: %q", state.Next)
	}
}
