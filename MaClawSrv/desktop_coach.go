package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime/promptparts"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Run coaching (post-mortem of run_4d3e6297, 10-22: 200 actions in 35 min,
// 57 page scripts and 57 probes, the body only landed at step 126 after the
// first real Ctrl+V, publish at 150, then 50 more steps re-pasting into the
// published article until the budget ran out without clicking 更新).
//
//  - budget: at 70% and from 90% of the run's action budget the result says
//    how many actions are left and to save/更新 and report.
//  - no progress: a step that changes nothing the run can see (same page
//    URL, same editor length, no read-back, no navigation, no delivery) is
//    counted; at MACLAW_DESKTOP_NOPROGRESS_WARN (default 12) the model is
//    told to change approach or ask; at MACLAW_DESKTOP_NOPROGRESS_STOP
//    (default 30) further desktop actions are refused except takeover and
//    deliver.
//  - ladder: after 2 未生效 results the next input rung is named.
//  - published: a result showing a published article URL or 发布成功 says to
//    verify once and stop.

var (
	desktopURLRe       = regexp.MustCompile(`https?://[^\s;)'"]+`)
	desktopBodyCountRe = regexp.MustCompile(`editor body has (\d+) chars|字数[:：]\s*(\d+)`)
	// Generic (every site): a submit was reported by the step output.
	desktopPublishAttemptRe = regexp.MustCompile(`(?i)(发布|发表|提交|发送)成功|\bclicked\s*\S{0,6}(发布|发表|提交|更新|publish|post|submit|send)|\b(published|submitted)\b`)
	// Editor/compose pages: a result is never verified while still on one.
	desktopEditURLRe = regexp.MustCompile(`(?i)/(write|edit|editor|compose|new|draft|drafts|create|publish)(?:[/?#]|$)`)
)

var desktopReadOnlyActions = map[string]bool{
	"probe": true, "screenshot": true, "clipboard_get": true, "app_probe": true, "app_list": true,
	"wait": true, "file_list": true, "file_read": true, "window_list": true, "screen_info": true, "skill_list": true,
}

type desktopProgress struct {
	lastURL     string
	lastBody    int
	idle        int
	notApplied  int
	warned70    bool
	warned90    bool
	publishSeen bool
	// publishTried: this run pressed 发布/更新 (or saw 发布成功). An article
	// URL seen before that is a page left open by an earlier task.
	publishTried bool
	staleWarned  bool
	// Generic verified-result detection: snippets of the text this run
	// filled, and the page URL it was filled on. A result is verified when,
	// after a submit, the page is a different non-editor URL and a read-back
	// shows the filled text.
	filled         []string
	writeURL       string
	readBackHinted bool
	// Batch-default path (generic, every site): observe once, then one
	// action=batch for the rest. These counters enforce that outside a plan.
	observed       bool
	singleMutating int
	batchStarted   bool
	batchHinted    bool
}

func desktopEnvIntDefault(name string, def int) int {
	if v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && v >= 0 {
		return v
	}
	return def
}

func desktopNoProgressWarn() int { return desktopEnvIntDefault("MACLAW_DESKTOP_NOPROGRESS_WARN", 12) }
func desktopNoProgressStop() int { return desktopEnvIntDefault("MACLAW_DESKTOP_NOPROGRESS_STOP", 30) }

func desktopProgressFor(scope agentruntime.Scope) (*desktopRunState, *desktopProgress) {
	st := desktopRunFor(scope)
	if st == nil {
		return nil, nil
	}
	if st.progress == nil {
		st.progress = &desktopProgress{lastBody: -1}
	}
	return st, st.progress
}

// desktopProgressNextSite clears what one site's publish left in the
// coach (published, filled text, result page) when the run goes on to the
// next requested site.
func desktopProgressNextSite(scope agentruntime.Scope) {
	st, p := desktopProgressFor(scope)
	if st == nil {
		return
	}
	st.mu.Lock()
	p.publishSeen, p.publishTried, p.staleWarned, p.readBackHinted = false, false, false, false
	p.filled, p.writeURL, p.lastURL = nil, "", ""
	p.idle, p.notApplied = 0, 0
	st.mu.Unlock()
}

// desktopNoProgressCheck refuses work after a long stretch without change.
func desktopNoProgressCheckFull(scope agentruntime.Scope, action string, publishOK, publishStep bool) error {
	stop := desktopNoProgressStop()
	if stop <= 0 || action == "request_takeover" || action == "deliver" {
		return nil
	}
	st, p := desktopProgressFor(scope)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if p.idle >= stop {
		if publishOK && p.lastBody > 0 && !p.publishTried {
			if publishStep {
				return nil
			}
			return fmt.Errorf("no progress: the last %d desktop actions changed nothing visible. The editor already has the body (%d) and the person asked to publish: stop the side work (topics, formatting, checks) and press 发布 now — one click on the 发布 button or one script that clicks it; then open the /p/<id> page and report it", p.idle, p.lastBody)
		}
		return fmt.Errorf("no progress: the last %d desktop actions changed nothing visible (same page, same editor length, nothing read back). Stop operating the desktop: tell the person what is done and what is stuck, or call request_takeover", p.idle)
	}
	return nil
}

// desktopNoProgressCheckStep is desktopNoProgressCheck that still lets an
// approved publish through once the body is in.
func desktopNoProgressCheckStep(ctx context.Context, scope agentruntime.Scope, action string, args map[string]any) error {
	publishStep := false
	switch action {
	case "script":
		publishStep = desktopScriptClicksPublish(desktopArg(args, "script"))
	case "click":
		publishStep = desktopIsPublishLabel(desktopArg(args, "text"))
	}
	return desktopNoProgressCheckFull(scope, action, desktopPublishAllowed(ctx), publishStep)
}

