package main

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// attachmentEchoExecutor reports the file name of the message it got.
type attachmentEchoExecutor struct{ agentservice.EchoExecutor }

func (attachmentEchoExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	name := ""
	for _, att := range req.Message.Attachments {
		if name == "" {
			name = att.FileName
		}
	}
	return &agentservice.ExecuteResult{Content: "attachment:" + name, OutputType: "text/plain"}, nil
}

// The IM channel answers through the account's bot team: the roster and
// the instance that runs a bot come from the instance metadata Hub
// writes, and the bot that answers is the account's primary bot until
// the person picks another one.

const imBotTeamFixture = "bot_main\t主 bot\ttrue\tcloud\tshared\tlinux\nbot_crawler\t采集员\tfalse\tcloud\tisolated\tlinux\nbot_phone\t安卓测试员\tfalse\tlocal\tisolated\tandroid_phone"

// silentIMExecutor takes the message and says nothing.
type silentIMExecutor struct{ agentservice.EchoExecutor }

func (silentIMExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	return &agentservice.ExecuteResult{Content: "", OutputType: "text/plain"}, nil
}

// newIMBotTeamService builds one account with two bots running here and
// one that runs on the person's own machine.
func newIMBotTeamService(t *testing.T) (*agentservice.Service, agentservice.Principal, string, string) {
	t.Helper()
	return newIMBotTeamServiceWith(t, agentservice.EchoExecutor{})
}

func newIMBotTeamServiceWith(t *testing.T, executor agentservice.Executor) (*agentservice.Service, agentservice.Principal, string, string) {
	t.Helper()
	svc, p, _ := agentserviceTestService(t, executor)
	ctx := context.Background()
	main, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:     "Main bot",
		Metadata: map[string]string{"hub_bot_id": "bot_main", "hub_bot_team": imBotTeamFixture},
	})
	if err != nil {
		t.Fatalf("CreateInstance main: %v", err)
	}
	crawler, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:     "Crawler",
		Metadata: map[string]string{"hub_bot_id": "bot_crawler", "hub_bot_team": imBotTeamFixture},
	})
	if err != nil {
		t.Fatalf("CreateInstance crawler: %v", err)
	}
	// The team is per account, not per test: two tests must not see each
	// other's choice.
	srvIMBotSelectionStore = &srvIMBotSelection{byPeer: map[string]string{}}
	return svc, p, main.ID, crawler.ID
}

func TestSrvIMBotRosterReadsTheTeamHubWrote(t *testing.T) {
	svc, p, mainID, crawlerID := newIMBotTeamService(t)
	roster := srvIMBotRoster(context.Background(), svc, p)
	if len(roster) != 3 {
		t.Fatalf("roster = %#v", roster)
	}
	primary := srvIMBotPrimary(roster)
	if primary.ID != "bot_main" || !primary.Primary {
		t.Fatalf("primary = %#v", primary)
	}
	if primary.Instance != mainID {
		t.Fatalf("primary instance = %q want %q", primary.Instance, mainID)
	}
	// The bot that runs on the person's own machine is named but cannot
	// answer here: no instance of it lives on this runtime.
	for _, bot := range roster {
		if bot.ID != "bot_phone" {
			continue
		}
		if bot.Instance != "" {
			t.Fatalf("a bot that runs elsewhere must have no instance here: %#v", bot)
		}
		if bot.Location != "local" || bot.Name != "安卓测试员" {
			t.Fatalf("roster entry = %#v", bot)
		}
	}
	crawler, ok := srvIMBotResolve(roster, "采集员")
	if !ok || crawler.ID != "bot_crawler" || crawler.Instance != crawlerID {
		t.Fatalf("resolve by name = %#v ok=%v", crawler, ok)
	}
	if byID, ok := srvIMBotResolve(roster, "bot_crawler"); !ok || byID.ID != "bot_crawler" {
		t.Fatalf("resolve by id = %#v ok=%v", byID, ok)
	}
	if main, ok := srvIMBotResolve(roster, "主bot"); !ok || main.ID != "bot_main" {
		t.Fatalf("resolve the primary alias = %#v ok=%v", main, ok)
	}
	if _, ok := srvIMBotResolve(roster, "没有这个"); ok {
		t.Fatal("an unknown name must not resolve")
	}
}

