package agentservice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktopbot"
)

// A question about the form of the result is not a fact only this person
// knows, and it must not hold the work.
//
// On hub3, 2026-12-13: 「做20年来英伟达股票分析」 was decided kind=ask
// with 「交付形式（PDF 或对话正文）？」. An ask creates no run and no
// commitment, so there was nothing to continue: the bot said 「我先整理
// 年度收盘和涨跌幅」 and nothing ran. The order has to become the task.
func TestDeliveryFormQuestionDoesNotHoldTheWork(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "做20年来英伟达股票分析"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"ack\":\"交付形式（PDF 或对话正文）？\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delivery-form question held the work: %+v", got)
	}
	if got.Instruction != content {
		t.Fatalf("the order was lost: %q", got.Instruction)
	}
	if strings.ContainsAny(got.Ack, "?？") {
		t.Fatalf("the person got the question instead of the work: %q", got.Ack)
	}
}

// The same order the other way round: the model promised the work instead
// of asking anything. A turn that names work and asks nothing must start
// that work, because a promise is not a task.
func TestPromiseWithoutAQuestionStartsTheWork(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "做20年来英伟达股票分析"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"ack\":\"你要的近二十年英伟达股票分析，我先整理年度收盘和涨跌幅。\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" || got.Instruction != content {
		t.Fatalf("the promise did not become the task: %+v", got)
	}
}

// A fact only this person knows is a real wait and keeps its question.
// The delivery-form default must not turn every ask into a task.
func TestRecipientQuestionStillWaits(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	content := "帮我把这批合同发给对方"
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: content}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"ack\":\"发给谁？\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" {
		t.Fatalf("a person-only fact was turned into a task: %+v", got)
	}
}

// An open spec keeps the form as its own open point. There the person is
// already settling the work with the bot, and the answer settles the card
// and starts the work, so the question stays.
func TestSpecKeepsTheDeliveryFormAsItsOpenPoint(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标\n做一份近二十年英伟达股票分析\n完成标准\n年度收盘与涨跌幅成表\n还缺\n交付形式"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	jsonCard := strings.ReplaceAll(card, "\n", "\\n")
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "做20年来英伟达股票分析"}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"spec\":true,\"phase\":\"plan\",\"instruction\":\"" + jsonCard + "\",\"ack\":\"交付形式（PDF 或对话正文）？\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("the open spec did not keep its question: %+v", got)
	}
	if !intakeAskActionable(got.Ack) {
		t.Fatalf("the person got a statement instead of a question: %q", got.Ack)
	}
}

// The live card on hub3 (2026-12-13) held the order open on its delivery
// form and the person's own answer never closed it: the judge wrote the
// same open point back, so the card stayed a question and no run was made.
// The form is the run's own choice, so naming it has to start the work.
func TestDeliveryFormGapStartsWhenThePersonNamesTheForm(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：\n做近20年英伟达（NVIDIA）股票分析。\n约束：\n\n完成标准：\n\n还缺：\n交付形式（PDF 或对话正文）。"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	answer := fmt.Sprintf(`{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":%q,"ack":"交付形式（PDF 或对话正文）？","pace":"ask"}`, card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "pdf"}, func(context.Context, string, string) (string, error) {
		return answer, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delivery form held the work: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("the open point stayed on the order: %q", got.Instruction)
	}
	if !strings.Contains(got.Instruction, "英伟达") {
		t.Fatalf("the order was lost: %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled card stayed open")
	}
}

// A person who holds the work back still holds it, form named or not.
func TestDeliveryFormGapKeepsWaitingWhenThePersonHoldsBack(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：做近20年英伟达股票分析\n完成标准：年度收盘与涨跌幅成表\n还缺：交付形式（PDF 或对话正文）"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	answer := fmt.Sprintf(`{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":%q,"ack":"交付形式（PDF 或对话正文）？","pace":"ask"}`, card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "先等一下，PDF 就行"}, func(context.Context, string, string) (string, error) {
		return answer, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("the work started under a person who held it back: %+v", got)
	}
}

// The judge can ask the delivery-form question without naming a card at
// all. The card is open and its open point is that same question, so the
// answer settles the card and the work runs.
func TestDeliveryFormQuestionStartsTheWorkWhileACardIsOpen(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：做近20年英伟达股票分析\n完成标准：年度收盘与涨跌幅成表\n还缺：交付形式（PDF 或对话正文）"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "pdf"}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"ack\":\"交付形式（PDF 或对话正文）？\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("the delivery-form question held the work: %+v", got)
	}
	if strings.Contains(got.Instruction, "还缺") {
		t.Fatalf("the open point stayed on the order: %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled card stayed open")
	}
}

