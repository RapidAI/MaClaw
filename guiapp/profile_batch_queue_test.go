package guiapp

// 批量抽取队列的落盘与读回。

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// newProfileBatchQueueApp 建一个指向指定 home 的 App。
//
// 同一个 home 上再开一个 App 就是「重启」：数据目录一样，内存全空。
func newProfileBatchQueueApp(t *testing.T, home string) *App {
	t.Helper()
	return &App{testHomeDir: home}
}

// 队列不能只活在内存里。
//
// 进程退出时队列只剩磁盘上那份，重启后要能读回来 —— 否则「用户说过但还
// 没抽出结论」的话就此消失，除非他再说一遍（批量抽取是画像的主力采集
// 路径，§2.5）。
func TestProfileBatchQueueSurvivesAProcessRestart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	app := newProfileBatchQueueApp(t, home)
	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")
	saveProfileBatchQueue(app, user.DesktopOwnerID, collector)
	app.saveAndCloseUserModel("test")

	// 重启：新的 App，同一份数据目录。
	restarted := newProfileBatchQueueApp(t, home)
	defer restarted.saveAndCloseUserModel("test")

	restored := restarted.evidenceCollectorForOwner(user.DesktopOwnerID)
	if restored == nil {
		t.Fatal("collector missing after the restart")
	}
	queue := restored.BatchQueueSnapshot()
	if len(queue) != 1 {
		t.Fatalf("重启后队列里 %d 条（want 1）—— 用户说过的话被弄丢了", len(queue))
	}
	if !strings.Contains(queue[0].Message, "microservices") {
		t.Fatalf("恢复回来的是 %q，不是用户说过的那句", queue[0].Message)
	}
}

// 抽完了队列就空了，磁盘上那份也要跟着清掉。
//
// 留一个空文件，下次启动会以为「还有队列」，其实一条都没有。
func TestProfileBatchQueueIsClearedAfterTheQueueIsFlushed(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")
	saveProfileBatchQueue(app, user.DesktopOwnerID, collector)

	path := profileBatchQueuePath(app, user.DesktopOwnerID)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("队列没有落盘: %v", err)
	}

	h := &IMMessageHandler{app: app}
	// 抽成功但没抽到东西（applied == 0，不触发推 Hub）。
	if _, err := h.flushEvidenceBatch(user.DesktopOwnerID, func(text string) (string, error) {
		return "", nil
	}); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("抽完之后队列文件还在（err=%v）—— 队列已经空了", err)
	}
}

// 抽取失败时，那批话要留在磁盘上。
//
// 模型没配、额度用尽、网络不通、模型超时 —— 任何一种失败都不该让用户
// 说过的话消失（§18.3：只降级质量，不降级可用性）。
func TestProfileBatchQueueKeepsTheObservationsWhenExtractionFails(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")

	h := &IMMessageHandler{app: app}
	if _, err := h.flushEvidenceBatch(user.DesktopOwnerID, func(text string) (string, error) {
		return "", errors.New("LLM timeout")
	}); err == nil {
		t.Fatal("抽取失败却没有报错")
	}

	path := profileBatchQueuePath(app, user.DesktopOwnerID)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("抽取失败后队列文件没了: %v", err)
	}
	if !strings.Contains(string(raw), "microservices") {
		t.Fatalf("队列文件里没有用户说过的那句: %s", raw)
	}
}

// 队列一人一份：A 排队的话不会进 B 的档案（§12.1）。
func TestProfileBatchQueueIsIsolatedPerOwner(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	ownerA := "desktop-user:D:/projects/a"
	ownerB := "desktop-user:D:/projects/b"

	collectorA := app.evidenceCollectorForOwner(ownerA)
	if collectorA == nil {
		t.Fatal("collector A missing")
	}
	collectorA.Analyze("I prefer to work with microservices architecture")
	saveProfileBatchQueue(app, ownerA, collectorA)

	collectorB := app.evidenceCollectorForOwner(ownerB)
	if collectorB == nil {
		t.Fatal("collector B missing")
	}
	if got := len(collectorB.BatchQueueSnapshot()); got != 0 {
		t.Fatalf("B 的队列里 %d 条（want 0）—— A 的话串进 B 档案了", got)
	}

	pathA := profileBatchQueuePath(app, ownerA)
	pathB := profileBatchQueuePath(app, ownerB)
	if pathA == pathB {
		t.Fatalf("两个 owner 共用一份队列文件: %s", pathA)
	}
}

// 换数据目录：旧目录里的队列留在旧目录，不被带进新账号。
//
// 队列跟着画像数据走 —— 换目录等于换了一份画像，那份画像排队等抽的话也
// 跟着换（§12.1）。
func TestProfileBatchQueueDoesNotFollowTheDataDirChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)

	app := newProfileBatchQueueApp(t, home)
	collector := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if collector == nil {
		t.Fatal("collector missing")
	}
	collector.Analyze("I prefer to work with microservices architecture")
	saveProfileBatchQueue(app, user.DesktopOwnerID, collector)

	oldPath := profileBatchQueuePath(app, user.DesktopOwnerID)

	// 换数据目录。
	app.effectiveBaseDir.Store(filepath.Join(t.TempDir(), ".maclaw"))
	app.resetPathBoundStateForDataDirChange()

	// 旧目录里的队列还在（没丢）。
	if _, err := os.Stat(oldPath); err != nil {
		t.Fatalf("换目录后旧目录里的队列没了: %v", err)
	}

	// 新目录的 collector 是空的：上一个目录的话不会被带进新账号。
	fresh := app.evidenceCollectorForOwner(user.DesktopOwnerID)
	if fresh == nil {
		t.Fatal("collector missing after the data dir change")
	}
	if got := len(fresh.BatchQueueSnapshot()); got != 0 {
		t.Fatalf("新目录带进了旧队列的 %d 条 —— 换账号带走了上一个账号的话", got)
	}
}

// 采集这条路也要落盘。
//
// 队列是采集端攒起来的：对话里那句「我喜欢简洁」进来就排队了。不落盘的
// 话，它只在内存里 —— 进程一退出就没了。
func TestProfileBatchQueueIsSavedByTheEvidenceHook(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	h := &IMMessageHandler{app: app}
	h.runEvidenceCollection(user.DesktopOwnerID, "I prefer to work with microservices architecture")

	path := profileBatchQueuePath(app, user.DesktopOwnerID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, err := os.Stat(path)
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("采集之后队列没有落盘: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
