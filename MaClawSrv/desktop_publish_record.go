package main

import (
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// desktopPublishRecord is the single source of truth for "did this run
// publish, where, and is it complete". Only action=publish (and a run's own
// verified result page) writes it; the coach, the guards, a repeated publish
// call and the reply all read it instead of parsing result or error text.
type desktopPublishRecord struct {
	// Site: the profile id the record is for. A request naming several
	// sites keeps one record per site (see desktopPublishUseSite).
	Site    string               `json:"site,omitempty"`
	State   browser.PublishState `json:"state"`
	URL     string               `json:"url,omitempty"`
	PostID  string               `json:"post_id,omitempty"`
	Missing string               `json:"missing,omitempty"`
	Title   string               `json:"title,omitempty"`
	Calls   int                  `json:"calls"`
	// PlannedImages: the most picture files any publish call of the run
	// passed; later calls may not pass fewer.
	PlannedImages int `json:"planned_images,omitempty"`
	// Evidence: what proved the post (response, redirect, list_api, list).
	Evidence string `json:"evidence,omitempty"`
	// Notice: a blocking notice the page showed.
	Notice string `json:"notice,omitempty"`
	// Reported: the person was told about this post. The publish line is
	// used once, but the record stays: a run that was interrupted and then
	// continued must still know what it published (Bot 5, 2026-12-06).
	Reported bool `json:"reported,omitempty"`
	// Pending: the site says the post is under review (审核中).
	Pending string `json:"pending,omitempty"`
	// Errors and NetLog: the last calls' errors and the page's writes,
	// truncated, kept so a failed publish can be diagnosed afterwards.
	// Drafts: editor pages this run's calls ended on (their own drafts).
	// UnconfirmedListChecked: a read-only post-list check for this submit
	// finished and did not find the post. The state stays submitted_unconfirmed
	// (the truth is still not "published"), but a multi-site run may leave the
	// site, and one explicit retry_unconfirmed attempt becomes permissible.
	UnconfirmedListChecked bool `json:"unconfirmed_list_checked,omitempty"`
	// Earlier: an earlier run of the same request published this site.
	Earlier bool     `json:"earlier,omitempty"`
	Drafts  []string `json:"drafts,omitempty"`
	// DraftIdentity is the editor or article URL later publishes of this
	// task and site open. Orphans are other drafts this run opened.
	DraftIdentity string    `json:"draft_identity,omitempty"`
	Orphans       []string  `json:"orphans,omitempty"`
	Errors        []string  `json:"errors,omitempty"`
	NetLog        []string  `json:"net_log,omitempty"`
	Updated       time.Time `json:"updated"`
}

// Limits for the diagnostics kept in a record.
const (
	desktopRecordErrMax    = 3
	desktopRecordErrRunes  = 600
	desktopRecordNetLogMax = 40
)

// posted: the submit went out (live, live but incomplete, or unconfirmed).
// A draft_only run saved a draft and posted nothing.
func (r desktopPublishRecord) posted() bool {
	return r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete || r.State == browser.PublishSubmitted
}

// settled: nothing more to do on this record's site — the post is known to
// be live (complete or incomplete), or the page shows a blocking notice only
// the person can clear. submitted_unconfirmed is deliberately not settled:
// it must not make a multi-site run advance as if the site were done; the
// post list or the result page still has to prove it.
func (r desktopPublishRecord) settled() bool {
	if r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete {
		return true
	}
	if r.State == browser.PublishSubmitted {
		// A negative post-list read does not make the post published; it does
		// close the mechanical question "may the rest of the task proceed".
		return r.UnconfirmedListChecked
	}
	return r.State == browser.PublishNotSubmitted && r.Notice != ""
}

var (
	desktopPublishRecordsMu sync.Mutex
	desktopPublishRecords   = map[string]*desktopPublishRecord{} // run id -> current site's record
	// desktopPublishDone: the records of the other sites a multi-site run
	// already worked on (run id -> records), guarded by the same lock.
	desktopPublishDone = map[string][]desktopPublishRecord{}
)

// desktopPublishUseSite makes site the run's current record: the current
// one of another site is kept aside, and an earlier record of this site
// comes back. A single-site run never switches.
func desktopPublishUseSite(runID, site string) {
	if runID == "" || site == "" {
		return
	}
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	cur := desktopPublishRecords[runID]
	if cur != nil && (cur.Site == site || cur.Site == "") {
		cur.Site = site
		return
	}
	done := desktopPublishDone[runID]
	var back *desktopPublishRecord
	for i := range done {
		if done[i].Site == site {
			c := done[i]
			back = &c
			done = append(done[:i:i], done[i+1:]...)
			break
		}
	}
	if cur != nil {
		done = append(done, *cur)
	}
	if len(done) > 0 {
		desktopPublishDone[runID] = done
	} else {
		delete(desktopPublishDone, runID)
	}
	if back != nil {
		desktopPublishRecords[runID] = back
	} else {
		delete(desktopPublishRecords, runID)
	}
}

// desktopPublishParkCurrent sets the current record aside (its site is
// settled and the run goes on to the next requested site): the run then has
// no current record, so the guards and the phase plan treat the next site
// as a fresh publish.
func desktopPublishParkCurrent(runID string) {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	if r := desktopPublishRecords[runID]; r != nil {
		desktopPublishDone[runID] = append(desktopPublishDone[runID], *r)
		delete(desktopPublishRecords, runID)
	}
}

// desktopPublishRunRecords: every record of the run, the earlier sites'
// first and the current one last.
func desktopPublishRunRecords(runID string) []desktopPublishRecord {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	out := append([]desktopPublishRecord(nil), desktopPublishDone[runID]...)
	if r := desktopPublishRecords[runID]; r != nil {
		out = append(out, *r)
	}
	return out
}

// desktopPublishRunTake returns every record of the run and forgets them.
func desktopPublishRunTake(runID string) []desktopPublishRecord {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	out := append([]desktopPublishRecord(nil), desktopPublishDone[runID]...)
	if r := desktopPublishRecords[runID]; r != nil {
		out = append(out, *r)
	}
	delete(desktopPublishDone, runID)
	delete(desktopPublishRecords, runID)
	return out
}

// desktopPublishMarkReported remembers that the person was told about the
// run's posts. The publish line is used once; the records stay, so a run
// that was interrupted and then continued still knows what it published.
//
// Taking the records away here lost that state: the phase fell back to
// "research", action=finish was refused, and the bot kept re-reading the
// same page until the drift guard ended the turn (Bot 5, 2026-12-06).
func desktopPublishMarkReported(runID string) {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	done := desktopPublishDone[runID]
	for i := range done {
		done[i].Reported = true
	}
	if r := desktopPublishRecords[runID]; r != nil {
		r.Reported = true
	}
}

// desktopRecordAlreadyPosted marks the site's record as the post the task
// ledger already holds: the article is up, so the run reports the link
// instead of posting it again. Without this the run's phase stayed
// "compose", action=finish stayed illegal, and the bot kept re-reading
// the page it had already read (Bot 5's resumed run, 2026-12-06 17:11).
func desktopRecordAlreadyPosted(scope agentruntime.Scope, e desktopLedgerEntry) {
	if e.URL == "" {
		return
	}
	site := ""
	if p := desktopProfileForLink(e.URL); p != nil {
		site = p.ID
	}
	if site == "" {
		if p := desktopProfileForLink("https://" + e.Host); p != nil {
			site = p.ID
		}
	}
	if site == "" {
		return
	}
	desktopPublishUseSite(scope.RunID, site)
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		if r.Site == "" {
			r.Site = site
		}
		r.State = browser.PublishLive
		r.URL = e.URL
		if e.Title != "" {
			r.Title = e.Title
		}
		r.Evidence = "task_ledger"
		// The person has not heard about this post yet.
		r.Reported = false
	})
}

