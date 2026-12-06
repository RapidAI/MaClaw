package botmgmt

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// The IM channel finds the account's bots through the instance metadata:
// "hub_bot_team" is the roster, "hub_bot_id" names the bot this instance
// is. Hub has to write both when it provisions a bot, and push the roster
// again whenever the team changes — a roster left behind sends the IM
// channel to the previous bot.

// botTeamFake is a MaClawSrv that keeps the instance metadata it is given.
type botTeamFake struct {
	mu        sync.Mutex
	created   []map[string]string
	instances map[string]map[string]string
	patched   map[string]map[string]string
	next      int
}

func (f *botTeamFake) instance(id string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.instances[id]
}

func (f *botTeamFake) patch(id string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patched[id]
}

func (f *botTeamFake) createMetadata() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.created) == 0 {
		return nil
	}
	return f.created[0]
}

// botTeamLine finds one bot in a roster Hub wrote.
func botTeamLine(team, botID string) string {
	for _, line := range strings.Split(team, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) > 0 && strings.TrimSpace(parts[0]) == botID {
			return line
		}
	}
	return ""
}

// newBotTeamService starts a fake MaClawSrv and a Hub service on it.
func newBotTeamService(t *testing.T, bots []Bot, primary string) (*Service, *botTeamFake) {
	t.Helper()
	fake := &botTeamFake{
		instances: map[string]map[string]string{},
		patched:   map[string]map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/token":
			_, _ = w.Write([]byte(`{"access_token":"bearer-alice","principal":{"user_id":"user_alice"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/instances":
			var body struct {
				Metadata map[string]string `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fake.mu.Lock()
			fake.next++
			id := fmt.Sprintf("inst-%d", fake.next)
			fake.created = append(fake.created, body.Metadata)
			fake.instances[id] = body.Metadata
			fake.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + id + `"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/instances/")
			fake.mu.Lock()
			meta := fake.instances[id]
			fake.mu.Unlock()
			if meta == nil {
				meta = map[string]string{}
			}
			raw, _ := json.Marshal(map[string]any{"id": id, "metadata": meta})
			_, _ = w.Write(raw)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/api/v1/instances/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v1/instances/")
			var body struct {
				Metadata map[string]string `json:"metadata"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			fake.mu.Lock()
			fake.patched[id] = body.Metadata
			fake.instances[id] = body.Metadata
			fake.mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	settings := &memSettings{}
	rec := record{
		BaseURL:     srv.URL,
		AccessToken: "secret-token",
		AdminSecret: "admin-secret",
		Principals: []ownerPrincipal{{
			HubUserID: "alice", TenantID: "maclaw-tenant", UserID: "user_alice", APIKey: "key-alice", APISecret: "sec-alice",
		}},
		Bots:   bots,
		Grants: []Grant{{ID: "g1", Scope: ScopeUser, TargetID: "alice"}},
	}
	if primary != "" {
		rec.PrimaryBot = map[string]string{"alice": primary}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Set(context.Background(), storageKey("tenant-a"), string(raw)); err != nil {
		t.Fatal(err)
	}
	svc := NewService(settings)
	svc.HTTP = srv.Client()
	return svc, fake
}

// A new bot has to be part of the team the moment it exists: its own
// instance names it, and the roster it carries already lists it.
func TestCreateBotWritesTheTeamIntoTheInstance(t *testing.T) {
	svc, fake := newBotTeamService(t, nil, "")
	ctx := context.Background()
	no := false
	bot, err := svc.CreateBotForUserDesktop(ctx, "tenant-a", "alice", "采集员", "", &no)
	if err != nil {
		t.Fatal(err)
	}
	created := fake.createMetadata()
	if created == nil {
		t.Fatal("the instance was not created")
	}
	if created["hub_bot_id"] != bot.ID {
		t.Fatalf("hub_bot_id = %q want %q", created["hub_bot_id"], bot.ID)
	}
	line := botTeamLine(created["hub_bot_team"], bot.ID)
	if line == "" {
		t.Fatalf("the roster does not list the new bot: %q", created["hub_bot_team"])
	}
	parts := strings.Split(line, "\t")
	if len(parts) < 3 || parts[1] != "采集员" {
		t.Fatalf("roster line = %q", line)
	}
	if !strings.EqualFold(parts[2], "true") {
		t.Fatalf("the only bot must be the primary one: %q", line)
	}
}

// Marking another bot primary is a team change. The roster every instance
// carries has to say so, or the IM channel keeps talking to the old bot.
func TestSetPrimaryBotPushesTheRosterToEveryInstance(t *testing.T) {
	bots := []Bot{
		{ID: "bot_a", Name: "旧主 bot", InstanceID: "inst-a", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_b", Name: "新主 bot", InstanceID: "inst-b", OwnerUserID: "alice", CreatedAt: "2026-01-02T00:00:00Z"},
	}
	svc, fake := newBotTeamService(t, bots, "bot_a")
	ctx := context.Background()
	if err := svc.SetPrimaryBot(ctx, "tenant-a", "alice", "bot_b"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"inst-a", "inst-b"} {
		patch := fake.patch(id)
		if patch == nil {
			t.Fatalf("instance %s was not refreshed", id)
		}
		line := botTeamLine(patch["hub_bot_team"], "bot_b")
		if line == "" {
			t.Fatalf("instance %s roster = %q", id, patch["hub_bot_team"])
		}
		parts := strings.Split(line, "\t")
		if !strings.EqualFold(parts[2], "true") {
			t.Fatalf("instance %s roster does not mark the new primary: %q", id, line)
		}
		if other := botTeamLine(patch["hub_bot_team"], "bot_a"); other == "" {
			t.Fatalf("instance %s roster lost the other bot: %q", id, patch["hub_bot_team"])
		}
	}
}

// A rename is a team change too: the roster carries the names.
func TestUpdateBotPushesTheRenamedRoster(t *testing.T) {
	bots := []Bot{
		{ID: "bot_a", Name: "旧名字", InstanceID: "inst-a", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
	}
	svc, fake := newBotTeamService(t, bots, "bot_a")
	ctx := context.Background()
	if _, err := svc.UpdateBot(ctx, "tenant-a", "bot_a", "新名字", ""); err != nil {
		t.Fatal(err)
	}
	patch := fake.patch("inst-a")
	if patch == nil {
		t.Fatal("the instance was not refreshed")
	}
	line := botTeamLine(patch["hub_bot_team"], "bot_a")
	if line == "" {
		t.Fatalf("roster = %q", patch["hub_bot_team"])
	}
	parts := strings.Split(line, "\t")
	if len(parts) < 2 || parts[1] != "新名字" {
		t.Fatalf("roster line = %q", line)
	}
}

// A local bot (one that runs on the person's own machine) joins the
// team the IM channel reads. The heartbeat that only refreshes its
// capabilities must not push the roster again.
func TestRegisterLocalBotPushesItIntoTheRoster(t *testing.T) {
	bots := []Bot{
		{ID: "bot_a", Name: "云端 bot", InstanceID: "inst-a", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
	}
	svc, fake := newBotTeamService(t, bots, "bot_a")
	ctx := context.Background()
	local, err := svc.RegisterLocalBot(ctx, "tenant-a", "alice", LocalBot{Name: "本机 bot", Device: "desk-1"})
	if err != nil {
		t.Fatal(err)
	}
	patch := fake.patch("inst-a")
	if patch == nil {
		t.Fatal("the instance was not refreshed")
	}
	line := botTeamLine(patch["hub_bot_team"], local.ID)
	if line == "" {
		t.Fatalf("the roster does not list the local bot: %q", patch["hub_bot_team"])
	}
	parts := strings.Split(line, "\t")
	if len(parts) < 4 || parts[3] != "local" {
		t.Fatalf("roster line = %q", line)
	}
	// The next heartbeat only refreshes capabilities and the last seen
	// time. Neither is part of the roster, so nothing may be written.
	before := len(fake.patched)
	if _, err := svc.RegisterLocalBot(ctx, "tenant-a", "alice", LocalBot{Name: "本机 bot", Device: "desk-1"}); err != nil {
		t.Fatal(err)
	}
	if len(fake.patched) != before {
		t.Fatalf("a heartbeat wrote the roster again: %d writes", len(fake.patched)-before)
	}
}

// A removed local bot must leave the roster too.
func TestRemoveLocalBotDropsItFromTheRoster(t *testing.T) {
	bots := []Bot{
		{ID: "bot_a", Name: "云端 bot", InstanceID: "inst-a", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
	}
	svc, fake := newBotTeamService(t, bots, "bot_a")
	ctx := context.Background()
	local, err := svc.RegisterLocalBot(ctx, "tenant-a", "alice", LocalBot{Name: "本机 bot", Device: "desk-1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RemoveLocalBot(ctx, "tenant-a", "alice", local.ID); err != nil {
		t.Fatal(err)
	}
	patch := fake.patch("inst-a")
	if patch == nil {
		t.Fatal("the instance was not refreshed")
	}
	if line := botTeamLine(patch["hub_bot_team"], local.ID); line != "" {
		t.Fatalf("the removed local bot is still in the roster: %q", line)
	}
}

// A removed bot must leave the roster, or the IM channel still offers it.
func TestRemoveBotDropsItFromTheRoster(t *testing.T) {
	bots := []Bot{
		{ID: "bot_a", Name: "留下", InstanceID: "inst-a", OwnerUserID: "alice", CreatedAt: "2026-01-01T00:00:00Z"},
		{ID: "bot_b", Name: "删掉", InstanceID: "inst-b", OwnerUserID: "alice", CreatedAt: "2026-01-02T00:00:00Z"},
	}
	svc, fake := newBotTeamService(t, bots, "bot_a")
	ctx := context.Background()
	if err := svc.DeleteBot(ctx, "tenant-a", "bot_b"); err != nil {
		t.Fatal(err)
	}
	patch := fake.patch("inst-a")
	if patch == nil {
		t.Fatal("the instance was not refreshed")
	}
	if line := botTeamLine(patch["hub_bot_team"], "bot_b"); line != "" {
		t.Fatalf("the removed bot is still in the roster: %q", line)
	}
	if line := botTeamLine(patch["hub_bot_team"], "bot_a"); line == "" {
		t.Fatalf("the roster lost the bot that stayed: %q", patch["hub_bot_team"])
	}
}
