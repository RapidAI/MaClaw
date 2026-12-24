package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// desktopPublishUsableDraft reports whether rawURL is a real editor draft
// worth resuming (never a post-list verify page or a redirected alternate
// editor whose selectors the profile does not support).
func desktopPublishUsableDraft(rawURL, verifyURL string, prof *browser.SiteProfile) bool {
	u := strings.TrimSpace(rawURL)
	if u == "" {
		return false
	}
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		if i := strings.IndexAny(s, "?#"); i >= 0 {
			s = s[:i]
		}
		return strings.TrimRight(strings.ToLower(s), "/")
	}
	nu := norm(u)
	if verifyURL != "" && nu == norm(verifyURL) {
		return false
	}
	if prof != nil {
		if prof.VerifyURL != "" && nu == norm(prof.VerifyURL) {
			return false
		}
		for _, pat := range prof.EditorRedirects {
			if re, err := regexp.Compile(pat); err == nil && re.MatchString(u) {
				return false
			}
		}
	}
	return true
}

// desktopPublishLatestDraft is the newest recorded draft worth resuming.
// The record appends drafts in the order attempts left them.
func desktopPublishLatestDraft(drafts []string) string {
	return desktopPublishLatestUsableDraft(drafts, "", nil)
}

func desktopPublishLatestUsableDraft(drafts []string, verifyURL string, prof *browser.SiteProfile) string {
	for i := len(drafts) - 1; i >= 0; i-- {
		if d := strings.TrimSpace(drafts[i]); d != "" && desktopPublishUsableDraft(d, verifyURL, prof) {
			return d
		}
	}
	return ""
}

