package guiapp

// 任务级画像的退休：汇总 + 回收（§19.120）。
//
// 这两条是配对的：只汇总不回收，任务级画像一份份躺在数据目录里；只回收
// 不汇总，任务里学到的经验随文件一起没了（§19.113）。

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// taskStoreDBPath 是某个身份的存储落盘位置（json 路径 → db 路径，
// 与 corelib/user 同一把尺子）。
func taskStoreDBPath(app *App, ownerID string) string {
	return strings.TrimSuffix(user.OwnerStorePath(app.userModelPath(), ownerID), ".json") + ".db"
}

// 任务退休后：结论进主档案，那份存储回收掉。
func TestRetireTaskUserModelMergesIntoTheDesktopProfileAndRecyclesTheStore(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-gone")
	taskModel := app.userModelForOwner(taskOwner)
	if taskModel == nil {
		t.Fatal("任务级画像没建出来")
	}
	if err := taskModel.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskModel.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, taskOwner)
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("任务级画像库没建出来: %v", err)
	}

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatal(err)
	}

	// 汇总：桌面主档案拿到那条交付偏好。
	desktop := app.userModelForOwner(user.DesktopOwnerID)
	if desktop == nil {
		t.Fatal("桌面主档案没建出来")
	}
	desktopProfile := desktop.GetProfile()
	if got := desktopProfile.DeliveryPreferences.DisplayValue(); got != "PDF" {
		t.Fatalf("任务里的结论没汇总进主档案: %q", got)
	}
	// 回收：那份存储没了。
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("任务级画像库还在: %s", dbPath)
	}
}

// 还没被抽取的话不能随文件一起没了 —— 搬进主档案的队列。
func TestRetireTaskUserModelMovesTheQueuedObservations(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-queued")
	taskModel := app.userModelForOwner(taskOwner)
	if taskModel == nil {
		t.Fatal("任务级画像没建出来")
	}
	queuePath := user.OwnerStorePath(app.userModelPath(), taskOwner) + profileBatchQueueSuffix
	doc := profileBatchQueueDoc{
		OwnerID: taskOwner,
		Observations: []user.BatchObservation{{
			Message:   "北京天气，生成pdf",
			Timestamp: time.Now(),
		}},
		SavedAt: time.Now(),
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queuePath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatal(err)
	}

	// 队列搬进主档案了。
	desktopQueue := app.userModelPath() + profileBatchQueueSuffix
	observations := readProfileBatchQueue(desktopQueue)
	if len(observations) != 1 || observations[0].Message != "北京天气，生成pdf" {
		t.Fatalf("排队的话没搬进主档案的队列: %+v", observations)
	}
	// 源队列没了（不搬第二遍）。
	if _, err := os.Stat(queuePath); !os.IsNotExist(err) {
		t.Fatalf("任务级队列还在: %s", queuePath)
	}
}

// **还没落盘的那条也得进主档案**：任务里刚采到、还没 Save 的结论正好卡在
// 「读磁盘那份」与「保存内存那份」之间 —— 顺序反了它就跟着存储一起被回收掉。
func TestRetireTaskUserModelCarriesTheUnsavedConclusions(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-unsaved")
	taskModel := app.userModelForOwner(taskOwner)
	if taskModel == nil {
		t.Fatal("任务级画像没建出来")
	}
	// **故意不 Save**：这一条只在内存里。
	if err := taskModel.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatal(err)
	}

	desktop := app.userModelForOwner(user.DesktopOwnerID)
	if desktop == nil {
		t.Fatal("桌面主档案没建出来")
	}
	desktopProfile := desktop.GetProfile()
	if got := desktopProfile.DeliveryPreferences.DisplayValue(); got != "PDF" {
		t.Fatalf("还没落盘的那条没被汇总进主档案: %q", got)
	}
}

// off 档不退休：off 是「画像一个字都不写」的回滚开关。
func TestRetireTaskUserModelDoesNothingWhenTheProfileIsOff(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")
	t.Setenv(user.ProfileModeEnvVar, "off")

	taskOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-off")
	taskModel := app.userModelForOwner(taskOwner)
	if taskModel == nil {
		t.Fatal("任务级画像没建出来")
	}
	if err := taskModel.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := taskModel.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, taskOwner)

	if err := app.retireTaskUserModel(taskOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("off 档不该回收画像库: %v", err)
	}
}

