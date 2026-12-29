package guiapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPetCompanionNurtureSQLiteLifecycle(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local)

	// Initial status has sensible defaults and all 4 actions ready.
	initStatus := app.getPetCompanionStatusAt("ragdoll", t0)
	if initStatus.PackID != "ragdoll" || initStatus.BondLevel != 1 || initStatus.BondKey != "lv1_meet" {
		t.Fatalf("unexpected initial status: %+v", initStatus)
	}
	if len(initStatus.Actions) != 4 {
		t.Fatalf("actions = %d, want 4", len(initStatus.Actions))
	}
	for _, act := range initStatus.Actions {
		if !act.Available || act.CooldownRemainSec != 0 {
			t.Fatalf("expected action %s available initially, got %+v", act.Action, act)
		}
	}

	// Perform pet action -> XP, mood, rearing credit, streak=1, milestone first_care.
	res := app.performPetCareActionAt("ragdoll", PetCareActionPet, t0)
	if !res.OK || res.DeltaXP != 12 || res.CreditMS != 10_000 {
		t.Fatalf("pet result = %+v", res)
	}
	if res.UnlockedMilestone != "first_care" {
		t.Fatalf("unlocked = %q, want first_care", res.UnlockedMilestone)
	}
	if res.Status.StreakDays != 1 || res.Status.PetCount != 1 {
		t.Fatalf("status after pet = %+v", res.Status)
	}

	// Immediate repeat is blocked by cooldown.
	dup := app.performPetCareActionAt("ragdoll", PetCareActionPet, t0.Add(5*time.Second))
	if dup.OK || dup.Message != "cooldown" || dup.CooldownRemainSec <= 0 {
		t.Fatalf("expected cooldown block, got %+v", dup)
	}

	// Feed, play, nap work cleanly and accumulate XP/rearing time.
	if r := app.performPetCareActionAt("ragdoll", PetCareActionFeed, t0.Add(1*time.Second)); !r.OK || r.Status.FeedCount != 1 {
		t.Fatalf("feed failed: %+v", r)
	}
	if r := app.performPetCareActionAt("ragdoll", PetCareActionPlay, t0.Add(2*time.Second)); !r.OK || r.Status.PlayCount != 1 {
		t.Fatalf("play failed: %+v", r)
	}
	if r := app.performPetCareActionAt("ragdoll", PetCareActionNap, t0.Add(3*time.Second)); !r.OK || r.Status.NapCount != 1 {
		t.Fatalf("nap failed: %+v", r)
	}

	// Persistence check: fresh App instance pointing to same home reloads from SQLite.
	reloadedApp := &App{testHomeDir: home}
	reloaded := reloadedApp.getPetCompanionStatusAt("ragdoll", t0.Add(4*time.Second))
	wantXP := int64(12 + 18 + 22 + 10)
	if reloaded.AffectionXP != wantXP {
		t.Fatalf("reloaded XP = %d, want %d", reloaded.AffectionXP, wantXP)
	}
	if reloaded.PetCount != 1 || reloaded.FeedCount != 1 || reloaded.PlayCount != 1 || reloaded.NapCount != 1 {
		t.Fatalf("reloaded counts mismatch: %+v", reloaded)
	}
	if reloaded.RearingLoadedMS < 55_000 {
		t.Fatalf("reloaded rearing ms = %d, want >= 55000", reloaded.RearingLoadedMS)
	}
	if len(reloaded.Milestones) == 0 || reloaded.Milestones[0].Key != "first_care" {
		t.Fatalf("reloaded milestones = %+v", reloaded.Milestones)
	}

	// Verify strictly NO .json/.jsonl files were written in data dir.
	entries, err := os.ReadDir(app.GetDataDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := strings.ToLower(entry.Name())
		if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".jsonl") {
			t.Fatalf("forbidden JSON persistence file created: %s", filepath.Join(app.GetDataDir(), entry.Name()))
		}
	}
}

