package user

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- owner 隔离（§12.1） ---

func TestNewModelForOwnerIsolatesOwners(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "user_model.json")

	ownerA, err := NewModelForOwner(base, "desktop-user:D:/projects/a")
	if err != nil {
		t.Fatal(err)
	}
	ownerB, err := NewModelForOwner(base, "desktop-user:D:/projects/b")
	if err != nil {
		t.Fatal(err)
	}
	if ownerA.FilePath() == ownerB.FilePath() {
		t.Fatalf("owners share one store: %s", ownerA.FilePath())
	}

	ev := Evidence{Observation: "uses Go", Timestamp: time.Now(), Source: "pattern"}
	if err := ownerA.UpdateDimension("preferred_languages", "Go", ev); err != nil {
		t.Fatal(err)
	}
	if err := ownerB.UpdateDimension("preferred_languages", "Python", ev); err != nil {
		t.Fatal(err)
	}

	profileB := ownerB.GetProfile()
	if dimensionContainsValue(profileB.PreferredLanguages, "Go") {
		t.Fatalf("owner B saw owner A evidence: %#v", profileB.PreferredLanguages.Values)
	}
	if !dimensionContainsValue(profileB.PreferredLanguages, "Python") {
		t.Fatalf("owner B lost its own evidence: %#v", profileB.PreferredLanguages.Values)
	}

	// 落盘后重开，隔离仍然成立。
	if err := ownerA.Save(); err != nil {
		t.Fatal(err)
	}
	if err := ownerA.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewModelForOwner(base, "desktop-user:D:/projects/a")
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	reopenedProfile := reopened.GetProfile()
	if !dimensionContainsValue(reopenedProfile.PreferredLanguages, "Go") {
		t.Fatalf("owner A lost its evidence after reopen: %#v", reopenedProfile.PreferredLanguages.Values)
	}
	if dimensionContainsValue(reopenedProfile.PreferredLanguages, "Python") {
		t.Fatalf("owner A sees owner B evidence after reopen: %#v", reopenedProfile.PreferredLanguages.Values)
	}
}

func TestDesktopOwnerKeepsBaseStore(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "user_model.json")

	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	defer desktop.Close()
	if desktop.FilePath() != base {
		t.Fatalf("desktop profile left the base store: %s", desktop.FilePath())
	}
}

func TestNonDesktopOwnerDoesNotInheritLegacyProfile(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "user_model.json")
	legacy := `{"communication_style":{"value":"concise","confidence":0.8,"evidence":[],"user_confirmed":false}}`
	if err := os.WriteFile(base, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	owner, err := NewModelForOwner(base, "desktop-user:D:/projects/a")
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if got := owner.GetProfile().CommunicationStyle.Value; got != "" {
		t.Fatalf("non-desktop owner inherited the legacy profile: %q", got)
	}

	// 主档案仍然继承老数据 —— 老用户的画像不能丢。
	desktop, err := NewModelForOwner(base, DesktopOwnerID)
	if err != nil {
		t.Fatal(err)
	}
	defer desktop.Close()
	if got := desktop.GetProfile().CommunicationStyle.Value; got != "concise" {
		t.Fatalf("desktop owner lost the legacy profile: %q", got)
	}
}

// --- 时效分档（§15.3 / D18） ---

