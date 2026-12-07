package localrelay

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// The three-state permission is per caller: one computer can let the MBot
// bot act without questions while the cloud agent is turned off.
func TestCallerAccessIsPerCaller(t *testing.T) {
	s := Settings{
		Permission: PermissionAsk,
		Callers: map[string]CallerAccess{
			string(CallerMBot):       {Files: AccessModeFull, Network: AccessModeAsk},
			string(CallerCloudAgent): {Files: AccessModeDenied, Network: AccessModeFull},
		},
	}.Normalize()
	if got := s.FileAccess(string(CallerMBot)); got != AccessModeFull {
		t.Fatalf("mbot files = %q", got)
	}
	if got := s.NetworkAccess(string(CallerMBot)); got != AccessModeAsk {
		t.Fatalf("mbot network = %q", got)
	}
	if got := s.FileAccess(string(CallerCloudAgent)); got != AccessModeDenied {
		t.Fatalf("cloud agent files = %q", got)
	}
	if got := s.NetworkAccess(string(CallerCloudAgent)); got != AccessModeFull {
		t.Fatalf("cloud agent network = %q", got)
	}
	// A caller nobody knows about asks first.
	if got := s.FileAccess("someone-else"); got != AccessModeAsk {
		t.Fatalf("unknown caller files = %q", got)
	}
	if got := s.NetworkAccess("someone-else"); got != AccessModeAsk {
		t.Fatalf("unknown caller network = %q", got)
	}
}

// An old settings file has one permission for everything. It becomes the
// MBot caller answer; the cloud agent starts at ask and never inherits a
// global full.
func TestLegacyPermissionBecomesTheMBotAnswerOnly(t *testing.T) {
	s := Settings{Permission: PermissionFull}.Normalize()
	if got := s.FileAccess(string(CallerMBot)); got != AccessModeFull {
		t.Fatalf("mbot files = %q", got)
	}
	if got := s.NetworkAccess(string(CallerMBot)); got != AccessModeFull {
		t.Fatalf("mbot network = %q", got)
	}
	if got := s.FileAccess(string(CallerCloudAgent)); got != AccessModeAsk {
		t.Fatalf("the cloud agent inherited the global full: %q", got)
	}
	if got := s.NetworkAccess(string(CallerCloudAgent)); got != AccessModeAsk {
		t.Fatalf("the cloud agent inherited the global full: %q", got)
	}
	if !s.FullAccess() {
		t.Fatal("the legacy full answer is still the mbot answer")
	}
}

// denied is final: a whitelisted host is still refused, and the person is
// not asked about it.
func TestDeniedRefusesEvenAWhitelistedTarget(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			NetAllow:       []string{"10.1.2.3:22"},
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeDenied, Network: AccessModeDenied},
			},
		}
	}
	docs := filepath.Join(r.home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(docs, "a.txt")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The host is on the shared whitelist: refused all the same.
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerCloudAgent), Host: "10.1.2.3", Port: 22})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("a whitelisted host was not refused: %v", err)
	}
	// The same for a file on this computer.
	_, err = r.broker.Call(context.Background(), r.key, Request{Op: OpCheckRead, BotID: "b1", Caller: string(CallerCloudAgent), Path: file})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("a file was not refused: %v", err)
	}
	if r.prompts.Load() != 0 {
		t.Fatalf("a refused caller still asked the person %d times", r.prompts.Load())
	}
}

// Full control does not ask and does not look at the whitelist.
func TestFullControlNeverAsks(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeFull, Network: AccessModeFull},
			},
		}
	}
	docs := filepath.Join(r.home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(docs, "a.txt")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A folder nobody allowed and a host nobody allowed.
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckRead, BotID: "b1", Caller: string(CallerCloudAgent), Path: file}); err != nil {
		t.Fatalf("full control refused a file: %v", err)
	}
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerCloudAgent), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("full control refused a host: %v", err)
	}
	if r.prompts.Load() != 0 {
		t.Fatalf("full control asked %d times", r.prompts.Load())
	}
}

