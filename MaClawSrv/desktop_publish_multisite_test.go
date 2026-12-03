package main

import (
	"strings"
	"testing"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

const multiSiteReq = "目标：把最新日榜最热论文做成图文综述，发到知乎、CSDN和小红书。三个平台都要发出。"

func TestProfilesForRequestOrder(t *testing.T) {
	var ids []string
	for _, p := range browser.ProfilesForRequest(multiSiteReq) {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "zhihu,csdn,xiaohongshu" {
		t.Fatalf("sites = %v", ids)
	}
	if n := len(browser.ProfilesForRequest("写一篇文章发到 CSDN")); n != 1 {
		t.Fatalf("single site: %d", n)
	}
}

func TestMultiSiteNextSiteClearsPageState(t *testing.T) {
	scope := agentruntime.Scope{TenantID: "t", UserID: "u", RunID: "run_multisite_clear_page"}
	st, p := desktopProgressFor(scope)
	if st == nil || p == nil {
		t.Fatal("run progress not initialized")
	}
	p.publishSeen, p.publishTried = true, true
	p.filled = []string{"old body"}
	p.writeURL = "https://creator.xiaohongshu.com/publish/publish"
	p.lastURL = "https://creator.xiaohongshu.com/publish/publish?published=true"
	desktopProgressNextSite(scope)
	if p.publishSeen || p.publishTried || len(p.filled) != 0 || p.writeURL != "" || p.lastURL != "" {
		t.Fatalf("previous site's page state survived: %+v", p)
	}
	if phase := desktopPublishPhaseOf(desktopPublishRecord{}, false, p.lastURL); phase != phaseResearch {
		t.Fatalf("next site must not inherit compose phase: %s", phase)
	}
}

func TestBodyFileRef(t *testing.T) {
	for in, want := range map[string]string{
		"$(cat /tmp/wf/body.md)":  "/tmp/wf/body.md",
		"`cat /tmp/a.md`":         "/tmp/a.md",
		"@/tmp/wf/body.md":        "/tmp/wf/body.md",
		"file:///tmp/x.txt":       "/tmp/x.txt",
		"/tmp/wf/body.md":         "/tmp/wf/body.md",
		"~/素材/review.md":          "~/素材/review.md",
		"## 标题\n\n正文 /tmp/a.md 里": "",
		"一段正文":                    "",
	} {
		if got := desktopBodyFileRef(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func TestMultiSitePublishGoesOn(t *testing.T) {
	run := "run_multisite_test"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	if s := desktopTaskSpecFor(run); s.Site != "zhihu" {
		t.Fatalf("first site %q", s.Site)
	}
	post := func(site, url string) string {
		desktopPublishUseSite(run, site)
		r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
			r.Site, r.State, r.URL, r.Title = site, browser.PublishLive, url, "Wave Forcing"
		})
		return desktopPublishStepText(scope, r)
	}
	// The model chose CSDN first (its editor was open).
	out := post("csdn", "https://blog.csdn.net/x/article/details/1")
	if !strings.Contains(out, "publish") || !strings.Contains(out, "知乎") {
		t.Fatalf("next-site text: %s", out)
	}
	if _, ok := desktopPublishRecordOf(run); ok {
		t.Fatal("settled record should be set aside")
	}
	if _, done := desktopPublishSettled(run); done {
		t.Fatal("run must go on to the other sites")
	}
	if s := desktopTaskSpecFor(run); s.Site != "zhihu" {
		t.Fatalf("next site %q", s.Site)
	}
	// Publishing CSDN again returns its record, not a second post.
	desktopPublishUseSite(run, "csdn")
	if r, ok := desktopPublishRecordOf(run); !ok || !r.posted() {
		t.Fatal("csdn record lost")
	}
	post("zhihu", "https://zhuanlan.zhihu.com/p/2")
	if _, done := desktopPublishSettled(run); done {
		t.Fatal("xiaohongshu still to do")
	}
	post("xiaohongshu", "https://www.xiaohongshu.com/explore/3")
	reply, done := desktopPublishSettled(run)
	if !done {
		t.Fatal("all sites settled")
	}
	for _, w := range []string{"知乎：已发布", "CSDN：已发布", "小红书：已发布", "details/1", "/p/2", "explore/3"} {
		if !strings.Contains(reply, w) {
			t.Fatalf("reply misses %q: %s", w, reply)
		}
	}
	if strings.Index(reply, "知乎") > strings.Index(reply, "CSDN") {
		t.Fatalf("reply not in request order: %s", reply)
	}
}

func TestMultiSiteSubmittedDoesNotAdvance(t *testing.T) {
	run := "run_multisite_submitted"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopPublishUseSite(run, "csdn")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.Title = "csdn", browser.PublishSubmitted, "WeGen2"
	})
	out := desktopPublishStepText(scope, r)
	if strings.Contains(out, "next_site") || strings.Contains(out, "小红书") {
		t.Fatalf("unconfirmed submit advanced the run: %s", out)
	}
	if _, ok := desktopPublishRecordOf(run); !ok {
		t.Fatal("unconfirmed record was parked as settled")
	}
	var pending []string
	for _, p := range desktopTaskSitesPending(run) {
		pending = append(pending, p.ID)
	}
	if strings.Join(pending, ",") != "zhihu,csdn,xiaohongshu" {
		t.Fatalf("pending after unconfirmed submit: %v", pending)
	}
}

func TestUnconfirmedNegativeCheckSettlesAndAllowsOneRetry(t *testing.T) {
	run := "run_multisite_unconfirmed_checked"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopPublishUseSite(run, "csdn")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.Title = "csdn", browser.PublishSubmitted, "WeGen2"
	})
	if r.settled() {
		t.Fatal("unconfirmed submit settled before any list check")
	}
	if desktopPublishListMayResolve(r, map[string]any{"retry_unconfirmed": true}) {
		t.Fatal("retry allowed before a negative post-list check")
	}
	desktopRecordMarkUnconfirmedListChecked(scope, "another title")
	r, _ = desktopPublishRecordOf(run)
	if r.UnconfirmedListChecked {
		t.Fatal("a check for another title marked this submit")
	}
	desktopRecordMarkUnconfirmedListChecked(scope, "WeGen2")
	r, _ = desktopPublishRecordOf(run)
	if !r.UnconfirmedListChecked || !r.settled() {
		t.Fatalf("negative list check did not close the unconfirmed site: %+v", r)
	}
	if desktopPublishListMayResolve(r, map[string]any{"retry_unconfirmed": true, "title": "renamed post"}) {
		t.Fatal("a negative check for one title authorized a renamed retry")
	}
	if !desktopPublishListMayResolve(r, map[string]any{"retry_unconfirmed": true}) {
		t.Fatal("retry refused after a negative post-list check")
	}
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.UnconfirmedListChecked = false
	})
	r, _ = desktopPublishRecordOf(run)
	if desktopPublishListMayResolve(r, map[string]any{"retry_unconfirmed": true}) {
		t.Fatal("retry flag was not one-shot")
	}
}

