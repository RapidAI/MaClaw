package docgen

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// outlineTitleHex is how the outline writer serializes a bookmark title:
// the ASCII hex digits of the FEFF BOM followed by each rune's code point.
func outlineTitleHex(s string) []byte {
	out := []byte("FEFF")
	for _, r := range s {
		out = append(out, []byte(fmt.Sprintf("%04X", r))...)
	}
	return out
}

func TestOutlineBookmarksSectionHeadings(t *testing.T) {
	if !New().HasFont() {
		t.Skip("no font")
	}
	content := "## 本讲导读\n\n学习目标。\n\n## 公式速查表\n\n| 公式 | 含义 |\n| --- | --- |\n| a=b | 测试 |\n\n### 逐节小节\n\n正文。\n\n#### 太细的层级\n\n不进书签。\n"
	plain, err := New().Generate(Spec{Title: "讲义", Content: content, PaperSize: "A4"})
	if err != nil {
		t.Fatal(err)
	}
	// The outlines dictionary is always present; the entries are not. A
	// bookmark title is the only place a UTF-16 /Title string shows up.
	if bytes.Contains(plain, []byte("/Title <FEFF")) {
		t.Fatal("a spec without Outline grew bookmark entries")
	}
	with, err := New().Generate(Spec{Title: "讲义", Content: content, PaperSize: "A4", Outline: true})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(with, []byte("/Title <FEFF")) {
		t.Fatal("bookmark entries missing")
	}
	for _, title := range []string{"本讲导读", "公式速查表", "逐节小节"} {
		if !bytes.Contains(with, outlineTitleHex(title)) {
			t.Fatalf("bookmark %q missing", title)
		}
	}
	if bytes.Contains(with, outlineTitleHex("太细的层级")) {
		t.Fatal("a level-4 heading took a bookmark")
	}
}

func TestMarkdownOutlineTitles(t *testing.T) {
	blocks := splitMarkdownBlocks("## 本讲导读\n\n- 学习目标\n\n前言没有空行\n### 胶在一起的小节\n\n```go\n// ## 代码里的井号不是标题\n```\n\n## **加粗**的公式速查表\n")
	titles := markdownOutlineTitles(blocks)
	want := []string{"本讲导读", "胶在一起的小节", "加粗**的公式速查表"}
	if len(titles) != len(want) {
		t.Fatalf("titles = %q, want %q", titles, want)
	}
	for i, w := range want {
		if titles[i] != w {
			t.Fatalf("title[%d] = %q, want %q", i, titles[i], w)
		}
	}
	// An astral code point would break the four-digit hex the outline writer
	// emits, so it is dropped and the rest of the title survives.
	if got := markdownOutlineTitles([]string{"## 群论 😀 入门\n"}); len(got) != 1 || strings.ContainsRune(got[0], '😀') {
		t.Fatalf("emoji title = %q", got)
	}
}
