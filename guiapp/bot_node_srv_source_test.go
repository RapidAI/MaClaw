package guiapp

import (
	"errors"
	"strings"
	"testing"
)

// A machine that already runs a MaClawSrv keeps running it: that is the
// default the user asked for.
func TestBotNodeSrvSourceAutoReusesTheInstalledSrv(t *testing.T) {
	probe := BotNodeSrvProbe{Installed: true, Active: true, Version: "12898", HasSecret: true, HasTokenSecret: true}
	got, err := botNodeSrvSourceFor(botNodeSrvSourceAuto, false, probe, nil)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if got != botNodeSrvSourceExisting {
		t.Fatalf("source=%q, want the installed one", got)
	}
}

// Nothing to reuse means no srv. Installing one is an explicit choice.
func TestBotNodeSrvSourceAutoWithoutAUsableSrv(t *testing.T) {
	got, err := botNodeSrvSourceFor(botNodeSrvSourceAuto, false, BotNodeSrvProbe{}, nil)
	if err != nil || got != botNodeSrvSourceNone {
		t.Fatalf("source=%q err=%v", got, err)
	}
	// An installed srv the Hub cannot authenticate is not usable either.
	got, err = botNodeSrvSourceFor(botNodeSrvSourceAuto, false, BotNodeSrvProbe{Installed: true}, nil)
	if err != nil || got != botNodeSrvSourceNone {
		t.Fatalf("source=%q err=%v", got, err)
	}
}

// Asking for the installed one must fail loudly instead of quietly putting
// another srv on that machine.
func TestBotNodeSrvSourceExistingIsRefusedWhenThereIsNothingToReuse(t *testing.T) {
	_, err := botNodeSrvSourceFor(botNodeSrvSourceExisting, false, BotNodeSrvProbe{}, nil)
	if err == nil || !strings.Contains(err.Error(), "没有 MaClawSrv") {
		t.Fatalf("err=%v", err)
	}
	_, err = botNodeSrvSourceFor(botNodeSrvSourceExisting, false, BotNodeSrvProbe{Installed: true}, nil)
	if err == nil || !strings.Contains(err.Error(), "MACLAW_ADMIN_SECRET") {
		t.Fatalf("err=%v", err)
	}
	_, err = botNodeSrvSourceFor(botNodeSrvSourceExisting, false, BotNodeSrvProbe{}, errors.New("SSH 连接失败"))
	if err == nil || !strings.Contains(err.Error(), "SSH 连接失败") {
		t.Fatalf("err=%v", err)
	}
}

// An older client only knows the with_srv switch: it keeps the old meaning.
func TestBotNodeSrvSourceKeepsTheOldSwitchForOlderClients(t *testing.T) {
	got, err := botNodeSrvSourceFor("", true, BotNodeSrvProbe{}, nil)
	if err != nil || got != botNodeSrvSourceInstall {
		t.Fatalf("source=%q err=%v", got, err)
	}
	got, err = botNodeSrvSourceFor("", false, BotNodeSrvProbe{}, nil)
	if err != nil || got != botNodeSrvSourceNone {
		t.Fatalf("source=%q err=%v", got, err)
	}
}

func TestParseBotNodeSrvProbe(t *testing.T) {
	probe, err := parseBotNodeSrvProbe(`{"installed":true,"active":true,"version":"12898","binary_path":"/opt/maclaw-node/maclawsrv","has_secret":true,"has_token_secret":true,"data_root":"/var/lib/maclaw/srv","node_id":"abc","desktopd":true}`)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if !probe.Installed || !probe.Active || probe.Version != "12898" || !probe.HasSecret || !probe.HasTokenSecret {
		t.Fatalf("probe=%+v", probe)
	}
	if probe.DataRoot != "/var/lib/maclaw/srv" || probe.NodeID != "abc" || !probe.Desktopd {
		t.Fatalf("probe=%+v", probe)
	}
	if _, err := parseBotNodeSrvProbe("   "); err == nil {
		t.Fatal("an empty line is not a probe")
	}
	if _, err := parseBotNodeSrvProbe("not json"); err == nil {
		t.Fatal("garbage is not a probe")
	}
}

func TestBotNodeSrvSourceOfReadsRecordsWrittenBeforeTheField(t *testing.T) {
	if got := botNodeSrvSourceOf(BotNodeRecord{WithSrv: true}); got != botNodeSrvSourceInstall {
		t.Fatalf("source=%q", got)
	}
	if got := botNodeSrvSourceOf(BotNodeRecord{}); got != botNodeSrvSourceNone {
		t.Fatalf("source=%q", got)
	}
	if got := botNodeSrvSourceOf(BotNodeRecord{SrvSource: botNodeSrvSourceExisting, WithSrv: true}); got != botNodeSrvSourceExisting {
		t.Fatalf("source=%q", got)
	}
}

func TestBotNodeSrvSourceModeWritesTheRunbookValue(t *testing.T) {
	if got := botNodeSrvSourceMode(botNodeSrvSourceExisting); got != "existing" {
		t.Fatalf("mode=%q", got)
	}
	if got := botNodeSrvSourceMode(botNodeSrvSourceInstall); got != "1" {
		t.Fatalf("mode=%q", got)
	}
	if got := botNodeSrvSourceMode(botNodeSrvSourceNone); got != "0" {
		t.Fatalf("mode=%q", got)
	}
}

// The installer agent reads the mode out of the prompt. Reusing the
// installed srv has to say so, and has to forbid overwriting it.
func TestBotNodePromptAsksForTheInstalledSrv(t *testing.T) {
	rec := BotNodeRecord{Host: "10.0.0.2", Port: 22, User: "root", HubURL: "https://hub.example", WithSrv: true, SrvSource: botNodeSrvSourceExisting, SrvVersion: "12898"}
	prompt := botNodePrompt(rec, "pw", desktopNodePrivilege{}, "CODE", false)
	if !strings.Contains(prompt, "WITH_SRV=existing") {
		t.Fatalf("prompt does not ask for the installed srv:\n%s", prompt)
	}
	if !strings.Contains(prompt, "不要编译、不要安装、不要覆盖它") {
		t.Fatalf("prompt does not forbid overwriting it:\n%s", prompt)
	}
	if !strings.Contains(prompt, "12898") {
		t.Fatalf("prompt does not name the version it found:\n%s", prompt)
	}
	install := botNodePrompt(BotNodeRecord{Host: "10.0.0.2", Port: 22, User: "root", HubURL: "https://hub.example", WithSrv: true}, "pw", desktopNodePrivilege{}, "CODE", false)
	if !strings.Contains(install, "WITH_SRV=1") {
		t.Fatalf("prompt does not install a srv:\n%s", install)
	}
	none := botNodePrompt(BotNodeRecord{Host: "10.0.0.2", Port: 22, User: "root", HubURL: "https://hub.example"}, "pw", desktopNodePrivilege{}, "CODE", false)
	if !strings.Contains(none, "WITH_SRV=0") {
		t.Fatalf("prompt does not skip the srv:\n%s", none)
	}
}
