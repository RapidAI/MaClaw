package browser

import (
	"strings"
	"testing"
	"time"
)

func TestNetWriteKind(t *testing.T) {
	for u, want := range map[string]string{
		"https://x.test/api/v1/upload?x=1":                  netKindUpload,
		"https://x.test/bfs/article/image":                  netKindUpload,
		"https://x.test/api/profile/save":                   netKindWrite,
		"https://x.test/api/articles/1/draft":               netKindDraft,
		"https://x.test/api/auto-save":                      netKindDraft,
		"https://x.test/api/article/publish":                netKindWrite,
		"https://x.test/x/article/creative/draft/addupdate": netKindDraft,
	} {
		if got := netWriteKind(u, nil); got != want {
			t.Errorf("%s: %s want %s", u, got, want)
		}
	}
	if netWriteKind("https://x.test/api/save", map[string]any{"Content-Type": "multipart/form-data; boundary=x"}) != netKindUpload {
		t.Error("multipart is an upload")
	}
}

func TestPublishPublicLinkDropsTheCreatorConsole(t *testing.T) {
	if got := publishPublicLink("https://mp.csdn.net/mp_blog/creation/success/170775764"); got != "" {
		t.Fatalf("success page kept: %q", got)
	}
	if got := publishPublicLink("https://blog.csdn.net/znsoft/article/details/170775764"); got != "https://blog.csdn.net/znsoft/article/details/170775764" {
		t.Fatalf("public article dropped: %q", got)
	}
	if got := publishPublicLink("//blog.csdn.net/znsoft/article/details/170775764#comment"); got != "https://blog.csdn.net/znsoft/article/details/170775764" {
		t.Fatalf("protocol-relative: %q", got)
	}
	if publishPublicLink("https://zhuanlan.zhihu.com/p/2104949181500625789") == "" {
		t.Fatal("zhihu article dropped")
	}
	if publishPublicLink("https://www.xiaohongshu.com/explore/6af80598000000001803b36e") == "" {
		t.Fatal("xiaohongshu note dropped")
	}
	if publishPublicLink("https://blog.csdn.net/passportuser/article/details/170775764") == "" {
		t.Fatal("account name passportuser was treated as the login host")
	}
	if publishPublicLink("https://zhuanlan.zhihu.com/write") != "" {
		t.Fatal("zhihu editor kept")
	}
}

func TestJSONPostRef(t *testing.T) {
	id, u := jsonPostRef(`{"code":0,"data":{"article_id":"123456","url":"https://x.test/p/123456"}}`)
	if id != "123456" || u != "https://x.test/p/123456" {
		t.Fatal(id, u)
	}
	if id, u := jsonPostRef(`{"ok":true}`); id != "" || u != "" {
		t.Fatal(id, u)
	}
}

// failedState: what the page sent after the click decides the state.
func TestFailedStateFromWrites(t *testing.T) {
	at := time.Now()
	mk := func(ws ...netWrite) *publishRun {
		p := &publishRun{rep: &PublishReport{}, net: &netTracker{open: map[string]string{}, json: map[string]bool{}}}
		p.submitClicked.Store(true)
		p.clickedAt = at
		p.net.log = ws
		return p
	}
	before := netWrite{at: at.Add(-time.Second), kind: netKindWrite, path: "/api/save", done: true, ok: true}
	after := func(kind, path string) netWrite {
		return netWrite{at: at.Add(time.Second), kind: kind, path: path, done: true, ok: true}
	}
	if s := mk(after(netKindWrite, "/api/publish")).failedState(); s != PublishSubmitted {
		t.Fatal("submission write:", s)
	}
	if s := mk(after(netKindDraft, "/api/draft")).failedState(); s != PublishDraftOnly {
		t.Fatal("draft write:", s)
	}
	if s := mk(before, after(netKindWrite, "/api/save")).failedState(); s != PublishDraftOnly {
		t.Fatal("autosave endpoint written again:", s)
	}
	p := mk(after(netKindDraft, "/api/draft"))
	p.panelConfirmed = true
	if s := p.failedState(); s != PublishSubmitted {
		t.Fatal("panel confirmed:", s)
	}
	if s := mk(after(netKindUpload, "/upload")).failedState(); s != PublishNotSubmitted {
		t.Fatal("upload only:", s)
	}
}

