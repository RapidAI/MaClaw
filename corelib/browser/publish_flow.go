package browser

// Generic publish pipeline: observe -> upload -> title -> body -> readback ->
// submit -> verify result. Every step has a real success check and a time
// budget; the first failing step stops the flow and is named in the report.
// Nothing here knows a site: selectors, texts and URLs are parameters, and
// the defaults are generic heuristics (placeholder 标题/title, largest
// visible editor, an exact-text submit button found through every shadow
// root, closed ones included, via the CDP DOM tree).

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// PublishDriver is the browser surface the pipeline needs.
type PublishDriver interface {
	Send(method string, params interface{}) (json.RawMessage, error)
	ArmChooser(files []string) error
	WaitChooser(timeout time.Duration) (bool, error)
	DisarmChooser()
}

// PublishSpec is everything the model supplies; no exploration.
type PublishSpec struct {
	Files          []string
	// RemoteFiles: the files live in the browser's own filesystem (a remote
	// or container desktop) which this process cannot stat or decode — the
	// browser reads them through the picker, not through the host. Host-side
	// validation would stat the wrong filesystem and refuse every real file
	// (bot_09cb98669853b948 2026-12-05: files existed in the shared desktop
	// volumes, yet every publish died at validation; on a container desktop
	// existence is the desktop probe's job and corruption surfaces at the
	// upload, not here).
	RemoteFiles    bool
	UploadSelector string
	UploadTrigger  string // visible text of the upload button when no file input exists yet
	// LazyUpload: the site's verified experience or profile says it keeps
	// picked pictures local and sends them with the post. Only then is a
	// local preview without an upload request accepted, and the submit
	// answer or the published page must then carry remote picture URLs.
	LazyUpload bool
	// ItemID is the contract item this publish claims to satisfy.
	ItemID        string
	Title         string
	TitleSelector string
	Body          string
	BodySelector  string
	// Summary fills a required article-summary panel field. Empty: derive it
	// from the body's first prose lines.
	Summary      string
	SubmitTexts  []string // exact button texts; default 发布/Publish/Post/提交
	ConfirmTexts []string // a second confirm button, if the site asks
	VerifyURL    string   // page to open after submit where the post must be listed
	// Deadline bounds the whole run (the caller's own hard limit minus a
	// margin); every step's budget is clipped to it so the run always ends
	// with its own report instead of being cut off from outside.
	Deadline time.Time
	// EditorURL is the page where a new post is written; the run opens it
	// itself when the tab is elsewhere.
	EditorURL string
	// DraftURL is the editor page of the draft this post continues (a retry
	// of this run's own draft, or one the person asked to continue). When set
	// it is the page observe opens instead of EditorURL, so a retry never
	// starts a second draft.
	DraftURL string
	// EditURL opens a published post for editing ({url} is the post URL);
	// with it a picture missing from the live post is put back.
	EditURL     string
	UpdateTexts []string // buttons that save an edited post (default 更新/发布/Update/Publish)
	// SuccessTexts: page text that says the post went out; only text that
	// appeared after the submit click counts (default publishSuccessTexts).
	SuccessTexts []string
	// SuccessURL: a regexp the page URL matches once the post is out.
	SuccessURL string
	// BodyKind: rich, markdown or plain ("" detects from the editor).
	BodyKind string
	// ImageMode: paste, input_paste or gallery ("" detects).
	ImageMode string
	// ImageTabTexts: labels of a tab that switches to image posts.
	ImageTabTexts []string
	// PlainBold renders bold/heading runs in a plain body ($1 = the text).
	PlainBold  string
	StepBudget time.Duration
	// Tags and Category fill a publish settings panel's required fields
	// (empty: tags come from the body's #hashtags, then the title).
	Tags     []string
	Category string
	// PanelRequired names semantic settings fields that must not stay empty
	// before the panel is confirmed (tags, summary, category, ...). Sites
	// declare them in their profile because many panels carry no DOM
	// required marker even though the front-end refuses the publish write.
	PanelRequired []string
	// SubmitBodyPatterns are regexps the site profile uses to distinguish a
	// real publish write from a draft save on the same endpoint.
	SubmitBodyPatterns []string
	// VerifyAPI: a JSON endpoint (read with the page's own session) that
	// lists the account's posts; a post whose title is in it is published.
	VerifyAPI string
	// MinImages: pictures the post must carry (the task's plan); fewer in
	// the editor fails readback instead of publishing without them.
	MinImages int
	// PostURL / UserCookie: the public post URL template ({id}, {user})
	// filled from the success page's id and the account cookie.
	PostURL    string
	UserCookie string
	// PendingTexts: result-page text that says the post is under review.
	PendingTexts []string
	// Strategy parameters a run may change at runtime (recovery): native
	// key chords pressed in the editor before each picture goes in (e.g.
	// ctrl+End, Enter: put the editor's own caret on a new last line), and
	// a pause before each picture.
	InsertPrepKeys []string
	InsertSettle   time.Duration
	// TrialPictures > 0 is a bounded test: fill title and body, put in only
	// the first N pictures, measure, and stop; nothing is submitted.
	TrialPictures int
	// OwnDrafts: editor pages (with their draft id) this run's own earlier
	// publish calls left; a call may go on there. Any other draft page the
	// tab shows (a restored session's old draft) is left for a fresh
	// EditorURL unless ReuseDraft (the person asked to continue a draft).
	OwnDrafts  []string
	ReuseDraft bool
	// BeforeSubmit, when set, runs right before the submit click; an error
	// stops the publish with nothing submitted.
	BeforeSubmit func() error `json:"-"`
}

type PublishStep struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	TookMS int64  `json:"took_ms"`
}

type PublishReport struct {
	Steps     []PublishStep `json:"steps"`
	ResultURL string        `json:"result_url,omitempty"`
	// PostID is an id-like attribute value found on the listed post when the
	// list has no direct link to it (verify_url pages often render cards).
	PostID string `json:"post_id,omitempty"`
	Stuck  string `json:"stuck,omitempty"`
	// State is the one answer to "is it published?", set from what the run
	// observed (see PublishState). Missing names what a live post lacks.
	State   PublishState `json:"state"`
	Missing string       `json:"missing,omitempty"`
	// Evidence names what proved the post published (response id, redirect,
	// post list, list API); empty unless State is published.
	Evidence string `json:"evidence,omitempty"`
	// NetLog is the page's writing requests with their answers (clipped).
	NetLog []string `json:"net_log,omitempty"`
	// Notice: a blocking notice the page showed ("…才能发布"), any frame.
	Notice string `json:"notice,omitempty"`
	// Pending: the post is out but the site still reviews it (审核中); its
	// public link may not open for others yet.
	Pending string `json:"pending,omitempty"`
	// Account is the signed-in name a post_url template's {user} was filled
	// from (a site-wide cookie or a profile link). Empty when unknown.
	Account string `json:"account,omitempty"`
	// Method records which branch each primitive took (exploration
	// recording; see publishRun.note): the site experience stores it.
	Method map[string]string `json:"method,omitempty"`
	// Facts are the run's measured results (pictures wanted/kept, a lost
	// earlier picture, published); runtime recovery reads them.
	Facts map[string]float64 `json:"facts,omitempty"`
	Trial bool               `json:"trial,omitempty"`
	// EditorPage: the tab's address when the run ended (a failed call's
	// draft page, so the next call of the same run may go on there).
	EditorPage string `json:"editor_page,omitempty"`
}

func (r *PublishReport) fact(k string, v float64) {
	if r.Facts == nil {
		r.Facts = map[string]float64{}
	}
	r.Facts[k] = v
}

// PublishState is the outcome of a publish run.
type PublishState string

const (
	// PublishNotSubmitted: stopped before the submit went out; nothing is
	// on the site and running the publish again is safe.
	PublishNotSubmitted PublishState = "not_submitted"
	// PublishSubmitted: a submission write went out but no evidence of a
	// post came back; it may be live. Never submit again for the same content.
	PublishSubmitted PublishState = "submitted_unconfirmed"
	// PublishDraftOnly: the click only saved a draft (every write after it
	// was a draft/autosave); nothing is published.
	PublishDraftOnly PublishState = "draft_only"
	// PublishLive: published, with evidence (an id or link in the site's
	// answer, a redirect to the post, or the post in the account's list).
	PublishLive PublishState = "published"
	// PublishLiveIncomplete: the post is live but lacks something (Missing).
	PublishLiveIncomplete PublishState = "live_incomplete"
	// PublishNoEditor: no editor to write in (wrong page or signed out).
	PublishNoEditor PublishState = "no_editor"
)