// ask consults the shared whitelist: a listed host goes through, an
// unlisted one asks.
func TestAskUsesTheSharedWhitelist(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			NetAllow:       []string{"10.1.2.3:22"},
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerCloudAgent), Host: "10.1.2.3", Port: 22}); err != nil {
		t.Fatalf("a whitelisted host was refused: %v", err)
	}
	if r.prompts.Load() != 0 {
		t.Fatalf("a whitelisted host still asked the person")
	}
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerCloudAgent), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("the question was not answered: %v", err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("prompts = %d", r.prompts.Load())
	}
}

// The whitelist belongs to this computer, not to one caller: an always
// answer opens the target for everybody.
func TestAnAlwaysAnswerOpensTheTargetForEveryCaller(t *testing.T) {
	r := newRig(t, Settings{}, func(context.Context, Prompt) Answer { return AnswerAlways })
	settings := Settings{
		FilesEnabled:   true,
		NetworkEnabled: true,
		Callers: map[string]CallerAccess{
			string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
			string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
		},
	}
	r.agent.Load = func() Settings { return settings }
	// Remember stands in for the app: an always answer adds the target to
	// the shared whitelist.
	r.agent.Remember = func(k string, wl WhitelistEntry) error {
		settings.Approved = append(settings.Approved, k)
		settings.NetAllow = append(settings.NetAllow, wl.Host)
		r.remembered = append(r.remembered, wl)
		return nil
	}
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b1", Caller: string(CallerMBot), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("the question was not answered: %v", err)
	}
	if len(r.remembered) != 1 || r.remembered[0].Host != "10.9.9.9:22" {
		t.Fatalf("remembered = %+v", r.remembered)
	}
	before := r.prompts.Load()
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckDial, BotID: "b2", Caller: string(CallerCloudAgent), Host: "10.9.9.9", Port: 22}); err != nil {
		t.Fatalf("the shared whitelist did not open the host: %v", err)
	}
	if r.prompts.Load() != before {
		t.Fatalf("the shared whitelist still asked the person")
	}
}

// A folder on the shared list does not ask: the person opened it for
// every caller on this computer. A folder outside the list asks.
func TestAFolderOnTheSharedListDoesNotAsk(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	docs := filepath.Join(r.home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(docs, "a.txt")
	if err := os.WriteFile(inside, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(r.home, "elsewhere.txt")
	if err := os.WriteFile(outside, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Roots:        []Root{{Path: docs}},
			Callers: map[string]CallerAccess{
				string(CallerMBot):       {Files: AccessModeAsk, Network: AccessModeAsk},
				string(CallerCloudAgent): {Files: AccessModeAsk, Network: AccessModeAsk},
			},
		}
	}
	for _, caller := range []Caller{CallerMBot, CallerCloudAgent} {
		if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckRead, BotID: "b-" + string(caller), Caller: string(caller), Path: inside}); err != nil {
			t.Fatalf("%s on the shared list: %v", caller, err)
		}
	}
	if r.prompts.Load() != 0 {
		t.Fatalf("a folder on the shared list asked %d times", r.prompts.Load())
	}
	// A folder nobody opened is a new target: the person is asked.
	if _, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckRead, BotID: "b1", Caller: string(CallerCloudAgent), Path: outside}); err != nil {
		t.Fatalf("the question was not answered: %v", err)
	}
	if r.prompts.Load() != 1 {
		t.Fatalf("prompts = %d", r.prompts.Load())
	}
}