func desktopNoProgressCheck(scope agentruntime.Scope, action string) error {
	return desktopNoProgressCheckFull(scope, action, false, false)
}

// desktopProgressNote updates progress after a step and returns coaching text
// to append to the result ("" when nothing to say).
func desktopProgressNote(scope agentruntime.Scope, action string, out string, err error) string {
	st, p := desktopProgressFor(scope)
	if st == nil {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	var notes []string

	progressed := false
	if desktopTransportFailure(err) {
		// The browser was not reached: where it is is unknown again.
		p.lastURL = ""
	}
	if err == nil {
		if action == "navigate" || action == "deliver" || action == "request_takeover" || action == "file_write" {
			progressed = true
		}
		if u := desktopFirstURL(out); u != "" && u != p.lastURL && desktopPageURLActions[action] {
			if p.lastURL != "" {
				progressed = true
			}
			p.lastURL = u
		}
		if m := desktopBodyCountRe.FindStringSubmatch(out); m != nil {
			n, _ := strconv.Atoi(m[1] + m[2])
			if n != p.lastBody {
				if p.lastBody >= 0 {
					progressed = true
				}
				p.lastBody = n
			}
		}
		if strings.Contains(out, desktopAppliedMarker) {
			progressed = true
		}
		if action == "bash" && !desktopReadOnlyActions[action] {
			progressed = true // shell work (files, conversion) is not page progress but is real work
		}
	}
	if strings.Contains(out, desktopNotAppliedMarker) || (err != nil && strings.Contains(err.Error(), "未生效")) {
		p.notApplied++
		if p.notApplied == 2 {
			notes = append(notes, "Input ladder: this method failed twice. Next rung, in order: (1) action=rich_fill (real click + clipboard + real Ctrl+V + read-back), (2) app_run type with real keystrokes, (3) the site's import (导入文档) with a file. Do not go back to page scripts for text.")
		}
	}
	if progressed {
		p.idle = 0
	} else {
		p.idle++
	}
	if p.observed && !p.batchStarted && !p.batchHinted && action == "probe" {
		p.batchHinted = true
		notes = append(notes, "Page observed. Put the remaining form/flow into ONE action=batch plan (script/rich_fill/click/type/press/wait steps), then one read-back. Do not click or type step by step.")
	}
	if w := desktopNoProgressWarn(); w > 0 && p.idle == w {
		notes = append(notes, fmt.Sprintf("No progress in the last %d actions (nothing on the page changed). Stop repeating probes/screenshots/scripts: pick a different method from the input ladder, or call request_takeover and say what is stuck.", p.idle))
	}

	// A run that keeps making progress gets more actions at the budget
	// (desktop_budget_extend.go); telling it to wrap up would end it early.
	progressing := false
	if desktopRunExtendActions() > 0 {
		progressing, _, _ = desktopBudgetProgressingLocked(st)
	}
	if max := desktopBudgetLimitLocked(st); max > 0 && !progressing {
		left := max - st.actions
		switch {
		case st.actions*10 >= max*9 && left >= 0:
			if !p.warned90 || left%5 == 0 {
				notes = append(notes, fmt.Sprintf("Budget: %d of %d desktop actions used, %d left. Wrap up now: save or press 更新/保存 only if the person approved publishing (else request_takeover), then deliver a summary. Do not start new attempts.", st.actions, max, left))
			}
			p.warned90 = true
		case st.actions*10 >= max*7 && !p.warned70:
			p.warned70 = true
			notes = append(notes, fmt.Sprintf("Budget: %d of %d desktop actions used (70%%). Keep the last 10%% for saving and reporting; stop exploring and use the most direct method.", st.actions, max))
		}
	}

	if err == nil && len(p.filled) > 0 && desktopPublishAttemptRe.MatchString(out) {
		p.publishTried = true
	}
	if err == nil && p.publishTried && !p.publishSeen && !p.readBackHinted && p.lastURL != p.writeURL && !desktopEditURLRe.MatchString(strings.SplitN(p.lastURL, "?", 2)[0]) && !desktopVerifiedResult(p, out) {
		p.readBackHinted = true
		notes = append(notes, "Submitted and the page moved to "+p.lastURL+". Read it back ONCE (one script returning location.href, the title and the first lines of the body), then report.")
	}
	if rec, ok := desktopPublishRecordOf(scope.RunID); ok && rec.posted() {
		p.publishSeen = true
	}
	if err == nil && desktopVerifiedResult(p, out) {
		p.publishSeen = true
		desktopRecordVerifiedPage(scope, p.lastURL)
		desktopRecipeValidate(scope)
		notes = append(notes, "Verified: the page moved to "+p.lastURL+" and it shows the text this task filled. Stop operating the desktop and report that URL. Do not keep editing the published result.")
	}
	if len(notes) == 0 {
		return ""
	}
	log.Printf("[desktop-coach] run=%s actions=%d idle=%d notes=%d", scope.RunID, st.actions, p.idle, len(notes))
	return "\n\n" + strings.Join(notes, "\n")
}

// desktopPageURLActions report the page the browser is on. A URL in a shell
// transcript, a file or a screenshot's tab list is not where the browser is:
// run_5ecb9d6d's bash read a leftover CSDN draft tab out of the DevTools list
// while every browser step failed, and the publish plan then said "the
// editor is open" (compose) without any step having seen the editor.
var desktopPageURLActions = map[string]bool{"navigate": true, "probe": true, "script": true, "click": true, "type": true, "press": true, "wait": true, "rich_fill": true, "upload": true, "publish": true, "batch": true}

func desktopFirstURL(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "Open browser pages") || strings.HasPrefix(strings.TrimSpace(line), "- ") {
			continue
		}
		if u := desktopURLRe.FindString(line); u != "" {
			return u
		}
	}
	return ""
}

