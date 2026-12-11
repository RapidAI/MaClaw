package user

// shadow 对照记录的**读法**：一处实现，guiapp 与 doctor 共用。
//
// 这一层以前只在 guiapp（落盘与读回都在那儿），doctor 够不着 —— 而另一个
// 进程（`maclaw-cli doctor`）的运行期状态是空的，看不到任何一条。切 on 的
// 判据恰恰是这份记录（§17.1）。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeShadowLogFile 写一份对照记录文件（用同一个结构 —— 写与读共用格式）。
func writeShadowLogFile(t *testing.T, path string, records []ShadowRecord) {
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

// 落盘那份的实况：总条数、各类条数、最早与最近。
func TestShadowLogFactsCountsEveryRecordOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), ShadowLogFileName)
	writeShadowLogFile(t, path, []ShadowRecord{
		{Kind: ShadowKindPromptProfile, At: "2026-12-11T01:00:00Z", Payload: "注入"},
		{Kind: ShadowKindPromptProfile, At: "2026-12-11T02:00:00Z", Payload: "注入"},
		{Kind: ShadowKindSuggestion, At: "2026-12-11T03:00:00Z", Payload: "建议"},
	})

	facts := ShadowLogFactsOf(path)
	if !facts.Exists {
		t.Fatal("the log file was not seen")
	}
	if facts.Total != 3 {
		t.Fatalf("total = %d, want 3", facts.Total)
	}
	if got := facts.ByKind[ShadowKindPromptProfile]; got != 2 {
		t.Fatalf("prompt_profile = %d, want 2", got)
	}
	if got := facts.ByKind[ShadowKindSuggestion]; got != 1 {
		t.Fatalf("suggestion = %d, want 1", got)
	}
	if facts.FirstAt != "2026-12-11T01:00:00Z" {
		t.Fatalf("first_at = %q", facts.FirstAt)
	}
	if facts.LastAt != "2026-12-11T03:00:00Z" {
		t.Fatalf("last_at = %q", facts.LastAt)
	}
	if summary := facts.KindSummary(); !strings.Contains(summary, "prompt_profile×2") {
		t.Fatalf("kind summary = %q", summary)
	}
}

// 文件不在就说不在：绝不凭空造一份记录出来（那是「shadow 跑过」的假证据）。
func TestShadowLogFactsWithoutFileReportsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), ShadowLogFileName)
	facts := ShadowLogFactsOf(path)
	if facts.Exists {
		t.Fatal("a missing file was reported as present")
	}
	if facts.Total != 0 {
		t.Fatalf("total = %d, want 0", facts.Total)
	}
	if facts.KindSummary() != "" {
		t.Fatalf("kind summary = %q, want empty", facts.KindSummary())
	}
}

// 读回时同一条内容收成一条（带次数与时间范围）：注入类记录每轮一条，
// 不收的话一屏全是同一句话，真正要看的会被挤出去（§17.1）。
func TestReadShadowLogCollapsesRepeatedRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), ShadowLogFileName)
	writeShadowLogFile(t, path, []ShadowRecord{
		{Kind: ShadowKindPromptProfile, At: "2026-12-11T01:00:00Z", Payload: "同一段画像"},
		{Kind: ShadowKindPromptProfile, At: "2026-12-11T02:00:00Z", Payload: "同一段画像"},
		{Kind: ShadowKindPromptProfile, At: "2026-12-11T03:00:00Z", Payload: "同一段画像"},
		{Kind: ShadowKindSuggestion, At: "2026-12-11T04:00:00Z", Payload: "本该改哪一条"},
	})

	records, err := ReadShadowLog(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	var repeated ShadowRecord
	for _, record := range records {
		if record.Kind == ShadowKindPromptProfile {
			repeated = record
		}
	}
	if repeated.Count != 3 {
		t.Fatalf("count = %d, want 3", repeated.Count)
	}
	if repeated.FirstAt != "2026-12-11T01:00:00Z" {
		t.Fatalf("first_at = %q, want the earliest one", repeated.FirstAt)
	}
	if repeated.At != "2026-12-11T03:00:00Z" {
		t.Fatalf("at = %q, want the latest one", repeated.At)
	}
}

// 内容不同的不许收成一条：那是两件事。
func TestReadShadowLogKeepsDifferentPayloadsApart(t *testing.T) {
	path := filepath.Join(t.TempDir(), ShadowLogFileName)
	writeShadowLogFile(t, path, []ShadowRecord{
		{Kind: ShadowKindSuggestion, At: "2026-12-11T01:00:00Z", Payload: "第一条"},
		{Kind: ShadowKindSuggestion, At: "2026-12-11T02:00:00Z", Payload: "第二条"},
		{Kind: ShadowKindTaskSuggestions, At: "2026-12-11T03:00:00Z", Payload: "第一条"},
	})

	records, err := ReadShadowLog(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("records = %d, want 3", len(records))
	}
	for _, record := range records {
		if record.Count != 1 {
			t.Fatalf("different records collapsed: %+v", record)
		}
	}
}

// 读一个不存在的文件不是错误：是没有记录。
func TestReadShadowLogWithoutFileIsEmpty(t *testing.T) {
	records, err := ReadShadowLog(filepath.Join(t.TempDir(), ShadowLogFileName), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("records = %d, want none", len(records))
	}
}