// desktopLedgerPostRecords: the posts of a run as publish records, read
// from the durable ledger. The ledger outlives the run's in-memory
// records, so this is what a receipt can still say after the run was
// interrupted and its records were lost.
func desktopLedgerPostRecords(base desktopTaskSpec, entries []desktopLedgerEntry, runID string) []desktopPublishRecord {
	byHost := map[string]desktopLedgerEntry{}
	var posts []desktopLedgerEntry
	for _, e := range entries {
		if e.Kind != "posted" || e.URL == "" {
			continue
		}
		// An unconfirmed submit is not "sent": reporting it as published
		// is how a run told the person a post was out when it was not.
		if e.Detail == "submitted_unconfirmed" {
			continue
		}
		if runID != "" && e.Run != runID {
			continue
		}
		byHost[e.Host] = e
		posts = append(posts, e)
	}
	var out []desktopPublishRecord
	for _, p := range base.Sites {
		e, ok := byHost[desktopLedgerHost(p.EditorURL)]
		if !ok {
			// The article host is often not the editor host
			// (blog.csdn.net, editor.csdn.net), so the site of the
			// article decides. The ledger order keeps the answer stable.
			for _, le := range posts {
				if prof := desktopProfileForLink(le.URL); prof != nil && prof.ID == p.ID {
					e, ok = le, true
					break
				}
			}
		}
		if !ok {
			continue
		}
		out = append(out, desktopPublishRecord{
			Site:     p.ID,
			State:    browser.PublishLive,
			URL:      e.URL,
			Title:    e.Title,
			Evidence: "task_ledger",
		})
	}
	return out
}