// rich_fill: a generic rich-editor fill. Focus the editor with a real click
// (probe ref) or by clicking the given screen point, put the text on the
// clipboard, paste with a real Ctrl+V, and read back the editor length.
func desktopRichFill(ctx context.Context, scope agentruntime.Scope, args map[string]any) (string, error) {
	text := desktopRawArg(args, "text")
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("rich_fill needs text")
	}
	if desktopArg(args, "selector") == "" {
		if why := browser.ParagraphProblem(text); why != "" {
			return "", fmt.Errorf("rich_fill refused: %s", why)
		}
	}
	var parts []string
	if note := desktopRaiseBrowser(ctx, scope); note != "" {
		parts = append(parts, "raised the browser ("+note+")")
	}
	step := func(sub map[string]any) error {
		out, err := operateDesktopWithTimeout(ctx, scope, sub)
		if err != nil {
			return fmt.Errorf("rich_fill %s: %w", desktopArg(sub, "action"), err)
		}
		if a := desktopArg(sub, "action"); a == "click" {
			parts = append(parts, "focused the editor")
		}
		_ = out
		return nil
	}
	// Focus the page's main rich editor through the page first. A pixel
	// click needs screen coordinates, and the model often passes the
	// viewport ones a script reported (run_bcc21d49 clicked y=356 for an
	// editor at viewport y=343: the browser toolbar, so the body stayed 0).
	focused := false
	sel := desktopArg(args, "selector")
	if out, err := operateDesktopWithTimeout(ctx, scope, map[string]any{"action": "script", "script": desktopRichFocusScriptFor(sel)}); err == nil && strings.Contains(out, "RICH_FOCUSED") {
		focused = true
		parts = append(parts, "focused the editor")
	}
	switch {
	case focused:
	case desktopArg(args, "ref") != "":
		click := map[string]any{"action": "click", "ref": desktopArg(args, "ref")}
		if sid := desktopArg(args, "snapshot_id"); sid != "" {
			click["snapshot_id"] = sid
		}
		if err := step(click); err != nil {
			return "", err
		}
	case args["x"] != nil && args["y"] != nil:
		if err := step(map[string]any{"action": "app_run", "steps": []any{map[string]any{"action": "click", "x": args["x"], "y": args["y"]}}}); err != nil {
			return "", err
		}
		parts = append(parts, "focused the editor")
	default:
		return "", fmt.Errorf("rich_fill needs ref (from probe) or x,y of the editor body")
	}
	clip := map[string]any{"action": "clipboard_set", "text": text}
	if sel == "" && browser.HasMarkdown(text) {
		ctxOut, _ := operateDesktopWithTimeout(ctx, scope, map[string]any{"action": "script", "script": desktopRichContextScript})
		switch kind, host := desktopRichContext(ctxOut); {
		case kind == "code" || kind == "field":
			// markdown source editors and plain textareas keep the text as written
		case desktopIsPlainNoteHost(host):
			text = browser.MarkdownPlain(text)
			clip["text"] = text
			parts = append(parts, "note editor keeps no formatting: Markdown markers removed, paragraphs kept")
		case kind == "ce":
			clip["text"] = browser.MarkdownPlain(text)
			clip["html"] = browser.MarkdownHTML(text)
			text = browser.MarkdownText(text)
			parts = append(parts, "pasted as formatted text (headings, bold, paragraphs)")
		}
	}
	if err := step(clip); err != nil {
		return "", err
	}
	desktopNoteClipboard(desktopOwner(scope), map[string]any{"text": text})
	if b, _ := args["replace"].(bool); b || strings.EqualFold(desktopArg(args, "replace"), "true") {
		if err := step(map[string]any{"action": "app_run", "steps": []any{map[string]any{"action": "key", "key": "ctrl+a"}}}); err != nil {
			return "", err
		}
	}
	out, err := operateDesktopWithTimeout(ctx, scope, map[string]any{"action": "app_run", "steps": []any{map[string]any{"action": "key", "key": "ctrl+v"}}})
	if err != nil {
		return "", fmt.Errorf("rich_fill paste: %w", err)
	}
	parts = append(parts, fmt.Sprintf("pasted %d chars with a real Ctrl+V", len([]rune(text))))
	if m := desktopBodyCountRe.FindString(out); m != "" {
		parts = append(parts, m)
	}
	if rb, err := operateDesktopWithTimeout(ctx, scope, map[string]any{"action": "script", "script": desktopRichReadbackScript(sel, text)}); err == nil {
		if line := desktopRichReadbackLine(rb); line != "" {
			parts = append(parts, line)
			parts = append(parts, desktopRichFillNext(scope, line, text))
		}
	}
	res := "rich_fill: " + strings.Join(parts, "; ")
	if strings.Contains(out, desktopNotAppliedMarker) {
		if !focused {
			res += "; the page editor could not be focused by script, so the paste went elsewhere — call rich_fill again with only text and replace=true (no x,y); do not type the body in chunks"
		}
		return res + "\n" + out[strings.Index(out, desktopNotAppliedMarker):], nil
	}
	return res + "\n" + out, nil
}