func desktopStrList(args map[string]any, key string) []string {
	var out []string
	switch v := args[key].(type) {
	case []any:
		for _, x := range v {
			if s, ok := x.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
	case []string:
		out = v
	case string:
		if strings.TrimSpace(v) != "" {
			out = []string{strings.TrimSpace(v)}
		}
	}
	return out
}

// desktopPublish runs the generic publish pipeline in one call and records
// its outcome in the run's publish record. A run whose record shows the
// submit already went out gets that record back instead of a second post.
func desktopPublish(scope agentruntime.Scope, session *browser.BrowserAgentSession, args map[string]any) (string, error) {
	spec := browser.PublishSpec{
		Files:          desktopUploadFiles(args),
		UploadSelector: desktopArg(args, "upload_selector"),
		UploadTrigger:  desktopArg(args, "upload_trigger"),
		ItemID:         desktopArg(args, "item_id"),
		Title:          desktopArg(args, "title"),
		TitleSelector:  desktopArg(args, "title_selector"),
		Body:           desktopArg(args, "body"),
		BodySelector:   desktopArg(args, "body_selector"),
		Summary:        desktopArg(args, "summary"),
		SubmitTexts:    desktopStrList(args, "submit_texts"),
		ConfirmTexts:   desktopStrList(args, "confirm_texts"),
		VerifyURL:      desktopArg(args, "verify_url"),
		EditURL:        desktopArg(args, "edit_url"),
		DraftURL:       desktopArg(args, "draft_url"),
		VerifyAPI:      desktopArg(args, "verify_api"),
		Tags:           desktopStrList(args, "tags"),
		Category:       desktopArg(args, "category"),
		StepBudget:     30 * time.Second,
		// The pipeline owns the time: it ends with its own report before
		// the hard step limit (ZN-21 was cut off at 300s mid-read-back).
		Deadline: time.Now().Add(desktopStepTimeout("publish") - 30*time.Second),
	}
	if err := desktopPublishApplyStrategy(args, &spec); err != nil {
		return "", err
	}
	ts := desktopTaskSpecFor(scope.RunID)
	// A request naming several sites: the call is for the requested site its
	// explicit editor/draft is on, else the next one not done yet. A draft URL
	// is a deliberate continuation even when that site's record was parked;
	// the open page alone is not, because it is often the previous site's tab.
	if base := desktopTaskSpecBase(scope.RunID); len(base.Sites) > 1 {
		targetURL := desktopArg(args, "editor_url")
		if targetURL == "" {
			targetURL = desktopArg(args, "draft_url")
		}
		if targetURL == "" && desktopArgBool(args, "reuse_draft") {
			targetURL = session.CurrentURL()
		}
		ts = desktopPublishTarget(scope.RunID, base, ts, targetURL, session.CurrentURL())
		desktopPublishUseSite(scope.RunID, ts.Site)
	}
	spec.EditorURL = desktopArg(args, "editor_url")
	if spec.EditorURL == "" {
		spec.EditorURL = ts.EditorURL
	}
	if spec.VerifyURL == "" {
		spec.VerifyURL = ts.VerifyURL
	}
	if spec.EditURL == "" {
		spec.EditURL = ts.EditURL
	}
	prof := ts.Profile
	if prof == nil {
		prof = desktopProfileForLink(spec.EditorURL)
	}
	if prof == nil {
		prof = desktopProfileForLink(session.CurrentURL())
	}
	// The task's target site chooses the experience and the per-site publish
	// record. Switching the active record by resolved site (even on continuation
	// turns where TaskSpec did not re-list all sites) prevents Site A's drafts
	// or PlannedImages from leaking into Site B.
	site := ""
	if prof != nil {
		site = prof.ID
	}
	if site == "" {
		site = siteExpKey(spec.EditorURL)
	}
	if site == "" {
		site = siteExpKey(session.CurrentURL())
	}
	if site != "" {
		desktopPublishUseSite(scope.RunID, site)
	}
	// A new post opens a fresh editor. A retry in the same run resumes the
	// newest draft its earlier publish call left instead of opening another
	// editor; a draft the person asked to continue can be named explicitly
	// with draft_url (or reuse_draft=true when the tab already shows it).
	if rec, ok := desktopPublishRecordOf(scope.RunID); ok && (rec.Site == "" || site == "" || strings.EqualFold(rec.Site, site)) {
		spec.OwnDrafts = append([]string(nil), rec.Drafts...)
		if spec.DraftURL == "" {
			spec.DraftURL = desktopPublishLatestUsableDraft(spec.OwnDrafts, spec.VerifyURL, prof)
		}
	}
	spec.ReuseDraft = desktopArgBool(args, "reuse_draft") || spec.DraftURL != ""
	if err := desktopPublishSiteConsistency(prof, spec); err != nil {
		return "", err
	}
	// For a new post on a profiled site, always use the profile's canonical
	// EditorURL instead of a model-guessed alternate URL on the same site
	// (e.g. mp.csdn.net/mp_blog/creation/editor instead of editor.csdn.net/md/,
	// or a creator homepage): the profile's BodyKind, selectors, and image
	// mode are verified for its canonical editor.
	if prof != nil && prof.EditorURL != "" && !spec.ReuseDraft {
		if spec.EditorURL == "" {
			spec.EditorURL = prof.EditorURL
		} else if ep := desktopProfileForLink(spec.EditorURL); ep != nil && strings.EqualFold(ep.ID, prof.ID) && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(spec.EditorURL)), strings.ToLower(strings.TrimSpace(prof.EditorURL))) {
			spec.EditorURL = prof.EditorURL
		}
	}
	exp := siteExpLoad(site)
	// The site's verified experience first; the profile fills what it lacks.
	expUsed := siteExpApply(exp, &spec)
	prof.Apply(&spec)
	// Learned experience has dropped CSDN's post_url, user_cookie and the
	// success_url capture, and a model verify_url of https://blog.csdn.net/
	// replaced the account's article list. The embedded profile wins those
	// back so the public link can be built.
	browser.RestorePublishIdentity(prof, &spec)
	desktopPublishEnforcePostURLSite(prof, &spec)
	if desktopArgBool(args, "explore") {
		probe, perr := browser.ExplorePublish(session.PublishDriver(), spec)
		if exp != nil {
			probe["experience"] = fmt.Sprintf("v%d %s %s", exp.Version, exp.Source, exp.Status)
		}
		b, _ := json.Marshal(probe)
		return "publish explore (read-only, nothing written): " + string(b), perr
	}
	if spec.Title == "" && spec.Body == "" {
		return "", fmt.Errorf("publish needs title and/or body")
	}
	if ts.RequireImages && len(spec.Files) == 0 && !desktopArgBool(args, "explore") && !desktopArgBool(args, "check_posted") {
		return "", fmt.Errorf("publish refused: the task asks for a 图文/配图 post but this call has no files= picture(s); pass the prepared local image files and put [[img:N]] anchors in the body (nothing was filled or posted)")
	}
	// A placeholder is not content: "…" or 正文 posted as the article went
	// out as an empty post (run_6fa834e0, CSDN). Refuse before anything is
	// filled.
	if desktopPlaceholderText(spec.Title) || desktopPlaceholderText(spec.Body) {
		return "", fmt.Errorf("publish refused: title or body is a placeholder (%q / %q); pass the full finished title and body text (nothing was filled or posted)", desktopRuneHead(spec.Title, 20), desktopRuneHead(spec.Body, 20))
	}
	if r, ok := desktopPublishRecordOf(scope.RunID); ok && r.posted() && !desktopPublishListMayResolve(r, args) {
		text := desktopPublishStepText(scope, r)
		// Already on the site with pictures missing: do not post again,
		// and do not report the repeat as a success.
		if r.State == browser.PublishLiveIncomplete {
			return "", fmt.Errorf("%s", text)
		}
		return text, nil
	}
	if out, done, err := desktopPublishLedgerGuard(scope, session, spec, args); done {
		return out, err
	}
	if strings.TrimSpace(spec.Body) == "" && len(spec.Files) == 0 && spec.TrialPictures <= 0 {
		return "", fmt.Errorf("publish not started: no body and no picture files were passed, so there is nothing to post; prepare the full body and pictures first (nothing was filled or posted)")
	}
	// An image-first site (xiaohongshu: the note IS its pictures) can never
	// publish without them. Refuse before the pipeline waits twenty seconds
	// for a title field that only exists after the first upload, and name
	// the way out. A draft the run already filled may hold the pictures
	// inside it; continuing that draft is not a fileless post.
	if spec.ImageMode == "gallery" && len(spec.Files) == 0 && spec.TrialPictures <= 0 && !spec.ReuseDraft {
		return "", fmt.Errorf("publish refused: this site publishes image notes — the pictures are required and a text-only post cannot exist here; pass the picture files in publish(files=[...]) in the order they should appear (the first becomes the cover). Nothing was filled or posted")
	}
	if spec.TrialPictures <= 0 {
		if why := browser.PlaceholderTitleProblem(spec.Title); why != "" {
			return "", fmt.Errorf("publish not started: %s (nothing was filled or posted)", why)
		}
	}
	// The pictures a site planned stay planned: a retry on the SAME site that
	// passes fewer files would publish without them (BILI-cv53625427 dropped
	// all three on its third call and passed read-back). Different sites in a
	// multi-site run may legitimately carry different picture counts.
	if r, ok := desktopPublishRecordOf(scope.RunID); ok && (r.Site == "" || site == "" || strings.EqualFold(r.Site, site)) && r.PlannedImages > len(spec.Files) {
		return "", fmt.Errorf("publish refused: an earlier publish call in this run planned %d picture(s) and this one passes %d; pass every planned picture file again (nothing was filled or posted)", r.PlannedImages, len(spec.Files))
	}
	spec.MinImages = len(spec.Files)
	if len(spec.Files) > 0 {
		if missing := desktopPublishMissingFiles(scope, spec.Files); len(missing) > 0 {
			return "", fmt.Errorf("publish refused: %d picture file(s) do not exist on the desktop: %s — prepare them with bash/file_write in this run's scratch folder first (nothing was filled or posted)", len(missing), strings.Join(missing, ", "))
		}
		session.Policy.AllowUpload = true
	}
	if desktopArgBool(args, "retry_unconfirmed") {
		desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
			r.UnconfirmedListChecked = false
		})
	}
	// The browser reads the picture files through the picker inside its own
	// desktop. On a container/remote desktop that filesystem is not this
	// process's: host-side stat/decode would refuse every real file
	// (bot_09cb98669853b948 2026-12-05). Existence inside the container is
	// the probe above; corruption surfaces at the upload.
	if desktopHubClientFromEnv() != nil {
		spec.RemoteFiles = true
	}
	return desktopPublishExecute(scope, spec, site, expUsed, func(spec browser.PublishSpec) (*browser.PublishReport, error) {
		return browser.RunPublish(session.PublishDriver(), spec)
	})
}