// desktopPublishRunPostRecords: what the run published, from its own
// records first and from the durable ledger after them. The ledger is the
// fallback because a receipt is written after the run's records were
// taken.
func desktopPublishRunPostRecords(runID, key string) []desktopPublishRecord {
	recs := desktopPublishRunRecords(runID)
	if len(recs) > 0 {
		return recs
	}
	base := desktopTaskSpecBase(runID)
	if len(base.Sites) == 0 {
		return nil
	}
	return desktopLedgerPostRecords(base, desktopLedgerEntries(key), runID)
}

// desktopPublishRecordsReported reports that every record was already
// reported to the person.
func desktopPublishRecordsReported(recs []desktopPublishRecord) bool {
	if len(recs) == 0 {
		return false
	}
	for _, r := range recs {
		if !r.Reported {
			return false
		}
	}
	return true
}

// desktopPublishRecordOf returns a copy of the run's record (ok=false: none).
func desktopPublishRecordOf(runID string) (desktopPublishRecord, bool) {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	r, ok := desktopPublishRecords[runID]
	if !ok {
		return desktopPublishRecord{}, false
	}
	return *r, true
}

// desktopPublishRecordTake returns the record and forgets it (turn end).
func desktopPublishRecordTake(runID string) (desktopPublishRecord, bool) {
	desktopPublishRecordsMu.Lock()
	defer desktopPublishRecordsMu.Unlock()
	r, ok := desktopPublishRecords[runID]
	if !ok {
		return desktopPublishRecord{}, false
	}
	delete(desktopPublishRecords, runID)
	delete(desktopPublishDone, runID)
	return *r, true
}

func desktopPublishRecordUpdate(scope agentruntime.Scope, fn func(r *desktopPublishRecord)) desktopPublishRecord {
	if scope.RunID == "" {
		r := desktopPublishRecord{}
		fn(&r)
		return r
	}
	desktopPublishRecordsMu.Lock()
	r, ok := desktopPublishRecords[scope.RunID]
	if !ok {
		r = &desktopPublishRecord{}
		desktopPublishRecords[scope.RunID] = r
	}
	fn(r)
	r.Updated = time.Now()
	out := *r
	desktopPublishRecordsMu.Unlock()
	desktopEmit(scope, desktopEvent{Event: "publish_record", Action: "publish", Result: string(out.State), Reason: strings.TrimSpace(out.URL + " " + out.PostID + " " + out.Missing)})
	return out
}

