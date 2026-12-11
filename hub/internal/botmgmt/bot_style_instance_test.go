package botmgmt

import (
	"context"
	"testing"
)

// The personality has to reach the instance, not only the dispatcher.
//
// Hub and MaClawSrv do not talk to each other in the other direction, and an
// IM line is answered by the instance. A soul that stays in Hub is a soul
// the IM channel never hears.
func TestBotStyleReachesTheInstance(t *testing.T) {
	svc, fake := newBotTeamService(t, nil, "")
	ctx := context.Background()
	no := false
	bot, err := svc.CreateBotForUserDesktop(ctx, "tenant-a", "alice", "小龙", "", &no)
	if err != nil {
		t.Fatal(err)
	}
	soul, mem := "叫我小龙", "主人写知乎"
	if _, err := svc.SetBotStyleForUser(ctx, "tenant-a", "alice", bot.ID, BotStyleInput{Soul: &soul, Memory: &mem}); err != nil {
		t.Fatal(err)
	}
	patch := fake.patch(bot.InstanceID)
	if patch == nil {
		t.Fatalf("the instance %s did not get the personality", bot.InstanceID)
	}
	if patch[desktopBotStyleSoulKey] != soul || patch[desktopBotStyleMemoryKey] != mem {
		t.Fatalf("instance personality = %#v", patch)
	}

	// A second version replaces it on the instance too.
	other := "叫阿龙"
	if _, err := svc.SetBotStyleForUser(ctx, "tenant-a", "alice", bot.ID, BotStyleInput{Soul: &other}); err != nil {
		t.Fatal(err)
	}
	if patch = fake.patch(bot.InstanceID); patch == nil || patch[desktopBotStyleSoulKey] != other {
		t.Fatalf("the instance kept the old personality: %#v", patch)
	}

	// A rollback is a new personality, so it travels the same way.
	if _, err := svc.RollbackBotStyleForUser(ctx, "tenant-a", "alice", bot.ID, 1); err != nil {
		t.Fatal(err)
	}
	if patch = fake.patch(bot.InstanceID); patch == nil || patch[desktopBotStyleSoulKey] != soul {
		t.Fatalf("the rollback did not reach the instance: %#v", patch)
	}
}
