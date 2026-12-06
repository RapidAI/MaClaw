package browser

import (
	"strings"
	"testing"
	"time"
)

// A CSDN-like editor that takes the previous picture's link away whenever a
// new picture is inserted (2026-12-05, bot_090ece09: "inserting picture 2
// removed picture 1's link from the editor text although the site stored its
// upload"). The publish must go on: the dropped link is written back into
// the document and the article goes out with every picture it was planned
// with.
//
// ?drop=silent is the editor that writes no link for the new picture either
// (CSDN's link toggle): the site stores the upload and the link comes from
// the upload's answer.

func dropSpec(t *testing.T, addr string, mode string) (PublishSpec, *csdnFixture) {
	srv, site := csdnServerPage(t, "csdn_drop.html")
	s := csdnSpec(srv, csdnFiles(t))
	s.EditorURL = srv.URL + "/md?drop=" + mode
	s.StepBudget = 120 * time.Second
	s.Deadline = time.Now().Add(8 * time.Minute)
	return s, site
}

func TestDroppedPictureLinkIsWrittenBackAndTheArticleGoesOut(t *testing.T) {
	addr := startFixtureChrome(t)
	s, site := dropSpec(t, addr, "replace")
	d := fixtureTab(t, addr, "about:blank")
	rep, err := RunPublish(d, s)
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, rep)
	}
	if rep.State != PublishLive {
		t.Fatalf("state=%s\n%s", rep.State, rep)
	}
	if rep.Facts["pictures_kept"] != float64(len(s.Files)) {
		t.Fatalf("facts %v\n%s", rep.Facts, rep)
	}
	if rep.Facts["pictures_restored"] != float64(len(s.Files)-1) {
		t.Fatalf("restored %v picture links, want %d\n%s", rep.Facts["pictures_restored"], len(s.Files)-1, rep)
	}
	if rep.Facts["regression"] != 0 {
		t.Fatalf("the drop is still a regression: %v\n%s", rep.Facts, rep)
	}
	var detail string
	for _, st := range rep.Steps {
		if st.Name == "paste_images" {
			detail = st.Detail
		}
	}
	if !strings.Contains(detail, "written back") {
		t.Fatalf("the restored link is not reported: %q", detail)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.published) != 1 {
		t.Fatalf("published %d times", len(site.published))
	}
	body, _ := site.published[0]["markdowncontent"].(string)
	if n := len(markdownImageURLs(body)); n != len(s.Files) {
		t.Fatalf("published body has %d picture links, want %d:\n%s", n, len(s.Files), body)
	}
	if !strings.Contains(body, "去掉 AR 兜底") {
		t.Fatalf("body incomplete:\n%s", body)
	}
}

func TestDroppedPictureLinkSilentEditorIsRestoredFromTheUploadAnswer(t *testing.T) {
	addr := startFixtureChrome(t)
	s, site := dropSpec(t, addr, "silent")
	d := fixtureTab(t, addr, "about:blank")
	rep, err := RunPublish(d, s)
	if err != nil {
		t.Fatalf("publish: %v\n%s", err, rep)
	}
	if rep.State != PublishLive {
		t.Fatalf("state=%s\n%s", rep.State, rep)
	}
	if rep.Facts["pictures_kept"] != float64(len(s.Files)) {
		t.Fatalf("facts %v\n%s", rep.Facts, rep)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.published) != 1 {
		t.Fatalf("published %d times", len(site.published))
	}
	body, _ := site.published[0]["markdowncontent"].(string)
	if n := len(markdownImageURLs(body)); n != len(s.Files) {
		t.Fatalf("published body has %d picture links, want %d:\n%s", n, len(s.Files), body)
	}
}