func TestSrvIMBotCommandListsSwitchesAndResets(t *testing.T) {
	svc, p, _, _ := newIMBotTeamService(t)
	roster := srvIMBotRoster(context.Background(), svc, p)
	peer := "weixin:contact-1"

	handled, reply := srvIMBotCommand(roster, peer, "/bots")
	if !handled || !strings.Contains(reply, "主 bot") || !strings.Contains(reply, "采集员") {
		t.Fatalf("/bots = %q handled=%v", reply, handled)
	}
	if !strings.Contains(reply, "★") {
		t.Fatalf("/bots must mark the primary bot: %q", reply)
	}

	handled, reply = srvIMBotCommand(roster, peer, "/bot 采集员")
	if !handled || !strings.Contains(reply, "采集员") {
		t.Fatalf("/bot 采集员 = %q handled=%v", reply, handled)
	}
	if current := srvIMBotCurrent(roster, peer); current.ID != "bot_crawler" {
		t.Fatalf("current bot = %#v", current)
	}

	handled, reply = srvIMBotCommand(roster, peer, "/bot")
	if !handled || !strings.Contains(reply, "采集员") {
		t.Fatalf("/bot = %q handled=%v", reply, handled)
	}

	handled, reply = srvIMBotCommand(roster, peer, "/bot 主bot")
	if !handled || !strings.Contains(reply, "主 bot") {
		t.Fatalf("/bot 主bot = %q handled=%v", reply, handled)
	}
	if current := srvIMBotCurrent(roster, peer); current.ID != "bot_main" {
		t.Fatalf("current bot after reset = %#v", current)
	}

	handled, reply = srvIMBotCommand(roster, peer, "/bot 没有这个")
	if !handled || !strings.Contains(reply, "没有找到") {
		t.Fatalf("/bot 没有这个 = %q handled=%v", reply, handled)
	}

	// A normal sentence is not a command: it belongs to the bot.
	if handled, _ := srvIMBotCommand(roster, peer, "今天天气怎么样"); handled {
		t.Fatal("a plain message must not be answered by the command layer")
	}
}

func TestSrvIMDeliverToBotAnswersThroughThePrimaryBot(t *testing.T) {
	svc, p, mainID, _ := newIMBotTeamService(t)
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "bot1 在做什么", "msg-1")
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if !handled {
		t.Fatal("an account with a bot team must be handled by the bot")
	}
	if !strings.Contains(reply, mainID) {
		t.Fatalf("the primary bot must answer: %q", reply)
	}
	if !strings.Contains(reply, "bot1 在做什么") {
		t.Fatalf("the bot must receive the person's words: %q", reply)
	}
}

func TestSrvIMDeliverToBotAnswersThroughThePickedBot(t *testing.T) {
	svc, p, _, crawlerID := newIMBotTeamService(t)
	roster := srvIMBotRoster(context.Background(), svc, p)
	if handled, _ := srvIMBotCommand(roster, "weixin:contact-1", "/bot 采集员"); !handled {
		t.Fatal("/bot 采集员 was not handled")
	}
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "导出本月 CSV", "msg-2")
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if !handled {
		t.Fatal("the picked bot must answer")
	}
	if !strings.Contains(reply, crawlerID) {
		t.Fatalf("the picked bot must answer, not the primary: %q", reply)
	}
}

func TestSrvIMDeliverToBotKeepsTheLocalAssistantWithoutATeam(t *testing.T) {
	svc, p, _ := agentserviceTestService(t, agentservice.EchoExecutor{})
	srvIMBotSelectionStore = &srvIMBotSelection{byPeer: map[string]string{}}
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "你好", "msg-3")
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if handled {
		t.Fatalf("an account without a bot team keeps its own assistant: %q", reply)
	}
}

func TestSrvIMDeliverToBotSaysSoWhenTheBotRunsElsewhere(t *testing.T) {
	svc, p, _, _ := newIMBotTeamService(t)
	roster := srvIMBotRoster(context.Background(), svc, p)
	if handled, _ := srvIMBotCommand(roster, "weixin:contact-1", "/bot 安卓测试员"); !handled {
		t.Fatal("/bot 安卓测试员 was not handled")
	}
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "在吗", "msg-4")
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if !handled {
		t.Fatal("a bot that runs elsewhere is still a decision, not a fallback")
	}
	if !strings.Contains(reply, "安卓测试员") {
		t.Fatalf("the person must learn why the bot cannot answer: %q", reply)
	}
}

// A bot that takes the message and says nothing must not leave the
// person staring at an unanswered chat, and the local assistant must not
// step in either.
func TestSrvIMDeliverToBotSaysSoWhenTheBotIsSilent(t *testing.T) {
	svc, p, _, _ := newIMBotTeamServiceWith(t, silentIMExecutor{})
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "在吗", "msg-5")
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if !handled {
		t.Fatal("a silent bot is still a decision, not a fallback")
	}
	if !strings.Contains(reply, "没有回话") {
		t.Fatalf("the person must be told: %q", reply)
	}
}