func TestHoldsCleanRejectsDuplicatedDocument(t *testing.T) {
	body := "第一段有很多内容，用来识别整篇草稿是否被重复粘贴。第二段继续。"
	if !holdsClean(body, body) {
		t.Fatal("single document rejected")
	}
	if holdsClean(body+"\n\n"+body, body) {
		t.Fatal("duplicated document accepted")
	}

}

func TestContentTagsAndOptions(t *testing.T) {
	if g := contentTags("x", "正文 #AI #论文"); len(g) != 2 || g[0] != "AI" {
		t.Fatal(g)
	}
	if g := contentTags("HF 每日论文｜多模态检索", ""); len(g) == 0 {
		t.Fatal("title pieces")
	}
	if pickOption([]string{"请选择", "原创", "转载"}, "") != 1 || pickOption([]string{"原创", "转载"}, "转载") != 1 {
		t.Fatal("pickOption")
	}
}

func TestMarkdownDrift(t *testing.T) {
	if markdownDrift("> q\na\nb\nc", "> q\n> a\n> b\n> c") == "" {
		t.Fatal("quote carry-over not seen")
	}
	if markdownDrift("a ![x](u) b", "a b") == "" {
		t.Fatal("lost picture link not seen")
	}
	if markdownDrift("> q\na", "> q\na") != "" {
		t.Fatal("false drift")
	}
}

func TestContentSummaryDropsImagesAndMarkdown(t *testing.T) {
	body := "## 标题\n\nVFlash 把一次视觉规划拆成整块并行解码，速度快 25 倍。\n\n[[img:1]]\n\n![图](https://img/x.png)\n\n块长度在解码前确定，由基元类型决定，**不再逐坐标解码**。\n"
	got := contentSummary("标题", body)
	if !strings.Contains(got, "VFlash 把一次视觉规划") || !strings.Contains(got, "不再逐坐标解码") {
		t.Fatalf("summary missing prose: %q", got)
	}
	if strings.Contains(got, "img:") || strings.Contains(got, "![") || strings.Contains(got, "**") {
		t.Fatalf("summary kept markdown/image syntax: %q", got)
	}
	if len([]rune(got)) > 120 {
		t.Fatalf("summary too long: %d", len([]rune(got)))
	}
}

func TestPanelFieldRequiredMatchesSemanticNames(t *testing.T) {
	if !panelFieldRequired([]string{"tags", "summary"}, panelField{Kind: "tags", Label: "文章标签添加文章标签"}) {
		t.Fatal("tag row not required")
	}
	if !panelFieldRequired([]string{"tags", "summary"}, panelField{Kind: "summary", Label: "文章摘要"}) {
		t.Fatal("summary row not required")
	}
	if panelFieldRequired(nil, panelField{Kind: "tags", Label: "文章标签"}) {
		t.Fatal("undeclared field must stay optional")
	}
}

func TestPanelSummaryPrefersTheSpecSummary(t *testing.T) {
	p := &publishRun{spec: PublishSpec{Title: "标题", Body: "正文第一行内容足够长。", Summary: "模型写好的摘要。"}}
	if got := p.panelSummary(); got != "模型写好的摘要。" {
		t.Fatalf("summary %q", got)
	}
}

func TestAbsolutePageURLResolvesRootRelativePostLinks(t *testing.T) {
	if got := absolutePageURL("/p/123", "https://write.example.org/edit?x=1"); got != "https://write.example.org/p/123" {
		t.Fatalf("url %q", got)
	}
}