// desktopPublishMissingFiles lists passed files absent from the desktop. A
// missing file only fails inside the site's upload POST
// (net::ERR_FILE_NOT_FOUND, run cba66a1f) because DOM.setFileInputFiles
// takes it silently; checking first turns a frozen upload into guidance.
// The desktop is awake while a publish runs, so bash lands in the browser's
// own container — the same filesystem the upload will read. A failed check
// never blocks the publish.
var desktopPublishFilesProbe = desktopContainerBash

var desktopPublishMissingFiles = func(scope agentruntime.Scope, files []string) []string {
	var b strings.Builder
	b.WriteString("for f in")
	for _, f := range files {
		b.WriteString(" " + desktopShellQuote(f))
	}
	b.WriteString(`; do [ -f "$f" ] || echo "MISSING:$f"; done; true`)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := desktopPublishFilesProbe(ctx, scope, b.String())
	if err != nil && !strings.Contains(out, "MISSING:") {
		return nil
	}
	var missing []string
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "MISSING:") {
			missing = append(missing, strings.TrimPrefix(ln, "MISSING:"))
		}
	}
	return missing
}

// desktopPublishExecute runs the pipeline as one attempt of its recovery
// goal: the goal is acquired first (refused: nothing is filled), held until
// the pipeline's own end and released with its measured result.
func desktopPublishExecute(scope agentruntime.Scope, spec browser.PublishSpec, site string, expUsed bool, run func(browser.PublishSpec) (*browser.PublishReport, error)) (string, error) {
	recAtt, err := desktopRecoveryStartPublish(scope, &spec)
	if err != nil {
		return "", err
	}
	defer desktopRecoveryAbortPublish(scope, recAtt) // only if never finished (panic)
	rep, err := run(spec)
	return desktopPublishFinish(scope, spec, site, expUsed, rep, err)
}