// The decision can be missing altogether: the provider times out and the
// classifier never reads the sentence. The local reading still settles an
// open point the person answered, so the order is not lost.
func TestDeliveryFormAnswerStartsTheWorkWhenTheClassifierIsDown(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：做近20年英伟达股票分析\n完成标准：年度收盘与涨跌幅成表\n还缺：交付形式（PDF 或对话正文）"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "pdf"}, func(context.Context, string, string) (string, error) {
		return "", errors.New("provider unavailable")
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "new" || got.Phase != "execute" {
		t.Fatalf("a missing decision dropped the order: %+v", got)
	}
	if !strings.Contains(got.Instruction, "英伟达") {
		t.Fatalf("the order was lost: %q", got.Instruction)
	}
	if desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p") != "" {
		t.Fatal("the settled card stayed open")
	}
}

// "keyword" is not a Word document. A word that merely contains a form
// token must not settle a delivery-form open point.
func TestKeywordIsNotADeliveryForm(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：给每个关键词写说明\n完成标准：说明成文\n还缺：交付形式（PDF 或对话正文）"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	answer := fmt.Sprintf(`{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":%q,"ack":"交付形式（PDF 或对话正文）？","pace":"ask"}`, card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "给每个 keyword 加个说明"}, func(context.Context, string, string) (string, error) {
		return answer, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("a word that contains a token settled the form: %+v", got)
	}
}

// An open point can name the form and a fact only this person knows. The
// form is answered, the fact still waits, and the bot asks for the fact
// instead of the form again.
func TestMixedGapKeepsThePersonOnlyPart(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：做近20年英伟达股票分析\n完成标准：年度收盘与涨跌幅成表\n还缺：交付形式（PDF 或对话正文）；用途"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	answer := fmt.Sprintf(`{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":%q,"ack":"用途？","pace":"ask"}`, card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "pdf"}, func(context.Context, string, string) (string, error) {
		return answer, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("the mixed open point did not keep the person-only part: %+v", got)
	}
	stored := desktopbot.SpecOf(p.TenantID, p.UserID, "bot_p")
	if strings.Contains(stored, "交付形式") {
		t.Fatalf("the settled form stayed open: %q", stored)
	}
	if !strings.Contains(stored, "用途") {
		t.Fatalf("the person-only part was dropped: %q", stored)
	}
}

// The judge can ask a question of its own while the card waits on the
// form. The form is answered; the judge's own question still waits.
func TestAnotherQuestionStillWaitsWhenTheFormIsNamed(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：把这批合同发给对方\n完成标准：对方收到 PDF\n还缺：交付形式（PDF 或对话正文）"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "pdf"}, func(context.Context, string, string) (string, error) {
		return "{\"kind\":\"ask\",\"run\":0,\"ack\":\"发给谁？\",\"pace\":\"ask\"}", nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" {
		t.Fatalf("a question only this person knows was turned into a task: %+v", got)
	}
}

// A fact only this person knows stays a real wait. Naming the form in the
// same breath does not settle it.
func TestRecipientGapStillWaitsWhenTheFormIsNamed(t *testing.T) {
	desktopbot.ResetSpecMemory()
	t.Cleanup(desktopbot.ResetSpecMemory)
	svc, p, inst := setupCaptureAgentService(t, &captureExecutor{})
	defer svc.Close()
	card := "目标：把这批合同发给对方\n完成标准：对方收到 PDF\n还缺：发给谁"
	desktopbot.NoteSpec(p.TenantID, p.UserID, "bot_p", card)
	answer := fmt.Sprintf(`{"kind":"ask","run":0,"spec":true,"phase":"plan","instruction":%q,"ack":"发给谁？","pace":"ask"}`, card)
	got, err := svc.IntakeBotMessage(context.Background(), p, inst.ID, BotIntakeInput{BotID: "bot_p", Content: "PDF 发给老王"}, func(context.Context, string, string) (string, error) {
		return answer, nil
	})
	if err != nil {
		t.Fatalf("intake: %v", err)
	}
	if got.Kind != "ask" || got.Phase != "plan" {
		t.Fatalf("a person-only fact was turned into a task: %+v", got)
	}
}