// desktopRecordPublish stores what a publish run observed. A link the site
// lists only by id becomes the public post link when site data knows its
// pattern.
func desktopRecordPublish(scope agentruntime.Scope, spec browser.PublishSpec, rep *browser.PublishReport, runErr ...error) desktopPublishRecord {
	rec := desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		r.Calls++
		r.Title = spec.Title
		// A new publish action has to be reported to the person again.
		r.Reported = false
		if r.Site == "" {
			if p := browser.ProfileForURL(spec.EditorURL); p != nil {
				r.Site = p.ID
			}
		}
		if len(spec.Files) > r.PlannedImages {
			r.PlannedImages = len(spec.Files)
		}
		if len(runErr) > 0 && runErr[0] != nil {
			e := []rune(runErr[0].Error())
			if len(e) > desktopRecordErrRunes {
				e = append(e[:desktopRecordErrRunes], '…')
			}
			r.Errors = append(r.Errors, string(e))
			if len(r.Errors) > desktopRecordErrMax {
				r.Errors = r.Errors[len(r.Errors)-desktopRecordErrMax:]
			}
		}
		if rep != nil && rep.EditorPage != "" {
			desktopRememberDraft(r, rep.EditorPage, spec.NewDraft)
		}
		if rep != nil {
			r.Evidence, r.Notice, r.Pending = rep.Evidence, rep.Notice, rep.Pending
			r.NetLog = rep.NetLog
			if len(r.NetLog) > desktopRecordNetLogMax {
				r.NetLog = r.NetLog[len(r.NetLog)-desktopRecordNetLogMax:]
			}
		}
		if rep == nil {
			if r.State == "" {
				r.State = browser.PublishNotSubmitted
			}
			return
		}
		r.State, r.Missing, r.PostID = rep.State, rep.Missing, rep.PostID
		r.URL = rep.ResultURL
		if r.State == browser.PublishSubmitted || r.State == browser.PublishNotSubmitted || r.State == browser.PublishDraftOnly || r.State == browser.PublishNoEditor {
			// Not confirmed: no link of an earlier call or another post
			// may stand for this one (stale success URLs leaked before).
			r.URL = ""
		}
		if rep.PostID != "" && (r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete) {
			// A public article URL that already names this id stays. The
			// template is filled when the report has no such link (an empty
			// URL, a creator-console page, or a profile link beside the
			// title). A template that still cannot be filled does not keep
			// that other link.
			if browser.PostURLHasID(r.URL, rep.PostID) {
				r.URL = browser.PublicPostURL(r.URL)
			} else if link := desktopPostURLFor(spec, rep.PostID, rep.Account); link != "" {
				r.URL = link
			} else if strings.Contains(desktopPostURLTemplate(spec), "{id}") {
				r.URL = ""
			}
		}
		// A creator console or the editor is not the article. Keeping it
		// made https://editor.csdn.net/md/ the reported link. With no article
		// id the submit is unconfirmed, not live.
		if r.URL != "" && (browser.PublicPostURL(r.URL) == "" || browser.PublishURLIsBareOrigin(r.URL)) {
			raw := r.URL
			r.URL = ""
			if r.PostID == "" && (r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete) {
				// ?published=true is a real submit with no public link yet.
				// The editor itself is not: calling it submitted ends the
				// task and the reply says 点了发布.
				if browser.URLConfirmsSubmit(raw) {
					r.State = browser.PublishSubmitted
				} else {
					r.State = browser.PublishDraftOnly
				}
			}
		}
		if r.posted() {
			r.Orphans = desktopDropPublishedDrafts(r.Orphans, r.PostID, r.URL)
		}
	})

	desktopSideNotePublish(scope.RunID, spec, rep)
	desktopNotePostClaim(scope.RunID, desktopPostClaim{
		ItemID:   strings.TrimSpace(spec.ItemID),
		Identity: firstNonEmptyStr(rec.URL, rec.PostID),
		Complete: rec.State == browser.PublishLive && firstNonEmptyStr(rec.URL, rec.PostID) != "",
	})
	if rec.posted() && desktopLedgerThisPost(rep, rec) {
		// The post outlives the run: a resumed or new run must not post it again.
		desktopLedgerAdd(desktopLedgerKey(scope), desktopLedgerEntry{Kind: "posted", Host: desktopLedgerHost(firstNonEmptyStr(spec.EditorURL, rec.URL)), Title: spec.Title, ArticleKey: desktopArticleKey(spec.Body), URL: rec.URL, Run: scope.RunID, Detail: string(rec.State)})
	}
	return rec
}

