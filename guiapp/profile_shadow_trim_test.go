package guiapp

// shadow 对照台账的**裁剪**不许把台账弄没（§17.1 的切 on 判据就靠它）。
//
// 裁剪原来直接 os.WriteFile —— 那是「先截断再写」：写失败（磁盘满、权限、
// 文件被占用）的话整份台账当场没了，而且一声不响。doctor 那个「本次进程
// N 条」还在涨，运维以为 shadow 跑得好好的，其实要逐条核对的依据没了。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// 裁剪写不进去时：台账原封不动，而且失败要说得出来。
func TestProfileShadowLogTrimFailureKeepsTheLog(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	dir := t.TempDir()
	path := filepath.Join(dir, "profile_shadow.jsonl")
	original := strings.Repeat("一行记录\n", 200)
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	// 让裁剪写不进去：临时路径先占一个目录，写临时文件必失败。
	if err := os.MkdirAll(path+".tmp", 0o755); err != nil {
		t.Fatal(err)
	}

	limit := profileShadowLogMaxBytes
	profileShadowLogMaxBytes = 32
	t.Cleanup(func() { profileShadowLogMaxBytes = limit })

	trimProfileShadowLog(path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the log disappeared: %v", err)
	}
	if string(data) != original {
		t.Fatalf("the log was damaged: %d bytes, want %d", len(data), len(original))
	}
	// 失败要进诊断状态（doctor 的 shadow_last_error）。
	if user.CurrentSyncState().ShadowLastError == "" {
		t.Fatal("the trim failure was not reported")
	}
}

// 裁剪成功时：留后一半，而且不能留下半截行。
func TestProfileShadowLogTrimKeepsWholeRecords(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	dir := t.TempDir()
	path := filepath.Join(dir, "profile_shadow.jsonl")
	lines := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		lines = append(lines, fmt.Sprintf(`{"kind":"suggestion","at":"2026-12-11T00:00:%02dZ","payload":"第%d条"}`, i, i))
	}
	original := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}

	limit := profileShadowLogMaxBytes
	profileShadowLogMaxBytes = len(original) / 2
	t.Cleanup(func() { profileShadowLogMaxBytes = limit })

	trimProfileShadowLog(path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if text == original {
		t.Fatal("the log was not trimmed")
	}
	if !strings.Contains(text, "第19条") {
		t.Fatalf("the newest records were dropped: %s", text)
	}
	// 剩下的每一行都得是完整的一条（不能是半截行）。
	for _, line := range strings.Split(strings.TrimRight(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		var record ProfileShadowRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("the trim left a half line: %q", line)
		}
	}
}
