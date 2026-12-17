package agentservice

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agent"
	"github.com/RapidAI/CodeClaw/corelib/knowledge"
)

func TestOnlineHelpDocsHitRequiresTheWholeSpan(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# 开机\n开机的声音可以在设置里调整。\n"
	if err := os.WriteFile(filepath.Join(docs, "boot.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("a bigram fragment counted as a docs hit: %+v", hits)
	}

	if err := os.WriteFile(filepath.Join(docs, "sound.md"), []byte("# 声音\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err = SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Body, "开机声音") {
		t.Fatalf("usable docs hit = %+v", hits)
	}
	if _, err := os.Stat(index + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("read-only docs search wrote a wal: %v", err)
	}
	db, err := sql.Open("sqlite", onlineHelpDocsReadOnlyDSN(index))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`INSERT INTO chunks(path, heading, body) VALUES('x', 'y', 'z')`); err == nil {
		t.Fatal("read-only docs index accepted a write")
	}
}

func TestOnlineHelpDocsSearchFindsAPassageBehindFragmentNoise(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	fragment := []byte("# 噪声\n开机的声音可以在设置里调整。\n")
	for i := 0; i < onlineHelpDocsFTSScan; i++ {
		name := fmt.Sprintf("a%03d.md", i)
		if err := os.WriteFile(filepath.Join(docs, name), fragment, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(docs, "zzz.md"), []byte("# 声音\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Path != "zzz.md" || !strings.Contains(hits[0].Body, "开机声音") {
		t.Fatalf("usable passage behind fragment rows = %+v", hits)
	}
}

func TestOnlineHelpLongQuestionMatchesWordsInAnyOrder(t *testing.T) {
	if got := OnlineHelpContentSpans("开机声音怎么关"); len(got) != 1 || got[0] != "开机声音" {
		t.Fatalf("short run spans = %#v", got)
	}
	got := OnlineHelpContentSpans("怎么关闭开机声音")
	want := []string{"关闭", "开机", "声音"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("long question spans = %#v", got)
	}
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "sound.md"), []byte("# 声音\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Body, "开机声音在设置里关闭") {
		t.Fatalf("reordered question hit = %+v", hits)
	}
	if err := os.WriteFile(filepath.Join(docs, "sound.md"), []byte("# 声音\n开机的声音可以在设置里调整。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err = SearchOnlineHelpDocs(index, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("a passage missing 关闭 counted as a hit: %+v", hits)
	}
}

func TestOnlineHelpDocsIndexSplitsALongLineAndSkipsAHugeFile(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("甲", onlineHelpDocChunkRunes+400) + "开机声音在设置里关闭"
	if err := os.WriteFile(filepath.Join(docs, "long.md"), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	longInfo, err := os.Stat(filepath.Join(docs, "long.md"))
	if err != nil {
		t.Fatal(err)
	}
	prev := onlineHelpDocIndexMaxBytes
	onlineHelpDocIndexMaxBytes = longInfo.Size() + 1
	t.Cleanup(func() { onlineHelpDocIndexMaxBytes = prev })
	huge := strings.Repeat("乙", onlineHelpDocChunkRunes*2) + "开机声音在设置里关闭"
	if err := os.WriteFile(filepath.Join(docs, "huge.md"), []byte(huge), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Path != "long.md" || !strings.Contains(hits[0].Body, "开机声音") {
		t.Fatalf("long line hit = %+v", hits)
	}
	if utf8.RuneCountInString(hits[0].Body) > onlineHelpDocChunkRunes {
		t.Fatalf("passage is %d runes", utf8.RuneCountInString(hits[0].Body))
	}
}

func TestOnlineHelpDocsSearchKeepsAPassageAcrossACodeFence(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	page := "# 设置\n关闭开机在说明里。\n\n```\n# 这不是标题\n#include <sound.h>\n```\n\n声音在代码后面。\n"
	if err := os.WriteFile(filepath.Join(docs, "boot.md"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Heading != "设置" || !strings.Contains(hits[0].Body, "关闭开机") || !strings.Contains(hits[0].Body, "声音在代码后面") {
		t.Fatalf("fence hit = %+v", hits)
	}
}

func TestOnlineHelpDocsSearchKeepsWordsAcrossALineCut(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	// The first line fills the passage. The next line is kept with it, and
	// the last word is on the line after that. A hard cut between those lines
	// leaves no passage that contains every word.
	page := "# 声音\n" + strings.Repeat("甲", onlineHelpDocChunkRunes) + "\n关闭开机\n声音在设置里。\n"
	if err := os.WriteFile(filepath.Join(docs, "boot.md"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Body, "关闭") || !strings.Contains(hits[0].Body, "声音") {
		t.Fatalf("cut hit = %+v", hits)
	}
}

func TestOnlineHelpDocsIndexSkipsSecrets(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(filepath.Join(docs, "secrets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "secrets", "token.md"), []byte("密钥口令只在密件里\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("# 引导\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	secretHits, err := SearchOnlineHelpDocs(index, "密钥口令", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(secretHits) != 0 {
		t.Fatalf("secrets hit = %+v", secretHits)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Path != "guide.md" {
		t.Fatalf("guide hit = %+v", hits)
	}
}

func TestOnlineHelpDocsSearchKeepsOnePassagePerSection(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("甲", 1950) + "开机声音在设置里关闭" + strings.Repeat("乙", 200)
	if err := os.WriteFile(filepath.Join(docs, "long.md"), []byte("# 声音\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "other.md"), []byte("# 其它\n开机声音在设置里关闭。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", index)
	if err != nil {
		t.Fatal(err)
	}
	var passages int
	if err := db.QueryRow(`SELECT COUNT(*) FROM chunks WHERE path = 'long.md' AND body LIKE '%开机声音%'`).Scan(&passages); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()
	if passages < 2 {
		t.Fatalf("overlapping slices containing the phrase = %d", passages)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, hit := range hits {
		counts[hit.Path]++
	}
	if counts["long.md"] != 1 || counts["other.md"] != 1 {
		t.Fatalf("section hits = %+v", hits)
	}
}

func TestOnlineHelpHTMLIndexDropsScriptStyleAndComments(t *testing.T) {
	root := t.TempDir()
	docs := filepath.Join(root, "help-docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	// U+212A lowercases to a shorter byte string. A scan that lowercases the
	// whole page then indexes by the original offsets treats the script as text.
	page := "<html>\u212A<script>开机声音在脚本里</script><style>开机声音在样式里</style><!-- 开机声音在注释里 --><h1>声音</h1><p>正文没有那四个字。</p></html>"
	if err := os.WriteFile(filepath.Join(docs, "boot.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(root, OnlineHelpDocsIndexName)
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err := SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("script, style, or a comment counted as a docs hit: %+v", hits)
	}
	page = "<html><script src=\"a/b.js\">开机声音在脚本里</script><p>开机声音在设置里关闭。</p></html>"
	if err := os.WriteFile(filepath.Join(docs, "boot.html"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := BuildOnlineHelpDocsIndex(docs, index); err != nil {
		t.Fatal(err)
	}
	hits, err = SearchOnlineHelpDocs(index, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || !strings.Contains(hits[0].Body, "在设置里关闭") || strings.Contains(hits[0].Body, "脚本") {
		t.Fatalf("html body hit = %+v", hits)
	}
}

func TestOnlineHelpSourceSearchStopsAtTheTimeBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte("package boot\n// 开机声音在这里关闭\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := onlineHelpSourceSearchBudget
	t.Cleanup(func() { onlineHelpSourceSearchBudget = prev })
	onlineHelpSourceSearchBudget = -time.Millisecond
	hits, truncated, err := SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(hits) != 0 {
		t.Fatalf("expired budget hits=%+v truncated=%v", hits, truncated)
	}
	data := pinSharedHelpRoot(t)
	publishSharedHelpFiles(t, data, "docs", map[string]string{
		"boot.md": "# 开机\n开机的声音可以在设置里调整。\n",
	})
	docsDir := filepath.Join(data, OnlineHelpSharedDirName, "generations", "testgen", OnlineHelpDocsDirName)
	if err := BuildOnlineHelpDocsIndex(docsDir, filepath.Join(filepath.Dir(docsDir), OnlineHelpDocsIndexName)); err != nil {
		t.Fatal(err)
	}
	publishSharedHelpFiles(t, data, "source", map[string]string{
		"boot.go": "package boot\n// 开机声音在这里关闭\n",
	})
	help := onlineHelpTestCallbacks(t.TempDir())
	help.userText = "开机声音怎么关"
	_, _, result, ok := help.runOnlineHelpRetrieval()
	if !ok {
		t.Fatal("retrieval did not run")
	}
	if !strings.Contains(result, "源码树没有在时限内看完") || strings.Contains(result, "都没有找到") || strings.Contains(result, "boot.go") {
		t.Fatalf("time cutoff was reported as a finished miss: %s", result)
	}
	onlineHelpSourceSearchBudget = prev
	hits, truncated, err = SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || !strings.Contains(hits[0].Body, "开机声音") {
		t.Fatalf("finished walk hits=%+v truncated=%v", hits, truncated)
	}
}

func TestOnlineHelpSourceSearchDoesNotStayInTheFirstDirectory(t *testing.T) {
	root := t.TempDir()
	early := filepath.Join(root, "aaa")
	if err := os.MkdirAll(early, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 26; i++ {
		name := filepath.Join(early, "f"+string(rune('a'+i))+".go")
		if err := os.WriteFile(name, []byte("package aaa\n// unrelated\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lateDir := filepath.Join(root, "zzz")
	if err := os.MkdirAll(lateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lateDir, "boot.go"), []byte("package boot\n// 开机声音在这里关闭\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := onlineHelpSourceReadFile
	var order []string
	onlineHelpSourceReadFile = func(path string) ([]byte, error) {
		order = append(order, path)
		return prev(path)
	}
	t.Cleanup(func() { onlineHelpSourceReadFile = prev })
	hits, truncated, err := SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || hits[0].Path != "zzz/boot.go" {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
	foundAt := -1
	for i, path := range order {
		if strings.HasSuffix(filepath.ToSlash(path), "zzz/boot.go") {
			foundAt = i
			break
		}
	}
	if foundAt < 0 || foundAt > 5 {
		t.Fatalf("match was read at %d, after the first directory: %v", foundAt, order)
	}
}

func TestOnlineHelpSourceExcerptKeepsEverySpan(t *testing.T) {
	root := t.TempDir()
	var b strings.Builder
	b.WriteString("package boot\n关闭电源\n")
	for i := 0; i < 40; i++ {
		b.WriteString("var padding" + string(rune('a'+(i%26))) + " int\n")
	}
	b.WriteString("开机完成\n")
	for i := 0; i < 40; i++ {
		b.WriteString("// filler\n")
	}
	b.WriteString("这里调声音\n")
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, truncated, err := SearchOnlineHelpSource(root, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
	body := hits[0].Body
	for _, word := range []string{"关闭电源", "开机完成", "调声音"} {
		if !strings.Contains(body, word) {
			t.Fatalf("excerpt dropped %s: %s", word, body)
		}
	}
}

func TestOnlineHelpSourceExcerptKeepsSpansFarApartOnOneLine(t *testing.T) {
	root := t.TempDir()
	line := "关闭电源" + strings.Repeat("甲", 600) + "开机完成" + strings.Repeat("乙", 600) + "这里调声音"
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte("package boot\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, truncated, err := SearchOnlineHelpSource(root, "怎么关闭开机声音", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
	for _, word := range []string{"关闭", "开机", "声音"} {
		if !strings.Contains(hits[0].Body, word) {
			t.Fatalf("excerpt dropped %s: %s", word, hits[0].Body)
		}
	}
}

func TestOnlineHelpSourceExcerptShowsASpanAtTheEndOfALongLine(t *testing.T) {
	root := t.TempDir()
	line := strings.Repeat("甲", 800) + "开机声音在这里关闭"
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte("package boot\n"+line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, truncated, err := SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || !strings.Contains(hits[0].Body, "开机声音") {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
}

type onlineHelpFakeSymlink struct {
	name string
	dir  bool
}

func (f onlineHelpFakeSymlink) Name() string      { return f.name }
func (f onlineHelpFakeSymlink) IsDir() bool       { return f.dir }
func (f onlineHelpFakeSymlink) Type() os.FileMode { return os.ModeSymlink }
func (f onlineHelpFakeSymlink) Info() (os.FileInfo, error) {
	return nil, os.ErrInvalid
}

func TestOnlineHelpSourceSearchDoesNotFollowASymlink(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte("package boot\n// 开机声音在树里\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prevRead := onlineHelpSourceReadFile
	prevDir := onlineHelpSourceReadDir
	onlineHelpSourceReadFile = func(path string) ([]byte, error) {
		if strings.HasSuffix(filepath.ToSlash(path), "/secret.go") || strings.HasSuffix(filepath.ToSlash(path), "/linked/secret.go") {
			t.Errorf("followed symlink %s", path)
		}
		return prevRead(path)
	}
	onlineHelpSourceReadDir = func(path string) ([]os.DirEntry, error) {
		if strings.HasSuffix(filepath.Clean(path), "linked") {
			t.Errorf("listed symlink directory %s", path)
			return nil, os.ErrInvalid
		}
		entries, err := prevDir(path)
		if filepath.Clean(path) == filepath.Clean(root) {
			entries = append([]os.DirEntry{
				onlineHelpFakeSymlink{name: "secret.go"},
				onlineHelpFakeSymlink{name: "linked", dir: true},
			}, entries...)
		}
		return entries, err
	}
	t.Cleanup(func() {
		onlineHelpSourceReadFile = prevRead
		onlineHelpSourceReadDir = prevDir
	})
	hits, truncated, err := SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || hits[0].Path != "boot.go" || strings.Contains(hits[0].Body, "链接外面") {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
}

func TestOnlineHelpSourceSearchMatchesIdentifierCase(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "boot.go"), []byte("package boot\nfunc bootsound() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hits, truncated, err := SearchOnlineHelpSource(root, "BootSound", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || !strings.Contains(strings.ToLower(hits[0].Body), "bootsound") {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
}

func TestOnlineHelpSourceSearchSkipsAnUnreadableDirectory(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "zzz"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "zzz", "boot.go"), []byte("package boot\n// 开机声音在这里关闭\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prev := onlineHelpSourceReadDir
	onlineHelpSourceReadDir = func(name string) ([]os.DirEntry, error) {
		if strings.HasSuffix(filepath.Clean(name), filepath.Clean("bad")) {
			return nil, os.ErrPermission
		}
		return prev(name)
	}
	t.Cleanup(func() { onlineHelpSourceReadDir = prev })
	hits, truncated, err := SearchOnlineHelpSource(root, "开机声音怎么关", 5)
	if err != nil {
		t.Fatal(err)
	}
	if truncated || len(hits) != 1 || hits[0].Path != "zzz/boot.go" {
		t.Fatalf("hits=%+v truncated=%v", hits, truncated)
	}
}

func TestOnlineHelpRetrievalFallsThroughToSource(t *testing.T) {
	data := pinSharedHelpRoot(t)
	publishSharedHelpFiles(t, data, "docs", map[string]string{
		"boot.md": "# 开机\n开机的声音可以在设置里调整。\n",
	})
	docsDir := filepath.Join(data, OnlineHelpSharedDirName, "generations", "testgen", OnlineHelpDocsDirName)
	if err := BuildOnlineHelpDocsIndex(docsDir, filepath.Join(filepath.Dir(docsDir), OnlineHelpDocsIndexName)); err != nil {
		t.Fatal(err)
	}
	publishSharedHelpFiles(t, data, "source", map[string]string{
		"boot.go": "package boot\n// 开机声音在这里关闭\n",
	})
	store := &onlineHelpSearchStore{results: []knowledge.SearchResult{{
		Source:  knowledge.Source{ID: "src-help", Title: "租户笔记"},
		Snippet: "这是租户自己的记录",
	}}}
	help := onlineHelpTestCallbacks(t.TempDir())
	help.knowledgeStore = store
	help.userText = "开机声音怎么关"
	name, _, result, ok := help.runOnlineHelpRetrieval()
	if !ok || name != "ripgrep" {
		t.Fatalf("retrieval = %s ok=%v", name, ok)
	}
	if !strings.Contains(result, "本租户知识库") || !strings.Contains(result, "租户笔记") {
		t.Fatalf("knowledge was dropped: %s", result)
	}
	if strings.Contains(result, "共享文档命中") {
		t.Fatalf("bigram fragment skipped source search: %s", result)
	}
	if !strings.Contains(result, "文档没有可用命中") || !strings.Contains(result, "boot.go") || !strings.Contains(result, "开机声音") {
		t.Fatalf("source search = %s", result)
	}
	if _, _, _, again := help.runOnlineHelpRetrieval(); again {
		t.Fatal("retrieval ran twice in one turn")
	}
}

func TestOnlineHelpRetrievalStopsOnAUsableDocsHit(t *testing.T) {
	data := pinSharedHelpRoot(t)
	publishSharedHelpFiles(t, data, "docs", map[string]string{
		"sound.md": "# 声音\n开机声音在设置里关闭。\n",
	})
	docsDir := filepath.Join(data, OnlineHelpSharedDirName, "generations", "testgen", OnlineHelpDocsDirName)
	if err := BuildOnlineHelpDocsIndex(docsDir, filepath.Join(filepath.Dir(docsDir), OnlineHelpDocsIndexName)); err != nil {
		t.Fatal(err)
	}
	publishSharedHelpFiles(t, data, "source", map[string]string{
		"boot.go": "package boot\n// 开机声音在这里关闭\n",
	})
	help := onlineHelpTestCallbacks(t.TempDir())
	help.userText = "开机声音怎么关"
	_, _, result, ok := help.runOnlineHelpRetrieval()
	if !ok {
		t.Fatal("retrieval did not run")
	}
	if !strings.Contains(result, "共享文档命中") || !strings.Contains(result, "开机声音在设置里关闭") {
		t.Fatalf("docs hit = %s", result)
	}
	if strings.Contains(result, "boot.go") || strings.Contains(result, "文档没有可用命中") {
		t.Fatalf("source search ran after a usable docs hit: %s", result)
	}
}

func TestOnlineHelpSecretsAndGitStayUnreadable(t *testing.T) {
	data := pinSharedHelpRoot(t)
	source := publishSharedHelpFiles(t, data, "source", map[string]string{
		"main.go":     "package main\n",
		".git/config": "secret-git\n",
	})
	secrets := filepath.Join(data, OnlineHelpSharedDirName, "secrets")
	if err := os.MkdirAll(secrets, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secrets, "token"), []byte("help-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	help := onlineHelpTestCallbacks(t.TempDir())
	gitRead := help.ExecuteToolStructured("read_file", onlineHelpToolArgs(t, map[string]any{"path": "help-source/.git/config"}))
	if gitRead.Outcome != agent.ToolExecutionOutcomeError || strings.Contains(gitRead.Result, "secret-git") {
		t.Fatalf("git metadata read = %+v", gitRead)
	}
	secretRead := help.ExecuteToolStructured("read_file", onlineHelpToolArgs(t, map[string]any{"path": filepath.Join(secrets, "token")}))
	if secretRead.Outcome != agent.ToolExecutionOutcomeError || strings.Contains(secretRead.Result, "help-token") {
		t.Fatalf("secrets read = %+v", secretRead)
	}
	own := help.ExecuteToolStructured("read_file", onlineHelpToolArgs(t, map[string]any{"path": "help-source/main.go"}))
	if own.Outcome != agent.ToolExecutionOutcomeOK || !strings.Contains(own.Result, "package main") {
		t.Fatalf("source read = %+v dir=%s", own, source)
	}
}

func TestOnlineHelpTurnKeepsItsGenerationUntilItEnds(t *testing.T) {
	data := pinSharedHelpRoot(t)
	shared := filepath.Join(data, OnlineHelpSharedDirName)
	plant := func(id string) {
		t.Helper()
		for _, name := range []string{OnlineHelpMirrorDirName, OnlineHelpDocsDirName} {
			dir := filepath.Join(shared, "generations", id, name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "marker.txt"), []byte(id), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, id := range []string{"aaa", "bbb", "ccc", "ddd"} {
		plant(id)
	}
	if err := WriteOnlineHelpCurrent(shared, OnlineHelpCurrent{
		SourceGeneration: "aaa",
		DocsGeneration:   "aaa",
		SourceRevision:   "aaa",
		DocsRevision:     "aaa",
	}); err != nil {
		t.Fatal(err)
	}
	cb := &coreAgentCallbacks{}
	cb.pinOnlineHelpMirrors()
	if !OnlineHelpGenerationHeld("aaa") {
		t.Fatal("pin did not hold the generation")
	}
	if err := WriteOnlineHelpCurrent(shared, OnlineHelpCurrent{
		SourceGeneration:         "ccc",
		DocsGeneration:           "ccc",
		PreviousSourceGeneration: "bbb",
		PreviousDocsGeneration:   "bbb",
		SourceRevision:           "ccc",
		DocsRevision:             "ccc",
	}); err != nil {
		t.Fatal(err)
	}
	SweepUnheldHelpGenerations(shared)
	for _, id := range []string{"aaa", "bbb", "ccc"} {
		if _, err := os.Stat(filepath.Join(shared, "generations", id)); err != nil {
			t.Fatalf("generation %s = %v", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(shared, "generations", "ddd")); !os.IsNotExist(err) {
		t.Fatalf("unheld generation stayed: %v", err)
	}
	cb.releaseOnlineHelpGenerations()
	if _, err := os.Stat(filepath.Join(shared, "generations", "aaa")); !os.IsNotExist(err) {
		t.Fatalf("released generation stayed: %v", err)
	}
	if OnlineHelpGenerationHeld("aaa") {
		t.Fatal("generation still held after the turn")
	}
	for _, id := range []string{"bbb", "ccc"} {
		if _, err := os.Stat(filepath.Join(shared, "generations", id)); err != nil {
			t.Fatalf("generation %s = %v", id, err)
		}
	}
}

func TestOnlineHelpReleaseWithoutAHoldDoesNotSweep(t *testing.T) {
	data := pinSharedHelpRoot(t)
	shared := filepath.Join(data, OnlineHelpSharedDirName)
	extra := filepath.Join(shared, "generations", "extra")
	if err := os.MkdirAll(filepath.Join(extra, OnlineHelpDocsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(shared, "generations", "cur", OnlineHelpDocsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteOnlineHelpCurrent(shared, OnlineHelpCurrent{
		SourceGeneration: "cur",
		DocsGeneration:   "cur",
	}); err != nil {
		t.Fatal(err)
	}
	ReleaseOnlineHelpGeneration("nobody")
	if _, err := os.Stat(extra); err != nil {
		t.Fatalf("a release that matched no turn deleted a generation: %v", err)
	}
}