// desktopLedgerThisPost: an editor or creator page that was only mistaken
// for a live article must not sit in the ledger. Zhihu has no post list, so
// that entry would skip the next publish as "already posted". A landing URL
// that says the submit went through (?published=true) is a real submit.
func desktopLedgerThisPost(rep *browser.PublishReport, rec desktopPublishRecord) bool {
	if rep == nil {
		return false
	}
	claimedLive := rep.State == browser.PublishLive || rep.State == browser.PublishLiveIncomplete
	if claimedLive && rec.State == browser.PublishSubmitted && rec.URL == "" && rec.PostID == "" && !browser.URLConfirmsSubmit(rep.ResultURL) {
		return false
	}
	return true
}

// desktopRecordMarkUnconfirmedListChecked records a completed negative
// read-only list check on the current site's own unconfirmed submit. It is
// evidence used by the state machine, not proof that the post exists.
func desktopRecordMarkUnconfirmedListChecked(scope agentruntime.Scope, title string) {
	if _, ok := desktopPublishRecordOf(scope.RunID); !ok {
		return
	}
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		if r.State != browser.PublishSubmitted {
			return
		}
		if r.Title == "" || title == "" || !desktopSameTitle(r.Title, title) {
			return
		}
		r.UnconfirmedListChecked = true
	})
}

// desktopRecordConfirmedInList upgrades the current site's record when the
// account's post list contains the article. An unconfirmed submit stays
// "没能确认" in the reply until this proof arrives; the list is that proof.
func desktopRecordConfirmedInList(scope agentruntime.Scope, title, link string) {
	link = strings.SplitN(strings.TrimSpace(link), "?", 2)[0]
	link = strings.SplitN(link, "#", 2)[0]
	link = browser.PublicPostURL(link)
	if link == "" || browser.PublishURLIsBareOrigin(link) {
		return
	}
	if _, ok := desktopPublishRecordOf(scope.RunID); !ok {
		return
	}
	linkSite := desktopProfileForLink(link)
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		if !desktopRecordAcceptsLink(r, linkSite) {
			return
		}
		if r.Title != "" && title != "" && !desktopSameTitle(r.Title, title) {
			return
		}
		if r.Site == "" && linkSite != nil {
			r.Site = linkSite.ID
		}
		if r.State == browser.PublishLive || r.State == browser.PublishLiveIncomplete {
			if r.URL == "" {
				r.URL = link
			}
			return
		}
		r.State = browser.PublishLive
		r.URL = link
		if r.Title == "" {
			r.Title = title
		}
	})
}

// desktopProfileForLink is the site of a public article URL. The article
// host is often not the editor host (blog.csdn.net, editor.csdn.net).
func desktopProfileForLink(link string) *browser.SiteProfile {
	if p := browser.ProfileForURL(link); p != nil {
		return p
	}
	dom := desktopRegistrableHost(link)
	if dom == "" {
		return nil
	}
	for _, p := range browser.SiteProfiles() {
		if desktopRegistrableHost(p.EditorURL) == dom {
			return p
		}
		for _, h := range p.Hosts {
			if desktopRegistrableHost(h) == dom {
				return p
			}
		}
	}
	return nil
}

func desktopRegistrableHost(raw string) string {
	h := desktopLedgerHost(raw)
	if h == "" {
		return ""
	}
	parts := strings.Split(h, ".")
	if len(parts) >= 2 {
		return parts[len(parts)-2] + "." + parts[len(parts)-1]
	}
	return h
}

// desktopRecordAcceptsLink: a list hit for one site must not become another
// site's published article. An empty site is filled by the caller. A link
// that belongs to no known site is not that article.
func desktopRecordAcceptsLink(r *desktopPublishRecord, linkSite *browser.SiteProfile) bool {
	if r.Site == "" {
		return true
	}
	if linkSite == nil {
		return false
	}
	if r.Site == linkSite.ID {
		return true
	}
	have := desktopProfileForLink("https://" + r.Site + "/")
	return have != nil && have.ID == linkSite.ID
}

// desktopListProof is the public article URL when it belongs to host's
// site. A link from another site, or one that belongs to no site, is not
// proof this post went out.
func desktopListProof(host, link string) (string, bool) {
	pub := desktopConfirmedArticleLink(link)
	if pub == "" {
		return "", false
	}
	linkSite := desktopProfileForLink(pub)
	host = strings.TrimSpace(host)
	if host == "" {
		return pub, linkSite != nil
	}
	hostSite := desktopProfileForLink("https://" + host + "/")
	if hostSite == nil {
		return pub, linkSite != nil
	}
	if linkSite == nil || linkSite.ID != hostSite.ID {
		return "", false
	}
	return pub, true
}

