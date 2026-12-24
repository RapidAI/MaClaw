package browser

import (
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Structured publish bodies. The model writes the body as light Markdown
// (## headings, **bold**, lists, > quotes) or HTML, and marks where each
// picture goes with an anchor on its own line: [[img:N]] or
// [[img:N|caption]] places files[N-1] there. Rich editors get the HTML by a
// paste (the editor converts it, keeping bold and headings) with each picture
// pasted at its anchor; plain-text editors get readable text (bold becomes
// 【…】). The read-back fails the publish when a picture is missing or out of
// place, or the bold/headings did not survive.

type richDoc struct {
	segments []string // HTML before the first anchor, between anchors, after the last
	texts    []string // plain text of each segment
	// badAnchors: [[img:N]] lines that name no given file.
	badAnchors []int
	anchors    []int // file index (0-based) for the picture after segments[i]
	captions   []string
	plain      string // whole body as plain text for non-rich editors
	text       string // visible text in a rich editor (no markup)
	bold       []string
	headings   int
	rich       bool // the body carries structure or anchors
}

var (
	richAnchorRe   = regexp.MustCompile(`^\s*\[\[\s*(?:img|image|图)\s*[:：]\s*(\d+)\s*(?:\|([^\]]*))?\]\]\s*$`)
	richHeadRe     = regexp.MustCompile(`^(#{1,6})\s+(.+)$`)
	richULRe       = regexp.MustCompile(`^\s*[-*•]\s+(.+)$`)
	richOLRe       = regexp.MustCompile(`^\s*(\d+)[.)、]\s+(.+)$`)
	richQuoteRe    = regexp.MustCompile(`^\s*>\s?(.*)$`)
	richBoldRe     = regexp.MustCompile(`\*\*([^*\n]+?)\*\*|__([^_\n]+?)__`)
	richItalRe     = regexp.MustCompile(`(^|[^*])\*([^*\n]+?)\*`)
	richLinkRe     = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^)\s]+)\)`)
	richTagRe      = regexp.MustCompile(`(?i)</?(p|h[1-6]|strong|b|em|ul|ol|li|blockquote|br)\b[^>]*>`)
	richAnyTagRe   = regexp.MustCompile(`<[^>]+>`)
	richHTMLBoldRe = regexp.MustCompile(`(?is)<(strong|b)\b[^>]*>(.*?)</(strong|b)>`)
	richHTMLHeadRe = regexp.MustCompile(`(?i)<h[1-6]\b`)
)

func parseRichBody(body string, files int, plainBold ...string) richDoc {
	var d richDoc
	body = strings.ReplaceAll(body, "\r\n", "\n")
	isHTML := richTagRe.MatchString(body)
	orig := body
	if !isHTML {
		body = Paragraphize(body)
	}
	var cur []string
	flush := func() {
		seg := strings.Join(cur, "\n")
		cur = nil
		var h string
		if isHTML {
			h = seg
		} else {
			h = richMarkdownHTML(seg)
		}
		d.segments = append(d.segments, h)
		d.texts = append(d.texts, richHTMLText(h))
	}
	for _, ln := range strings.Split(body, "\n") {
		if m := richAnchorRe.FindStringSubmatch(ln); m != nil {
			n, _ := strconv.Atoi(m[1])
			if n < 1 || (files > 0 && n > files) {
				d.badAnchors = append(d.badAnchors, n)
				continue
			}
			if n >= 1 {
				flush()
				d.anchors = append(d.anchors, n-1)
				d.captions = append(d.captions, strings.TrimSpace(m[2]))
				continue
			}
		}
		cur = append(cur, ln)
	}
	flush()
	// a caption is the first line of the next segment, in italics
	for i, c := range d.captions {
		if c != "" {
			d.segments[i+1] = "<p><em>" + html.EscapeString(c) + "</em></p>" + d.segments[i+1]
			d.texts[i+1] = c + "\n" + d.texts[i+1]
		}
	}
	all := strings.Join(d.segments, "")
	for _, m := range richHTMLBoldRe.FindAllStringSubmatch(all, -1) {
		if t := strings.TrimSpace(richHTMLText(m[2])); t != "" {
			d.bold = append(d.bold, t)
		}
	}
	d.headings = len(richHTMLHeadRe.FindAllString(all, -1))
	d.rich = len(d.anchors) > 0 || len(d.bold) > 0 || d.headings > 0 || isHTML
	d.text = strings.Join(d.texts, "\n")
	d.plain = richHTMLPlain(all, plainBold...)
	if !d.rich {
		d.plain = orig
	}
	return d
}

func richInline(s string) string {
	s = html.EscapeString(s)
	s = richLinkRe.ReplaceAllString(s, `<a href="$2">$1</a>`)
	s = richBoldRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := richBoldRe.FindStringSubmatch(m)
		t := sm[1]
		if t == "" {
			t = sm[2]
		}
		return "<strong>" + t + "</strong>"
	})
	s = richItalRe.ReplaceAllString(s, "$1<em>$2</em>")
	return s
}

// richMarkdownHTML converts the light Markdown the pipeline accepts.
func richMarkdownHTML(md string) string {
	var b strings.Builder
	var para []string
	list := ""
	endPara := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + strings.Join(para, "<br>") + "</p>")
			para = nil
		}
	}
	endList := func() {
		if list != "" {
			b.WriteString("</" + list + ">")
			list = ""
		}
	}
	for _, ln := range strings.Split(md, "\n") {
		t := strings.TrimSpace(ln)
		switch {
		case t == "":
			endPara()
			endList()
		case richHeadRe.MatchString(t):
			endPara()
			endList()
			m := richHeadRe.FindStringSubmatch(t)
			lv := len(m[1]) + 1
			if lv > 4 {
				lv = 4
			}
			fmt.Fprintf(&b, "<h%d>%s</h%d>", lv, richInline(strings.Trim(m[2], "# ")), lv)
		case richULRe.MatchString(ln) && !strings.HasPrefix(t, "**"):
			endPara()
			if list != "ul" {
				endList()
				b.WriteString("<ul>")
				list = "ul"
			}
			b.WriteString("<li>" + richInline(richULRe.FindStringSubmatch(ln)[1]) + "</li>")
		case richOLRe.MatchString(ln):
			endPara()
			if list != "ol" {
				endList()
				b.WriteString("<ol>")
				list = "ol"
			}
			b.WriteString("<li>" + richInline(richOLRe.FindStringSubmatch(ln)[2]) + "</li>")
		case richQuoteRe.MatchString(ln):
			endPara()
			endList()
			b.WriteString("<blockquote>" + richInline(richQuoteRe.FindStringSubmatch(ln)[1]) + "</blockquote>")
		default:
			endList()
			para = append(para, richInline(t))
		}
	}
	endPara()
	endList()
	return b.String()
}

var richBlockEndRe = regexp.MustCompile(`(?i)</(p|h[1-6]|li|blockquote|ul|ol)>|<br\s*/?>`)

func richHTMLText(h string) string {
	h = richBlockEndRe.ReplaceAllString(h, "\n")
	h = richAnyTagRe.ReplaceAllString(h, "")
	return strings.TrimSpace(html.UnescapeString(h))
}

// richHTMLPlain renders HTML for a plain-text editor: headings and bold stay
// visible through plainBold ($1 = the text; a site profile may set e.g. a
// bracket form, the default keeps just the text), list items get a bullet.
func richHTMLPlain(h string, plainBold ...string) string {
	pb := "$1"
	if len(plainBold) > 0 && strings.Contains(plainBold[0], "$1") {
		pb = plainBold[0]
	}
	h = regexp.MustCompile(`(?is)<h[1-6][^>]*>(.*?)</h[1-6]>`).ReplaceAllString(h, "\n"+strings.ReplaceAll(pb, "$1", "${1}")+"\n\n")
	h = richHTMLBoldRe.ReplaceAllString(h, strings.ReplaceAll(pb, "$1", "${2}"))
	h = regexp.MustCompile(`(?i)<li[^>]*>`).ReplaceAllString(h, "• ")
	h = regexp.MustCompile(`(?i)<a [^>]*href="([^"]+)"[^>]*>(.*?)</a>`).ReplaceAllString(h, "$2 $1")
	// paragraphs, headings, lists and quotes end with a blank line so a
	// plain note editor shows them apart; list items and <br> one line
	h = regexp.MustCompile(`(?i)</(p|h[1-6]|ul|ol|blockquote)>`).ReplaceAllString(h, "\n\n")
	h = richBlockEndRe.ReplaceAllString(h, "\n")
	h = richAnyTagRe.ReplaceAllString(h, "")
	h = html.UnescapeString(h)
	h = regexp.MustCompile(`\n{3,}`).ReplaceAllString(h, "\n\n")
	return strings.TrimSpace(h)
}