// desktopNotePublishAttempt marks the run as having pressed publish when the
// step itself is a publish click or a script that clicks publish.
func desktopNotePublishAttempt(scope agentruntime.Scope, action string, args map[string]any) {
	hit := false
	switch action {
	case "script":
		hit = desktopScriptClicksPublish(desktopArg(args, "script"))
	case "click":
		hit = desktopIsPublishLabel(desktopArg(args, "text"))
	}
	var texts []string
	desktopCollectFilled(action, args, &texts, &hit)
	if !hit && len(texts) == 0 {
		return
	}
	st, p := desktopProgressFor(scope)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, t := range texts {
		if sn := desktopFilledSnippet(t); sn != "" {
			if len(p.filled) == 0 {
				p.writeURL = p.lastURL
			}
			if len(p.filled) < 8 {
				p.filled = append(p.filled, sn)
			}
		}
	}
	if hit && len(p.filled) > 0 {
		p.publishTried = true
	}
}

// desktopCollectFilled gathers the text a write step puts on the page
// (rich_fill/type text, and the same inside a batch plan) and whether a step
// presses a submit control.
func desktopCollectFilled(action string, args map[string]any, texts *[]string, hit *bool) {
	switch action {
	case "rich_fill", "type":
		if t := desktopRawArg(args, "text"); t != "" {
			*texts = append(*texts, t)
		}
	case "script":
		if desktopScriptClicksPublish(desktopArg(args, "script")) || desktopScriptSubmits(desktopArg(args, "script")) {
			*hit = true
		}
	case "click":
		if desktopIsPublishLabel(desktopArg(args, "text")) {
			*hit = true
		}
	case "batch":
		plan, _ := args["plan"].([]any)
		for _, it := range plan {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			a := strings.ToLower(strings.TrimSpace(desktopArg(m, "action")))
			if a != "batch" {
				desktopCollectFilled(a, m, texts, hit)
			}
		}
	}
}

var desktopSnippetTrimRe = regexp.MustCompile(`^[\s#>*\-+|\d.、]+`)

// desktopFilledSnippet: the first meaningful line of filled text, markup
// stripped, whitespace removed, at most 12 runes ("" when too short).
func desktopFilledSnippet(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = desktopSnippetTrimRe.ReplaceAllString(line, "")
		line = strings.NewReplacer("*", "", "`", "", "[", "", "]", "").Replace(line)
		line = strings.Join(strings.Fields(line), "")
		r := []rune(line)
		if len(r) < 4 {
			continue
		}
		if len(r) > 12 {
			r = r[:12]
		}
		return string(r)
	}
	return ""
}

// desktopVerifiedResult (generic, every site): after this run filled text
// and pressed a submit control, the page moved to a different non-editor URL
// and the step output (a read-back) contains text this run filled.
func desktopVerifiedResult(p *desktopProgress, out string) bool {
	if p.publishSeen || !p.publishTried || len(p.filled) == 0 {
		return false
	}
	u := desktopFirstURL(out)
	if u == "" {
		u = p.lastURL
	}
	if u == "" || desktopEditURLRe.MatchString(strings.SplitN(u, "?", 2)[0]) {
		return false
	}
	// The editor still shows the text that was filled. CSDN's markdown
	// editor is https://editor.csdn.net/md/ — the path is /md/, so a path
	// check does not see it, and the reply then says that URL is the post.
	// A creator console is never the public article.
	if browser.PublicPostURL(u) == "" || browser.PublishURLIsBareOrigin(u) {
		return false
	}
	if p.writeURL != "" && strings.SplitN(u, "#", 2)[0] == strings.SplitN(p.writeURL, "#", 2)[0] {
		return false
	}
	flat := strings.Join(strings.Fields(out), "")
	for _, sn := range p.filled {
		if strings.Contains(flat, sn) {
			return true
		}
	}
	return false
}

var desktopOfficeFileRe = regexp.MustCompile(`(?i)\.(docx?|odt|pdf|pptx?|xlsx?)\b|python-docx|\b(libreoffice|lowriter|soffice|pandoc)\b`)

// desktopBashOfficeCreateRe matches shell commands that generate office
// deliverables (Word/ODT/PPTX/XLSX or PDF-creation tools), without falsely
// blocking commands that download, read, or extract figures from an existing
// source PDF (e.g. arXiv / HuggingFace papers in $TMPDIR).
var desktopBashOfficeCreateRe = regexp.MustCompile(`(?i)\.(docx?|odt|pptx?|xlsx?)\b|python-docx|\b(libreoffice|lowriter|soffice|pandoc|weasyprint|wkhtmltopdf|reportlab|fpdf)\b`)

func desktopBashCreatesOfficeDoc(cmd string) bool {
	if desktopBashOfficeCreateRe.MatchString(cmd) {
		return true
	}
	return desktopUserDirWriteRe.MatchString(cmd) && desktopOfficeFileRe.MatchString(cmd)
}

// desktopAfterPublishCheck stops a run that has already published and read
// back its article from starting a side job: writing a Word/PDF copy, opening
// LibreOffice, and closing its recovery dialogs (run_ddcd9539 spent its last
// minutes on that after /p/2096841432191575571 was verified). A file the
// person asked for still goes out with action=deliver, which stays allowed.
func desktopAfterPublishCheck(scope agentruntime.Scope, action string, args map[string]any) error {
	st, p := desktopProgressFor(scope)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	done := p.publishSeen
	st.mu.Unlock()
	if !done {
		return nil
	}
	text := ""
	switch action {
	case "app_open":
		text = desktopArg(args, "program") + " " + desktopArg(args, "args")
	case "bash":
		text = desktopArg(args, "command")
	case "file_write":
		text = desktopArg(args, "path")
	default:
		return nil
	}
	if !desktopOfficeFileRe.MatchString(text) {
		return nil
	}
	return fmt.Errorf("refused: already_published — the article is published and read back; this task did not need a document copy. If your last desktop action is not already a page script on /p/<id> returning the h1 and the article body text length, run exactly that one script now (it is the proof the result check reads; no screenshot, OCR or probe); then give the final answer (title, /p/<id> link, date used). Only if the person asked for a file in this task, send it with action=deliver")
}