// desktopRecordVerifiedPage: a run that verified its own result page (a
// submit, then a read-back of the filled text on a new page).
func desktopRecordVerifiedPage(scope agentruntime.Scope, u string) {
	u = strings.SplitN(strings.TrimSpace(u), "?", 2)[0]
	u = browser.PublicPostURL(u)
	if u == "" || browser.PublishURLIsBareOrigin(u) {
		return
	}
	desktopPublishRecordUpdate(scope, func(r *desktopPublishRecord) {
		if r.posted() && r.URL != "" {
			return
		}
		r.State, r.URL = browser.PublishLive, u
	})
}

// desktopPublishRecordText is what the model reads after a publish call:
// the state, the link and the one next step that state allows.
func desktopPublishRecordText(r desktopPublishRecord) string {
	if promptparts.Enabled() {
		return desktopPublishRecordFacts(r)
	}
	return desktopPublishRecordLegacyText(r)
}

// desktopPublishRecordFacts is the same state as facts only: no sentence for
// the person, so the bot words the reply itself (promptparts.Facts).
func desktopPublishRecordFacts(r desktopPublishRecord) string {
	state, next, evidence := string(r.State), "final_answer", ""
	switch r.State {
	case browser.PublishLive:
		evidence = "read_back"
	case browser.PublishLiveIncomplete:
		evidence = "read_back"
	case browser.PublishSubmitted:
		// Not a success: the reply must say it is not confirmed and has
		// no public link (run_6840f5a1 was reported as 已提交发布).
		evidence = "submit_clicked_unconfirmed_not_published"
		next = "check_posted,retry_unconfirmed_after_negative_check,final_answer"
	case browser.PublishDraftOnly:
		next = "publish"
	default:
		state = string(browser.PublishNotSubmitted)
		next = "publish"
		if r.Notice != "" {
			next = "final_answer"
		}
	}
	return promptparts.Fact("PUBLISH_RESULT", "state", state, "link", r.URL, "missing", r.Missing, "notice", r.Notice, "pending", r.Pending, "evidence", evidence, "next_allowed", next)
}

// desktopPublishUnconfirmedMultiText keeps an unconfirmed submit open in a
// multi-site run without mechanically blocking the model forever: verify it
// read-only when the site has a list, or make an explicit judgment to leave
// it unconfirmed and continue another site by naming that site's editor_url.
func desktopPublishUnconfirmedMultiText(r desktopPublishRecord) string {
	if promptparts.Enabled() {
		return promptparts.Fact("PUBLISH_RESULT", "site", r.Site, "state", string(r.State), "link", r.URL, "evidence", "submit_clicked_unconfirmed_not_published", "next_allowed", "check_posted,retry_unconfirmed_after_negative_check,publish_other_site_explicit,final_answer")
	}
	return "PUBLISH STATE: submitted_unconfirmed on " + r.Site + " — the submit was clicked but no success page, post id or listed post proves it is published; it may only be a draft. Do not publish this site again blindly. First verify it read-only (publish with check_posted=true and the site's verify_url when one exists). If that list read does not find it, you may either repair the same draft and retry once with retry_unconfirmed=true, or explicitly continue another requested site by passing that site's editor_url. Unless the post is later proven live, this site remains unconfirmed and must not be reported as published."
}

// desktopPublishNextSiteText follows a settled record when the request
// names more sites: the run is not done, the next site is.
func desktopPublishNextSiteText(r desktopPublishRecord, pend []*browser.SiteProfile) string {
	names := make([]string, 0, len(pend))
	for _, p := range pend {
		names = append(names, desktopSiteName(p))
	}
	next := pend[0]
	if promptparts.Enabled() {
		return promptparts.Fact("PUBLISH_RESULT", "site", r.Site, "state", string(r.State), "link", r.URL, "missing", r.Missing, "notice", r.Notice,
			"sites_left", strings.Join(names, ","), "next_allowed", "publish", "next_site", desktopSiteName(next), "next_editor_url", next.EditorURL)
	}
	disposition := "this site is done"
	if r.State == browser.PublishSubmitted {
		disposition = "this site's confirmation check is closed, but it remains unconfirmed and must not be reported as published"
	}
	return "PUBLISH STATE: " + string(r.State) + " on " + r.Site + " " + r.URL + " — " + disposition + ". The task also asks for " + strings.Join(names, ", ") +
		": do not touch the post above; now run action=publish for " + desktopSiteName(next) + " with editor_url=" + next.EditorURL + " and the same title, body and files (fit that site's limits)."
}

