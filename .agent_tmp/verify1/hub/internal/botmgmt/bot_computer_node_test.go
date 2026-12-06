package botmgmt

import (
	"context"
	"errors"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// chosenComputerDesktop answers like the desktop pool: a home node counts
// only when it is one of this user's own desktop machines, otherwise the
// cloud computer takes over.
type chosenComputerDesktop struct {
	desktopCounter
	owned map[string]string
	cloud string
}

func (d *chosenComputerDesktop) EffectiveComputerNode(_ context.Context, _, userID, homeNodeID string) (string, error) {
	if owner, ok := d.owned[homeNodeID]; ok && owner == userID {
		return homeNodeID, nil
	}
	return d.cloud, nil
}

// A bot may name one of the caller's own computers while its agent keeps
// running on the cloud srv. The computer is stored on the bot.
func TestCreateBotKeepsTheChosenComputer(t *testing.T) {
	svc := newDesktopQuotaService(t, nil)
	cloudChecked := false
	svc.CloudDesktopAssigned = func(context.Context, string, string, []string) error {
		cloudChecked = true
		return ErrCloudDesktopUnassigned
	}
	ctx := context.Background()
	yes := true
	bot, err := svc.CreateBotForUserDesktopKindWithComputer(ctx, "tenant-a", "alice", "own-pc", "", &yes, "", "", "node-gui")
	if err != nil {
		t.Fatalf("bot with its own computer: %v", err)
	}
	if cloudChecked {
		t.Fatal("a bot that brings its own computer must not need a cloud computer")
	}
	if bot.ComputerNodeID != "node-gui" {
		t.Fatalf("computer node = %q", bot.ComputerNodeID)
	}
	if bot.NodeID != "" {
		t.Fatalf("node = %q, the agent stays on the cloud srv", bot.NodeID)
	}
	bots, err := svc.BotsForUser(ctx, "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].ComputerNodeID != "node-gui" {
		t.Fatalf("stored bots = %+v", bots)
	}
}

// The desktop quota still counts a bot that carries its own computer.
func TestCreateBotWithComputerCountsTheDesktopQuota(t *testing.T) {
	svc := newDesktopQuotaService(t, nil)
	ctx := context.Background()
	limit := 1
	if _, err := svc.CreateGrant(ctx, "tenant-a", Grant{Scope: ScopeUser, TargetID: "alice", DesktopBotLimit: &limit}); err != nil {
		t.Fatal(err)
	}
	yes := true
	if _, err := svc.CreateBotForUserDesktopKindWithComputer(ctx, "tenant-a", "alice", "first", "", &yes, "", "", "node-gui"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateBotForUserDesktopKindWithComputer(ctx, "tenant-a", "alice", "second", "", &yes, "", "", "node-gui"); !errors.Is(err, ErrDesktopQuota) {
		t.Fatalf("second desktop bot: %v", err)
	}
}

// Without a computer of its own the bot still needs a cloud computer.
func TestCreateBotWithoutComputerStillNeedsTheCloudComputer(t *testing.T) {
	svc := newDesktopQuotaService(t, nil)
	svc.CloudDesktopAssigned = func(context.Context, string, string, []string) error {
		return ErrCloudDesktopUnassigned
	}
	ctx := context.Background()
	yes := true
	if _, err := svc.CreateBotForUserDesktopKindWithComputer(ctx, "tenant-a", "alice", "cloud-bot", "", &yes, "", "", ""); !errors.Is(err, ErrCloudDesktopUnassigned) {
		t.Fatalf("cloud request without assignment: %v", err)
	}
}

// The srv node keeps its own check: a computer of its own does not make a
// node without a desktop service acceptable as the agent's server.
func TestCreateBotWithComputerKeepsTheSrvNodeCheck(t *testing.T) {
	svc := newDesktopQuotaService(t, nil)
	svc.LanDesktopAvailable = func(context.Context, string, string) bool { return false }
	ctx := context.Background()
	yes := true
	if _, err := svc.CreateBotForUserDesktopKindWithComputer(ctx, "tenant-a", "alice", "bot", "", &yes, "node-srv", "", "node-gui"); !errors.Is(err, ErrNodeDesktopUnavailable) {
		t.Fatalf("srv node without a desktop service: %v", err)
	}
}

// A bot that names its own computer pins that computer; a bot without one
// keeps the old behaviour.
func TestDesktopComputerForUsesTheChosenComputer(t *testing.T) {
	svc := seedPinnedOwner(t, nil)
	svc.Desktop = &chosenComputerDesktop{
		owned: map[string]string{"node-gui": "alice"},
		cloud: "node-cloud",
	}
	ctx := context.Background()
	chosen := svc.desktopComputerFor(ctx, "tenant-a", "alice", Bot{ComputerNodeID: "node-gui", OwnerUserID: "alice"})
	if chosen != "node-gui" {
		t.Fatalf("chosen computer = %q", chosen)
	}
	// A computer the user does not own falls back to the cloud computer,
	// exactly like a node that is not their own.
	foreign := svc.desktopComputerFor(ctx, "tenant-a", "alice", Bot{ComputerNodeID: "node-other", OwnerUserID: "alice"})
	if foreign != "node-cloud" {
		t.Fatalf("foreign computer = %q", foreign)
	}
	// Without a choice the cloud computer answers, as before.
	unbound := svc.desktopComputerFor(ctx, "tenant-a", "alice", Bot{OwnerUserID: "alice"})
	if unbound != "node-cloud" {
		t.Fatalf("unbound computer = %q", unbound)
	}
}

// The chosen computer rides on the bot the API returns.
func TestChosenComputerIsPartOfTheBot(t *testing.T) {
	svc := seedPinnedOwner(t, []Bot{{
		ID: "bot_alice", Name: "duty", InstanceID: "inst_alice", OwnerUserID: "alice",
		ComputerNodeID: "node-gui", DesktopMode: desktop.BotDesktopModeIsolated,
	}})
	bots, err := svc.BotsForUser(context.Background(), "tenant-a", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(bots) != 1 || bots[0].ComputerNodeID != "node-gui" {
		t.Fatalf("bots = %+v", bots)
	}
}
