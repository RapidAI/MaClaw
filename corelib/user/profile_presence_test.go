package user

// 「画像存在」是**按 owner** 的事实，不是全局布尔（§19.93）。

import "testing"

// 画像存在性按 owner 记，而且两半都能复位。
func TestProfilePresenceIsPerOwnerAndResettable(t *testing.T) {
	state := SyncState{}
	state.SetProfileLocal("owner-a", true)
	state.SetProfileHub("owner-b", true)

	if !state.ProfileExistsFor("owner-a") {
		t.Fatal("owner-a 的本机那半没记上")
	}
	if !state.ProfileExistsFor("owner-b") {
		t.Fatal("owner-b 的 Hub 那半没记上")
	}
	if state.ProfileExistsFor("owner-c") {
		t.Fatal("没写过的 owner 被说成有画像")
	}

	// 本机那半复位：画像删掉了就要说没有。
	state.SetProfileLocal("owner-a", false)
	if state.ProfileExistsFor("owner-a") {
		t.Fatal("本机那半复位了，却还说画像存在")
	}

	// Hub 那半也复位：Hub 上那份删掉了就要说没有（以前那一个全局位只增不减）。
	state.SetProfileHub("owner-b", false)
	if state.ProfileExistsFor("owner-b") {
		t.Fatal("Hub 那半复位了，却还说画像存在")
	}

	// 空 owner 归一成桌面主助手（同一份基座文件，§12.1）。
	state.SetProfileHub("", true)
	if !state.ProfileExistsFor(DesktopOwnerID) {
		t.Fatal("空 owner 没归一到桌面主助手")
	}
}

// 副本与原状态互不影响：状态是按值拷出去的。
func TestProfilePresenceCopyOnWrite(t *testing.T) {
	state := SyncState{}
	state.SetProfileLocal("owner-a", true)

	snapshot := state
	state.SetProfileLocal("owner-a", false)

	if !snapshot.ProfileExistsFor("owner-a") {
		t.Fatal("改了原状态，先前拿到的副本也跟着变了")
	}
}