// desktopPublishRecordLegacyText is the pre-style-layer wording
// (MACLAW_STYLE_LAYER=off).
func desktopPublishRecordLegacyText(r desktopPublishRecord) string {
	link := r.URL
	switch r.State {
	case browser.PublishLive:
		if r.Pending != "" {
			return "PUBLISH STATE: published (" + r.Pending + ") — " + link + ". The site took the post and says it is under review; it may not be public yet. Reply once with this link and say it is under review; do nothing else on the site."
		}
		return "PUBLISH STATE: published — " + link + ". The post is published and read back. Reply to the user once with this link; do nothing else on the site."
	case browser.PublishLiveIncomplete:
		return "PUBLISH STATE: live_incomplete — " + link + " is published but " + r.Missing + ". Do not publish again and do not call it complete: reply with the link and say exactly what is missing."
	case browser.PublishSubmitted:
		where := link
		if where == "" {
			where = "the site"
		}
		return "PUBLISH STATE: submitted_unconfirmed — the submit was clicked on " + where + " but no success page, post id or listed post proves it is published; it may only be a draft. Do not publish again blindly. First verify it read-only (publish with check_posted=true and the site's verify_url when one exists). If that list read does not find it, you may repair the same draft and retry once with retry_unconfirmed=true. Unless the post is later proven live, reply that it is NOT confirmed published and there is no public link; never say it was published or submitted successfully."
	case browser.PublishDraftOnly:
		return "PUBLISH STATE: draft_only — the click only saved a draft; nothing was posted. Look at what the page asks for (a settings panel, a required field, a notice) and run action=publish again with the full title, body and files."
	}
	if r.Notice != "" {
		return "PUBLISH STATE: not_submitted — nothing was posted; the page shows a blocking notice: " + r.Notice + ". Tell the user exactly this; do not retry until it is resolved."
	}
	return "PUBLISH STATE: not_submitted — nothing was posted. Fix what the failed step names and run action=publish again with the full title, body and files."
}

func firstNonEmptyStr(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

func desktopStrIn(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// desktopRememberDraft keeps one draft identity per task and site. A later
// publish opens that page. newDraft records the extra page as an orphan
// instead of replacing the identity.
func desktopRememberDraft(r *desktopPublishRecord, page string, newDraft bool) {
	page = strings.TrimSpace(page)
	if r == nil || page == "" {
		return
	}
	if !desktopStrIn(r.Drafts, page) {
		r.Drafts = append(r.Drafts, page)
		if len(r.Drafts) > 4 {
			r.Drafts = r.Drafts[len(r.Drafts)-4:]
		}
	}
	if desktopSameArticle(page, r.PostID, r.URL) {
		return
	}
	if r.DraftIdentity == "" && !newDraft {
		r.DraftIdentity = page
		return
	}
	if page != r.DraftIdentity && !desktopStrIn(r.Orphans, page) {
		r.Orphans = append(r.Orphans, page)
	}
}

func desktopSameArticle(page, postID, url string) bool {
	page = strings.TrimSpace(page)
	if page == "" {
		return false
	}
	if url != "" && strings.TrimRight(strings.SplitN(page, "#", 2)[0], "/") == strings.TrimRight(strings.SplitN(url, "#", 2)[0], "/") {
		return true
	}
	postID = strings.TrimSpace(postID)
	return postID != "" && strings.Contains(page, postID)
}

func desktopDropPublishedDrafts(pages []string, postID, url string) []string {
	if len(pages) == 0 {
		return pages
	}
	kept := pages[:0]
	for _, page := range pages {
		if desktopSameArticle(page, postID, url) {
			continue
		}
		kept = append(kept, page)
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}