// 启动时的扫描：任务目录已经没了的那些，回收掉。
func TestSweepRetiredTaskUserModelsRecyclesTheOrphanStore(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	orphanOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-orphan")
	orphan := app.userModelForOwner(orphanOwner)
	if orphan == nil {
		t.Fatal("任务级画像没建出来")
	}
	if err := orphan.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := orphan.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, orphanOwner)
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("任务级画像库没建出来: %v", err)
	}

	app.sweepRetiredTaskUserModels()

	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("孤儿画像库没被回收: %s", dbPath)
	}
	desktop := app.userModelForOwner(user.DesktopOwnerID)
	if desktop == nil {
		t.Fatal("桌面主档案没建出来")
	}
	desktopProfile := desktop.GetProfile()
	if got := desktopProfile.DeliveryPreferences.DisplayValue(); got != "PDF" {
		t.Fatalf("孤儿画像的结论没汇总进主档案: %q", got)
	}
}

// 任务还在的那些，画像留着 —— 同一个工作目录的任务是同一个身份。
func TestSweepRetiredTaskUserModelsKeepsALiveTaskStore(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	liveDir := t.TempDir()
	liveOwner := "desktop-user:" + liveDir
	live := app.userModelForOwner(liveOwner)
	if live == nil {
		t.Fatal("任务级画像没建出来")
	}
	if err := live.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := live.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, liveOwner)

	app.sweepRetiredTaskUserModels()

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("活着的任务画像被回收了: %v", err)
	}
}

// 专家身份不是任务目录 —— 它的画像跟着身份活着，不该被扫掉。
func TestSweepRetiredTaskUserModelsKeepsTheExpertStores(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	expertOwner := "desktop-user:expert:some-expert"
	expert := app.userModelForOwner(expertOwner)
	if expert == nil {
		t.Fatal("专家身份画像没建出来")
	}
	if err := expert.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, expertOwner)

	app.sweepRetiredTaskUserModels()

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("专家身份画像被扫掉了: %v", err)
	}
}

// clearOwnerRegistration 把存储里的「主人登记」抹掉 —— 模拟本轮之前建的
// 老存储（没有登记，认不出主人）。
func clearOwnerRegistration(t *testing.T, dbPath string) {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM user_profile_meta WHERE key='owner_id'`); err != nil {
		t.Fatal(err)
	}
}

// 老存储里**空的那份**可以当垃圾清掉：0 维度 0 证据，汇总不了任何东西，
// 删了也不丢东西（活着的任务下次打开会自己重建一份）。
func TestSweepRetiredTaskUserModelsRemovesTheLegacyEmptyShell(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	legacyOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-legacy")
	model := app.userModelForOwner(legacyOwner)
	if model == nil {
		t.Fatal("画像没建出来")
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, legacyOwner)
	clearOwnerRegistration(t, dbPath)
	// 那个身份已经不在内存里了（模拟它没被打开着）。
	app.closeUserModel(legacyOwner)

	app.sweepRetiredTaskUserModels()

	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("空的没登记存储没被清掉: %s", dbPath)
	}
}

// **认不出主人就不动**：老存储里**有**结论的那份不能删 —— 认不出主人就
// 汇总不了，删掉等于把那些结论扔了（宁可留着）。
func TestSweepRetiredTaskUserModelsKeepsTheLegacyStoreWithValues(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	legacyOwner := "desktop-user:" + filepath.Join(t.TempDir(), "task-legacy-values")
	model := app.userModelForOwner(legacyOwner)
	if model == nil {
		t.Fatal("画像没建出来")
	}
	if err := model.UpdateDimension(user.DimensionDeliveryPreferences, "PDF", user.Evidence{
		Observation: "中文关键词命中: PDF",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}
	if err := model.Save(); err != nil {
		t.Fatal(err)
	}
	dbPath := taskStoreDBPath(app, legacyOwner)
	clearOwnerRegistration(t, dbPath)
	app.closeUserModel(legacyOwner)

	app.sweepRetiredTaskUserModels()

	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("有结论的老存储被删了: %v", err)
	}
}