func (r *PublishReport) String() string {
	var b strings.Builder
	for _, s := range r.Steps {
		mark := "ok"
		if !s.OK {
			mark = "FAILED"
		}
		fmt.Fprintf(&b, "%s: %s (%dms) %s\n", s.Name, mark, s.TookMS, s.Detail)
	}
	if r.Trial && r.Stuck == "" {
		fmt.Fprintf(&b, "trial finished: nothing was submitted\n")
	}
	if r.Stuck != "" {
		fmt.Fprintf(&b, "publish stopped at step %q; nothing after it ran", r.Stuck)
	} else if r.ResultURL != "" {
		fmt.Fprintf(&b, "published: %s", r.ResultURL)
		if r.PostID != "" {
			fmt.Fprintf(&b, " (post id %s)", r.PostID)
		}
	}
	if len(r.Facts) > 0 {
		keys := make([]string, 0, len(r.Facts))
		for k := range r.Facts {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\n[facts]")
		for _, k := range keys {
			fmt.Fprintf(&b, " %s=%g", k, r.Facts[k])
		}
	}
	return strings.TrimSpace(b.String())
}

var defaultSubmitTexts = []string{"发布", "发表", "Publish", "Post", "提交"}

// RunPublish runs the pipeline. err is non-nil exactly when a step failed.
func RunPublish(d PublishDriver, spec PublishSpec) (*PublishReport, error) {
	if spec.StepBudget <= 0 {
		spec.StepBudget = 30 * time.Second
	}
	discover := len(spec.SubmitTexts) == 0
	if discover {
		spec.SubmitTexts = defaultSubmitTexts
	}
	if len(spec.SuccessTexts) == 0 {
		spec.SuccessTexts = publishSuccessTexts
	}
	p := &publishRun{d: d, spec: spec, rep: &PublishReport{}, doc: parseRichBody(spec.Body, len(spec.Files), spec.PlainBold), discoverSubmit: discover}
	if strings.TrimSpace(p.spec.DraftURL) != "" {
		// A named draft is continued by definition; otherwise foreignDraft
		// would treat that very page as a draft to abandon.
		p.spec.ReuseDraft = true
	}
	if b := p.doc.badAnchors; len(b) > 0 {
		p.rep.State = PublishNotSubmitted
		p.rep.Stuck = "spec"
		return p.rep, fmt.Errorf("publish not started: the body has [[img:%d]] but only %d picture file(s) were given; pass a file for every anchor or remove the anchor (nothing was filled or posted)", b[0], len(spec.Files))
	}
	if why := TitleProblem(spec.Title); why != "" {
		p.rep.State = PublishNotSubmitted
		p.rep.Stuck = "spec"
		return p.rep, fmt.Errorf("publish not started: %s", why)
	}
	if spec.TrialPictures <= 0 {
		// A real post (not a trial upload) needs real content (papers
		// 11-11 run_50546ca1: a call with only a title submitted the
		// Zhihu editor with 「测试2」 and an empty body).
		if why := PlaceholderTitleProblem(spec.Title); why != "" {
			p.rep.State = PublishNotSubmitted
			p.rep.Stuck = "spec"
			return p.rep, fmt.Errorf("publish not started: %s (nothing was filled or posted)", why)
		}
		if strings.TrimSpace(spec.Body) == "" && len(spec.Files) == 0 {
			p.rep.State = PublishNotSubmitted
			p.rep.Stuck = "spec"
			return p.rep, fmt.Errorf("publish not started: no body and no pictures were passed, so there is nothing to post; prepare the full body (and picture files) first and pass them as body/files (nothing was filled or posted)")
		}
	}
	if why := ParagraphProblem(spec.Body); why != "" {
		p.rep.State = PublishNotSubmitted
		p.rep.Stuck = "spec"
		return p.rep, fmt.Errorf("publish not started: %s", why)
	}
	if err := validatePublishImageFiles(spec.Files, spec.RemoteFiles); err != nil {
		p.rep.State = PublishNotSubmitted
		p.rep.Stuck = "spec"
		return p.rep, fmt.Errorf("publish not started: %v (nothing was filled or posted)", err)
	}
	// The files slice is the run's own: a stalled upload retries with a
	// re-encoded file in the same slot, and that must not write back into
	// the caller's slice.
	p.spec.Files = append([]string(nil), spec.Files...)
	p.net = startNetTracker(d, spec.SubmitBodyPatterns...)
	defer p.net.stop()
	p.done = make(chan struct{})
	defer close(p.done)
	if src, ok := d.(PublishEventSource); ok {
		// Settle JavaScript dialogs when they open, not after an evaluate has
		// frozen behind them for seconds. The direction is the run's phase:
		// unsubmitted writing stays, the success redirect and the run's own
		// navigations go through.
		ch, cancel := src.Subscribe()
		go func() {
			defer cancel()
			for {
				select {
				case <-p.done:
					return
				case ev, ok := <-ch:
					if !ok {
						return
					}
					if ev.Method == "Page.javascriptDialogOpening" {
						go p.settleDialog()
					}
				}
			}
		}()
	}
	defer p.recordMethod()
	defer func() {
		if cur, err := p.eval("location.href"); err == nil {
			p.rep.EditorPage = cur
		}
	}()
	steps := []struct {
		name string
		skip bool
		fn   func() (string, error)
	}{
		{"observe", false, p.observe},
		{"upload", len(spec.Files) == 0, func() (string, error) {
			// The pictures may already be on the page: an image-first
			// site shows no editor until the first picture lands, so the
			// upload happened while the run was looking for the editor.
			if p.uploadedEarly {
				return "the picture(s) were uploaded while the editor was still hidden", nil
			}
			return p.uploadOrInline()
		}},
		{"fill_title", spec.Title == "", p.fillTitle},
		{"fill_body", spec.Body == "", p.fillBody},
		{"paste_images", len(spec.Files) == 0 || spec.Body == "", p.pasteImages},
		{"readback", (spec.Title == "" && spec.Body == "") || spec.TrialPictures > 0, p.readback},
		{"submit", spec.TrialPictures > 0, p.submit},
		{"verify_result", spec.TrialPictures > 0, p.verifyAll},
	}
	for _, st := range steps {
		if st.skip {
			continue
		}
		start := time.Now()
		type res struct {
			detail string
			err    error
		}
		ch := make(chan res, 1)
		go func(fn func() (string, error)) {
			d, e := fn()
			ch <- res{d, e}
		}(st.fn)
		var r res
		budget := spec.StepBudget
		if st.name == "submit" || st.name == "verify_result" || st.name == "readback" || st.name == "observe" {
			// These steps end on the page's own events (uploads stored,
			// draft saved, post found); the budget is only a safety net.
			budget = publishSafetyBudget(spec.StepBudget)
		}
		if st.name == "fill_body" && len(spec.Files) > 0 {
			// Rich-text editors (e.g. Zhihu) upload inline [[img:N]] pictures
			// during fill_body; 6 pictures never fit a flat 30s budget.
			budget = maxDur(budget, minDur(time.Duration(len(spec.Files))*pictureWait+20*time.Second, 180*time.Second))
		}
		if st.name == "paste_images" {
			// Each pasted picture waits for the site's upload (CSDN takes
			// 5-15s a picture): three pictures never fit one 30s budget,
			// and a cut-off paste kept running and doubled the next try.
			budget = maxDur(budget, minDur(time.Duration(len(spec.Files))*pictureWait+10*time.Second, 180*time.Second))
			if spec.BodyKind == "markdown" {
				// One picture at a time, each with a retry and a wait
				// for the uploads to settle (mdPictureWait).
				budget = maxDur(budget, minDur(time.Duration(len(spec.Files))*(2*mdPictureWait+40*time.Second)+20*time.Second, 600*time.Second))
			}
		}
		if !spec.Deadline.IsZero() {
			if rem := time.Until(spec.Deadline); rem < budget {
				budget = maxDur(rem, time.Second)
			}
		}
		select {
		case r = <-ch:
		case <-time.After(budget + 5*time.Second):
			r = res{"", fmt.Errorf("step exceeded its %s budget", budget)}
		}
		step := PublishStep{Name: st.name, OK: r.err == nil, Detail: r.detail, TookMS: time.Since(start).Milliseconds()}
		if r.err != nil {
			step.Detail = strings.TrimSpace(r.detail + " " + r.err.Error())
		}
		p.rep.Steps = append(p.rep.Steps, step)
		if strings.HasPrefix(st.name, "fill_") || st.name == "paste_images" {
			p.lastEdit = time.Now()
		}
		if r.err != nil && st.name == "submit" && p.submitClicked.Load() && (spec.VerifyURL != "" || spec.VerifyAPI != "" || p.hasNetEvidence()) {
			// The click went out but the page gave no sign: the site's own
			// answer or the account's post list decides (XHS-33 left the
			// bot guessing).
			if vout, verr := p.verify(); verr == nil {
				p.rep.Steps = append(p.rep.Steps, PublishStep{Name: "verify_result", OK: true, Detail: "submit gave no sign; " + vout})
				p.rep.State = PublishLive
				p.rep.NetLog = p.net.logLines(publishNetLogMax)
				return p.rep, nil
			}
		}
		if r.err != nil {
			p.rep.Stuck = st.name
			p.rep.State = p.failedState()
			p.rep.NetLog = p.net.logLines(publishNetLogMax)
			err := r.err
			if n := p.blockingNotices(); n != "" {
				p.rep.Notice = n
				if !strings.Contains(err.Error(), n) {
					err = fmt.Errorf("%v; the page shows a blocking notice: %s", err, n)
				}
			}
			return p.rep, fmt.Errorf("publish step %s failed: %v", st.name, err)
		}
	}
	p.rep.NetLog = p.net.logLines(publishNetLogMax)
	if spec.TrialPictures > 0 {
		p.rep.Trial = true
		p.rep.State = PublishNotSubmitted
		p.trialMeasure()
		p.rep.fact("trial", 1)
		return p.rep, nil
	}
	if p.rep.Evidence == "" {
		// verify only succeeds with evidence; this is a safety net.
		p.rep.State = PublishSubmitted
		return p.rep, fmt.Errorf("publish ended without evidence of the post")
	}
	p.rep.State = PublishLive
	p.rep.fact("published", 1)
	return p.rep, nil
}

// publishNetLogMax: writes kept in the report for the publish record.
const publishNetLogMax = 40

func (p *publishRun) hasNetEvidence() bool {
	id, u := p.net.evidenceSince(p.clickedAt)
	return id != "" || u != ""
}

// failedState names the outcome of a run that stopped at a failed step,
// from what the page sent: "submitted" needs a submission write after the
// click (not an upload, not a draft/autosave).
func (p *publishRun) failedState() PublishState {
	switch {
	case p.incomplete.Load() != nil:
		p.rep.Missing = p.incomplete.Load().(string)
		return PublishLiveIncomplete
	case !p.submitClicked.Load():
		if p.noEditor {
			return PublishNoEditor
		}
		return PublishNotSubmitted
	case p.net == nil:
		return PublishSubmitted
	}
	sub := p.net.publicationWritesSince(p.clickedAt)
	refused := p.net.refusedSince(p.clickedAt)
	failed := p.net.failedSince(p.clickedAt)
	if len(sub) > 0 && len(refused)+len(failed) < len(sub) {
		return PublishSubmitted
	}
	if len(sub) > 0 {
		// Every submission write was refused or failed in its answer.
		return PublishNotSubmitted
	}
	if p.net.draftWritesSince(p.clickedAt) > 0 {
		if len(p.spec.SubmitBodyPatterns) > 0 {
			// The profile can tell a draft body from a publish body on this
			// shared endpoint; mere draft writes after the click are not a submit.
			return PublishNotSubmitted
		}
		if p.panelConfirmed || p.toastSeen != "" {
			// The site publishes through its draft endpoint and said or
			// was told to publish: it may be out.
			return PublishSubmitted
		}
		return PublishDraftOnly
	}
	if p.toastSeen != "" || p.clickHung {
		return PublishSubmitted
	}
	return PublishNotSubmitted
}

type publishRun struct {
	// mdViaInput counts pictures the markdown editor's own file input took;
	// mdInputFailed: that input gave no link once, the rest are pasted.
	mdViaInput    int
	mdInputFailed bool
	// mdCarryLinks are remote picture links a resumed markdown draft held
	// before fillMarkdown rewrote its text. pasteImagesMarkdown restores and
	// reuses them instead of uploading the same pictures again.
	mdCarryLinks  []string
	coverSet      bool // the panel's cover input got the first picture
	submitClicked atomic.Bool
	clickedAt     time.Time
	// incomplete: the post is live but its re-read found something missing.
	incomplete atomic.Value // string
	// net follows the page's writing requests (nil: driver has no events).
	net *netTracker
	// lastEdit: when the run last changed the editor content.
	lastEdit time.Time
	// noEditor: the run found no editor to write in.
	noEditor bool
	// obsFiles: file inputs the last observe counted on the page.
	obsFiles int
	// lastMissing: anchor indexes the last structure check found missing.
	lastMissing []int
	d           PublishDriver
	spec        PublishSpec
	rep         *PublishReport
	editURL     string
	kind        string // detected body kind
	// discoverSubmit: no profile or caller named the submit button; when no
	// button has an exact default text, the best-scored one is used.
	discoverSubmit bool
	// seen: page URLs the editor had before the submit click (an autosave
	// renames the editor URL; none of these is a published post).
	seen map[string]bool
	// uploadVia: the method whose upload the site stored (recorded).
	uploadVia string
	// pasteLater: no file input showed the images; paste them into the
	// body editor after the text (paste_images step).
	pasteLater bool
	// panelConfirmed: a publish settings panel opened by the click was
	// filled and its own publish button pressed; toastSeen: a success text.
	panelConfirmed bool
	// clickHung: the page froze inside the submit click (outcome unknown).
	clickHung bool
	toastSeen string
	// doc is the structured body; richFilled when it went into a rich editor
	// as formatted text, imagesPlaced pictures at their anchors.
	doc          richDoc
	richFilled   bool
	imagesPlaced int
	gallery      bool
	// uploadedEarly: the pictures went on the page while the run was
	// still looking for the editor (an image-first site shows no editor
	// until the first picture lands).
	uploadedEarly bool
	// lazyImages: pictures stay local until the submit (spec.LazyUpload).
	lazyImages bool
	// mdLinks: the stored picture links a markdown editor got, in order.
	mdLinks []string
	// pageLinksAt caches the anchors scraped for that page URL. A later
	// navigation (the account's post list) must not reuse them.
	pageLinksAt  string
	pageLinksOK  bool
	pageLinkList []string
	// navIntent counts the run's own deliberate navigations: a beforeunload
	// against one of them is accepted even before the submit click, because
	// leaving is what the run itself decided. done closes when the run ends.
	navIntent atomic.Int32
	done      chan struct{}
}

func (p *publishRun) send(method string, params interface{}) (json.RawMessage, error) {
	return p.d.Send(method, params)
}

// eval returns a page expression's value as a string.
func (p *publishRun) eval(expr string) (string, error) {
	raw, err := p.send("Runtime.evaluate", map[string]interface{}{"expression": expr, "returnByValue": true, "awaitPromise": true})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Value interface{} `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.ExceptionDetails != nil {
		return "", fmt.Errorf("page error: %s", out.ExceptionDetails.Text)
	}
	if s, ok := out.Result.Value.(string); ok {
		return s, nil
	}
	b, _ := json.Marshal(out.Result.Value)
	return string(b), nil
}

// element evaluates an expression yielding an element (or null) and returns
// its remote objectId.
func (p *publishRun) element(expr string) (string, error) {
	raw, err := p.send("Runtime.evaluate", map[string]interface{}{"expression": expr, "returnByValue": false})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			ObjectID string `json:"objectId"`
			Subtype  string `json:"subtype"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if out.Result.ObjectID == "" || out.Result.Subtype == "null" {
		return "", nil
	}
	return out.Result.ObjectID, nil
}

func (p *publishRun) call(obj, fn string) (string, error) {
	raw, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": fn, "returnByValue": true})
	if err != nil {
		return "", err
	}
	var out struct {
		Result struct {
			Value interface{} `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	if s, ok := out.Result.Value.(string); ok {
		return s, nil
	}
	b, _ := json.Marshal(out.Result.Value)
	return string(b), nil
}

// publishHelpersJS is prepended to every page expression. The helpers are
// created once per document (window.__mcH) and every later expression only
// destructures them, so a publish run (hundreds of evaluates) builds them
// once instead of on every call. The helpers close over the document they
// were installed in; every publish expression runs in the main document
// (evalWithin), so the cached copy is the one the per-call copy used to be.
const publishHelpersJS = `const {vis:__vis,area:__area,all:__all,title:__title,body:__body,kind:__kind} = (window.__mcH || (window.__mcH = (function(){const __vis = e => { if (!e) return false; const r = e.getBoundingClientRect(); const s = getComputedStyle(e); return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none'; };
const __area = e => { const r = e.getBoundingClientRect(); return r.width * r.height; };
const __all = (sel) => { const out = []; const walk = root => { root.querySelectorAll(sel).forEach(e => out.push(e)); root.querySelectorAll('*').forEach(n => { if (n.shadowRoot) walk(n.shadowRoot); }); }; walk(document); document.querySelectorAll('iframe,frame').forEach(f => { try { if (f.contentDocument) walk(f.contentDocument); } catch (e) {} }); return out; };
const __title = (sel) => { if (sel) return document.querySelector(sel); const c = __all('input:not([type]),input[type=text],textarea,[contenteditable="true"]').filter(__vis); const lab = e => [...(e.labels || [])].map(l => l.innerText).join(' '); return c.find(e => /标题|title/i.test((e.placeholder || '') + ' ' + (e.getAttribute('aria-label') || '') + ' ' + (e.getAttribute('data-placeholder') || ''))) || c.find(e => /标题|主题|title|subject|headline/i.test(lab(e) + ' ' + (e.name || '') + ' ' + (e.id || ''))) || c.find(e => e.tagName !== 'TEXTAREA' && !e.isContentEditable && /title/i.test(String(e.className || '') + ' ' + String((e.parentElement && e.parentElement.className) || ''))) || null; };
const __body = (sel, title) => { if (sel) return document.querySelector(sel); const c = __all('[contenteditable="true"],[contenteditable=""],textarea,.CodeMirror').filter(e => __vis(e) && !(e.closest && e.parentElement && e.parentElement.closest('.CodeMirror')) && e !== title && __area(e) > 4000 && !(title && e.contains(title))); c.sort((a, b) => __area(b) - __area(a)); return c.find(e => e.isContentEditable) || c[0] || null; };
const __kind = e => { if (!e) return ''; if (e.closest('.CodeMirror,.cm-editor,.monaco-editor,.bytemd,[class*=markdown],[class*=Markdown],[class*=md-editor]')) return 'markdown'; if (e.tagName === 'TEXTAREA') return 'plain'; return e.isContentEditable ? 'rich' : 'plain'; };
return {vis:__vis,area:__area,all:__all,title:__title,body:__body,kind:__kind};
})()));`

func jsq(s string) string { b, _ := json.Marshal(s); return string(b) }

func (p *publishRun) titleExpr() string {
	return "(() => {" + publishHelpersJS + " return __title(" + jsq(p.spec.TitleSelector) + "); })()"
}

func (p *publishRun) bodyExpr() string {
	return "(() => {" + publishHelpersJS + " return __body(" + jsq(p.spec.BodySelector) + ", __title(" + jsq(p.spec.TitleSelector) + ")); })()"
}

// observe opens the editor (EditorURL) when the tab is elsewhere and waits
// for it to show; a page without one is the named outcome no_editor.
func (p *publishRun) observe() (string, error) {
	target := p.spec.EditorURL
	if p.spec.DraftURL != "" {
		target = p.spec.DraftURL
		p.rep.fact("resume_draft", 1)
	}
	if target != "" {
		cur, _ := p.eval("location.href")
		p.see(cur) // an earlier post's result page is never this run's
		fresh := !samePage(cur, target)
		if !fresh && foreignDraft(cur, p.spec) {
			// A restored tab on an old draft (editor.csdn.net/md?articleId=…
			// of an earlier session): writing there edits that draft and its
			// pictures and title leak into this post. A new post starts in a
			// fresh editor.
			fresh = true
			p.rep.fact("fresh_editor", 1)
		}
		if fresh {
			if err := p.navigate(target); err != nil {
				p.noEditor = true
				return "", fmt.Errorf("could not open the editor %s: %v", target, err)
			}
		}
	}
	var detail string
	var err error
	end := time.Now().Add(minDur(p.spec.StepBudget, 20*time.Second))
	for {
		detail, err = p.observeOnce()
		if err == nil || time.Now().After(end) {
			break
		}
		// An image-first site (an XHS-like note) shows no editor at all
		// until the first picture is uploaded: the editor appears with
		// the picture. The run holds the pictures, so put them on the
		// page and look again. Asking the caller to "call publish again
		// with the picture files" could not work either: the upload step
		// only runs after the editor was found.
		if !p.uploadedEarly && len(p.spec.Files) > 0 && p.canUploadHere() && editorMissing(err) {
			p.uploadedEarly = true
			if _, uerr := p.uploadOrInline(); uerr == nil {
				end = time.Now().Add(minDur(p.spec.StepBudget, 20*time.Second))
				continue
			}
		}
		time.Sleep(time.Second)
	}
	if err != nil {
		p.noEditor = true
		if uploadGatedEditor(p.spec, err, p.obsFiles) {
			// XHS-style editors render no title field until the first image
			// lands: the observe waits twenty seconds for a field that can
			// never appear, and the old "may need a sign-in" sent the run
			// asking for a takeover instead of passing the pictures.
			return detail, fmt.Errorf("no text editor yet, but the page has %d file upload input(s): on this site the editor appears only after images are uploaded — call publish again with the picture files so the upload step runs first (%v)", p.obsFiles, err)
		}
		if n := p.blockingNotices(); n != "" {
			p.rep.Notice = n
			return detail, fmt.Errorf("no editor on this page (%v); the page shows a blocking notice: %s", err, n)
		}
		return detail, fmt.Errorf("no editor on this page (%v); it may need a sign-in — open the site's editor or ask for a takeover", err)
	}
	if n := p.blockingNotices(); n != "" {
		p.rep.Notice = n
		detail += "; the page shows a notice: " + n
	}
	return detail, nil
}

// uploadGatedEditor: the page offers file inputs but no title field, and
// the run carries no pictures — on image-first sites (xiaohongshu notes)
// the text editor does not exist until the first upload lands, so the
// missing field is a dependency, not a sign-in wall.
func uploadGatedEditor(spec PublishSpec, err error, obsFiles int) bool {
	return len(spec.Files) == 0 && obsFiles > 0 && err != nil && strings.Contains(err.Error(), "no title field")
}

// editorMissing: the page shows no editor (yet). On an image-first site
// the editor only appears together with the first picture.
func editorMissing(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "no title field") || strings.Contains(s, "no editor found")
}

// canUploadHere: the page offers a way to hand a file over (a file
// input, an upload button or a declared selector).
func (p *publishRun) canUploadHere() bool {
	return p.obsFiles > 0 || p.spec.UploadTrigger != "" || p.spec.UploadSelector != ""
}

// foreignDraft: cur is the editor page with a draft of its own (a query or
// path the plain EditorURL lacks) that this run did not leave.
func foreignDraft(cur string, spec PublishSpec) bool {
	if spec.ReuseDraft || spec.EditorURL == "" {
		return false
	}
	n := func(u string) string { return strings.TrimRight(strings.SplitN(u, "#", 2)[0], "/") }
	if n(cur) == n(spec.EditorURL) {
		return false
	}
	for _, d := range spec.OwnDrafts {
		if d != "" && n(d) == n(cur) {
			return false
		}
	}
	return true
}

// samePage: same host and path, ignoring query and trailing slash.
func samePage(a, b string) bool {
	n := func(u string) string {
		u = strings.SplitN(strings.SplitN(u, "#", 2)[0], "?", 2)[0]
		return strings.TrimRight(u, "/")
	}
	return n(a) == n(b)
}

func (p *publishRun) observeOnce() (string, error) {
	out, err := p.eval("(() => {" + publishHelpersJS + ` return JSON.stringify({url: location.href, ready: document.readyState, files: __all('input[type=file]').length, title: !!__title(` + jsq(p.spec.TitleSelector) + `), body: !!__body(` + jsq(p.spec.BodySelector) + `, null)}); })()`)
	if err != nil {
		return "", fmt.Errorf("page did not answer: %v", err)
	}
	var o struct {
		URL   string `json:"url"`
		Files int    `json:"files"`
		Title bool   `json:"title"`
		Body  bool   `json:"body"`
	}
	_ = json.Unmarshal([]byte(out), &o)
	p.editURL = o.URL
	p.see(o.URL)
	p.obsFiles = o.Files
	detail := fmt.Sprintf("%s file_inputs=%d title_field=%v editor=%v", o.URL, o.Files, o.Title, o.Body)
	if p.spec.ImageMode != "gallery" {
		if p.spec.Title != "" && !o.Title {
			return detail, fmt.Errorf("no title field found; pass title_selector")
		}
		if p.spec.Body != "" && !o.Body {
			return detail, fmt.Errorf("no editor found; pass body_selector")
		}
	}
	if len(p.spec.Files) > 0 && o.Files == 0 && p.spec.UploadTrigger == "" && p.spec.UploadSelector == "" && !(o.Body && isImageExt(fileExt(p.spec.Files))) {
		return detail, fmt.Errorf("no file input on the page; pass upload_trigger (the upload button text)")
	}
	return detail, nil
}

// publishStateJS counts file inputs, pictures and previews in the page and
// every same-origin frame (editors in iframes preview there).
const publishStateJS = `(() => { const docs = [document]; const addFrames = d => { for (const f of d.querySelectorAll('iframe,frame')) { try { const c = f.contentDocument; if (c && !docs.includes(c)) { docs.push(c); addFrames(c); } } catch (e) {} } }; addFrames(document); let files = 0, blobs = 0, imgs = 0, media = 0, nodes = 0, bg = 0; const walk = root => { root.querySelectorAll('input[type=file]').forEach(e => files += (e.files ? e.files.length : 0)); root.querySelectorAll('*').forEach(n => { if (n.shadowRoot) walk(n.shadowRoot); }); }; for (const d of docs) { walk(d); const im = [...d.images]; blobs += im.filter(i => /^(blob|data):/.test(i.src)).length; imgs += im.length; media += d.querySelectorAll('video,canvas').length; nodes += d.getElementsByTagName('*').length; bg += d.querySelectorAll('[style*="blob:"]').length; } return JSON.stringify({files, blobs, imgs, media, nodes, bg}); })()`

// publishDropPreviewsJS removes local-only pictures (blob:/data:) that a
// preview-only input added, so a later method does not publish them.
const publishDropPreviewsJS = `(() => { const docs = [document]; const addFrames = d => { for (const f of d.querySelectorAll('iframe,frame')) { try { const c = f.contentDocument; if (c && !docs.includes(c)) { docs.push(c); addFrames(c); } } catch (e) {} } }; addFrames(document); const keep = new Set(window.__mcKeepPreviews || []); let n = 0; for (const d of docs) for (const i of [...d.images]) { const s = i.getAttribute('src') || ''; if (/^(blob|data):/.test(s) && !keep.has(s)) { i.remove(); n++; } } return String(n); })()`

// publishKeepPreviewsJS remembers the local pictures already on the page.
const publishKeepPreviewsJS = `(() => { const docs = [document]; const addFrames = d => { for (const f of d.querySelectorAll('iframe,frame')) { try { const c = f.contentDocument; if (c && !docs.includes(c)) { docs.push(c); addFrames(c); } } catch (e) {} } }; addFrames(document); window.__mcKeepPreviews = []; for (const d of docs) for (const i of d.images) { const s = i.getAttribute('src') || ''; if (/^(blob|data):/.test(s)) window.__mcKeepPreviews.push(s); } return '1'; })()`

type uploadState struct{ Files, Blobs, Imgs, Media, Nodes, Bg int }

func (p *publishRun) state() uploadState {
	var s uploadState
	out, err := p.eval(publishStateJS)
	if err == nil {
		_ = json.Unmarshal([]byte(out), &s)
	}
	return s
}

func uploadReflected(before, after uploadState) bool {
	return uploadReflectedFor(before, after, false)
}

// uploadReflectedFor: for images, a page that only grew DOM nodes has not
// shown the picture (Zhihu ZN-1 published with 0 images that way); require a
// file, preview, background or <img> increase.
func uploadReflectedFor(before, after uploadState, images bool) bool {
	if after.Files > before.Files || after.Blobs > before.Blobs || after.Bg > before.Bg || after.Imgs > before.Imgs || after.Media > before.Media {
		return true
	}
	return !images && after.Nodes > before.Nodes+20
}

// publishFileInputsJS ranks the page's file inputs (every same-origin
// frame) for the files and marks them data-mc-file=<rank>: the declared
// selector first, then inputs in the same document as the body editor (an
// editor in an iframe uploads through its own input; an input in the outer
// page may only make local previews), then accept match, then multiple.
func (p *publishRun) publishFileInputsJS() string {
	return "(() => {" + publishHelpersJS + ` const sel = ` + jsq(p.spec.UploadSelector) + `; const ext = ` + jsq(strings.ToLower(fileExt(p.spec.Files))) + `;
  const ok = e => !e.accept || !ext || e.accept.toLowerCase().split(',').some(a => { a = a.trim(); return a === ext || a === '*/*' || (a.endsWith('/*') && /^(\.(png|jpe?g|webp|gif|avif|heic)$)/.test(ext) && a.startsWith('image')) || (a.startsWith('image/') && ('.' + a.slice(6)) === ext) || (a === 'image/jpeg' && ext === '.jpg'); });
  let body = null; try { body = __body(` + jsq(p.spec.BodySelector) + `, null); } catch (e) {}
  const bdoc = body ? body.ownerDocument : null;
  const c = __all('input[type=file]').filter(e => e.id !== '__pub_picker' && ok(e));
  let pick = null; if (sel) { const e = document.querySelector(sel); if (e && e.type === 'file') pick = e; }
  const toks = e => (e.accept || '').toLowerCase().split(',').map(a => a.trim()).filter(Boolean);
  const imageOnly = e => { const a = toks(e); return a.length > 0 && a.every(x => x.startsWith('image/') || /^\.(png|jpe?g|webp|gif|avif|heic|heif)$/.test(x)); };
  const documentish = e => toks(e).some(x => /^\.(pdf|md|txt|pptx?|xlsx?|docx?|mobi|epub|csv|azw3|html?|htm)$/.test(x));
  const score = e => (e === pick ? 100 : 0) + (bdoc && e.ownerDocument === bdoc ? 10 : 0) + (e.accept ? 2 : 0) + (imageOnly(e) ? 20 : 0) - (documentish(e) ? 15 : 0) + (e.multiple ? 1 : 0);
  c.sort((a, b) => score(b) - score(a));
  __all('[data-mc-file]').forEach(e => e.removeAttribute('data-mc-file'));
  c.slice(0, 4).forEach((e, i) => e.setAttribute('data-mc-file', String(i)));
  return String(Math.min(c.length, 4));
})()`
}

// uploadWait is how long a set file input gets to start an upload request.
const uploadStartWait = 8 * time.Second

// upload sets the files on the best file input and follows the page's
// network until the site's upload requests completed. Local previews alone
// are not an upload (BILI-cv53625427: the outer page's input made image
// blocks and no request; the post went out without its pictures).
func (p *publishRun) upload() (string, error) {
	n := 0
	if v, err := p.eval(p.publishFileInputsJS()); err == nil {
		n, _ = strconv.Atoi(v)
	} else {
		return "", err
	}
	if n == 0 && isImageExt(fileExt(p.spec.Files)) {
		// Editors with media tabs (video first) only mount the image input
		// once the image tab is chosen; pick it once and look again.
		if v, _ := p.eval(publishImageTabJS(p.spec.ImageTabTexts)); v == "clicked" {
			time.Sleep(1500 * time.Millisecond)
			if v, err := p.eval(p.publishFileInputsJS()); err == nil {
				n, _ = strconv.Atoi(v)
			}
		}
	}
	images := isImageExt(fileExt(p.spec.Files))
	var tried []string
	for i := 0; i < n; i++ {
		obj, err := p.element("(() => {" + publishHelpersJS + " return __all('[data-mc-file=\"" + strconv.Itoa(i) + "\"]')[0] || null; })()")
		if err != nil || obj == "" {
			continue
		}
		_, _ = p.eval(publishKeepPreviewsJS)
		before := p.state()
		t0 := time.Now()
		if _, err := p.send("DOM.setFileInputFiles", map[string]interface{}{"objectId": obj, "files": p.spec.Files}); err != nil {
			tried = append(tried, fmt.Sprintf("input %d: setFileInputFiles %v", i+1, err))
			continue
		}
		out, done, err := p.waitUpload(t0, before, images, fmt.Sprintf("file input %d", i+1))
		if done {
			return joinTried(tried, out), err
		}
		if v, _ := p.eval(publishDropPreviewsJS); v != "" && v != "0" {
			out += " (removed its " + v + " local preview(s))"
		}
		tried = append(tried, out)
	}
	if p.spec.UploadTrigger != "" {
		_, _ = p.eval(publishKeepPreviewsJS)
		// A chooser opened on a detached input cannot deliver its change
		// event; keep such inputs in the document (hidden) before the click.
		_, _ = p.eval(publishAttachInputsJS)
		if err := p.d.ArmChooser(p.spec.Files); err != nil {
			return "", err
		}
		defer p.d.DisarmChooser()
		before := p.state()
		t0 := time.Now()
		if err := p.clickText([]string{p.spec.UploadTrigger}, false); err != nil {
			return "", err
		}
		ok, err := p.d.WaitChooser(5 * time.Second)
		if !ok || err != nil {
			return "", fmt.Errorf("clicking %q opened no file chooser (err=%v)", p.spec.UploadTrigger, err)
		}
		out, done, err := p.waitUpload(t0, before, images, "intercepted chooser")
		if done {
			return joinTried(tried, out), err
		}
		if v, _ := p.eval(publishDropPreviewsJS); v != "" && v != "0" {
			out += " (removed its " + v + " local preview(s))"
		}
		tried = append(tried, out)
	}
	if p.canPasteImages() {
		p.pasteLater = true
		if len(tried) == 0 {
			return "no image file input; will paste the images into the body editor after the text", nil
		}
		return strings.Join(tried, "; ") + "; will paste the images into the body editor after the text", nil
	}
	if len(tried) == 0 {
		return "", fmt.Errorf("no matching file input; pass upload_selector or upload_trigger")
	}
	return "", fmt.Errorf("%s; nothing was submitted. Use the editor's own image/upload button as upload_trigger (its visible text) and run publish again", strings.Join(tried, "; "))
}

// waitUpload follows one file hand-over. done=false means this input did
// nothing (the caller may try another); out then says what was seen.
func (p *publishRun) waitUpload(t0 time.Time, before uploadState, images bool, how string) (string, bool, error) {
	want := len(p.spec.Files)
	deadline := time.Now().Add(maxDur(p.spec.StepBudget, 20*time.Second))
	startBy := time.Now().Add(uploadStartWait)
	for {
		time.Sleep(300 * time.Millisecond)
		after := p.state()
		shown := uploadReflectedFor(before, after, images)
		if p.net == nil {
			if shown {
				p.uploadVia = how
				return fmt.Sprintf("uploaded %d file(s) via %s; page shows it (files=%d previews=%d imgs %d->%d)", want, how, after.Files, after.Blobs+after.Bg, before.Imgs, after.Imgs), true, nil
			}
			if time.Now().After(startBy) {
				return how + " showed nothing", false, nil
			}
			continue
		}
		started, ok, failed, open := p.net.uploadStats(t0)
		if failed > 0 {
			return "", true, fmt.Errorf("the site's upload via %s failed (%d of %d request(s)): %s; nothing was submitted", how, failed, started, p.net.uploadFailureText(t0))
		}
		if started > 0 && open == 0 && ok >= minInt(want, 1) && (ok >= want || time.Now().After(startBy)) {
			p.uploadVia = how
			return fmt.Sprintf("uploaded %d file(s) via %s; the site stored them (%d upload request(s) answered ok; imgs %d->%d)", want, how, ok, before.Imgs, after.Imgs), true, nil
		}
		if started == 0 && time.Now().After(startBy) {
			if shown && p.spec.LazyUpload {
				// The site's profile says it sends the pictures with the
				// post; verify then requires remote picture URLs.
				p.lazyImages = true
				p.uploadVia = how + " (lazy)"
				return fmt.Sprintf("set %d file(s) via %s; page shows them locally and the site uploads at submit (lazy_upload); remote picture URLs are required after the submit", want, how), true, nil
			}
			if shown {
				// A preview with no request is not an upload
				// (BILI-cv53625427 went out without its pictures that way).
				return how + " only made a local preview and sent no upload request (not an upload)", false, nil
			}
			return how + " showed nothing and sent no upload request", false, nil
		}
		if time.Now().After(deadline) {
			return "", true, fmt.Errorf("the site's upload via %s did not finish (%d of %d request(s) still open); nothing was submitted", how, open, started)
		}
	}
}

func joinTried(tried []string, out string) string {
	if len(tried) == 0 {
		return out
	}
	return strings.Join(tried, "; ") + "; " + out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

const publishAttachInputsJS = `(() => { if (window.__pubAttach) return 1; window.__pubAttach = true; const keep = function () { if ((this.type || '').toLowerCase() === 'file' && !this.isConnected) { this.style.display = 'none'; document.body.appendChild(this); } }; for (const m of ['click', 'showPicker']) { const o = HTMLInputElement.prototype[m]; if (!o) continue; HTMLInputElement.prototype[m] = function () { keep.call(this); return o.apply(this, arguments); }; } return 1; })()`

func fileExt(files []string) string {
	if len(files) == 0 {
		return ""
	}
	f := files[0]
	if i := strings.LastIndex(f, "."); i >= 0 {
		return f[i:]
	}
	return ""
}

func minDur(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// focusAndClear focuses the element with a real click at its centre, then
// selects everything in it with a real Ctrl+A and deletes it. The script
// selection runs as well: in a Draft.js-style editor the click can select
// one picture or one block, so Ctrl+A/Backspace clears text but leaves
// pictures behind. A field without a box (zero-size or hidden title
// proxies: "Could not compute box model") is focused and selected from
// script instead; the typed keys go to the focused element either way.
func (p *publishRun) focusAndClear(obj string) error {
	clickErr := p.clickObject(obj)
	if clickErr == nil {
		_, _ = p.call(obj, `function(){ this.focus(); }`)
		if err := p.key("a", "KeyA", 65, 2, []string{"selectAll"}); err != nil {
			return err
		}
		if err := p.key("Backspace", "Backspace", 8, 0, nil); err != nil {
			return err
		}
		time.Sleep(150 * time.Millisecond)
		if p.editableEmpty(obj) {
			return nil
		}
	}
	if _, err := p.call(obj, publishFocusSelectFn); err != nil {
		if clickErr != nil {
			return fmt.Errorf("%v; script focus failed too: %v", clickErr, err)
		}
		return err
	}
	if err := p.key("Backspace", "Backspace", 8, 0, nil); err != nil {
		return err
	}
	time.Sleep(150 * time.Millisecond)
	if p.editableEmpty(obj) {
		return nil
	}
	if err := p.key("Delete", "Delete", 46, 0, nil); err == nil {
		time.Sleep(150 * time.Millisecond)
		if p.editableEmpty(obj) {
			return nil
		}
	}
	if _, err := p.call(obj, publishDeleteSelectionFn); err == nil {
		time.Sleep(150 * time.Millisecond)
		if p.editableEmpty(obj) {
			return nil
		}
	}
	got, _ := p.call(obj, readValueFn)
	return fmt.Errorf("field still holds %d chars and %d picture(s) after clear", len([]rune(got)), p.imgCount(obj))
}

func (p *publishRun) editableEmpty(obj string) bool {
	got, _ := p.call(obj, readValueFn)
	return strings.Trim(normText(got), "\u200b\u200c\u200d\ufeff") == "" && p.imgCount(obj) == 0
}

// publishFocusSelectFn focuses an element from script and selects its
// whole content (value or editable contents).
const publishFocusSelectFn = `function(){ try { this.scrollIntoView({block: 'center'}); } catch (e) {} this.focus(); if (this.select && (this.tagName === 'INPUT' || this.tagName === 'TEXTAREA')) { this.select(); return 'value'; } const d = this.ownerDocument; const s = d.getSelection(); const r = d.createRange(); r.selectNodeContents(this); s.removeAllRanges(); s.addRange(r); return 'range'; }`

// publishDeleteSelectionFn is the last clearing resort: it uses an editing
// command rather than replacing innerHTML, so rich editors still see a real
// deletion instead of losing sync with their internal document model.
const publishDeleteSelectionFn = `function(){ this.focus(); const d = this.ownerDocument; if (this.select && (this.tagName === 'INPUT' || this.tagName === 'TEXTAREA')) { this.select(); } else { const s = d.getSelection(); const r = d.createRange(); r.selectNodeContents(this); s.removeAllRanges(); s.addRange(r); } return d.execCommand('delete') ? 'delete' : 'no'; }`

// publishSetValueFn writes a value the way a framework-bound field accepts
// from script: the native value setter plus input/change events, or an
// editing command in a contenteditable.
const publishSetValueFn = `function(v){ if (this.tagName === 'INPUT' || this.tagName === 'TEXTAREA') { const proto = this.tagName === 'INPUT' ? HTMLInputElement.prototype : HTMLTextAreaElement.prototype; const set = Object.getOwnPropertyDescriptor(proto, 'value').set; set.call(this, v); this.dispatchEvent(new Event('input', {bubbles: true})); this.dispatchEvent(new Event('change', {bubbles: true})); return 'setter'; } this.focus(); const d = this.ownerDocument; const s = d.getSelection(); const r = d.createRange(); r.selectNodeContents(this); s.removeAllRanges(); s.addRange(r); d.execCommand('insertText', false, v); return 'command'; }`

func (p *publishRun) key(key, code string, vk, mods int, commands []string) error {
	down := map[string]interface{}{"type": "rawKeyDown", "key": key, "code": code, "windowsVirtualKeyCode": vk, "modifiers": mods}
	if len(commands) > 0 {
		down["commands"] = commands
	}
	if key == "Enter" {
		down["type"] = "keyDown"
		down["text"] = "\r"
	}
	if _, err := p.send("Input.dispatchKeyEvent", down); err != nil {
		return err
	}
	_, err := p.send("Input.dispatchKeyEvent", map[string]interface{}{"type": "keyUp", "key": key, "code": code, "windowsVirtualKeyCode": vk, "modifiers": mods})
	return err
}

// typeText inserts text with trusted input events, a real Enter per line.
func (p *publishRun) typeText(text string, multiline bool) error {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if !multiline {
		lines = []string{strings.Join(lines, " ")}
	}
	for i, ln := range lines {
		if ln != "" {
			if _, err := p.send("Input.insertText", map[string]interface{}{"text": ln}); err != nil {
				return err
			}
		}
		if i < len(lines)-1 {
			if err := p.key("Enter", "Enter", 13, 0, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

const readValueFn = `function(){ if (this.CodeMirror && this.CodeMirror.getValue) return String(this.CodeMirror.getValue()); if (this.cmView && this.cmView.view) return String(this.cmView.view.state.doc.toString()); const v = (this.tagName === 'INPUT' || this.tagName === 'TEXTAREA') ? String(this.value || '') : String(this.innerText || this.textContent || ''); return v; }`

var wsRe = regexp.MustCompile(`\s+`)

func normText(s string) string { return wsRe.ReplaceAllString(s, "") }

// holds reports whether got contains want's start and end (whitespace-free).
func holds(got, want string) bool {
	g, w := []rune(normText(got)), []rune(normText(want))
	if len(w) == 0 {
		return true
	}
	n := 20
	if len(w) < n {
		n = len(w)
	}
	return strings.Contains(string(g), string(w[:n])) && strings.Contains(string(g), string(w[len(w)-n:]))
}

// holdsClean is holds plus a duplication check. A failed clear can leave the
// desired text twice; start/end containment alone accepts that duplicate as
// correct and the retry publishes it. The probe is long enough that ordinary
// repeated phrases do not count as a duplicated document.
func holdsClean(got, want string) bool {
	if !holds(got, want) {
		return false
	}
	g, w := normText(got), normText(want)
	r := []rune(w)
	if len(r) < 24 {
		return true
	}
	n := 40
	if len(r) < n {
		n = len(r)
	}
	probe := string(r[:n])
	return strings.Count(g, probe) <= 1
}

func (p *publishRun) fill(name, expr, text string, multiline bool) (string, error) {
	// The editor often appears only after the upload; give it a moment.
	var obj string
	for wait := time.Now().Add(minDur(p.spec.StepBudget/2, 8*time.Second)); ; {
		var err error
		if obj, err = p.element(expr); err != nil {
			return "", err
		}
		if obj != "" || time.Now().After(wait) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if obj == "" {
		return "", fmt.Errorf("no %s field found; pass %s_selector", name, name)
	}
	// A resumed draft can already hold this exact value. Refilling it is
	// not harmless idempotence: when a clear misses, the paste appends a
	// second copy. Keep a correct draft as it is.
	if existing, _ := p.call(obj, readValueFn); holdsClean(existing, text) {
		return fmt.Sprintf("%s already holds %d chars; nothing retyped", name, len([]rune(existing))), nil
	}
	// Same element throughout; only the input method changes: trusted
	// typing twice, then the script setter (fields that ignore synthetic
	// keys while hidden or zero-size).
	var got string
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		how := "typed"
		if attempt < 2 {
			if err := p.focusAndClear(obj); err != nil {
				lastErr = err
				continue
			}
			if err := p.typeText(text, multiline); err != nil {
				lastErr = err
				continue
			}
		} else {
			v := text
			if !multiline {
				v = strings.Join(strings.Fields(strings.ReplaceAll(text, "\n", " ")), " ")
			}
			if _, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishSetValueFn, "arguments": []map[string]interface{}{{"value": v}}, "returnByValue": true}); err != nil {
				lastErr = err
				continue
			}
			how = "set from script"
		}
		time.Sleep(200 * time.Millisecond)
		got, _ = p.call(obj, readValueFn)
		if holdsClean(got, text) {
			return fmt.Sprintf("%s holds %d chars (%s), starts %q", name, len([]rune(got)), how, clipRunes(got, 24)), nil
		}
	}
	if lastErr != nil && got == "" {
		return "", fmt.Errorf("%s could not be filled: %v", name, lastErr)
	}
	return "", fmt.Errorf("%s read back %d chars (%q) instead of the text", name, len([]rune(got)), clipRunes(got, 24))
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func (p *publishRun) fillTitle() (string, error) {
	out, err := p.fill("title", p.titleExpr(), p.spec.Title, false)
	if err != nil && strings.Contains(err.Error(), "read back 0 chars") {
		// A restored editor tab can expose the textarea before its JS is
		// alive: typing and even the value setter then read back empty.
		// fill_title runs before the body, so one fresh navigation is safe
		// and is the difference between a dead restored page and a usable
		// editor (Zhihu repair run_4ce9085c).
		if cur, e := p.eval("location.href"); e == nil && cur != "" {
			if nerr := p.navigate(cur); nerr == nil {
				end := time.Now().Add(10 * time.Second)
				for time.Now().Before(end) {
					if _, oerr := p.observeOnce(); oerr == nil {
						break
					}
					time.Sleep(500 * time.Millisecond)
				}
				out2, err2 := p.fill("title", p.titleExpr(), p.spec.Title, false)
				if err2 == nil {
					out = strings.TrimSpace(out + "; after a fresh editor load: " + out2)
					err = nil
				} else {
					err = fmt.Errorf("%v; after a fresh editor load: %v", err, err2)
				}
			}
		}
	}
	if err != nil {
		return out, err
	}
	if n, max := p.titleOverLimit(); max > 0 && n > max {
		// A submit with an over-long title is refused by the page without
		// leaving the editor (11-11 22:25: a 31-character title on a page
		// counting 31/20 ended as an unconfirmed submit).
		return out, fmt.Errorf("the page allows at most %d characters in the title and it now holds %d (the page shows %d/%d): call publish again with a title= of %d characters or fewer", max, n, n, max, max)
	}
	return out, nil
}

// titleLimitJS reads the title field's own limit: a maxlength, or an
// "n/max" counter next to the field (up to three levels up).
const titleLimitJS = `function() {
	const ml = parseInt(this.getAttribute && this.getAttribute('maxlength') || '', 10);
	const val = (this.value !== undefined ? this.value : this.innerText || '');
	const len = [...val].length;
	if (ml > 0) return JSON.stringify({n: len, max: ml});
	let el = this;
	for (let i = 0; i < 3 && el && el.parentElement; i++) {
		el = el.parentElement;
		const t = (el.innerText || '').slice(0, 400);
		const m = t.match(/(\d{1,4})\s*\/\s*(\d{1,4})(?!\d)/);
		// Only a counter of this field: its first number is the title's length.
		if (m && Math.abs(parseInt(m[1], 10) - len) <= 1) return JSON.stringify({n: parseInt(m[1], 10), max: parseInt(m[2], 10)});
	}
	return '';
}`

// titleOverLimit returns the title length and the page's limit (0: none).
func (p *publishRun) titleOverLimit() (int, int) {
	obj, _ := p.element(p.titleExpr())
	if obj == "" {
		return 0, 0
	}
	v, _ := p.call(obj, titleLimitJS)
	var out struct {
		N   int `json:"n"`
		Max int `json:"max"`
	}
	if v == "" || json.Unmarshal([]byte(v), &out) != nil || out.Max < 4 || out.Max > 2000 {
		return 0, 0
	}
	return out.N, out.Max
}

func (p *publishRun) fillBody() (string, error) {
	if p.bodyKind() == "markdown" {
		out, err := p.fillMarkdown()
		if err == nil {
			return out, nil
		}
		// If markdown was declared but the actual page element is a
		// contenteditable rich-text editor that read back 0 chars, fall back
		// to rich-text filling instead of dead-ending on a mismatched editor.
		if strings.Contains(err.Error(), "read back 0 chars") {
			if obj, _ := p.element(p.bodyExpr()); obj != "" {
				if v, _ := p.call(obj, `function() { return this.isContentEditable ? 'yes' : 'no'; }`); v == "yes" {
					p.kind = "rich"
					goto richOrPlain
				}
			}
		}
		return "", err
	}
richOrPlain:
	// Pictures that went to a gallery (note-style sites) leave a plain
	// caption body: those editors do not keep bold or headings.
	// A multi-paragraph plain body in a contenteditable goes in as <p>
	// paragraphs too: typed Enter keys make <div>/<br> lines that many
	// editors merge or drop, so the article landed as one block.
	paras := !p.doc.rich && strings.Contains(strings.TrimSpace(p.spec.Body), "\n")
	if (p.doc.rich || paras) && !p.gallery {
		obj, _ := p.element(p.bodyExpr())
		if obj != "" {
			if v, _ := p.call(obj, `function() { return this.isContentEditable ? 'yes' : 'no'; }`); v == "yes" {
				p.richFilled = true
				out, err := p.fillRich(obj)
				if err != nil || len(p.doc.anchors) > 0 || (len(p.doc.bold) == 0 && p.doc.headings == 0) {
					return out, err
				}
				// A plain-text editor (note sites) drops every bold and
				// heading: write the plain form with its 【】/• markers
				// instead of failing; partial loss still fails readback.
				if _, n, b, h := p.structureCounts(obj); n == 0 && b == 0 && h == 0 {
					p.richFilled = false
					d, err := p.fill("body", p.bodyExpr(), p.doc.plain, true)
					return d + " (editor keeps no formatting: plain text, key points kept as text)", err
				}
				return out, nil
			}
		}
	}
	if p.doc.rich {
		return p.fill("body", p.bodyExpr(), p.doc.plain, true)
	}
	return p.fill("body", p.bodyExpr(), p.spec.Body, true)
}

// bodyKind is the declared body kind, else what the editor element looks
// like (code/markdown editor, plain field or rich contenteditable).
func (p *publishRun) bodyKind() string {
	if p.spec.BodyKind != "" {
		return p.spec.BodyKind
	}
	if p.kind == "" {
		v, _ := p.eval("(() => {" + publishHelpersJS + " return __kind(__body(" + jsq(p.spec.BodySelector) + ", __title(" + jsq(p.spec.TitleSelector) + "))); })()")
		p.kind = v
	}
	return p.kind
}

var imgAnchorRe = regexp.MustCompile(`\[\[img:\d+(\|[^\]]*)?\]\]\n?`)

// markdownText is the body for a markdown editor: the person's Markdown as
// written (picture anchors removed; the pictures are pasted after), or the
// plain form when the body was HTML.
func (p *publishRun) markdownText() string {
	if strings.HasPrefix(strings.TrimSpace(p.spec.Body), "<") {
		return p.doc.plain
	}
	return strings.TrimSpace(Paragraphize(imgAnchorRe.ReplaceAllString(p.spec.Body, "")))
}

// fillMarkdown writes the Markdown source into the markdown editor, first
// through the editor's own API (CodeMirror 5/6 hold the document; no key
// handling runs), else one trusted insert (typed keys would continue lists
// and quotes), else a text paste. A read-back that holds the text but
// gained quote lines (a "> " carried onto every following line) or lost
// picture links counts as a failed method. The editor stays the same.
func (p *publishRun) fillMarkdown() (string, error) {
	text := p.markdownText()
	obj, err := p.element(p.bodyExpr())
	if err != nil || obj == "" {
		return "", fmt.Errorf("no body field found; pass body_selector")
	}
	if before, _ := p.call(obj, readValueFn); strings.TrimSpace(before) != "" {
		p.mdCarryLinks = markdownImageURLs(before)
		files := p.markdownPicturePlanCount()
		if holdsClean(before, text) && bodyComplete(before, text) == nil && markdownDrift(text, before) == "" && markdownImageRefCount(before) == files && len(markdownImageURLs(before)) == files {
			return fmt.Sprintf("markdown draft already holds %d chars with %d picture link(s); nothing re-written", len([]rune(before)), files), nil
		}
	}
	var got, why string
	for _, how := range []string{"api", "insert", "paste"} {
		switch how {
		case "api":
			v, _ := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishMarkdownAPIFn, "arguments": []map[string]interface{}{{"value": text}}, "returnByValue": true})
			if !strings.Contains(string(v), "set") {
				continue
			}
		case "insert":
			if err := p.focusAndClear(obj); err != nil {
				why = err.Error()
				continue
			}
			if _, err := p.send("Input.insertText", map[string]interface{}{"text": text}); err != nil {
				why = err.Error()
				continue
			}
		case "paste":
			if err := p.focusAndClear(obj); err != nil {
				why = err.Error()
				continue
			}
			_ = p.pasteHTML(obj, "", text)
		}
		time.Sleep(300 * time.Millisecond)
		got, _ = p.call(obj, readValueFn)
		if !holds(got, text) {
			why = fmt.Sprintf("read back %d chars (%q)", len([]rune(got)), clipRunes(got, 24))
			continue
		}
		if err := bodyComplete(got, text); err != nil {
			why = err.Error()
			continue
		}
		if w, g := paraCount(text), paraCount(got); w > 2 && g*2 < w {
			why = fmt.Sprintf("the editor kept %d of %d paragraph(s) (blank lines lost)", g, w)
			continue
		}
		if bad := markdownDrift(text, got); bad != "" {
			why = bad
			continue
		}
		return fmt.Sprintf("markdown body holds %d chars (%s)", len([]rune(got)), how), nil
	}
	return "", fmt.Errorf("markdown body: %s", why)
}

// publishMarkdownAPIFn sets a CodeMirror document through its API.
const publishMarkdownAPIFn = `function(v){ let e = this; for (let i = 0; e && i < 4; i++, e = e.parentElement) { if (e.CodeMirror && e.CodeMirror.setValue) { e.CodeMirror.setValue(v); return 'set5'; } if (e.cmView && e.cmView.view) { const view = e.cmView.view; view.dispatch({changes: {from: 0, to: view.state.doc.length, insert: v}}); return 'set6'; } } return 'none'; }`

// markdownDrift names what an editor added or dropped while taking the
// source: more quote lines, or fewer picture links than written.
func markdownDrift(want, got string) string {
	q := func(s string) int {
		n := 0
		for _, ln := range strings.Split(s, "\n") {
			if strings.HasPrefix(strings.TrimSpace(ln), ">") {
				n++
			}
		}
		return n
	}
	if gq, wq := q(got), q(want); gq > wq+1 {
		return fmt.Sprintf("the editor turned %d line(s) into quotes (the text has %d)", gq, wq)
	}
	im := regexp.MustCompile(`!\[[^\]]*\]\(`)
	if g, w := len(im.FindAllString(got, -1)), len(im.FindAllString(want, -1)); g < w {
		return fmt.Sprintf("the editor kept %d of %d picture link(s)", g, w)
	}
	return ""
}

// bodyWant is the text the body editor must hold.
func (p *publishRun) bodyWant() string {
	if p.bodyKind() == "markdown" {
		return p.markdownText()
	}
	switch {
	case p.richFilled:
		return p.doc.text
	case p.doc.rich:
		return p.doc.plain
	}
	return p.spec.Body
}

// uploadOrInline: pictures anchored in the body of a rich editor go in at
// their anchors during fill_body instead of through a file input.
func (p *publishRun) uploadOrInline() (string, error) {
	gallery := p.spec.ImageMode == "gallery" // the profile says pictures go to a gallery input
	if !gallery && p.bodyKind() == "markdown" && p.spec.Body != "" && isImageExt(fileExt(p.spec.Files)) {
		p.pasteLater = true
		return fmt.Sprintf("%d picture(s) are pasted into the markdown editor after the text", len(p.spec.Files)), nil
	}
	if !gallery && len(p.doc.anchors) > 0 && (p.spec.ImageMode == "paste" || p.spec.ImageMode == "input_paste" || p.canPasteImages()) {
		return fmt.Sprintf("%d picture(s) go into the body at their anchors", len(p.doc.anchors)), nil
	}
	out, err := p.upload()
	p.gallery = err == nil && !p.pasteLater
	return out, err
}

// verifyAll is verify plus, for a rich article that opened as its own page,
// a re-read of its pictures and formatting.
func (p *publishRun) verifyAll() (string, error) {
	out, err := p.verify()
	if err == nil && p.lazyImages {
		if sum, lerr := p.checkLazyImages(); lerr != nil {
			p.incomplete.Store(lerr.Error())
			return out, fmt.Errorf("published at %s but %v", p.rep.ResultURL, lerr)
		} else {
			out += "; " + sum
		}
	}
	if err != nil || !p.richFilled || p.rep.PostID != "" || (p.spec.VerifyURL != "" && strings.TrimRight(p.rep.ResultURL, "/") == strings.TrimRight(p.spec.VerifyURL, "/")) {
		return out, err
	}
	sum, cerr := p.checkPublished()
	if cerr != nil && len(p.lastMissing) > 0 && p.spec.EditURL != "" {
		rs, rerr := p.repair(append([]int(nil), p.lastMissing...))
		if rerr == nil {
			return out + "; " + sum + "; " + rs, nil
		}
		cerr = fmt.Errorf("%v (repair failed: %v)", cerr, rerr)
	}
	if cerr != nil {
		p.incomplete.Store(cerr.Error())
		return out + "; " + sum, fmt.Errorf("published at %s but %v", p.rep.ResultURL, cerr)
	}
	return out + "; " + sum, nil
}

func (p *publishRun) readback() (string, error) {
	var parts []string
	if p.spec.Title != "" {
		obj, _ := p.element(p.titleExpr())
		got, _ := p.call(obj, readValueFn)
		if obj == "" || !holdsClean(got, p.spec.Title) {
			return "", fmt.Errorf("title no longer holds the text (%q)", clipRunes(got, 24))
		}
		parts = append(parts, fmt.Sprintf("title %d chars", len([]rune(got))))
	}
	if p.spec.Body != "" {
		obj, _ := p.element(p.bodyExpr())
		got, _ := p.call(obj, readValueFn)
		if obj == "" || !holdsClean(got, p.bodyWant()) {
			return "", fmt.Errorf("body no longer holds the text (%d chars)", len([]rune(got)))
		}
		if p.bodyKind() == "markdown" {
			if err := bodyComplete(got, p.bodyWant()); err != nil {
				return "", fmt.Errorf("%v; nothing was submitted", err)
			}
			if err := p.checkMarkdownLinks(got); err != nil {
				return "", fmt.Errorf("%v; nothing was submitted", err)
			}
		}
		parts = append(parts, fmt.Sprintf("body %d chars", len([]rune(got))))
		if p.gallery && p.spec.MinImages > 0 && !p.lazyImages {
			// Pictures outside the body (their upload was confirmed by the
			// network): the page must still show them; an editor that
			// cleared them on fill dropped them.
			st := p.state()
			if n := st.Imgs + st.Bg; n < p.spec.MinImages {
				return "", fmt.Errorf("the page shows %d of the %d planned picture(s): pictures were dropped; nothing was submitted", n, p.spec.MinImages)
			}
		}
		if want := p.wantImages(); want > 0 {
			// Pasted pictures are checked for storage by the rich
			// read-back (they upload after the paste).
			n := p.imgCount(obj)
			if n < want {
				return "", fmt.Errorf("the body shows %d of the %d planned picture(s): pictures were dropped; nothing was submitted", n, want)
			}
			if n > want {
				return "", fmt.Errorf("the body shows %d pictures but the plan has %d: a retry duplicated pictures; nothing was submitted", n, want)
			}
			parts = append(parts, fmt.Sprintf("%d/%d picture(s)", n, want))
		}
		if p.richFilled {
			sum, err := p.checkStructure(obj, "editor")
			if err != nil {
				return "", fmt.Errorf("%v; nothing was submitted", err)
			}
			parts = append(parts, sum)
			if err := p.waitSaved(); err != nil {
				return "", fmt.Errorf("%v; nothing was submitted", err)
			}
		}
	}
	return strings.Join(parts, ", ") + " verified", nil
}

// wantImages is how many pictures the body must show before the submit:
// every file that went into the body (anchors or paste), and never fewer
// than the plan's MinImages. Gallery pictures are checked at upload.
func (p *publishRun) wantImages() int {
	want := 0
	if !p.gallery && (p.imagesPlaced > 0 || p.pasteLater) {
		want = len(p.spec.Files)
	}
	if p.spec.MinImages > want && !p.gallery {
		want = p.spec.MinImages
	}
	return want
}

// domNode is the part of a CDP DOM node the text search needs.
type domNode struct {
	BackendNodeID int        `json:"backendNodeId"`
	NodeType      int        `json:"nodeType"`
	NodeName      string     `json:"nodeName"`
	NodeValue     string     `json:"nodeValue"`
	Attributes    []string   `json:"attributes"`
	Children      []*domNode `json:"children"`
	ShadowRoots   []*domNode `json:"shadowRoots"`
	ContentDoc    *domNode   `json:"contentDocument"`
}

func (n *domNode) attr(k string) string {
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if n.Attributes[i] == k {
			return n.Attributes[i+1]
		}
	}
	return ""
}

func (n *domNode) text() string {
	if n.NodeType == 3 {
		return n.NodeValue
	}
	if n.NodeName == "STYLE" || n.NodeName == "SCRIPT" {
		return ""
	}
	var b strings.Builder
	for _, c := range n.ShadowRoots {
		b.WriteString(c.text())
	}
	for _, c := range n.Children {
		b.WriteString(c.text())
	}
	return b.String()
}

// findByText walks the whole DOM, every shadow root (closed too) and
// same-process frames, for clickable nodes whose text is exactly one of texts.
func (p *publishRun) findByText(texts []string, buttonsOnly bool) ([]*domNode, error) {
	want := map[string]bool{}
	for _, t := range texts {
		want[normText(t)] = true
	}
	return p.findWhere(func(_ *domNode, txt string) bool { return want[txt] }, buttonsOnly)
}

// findWhere walks the DOM like findByText with a label test.
func (p *publishRun) findWhere(ok func(n *domNode, txt string) bool, buttonsOnly bool) ([]*domNode, error) {
	raw, err := p.send("DOM.getDocument", map[string]interface{}{"depth": -1, "pierce": true})
	if err != nil {
		return nil, err
	}
	var doc struct {
		Root *domNode `json:"root"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var hits []*domNode
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if n == nil {
			return
		}
		if n.NodeType == 1 {
			clickable := n.NodeName == "BUTTON" || n.NodeName == "A" || n.attr("role") == "button" || (n.NodeName == "INPUT" && (n.attr("type") == "submit" || n.attr("type") == "button"))
			if !buttonsOnly {
				clickable = clickable || n.NodeName == "DIV" || n.NodeName == "SPAN" || n.NodeName == "LABEL"
			}
			txt := normText(n.text())
			if n.NodeName == "INPUT" {
				txt = normText(n.attr("value"))
			}
			if clickable && txt != "" && ok(n, txt) && n.attr("disabled") == "" && n.attr("aria-disabled") != "true" {
				hits = append(hits, n)
			}
		}
		for _, c := range n.ShadowRoots {
			walk(c)
		}
		for _, c := range n.Children {
			walk(c)
		}
		walk(n.ContentDoc)
	}
	walk(doc.Root)
	return hits, nil
}

