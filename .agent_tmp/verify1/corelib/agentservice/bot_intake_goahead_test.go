package agentservice

import (
	"context"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// specCard builds the stored card the way the refine pass writes it: one
// field per line, the open point last.
func specCard(lines ...string) string {
	return strings.Join(lines, "\n")
}

// A go-ahead settles an open point that only asks whether to go ahead. The
// bot asked "要直接重训?" and the person said go ahead, so the work starts
// instead of the same question being asked again and again.
func TestGoAheadClosesThePermissionOpenPoint(t *testing.T) {
	for _, content := range []string{
		"直接重训",
		"直接实现并重训",
		"直接跑一遍",
		"直接做",
		"开始吧",
		"没问题",
		"好的",
		"go ahead",
	} {
		t.Run(content, func(t *testing.T) {
			desktopbot.ResetSpecMemory()
			t.Cleanup(desktopbot.ResetSpecMemory)
			svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
			defer svc.Close()
			desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", specCard(
				"目标：重训小模型",
				"完成标准：产出模型文件",
				"还缺：要不要直接重训",
			))
			got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
				// The model asks again: it did not notice that the person
				// granted the permission. The host has to settle it.
				return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"重训小模型并产出模型文件","ack":"要直接重训吗？","pace":"ask"}`, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Kind != "new" || got.Phase != "execute" {
				t.Fatalf("the go-ahead did not start the work: %+v", got)
			}
			if strings.Contains(got.Instruction, "还缺") {
				t.Fatalf("the permission open point stayed on the card: %q", got.Instruction)
			}
		})
	}
}

// A go-ahead grants permission; it does not supply the fact. "还缺：发给谁"
// stays open after "直接实现", so the bot asks for the recipient instead of
// mailing the report to nobody.
func TestGoAheadDoesNotCloseAFactOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", specCard(
		"目标：写一份周报",
		"完成标准：文件送到指定的人",
		"还缺：发给谁",
	))
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "直接实现"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"写一份周报","ack":"发给谁？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("a go-ahead closed a fact the person never gave: %+v", got)
	}
	if !strings.Contains(got.Ack, "发给谁") {
		t.Fatalf("the bot did not ask for the recipient: %q", got.Ack)
	}
}

// The model settled the spec (kind is new, phase is execute) and left its own
// permission question on the card. That question must not hold the work.
func TestSettledSpecRunsDespiteAPermissionOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", specCard(
		"目标：重训小模型",
		"完成标准：产出模型文件",
		"还缺：要不要直接重训",
	))
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "重训一下"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"重训小模型并产出模型文件","ack":"我开始重训。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the settled spec did not start the work: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("the permission open point stayed on the card: %q", got.Instruction)
	}
}

// A line that is neither a grant nor an answer leaves the open point alone.
// The bot may still ask; it may not start the work on its own.
func TestUnrelatedLineKeepsThePermissionOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", specCard(
		"目标：重训小模型",
		"完成标准：产出模型文件",
		"还缺：要不要直接重训",
	))
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先看看现在的脚本"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"重训小模型并产出模型文件","ack":"要直接重训吗？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("an unrelated line started the work: %+v", got)
	}
}

// Without an open spec card there is no gap to strip, so the ask itself must
// not hold the work. This is the shape where the bot asked "要直接重训?" again
// and again while nothing ran.
func TestGoAheadOverridesThePermissionQuestion(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "直接实现并重训"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"ack":"要直接重训吗？","told":"要直接重训吗？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the permission question held the work: %+v", got)
	}
	if got.Instruction != "直接实现并重训" {
		t.Fatalf("the order was lost: %q", got.Instruction)
	}
	if strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("the ack is still the question: %q", got.Ack)
	}
}

// A commitment waiting for this person is answered by Hub, not by a new
// task. These words are the answer to that commitment, so the ask stays an
// ask and Hub records them against it.
func TestPermissionQuestionKeepsTheWaitingCommitment(t *testing.T) {
	out := enforceIntakeAsk("直接实现并重训", BotIntake{
		Kind:         "ask",
		Ack:          "要直接重训吗？",
		Told:         "要直接重训吗？",
		CommitmentID: "cmt_question",
		Phase:        "execute",
	})
	if out.Kind != "ask" {
		t.Fatalf("the ask became a task and the commitment lost its answer: %+v", out)
	}
	if out.CommitmentID != "cmt_question" {
		t.Fatalf("the commitment was dropped: %+v", out)
	}
}

// A permission-shaped question does not settle a fact the card still names.
// The bot must keep asking for the recipient instead of running the report
// with nobody to send it to, and the card must survive the turn.
func TestPermissionQuestionDoesNotCloseTheFactGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := specCard(
		"目标：写一份周报",
		"完成标准：文件送到指定的人",
		"还缺：发给谁",
	)
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "直接实现"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"` + jsonCard + `","ack":"要直接重训吗？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("the permission question closed a fact the person never gave: %+v", got)
	}
	if stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p"); !strings.Contains(stored, "还缺：发给谁") {
		t.Fatalf("the card lost its open point: %q", stored)
	}
}

// Repeating the goal and saying go ahead is not an answer to the open
// point. The instruction carries the goal, so the clause scan must not read
// that repeat as the answer and close the gap.
func TestRepeatedGoalWithGoAheadKeepsTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := specCard(
		"目标：做一份周报",
		"完成标准：文件送到指定的人",
		"还缺：发给谁",
	)
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做一份周报，直接做"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":"` + jsonCard + `","ack":"发给谁？","pace":"ask"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "ask" {
		t.Fatalf("a repeated goal closed the open point: %+v", got)
	}
}

// The answer and the go-ahead can be one sentence: "发给老王，直接做". The
// instruction carries the answer, so the open point is settled and the work
// starts instead of asking for the recipient a second time.
func TestAnswerAndGoAheadInOneSentenceCloseTheGap(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := specCard(
		"目标：做一份周报",
		"完成标准：文件送到指定的人",
		"还缺：发给谁",
	)
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(specCard(
		"目标：做一份周报",
		"完成标准：文件送到指定的人",
		"这次补充：发给老王",
	), "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "发给老王，直接做"}, func(context.Context, string, string) (string, error) {
		return `{"kind":"new","run":0,"spec":true,"phase":"execute","instruction":"` + jsonCard + `","ack":"我开始做周报。","pace":"direct"}`, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the answered gap was asked again: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("the settled gap stayed on the card: %q", got.Instruction)
	}
}

// A grant and a refusal are read differently: "不要直接开始" is not a grant,
// and "没问题直接开始" is.
func TestGoAheadPhraseTable(t *testing.T) {
	grants := []string{
		"直接重训", "直接实现并重训", "直接跑一遍", "直接做", "直接开始", "开始吧", "开工",
		"动手", "执行吧", "批准", "同意", "没问题", "好的", "可以开始", "就这样",
		"就按你说的", "go ahead", "do it", "just do it", "proceed", "approved",
		"没问题直接开始", "不用等我确认，直接开始",
	}
	for _, g := range grants {
		if !specContentConfirms(g) {
			t.Errorf("a grant was not read as a grant: %q", g)
		}
	}
	refusals := []string{
		"不要直接开始", "别直接做", "不用你先跑", "先不要开始", "什么时候开始", "为什么还要问", "稍等一下",
		"直接说不行", "直接告诉我为什么", "直接不行", "直接甭动",
		"好的，先不要开始", "没问题，先别做",
	}
	for _, r := range refusals {
		if specContentConfirms(r) {
			t.Errorf("a refusal was read as a grant: %q", r)
		}
	}
}
