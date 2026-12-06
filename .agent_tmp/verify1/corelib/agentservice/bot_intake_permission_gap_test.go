package agentservice

import (
	"strings"
	"testing"
)

// An open point that asks whether to go ahead is not a missing fact. One that
// names the fact only this person knows is.
func TestSpecGapIsPermissionTable(t *testing.T) {
	permissions := []string{
		"要不要直接重训", "是否直接跑", "可不可以开始", "能不能跑一遍", "该不该动",
		"需不需要先看日志", "可以吗", "行吗", "要现在开始吗", "要不要先看看里面有什么",
		"是不是直接重训", "用不用先看日志", "行不行", "好不好直接跑",
	}
	for _, g := range permissions {
		if !specGapIsPermission(g) {
			t.Errorf("a permission point was read as a missing fact: %q", g)
		}
	}
	facts := []string{
		"发给谁", "收件人", "文件格式", "用哪种语言", "什么格式", "多少字",
		"发到哪个平台", "标题怎么写", "账号密码", "是不是发给老王",
	}
	for _, g := range facts {
		if specGapIsPermission(g) {
			t.Errorf("a missing fact was read as a permission point: %q", g)
		}
	}
}

// Only the permission point comes off the card. The fact point in the same
// 还缺 stays, so the bot asks for that one instead.
func TestSpecStripPermissionGapsKeepsTheFactPoint(t *testing.T) {
	card := strings.Join([]string{
		"目标：写一份周报",
		"完成标准：文件送到指定的人",
		"还缺：发给谁；要不要直接重训",
	}, "\n")
	out := specStripPermissionGaps(card)
	if !strings.Contains(out, "还缺：发给谁") {
		t.Fatalf("the fact point was stripped: %q", out)
	}
	if strings.Contains(out, "直接重训") {
		t.Fatalf("the permission point stayed: %q", out)
	}
	only := specStripPermissionGaps(strings.Join([]string{
		"目标：重训小模型",
		"完成标准：产出模型文件",
		"还缺：要不要直接重训",
	}, "\n"))
	if strings.Contains(only, "还缺") {
		t.Fatalf("the permission point stayed alone: %q", only)
	}
}