func (p *publishRun) boxCenter(params map[string]interface{}) (float64, float64, error) {
	_, _ = p.send("DOM.scrollIntoViewIfNeeded", params)
	raw, err := p.send("DOM.getBoxModel", params)
	if err != nil {
		return 0, 0, err
	}
	var bm struct {
		Model struct {
			Border []float64 `json:"border"`
			Width  float64   `json:"width"`
			Height float64   `json:"height"`
		} `json:"model"`
	}
	if err := json.Unmarshal(raw, &bm); err != nil || len(bm.Model.Border) < 8 || bm.Model.Width == 0 || bm.Model.Height == 0 {
		return 0, 0, fmt.Errorf("element has no box (hidden)")
	}
	q := bm.Model.Border
	return (q[0] + q[4]) / 2, (q[1] + q[5]) / 2, nil
}

func (p *publishRun) mouseClick(x, y float64) error {
	for _, t := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		ev := map[string]interface{}{"type": t, "x": x, "y": y, "button": "left", "clickCount": 1}
		if t == "mouseMoved" {
			ev["button"] = "none"
			ev["clickCount"] = 0
		}
		if _, err := p.send("Input.dispatchMouseEvent", ev); err != nil {
			return err
		}
	}
	return nil
}

func (p *publishRun) clickObject(obj string) error {
	// The centre of a tall editor is often outside the viewport even after
	// DOM.scrollIntoViewIfNeeded: clicking there never focuses the editor,
	// so Ctrl+A/Backspace does not clear it and the retry appends a second
	// copy. Click the centre of the part actually visible instead.
	if x, y, ok := p.visiblePoint(obj); ok {
		return p.mouseClick(x, y)
	}
	x, y, err := p.boxCenter(map[string]interface{}{"objectId": obj})
	if err != nil {
		return err
	}
	return p.mouseClick(x, y)
}

