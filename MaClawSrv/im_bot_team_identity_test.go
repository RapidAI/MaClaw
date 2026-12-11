package main

import (
	"context"
	"sync"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
)

// The IM channel talks to a bot, so the turn has to say which one.
//
// Without the bot id the run has no bot behind it, so the memory of that bot
// would be the account's memory and the account's other bots would answer
// with each other's facts. Without the personality the IM channel is answered
// by a stranger while the web front-end knows this character.

// imIdentityExecutor keeps the metadata of the message it got.
type imIdentityExecutor struct {
	agentservice.EchoExecutor
	mu   sync.Mutex
	meta map[string]string
}

func (e *imIdentityExecutor) Execute(ctx context.Context, req agentservice.ExecuteRequest) (*agentservice.ExecuteResult, error) {
	e.mu.Lock()
	e.meta = map[string]string{}
	for key, value := range req.Message.Metadata {
		e.meta[key] = value
	}
	e.mu.Unlock()
	return &agentservice.ExecuteResult{Content: "ok", OutputType: "text/plain"}, nil
}

func (e *imIdentityExecutor) metadata() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.meta
}

func TestSrvIMDeliverToBotCarriesTheBotIdentityAndPersonality(t *testing.T) {
	exec := &imIdentityExecutor{}
	svc, p, _ := agentserviceTestService(t, exec)
	ctx := context.Background()
	if _, err := svc.CreateInstance(ctx, p, agentservice.CreateInstanceInput{
		Name: "Main bot",
		Metadata: map[string]string{
			"hub_bot_id":           "bot_main",
			"hub_bot_team":         imBotTeamFixture,
			"hub_bot_style_soul":   "叫我小龙",
			"hub_bot_style_memory": "主人写知乎",
		},
	}); err != nil {
		t.Fatalf("CreateInstance: %v", err)
	}
	srvIMBotSelectionStore = &srvIMBotSelection{byPeer: map[string]string{}}

	if _, handled, err := srvIMDeliverToBot(ctx, svc, p, "weixin", "contact-1", "你好", "msg-1"); err != nil || !handled {
		t.Fatalf("deliver: %v handled=%v", err, handled)
	}
	meta := exec.metadata()
	if meta["bot_id"] != "bot_main" {
		t.Fatalf("the turn carries no bot: %#v", meta)
	}
	if meta["style_soul"] != "叫我小龙" || meta["style_memory"] != "主人写知乎" {
		t.Fatalf("the turn carries no personality: %#v", meta)
	}
}
