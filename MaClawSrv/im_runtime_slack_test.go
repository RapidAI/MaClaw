package main

import (
	"context"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/slack"
)

func TestSrvSlackRuntimeConfigKey(t *testing.T) {
	if _, ok := srvSlackRuntimeConfigKey(corelib.AppConfig{}); ok {
		t.Fatal("empty config must stay off")
	}
	if _, ok := srvSlackRuntimeConfigKey(corelib.AppConfig{SlackEnabled: true}); ok {
		t.Fatal("enabled without a token must stay off")
	}
	if _, ok := srvSlackRuntimeConfigKey(corelib.AppConfig{SlackBotToken: "xoxb"}); ok {
		t.Fatal("a token with the channel off must stay off")
	}
	key, ok := srvSlackRuntimeConfigKey(corelib.AppConfig{SlackEnabled: true, SlackBotToken: " xoxb ", SlackBotUserID: " U1 "})
	if !ok || key != "xoxb\x00U1" {
		t.Fatalf("key = %q ok=%v", key, ok)
	}
	other, ok := srvSlackRuntimeConfigKey(corelib.AppConfig{SlackEnabled: true, SlackBotToken: "xoxb", SlackBotUserID: "U2"})
	if !ok || other == key {
		t.Fatal("bot user id is part of the restart key")
	}
}

func TestSrvSlackIncomingKeepsTheThread(t *testing.T) {
	var gotChannel, gotThread, gotText string
	msg := srvSlackIncoming(slack.IncomingMessage{
		ChannelID: " C1 ",
		UserID:    "U9",
		Text:      "hello",
		ThreadTS:  "1.2",
	}, func(ctx context.Context, channelID, threadTS, text string) error {
		gotChannel, gotThread, gotText = channelID, threadTS, text
		return nil
	})
	if msg.Platform != "slack" || msg.ContactID != "C1" || msg.Title != "Slack C1" || msg.Text != "hello" {
		t.Fatalf("message = %+v", msg)
	}
	if msg.Extra["user_id"] != "U9" || msg.Extra["thread_ts"] != "1.2" {
		t.Fatalf("extra = %#v", msg.Extra)
	}
	if msg.ClientEventID == "" {
		t.Fatal("missing event id")
	}
	if err := msg.Reply(context.Background(), "pong"); err != nil {
		t.Fatal(err)
	}
	if gotChannel != "C1" || gotThread != "1.2" || gotText != "pong" {
		t.Fatalf("reply channel=%q thread=%q text=%q", gotChannel, gotThread, gotText)
	}
	if err := srvSlackIncoming(slack.IncomingMessage{ChannelID: "C1"}, nil).Reply(context.Background(), "x"); err == nil {
		t.Fatal("a reply without a gateway must fail")
	}
}

func TestSrvSlackFactoryIsRegistered(t *testing.T) {
	m := newSrvIMGatewayManager(nil)
	factory, ok := m.factories["slack"]
	if !ok || factory.ConfigKey == nil || factory.New == nil {
		t.Fatal("slack factory missing")
	}
}