func (p *publishRun) visiblePoint(obj string) (float64, float64, bool) {
	v, err := p.call(obj, `function(){ try { this.scrollIntoView({block: 'nearest', inline: 'nearest'}); } catch (e) {} const r = this.getBoundingClientRect(); const x1 = Math.max(r.left, 1), x2 = Math.min(r.right, window.innerWidth - 1); const y1 = Math.max(r.top, 1), y2 = Math.min(r.bottom, window.innerHeight - 1); if (!(x1 < x2 && y1 < y2)) return ''; return JSON.stringify({x: (x1 + x2) / 2, y: (y1 + y2) / 2}); }`)
	if err != nil || v == "" {
		return 0, 0, false
	}
	var pt struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if json.Unmarshal([]byte(v), &pt) != nil || pt.X <= 0 || pt.Y <= 0 {
		return 0, 0, false
	}
	return pt.X, pt.Y, true
}

// submitVerbs start a submit button's label on sites without a profile
// ("发布文章", "Publish now", "确定并发布"); submitNot marks look-alikes.
var (
	submitVerbs = []string{"发布", "发表", "发送", "提交", "确定并发布", "确认发布", "立即发布", "publish", "post", "submit", "send"}
	submitNot   = regexp.MustCompile(`(?i)设置|草稿|预览|定时|取消|保存|评论|回复|setting|draft|preview|schedul|cancel|save|comment|reply`)
)