// desktopRichFocusScript focuses the largest visible contenteditable (the
// article body of Draft.js / ProseMirror / Quill editors) and reports whether
// keyboard focus is in it.
// desktopPlainNoteHostRe: fallback for note editors that show Markdown
// markers literally when no loadable SiteProfile declares BodyKind.
var desktopPlainNoteHostRe = regexp.MustCompile(`(?i)(xiaohongshu|xhscdn|douyin|weibo|kuaishou)\.`)

func desktopIsPlainNoteHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" {
		return false
	}
	if prof := browser.ProfileForURL("https://" + host); prof != nil && strings.TrimSpace(prof.BodyKind) != "" {
		return strings.EqualFold(strings.TrimSpace(prof.BodyKind), "plain")
	}
	return desktopPlainNoteHostRe.MatchString(host)
}

// desktopRichContextScript names the focused editor's kind and the host.
const desktopRichContextScript = `const ae = document.activeElement;
let k = 'none';
if (ae) {
  if (ae.closest && ae.closest('.CodeMirror,.cm-editor,.monaco-editor,pre,[class*=markdown],[class*=bytemd]')) k = 'code';
  else if (ae.tagName === 'TEXTAREA' || ae.tagName === 'INPUT') k = 'field';
  else if (ae.isContentEditable) k = 'ce';
}
return 'RICH_CTX kind=' + k + ' host=' + location.hostname;`

var desktopRichCtxRe = regexp.MustCompile(`RICH_CTX kind=(\w+) host=([\w.-]*)`)