// --- browser side ---

// publishPasteHTMLFn pastes HTML at the end of the editor; editors that
// ignore a synthetic paste get it through insertHTML.
const publishPasteHTMLFn = `function(h, t) { this.focus(); const end = () => { const s = getSelection(); const r = document.createRange(); r.selectNodeContents(this); r.collapse(false); s.removeAllRanges(); s.addRange(r); }; end(); const before = (this.innerText || '').length; const dt = new DataTransfer(); dt.setData('text/html', h); dt.setData('text/plain', t); const ev = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true}); this.dispatchEvent(ev); if (!ev.defaultPrevented || (this.innerText || '').length <= before) { end(); document.execCommand('insertHTML', false, h); } return String((this.innerText || '').length - before); }`

// publishPickerJS makes (once) a hidden file input of our own; the browser
// reads the files there, so the server never needs them on its disk.
const publishPickerJS = `(() => { let e = document.getElementById('__pub_picker'); if (!e) { e = document.createElement('input'); e.type = 'file'; e.multiple = true; e.id = '__pub_picker'; e.style.display = 'none'; document.documentElement.appendChild(e); } return e; })()`

func (p *publishRun) loadPicker() (string, error) {
	obj, err := p.element(publishPickerJS)
	if err != nil || obj == "" {
		return "", fmt.Errorf("no picker: %v", err)
	}
	if _, err := p.send("DOM.setFileInputFiles", map[string]interface{}{"objectId": obj, "files": p.spec.Files}); err != nil {
		return "", fmt.Errorf("browser could not read the files: %v", err)
	}
	n, _ := p.eval(`String(document.getElementById('__pub_picker').files.length)`)
	if n != strconv.Itoa(len(p.spec.Files)) {
		return "", fmt.Errorf("browser read %s of %d files", n, len(p.spec.Files))
	}
	return obj, nil
}