// clickSubmit presses the submit button: an exact text first; without a
// declared text, the newest visible button whose short label starts with a
// submit verb.
func (p *publishRun) clickSubmit() error {
	id, err := p.submitControl()
	if err != nil {
		return err
	}
	return p.clickBackendNode(id)
}

// submitControl is the backend node the next submit click would press: the
// newest visible submit button, so a panel's own confirm (added after the
// editor's button) is the one named. Declared SubmitTexts are tried first; if
// none match on the live page (e.g. a site renamed its button or a caller
// carried over a label from another site), it falls back to generic submit-verb
// discovery so any site's visible submit button is still found.
func (p *publishRun) submitControl() (int, error) {
	pickVisible := func(hits []*domNode) int {
		for i := len(hits) - 1; i >= 0; i-- {
			if _, _, berr := p.boxCenter(map[string]interface{}{"backendNodeId": hits[i].BackendNodeID}); berr == nil {
				return hits[i].BackendNodeID
			}
		}
		return 0
	}
	if !p.discoverSubmit && len(p.spec.SubmitTexts) > 0 {
		hits, err := p.findByText(p.spec.SubmitTexts, true)
		if err != nil {
			return 0, err
		}
		if id := pickVisible(hits); id != 0 {
			return id, nil
		}
	}
	want := map[string]bool{}
	for _, t := range p.spec.SubmitTexts {
		want[normText(t)] = true
	}
	hits, err := p.findWhere(func(n *domNode, txt string) bool {
		if want[txt] {
			return true
		}
		// Links are navigation ("Posts", "Published (3)"): exact only.
		if n.NodeName == "A" || len([]rune(txt)) > 10 || submitNot.MatchString(txt) {
			return false
		}
		low := strings.ToLower(txt)
		for _, v := range submitVerbs {
			if strings.HasPrefix(low, v) {
				return true
			}
		}
		return false
	}, true)
	if err != nil {
		return 0, err
	}
	if id := pickVisible(hits); id != 0 {
		return id, nil
	}
	return 0, fmt.Errorf("no visible enabled submit button (tried %q and labels starting with a submit verb); pass submit_texts", strings.Join(p.spec.SubmitTexts, "/"))
}