// desktopPublishFinish records a finished pipeline run: the recovery facts,
// the run's publish record and the site experience. A trial (trial_pictures)
// is a test, not an outcome: it records neither, and never counts as posted.
func desktopPublishFinish(scope agentruntime.Scope, spec browser.PublishSpec, site string, expUsed bool, rep *browser.PublishReport, err error) (string, error) {
	desktopRecoveryFinishPublish(scope, rep, err)
	if spec.TrialPictures > 0 {
		out := ""
		if rep != nil {
			out = rep.String()
		}
		if err != nil {
			return "", fmt.Errorf("%s\n%s\ntrial: nothing was submitted", err.Error(), out)
		}
		return out + "\ntrial: nothing was submitted; the editor holds the trial text and pictures until the real publish refills it", nil
	}
	rec := desktopRecordPublish(scope, spec, rep, err)
	siteExpRecord(scope, site, expUsed, spec, rep, err)
	out := ""
	if rep != nil {
		out = rep.String()
		if rep.State == browser.PublishLive {
			siteExpClearBlocks(scope, site)
		}
	}
	if !rec.posted() {
		if bt := siteExpBlockText(siteExpBlocks(scope, site)); bt != "" {
			out += "\n" + bt
		}
	}
	if rec.State == browser.PublishLiveIncomplete {
		// The post is on the site and pictures are missing. That is a
		// failure the bot and the person must see, not a successful step
		// whose only trace is a log line.
		if err == nil {
			err = fmt.Errorf("published but incomplete")
		}
		if rec.Missing != "" && !strings.Contains(err.Error(), rec.Missing) {
			err = fmt.Errorf("%w: %s", err, rec.Missing)
		}
		return "", fmt.Errorf("%s\n%s\n%s", err.Error(), out, desktopPublishStepText(scope, rec))
	}
	if rec.posted() {
		return out + "\n" + desktopPublishStepText(scope, rec), nil
	}
	if err == nil {
		err = fmt.Errorf("publish ended without a result")
	}
	return "", fmt.Errorf("%s\n%s\n%s", err.Error(), out, desktopPublishStepText(scope, rec))
}

// desktopPublishSiteConsistency refuses the one input mix the pipeline can
// never execute safely: URLs of one known site driven with another site's
// selectors and success identity. Unknown sites stay generic; only a proven
// cross-site mix is blocked, before anything is filled.
func desktopPublishSiteConsistency(prof *browser.SiteProfile, spec browser.PublishSpec) error {
	if prof == nil {
		return nil
	}
	for _, part := range []struct {
		name string
		url  string
	}{
		{"editor_url", spec.EditorURL},
		{"draft_url", spec.DraftURL},
		{"verify_url", spec.VerifyURL},
		{"edit_url", spec.EditURL},
	} {
		u := strings.TrimSpace(part.url)
		if u == "" || strings.Contains(u, "{url}") {
			continue
		}
		p := desktopProfileForLink(u)
		if p == nil || p.ID == prof.ID {
			continue
		}
		return fmt.Errorf("publish refused: %s belongs to %s but this publish is for %s; mixing sites can fill the wrong editor or invent a wrong public link. Continue that draft as a %s publish, or omit it and publish on %s. Nothing was filled or posted", part.name, desktopSiteName(p), desktopSiteName(prof), desktopSiteName(p), desktopSiteName(prof))
	}
	return nil
}

