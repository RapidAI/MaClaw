package doctor

// 切 on 的核对面（shadow 对照记录）在**另一个进程**里读得到。
//
// `maclaw-cli doctor` 是另一个进程：运行期状态（推拉时刻、shadow 计数）是
// GUI 进程写的，那边一份也没有。记录本身**落在磁盘上**，另一个进程读得到
// —— 以前 doctor 只看运行期状态，于是那一位永远是「本次进程 0 条」，
// §19.43 步骤 2 让人在命令行看的就是这个：一片空白，读起来像
// 「shadow 一次都没跑过」。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/user"
)

// writeProfileShadowLog 写一份对照记录文件。
func writeProfileShadowLog(t *testing.T, path string, records []user.ShadowRecord) {
	t.Helper()
	var buf []byte
	for _, record := range records {
		line, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
}

// 另一个进程里：累计条数要从落盘那份现算出来。
func TestProfileCheckCountsTheShadowRecordsOnDisk(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	path := filepath.Join(base, "data", user.ShadowLogFileName)
	writeProfileShadowLog(t, path, []user.ShadowRecord{
		{Kind: user.ShadowKindPromptProfile, At: "2026-12-11T01:00:00Z", Payload: "注入"},
		{Kind: user.ShadowKindPromptProfile, At: "2026-12-11T02:00:00Z", Payload: "注入"},
		{Kind: user.ShadowKindSuggestion, At: "2026-12-11T03:00:00Z", Payload: "建议"},
	})

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "shadow 对照记录 累计 3 条") {
		t.Fatalf("the doctor output does not count the shadow records on disk: %q", check.Message)
	}
	if !strings.Contains(check.Message, path) {
		t.Fatalf("the doctor output does not say where the records live: %q", check.Message)
	}
	if !strings.Contains(check.Message, "prompt_profile×2") {
		t.Fatalf("the doctor output does not break the records down by kind: %q", check.Message)
	}
	if total, ok := check.Detail["shadow_records_total"].(int); !ok || total != 3 {
		t.Fatalf("shadow_records_total = %v, want 3", check.Detail["shadow_records_total"])
	}
	byKind, ok := check.Detail["shadow_records_by_kind"].(map[string]int)
	if !ok {
		t.Fatalf("shadow_records_by_kind = %v", check.Detail["shadow_records_by_kind"])
	}
	if byKind[user.ShadowKindSuggestion] != 1 {
		t.Fatalf("by kind = %v, want one suggestion", byKind)
	}
}

// 记录文件不在要说清楚是哪一种「不在」：GUI 没写过，还是数据目录被改过。
// 说成「0 条」就分不出这两种，排查的路子完全不同。
func TestProfileCheckSaysWhereTheShadowLogShouldBe(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	check := ProfileCheckAt(base)
	want := filepath.Join(base, "data", user.ShadowLogFileName)
	if !strings.Contains(check.Message, "shadow 对照记录 累计 0 条") {
		t.Fatalf("the doctor output does not report the missing records: %q", check.Message)
	}
	if !strings.Contains(check.Message, want) {
		t.Fatalf("the doctor output does not say where the records should be: %q", check.Message)
	}
}

// GUI 那一档：运行期状态看得见，「本次进程」与「累计」两个数都要有 ——
// 前者是这个进程写的，后者是落盘那份的全部。
func TestProfileCheckShowsBothTheProcessAndTheOnDiskCounts(t *testing.T) {
	user.ResetSyncState()
	t.Cleanup(func() { user.ResetSyncState() })

	base := t.TempDir()
	path := filepath.Join(base, "data", user.ShadowLogFileName)
	writeProfileShadowLog(t, path, []user.ShadowRecord{
		{Kind: user.ShadowKindPromptProfile, At: "2026-12-11T01:00:00Z", Payload: "注入"},
	})
	user.UpdateSyncState(func(state *user.SyncState) {
		state.RuntimeObserved = true
		state.ShadowEvents = 1
		state.ShadowLastKind = user.ShadowKindPromptProfile
	})

	check := ProfileCheckAt(base)
	if !strings.Contains(check.Message, "shadow 对照记录 本次进程 1 条") {
		t.Fatalf("the doctor output lost the per-process count: %q", check.Message)
	}
	if !strings.Contains(check.Message, "shadow 对照记录 累计 1 条") {
		t.Fatalf("the doctor output lost the on-disk count: %q", check.Message)
	}
}