// markSubmitOverlays remembers every element already in the document. The
// memory is a WeakSet, not an attribute, so it cannot be copied into the
// published article. A control added by the click sits in a parent that is
// not in that set. A re-rendered button keeps its existing parent.
func (p *publishRun) markSubmitOverlays() {
	_, _ = p.eval(`window.__mcBefore = new WeakSet(); document.querySelectorAll('*').forEach(e => window.__mcBefore.add(e))`)
}

// submitInNewOverlay reports a submit button whose parent element was not
// in the document when the click started. A button node replaced inside a
// parent that was already there is the same control.
func (p *publishRun) submitInNewOverlay() bool {
	out, err := p.eval(submitNewOverlayJS)
	return err == nil && strings.TrimSpace(out) == "yes"
}

func (p *publishRun) clickMarkedSubmit() error {
	obj, err := p.element(`window.__mcSubmit`)
	if err != nil || obj == "" {
		return fmt.Errorf("the new submit control could not be pressed")
	}
	x, y, err := p.boxCenter(map[string]interface{}{"objectId": obj})
	if err != nil {
		return err
	}
	return p.mouseClick(x, y)
}

const submitNewOverlayJS = `(() => {
  const vis = e => { const r = e.getBoundingClientRect(), s = getComputedStyle(e);
    return r.width > 0 && r.height > 0 && s.visibility !== 'hidden' && s.display !== 'none' && Number(s.opacity) !== 0; };
  const verb = /^(发布|发表|发送|提交|确定并发布|确认发布|立即发布|publish|post|submit|send)/i;
  const skip = /设置|草稿|预览|定时|取消|保存|评论|回复|setting|draft|preview|schedul|cancel|save|comment|reply/i;
  const btn = [...document.querySelectorAll('button,[role=button]')].filter(vis).reverse().find(b => {
    const parent = b.parentElement;
    if (!parent || (window.__mcBefore && window.__mcBefore.has(parent))) return false;
    const t = (b.innerText || '').replace(/\s+/g, ' ').trim();
    return t && [...t].length <= 10 && verb.test(t) && !skip.test(t);
  });
  if (!btn) return '';
  window.__mcSubmit = btn;
  return 'yes';
})()`

func (p *publishRun) clickBackendNode(id int) error {
	x, y, err := p.boxCenter(map[string]interface{}{"backendNodeId": id})
	if err != nil {
		return err
	}
	return p.mouseClick(x, y)
}

// clickText clicks the last visible node with that exact text.
func (p *publishRun) clickText(texts []string, buttonsOnly bool) error {
	hits, err := p.findByText(texts, buttonsOnly)
	if err != nil {
		return err
	}
	for i := len(hits) - 1; i >= 0; i-- {
		x, y, err := p.boxCenter(map[string]interface{}{"backendNodeId": hits[i].BackendNodeID})
		if err != nil {
			continue
		}
		return p.mouseClick(x, y)
	}
	return fmt.Errorf("no visible enabled button with text %q (searched all shadow roots)", strings.Join(texts, "/"))
}

// publishSuccessTexts: generic discovery default; a site profile names its
// own. Only text new since the click is searched.
var publishSuccessTexts = []string{"发布成功", "已发布", "发表成功", "Published", "published successfully"}

// saysAny: the first of texts found in s ("" when none).
// publishToastWatchJS records text that nodes added after the click carry.
const publishToastWatchJS = `(() => { if (!document.body) return 'none'; window.__mcAdded = []; if (window.__mcObs) window.__mcObs.disconnect(); window.__mcObs = new MutationObserver(ms => { for (const m of ms) for (const n of m.addedNodes) { const t = ((n.innerText !== undefined ? n.innerText : n.textContent) || '').trim(); if (t && t.length < 200 && window.__mcAdded.length < 200) window.__mcAdded.push(t); } }); window.__mcObs.observe(document.body, {childList: true, subtree: true}); return 'ok'; })()`

// toastSays: a success text among the nodes added since the click.
func (p *publishRun) toastSays() string {
	v, err := p.evalWithin("(window.__mcAdded || []).join(' | ')", 2*time.Second)
	if err != nil || v == "" {
		return ""
	}
	return saysAny(v, p.spec.SuccessTexts)
}

func saysAny(s string, texts []string) string {
	for _, t := range texts {
		if t != "" && strings.Contains(strings.ToLower(s), strings.ToLower(t)) {
			return t
		}
	}
	return ""
}

func (p *publishRun) see(u string) {
	if u == "" {
		return
	}
	if p.seen == nil {
		p.seen = map[string]bool{}
	}
	p.seen[u] = true
}

// hasEditor: the page still shows the body (or title) editor; an error when
// the page does not answer within d.
func (p *publishRun) hasEditor(d time.Duration) (bool, error) {
	out, err := p.evalWithin("(() => {"+publishHelpersJS+" const t = __title("+jsq(p.spec.TitleSelector)+"); return String(!!(__body("+jsq(p.spec.BodySelector)+", t) || t)); })()", d)
	if err != nil {
		return false, err
	}
	return out == "true", nil
}

func (p *publishRun) submit() (string, error) {
	if p.spec.BeforeSubmit != nil {
		// The caller's last word before a consequential click (e.g. the
		// attempt still holds its goal); refusing leaves nothing submitted.
		if err := p.spec.BeforeSubmit(); err != nil {
			return "", fmt.Errorf("not submitted: %v", err)
		}
	}
	before, _ := p.eval("document.body ? document.body.innerText.slice(0, 20000) : ''")
	// Submit is one state, not a timer: every expected picture has a remote
	// URL, no upload request is in flight, and no progress element is busy.
	if err := p.waitEditorReady(); err != nil {
		return "", err
	}
	// Settings that are inline in the editor page (not a post-click dialog)
	// must be complete before the first click; otherwise the click only
	// validates them and no publish write goes out.
	inlineSettings := p.fillInlineSettings()
	if inlineSettings != "" {
		p.lastEdit = time.Now()
		if err := p.waitSaved(); err != nil {
			return "", fmt.Errorf("inline publish settings (%s) were not saved: %v; nothing was submitted", inlineSettings, err)
		}
	}
	// Set before the click: a page that freezes on publish never answers it.
	closed := p.closeOverlays()
	if err := p.waitEditorReady(); err != nil {
		return "", err
	}
	p.see(p.pageURL())
	// Toasts ("published") can live for a second or two, shorter than one
	// poll that also waits on hasEditor: record text added after the click.
	_, _ = p.eval(publishToastWatchJS)
	_, _ = p.evalWithin(publishPanelMarkJS, 3*time.Second)
	p.submitClicked.Store(true)
	clickedAt := time.Now()
	p.clickedAt = clickedAt
	p.markSubmitOverlays()
	if err := p.clickSubmit(); err != nil {
		if strings.Contains(err.Error(), "timeout") {
			// The page froze inside the click handler: the click went
			// in and its outcome is unknown, so it may not be repeated.
			p.clickHung = true
		}
		return "", err
	}
	confirmed := false
	extra, panels, panelAttempts := 0, 0, 0
	panelNote := ""
	lastClick := time.Now()
	submitSince := clickedAt
	// The step budget is the safety cap. The loop ends when the outcome
	// is decided, not when a second, longer timer expires.
	deadline := time.Now().Add(p.spec.StepBudget)
	for time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		panelChecked, panelOpen := false, false
		isOpenPanel := func() bool {
			if !panelChecked {
				panelOpen = p.hasOpenPanel()
				panelChecked = true
			}
			return panelOpen
		}
		// The site's answer to the publish write is the signal: a refused
		// write ends the wait with the site's own reason. While a settings
		// panel is still open and unconfirmed (e.g. pressing Enter in a tag
		// input triggered a native <form> POST to the editor HTML URL -> 405),
		// let handlePanel fill and confirm the panel first rather than
		// aborting on a pre-confirm error.
		if p.net != nil {
			if f := p.net.failedSince(submitSince); len(f) > 0 {
				if panels > 0 || !isOpenPanel() {
					return "", fmt.Errorf("clicked submit and the site refused it: %s; %s", strings.Join(f, "; "), p.afterSubmitState(clickedAt))
				}
			}
		}
		if m := p.toastSays(); m != "" {
			p.toastSeen = m
			return "page says " + m, nil
		}
		url := p.pageURL()
		if p.spec.SuccessURL != "" && url != "" && !p.seen[url] {
			if re, err := regexp.Compile(p.spec.SuccessURL); err == nil && re.MatchString(url) {
				return "page is the post: " + url, nil
			}
		}
		// A URL the editor never had, on a page without the editor, is the
		// post (an autosave also renames the editor's URL, and the editor
		// stays on the page then).
		if url != "" && !p.seen[url] {
			if ed, err := p.hasEditor(3 * time.Second); err != nil || !ed {
				return "page left the editor: " + url, nil
			}
			p.see(url)
		}
		txt, _ := p.evalWithin("document.body ? document.body.innerText.slice(0, 20000) : ''", 3*time.Second)
		if m := saysAny(newText(before, txt), p.spec.SuccessTexts); m != "" {
			p.toastSeen = m
			return "page says " + m, nil
		}
		if !confirmed && !p.panelConfirmed && len(p.spec.ConfirmTexts) > 0 && !isOpenPanel() {
			if p.clickText(p.spec.ConfirmTexts, true) == nil {
				confirmed = true
				lastClick = time.Now()
				submitSince = lastClick
			}
		}
		// Many sites answer the first click with a settings panel holding
		// required fields and its own publish button: fill and confirm it.
		if panels < 3 && panelAttempts < 3 && time.Since(lastClick) > 1500*time.Millisecond {
			if d, ok := p.handlePanel(); d != "" {
				panelNote = d
				panelAttempts++
				lastClick = time.Now()
				if ok {
					panels++
					p.panelConfirmed = true
					submitSince = lastClick
					continue
				}
			}
		}
		// A submit button inside a dialog that was not on the page before
		// the click is that dialog's own confirm, pressed once. A changed
		// node id is not a new control. A write already sent is never
		// clicked again, and without a network observer there is no second click.
		writes, drafts := 0, 0
		if p.net != nil {
			writes = len(p.net.submitWritesSince(clickedAt))
			drafts = p.net.draftWritesSince(clickedAt)
		}
		quiet := submitClickAgain(p.net != nil, writes, drafts, extra)
		if time.Since(lastClick) > 1500*time.Millisecond && !p.panelConfirmed && panelNote == "" && quiet && p.submitInNewOverlay() {
			extra++
			lastClick = time.Now()
			if err := p.clickMarkedSubmit(); err != nil {
				return "", err
			}
			continue
		}
		// One outcome. A second click of the editor's own button happens
		// only when the list was read, the post is not on it, the editor
		// is ready, and this click sent no publish write.
		facts := p.observeSubmit(clickedAt, true)
		switch submitOutcome(facts) {
		case submitPublished:
			return "submit outcome published", nil
		case submitPending:
			continue
		case submitInEditor:
			if !quiet || p.panelConfirmed || panelNote != "" {
				return "", fmt.Errorf("submit outcome still-in-editor: the platform's list does not contain the post; %s", p.afterSubmitState(clickedAt))
			}
			if ready, _ := editorReady(p.editorFacts()); !ready {
				continue
			}
			extra++
			lastClick = time.Now()
			if err := p.clickSubmit(); err != nil {
				return "", err
			}
		default:
			// Unknown is not a retry. Keep watching for a published signal
			// until the step budget, and do not click again.
		}
	}
	after, _ := p.eval("document.body ? document.body.innerText.slice(0, 20000) : ''")
	state := p.afterSubmitState(clickedAt)
	// A JSON answer that refused the write (GraphQL errors, success:false
	// behind HTTP 200) is the site's reason when nothing else answered.
	if r := p.net.refusedSince(clickedAt); len(r) > 0 {
		state = "the site refused it: " + strings.Join(r, "; ") + "; " + state
	}
	if closed != "" {
		state = "before the click: " + closed + "; " + state
	}
	if panelNote != "" {
		state = panelNote + "; " + state
	}
	if inlineSettings != "" {
		state = "inline settings filled: " + inlineSettings + "; " + state
	}
	if n := p.blockingNotices(); n != "" {
		state = "the page shows a blocking notice: " + n + "; " + state
	}
	if said := newLines(before, after); said != "" {
		return "", fmt.Errorf("clicked submit but the page neither left the editor nor said it was published; after the click it showed: %q; %s", clipRunes(said, 200), state)
	}
	return "", fmt.Errorf("clicked submit but the page neither left the editor nor said it was published; %s", state)
}

// dialogAccept decides what a JavaScript dialog freezing the page means for
// this publish run. Before the submit click the editor holds the run's
// unsubmitted writing: a beforeunload is a navigation the run did not ask
// for, and cancelling it keeps the content. After the click the opposite
// holds — the navigation out of the editor is the success redirect itself,
// so it is accepted (CSDN 2026-11-30: the dirty editor's Leave-site dialog
// blocked that redirect after the click; the panel stayed open, no submit
// button answered, and the run ended unconfirmed over a written post).
func (p *publishRun) dialogAccept() bool {
	return p.submitClicked.Load() || p.navIntent.Load() > 0
}