func desktopRichContext(out string) (kind, host string) {
	if m := desktopRichCtxRe.FindStringSubmatch(out); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

func desktopRichFocusScriptFor(sel string) string {
	if strings.TrimSpace(sel) == "" {
		return desktopRichFocusScript
	}
	q, _ := json.Marshal(sel)
	return `const ed = document.querySelector(` + string(q) + `);
if (!ed) return 'RICH_NONE';
ed.scrollIntoView({block: 'center'});
ed.focus();
const ae = document.activeElement;
return (ae === ed || ed.contains(ae)) ? 'RICH_FOCUSED' : 'RICH_NOFOCUS';`
}

// desktopRichReadbackScript reads what the filled field holds now: the
// selector's element, else the focused field or contenteditable root, else
// the largest visible editor. It reports kind, length, whether the start of
// the pasted text is present (whitespace-insensitive) and the first chars.
func desktopRichReadbackScript(sel, want string) string {
	q, _ := json.Marshal(sel)
	w := []rune(want)
	if len(w) > 200 {
		w = w[:200]
	}
	wq, _ := json.Marshal(string(w))
	return `const sel = ` + string(q) + `, want = ` + string(wq) + `;
const isField = e => e && (e.tagName === 'INPUT' || e.tagName === 'TEXTAREA');
let ed = sel ? document.querySelector(sel) : null;
if (!ed) { const ae = document.activeElement; if (isField(ae)) ed = ae; else if (ae && ae.closest) ed = ae.closest('[contenteditable="true"],[contenteditable=""]'); }
if (!ed) { const eds = [...document.querySelectorAll('[contenteditable="true"]')].filter(e => { const r = e.getBoundingClientRect(); return r.width > 200 && r.height > 20; }); eds.sort((a, b) => { const ra = a.getBoundingClientRect(), rb = b.getBoundingClientRect(); return rb.width * rb.height - ra.width * ra.height; }); ed = eds[0]; }
if (!ed) return 'RICH_READBACK kind=none len=0 has=no head=""';
const v = isField(ed) ? String(ed.value || '') : String(ed.innerText || ed.textContent || '');
const norm = s => s.replace(/\s+/g, '');
const key = norm(want).slice(0, 20);
return 'RICH_READBACK kind=' + (isField(ed) ? 'field' : 'editor') + ' len=' + v.length + ' has=' + (key && norm(v).includes(key) ? 'yes' : 'no') + ' head=' + JSON.stringify(v.slice(0, 30));`
}

var desktopRichReadbackRe = regexp.MustCompile(`RICH_READBACK kind=(\w+) len=(\d+) has=(yes|no) head=("(?:[^"\\]|\\.)*")`)

// desktopRichReadbackLine turns the script output into the read-back the
// model sees.
func desktopRichReadbackLine(out string) string {
	m := desktopRichReadbackRe.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	return fmt.Sprintf("read back: the %s now holds %s chars, your text present=%s, starts %s", m[1], m[2], m[3], m[4])
}

var desktopRichFills sync.Map // run key -> *desktopRichFillState

type desktopRichFillState struct {
	mu          sync.Mutex
	title, body bool
}

// desktopRichFillNext records a verified fill (short single-line text or a
// form field counts as the title, anything else as the body) and says what
// comes next.
func desktopRichFillNext(scope agentruntime.Scope, line, text string) string {
	if !strings.Contains(line, "present=yes") {
		return "NOT verified: the text is not in the field — fill it once more with replace=true (selector for a title field); do not probe or script around it"
	}
	v, _ := desktopRichFills.LoadOrStore(desktopTrajRunKey(scope), &desktopRichFillState{})
	st := v.(*desktopRichFillState)
	st.mu.Lock()
	defer st.mu.Unlock()
	if strings.Contains(line, "the field ") || (utf8.RuneCountInString(strings.TrimSpace(text)) <= 100 && !strings.Contains(strings.TrimSpace(text), "\n")) {
		st.title = true
	} else {
		st.body = true
	}
	switch {
	case st.title && st.body:
		return "VERIFIED: title and body are both in place. NEXT STEP: action=publish with the same title= and body= and submit_texts=[the publish button text]; it re-checks, clicks publish and verifies the result. No more fills, probes or checks before it"
	case st.body:
		return "VERIFIED body. Next: fill the title the same way (rich_fill with selector of the title field) if it is still empty, then click submit/publish"
	default:
		return "VERIFIED title. Next: rich_fill the body, then click submit/publish"
	}
}

const desktopRichFocusScript = `const eds = [...document.querySelectorAll('[contenteditable="true"]')].filter(e => { const r = e.getBoundingClientRect(); return r.width > 200 && r.height > 20; });
eds.sort((a, b) => { const ra = a.getBoundingClientRect(), rb = b.getBoundingClientRect(); return rb.width * rb.height - ra.width * ra.height; });
const ed = eds[0];
if (!ed) return 'RICH_NONE';
ed.scrollIntoView({block: 'center'});
ed.focus();
const ae = document.activeElement;
return (ae === ed || ed.contains(ae)) ? 'RICH_FOCUSED' : 'RICH_NOFOCUS';`

// desktopAskedForFileRe matches a request that wants a file back.
var desktopAskedForFileRe = regexp.MustCompile(`(?i)(文件|文档|附件|下载|导出|docx|\bword\b|pdf|markdown|\.md\b|\bfile\b|document|attach|export|download)`)

// desktopAfterPublishDeliverCheck refuses an unasked file once the article is
// published: the published link is the result.
func desktopAfterPublishDeliverCheck(scope agentruntime.Scope, request string) error {
	st, p := desktopProgressFor(scope)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	done := p.publishSeen
	st.mu.Unlock()
	if !done || strings.TrimSpace(request) == "" || desktopAskedForFileRe.MatchString(request) {
		return nil
	}
	if promptparts.Enabled() {
		return fmt.Errorf("refused: already_published — %s", promptparts.Fact("REFUSED", "reason", "already_published", "detail", "the request did not ask for a file; the published link is the result", "answer_with", "title,link,date_used", "attachment", "none", "next_allowed", "final_answer"))
	}
	return fmt.Errorf("refused: already_published — the request did not ask for a file; the published link is the result. Give the final answer now (title, /p/<id> link, date used) with no attachment")
}

var desktopAskedForAppRe = regexp.MustCompile(`(?i)libreoffice|wps|word|excel|powerpoint|终端|terminal|编辑器|editor|打开.{0,6}(应用|软件|程序)|\bapp\b`)

// desktopDriftCheck (generic, every site): once a run is working in the
// browser, it may not wander into desktop apps or make office documents the
// request did not ask for (RUN38 opened a document app mid-task; XHS-1 spent
// minutes in other windows). Images and plain files for an upload stay
// allowed, and so does anything the request names.
func desktopDriftCheck(scope agentruntime.Scope, action string, args map[string]any, request string) error {
	st, p := desktopProgressFor(scope)
	if st == nil {
		return nil
	}
	st.mu.Lock()
	inBrowser := p.lastURL != ""
	published := p.publishSeen
	lastURL := p.lastURL
	st.mu.Unlock()
	rec, hasRec := desktopPublishRecordOf(scope.RunID)
	if err := desktopUnaskedFileCheck(action, args, request); err != nil {
		return err
	}
	if hasRec || desktopPublishAskRe.MatchString(request) {
		// The phase follows the whole run, not only the site being worked
		// on: a multi-site run parks every settled site, so the current
		// record is gone exactly when the task is finished.
		phase := desktopPublishRunPhase(scope.RunID, lastURL)
		// When a multi-site task spans several takeover/restart runs, earlier
		// sites were settled in previous runs while this run settled the last
		// site. Once this run has a verified live post, never deadlock finish.
		skipPlanForLiveFinish := action == "finish" && hasRec && (rec.State == browser.PublishLive || rec.State == browser.PublishLiveIncomplete)
		if !skipPlanForLiveFinish {
			if err := desktopPublishPlanCheck(phase, action, args); err != nil {
				if hasRec {
					return fmt.Errorf("%v. %s", err, desktopPublishRecordText(rec))
				}
				return err
			}
		}
	}
	if err := desktopAvoidListCheck(action, args, request); err != nil {
		return err
	}
	if err := desktopManualImageCheck(action, args, request, published); err != nil {
		return err
	}
	if published && action == "bash" && !desktopAskedForFileRe.MatchString(request) && desktopUserDirWriteRe.MatchString(desktopArg(args, "command")) {
		return desktopUnaskedFileAfterPublish()
	}
	if published && action == "file_write" && !desktopAskedForFileRe.MatchString(request) && !desktopScratchPathRe.MatchString(desktopArg(args, "path")) {
		return desktopUnaskedFileAfterPublish()
	}
	if !inBrowser && desktopBrowserTaskRe.MatchString(request) {
		inBrowser = true // the request is a web task even before the first page
	}
	if !inBrowser || strings.TrimSpace(request) == "" {
		return nil
	}
	switch action {
	case "app_open":
		prog := strings.ToLower(desktopArg(args, "program"))
		if desktopWindowIsBrowser(prog) || strings.Contains(prog, "chrom") || desktopAskedForAppRe.MatchString(request) || desktopAskedForFileRe.MatchString(request) {
			return nil
		}
		return fmt.Errorf("refused: off_task_app — this is a browser task and the request did not ask for a desktop app. Do the work in the browser (page scripts, action=upload for files, rich_fill for text); use bash only for data and images")
	case "file_write":
		text := desktopArg(args, "path")
		if !desktopOfficeFileRe.MatchString(text) || desktopAskedForFileRe.MatchString(request) {
			return nil
		}
		return fmt.Errorf("refused: unasked_file — this is a browser task and the request did not ask for a document; do not make Word/PDF/office files. Put the text on the page directly (rich_fill)")
	case "bash":
		cmd := desktopArg(args, "command")
		if !desktopBashCreatesOfficeDoc(cmd) || desktopAskedForFileRe.MatchString(request) {
			return nil
		}
		return fmt.Errorf("refused: unasked_file — this is a browser task and the request did not ask for a document; do not make Word/PDF/office files. Put the text on the page directly (rich_fill)")
	}
	return nil
}

// Scratch locations a run may write to without the person asking.
var desktopScratchPathRe = regexp.MustCompile(`^(/tmp/|/var/tmp/|/home/desktop/tasks/|/home/desktop/\.cache/)`)

// A request that names a web destination or a publish/upload is a browser
// task from its first step (XHS-2 opened an image viewer before any page).
var desktopBrowserTaskRe = regexp.MustCompile(`(?i)https?://|www\.|\.(com|cn|org|net|io)\b|网页|网站|浏览器|发到|发布|发表|发一篇|上传|post to|publish`)

// A shell write (redirect, tee, cp/mv) into the person's own folders.
var desktopUserDirWriteRe = regexp.MustCompile(`(>>?|\btee\b|\bcp\b|\bmv\b|open\(|write_text\()[^|;&]*(/home/desktop/(Desktop|Documents|桌面|文档)|~/(Desktop|Documents|桌面|文档))`)

// A request that lists papers (arXiv ids) not to pick.
var (
	desktopAvoidWordRe     = regexp.MustCompile(`(?i)不要选|别选|不要用|避开|排除|写过|已用|avoid|exclude|except|not these|already (used|covered|written)`)
	desktopArxivIDRe       = regexp.MustCompile(`\b(\d{4}\.\d{4,5})(?:v\d+)?\b`)
	desktopPublishAskRe    = desktopPublishAskMatcher{re: desktopPublishAskRegexp(browser.SiteRequestWords())}
	desktopPublishButtonRe = regexp.MustCompile(`(?i)["'“「](发布|发表|立即发布|确认发布|发布文章|发布笔记|publish|post)["'”」]`)
)

func desktopAvoidIDs(request string) map[string]bool {
	if !desktopAvoidWordRe.MatchString(request) {
		return nil
	}
	ids := map[string]bool{}
	for _, m := range desktopArxivIDRe.FindAllStringSubmatch(request, -1) {
		ids[m[1]] = true
	}
	return ids
}

func desktopArgsText(args map[string]any) string {
	b, _ := json.Marshal(args)
	return string(b)
}

// desktopAvoidListCheck (generic): a post or saved draft may not carry a paper
// the request said to avoid (XHS-27 published one from the list).
func desktopAvoidListCheck(action string, args map[string]any, request string) error {
	switch action {
	case "publish", "rich_fill", "type", "file_write", "batch":
	default:
		return nil
	}
	ids := desktopAvoidIDs(request)
	if len(ids) == 0 {
		return nil
	}
	for _, m := range desktopArxivIDRe.FindAllStringSubmatch(desktopArgsText(args), -1) {
		if ids[m[1]] {
			return fmt.Errorf("refused: avoid_list — arXiv %s is in the request's list of papers not to pick. Choose a different paper that is not on that list, then write and publish that one", m[1])
		}
	}
	return nil
}

// desktopUnaskedFileCheck (generic): on a publish task that did not ask for a
// file, no copy, receipt or draft goes to the person's folders or into the
// reply, before or after publishing (ZN-13/14, XHS-26). Scratch dirs stay open.
func desktopUnaskedFileCheck(action string, args map[string]any, request string) error {
	if !desktopPublishAskRe.MatchString(request) || desktopAskedForFileRe.MatchString(request) {
		return nil
	}
	bad := false
	switch action {
	case "deliver":
		bad = true
	case "file_write", "file_edit":
		p := strings.TrimSpace(desktopArg(args, "path"))
		// A clean relative path resolves inside this run's own task folder
		// (desktopApplyWorkdir); only absolute/home paths outside scratch are unasked.
		isRelativeScratch := p != "" && !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~") && !strings.Contains(p, "..")
		bad = !isRelativeScratch && !desktopScratchPathRe.MatchString(p)
	case "bash":
		bad = desktopUserDirWriteRe.MatchString(desktopArg(args, "command"))
	}
	if !bad {
		return nil
	}
	return fmt.Errorf("refused: unasked_file — this is a publish task and the request did not ask for a file: the published link is the result. Keep drafts and pictures in this run's scratch folder ($TMPDIR) or the task folder; do not save receipts or copies to the person's folders or attach them")
}

// desktopPublishAskRegexp: a request to post somewhere. No site list is
// built in: a publish verb aimed at a place (发布到/发在/投到 X), a verb near
// a site a profile names or a generic place word (公众号/专栏/博客/账号/平台…),
// "在 X 上发…", or English post/publish … to/on.
func desktopPublishAskRegexp(siteWords []string) *regexp.Regexp {
	places := []string{"公众号", "头条", "专栏", "博客", "账号", "主页", "平台", "网站", "社区", "论坛", "blog"}
	for _, w := range siteWords {
		if w = strings.TrimSpace(w); w != "" {
			places = append(places, regexp.QuoteMeta(w))
		}
	}
	p := strings.Join(places, "|")
	site := "(?:x^)" // never matches when no profile names a site
	if len(siteWords) > 0 {
		var q []string
		for _, w := range siteWords {
			q = append(q, regexp.QuoteMeta(w))
		}
		joined := strings.Join(q, "|")
		// Match both "发小红书" and "小红书发..." / "CSDN 发..." (e.g. bot_intake
		// rewrites "发到小红书、CSDN、知乎" into "按平台适配后发布：小红书发精简版，CSDN 发长文").
		site = "发(" + joined + ")|(" + joined + `)\s*(?:发布|发表|发[^现生觉出起送给回展挥明动])`
	}
	// A bare 发/贴/投 must aim at a named place: 「下单并发到默认收货地址」
	// ships a parcel and 「投到大屏」 casts the screen — neither is a post
	// (Bot 2's drink run, run_2166f510: read as a publish task, the research
	// phase refused shop_pick and the run stalled into "接连几步都失败").
	// 发布/发表 alone stay free — they are unambiguous post verbs.
	return regexp.MustCompile(`(?i)(发布|发表)(到|在|至|[:：])[^。\n]{1,20}|(发布|发表|发|贴|投)(到|在|至)[^。\n]{0,12}(` + p + `)|在\s*([a-z][\w.\-]*|` + p + `)[^。\n]{0,20}?(发布|发表|发[^现生觉出起送给回展挥明动])|` + site + `|(post|publish)\b[^.\n]{0,30}\b(to|on)\b`)
}

// desktopPublishAskMatcher is the publish-request test with negated clauses
// left out: a brief that says "不要发布到任何网站" (do not post anywhere) is
// the opposite of a publish request. Reading it as one put a résumé task
// under the publish plan, whose research phase refused deliver, so the file
// never reached the person (Bot 3, 2026-11-10).
type desktopPublishAskMatcher struct{ re *regexp.Regexp }

var desktopNegatedPublishRe = regexp.MustCompile(`(?i)(不要|不用|不必|无需|无须|别|勿|切勿|禁止|不得|不能|不准|不可|避免|不)\s*(再|再次|重新|重复|要|去|把[^。；;，,\n]{0,20}?)?\s*(发布|发表|发到|发在|发|贴|投)[^。；;，,！!？?\n]*|(?:do\s+not|don't|never|without)\s+(?:re-?)?(post|publish)[^.;,!?\n]*`)

var desktopPublishVerbRe = regexp.MustCompile(`(?i)发布|发表|\b(publish|post)\b`)

// desktopPublishStatusNounRe matches past-tense or status references to an
// existing post ("已发布", "发布状态", "发布结果") that describe reading/checking
// a post rather than creating a new one.
var desktopPublishStatusNounRe = regexp.MustCompile(`(?i)已发布|已发表|发布状态|发布结果|发布时间|发布记录|发布成功|发布失败`)

var (
	desktopCodeForgeTaskRe   = regexp.MustCompile(`(?i)\b(?:github|gitlab|gitee|bitbucket)\b|(?:github|gitlab|gitee|bitbucket)\.com`)
	desktopArticlePlaceCueRe = regexp.MustCompile(`(?i)公众号|头条|专栏|博客|blog|小红书|知乎|csdn|掘金|简书|微博|medium|substack`)
)

// MatchString reports a publish request, ignoring negated clauses.
func (m desktopPublishAskMatcher) MatchString(request string) bool {
	// 别 inside a word (分别/特别/区别…) is not a negation: 「并分别发布到知乎、
	// CSDN、小红书」 (run_854d0758) must stay a publish request.
	request = desktopNotNegationWordRe.ReplaceAllString(request, "　")
	hasNegation := desktopNegatedPublishRe.MatchString(request)
	cleaned := desktopNegatedPublishRe.ReplaceAllString(request, " ")
	// A GitHub/GitLab repo authorization or software release task ("在 github.com
	// 发起授权并发布 v1.0.0") is never an article publish_plan task unless it also
	// targets an article-publishing site/place. Misclassifying it traps the bot
	// in publish_plan(research), which refuses action=finish (Bot 1, 2026-12-28).
	if desktopCodeForgeTaskRe.MatchString(cleaned) &&
		len(browser.ProfilesForRequest(cleaned)) == 0 &&
		!desktopArticlePlaceCueRe.MatchString(cleaned) {
		return false
	}
	if m.re.MatchString(cleaned) {
		return true
	}
	// If the request explicitly forbids publishing ("不要重新发布", "不要发布")
	// and has no explicit target-publish clause, do not let the loose
	// site-profile fallback turn a read-only check into a publish task.
	if hasNegation {
		return false
	}
	cleanedForFallback := desktopPublishStatusNounRe.ReplaceAllString(cleaned, " ")
	// Site-profile-driven fallback: if the request names one or more known
	// publish sites AND contains a non-negated publish verb (e.g. intake
	// rewrites "准备发布内容：小红书、CSDN、知乎... 执行发布"), treat it as
	// a publish request without relying on exact preposition wording.
	return len(browser.ProfilesForRequest(cleanedForFallback)) > 0 && desktopPublishVerbRe.MatchString(cleanedForFallback)
}

var desktopNotNegationWordRe = regexp.MustCompile(`(分|特|区|类|个|级|告|识|辨|差|性|派|鉴|判|离|话)别`)

// desktopUnaskedFileAfterPublish refuses saving a copy once the result is
// published; with the style layer on it carries facts only.
func desktopUnaskedFileAfterPublish() error {
	if promptparts.Enabled() {
		return fmt.Errorf("refused: unasked_file — %s", promptparts.Fact("REFUSED", "reason", "unasked_file", "detail", "already published and no file was asked for", "next_allowed", "final_answer"))
	}
	return fmt.Errorf("refused: unasked_file — the result is already published and the request did not ask for a file; do not save a copy. Give the final answer with the link now")
}
