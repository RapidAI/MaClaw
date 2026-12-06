package browser

import (
	"strings"
	"testing"
	"time"
)

// CSDN's publish panel keeps its settings in the dialog body and its
// buttons in a separate footer element. The panel scan took the smallest
// visible candidate that held a publish button, so it found that footer,
// filled nothing, and the site's own validation refused the write: the
// click went out but no publish write ever reached the site.
func TestPublishFlowFillsPanelWhoseButtonLivesInASeparateFooter(t *testing.T) {
	addr := startFixtureChrome(t)
	srv, site := fixtureServer(t, "footer_panel_like.html")
	d := fixtureTab(t, addr, srv.URL+"/edit")
	rep, err := RunPublish(d, PublishSpec{
		Title:      "页脚 面板 标题",
		Body:       "正文第一段，说明这篇文章讲什么。\n\n第二段，继续说明剩下的内容。",
		Tags:       []string{"AI"},
		Summary:    "这是自动生成的摘要。",
		StepBudget: 20 * time.Second,
	})
	t.Log(rep.String())
	if err != nil {
		t.Fatal(err)
	}
	if rep.State != PublishLive || rep.PostID != "777001" {
		t.Fatalf("state=%s evidence=%q id=%q", rep.State, rep.Evidence, rep.PostID)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.published) != 1 {
		t.Fatalf("published %+v", site.published)
	}
	got := site.published[0]
	if !strings.Contains(got["tags"], "AI") {
		t.Fatalf("tags were not filled: %q", got["tags"])
	}
	if strings.TrimSpace(got["summary"]) == "" {
		t.Fatalf("summary was not filled: %q", got["summary"])
	}
}