func (p *publishRun) imgCount(obj string) int {
	v, _ := p.call(obj, pictureCountFn)
	n, _ := strconv.Atoi(v)
	return n
}

// pasteFile pastes picker file k at the end of the editor and waits for one
// more <img>.
func (p *publishRun) pasteFile(obj string, k int) error {
	_, _ = p.call(obj, `function() { this.focus(); const s = getSelection(); const r = document.createRange(); r.selectNodeContents(this); r.collapse(false); s.removeAllRanges(); s.addRange(r); return 'ok'; }`)
	return p.pasteImageHere(obj, k)
}

// pasteImageHere pastes picker file k at the current caret and waits for
// one more <img>.
// pictureWait is how long one pasted picture may take to upload and show.
const pictureWait = 25 * time.Second

// publishImageDeliverFn hands one picker file to a contenteditable editor.
// A ClipboardEvent built with clipboardData is empty in Chrome (the browser
// does not keep that field on an untrusted paste), so editors that insert
// pictures from the clipboard never see the file. A drop event does keep
// its DataTransfer, and a paste event gets the same object defined on it.
const publishImageDeliverFn = `function(k) {
  const input = document.getElementById('__pub_picker');
  const f = input && input.files ? input.files[k] : null;
  if (!f) return 'no-file';
  const dt = new DataTransfer();
  dt.items.add(f);
  const fire = (type, Ctor) => {
    let ev;
    try { ev = new Ctor(type, {bubbles: true, cancelable: true, dataTransfer: dt}); }
    catch (e) { try { ev = new Event(type, {bubbles: true, cancelable: true}); } catch (e2) { return; } }
    try { Object.defineProperty(ev, 'dataTransfer', {configurable: true, value: dt}); } catch (e) {}
    try { Object.defineProperty(ev, 'clipboardData', {configurable: true, value: dt}); } catch (e) {}
    this.dispatchEvent(ev);
  };
  this.focus();
  fire('dragenter', DragEvent);
  fire('dragover', DragEvent);
  fire('drop', DragEvent);
  fire('paste', Event);
  return 'ok';
}`

