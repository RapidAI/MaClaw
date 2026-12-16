package guiapp

// review/fix：这一轮复查改出来的几处回归钉子。

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/user"
)

// off 模式：画像**完全不参与** —— 一条对照记录都不写（§18.6）。
//
// 写了就等于「画像还在跑」，跟开关的意思相反；而且 doctor 的计数会涨，
// 运维会以为 shadow 跑过。
func TestProfileShadowRecordSkippedWhenProfileOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	app.startProfileShadowLog()
	t.Cleanup(func() { user.SetShadowSink(nil) })
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	t.Setenv(user.ProfileModeEnvVar, "off")
	pool, order, calls := app.bubaoProfileCandidatePool(context.Background(), corelib.MaclawLLMConfig{}, BubaoUserProfile{})
	if len(pool) != 0 || len(order) != 0 || calls != 0 {
		t.Fatalf("off mode did work: pool=%d order=%d calls=%d", len(pool), len(order), calls)
	}
	if state := user.CurrentSyncState(); state.ShadowEvents != 0 {
		t.Fatalf("off mode wrote %d shadow records", state.ShadowEvents)
	}
}

// 记录写不进去要说出来：计数停在 0，运维会以为 shadow 一次都没跑过 ——
// 而切 on 的判据正是这个计数（§17.1）。
func TestProfileShadowLogReportsWriteFailures(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	appendProfileShadowLog(filepath.Join(blocker, "profile_shadow.jsonl"), user.ShadowEvent{
		Kind:    user.ShadowKindPromptProfile,
		Payload: "写不进去",
	})

	state := user.CurrentSyncState()
	if state.ShadowEvents != 0 {
		t.Fatalf("a failed write counted as a record: %d", state.ShadowEvents)
	}
	if state.ShadowLastError == "" {
		t.Fatal("a failed write left no error behind")
	}
}

// 雷区折成关键词：对象带动作词时，卡片标题照样挡得住。
//
// 用户说的是「以后别再给我搞竞品分析」，卡片写的是「做一份可汇报的竞品
// 分析」—— 两边对不上，「雷区是硬过滤」就落空了。
func TestProfileTabooKeywordStripsTheAction(t *testing.T) {
	cases := map[string]string{
		"给我搞竞品分析": "竞品分析",
		"生成 PDF":  "PDF",
		"写周报":     "周报",
		"竞品分析":    "竞品分析",
	}
	for in, want := range cases {
		if got := bubaoProfileTabooKeyword(in); got != want {
			t.Fatalf("%q → %q, want %q", in, got, want)
		}
	}
	// 剥过头就留原样：一个字的雷区什么也挡不住，还容易误伤。
	if got := bubaoProfileTabooKeyword("别"); got != "别" {
		t.Fatalf("keyword = %q, want the phrase unchanged", got)
	}
}

// 用户亲口纠正的一句话要留住：落盘，不只活在内存里（§10.3）。
//
// 采集是异步的，纠正写完就重启 —— 那一句话就没了，「立刻生效」成了空话。
func TestProfileCorrectionIsPersisted(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	defer stopProfileTestMemoryStore(app)
	h := &IMMessageHandler{app: app}

	t.Setenv(user.ProfileModeEnvVar, "on")
	h.runEvidenceCollection(user.DesktopOwnerID, "以后用 Go")

	// 采集是异步的：先等它把纠正写进画像（内存里那份）。
	deadline := time.Now().Add(15 * time.Second)
	for profileDimensionValue(app, user.DimensionPreferredLanguages) != "Go" {
		if time.Now().After(deadline) {
			t.Fatal("the explicit correction never reached the profile")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 再看**存储里**那份：改了但没落盘，这里读不出来。
	deadline = time.Now().Add(15 * time.Second)
	for {
		if value := persistedProfileValue(app, user.DimensionPreferredLanguages); value == "Go" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the explicit correction was not persisted")
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// profileDimensionValue 读内存里那份画像的维度值。
func profileDimensionValue(app *App, dimension string) string {
	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		return ""
	}
	dim, ok := user.ProfileDimension(model.GetProfile(), dimension)
	if !ok {
		return ""
	}
	return dim.Value
}

// persistedProfileValue 重新打开一份画像读维度值。
//
// 读的是**存储里**的那份，不是内存里那份：改了但没落盘，这里读不出来。
func persistedProfileValue(app *App, dimension string) string {
	fresh, err := user.NewModelForOwner(app.userModelPath(), user.DesktopOwnerID)
	if err != nil {
		return ""
	}
	defer fresh.Close()
	dim, ok := user.ProfileDimension(fresh.GetProfile(), dimension)
	if !ok {
		return ""
	}
	return dim.Value
}

// 召回池按分排：拿不到排序时，「赢的那一类」仍然是赢的那一类。
//
// 不排的话，池子的顺序是五类的固定优先级 —— 赢的那一类排在后面，第一条
// 却是别的类，「只留赢的那一类」就悄悄换了含义。
func TestProfileRecallPoolStartsWithTheWinningClass(t *testing.T) {
	profile := BubaoUserProfile{
		Projects: []BubaoProfileProject{
			{Name: "报表工具", Path: "d:/work/report", HasOutput: true},
			{Name: "网页改版", Path: "d:/work/site"},
		},
	}
	winner := bubaoProfileClassOf(profile)
	pool := bubaoProfileRecallCandidates(profile, bubaoProfileHumanFacts{}, "")
	if len(pool) == 0 {
		t.Fatal("no candidates")
	}
	if pool[0].Class != winner {
		t.Fatalf("first candidate = %q, want the winning class %q", pool[0].Class, winner)
	}
}