func (p *publishRun) settleDialog() {
	_, _ = p.send("Page.handleJavaScriptDialog", map[string]interface{}{"accept": p.dialogAccept()})
}

// evalWithin is eval bounded by d: a page that navigates away or freezes
// right after a submit may never answer Runtime.evaluate.
func (p *publishRun) evalWithin(expr string, d time.Duration) (string, error) {
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() { s, err := p.eval(expr); ch <- res{s, err} }()
	select {
	case r := <-ch:
		return r.s, r.err
	case <-time.After(d):
		// A JS dialog (beforeunload, alert) blocks every evaluate.
		go p.settleDialog()
		return "", fmt.Errorf("page did not answer in %s", d)
	}
}

// pageURL reads the current URL from the browser's navigation history
// (answered by the browser even while the page's JS is busy), falling back
// to a bounded location.href.
func (p *publishRun) pageURL() string {
	type res struct{ u string }
	ch := make(chan res, 1)
	go func() {
		raw, err := p.send("Page.getNavigationHistory", map[string]interface{}{})
		var h struct {
			CurrentIndex int `json:"currentIndex"`
			Entries      []struct {
				URL string `json:"url"`
			} `json:"entries"`
		}
		if err == nil && json.Unmarshal(raw, &h) == nil && h.CurrentIndex >= 0 && h.CurrentIndex < len(h.Entries) {
			ch <- res{h.Entries[h.CurrentIndex].URL}
			return
		}
		ch <- res{""}
	}()
	select {
	case r := <-ch:
		if r.u != "" {
			return r.u
		}
	case <-time.After(3 * time.Second):
	}
	u, _ := p.evalWithin("location.href", 3*time.Second)
	return u
}

func (p *publishRun) navigate(url string) error {
	// This navigation is the run's own decision: a beforeunload against it is
	// always in the way, so the intent is marked before the dialog can open
	// and every settling (the watcher, the loop below) accepts it.
	p.navIntent.Add(1)
	defer p.navIntent.Add(-1)
	if _, err := p.send("Page.navigate", map[string]interface{}{"url": url}); err != nil {
		return err
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(400 * time.Millisecond)
		st, err := p.eval("document.readyState + ' ' + location.href")
		if err != nil {
			go p.settleDialog()
			continue
		}
		if strings.HasPrefix(st, "complete ") && !strings.Contains(st, " about:blank") {
			return nil
		}
	}
	return fmt.Errorf("verify page did not load")
}

// verify finds evidence that the post is published, in this order: an id
// or link in the answer to the submission write, the page the submit
// landed on being the post (a new URL without the editor, or the profile's
// success_url), the account's post list API (verify_api), the account's
// post list page (verify_url). A page that still shows the editor is never
// the post. Without any of them the run is not called published.
func (p *publishRun) verify() (string, error) {
	key := clipRunes(p.spec.Title, 12)
	if key == "" {
		key = clipRunes(p.spec.Body, 12)
	}
	p.net.settleAnswers(p.clickedAt, 5*time.Second)
	if id, link := p.net.evidenceSince(p.clickedAt); id != "" || link != "" {
		if id != "" && !publishPostIDFits(p.spec, id) {
			// A cross-site retry can answer inside this publish call's time
			// window. A foreign or draft-shaped id is not evidence here; a
			// direct public link in the same answer still is.
			id = ""
		}
		// An article id alone is not the public post. CSDN's save answer is
		// {"data":{"id":"170775764"}} with no URL; the success page and the
		// account cookie still have to build https://blog.csdn.net/{user}/article/details/{id}.
		// Stopping on the id left the reply with no link.
		resolved := resolvePostLink(p.spec.PostURL, id, absolutePageURL(link, p.pageURL()), "")
		if resolved == "" && id != "" && strings.Contains(p.spec.PostURL, "{user}") {
			resolved = resolvePostLink(p.spec.PostURL, id, "", p.accountName())
		}
		if resolved != "" {
			p.rep.PostID = id
			p.rep.ResultURL = resolved
			p.rep.Evidence = "response"
			// The answer named the post; the page still says whether it
			// is public yet (CSDN: 审核中).
			p.notePending()
			return fmt.Sprintf("the site answered the submit with post id %q %s", id, resolved), nil
		}
		if id != "" {
			p.rep.PostID = id
		}
	}
	// Sites whose success page is not the post itself (a post_url template
	// builds the public link from its id): wait for that page briefly.
	if p.spec.PostURL != "" {
		if u := p.waitSuccessURL(8 * time.Second); u != "" {
			if out, ok := p.successPagePost(u); ok {
				p.rep.Evidence = "redirect"
				return out, nil
			}
		}
	}
	if u := p.pageURL(); u != "" {
		success := false
		if p.spec.SuccessURL != "" && !p.seen[u] {
			// A success page the tab already showed before this run's
			// click is an earlier post's (run_6fa834e0 started on the
			// previous CSDN success page).
			if re, err := regexp.Compile(p.spec.SuccessURL); err == nil && re.MatchString(u) {
				success = true
			}
		}
		ed, err := p.hasEditor(3 * time.Second)
		if success || (err == nil && !ed && !p.seen[u]) {
			if out, cerr := p.checkResult(key, 6*time.Second, false); cerr == nil {
				p.rep.Evidence = "redirect"
				return out, nil
			}
		}
	}
	// A lazy-upload site confirms the post through the submit answer: the
	// remote pictures it names are already stored on the server, so the post
	// is out even when the answer names no id and no link (the site keeps
	// the id to itself). Without this the run reported "no evidence of the
	// post" for a post that was published (2026-12-06).
	if p.lazyImages && p.spec.VerifyURL == "" && p.spec.VerifyAPI == "" {
		if sum, err := p.checkLazyImages(); err == nil {
			p.rep.Evidence = "response"
			return sum, nil
		}
	}
	if p.spec.VerifyAPI != "" {
		out, err := p.checkAPI(key)
		if err == nil {
			p.rep.Evidence = "list_api"
			return out, nil
		}
		if p.spec.VerifyURL == "" {
			return "", err
		}
	}
	if p.spec.VerifyURL == "" {
		u := p.pageURL()
		if publishSubmittedURL.MatchString(u) {
			return "", fmt.Errorf("the site confirmed the submit in its URL (%s), so the post IS submitted: do NOT publish again. It is not confirmed yet: read it back once from the account's own post list (the site profile's verify_url) and reply with its link; a post still under review may not open publicly yet", u)
		}
		return "", fmt.Errorf("no evidence of the post: the site's answer carried no id, the page %s did not become the post, and no post list (verify_url / verify_api) is known for this site", u)
	}
	if err := p.navigate(p.spec.VerifyURL); err != nil {
		return "", err
	}
	out, err := p.checkResult(key, minDur(p.spec.StepBudget, 25*time.Second), true)
	if err == nil {
		p.rep.Evidence = "list"
	}
	return out, err
}

// publishAPIFindJS fetches a JSON list with the page's session and returns
// the records whose text contains the title key. The caller keeps the
// record whose text is this title, not the first record that shares the
// opening.
const publishAPIFindJS = `(async (url, key) => {
  const n = s => String(s || '').replace(/\s+/g, '');
  let j, status = 0;
  try { const r = await fetch(url, {credentials: 'include'}); status = r.status; j = await r.json(); } catch (e) { return JSON.stringify({err: String(e).slice(0, 120)}); }
  const idKeys = ['article_id','articleId','post_id','postId','note_id','noteId','aid','cvid','id'];
  const urlKeys = ['url','link','article_url','share_url','post_url'];
  const hits = [];
  let arrays = 0;
  const listKey = /^(data|list|items|records?|rows|articles?|notes?|posts?|results?|entries)$/i;
  const walk = (x, d, key) => {
    if (Array.isArray(x)) {
      let objectRows = 0;
      for (const v of x.slice(0, 5)) if (v && typeof v === 'object' && !Array.isArray(v)) objectRows++;
      if (!/error/i.test(key || '') && (!key || listKey.test(key) || objectRows > 0)) arrays++;
    }
    if (hits.length >= 24 || !x || typeof x !== 'object' || d > 8) return;
    if (!Array.isArray(x)) {
      const texts = [];
      for (const v of Object.values(x)) if (typeof v === 'string' && n(v).includes(key) && v.length < 400) texts.push(v);
      if (texts.length) {
        let id = '', link = '';
        for (const k of idKeys) if (!id && (typeof x[k] === 'string' || typeof x[k] === 'number') && String(x[k]).length >= 3) id = String(x[k]);
        for (const k of urlKeys) if (!link && typeof x[k] === 'string' && /^(https?:)?\/\//.test(x[k])) link = x[k];
        hits.push({texts, id, link});
        return;
      }
    }
    for (const [k, v] of Object.entries(x)) walk(v, d + 1, k);
  };
  walk(j, 0, '');
  if (!hits.length) return JSON.stringify({found: false, status, arrays});
  return JSON.stringify({found: true, status, arrays, hits});
})`

// checkAPI reads the profile's post list API for the title.
func (p *publishRun) checkAPI(key string) (string, error) {
	out, _, err := p.checkAPIState(key)
	return out, err
}

