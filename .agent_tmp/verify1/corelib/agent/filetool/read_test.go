package filetool

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testDeps(dir string) ReadDeps {
	return ReadDeps{
		ResolvePath: func(p string) (string, error) {
			if filepath.IsAbs(p) {
				return p, nil
			}
			return filepath.Join(dir, p), nil
		},
		Lang: "zh",
	}
}

func writeTestFile(t *testing.T, dir, name string, lines int) string {
	t.Helper()
	var b strings.Builder
	for i := 1; i <= lines; i++ {
		b.WriteString("line" + strings.Repeat("x", 1) + string(rune('0'+i%10)) + "\n")
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadFileSmallFileFullContent(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 5)
	text, err := ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt"})
	if err != nil {
		t.Fatalf("unexpected audit err: %v", err)
	}
	if !strings.Contains(text, "line") || strings.Contains(text, "共") {
		t.Fatalf("small file should return full content: %q", text[:80])
	}
}

func TestReadFileTailOffset(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 10)
	text, _ := ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt", "offset": float64(3)})
	if !strings.Contains(text, "跳过前 7 行") {
		t.Fatalf("zh tail header missing: %q", text[:60])
	}
	textEn, _ := ReadFile(ReadDeps{ResolvePath: testDeps(dir).ResolvePath, Lang: "en"}, map[string]interface{}{"path": "a.txt", "offset": float64(3)})
	if !strings.Contains(textEn, "skipped first 7 lines") {
		t.Fatalf("en tail header missing: %q", textEn[:60])
	}
}

func TestReadFileExplicitWindow(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 300)
	text, _ := ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt", "start_line": float64(50), "lines": float64(10)})
	if !strings.Contains(text, "显示第 50-59 行") {
		t.Fatalf("window footer missing: %q", text[len(text)-80:])
	}
}

func TestReadFileAdaptiveForLargeFile(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "big.txt", 500)
	text, _ := ReadFile(testDeps(dir), map[string]interface{}{"path": "big.txt"})
	// No explicit window on a 500-line file: adaptive summary, not raw content.
	if strings.Count(text, "line") > 250 {
		t.Fatalf("large file should be summarized, not dumped")
	}
}

func TestReadFileSentinelsEnglish(t *testing.T) {
	dir := t.TempDir()
	deps := ReadDeps{ResolvePath: testDeps(dir).ResolvePath, Lang: "en"}
	_, err := ReadFile(deps, map[string]interface{}{"path": ""})
	if err == nil || err.Error() != "host_file_read_arguments_rejected" {
		t.Fatalf("missing-path sentinel: %v", err)
	}
	_, err = ReadFile(deps, map[string]interface{}{"path": "nonexistent.txt"})
	if err == nil || err.Error() != "host_file_read_not_found" {
		t.Fatalf("not-found sentinel: %v", err)
	}
}

func TestReadFileRangeRejected(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 5)
	_, err := ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt", "start_line": float64(99), "lines": float64(1)})
	if err == nil || err.Error() != "host_file_read_range_rejected" {
		t.Fatalf("range sentinel: %v", err)
	}
}

func TestListDirectoryDualLang(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 2)
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	zh, err := ListDirectory(testDeps(dir), map[string]interface{}{"path": "."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(zh, "目录:") || !strings.Contains(zh, "sub/") || !strings.Contains(zh, "共 2 项") {
		t.Fatalf("zh listing malformed: %q", zh)
	}
	en, _ := ListDirectory(ReadDeps{ResolvePath: testDeps(dir).ResolvePath, Lang: "en"}, nil)
	if !strings.Contains(en, "Directory:") || !strings.Contains(en, "(2 items)") {
		t.Fatalf("en listing malformed: %q", en)
	}
}

func TestListDirectoryNotADirectory(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 2)
	_, err := ListDirectory(testDeps(dir), map[string]interface{}{"path": "a.txt"})
	if err == nil || err.Error() != "host_file_read_path_is_not_directory" {
		t.Fatalf("sentinel: %v", err)
	}
}

func TestNumberArgAcceptsStringAndJSONNumber(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, dir, "a.txt", 10)
	// Numeric strings: the cloud executor historically accepted these.
	text, _ := ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt", "offset": "3"})
	if !strings.Contains(text, "跳过前 7 行") {
		t.Fatalf("string offset must work: %q", text[:60])
	}
	// Non-numeric strings fall back to defaults rather than misfiring.
	text, _ = ReadFile(testDeps(dir), map[string]interface{}{"path": "a.txt", "offset": "abc"})
	if strings.Contains(text, "跳过前") {
		t.Fatalf("non-numeric offset must be ignored: %q", text[:60])
	}
}