func (p *publishRun) pasteImageHere(obj string, k int) error {
	before := p.imgCount(obj)
	if _, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishImageDeliverFn, "arguments": []map[string]interface{}{{"value": k}}, "returnByValue": true}); err != nil {
		return err
	}
	t0 := time.Now()
	deadline := t0.Add(pictureWait)
	var rose time.Time
	for time.Now().Before(deadline) {
		nowN := p.imgCount(obj)
		if nowN > before && rose.IsZero() {
			rose = time.Now()
		}
		if nowN <= before {
			rose = time.Time{}
		}
		var started, ok, failed, open int
		if p.net != nil {
			started, ok, failed, open = p.net.uploadStats(t0)
		}
		ready, waitErr := imageInsertReady(before, nowN, rose, started, ok, open, failed, time.Now())
		if waitErr != nil {
			return fmt.Errorf("picture %d: %w", k+1, waitErr)
		}
		if ready {
			time.Sleep(300 * time.Millisecond)
			if p.imgCount(obj) > before {
				return nil
			}
			rose = time.Time{}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return fmt.Errorf("picture %d did not stay in the editor", k+1)
}

// imageInsertReady reports that one delivered picture is still in the editor
// and, when the page started an upload, that upload has finished. A count
// that only flickered up is not ready. rose is when the count first rose.
func imageInsertReady(before, now int, rose time.Time, started, ok, open, failed int, nowT time.Time) (bool, error) {
	if failed > 0 {
		return false, fmt.Errorf("the editor's upload failed")
	}
	if now <= before || rose.IsZero() {
		return false, nil
	}
	held := nowT.Sub(rose) >= 800*time.Millisecond
	if !held {
		return false, nil
	}
	if started > 0 {
		return open == 0 && ok > 0, nil
	}
	return true, nil
}

// inputImageHere inserts picker file k through the editor's own image file
// input. Draft.js editors such as Zhihu treat a synthetic ClipboardEvent as
// a local preview and sometimes never start the upload; the same file set on
// their real input goes through the site's normal upload pipeline. The caret
// is already at the anchor because fillRich pastes the text segments in
// order.
func (p *publishRun) inputImageHere(obj string, k int) error {
	if _, err := p.eval(p.publishFileInputsJS()); err != nil {
		return err
	}
	before := p.imgCount(obj)
	var tried []string
	for inputIndex := 0; inputIndex < 4; inputIndex++ {
		if inputIndex > 0 && p.imgCount(obj) > before {
			// A slow upload from the previous file input just landed; do not
			// upload a second copy through the next input element.
			time.Sleep(300 * time.Millisecond)
			return nil
		}
		inputObj, err := p.element("(() => {" + publishHelpersJS + " return __all('[data-mc-file=\"" + fmt.Sprint(inputIndex) + "\"]')[0] || null; })()")
		if err != nil || inputObj == "" {
			break
		}
		// The caret belongs at the end of the segment just pasted. Setting a
		// file input does not focus the editor, and some Draft.js toolbars use
		// the current selection only when the editor still owns it.
		_, _ = p.call(obj, `function() { this.focus(); const s = getSelection(); const r = document.createRange(); r.selectNodeContents(this); r.collapse(false); s.removeAllRanges(); s.addRange(r); return 'ok'; }`)
		t0 := time.Now()
		// A retry with the same file name must still produce a change event.
		_, _ = p.call(inputObj, `function() { try { this.value = ''; } catch (e) {} return 'ok'; }`)
		if _, err := p.send("DOM.setFileInputFiles", map[string]interface{}{"objectId": inputObj, "files": []string{p.spec.Files[k]}}); err != nil {
			tried = append(tried, fmt.Sprintf("input %d: %v", inputIndex+1, err))
			continue
		}
		previewDeadline := time.Now().Add(inputImagePreviewWait)
		for time.Now().Before(previewDeadline) {
			if p.imgCount(obj) > before {
				if err := p.waitInputImageUpload(t0, k); err != nil {
					return err
				}
				time.Sleep(300 * time.Millisecond)
				return nil
			}
			time.Sleep(250 * time.Millisecond)
		}
		tried = append(tried, fmt.Sprintf("input %d produced no editor image", inputIndex+1))
	}
	if len(tried) == 0 {
		return fmt.Errorf("no editor image file input")
	}
	return fmt.Errorf("picture %d did not show in the editor after the file input was set (%s)", k+1, strings.Join(tried, "; "))
}

// inputImagePreviewWait is long enough for the editor's own FileReader /
// upload start to insert a preview. A wrong input (a cover-image input, for
// example) must not cost the whole picture budget before the next candidate.
const inputImagePreviewWait = 5 * time.Second

// waitInputImageUpload lets one input upload finish before the next file is
// set. Zhihu reuses its image input; putting the next file on it while the
// previous upload is still open can cancel that upload even though the local
// preview already appeared. No upload request within a short grace period is
// not an error here: the later structure check distinguishes a lazy editor
// from one that never stores the file.
func (p *publishRun) waitInputImageUpload(t0 time.Time, k int) error {
	if p.net == nil {
		time.Sleep(800 * time.Millisecond)
		return nil
	}
	deadline := time.Now().Add(pictureWait)
	started := false
	for time.Now().Before(deadline) {
		n, ok, failed, open := p.net.uploadStats(t0)
		if n > 0 {
			started = true
		}
		if failed > 0 {
			return fmt.Errorf("picture %d upload failed (%s)", k+1, p.net.uploadFailureText(t0))
		}
		if started && open == 0 && ok > 0 {
			return nil
		}
		if !started && time.Since(t0) > 4*time.Second {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("picture %d upload did not finish within %s", k+1, pictureWait)
}

var richPasteBlockEndRe = regexp.MustCompile(`(?i)</(?:p|h[1-6]|ul|ol|pre|blockquote|table|div)>|<hr\s*/?>`)

// splitRichHTMLChunks splits a large HTML segment at top-level block closing
// tags so rich-text editors (Draft.js / ProseMirror / Slate) never freeze the
// browser main thread and trigger CDP Runtime.callFunctionOn timeouts on a
// single giant paste event.
func splitRichHTMLChunks(h string, maxRunes int) []string {
	if maxRunes <= 0 || len([]rune(h)) <= maxRunes {
		return []string{h}
	}
	locs := richPasteBlockEndRe.FindAllStringIndex(h, -1)
	if len(locs) < 2 {
		return []string{h}
	}
	var chunks []string
	start := 0
	for i, loc := range locs {
		end := loc[1]
		part := h[start:end]
		// Flush when this chunk reaches the target size, or on the last match
		// if trailing text follows.
		if len([]rune(part)) >= maxRunes || i == len(locs)-1 {
			if strings.TrimSpace(part) != "" {
				chunks = append(chunks, part)
			}
			start = end
		}
	}
	if start < len(h) {
		if tail := h[start:]; strings.TrimSpace(tail) != "" {
			chunks = append(chunks, tail)
		}
	}
	if len(chunks) == 0 {
		return []string{h}
	}
	return chunks
}

func (p *publishRun) pasteHTML(obj, h, text string) error {
	if strings.TrimSpace(text) == "" && !strings.Contains(h, "<") {
		return nil
	}
	chunks := []string{h}
	if strings.Contains(h, "<") && len([]rune(h)) > 1200 {
		chunks = splitRichHTMLChunks(h, 1000)
	}
	for idx, chunk := range chunks {
		chunkText := text
		if len(chunks) > 1 {
			chunkText = ""
			if idx == 0 && !strings.Contains(chunk, "<") {
				chunkText = chunk
			}
		}
		_, err := p.send("Runtime.callFunctionOn", map[string]interface{}{
			"objectId":            obj,
			"functionDeclaration": publishPasteHTMLFn,
			"arguments":           []map[string]interface{}{{"value": chunk}, {"value": chunkText}},
			"returnByValue":       true,
		})
		if err != nil {
			return err
		}
		if len(chunks) > 1 {
			time.Sleep(150 * time.Millisecond)
		}
	}
	time.Sleep(250 * time.Millisecond)
	return nil
}

// fillRich writes a structured body into a rich editor: each segment pasted
// as HTML, each anchored picture pasted right after its segment.
func (p *publishRun) fillRich(obj string) (string, error) {
	// A resumed draft that already holds exactly this article must not be
	// cleared and pasted again. Re-pasting is how a retry turns one Zhihu
	// draft into duplicated text and duplicated pictures.
	if got, _ := p.call(obj, readValueFn); holdsClean(got, p.doc.text) && p.imgCount(obj) == len(p.doc.anchors) {
		if st, err := p.readStructure(obj); err == nil && st.Pending == 0 && len(st.Missing) == 0 && len(st.Misplaced) == 0 && st.Bold >= len(p.doc.bold) && st.Heads >= p.doc.headings {
			p.imagesPlaced = len(p.doc.anchors)
			return fmt.Sprintf("draft already holds %d chars as formatted text with %d picture(s); nothing re-pasted", len([]rune(got)), len(p.doc.anchors)), nil
		}
	}
	if err := p.focusAndClear(obj); err != nil {
		return "", err
	}
	if len(p.doc.anchors) > 0 {
		if _, err := p.loadPicker(); err != nil {
			return "", err
		}
	}
	inputPaste := p.spec.ImageMode == "input_paste"
	for i, seg := range p.doc.segments {
		if err := p.pasteHTML(obj, seg, p.doc.texts[i]); err != nil {
			return "", err
		}
		if i < len(p.doc.anchors) {
			k := p.doc.anchors[i]
			var inputErr error
			if inputPaste {
				beforeImg := p.imgCount(obj)
				if err := p.inputImageHere(obj, k); err == nil {
					continue
				} else {
					inputErr = err
					// If the file input already inserted an <img> into the editor
					// before timing out or failing upload verification, do not
					// fall back to pasteFile — pasting would insert a duplicate.
					if p.imgCount(obj) > beforeImg {
						return "", inputErr
					}
				}
			}
			if err := p.pasteFile(obj, k); err != nil {
				if inputErr != nil {
					return "", fmt.Errorf("file input failed: %v; paste fallback failed: %v", inputErr, err)
				}
				return "", err
			}
		}
	}
	p.imagesPlaced = len(p.doc.anchors)
	p.lastEdit = time.Now()
	got, _ := p.call(obj, readValueFn)
	if !holdsClean(got, p.doc.text) {
		return "", fmt.Errorf("body read back %d chars (%q) instead of the text", len([]rune(got)), clipRunes(got, 24))
	}
	return fmt.Sprintf("body holds %d chars as formatted text with %d picture(s) at their anchors", len([]rune(got)), len(p.doc.anchors)), nil
}

// publishStructureFn checks a container (the editor, or the published
// article) for the pictures in order at their anchors and for the bold and
// heading formatting. It returns JSON {imgs, misplaced:[...], bold, heads}.
const publishStructureFn = `function(spec) { const n = s => (s || '').replace(/\s+/g, ''); let txt = ''; const imgs = []; let pending = 0; const w = document.createTreeWalker(this, NodeFilter.SHOW_TEXT | NodeFilter.SHOW_ELEMENT); for (let x = w.currentNode; x; x = w.nextNode()) { if (x.nodeType === 3) { const p = x.parentElement; if (p && p.closest('script,style,noscript')) continue; txt += n(x.nodeValue); } else if (x.tagName === 'IMG') { const r = x.getBoundingClientRect(); const remote = [...x.attributes].some(a => /^(?:https?:)?\/\//i.test((a.value || '').trim())); const big = remote || Math.max(x.naturalWidth || 0, r.width || 0) >= 60; if (big) { imgs.push(txt.length); if (!remote) pending++; } } } const mis = [], missing = []; for (let i = 0; i < spec.anchors; i++) { const at = imgs[i]; if (at === undefined) { mis.push('picture ' + (i + 1) + ' missing'); missing.push(i); continue; } const a = n(spec.before[i]).slice(-12), b = n(spec.after[i]).slice(0, 12); const ia = a ? txt.indexOf(a) : 0; const ib = b ? txt.indexOf(b, ia < 0 ? 0 : ia) : txt.length; if (ia < 0 || ib < 0) { mis.push('text around picture ' + (i + 1) + ' not found'); continue; } if (at < ia + a.length - 1 || at > ib + 1) mis.push('picture ' + (i + 1) + ' is not after "' + spec.before[i].slice(-12) + '"'); } const bel = [...this.querySelectorAll('strong,b')].concat([...this.querySelectorAll('span,em')].filter(e => parseInt(getComputedStyle(e).fontWeight) >= 600)); const btxt = n(bel.map(e => e.innerText).join('|')); const boldOK = spec.bold.filter(b => btxt.includes(n(b).slice(0, 8))).length; const qt = n([...this.querySelectorAll('blockquote')].filter(q => !q.parentElement.closest('blockquote')).map(q => q.innerText).join('')).length; return JSON.stringify({missing: missing, quote: txt.length ? qt / txt.length : 0, pending: pending, imgs: imgs.length, misplaced: mis, bold: boldOK, heads: this.querySelectorAll('h1,h2,h3,h4,h5,h6').length}); }`

type structureResult struct {
	Imgs      int      `json:"imgs"`
	Misplaced []string `json:"misplaced"`
	Bold      int      `json:"bold"`
	Heads     int      `json:"heads"`
	Pending   int      `json:"pending"`
	Quote     float64  `json:"quote"`
	Missing   []int    `json:"missing"`
}

func (p *publishRun) structureSpec() map[string]interface{} {
	var before, after []string
	for i := range p.doc.anchors {
		before = append(before, p.doc.texts[i])
		after = append(after, p.doc.texts[i+1])
	}
	bold := p.doc.bold
	if bold == nil {
		bold = []string{}
	}
	if before == nil {
		before, after = []string{}, []string{}
	}
	return map[string]interface{}{"anchors": len(p.doc.anchors), "before": before, "after": after, "bold": bold}
}

// checkStructure runs publishStructureFn on obj and names what is wrong.
// A picture that does not reference a server URL yet is waited for while
// the page is still uploading, and fails when an upload request fails.
// On the editor, a quiet local preview with no upload request is the file
// the submit will send. On the published page that same preview is missing
// from the post.
func (p *publishRun) checkStructure(obj, where string) (string, error) {
	start := time.Now()
	fallback := start.Add(minDur(2*p.spec.StepBudget-15*time.Second, 45*time.Second))
	for {
		sum, pending, missing, err := p.checkStructureOnce(obj, where)
		// A formatting problem is terminal. A picture the structure walk
		// recorded as missing, or one still only a local preview, is the
		// same wait: the upload pipeline has not finished.
		if err != nil && !structurePictureGap(missing) {
			return sum, err
		}
		if err == nil && pending == 0 {
			return sum, nil
		}
		if p.net == nil {
			if time.Now().After(fallback) {
				if err != nil {
					return sum, err
				}
				return sum, fmt.Errorf("%s: %d picture(s) are not stored by the site yet; publishing now would drop them", where, pending)
			}
		} else {
			if fails := p.net.uploadFailedSince(start.Add(-publishUploadLookback)); len(fails) > 0 {
				n := pending
				if n == 0 {
					n = 1
				}
				return sum, fmt.Errorf("%s: %d picture(s) not stored: the site's upload failed (%s)", where, n, strings.Join(fails, "; "))
			}
			if n, since := p.net.idleFor(); n == 0 && since > publishUploadIdle && !p.progressBusy() {
				started, _, _, _ := p.net.uploadStats(start.Add(-publishUploadLookback))
				if localPreviewMaySubmit(where, started) && err == nil {
					return sum, nil
				}
				if err != nil {
					return sum, err
				}
				return sum, fmt.Errorf("%s: %d picture(s) not stored and the page has made no request about them for %s", where, pending, publishUploadIdle)
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// localPreviewMaySubmit: the editor is holding the file the submit sends
// when no upload request was seen. The published page is the site's own
// copy, so a picture still local there is not in the post.
func localPreviewMaySubmit(where string, uploadsSeen int) bool {
	return uploadsSeen == 0 && where != "published page"
}

// publishUploadIdle: pictures still local with no writing request for this
// long will not be stored. publishUploadLookback: upload failures this long
// before a check started count (the paste happened earlier).
const (
	publishUploadIdle     = 15 * time.Second
	publishUploadLookback = 5 * time.Minute
)

func (p *publishRun) checkStructureOnce(obj, where string) (string, int, []int, error) {
	raw, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishStructureFn, "arguments": []map[string]interface{}{{"value": p.structureSpec()}}, "returnByValue": true})
	if err != nil {
		return "", 0, nil, err
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	var r structureResult
	_ = json.Unmarshal([]byte(out.Result.Value), &r)
	p.lastMissing = r.Missing
	var bad []string
	bad = append(bad, r.Misplaced...)
	if nb := len(p.doc.bold); nb > 0 && r.Bold*2 < nb {
		bad = append(bad, fmt.Sprintf("bold kept on %d of %d key points", r.Bold, nb))
	}
	if want := quoteShare(p.spec.Body); r.Quote > want+0.3 {
		bad = append(bad, fmt.Sprintf("%.0f%% of the body ended up inside a quote block (the editor kept the quote style after a quoted line); write that line as a normal paragraph", r.Quote*100))
	}
	if p.doc.headings > 0 && r.Heads == 0 {
		bad = append(bad, "headings were lost")
	}
	sum := fmt.Sprintf("%s: %d picture(s), %d/%d bold, %d heading(s)", where, r.Imgs, r.Bold, len(p.doc.bold), r.Heads)
	if len(bad) > 0 {
		return sum, 0, r.Missing, fmt.Errorf("%s: %s", where, strings.Join(bad, "; "))
	}
	return sum + " — pictures in place, formatting kept", r.Pending, nil, nil
}

// articleExpr finds the published article: the smallest element holding the
// start and the end of the body text.
func (p *publishRun) articleExpr() string {
	a := clipRunes(normText(p.doc.texts[0]), 10)
	z := []rune(normText(p.doc.text))
	if len(z) > 10 {
		z = z[len(z)-10:]
	}
	return `(() => { const n = s => (s || '').replace(/\s+/g, ''); const a = ` + jsq(a) + `, z = ` + jsq(string(z)) + `; let best = null; for (const e of document.querySelectorAll('article,main,section,div')) { const t = n(e.innerText); if (t.includes(a) && t.includes(z) && (!best || t.length < n(best.innerText).length)) best = e; } return best; })()`
}

// checkPublished re-reads the published page for pictures and formatting.
// The page is the site's rendering of what it stored, so one settled read
// is the answer; a picture missing there is missing from the post.
func (p *publishRun) checkPublished() (string, error) {
	var last error
	var sum string
	deadline := time.Now().Add(minDur(p.spec.StepBudget, 15*time.Second))
	for {
		obj, err := p.element(p.articleExpr())
		if err == nil && obj != "" {
			sum, last = p.checkStructure(obj, "published page")
			if last == nil {
				return sum, nil
			}
		} else {
			last = fmt.Errorf("published page: article text not found")
		}
		if time.Now().After(deadline) {
			return sum, last
		}
		time.Sleep(time.Second)
	}
}

// quoteShare is the share of the body's characters on Markdown quote lines.
func quoteShare(body string) float64 {
	all, q := 0, 0
	for _, ln := range strings.Split(body, "\n") {
		k := len([]rune(strings.TrimSpace(ln)))
		all += k
		if richQuoteRe.MatchString(ln) {
			q += k
		}
	}
	if all == 0 {
		return 0
	}
	return float64(q) / float64(all)
}

// structureCounts reads pending pictures, pictures, bold and headings once.
func (p *publishRun) structureCounts(obj string) (int, int, int, int) {
	raw, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishStructureFn, "arguments": []map[string]interface{}{{"value": p.structureSpec()}}, "returnByValue": true})
	if err != nil {
		return 0, -1, -1, -1
	}
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &out)
	var r structureResult
	_ = json.Unmarshal([]byte(out.Result.Value), &r)
	return r.Pending, r.Imgs, r.Bold, r.Heads
}