// The person sent a file. The bot has to get the file itself, not only
// the words: the old path handed the attachment to the assistant.
func TestSrvIMDeliverToBotCarriesTheIncomingAttachment(t *testing.T) {
	svc, p, _, _ := newIMBotTeamServiceWith(t, attachmentEchoExecutor{})
	att := agent.MessageAttachment{
		Type:     "file",
		FileName: "note.txt",
		MimeType: "text/plain",
		Data:     base64.StdEncoding.EncodeToString([]byte("hello")),
	}
	reply, handled, err := srvIMDeliverToBot(context.Background(), svc, p, "weixin", "contact-1", "看看这个文件", "msg-6", att)
	if err != nil {
		t.Fatalf("DeliverIM: %v", err)
	}
	if !handled {
		t.Fatal("an account with a bot team must be handled by the bot")
	}
	if !strings.Contains(reply, "note.txt") {
		t.Fatalf("the bot must receive the file the person sent: %q", reply)
	}
}

// Several instances carry the roster Hub wrote. One of them can still be a
// version behind, and a roster that points at a bot that does not run here
// is a roster from before that bot moved: the current one has to win.
func TestSrvIMBotRosterPrefersTheRosterWhosePrimaryRunsHere(t *testing.T) {
	svc, p, _ := agentserviceTestService(t, agentservice.EchoExecutor{})
	ctx := context.Background()
	stale := "bot_elsewhere\t别处的 bot\ttrue\tcloud\tshared\tlinux\nbot_old\t旧的 bot\tfalse\tcloud\tshared\tlinux"
	fresh := "bot_main\t主 bot\ttrue\tcloud\tshared\tlinux"
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:     "Stale holder",
		Metadata: map[string]string{"hub_bot_id": "bot_stale_holder", "hub_bot_team": stale},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name:     "Fresh holder",
		Metadata: map[string]string{"hub_bot_id": "bot_main", "hub_bot_team": fresh},
	}); err != nil {
		t.Fatal(err)
	}
	roster := srvIMBotRoster(ctx, svc, p)
	primary := srvIMBotPrimary(roster)
	if primary.ID != "bot_main" || !primary.Primary {
		t.Fatalf("primary = %#v", primary)
	}
	// A bot only the stale roster names keeps its name: the roster that
	// lost still fills in what the current one does not know.
	found := false
	for _, bot := range roster {
		if bot.ID != "bot_old" {
			continue
		}
		found = true
		if bot.Name != "旧的 bot" {
			t.Fatalf("roster entry = %#v", bot)
		}
	}
	if !found {
		t.Fatalf("the roster lost a bot: %#v", roster)
	}
}

// The list must say which bot is answering right now, even when that bot
// is the primary one: the primary mark alone does not tell the person.
func TestSrvIMBotCommandMarksTheCurrentBotEvenWhenItIsPrimary(t *testing.T) {
	svc, p, _, _ := newIMBotTeamService(t)
	roster := srvIMBotRoster(context.Background(), svc, p)
	peer := "weixin:contact-1"
	handled, reply := srvIMBotCommand(roster, peer, "/bots")
	if !handled {
		t.Fatal("/bots was not handled")
	}
	if !strings.Contains(reply, "★→  主 bot") {
		t.Fatalf("/bots must mark the primary bot as the current one: %q", reply)
	}
	// Another bot is picked: the marker moves off the primary line and
	// the primary keeps its own mark.
	if handled, _ := srvIMBotCommand(roster, peer, "/bot 采集员"); !handled {
		t.Fatal("/bot 采集员 was not handled")
	}
	handled, reply = srvIMBotCommand(roster, peer, "/bots")
	if !handled {
		t.Fatal("/bots was not handled")
	}
	if !strings.Contains(reply, " →  采集员") {
		t.Fatalf("/bots must mark the picked bot: %q", reply)
	}
	if !strings.Contains(reply, "★   主 bot") {
		t.Fatalf("/bots must still mark the primary bot: %q", reply)
	}
}

// A bot that lives on the person's own machine but is not running here
// cannot answer. Saying where it lives must not sound reachable.
func TestSrvIMBotLabelSaysWhenABotIsNotRunning(t *testing.T) {
	local := srvIMBot{ID: "bot_phone", Name: "安卓测试员", Location: "local"}
	if got := srvIMBotLabel(local); !strings.Contains(got, "联系不上") {
		t.Fatalf("label of a bot that runs elsewhere = %q", got)
	}
	cloud := srvIMBot{ID: "bot_elsewhere", Name: "别处的 bot", Location: "cloud"}
	if got := srvIMBotLabel(cloud); !strings.Contains(got, "不在这个运行环境里") {
		t.Fatalf("label of a bot that is not here = %q", got)
	}
	here := srvIMBot{ID: "bot_main", Name: "主 bot", Location: "cloud", Instance: "inst-1"}
	if got := srvIMBotLabel(here); got != "云端" {
		t.Fatalf("label of a bot that runs here = %q", got)
	}
}