// The grant carries the caller: the person's computer knows who is asking
// when a transfer or a tunnel is reused.
func TestTheGrantCarriesTheCallerToTheComputer(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	docs := filepath.Join(r.home, "Docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(docs, "a.txt")
	if err := os.WriteFile(file, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Roots:        []Root{{Path: docs}},
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeDenied, Network: AccessModeDenied},
			},
		}
	}
	// The cloud agent's grant is refused on the computer, even though the
	// folder itself is on the shared list.
	g := r.broker.Mint(Grant{Key: r.key, BotID: "cag_1", Kind: KindToCloud, LocalPath: file, Caller: string(CallerCloudAgent)})
	conn, _, status, info := r.connect(t, map[string]string{"X-Relay-Token": g.Token})
	defer conn.Close()
	if status != http.StatusForbidden || info.Code != CodeDenied {
		t.Fatalf("the cloud agent grant was served: %d %+v", status, info)
	}
	// The same file for the bot: it is served.
	g = r.broker.Mint(Grant{Key: r.key, BotID: "b1", Kind: KindToCloud, LocalPath: file})
	conn2, br2, status2, _ := r.connect(t, map[string]string{"X-Relay-Token": g.Token})
	defer conn2.Close()
	if status2 != http.StatusSwitchingProtocols {
		t.Fatalf("the bot grant was refused: %d", status2)
	}
	got, _ := io.ReadAll(br2)
	if string(got) != "secret" {
		t.Fatalf("the bot grant did not carry the file: %q", got)
	}
}

// lan_copy reaches the intranet machine the file comes from, so the
// network switch applies to it as well: a caller that may not reach the
// network may not pull a file off an intranet machine either.
func TestLanCopyAlsoHonorsTheNetworkSwitch(t *testing.T) {
	r := newRig(t, Settings{}, nil)
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled:   true,
			NetworkEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: AccessModeFull, Network: AccessModeDenied},
			},
		}
	}
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpLanCopy, BotID: "b1", Caller: string(CallerCloudAgent)})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("lan_copy was not refused for the denied network switch: %v", err)
	}
}

// An explicit "ask" is an answer, not a missing value: the per-caller
// field wins over the legacy one, so the person can go back to asking.
func TestAnExplicitAskWinsOverTheLegacyPermission(t *testing.T) {
	s := Settings{
		Permission: PermissionFull,
		Callers: map[string]CallerAccess{
			string(CallerMBot): {Files: AccessModeAsk, Network: AccessModeAsk},
		},
	}.Normalize()
	if got := s.FileAccess(string(CallerMBot)); got != AccessModeAsk {
		t.Fatalf("the explicit ask was overridden: %q", got)
	}
	if got := s.NetworkAccess(string(CallerMBot)); got != AccessModeAsk {
		t.Fatalf("the explicit ask was overridden: %q", got)
	}
}

// "Always allow" remembers the FOLDER, not the file: the next file in
// that folder must not ask again, and a root that points at a file is
// not a folder at all.
func TestAlwaysAllowRemembersTheFolderNotTheFile(t *testing.T) {
	folder := filepath.Join("work", "notes")
	entry := whitelistFor("path:write:"+folder, Prompt{Target: filepath.Join(folder, "report.txt"), Folder: folder})
	if entry.Path != folder {
		t.Fatalf("the whitelist entry is %q, want %q", entry.Path, folder)
	}
	if !entry.Write {
		t.Fatalf("the write entry lost its write flag: %+v", entry)
	}
	read := whitelistFor("path:read:"+folder, Prompt{Target: filepath.Join(folder, "report.txt"), Folder: folder})
	if read.Path != folder || read.Write {
		t.Fatalf("the read entry is %+v", read)
	}
}

// The person turned the caller off while the question was on screen.
// The refusal is final: an answer that arrived after the switch does not
// bring the caller back.
func TestDeniedDuringTheQuestionStillRefuses(t *testing.T) {
	mode := AccessModeAsk
	r := newRig(t, Settings{}, func(context.Context, Prompt) Answer {
		mode = AccessModeDenied
		return AnswerAlways
	})
	r.agent.Load = func() Settings {
		return Settings{
			FilesEnabled: true,
			Callers: map[string]CallerAccess{
				string(CallerCloudAgent): {Files: mode, Network: mode},
			},
		}
	}
	file := filepath.Join(r.home, "notes.txt")
	if err := os.WriteFile(file, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := r.broker.Call(context.Background(), r.key, Request{Op: OpCheckRead, BotID: "b1", Caller: string(CallerCloudAgent), Path: file})
	if CodeOf(err) != CodeDenied {
		t.Fatalf("the request was not refused after the caller was turned off: %v", err)
	}
}