func TestExpiredDimensionIsHiddenButKept(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	ev := Evidence{Observation: "ship the release", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension("current_goals", "上线新版本", ev); err != nil {
		t.Fatal(err)
	}

	// 把结论挪到 100 天前（当前主线 TTL 14 天）。
	dim, ok := m.DimensionSnapshot("current_goals")
	if !ok {
		t.Fatal("current_goals missing")
	}
	dim.UpdatedAt = time.Now().Add(-100 * 24 * time.Hour)
	if err := m.SetDimension("current_goals", dim); err != nil {
		t.Fatal(err)
	}
	if expired := m.ExpireStale(time.Now()); expired != 1 {
		t.Fatalf("expected 1 expired dimension, got %d", expired)
	}

	snapshot, _ := m.DimensionSnapshot("current_goals")
	if snapshot.Confidence != 0 {
		t.Fatalf("expired dimension kept confidence: %f", snapshot.Confidence)
	}
	if snapshot.DisplayValue() == "" {
		t.Fatal("expired dimension lost its value")
	}
	if strings.Contains(m.FormatForPrompt(), "上线新版本") {
		t.Fatal("expired dimension still reaches the prompt")
	}
}

func TestUserConfirmedDimensionNeverExpires(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.CorrectDimension("current_goals", "长期目标"); err != nil {
		t.Fatal(err)
	}
	dim, _ := m.DimensionSnapshot("current_goals")
	dim.UpdatedAt = time.Now().Add(-3650 * 24 * time.Hour)
	if err := m.SetDimension("current_goals", dim); err != nil {
		t.Fatal(err)
	}
	if expired := m.ExpireStale(time.Now()); expired != 0 {
		t.Fatalf("user-confirmed dimension expired: %d", expired)
	}
	if !strings.Contains(m.FormatForPrompt(), "长期目标") {
		t.Fatal("user-confirmed dimension dropped out of the prompt")
	}
}

// --- 总开关（D33） ---

func TestProfileModeDefaultsToShadow(t *testing.T) {
	t.Setenv(ProfileModeEnvVar, "")
	if mode := ResolveProfileMode(); mode != ProfileModeShadow {
		t.Fatalf("default mode = %q, want shadow", mode)
	}
	if !ProfileModeCollects() {
		t.Fatal("shadow mode must still collect")
	}
	if ProfileModeInjects() {
		t.Fatal("shadow mode must not inject")
	}

	t.Setenv(ProfileModeEnvVar, "off")
	if mode := ResolveProfileMode(); mode != ProfileModeOff {
		t.Fatalf("mode = %q, want off", mode)
	}
	if ProfileModeCollects() || ProfileModeInjects() {
		t.Fatal("off mode must neither collect nor inject")
	}

	t.Setenv(ProfileModeEnvVar, "on")
	if mode := ResolveProfileMode(); mode != ProfileModeOn {
		t.Fatalf("mode = %q, want on", mode)
	}
	if !ProfileModeInjects() {
		t.Fatal("on mode must inject")
	}
}

func TestShadowRecorderKeepsLastEvent(t *testing.T) {
	RecordShadow(ShadowEvent{Kind: ShadowKindPromptProfile, OwnerID: "owner-a", Payload: "first"})
	RecordShadow(ShadowEvent{Kind: ShadowKindPromptProfile, OwnerID: "owner-a", Payload: "second"})
	event, ok := LastShadowEvent(ShadowKindPromptProfile)
	if !ok {
		t.Fatal("no shadow event recorded")
	}
	if event.Payload != "second" {
		t.Fatalf("shadow payload = %q", event.Payload)
	}
}

// --- 采集端（§2.5） ---

func TestChineseSignalReachesDimension(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	collector := NewCollector(m)

	collector.Analyze("以后回答简短点，先给结论")

	profile := m.GetProfile()
	if profile.CommunicationStyle.DisplayValue() == "" {
		t.Fatal("chinese communication signal did not reach the profile")
	}
}

func TestOneOffComplaintIsNotATaboo(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	collector := NewCollector(m)

	collector.Analyze("这次别用 PDF")
	profile := m.GetProfile()
	if got := profile.Taboos.DisplayValue(); got != "" {
		t.Fatalf("one-off complaint became a taboo: %q", got)
	}

	collector2 := NewCollector(m)
	collector2.Analyze("以后别再生成 PDF 了")
	profile = m.GetProfile()
	toboos := profile.Taboos.DisplayValue()
	if toboos == "" {
		t.Fatal("explicit taboo did not reach the profile")
	}
	if !strings.Contains(toboos, "PDF") {
		t.Fatalf("taboo lost its object: %q", toboos)
	}
}

// --- 跨端合并（§4.5 / D4） ---

func TestMergeDimensionKeepsUserConfirmedValue(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	if err := m.CorrectDimension("preferred_languages", "Go"); err != nil {
		t.Fatal(err)
	}
	incoming := Dimension{Value: "Python", Confidence: 0.9}
	if err := m.MergeDimension("preferred_languages", incoming); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if profile.PreferredLanguages.Value != "Go" {
		t.Fatalf("auto inference overwrote a user-confirmed value: %q", profile.PreferredLanguages.Value)
	}
}

func TestMergeDimensionUnionsMultiValues(t *testing.T) {
	dir := t.TempDir()
	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	ev := Evidence{Observation: "uses vim", Timestamp: time.Now(), Source: "pattern"}
	if err := m.UpdateDimension("tool_preferences", "Vim", ev); err != nil {
		t.Fatal(err)
	}
	incoming := Dimension{Values: []string{"Docker"}, Confidence: 0.6}
	if err := m.MergeDimension("tool_preferences", incoming); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if !dimensionContainsValue(profile.ToolPreferences, "Vim") || !dimensionContainsValue(profile.ToolPreferences, "Docker") {
		t.Fatalf("merge dropped a value: %#v", profile.ToolPreferences.Values)
	}
}

// 本机刚改的那条结论不能被云端旧的那条盖掉（§4.5：取置信度高的，相同则取
// UpdatedAt 新的）。
//
// 以前是无条件取对方那份 —— 对方先推、本机后改是很常见的顺序，于是本机刚改的
// 结论被旧的盖掉，连「什么时候改的」都被抹掉。
func TestMergeDimensionKeepsTheNewerConclusion(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	m, err := NewModel(filepath.Join(dir, "user_model.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()

	ev := Evidence{Observation: "本机刚改的", Timestamp: now, Source: "pattern"}
	if err := m.UpdateDimension("communication_style", "简短", ev); err != nil {
		t.Fatal(err)
	}
	// 云端那份更旧，置信度一样。
	incoming := Dimension{Value: "详细一点", Confidence: 0.5, UpdatedAt: now.Add(-24 * time.Hour)}
	if err := m.MergeDimension("communication_style", incoming); err != nil {
		t.Fatal(err)
	}
	profile := m.GetProfile()
	if profile.CommunicationStyle.Value != "简短" {
		t.Fatalf("the stale cloud value overwrote the newer local one: %q", profile.CommunicationStyle.Value)
	}
	// 两边矛盾：置信度要降一档（§4.5）。
	if profile.CommunicationStyle.Confidence >= 0.5 {
		t.Fatalf("confidence = %v, want it lowered after a conflict", profile.CommunicationStyle.Confidence)
	}

	// 反过来：云端那份更新 → 云端赢。
	other, err := NewModel(filepath.Join(dir, "user_model_other.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := other.UpdateDimension("communication_style", "简短", ev); err != nil {
		t.Fatal(err)
	}
	newer := Dimension{Value: "详细一点", Confidence: 0.5, UpdatedAt: now.Add(24 * time.Hour)}
	if err := other.MergeDimension("communication_style", newer); err != nil {
		t.Fatal(err)
	}
	if got := other.GetProfile().CommunicationStyle.Value; got != "详细一点" {
		t.Fatalf("the newer cloud value did not win: %q", got)
	}
}

// --- 模型调用总闸（D17） ---

// 总闸是**账号级**的：一天 9 次，这个账号在这台机器上的所有助手身份共享
// 同一份（D17）。
//
// 以前这个键里拼的是助手身份（owner）：同一台机器上 N 个助手身份就有 N 份
// 额度 ——「每账号每日不超过 9 次」在真实调用次数上不成立（§19.91）。Hub 那边
// `POST /api/profile/budget` 只收「几次」、不收助手身份，是同一个口径。
func TestModelCallBudgetIsPerAccountPerDay(t *testing.T) {
	budget := NewModelCallBudget()
	now := time.Now()

	for i := 0; i < ModelCallDailyLimit; i++ {
		if !budget.AllowAccount("account-a", now) {
			t.Fatalf("budget refused call %d", i+1)
		}
	}
	if budget.AllowAccount("account-a", now) {
		t.Fatal("budget allowed a call past the daily limit")
	}
	// 另一个账号有自己的额度：账号之间不共用（D17 说的是「每账号」）。
	if !budget.AllowAccount("account-b", now) {
		t.Fatal("one account's allowance leaked into another account")
	}
	if used := budget.UsedAccount("account-a", now); used != ModelCallDailyLimit {
		t.Fatalf("used = %d, want %d", used, ModelCallDailyLimit)
	}
}
