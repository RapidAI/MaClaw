package guiapp

// 边界：人层上云不许带本机路径（§2.3 / §4.6 / §6 边界）。
//
// 人层答的是「这个人怎么干活」，机层答的是「这台机器上有什么活」。
// 目录、项目名、文件名属于机层 —— 跟着画像上云既不能跨端复用，又把目录
// 结构交给了服务端。这条红线以前只有测试（钉的是一份手写的画像），没有
// 运行时守门：采集端抽出来的目标里、用户原话（证据）里、还有 scope 键
// 里都能带路径上去。

import (
	"strings"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 上云的那份文档里不许有本机路径：取值、证据、scope 三处都不许。
func TestProfileDocumentCarriesNoLocalPathValue(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	model := app.userModelForOwner(user.DesktopOwnerID)
	if model == nil {
		t.Fatal("profile model missing")
	}
	// 采集端抽出来的一条目标：带本机路径。
	if err := model.UpdateDimension(user.DimensionCurrentGoals, "把 D:/work/prj 的登录做完", user.Evidence{
		Observation: "用户明确纠正: 把 D:/work/prj 的登录做完",
		Timestamp:   time.Now(),
		Source:      "correction",
	}); err != nil {
		t.Fatal(err)
	}
	// 另一条干净的目标：照旧上云。
	if err := model.UpdateDimension(user.DimensionCommunicationStyle, "简短", user.Evidence{
		Observation: "中文关键词命中: 简短",
		Timestamp:   time.Now(),
		Source:      "pattern",
	}); err != nil {
		t.Fatal(err)
	}

	document, err := profileSyncDocument(model, profileCloudScope("desktop-user:D:/work/prj"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(document), "D:/work/prj") {
		t.Fatalf("上云的文档里带着本机路径: %s", document)
	}
	if !strings.Contains(string(document), "简短") {
		t.Fatalf("干净的那条画像被一起剔掉了: %s", document)
	}
}

// scope 键不许带本机路径：它是上云的键，也是 Hub 的目录名。
func TestProfileCloudScopeHidesProjectPath(t *testing.T) {
	if got := profileCloudScope("desktop-user:D:/work/prj"); strings.Contains(got, "D:/work/prj") {
		t.Fatalf("scope 里带着本机路径: %q", got)
	}
	if got := profileCloudScope("desktop-user:D:/work/prj"); !strings.HasPrefix(got, "scope-") {
		t.Fatalf("带路径的 owner 标识没有换成摘要: %q", got)
	}
	// 同一台机器上的同一个助手身份还是同一个 scope（各存各的）。
	if a, b := profileCloudScope("desktop-user:D:/work/prj"), profileCloudScope("desktop-user:D:/work/prj"); a != b {
		t.Fatalf("同一个 owner 标识算出了两个 scope: %q / %q", a, b)
	}
	// 不带路径的身份原样留着（主档案 desktop-user 照旧是它自己那份）。
	if got := profileCloudScope(user.DesktopOwnerID); got != user.DesktopOwnerID {
		t.Fatalf("scope = %q, want %q", got, user.DesktopOwnerID)
	}
	if got := profileCloudScope("desktop-user:acp:one"); got != "desktop-user:acp:one" {
		t.Fatalf("scope = %q, want %q", got, "desktop-user:acp:one")
	}
}

// owner_id 那条路也不许带本机路径。
//
// 项目页签的助手身份就是「desktop-user:<项目路径>」（§19.5：scope 取助手
// 身份本身）。以前这条红线只点了取值、证据、scope 三处路，owner_id 是第
// 四条 —— 它照样把项目目录结构原样交给了服务端。
func TestProfileDocumentCarriesNoLocalPathOwnerID(t *testing.T) {
	app := newProfileTestApp(t)
	defer app.saveAndCloseUserModel("test")

	ownerID := "desktop-user:D:/work/prj"
	model, err := user.NewModelForOwner(app.userModelPath(), ownerID)
	if err != nil {
		t.Fatalf("owner model: %v", err)
	}
	defer model.Close()

	document, err := profileSyncDocument(model, profileCloudScope(ownerID))
	if err != nil {
		t.Fatalf("document: %v", err)
	}
	if strings.Contains(string(document), "D:/work/prj") {
		t.Fatalf("上云的文档里带着本机路径（owner_id 那条路）: %s", document)
	}
	// 摘要要能对上：owner_id 与 scope 走同一套口径。
	if !strings.Contains(string(document), profileCloudScope(ownerID)) {
		t.Fatalf("上云的文档里没有那个不带路径的身份摘要: %s", document)
	}
}
