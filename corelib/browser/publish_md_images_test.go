package browser

import (
	"strings"
	"testing"
	"time"
)

func TestMarkdownNormalizeImageLinksRemovesDuplicatesAndExtras(t *testing.T) {
	in := "开头\n\n![一](https://img.example.com/a.png)\n\n中间\n![二](https://img.example.com/b.png)\n" +
		"![一重复](https://img.example.com/a.png)\n![三](https://img.example.com/c.png)\n结尾"
	got := markdownNormalizeImageLinks(in, 2)
	if n := markdownImageRefCount(got); n != 2 {
		t.Fatalf("refs=%d text=%q", n, got)
	}
	urls := markdownImageURLs(got)
	if len(urls) != 2 || urls[0] != "https://img.example.com/a.png" || urls[1] != "https://img.example.com/b.png" {
		t.Fatalf("urls=%v", urls)
	}
	if strings.Contains(got, "c.png") || strings.Count(got, "a.png") != 1 {
		t.Fatalf("bad normalized text: %q", got)
	}
	if !strings.Contains(got, "开头") || !strings.Contains(got, "结尾") {
		t.Fatalf("text content lost: %q", got)
	}
}

func TestMarkdownAppendLinksRestoresCarryLinksAtEnd(t *testing.T) {
	got := markdownAppendLinks("正文末尾\n", []string{"https://img.example.com/a.png", "https://img.example.com/b.png"})
	if !strings.Contains(got, "正文末尾\n\n![](https://img.example.com/a.png)\n\n![](https://img.example.com/b.png)") {
		t.Fatalf("bad append: %q", got)
	}
}

func TestMarkdownReusePlanUsesExistingHeadAndUploadsOnlyMissingTail(t *testing.T) {
	existing := []string{"https://img.example.com/a.png", "https://img.example.com/b.png"}
	links, start, done := markdownReusePlan(existing, 4)
	if done || start != 2 || len(links) != 2 {
		t.Fatalf("links=%v start=%d done=%v", links, start, done)
	}
	links, start, done = markdownReusePlan(existing, 2)
	if !done || start != 2 || len(links) != 2 {
		t.Fatalf("complete links=%v start=%d done=%v", links, start, done)
	}
}

func TestUploadImageURLsSinceReadsSuccessfulUploadAnswersInOrder(t *testing.T) {
	now := time.Now()
	tr := &netTracker{log: []netWrite{
		{at: now, kind: netKindUpload, done: true, ok: true, imageURLs: []string{"https://img.example.com/a.png", "https://img.example.com/a.png"}},
		{at: now, kind: netKindUpload, done: true, ok: true, imageURLs: []string{"https://img.example.com/b.png"}},
		{at: now, kind: netKindUpload, done: true, ok: false, imageURLs: []string{"https://img.example.com/bad.png"}},
		{at: now, kind: netKindWrite, done: true, ok: true, imageURLs: []string{"https://img.example.com/not-upload.png"}},
	}}
	got := tr.uploadImageURLsSince(now.Add(-time.Second))
	want := []string{"https://img.example.com/a.png", "https://img.example.com/b.png"}
	if len(got) != len(want) {
		t.Fatalf("urls=%v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("urls=%v want=%v", got, want)
		}
	}
}

func TestRemoteImageURLsKeepsEscapedQueryIntact(t *testing.T) {
	body := `{"data":{"url":"https:\/\/img.example.com\/a.png?x=1\u0026y=2","again":"https:\/\/img.example.com\/a.png?x=1\u0026y=2"}}`
	got := remoteImageURLs(body)
	if len(got) != 1 || got[0] != "https://img.example.com/a.png?x=1\u0026y=2" {
		t.Fatalf("urls=%v", got)
	}
}