// checkAPIState also reports whether the API itself was successfully read.
// A valid empty list is evidence; a fetch/eval failure is not.
func (p *publishRun) checkAPIState(key string) (string, bool, error) {
	deadline := time.Now().Add(minDur(p.spec.StepBudget, 25*time.Second))
	apiRead := false
	for {
		out, err := p.evalWithin(publishAPIFindJS+"("+jsq(p.spec.VerifyAPI)+", "+jsq(normText(key))+")", 10*time.Second)
		var o struct {
			Err    string `json:"err"`
			Status int    `json:"status"`
			Arrays int    `json:"arrays"`
			Hits   []struct {
				Texts []string `json:"texts"`
				ID    string   `json:"id"`
				Link  string   `json:"link"`
			} `json:"hits"`
		}
		if json.Unmarshal([]byte(out), &o) == nil && err == nil && o.Err == "" && o.Status >= 200 && o.Status < 300 && o.Arrays > 0 {
			apiRead = true
		}
		want := p.listWant()
		if want == "" {
			want = key
		}
		var hitID, hitLink string
		for _, h := range o.Hits {
			ok := false
			for _, text := range h.Texts {
				if listTitleHit(want, text) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
			hitID, hitLink = h.ID, h.Link
			if hitID != "" && !publishPostIDFits(p.spec, hitID) {
				hitID = ""
			}
			if hitID != "" || hitLink != "" {
				break
			}
		}
		if err == nil && (hitID != "" || hitLink != "") {
			// An id with no public URL is not the post when the profile
			// builds that URL from the account name. CSDN's list answer is
			// often just the id; stopping there published 170775764 with
			// nothing to open.
			if hitID != "" {
				p.rep.PostID = hitID
			}
			link := resolvePostLink(p.spec.PostURL, hitID, hitLink, "")
			if link == "" && hitID != "" && strings.Contains(p.spec.PostURL, "{user}") {
				link = resolvePostLink(p.spec.PostURL, hitID, "", p.accountName())
			}
			if link == "" && strings.Contains(p.spec.PostURL, "{user}") {
				// The row is already in the list. Polling will not grow the
				// account cookie or the public URL, and it would burn the
				// step budget before the account's own list page is opened.
				return "", true, fmt.Errorf("post list API %s lists %q (id %s) but not its public link", p.spec.VerifyAPI, key, hitID)
			}
			if link != "" {
				p.rep.ResultURL = strings.SplitN(link, "#", 2)[0]
			}
			return fmt.Sprintf("post list API lists %q (id %s)", key, hitID), true, nil
		}
		if time.Now().After(deadline) {
			why := o.Err
			if err != nil {
				why = err.Error()
			}
			return "", apiRead, fmt.Errorf("post list API %s does not list %q %s", p.spec.VerifyAPI, key, why)
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			continue
		}
		time.Sleep(minDur(2*time.Second, remaining))
	}
}

// A landing URL that itself says the submit went through (?published=true).
var publishSubmittedURL = regexp.MustCompile(`(?i)[?&#](published|publish_success|success|status)=(true|1|success|ok)`)

// URLConfirmsSubmit reports a landing URL the site uses to say the submit
// went through. The editor address does not. A confirmed submit must not be
// published again; an editor page must not block the next attempt.
func URLConfirmsSubmit(raw string) bool {
	return publishSubmittedURL.MatchString(strings.TrimSpace(raw))
}

// publishListFindJS reads the open page for key. Each row is one place the
// key shows: the text of that line and of its short ancestors (a title is
// often split across spans), plus the anchors in the nearest ancestor that
// holds a link. The caller keeps the row whose text is this title.
const publishListFindJS = `(key) => {
  const n = s => String(s || '').replace(/\s+/g, '');
  const body = document.body ? document.body.innerText : '';
  const has = n(body).includes(key);
  const rows = [];
  if (has) {
    const els = [...document.querySelectorAll('body *')].filter(e => n(e.innerText).includes(key) && ![...e.children].some(c => n(c.innerText).includes(key)));
    for (const start of els.slice(0, 12)) {
      const texts = [];
      let e = start;
      for (let i = 0; e && i < 4; i++, e = e.parentElement) {
        const t = String(e.innerText || '').slice(0, 240);
        if (i > 0 && n(t).length > 200) break;
        texts.push(t);
      }
      let links = [];
      let id = '';
      e = start;
      for (let i = 0; e && i < 8 && links.length === 0; i++, e = e.parentElement) {
        if (i > 0 && n(e.innerText).length > 1500) break;
        links = [...e.querySelectorAll('a[href]')].map(a => a.href);
        if (!id) {
          for (const x of [e, ...e.querySelectorAll('*')]) {
            for (const at of x.attributes || []) {
              const m = String(at.value || '').match(/\b([0-9a-f]{24}|[0-9]{15,20})\b/);
              if (m) { id = m[1]; break; }
            }
            if (id) break;
          }
        }
      }
      const own = start.closest ? start.closest('a[href]') : null;
      if (own && own.href) links = [own.href, ...links.filter(h => h !== own.href)];
      rows.push({texts, links, id});
    }
  }
  return JSON.stringify({url: location.href, has, rows});
}`

// publishCheckError preserves whether the title itself was seen. A missing
// public link after a title match is not negative evidence; a missing title
// can be negative evidence only when the list page itself is proven readable.
type publishCheckError struct {
	matched bool
	msg     string
}

func (e *publishCheckError) Error() string { return e.msg }

func (p *publishRun) checkResult(key string, budget time.Duration, listed bool) (string, error) {
	deadline := time.Now().Add(budget)
	reloaded := false
	for {
		out, _ := p.eval("(" + publishListFindJS + ")(" + jsq(normText(key)) + ")")
		var o struct {
			URL  string `json:"url"`
			Has  bool   `json:"has"`
			Rows []struct {
				Texts []string `json:"texts"`
				Links []string `json:"links"`
				ID    string   `json:"id"`
			} `json:"rows"`
		}
		_ = json.Unmarshal([]byte(out), &o)
		want := p.listWant()
		if want == "" {
			want = key
		}
		var links []string
		var rowID string
		matched := false
		for _, row := range o.Rows {
			ok := false
			for _, text := range row.Texts {
				if listTitleHit(want, text) {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
			matched = true
			if row.ID != "" {
				rowID = row.ID
			}
			if len(row.Links) > 0 {
				links = append([]string{}, row.Links...)
				break
			}
		}
		if matched {
			postID := ""
			if p.rep != nil {
				postID = p.rep.PostID
			}
			if postID != "" {
				links = append(links, p.pageLinksNow()...)
			}
			anchor := ""
			if len(links) > 0 {
				anchor = links[0]
			}
			result := pickResultURL(p.spec.PostURL, postID, listed, o.URL, anchor, links)
			if result != "" {
				p.rep.ResultURL = result
				if listed && rowID != "" && p.rep.PostID == "" {
					// The row that carries the title carries its own id (a
					// card list without links). A link that names another
					// post still wins: the id has to belong to the post the
					// link names (2026-12-06).
					if PostURLHasID(result, rowID) || strings.TrimRight(result, "/") == strings.TrimRight(o.URL, "/") {
						p.rep.PostID = rowID
					}
				}
				return fmt.Sprintf("result page %s shows %q", result, want), nil
			}
			// The success page names the article and is still not the public
			// link. Leave it at once so the account list can be read. A list
			// that has not rendered its public link yet keeps waiting below.
			if !listed && publishConsoleLink.MatchString(o.URL) {
				return "", &publishCheckError{matched: true, msg: fmt.Sprintf("result page %s shows %q but not its public link", o.URL, want)}
			}
		}
		if time.Now().After(deadline) {
			if matched {
				return "", &publishCheckError{matched: true, msg: fmt.Sprintf("result page %s shows %q but not its public link", o.URL, want)}
			}
			return "", &publishCheckError{matched: false, msg: fmt.Sprintf("result page %s does not show %q", o.URL, want)}
		}
		// Lists load lazily; one reload halfway catches a stale first render.
		if listed && !reloaded && time.Until(deadline) < budget/2 {
			reloaded = true
			_, _ = p.d.Send("Page.reload", map[string]any{})
		}
		time.Sleep(700 * time.Millisecond)
	}
}

func isImageExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif", ".heic":
		return true
	}
	return false
}

// publishImageTabJS clicks a visible, short tab/button whose label names an
// image post: the profile's labels when given, else generic ones ("图文",
// "图片", "Image post", "Photos").
func publishImageTabJS(texts []string) string {
	res := "[/^图文$|^(image|photo) posts?$/i, /^图片$|^(upload )?(images?|photos?)$/i]"
	if len(texts) > 0 {
		b, _ := json.Marshal(texts)
		res = "(" + string(b) + ").map(t => ({test: s => s === t}))"
	}
	return `(() => { const res = ` + res + `; const vis = e => e.getClientRects().length > 0; const all = [...document.querySelectorAll('[role=tab],button,a,span,div')].filter(e => vis(e) && e.children.length <= 2); let e = null; for (const re of res) { const c = all.filter(x => re.test((x.innerText || '').trim())); if (c.length) { e = c[c.length - 1]; break; } } if (!e) return 'none'; e.click(); return 'clicked'; })()`
}

// canPasteImages: image files and a rich body editor; editors such as Zhihu's
// take pictures pasted into the text rather than through a file input.
func (p *publishRun) canPasteImages() bool {
	if p.spec.Body == "" || !isImageExt(fileExt(p.spec.Files)) {
		return false
	}
	obj, err := p.element(p.bodyExpr())
	if err != nil || obj == "" {
		return false
	}
	v, _ := p.call(obj, `function() { return this.isContentEditable ? 'yes' : 'no'; }`)
	return v == "yes"
}

// pasteImages pastes the files at the end of the body editor as a clipboard
// paste of image files, then waits for the editor to show more <img>.
func (p *publishRun) pasteImages() (string, error) {
	if p.imagesPlaced > 0 {
		return fmt.Sprintf("%d picture(s) already at their anchors", p.imagesPlaced), nil
	}
	if !p.pasteLater {
		return "not needed", nil
	}
	obj, err := p.element(p.bodyExpr())
	if err != nil || obj == "" {
		return "", fmt.Errorf("body editor not found for pasting images")
	}
	if p.bodyKind() == "markdown" {
		return p.pasteImagesMarkdown(obj)
	}
	count := pictureCountFn
	before, _ := p.call(obj, count)
	var already int
	_, _ = fmt.Sscan(before, &already)
	files := len(p.spec.Files)
	if already >= files {
		if got, _ := p.call(obj, readValueFn); holdsClean(got, p.bodyWant()) && already == files {
			return fmt.Sprintf("draft already shows %d/%d picture(s); none re-pasted", already, files), nil
		}
		return "", fmt.Errorf("draft already shows %d picture(s) for a %d-picture plan but they do not form the expected draft; not pasting the plan again and nothing was submitted", already, files)
	}
	// A resumed draft with some pictures already in place owns the head of
	// the plan (these editors append pictures in upload order). Paste only
	// the missing tail; pasting every file again is what turned a 7-picture
	// retry into an 8+ picture draft.
	startAt := already
	// The browser reads the files itself (server and desktop disks differ;
	// ZN-7 could not paste because the server read the desktop path).
	if _, err := p.loadPicker(); err != nil {
		return "", err
	}
	var b int
	fmt.Sscan(before, &b)
	t0 := time.Now()
	pasted := 0
	var fails []string
	for k := startAt; k < files; k++ {
		// One retry per picture: an editor busy with the previous upload
		// can drop a paste.
		err := p.pasteFile(obj, k)
		if err != nil {
			time.Sleep(time.Second)
			err = p.pasteFile(obj, k)
		}
		if err != nil {
			fails = append(fails, err.Error())
			continue
		}
		pasted++
	}
	a := p.imgCount(obj)
	if a-b < files-startAt {
		return "", fmt.Errorf("pasted %d picture(s) but the editor shows %d new of %d missing (%s); nothing was submitted", pasted, a-b, files-startAt, strings.Join(fails, "; "))
	}
	if p.net != nil {
		started, ok, failed, _ := p.net.uploadStats(t0)
		if failed > 0 {
			return "", fmt.Errorf("pasted %d picture(s) but the site's upload failed (%s); nothing was submitted", pasted, p.net.uploadFailureText(t0))
		}
		return fmt.Sprintf("pasted %d image(s) into the body; editor imgs %d->%d; upload requests %d (ok %d)", pasted, b, a, started, ok), nil
	}
	return fmt.Sprintf("pasted %d image(s) into the body; editor imgs %d->%d", pasted, b, a), nil
}

// newLines is the text lines that appear in after but not in before.
func newLines(before, after string) string {
	return clipRunes(newText(before, after), 200)
}

// newText is every line of after that before did not have, unclipped.
func newText(before, after string) string {
	seen := map[string]bool{}
	for _, l := range strings.Split(before, "\n") {
		seen[strings.TrimSpace(l)] = true
	}
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if l = strings.TrimSpace(l); l != "" && !seen[l] {
			out = append(out, l)
		}
	}
	return strings.Join(out, " | ")
}

// publishSafetyBudget caps a step that ends on page events; it is reached
// only when the page stops answering.
func publishSafetyBudget(step time.Duration) time.Duration {
	return 2*step + 4*time.Minute
}

// waitSaved: editors that save drafts on the server publish the saved
// draft, so a submit right after the last edit can lose it. When the page
// makes writing requests, wait until one started after the last edit has
// finished and the page is quiet; editors that never save stay instant.
func (p *publishRun) waitSaved() error {
	if p.net == nil {
		return nil
	}
	if fails := p.net.failedSince(p.lastEdit); len(fails) > 0 {
		return fmt.Errorf("the page's save/upload request failed: %s", strings.Join(fails, "; "))
	}
	if !p.net.wroteSince(time.Time{}) {
		return nil
	}
	end := time.Now().Add(10 * time.Second)
	for !p.net.wroteSince(p.lastEdit) && time.Now().Before(end) {
		time.Sleep(200 * time.Millisecond)
	}
	if !p.net.waitQuiet(time.Second, 60*time.Second) {
		return fmt.Errorf("the page kept saving for 60s after the last edit")
	}
	return nil
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

// pictureCountFn counts the pictures an editor holds: <img> elements, or
// Markdown image links in a code editor's text.
// checkLazyImages: a lazy-upload site must show the pictures stored: the
// submit answer names remote picture URLs, or the page now shows them.
func (p *publishRun) checkLazyImages() (string, error) {
	want := len(p.spec.Files)
	if p.spec.MinImages > want {
		want = p.spec.MinImages
	}
	if n := p.net.answerImagesSince(p.clickedAt); n >= want {
		return fmt.Sprintf("the submit answer names %d remote picture(s)", n), nil
	}
	v, _ := p.eval(`String([...document.images].filter(i => /^https?:/.test(i.src) && i.naturalWidth > 1).length)`)
	n, _ := strconv.Atoi(v)
	if n >= want {
		return fmt.Sprintf("the published page shows %d remote picture(s)", n), nil
	}
	return "", fmt.Errorf("the lazily uploaded pictures were not confirmed: the submit answer and the page show %d remote picture(s), %d planned", n, want)
}

const pictureCountFn = `function() { let imgs = this.querySelectorAll('img').length; let v = ''; if (this.CodeMirror && this.CodeMirror.getValue) v = this.CodeMirror.getValue(); else if (this.cmView && this.cmView.view) v = this.cmView.view.state.doc.toString(); else if (this.tagName === 'TEXTAREA') v = this.value; else if (this.closest && this.closest('.cm-editor,.CodeMirror,.bytemd,[class*=markdown]')) v = this.innerText; const md = (v.match(/!\[[^\]]*\]\(/g) || []).length; if (md > 0) return String(md); return String(imgs); }`

// recordMethod writes which branch each primitive took into the report
// (exploration while doing real tasks; the hub keeps it per site).
func (p *publishRun) recordMethod() {
	m := map[string]string{}
	set := func(k, v string) {
		if v != "" {
			m[k] = v
		}
	}
	via := p.uploadVia
	if via == "" && p.pasteLater {
		via = "paste"
	}
	if i := strings.Index(via, "file input "); i >= 0 {
		set("upload_input_rank", strings.TrimSpace(strings.Fields(via[i+len("file input "):] + " ")[0]))
		via = "file_input"
	} else if strings.HasPrefix(via, "intercepted chooser") {
		via = "chooser:" + p.spec.UploadTrigger
	}
	set("upload", via)
	if p.lazyImages {
		set("lazy_upload", "true")
	}
	set("body_kind", p.kind)
	if p.spec.BodyKind != "" {
		set("body_kind", p.spec.BodyKind)
	}
	if p.panelConfirmed {
		set("submit", "panel_confirm")
	} else if p.submitClicked.Load() {
		set("submit", "click")
	}
	set("evidence", p.rep.Evidence)
	for _, st := range p.rep.Steps {
		if st.Name == "fill_title" || st.Name == "fill_body" {
			if i := strings.Index(st.Detail, "("); i >= 0 {
				if j := strings.Index(st.Detail[i:], ")"); j > 0 {
					set(st.Name, st.Detail[i+1:i+j])
				}
			}
		}
	}
	if len(m) > 0 {
		p.rep.Method = m
	}
}

// ExplorePublish reads an editor page without writing anything: which
// fields, file inputs and publish buttons it has. No file is set, nothing
// is typed or clicked (beyond opening spec.EditorURL).
func ExplorePublish(d PublishDriver, spec PublishSpec) (map[string]string, error) {
	if spec.StepBudget <= 0 {
		spec.StepBudget = 20 * time.Second
	}
	if len(spec.SubmitTexts) == 0 {
		spec.SubmitTexts = defaultSubmitTexts
	}
	p := &publishRun{d: d, spec: spec, rep: &PublishReport{}, doc: parseRichBody("", 0, "")}
	detail, err := p.observe()
	out := map[string]string{"observe": detail}
	if p.rep.Notice != "" {
		out["notice"] = p.rep.Notice
	}
	if err != nil {
		return out, err
	}
	out["body_kind"] = p.bodyKind()
	if v, err := p.eval(publishExploreJS(spec.SubmitTexts)); err == nil {
		out["surface"] = v
	}
	return out, nil
}

func publishExploreJS(submit []string) string {
	b, _ := json.Marshal(submit)
	return `(() => { const want = ` + string(b) + `; const docs = [document]; const addFrames = d => { for (const f of d.querySelectorAll('iframe,frame')) { try { const c = f.contentDocument; if (c && !docs.includes(c)) { docs.push(c); addFrames(c); } } catch (e) {} } }; addFrames(document); const inputs = [], buttons = []; for (const d of docs) { for (const i of d.querySelectorAll('input[type=file]')) inputs.push({accept: i.accept || '', multiple: !!i.multiple, frame: d !== document}); for (const e of d.querySelectorAll('button,[role=button],a')) { const t = (e.innerText || '').trim(); if (t && t.length <= 12 && want.some(w => t.includes(w))) buttons.push(t); } } return JSON.stringify({frames: docs.length - 1, file_inputs: inputs, submit_buttons: [...new Set(buttons)].slice(0, 8)}); })()`
}

// trialMeasure reports, read-only, what a test (trial_pictures) left in the
// editor: pictures_wanted and pictures_kept (in the body and, for a rich
// editor, stored by the site). Without it a test on a rich editor reported
// only trial=1, and an expectation like pictures_kept>=3 was decided by the
// fact's absence (run_854d0758, Zhihu, 2026-11-10).
func (p *publishRun) trialMeasure() {
	if _, ok := p.rep.Facts["pictures_kept"]; ok || len(p.spec.Files) == 0 || p.spec.Body == "" || p.gallery {
		return
	}
	obj, _ := p.element(p.bodyExpr())
	if obj == "" {
		return
	}
	want := len(p.spec.Files)
	if p.spec.TrialPictures > 0 && p.spec.TrialPictures < want && p.bodyKind() == "markdown" {
		want = p.spec.TrialPictures
	}
	n := p.imgCount(obj)
	if p.richFilled {
		// Wait (bounded) for uploads the paste started, then count the
		// pictures that still have no server URL.
		_, _ = p.checkStructure(obj, "editor")
		if _, pending, _, err := p.checkStructureOnce(obj, "editor"); err == nil || pending > 0 {
			n -= pending
		}
	}
	if n < 0 {
		n = 0
	}
	if n > want {
		n = want
	}
	p.rep.fact("pictures_wanted", float64(want))
	p.rep.fact("pictures_kept", float64(n))
}

// TitleProblem: a title that is Markdown, not a title (run_5ecb9d6d's body
// once began 「![## 一、先说结论」: a picture link swallowed a heading).
func TitleProblem(title string) string {
	t := strings.TrimSpace(title)
	switch {
	case strings.HasPrefix(t, "!["), strings.Contains(t, "]("):
		return "the title holds a Markdown picture link; pass the plain title text"
	case strings.HasPrefix(t, "# "), strings.HasPrefix(t, "##"):
		return "the title starts with a Markdown heading mark (#); pass the plain title text"
	case strings.Contains(t, "\n"):
		return "the title has a line break; pass one line"
	}
	return ""
}

// placeholderTitleRe: a stand-in, not a title (测试, 测试2, test, abc…).
var placeholderTitleRe = regexp.MustCompile(`(?i)^(测试|测试一下|试试|test|testing|abc|asdf|qwe|xxx+|demo|title|标题|无标题|untitled|tmp|temp|hello|你好)[\s_\-]*\d*$`)

// PlaceholderTitleProblem: a title that is a test stand-in. Trial uploads
// (TrialPictures) may use one; a real post may not.
func PlaceholderTitleProblem(title string) string {
	t := strings.TrimSpace(title)
	if t != "" && placeholderTitleRe.MatchString(t) {
		return fmt.Sprintf("the title %q is a placeholder, not the article's title; pass the real title", t)
	}
	return ""
}
