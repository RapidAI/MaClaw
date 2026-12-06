package browser

import (
	"strings"
	"testing"
	"time"
)

// CSDN's publish modal keeps its settings in .form-entry rows whose label
// sits in a wrapper div inside the row, and its publish button in a
// separate footer. The scan reported every field three times (the row with
// its control, the wrapper, the bare label); the copies without a control
// stayed empty after the fill, so the panel was never confirmed, CSDN kept
// a draft, and the bot reported that draft as a published post
// (2026-12-06: https://blog.csdn.net/znsoft/article/details/171927537
// was a draft for a day).
func TestPublishFlowFillsAndConfirmsTheCsdnPublishModal(t *testing.T) {
	addr := startFixtureChrome(t)
	srv, site := fixtureServer(t, "csdn_publish_modal.html")
	d := fixtureTab(t, addr, srv.URL+"/edit")
	rep, err := RunPublish(d, PublishSpec{
		Title:      "GUI 智能体离人类还有多远",
		Body:       "正文第一段，说明这篇文章讲什么。\n\n第二段，继续说明剩下的内容。",
		Tags:       []string{"人工智能"},
		// CSDN's profile declares these two as required; the site refuses
		// the write while the summary is empty.
		PanelRequired: []string{"tags", "summary"},
		StepBudget:    25 * time.Second,
	})
	t.Log(rep.String())
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, rep)
	}
	if rep.State != PublishLive {
		t.Fatalf("state=%s evidence=%q\n%s", rep.State, rep.Evidence, rep)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.published) != 1 {
		t.Fatalf("published %+v", site.published)
	}
	got := site.published[0]
	if !strings.Contains(got["tags"], "人工智能") {
		t.Fatalf("tags were not filled: %q", got["tags"])
	}
	if strings.TrimSpace(got["summary"]) == "" {
		t.Fatalf("summary was not filled: %q", got["summary"])
	}
}