func TestMultiSiteDraftURLSelectsParkedSite(t *testing.T) {
	run := "run_multisite_draft_target"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	defer desktopPublishRunTake(run)

	desktopPublishUseSite(run, "csdn")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.URL, r.Title = "csdn", browser.PublishLive, "https://blog.csdn.net/x/article/details/1", "WeGen2"
	})
	_ = desktopPublishStepText(scope, r)
	base := desktopTaskSpecBase(run)
	cur := desktopTaskSpecFor(run)
	if cur.Site == "csdn" {
		t.Fatalf("test setup did not park csdn: %+v", cur)
	}
	got := desktopPublishTarget(run, base, cur, "https://editor.csdn.net/md/?articleId=171831852", "https://creator.xiaohongshu.com/publish/publish")
	if got.Site != "csdn" {
		t.Fatalf("explicit csdn draft target = %q", got.Site)
	}
}

func TestPublishRejectsCrossSiteDraftAndCorrectsPostTemplate(t *testing.T) {
	csdn := browser.ProfileForURL("https://editor.csdn.net/md/")
	if csdn == nil {
		t.Fatal("csdn profile missing")
	}
	err := desktopPublishSiteConsistency(csdn, browser.PublishSpec{
		EditorURL: "https://editor.csdn.net/md/",
		DraftURL:  "https://creator.xiaohongshu.com/publish/publish?x=1",
	})
	if err == nil || !strings.Contains(err.Error(), "Nothing was filled or posted") {
		t.Fatalf("cross-site draft accepted: %v", err)
	}
	spec := browser.PublishSpec{PostURL: "https://www.xiaohongshu.com/explore/{id}"}
	desktopPublishEnforcePostURLSite(csdn, &spec)
	if spec.PostURL != csdn.PostURL {
		t.Fatalf("cross-site post template kept: %q", spec.PostURL)
	}
	xhs := browser.ProfileForURL("https://creator.xiaohongshu.com/publish/publish")
	spec = browser.PublishSpec{PostURL: csdn.PostURL}
	desktopPublishEnforcePostURLSite(xhs, &spec)
	if spec.PostURL != xhs.PostURL {
		t.Fatalf("public-host cross-site template kept: %q", spec.PostURL)
	}
}