// desktopPublishEnforcePostURLSite keeps the public-link template on the
// target site. A learned record or a stale multi-site spec must never turn
// one site's numeric post id into another site's article URL.
func desktopPublishEnforcePostURLSite(prof *browser.SiteProfile, spec *browser.PublishSpec) {
	if prof == nil || spec == nil || spec.PostURL == "" || prof.PostURL == "" {
		return
	}
	if p := desktopProfileForLink(spec.PostURL); p != nil && p.ID != prof.ID {
		spec.PostURL = prof.PostURL
		return
	}
	// A public article host is not always in the profile's editor host list
	// (blog.csdn.net is not), so profile matching alone cannot recognize
	// every foreign template. Two different {id} template hosts can never be
	// the same public post shape.
	if strings.Contains(spec.PostURL, "{id}") && strings.Contains(prof.PostURL, "{id}") && desktopRegistrableHost(spec.PostURL) != desktopRegistrableHost(prof.PostURL) {
		spec.PostURL = prof.PostURL
	}
}

// desktopPublishTarget picks the requested site a publish call is for.
func desktopPublishTarget(runID string, base, cur desktopTaskSpec, editorURL, pageURL string) desktopTaskSpec {
	if p := browser.ProfileForURL(editorURL); p != nil && base.site(p.ID) != nil {
		return base.withSite(base.site(p.ID))
	}
	if p := browser.ProfileForURL(pageURL); p != nil {
		for _, q := range desktopTaskSitesPending(runID) {
			if q.ID == p.ID {
				return base.withSite(q)
			}
		}
	}
	return cur
}

// desktopPublishStepText is the record's text, or — when the record's site
// is settled and the request names sites still to do — the next-site step;
// the record is set aside so the next site starts fresh.
func desktopPublishStepText(scope agentruntime.Scope, r desktopPublishRecord) string {
	if !r.settled() {
		if r.State == browser.PublishSubmitted && len(desktopTaskSpecBase(scope.RunID).Sites) > 1 {
			return desktopPublishUnconfirmedMultiText(r)
		}
		return desktopPublishRecordText(r)
	}
	pend := desktopTaskSitesPending(scope.RunID)
	if len(pend) == 0 {
		return desktopPublishRecordText(r)
	}
	desktopPublishParkCurrent(scope.RunID)
	desktopProgressNextSite(scope)
	return desktopPublishNextSiteText(r, pend)
}

// desktopPostURLFor builds a listed post's public URL from its id through
// the profile of the site the list is on (site data, not code). user fills
// a {user} template; "" leaves those templates unresolved.
func desktopPostURLTemplate(spec browser.PublishSpec) string {
	p := browser.ProfileForURL(spec.VerifyURL)
	if p == nil {
		p = browser.ProfileForURL(spec.EditorURL)
	}
	if p != nil && p.PostURL != "" {
		return p.PostURL
	}
	return spec.PostURL
}

func desktopPostURLFor(spec browser.PublishSpec, id, user string) string {
	return browser.PostURLFrom(desktopPostURLTemplate(spec), id, user)
}

// desktopPublishListMayResolve: an unconfirmed submit still has to be
// looked up. check_posted is that lookup. Returning the stored
// "没能确认" here skips the post list, which is the only proof.
func desktopPublishListMayResolve(r desktopPublishRecord, args map[string]any) bool {
	if r.State != browser.PublishSubmitted {
		return false
	}
	if desktopArgBool(args, "check_posted") {
		return true
	}
	// A retry is not the model's bare preference: the mechanical precondition
	// is a completed negative post-list check for the same title. The flag is
	// consumed before the attempt, so every further retry needs a fresh
	// read-only check.
	if !desktopArgBool(args, "retry_unconfirmed") || !r.UnconfirmedListChecked {
		return false
	}
	if title := desktopArg(args, "title"); title != "" && r.Title != "" && !desktopSameTitle(r.Title, title) {
		return false
	}
	return true
}

func desktopArgBool(args map[string]any, key string) bool {
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	}
	return false
}

var desktopPlaceholderWords = map[string]bool{
	"正文": true, "内容": true, "标题": true, "文章": true, "文章内容": true, "正文内容": true,
	"待补充": true, "待填写": true, "占位": true, "略": true, "同上": true, "见上": true, "此处填写正文": true,
	"body": true, "title": true, "content": true, "todo": true, "tbd": true, "placeholder": true, "text": true, "xxx": true,
}

// desktopPlaceholderText: a non-empty value that is only dots, ellipses,
// brackets, or a stand-in word. Empty is not a placeholder (title or body
// alone is allowed).
func desktopPlaceholderText(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	core := strings.Trim(s, " \t\r\n.。…·-_*#<>[]()（）【】{}\"'“”‘’《》")
	if core == "" {
		return true
	}
	return desktopPlaceholderWords[strings.ToLower(core)]
}

func desktopRuneHead(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}