func TestPetCompanionBondLevelUpStreakAndLowEnergyGuard(t *testing.T) {
	home := t.TempDir()
	app := &App{testHomeDir: home}
	day1 := time.Date(2026, 12, 26, 9, 0, 0, 0, time.Local)

	// Drain energy via repeated plays spaced past cooldown until low_energy guard triggers.
	// Start energy is 86; each play costs 10.
	now := day1
	var leveledUp bool
	for i := 0; i < 8; i++ {
		res := app.performPetCareActionAt("ragdoll", PetCareActionPlay, now)
		if res.LeveledUp {
			leveledUp = true
		}
		if !res.OK {
			if res.Message != "low_energy" {
				t.Fatalf("step %d unexpected failure: %+v", i, res)
			}
			break
		}
		now = now.Add(2 * time.Minute)
	}
	if !leveledUp {
		t.Fatal("expected play interactions to level up bond from Lv.1 to Lv.2 (>=100 XP)")
	}
	// Verify low energy rejects play cleanly.
	blocked := app.performPetCareActionAt("ragdoll", PetCareActionPlay, now.Add(2*time.Minute))
	if blocked.OK || blocked.Message != "low_energy" {
		t.Fatalf("expected low_energy block, got %+v", blocked)
	}
	// Nap restores energy and unlocks play again.
	napped := app.performPetCareActionAt("ragdoll", PetCareActionNap, now.Add(3*time.Minute))
	if !napped.OK || napped.Status.EnergyScore < 35 {
		t.Fatalf("nap did not restore energy: %+v", napped)
	}

	// Streak across 3 consecutive days unlocks streak_3 milestone.
	day2 := day1.AddDate(0, 0, 1)
	day3 := day1.AddDate(0, 0, 2)
	r2 := app.performPetCareActionAt("ragdoll", PetCareActionPet, day2)
	if !r2.OK || r2.Status.StreakDays != 2 {
		t.Fatalf("day2 streak = %+v", r2.Status)
	}
	r3 := app.performPetCareActionAt("ragdoll", PetCareActionPet, day3)
	if !r3.OK || r3.Status.StreakDays != 3 {
		t.Fatalf("day3 streak = %+v", r3.Status)
	}
	foundStreak3 := false
	for _, m := range r3.Status.Milestones {
		if m.Key == "streak_3" {
			foundStreak3 = true
			break
		}
	}
	if !foundStreak3 {
		t.Fatalf("expected streak_3 milestone in %+v", r3.Status.Milestones)
	}

	// Task assist hook increments count and XP.
	for i := 0; i < 10; i++ {
		app.notePetCompanionTaskDone(day3.Add(time.Duration(i) * time.Minute))
	}
	afterTasks := app.getPetCompanionStatusAt("ragdoll", day3.Add(15*time.Minute))
	if afterTasks.TaskAssistCount != 10 {
		t.Fatalf("task_assist_count = %d, want 10", afterTasks.TaskAssistCount)
	}
	foundHelper := false
	for _, m := range afterTasks.Milestones {
		if m.Key == "task_helper_10" {
			foundHelper = true
			break
		}
	}
	if !foundHelper {
		t.Fatalf("expected task_helper_10 milestone in %+v", afterTasks.Milestones)
	}
}

func TestPetNurtureDriftAwakeAndOvernight(t *testing.T) {
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, time.Local)
	p := petNurtureProfile{
		packID:      "ragdoll",
		moodScore:   95,
		energyScore: 80,
		updatedUnix: t0.Unix(),
	}
	// 3 hours awake: energy drops by 6, mood gently drifts toward 70.
	awake := applyPetNurtureDrift(p, t0.Add(3*time.Hour))
	if awake.energyScore >= 80 || awake.energyScore < 30 {
		t.Fatalf("awake energy drift out of range: %d", awake.energyScore)
	}
	if awake.moodScore >= 95 || awake.moodScore < 70 {
		t.Fatalf("awake mood drift out of range: %d", awake.moodScore)
	}
	// 10 hours overnight from tired state: energy recovers toward 88.
	tired := petNurtureProfile{
		packID:      "ragdoll",
		moodScore:   60,
		energyScore: 30,
		updatedUnix: t0.Unix(),
	}
	rested := applyPetNurtureDrift(tired, t0.Add(10*time.Hour))
	if rested.energyScore <= 30 || rested.energyScore > 88 {
		t.Fatalf("overnight energy recovery out of range: %d", rested.energyScore)
	}
}