func TestMultiSiteReplyNamesMissingSite(t *testing.T) {
	run := "run_multisite_missing"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	desktopPublishUseSite(run, "csdn")
	r := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State, r.URL = "csdn", browser.PublishLive, "https://blog.csdn.net/x/article/details/1"
	})
	desktopPublishStepText(scope, r)
	got := desktopReplyWithLink(run, "知乎要登录，停住了。")
	if !strings.Contains(got, "CSDN：已发布") || !strings.Contains(got, "知乎：没发出去") || !strings.Contains(got, "知乎要登录") {
		t.Fatalf("reply: %s", got)
	}
}

func TestReplyWithoutARecordDropsTheEditorLink(t *testing.T) {
	got := desktopReplyWithLink("run-no-record", "已发布\n链接：https://editor.csdn.net/md/")
	if strings.Contains(got, "editor.csdn.net") || strings.Contains(got, "已发布") {
		t.Fatalf("editor link kept: %s", got)
	}
	if got := desktopReplyWithLink("run-no-record", "知乎要登录，停住了。"); got != "知乎要登录，停住了。" {
		t.Fatalf("explanation changed: %s", got)
	}
	login := "要登录才能发，打开 https://passport.csdn.net/login"
	if got := desktopReplyWithLink("run-no-record", login); got != login {
		t.Fatalf("login link dropped: %s", got)
	}
	if got := desktopReplyWithLink("run-no-record", "已发布\n链接：https://zhuanlan.zhihu.com/p/2097265154266227495"); !strings.Contains(got, "/p/2097265154266227495") {
		t.Fatalf("public link dropped: %s", got)
	}
}

func TestMultiSiteReplyDropsTheEditorLink(t *testing.T) {
	run := "run_multisite_editor"
	scope := agentruntime.Scope{RunID: run}
	desktopNoteTaskSpec(run, multiSiteReq)
	defer desktopTaskSpecs.Delete(run)
	desktopPublishUseSite(run, "csdn")
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Site, r.State = "csdn", browser.PublishDraftOnly
	})
	got := desktopReplyWithLink(run, "已发布\n链接：https://editor.csdn.net/md/\n知乎要登录。")
	if strings.Contains(got, "editor.csdn.net") || strings.Contains(got, "已发布") {
		t.Fatalf("editor link kept: %s", got)
	}
	if !strings.Contains(got, "CSDN：还在编辑器里") || !strings.Contains(got, "知乎要登录") {
		t.Fatalf("reply: %s", got)
	}
}