func TestPetCompanionSecondaryPackIsolationBrokenStreakAndLiveEvents(t *testing.T) {
	home := t.TempDir()
	var emitted []string
	app := &App{
		testHomeDir: home,
		testEmit: func(name string, _ ...interface{}) {
			emitted = append(emitted, name)
		},
	}
	day1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.Local)

	// Simulate an active running pet ("ragdoll") with saved write-coalescing state.
	app.petRearing.mu.Lock()
	app.petRearing.running = true
	app.petRearing.pack = "ragdoll"
	app.petRearing.loaded = 123_456
	app.petRearing.savedValid = true
	app.petRearing.savedPack = "ragdoll"
	app.petRearing.savedLoaded = 123_456
	savedAt := day1
	app.petRearing.lastSavedAt = savedAt
	app.petRearing.mu.Unlock()

	// Querying status for a secondary pack must NOT clobber ragdoll's saved* state.
	_ = app.getPetCompanionStatusAt("other-pack", day1)
	app.petRearing.mu.Lock()
	if app.petRearing.savedPack != "ragdoll" || app.petRearing.savedLoaded != 123_456 || !app.petRearing.lastSavedAt.Equal(savedAt) {
		t.Fatalf("secondary pack query corrupted live rearing cache: pack=%q loaded=%d at=%v",
			app.petRearing.savedPack, app.petRearing.savedLoaded, app.petRearing.lastSavedAt)
	}
	app.petRearing.mu.Unlock()

	// Build a 2-day streak, then skip 3 days: status must report 0 (broken), not stale 2.
	if r := app.performPetCareActionAt("ragdoll", PetCareActionPet, day1); !r.OK || r.Status.StreakDays != 1 {
		t.Fatalf("day1 care = %+v", r)
	}
	if r := app.performPetCareActionAt("ragdoll", PetCareActionPet, day1.AddDate(0, 0, 1)); !r.OK || r.Status.StreakDays != 2 {
		t.Fatalf("day2 care = %+v", r)
	}
	afterGap := app.getPetCompanionStatusAt("ragdoll", day1.AddDate(0, 0, 4))
	if afterGap.StreakDays != 0 {
		t.Fatalf("broken streak reported %d, want 0", afterGap.StreakDays)
	}
	restarted := app.performPetCareActionAt("ragdoll", PetCareActionPet, day1.AddDate(0, 0, 4))
	if !restarted.OK || restarted.Status.StreakDays != 1 {
		t.Fatalf("restarted streak = %+v, want 1", restarted.Status)
	}

	// Task completion emits live pet:companion-updated event.
	emitted = nil
	app.notePetCompanionTaskDone(day1.AddDate(0, 0, 4).Add(time.Minute))
	foundEmit := false
	for _, ev := range emitted {
		if ev == "pet:companion-updated" {
			foundEmit = true
			break
		}
	}
	if !foundEmit {
		t.Fatalf("expected pet:companion-updated event on task_done, got %v", emitted)
	}

	// When the pet window is hidden (running == false), resolveCompanionPackID("")
	// must NOT shadow the configured skin with a stale cached petRearing.pack.
	app.petRearing.mu.Lock()
	app.petRearing.running = false
	app.petRearing.pack = "stale-hidden-pack"
	app.petRearing.mu.Unlock()
	if got := app.resolveCompanionPackID(""); got != "ragdoll" {
		t.Fatalf("resolveCompanionPackID when hidden = %q, want ragdoll", got)
	}
	// Malformed / overlong WebView-supplied packIDs must be rejected and fall
	// back to the configured pack rather than creating bogus DB rows.
	for _, bad := range []string{"../evil", "a/b", `a\b`, ".", "..", "bad\x00id", strings.Repeat("x", 129)} {
		if got := app.resolveCompanionPackID(bad); got != "ragdoll" {
			t.Fatalf("resolveCompanionPackID(%q) = %q, want fallback ragdoll", bad, got)
		}
	}

	// A stale/foreign petRearing.announced from a hidden other pack must NOT
	// unlock a rearing milestone for the active configured pack during task_done.
	app.petRearing.mu.Lock()
	app.petRearing.running = false
	app.petRearing.pack = "other-pack"
	app.petRearing.announced = "settled"
	app.petRearing.mu.Unlock()
	app.notePetCompanionTaskDone(day1.AddDate(0, 0, 4).Add(15 * time.Minute))
	ragdollSt := app.getPetCompanionStatusAt("ragdoll", day1.AddDate(0, 0, 4).Add(15*time.Minute))
	for _, m := range ragdollSt.Milestones {
		if m.Key == "rearing_settled" {
			t.Fatalf("notePetCompanionTaskDone leaked stale rearing_settled milestone onto ragdoll")
		}
	}
}
