package browser

// Pictures into a markdown editor (CSDN editor.csdn.net/md): the editor
// uploads a pasted picture itself and writes its own ![..](https://..) link.
// Pasting the next picture while one is still uploading lost pictures and
// doubled links (run_b0a85008: 4 pasted, 2 links, both the same URL), so
// each picture is pasted alone and counts only once a NEW remote link for
// it is in the text and the page's uploads are quiet. Every picture must
// end with its own distinct link; anything less stops before the submit.

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var (
	mdImageLinkRe     = regexp.MustCompile(`!\[[^\]\n]*\]\((https?://[^)\s]+)`)
	mdImageTagRe      = regexp.MustCompile(`(?i)<img[^>]+src=["'](https?://[^"']+)`)
	mdImageLinkFullRe = regexp.MustCompile(`!\[[^\]\n]*\]\((https?://[^)\s]+)[^)\n]*\)`)
	mdImageTagFullRe  = regexp.MustCompile(`(?i)<img[^>]+src=["'](https?://[^"']+)["'][^>]*>`)
)

// markdownImageURLs: the remote picture URLs a markdown text links, in
// order, each once.
func markdownImageURLs(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, re := range []*regexp.Regexp{mdImageLinkRe, mdImageTagRe} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if u := m[1]; !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out
}

func markdownImageRefCount(text string) int {
	return len(mdImageLinkFullRe.FindAllString(text, -1)) + len(mdImageTagFullRe.FindAllString(text, -1))
}

// markdownNormalizeImageLinks keeps the first want distinct picture links
// (each once) and removes later duplicates/extras. A retry may leave the
// upload on the site, but the markdown source must not carry the same
// picture twice into readback or submit.
func markdownNormalizeImageLinks(text string, want int) string {
	if want < 0 {
		want = 0
	}
	keep := map[string]bool{}
	for _, u := range markdownImageURLs(text) {
		if len(keep) >= want {
			break
		}
		keep[u] = true
	}
	used := map[string]bool{}
	replace := func(re *regexp.Regexp, s string) string {
		return re.ReplaceAllStringFunc(s, func(token string) string {
			m := re.FindStringSubmatch(token)
			if len(m) < 2 {
				return ""
			}
			u := m[1]
			if keep[u] && !used[u] {
				used[u] = true
				return token
			}
			return ""
		})
	}
	text = replace(mdImageLinkFullRe, text)
	text = replace(mdImageTagFullRe, text)
	blankRun := regexp.MustCompile(`\n[ \t]*\n[ \t]*\n+`)
	return strings.TrimSpace(blankRun.ReplaceAllString(text, "\n\n"))
}

// markdownReusePlan treats picture links already in this draft as the first
// pictures of the plan. Only the missing tail is uploaded again.
func markdownReusePlan(existing []string, files int) (links []string, startAt int, done bool) {
	if len(existing) > files {
		existing = existing[:files]
	}
	links = append([]string(nil), existing...)
	return links, len(links), len(links) == files
}

func markdownAppendLinks(text string, links []string) string {
	text = strings.TrimRight(text, " \t\r\n")
	for _, u := range links {
		text += "\n\n![](" + u + ")"
	}
	return text + "\n"
}

func (p *publishRun) markdownPicturePlanCount() int {
	files := len(p.spec.Files)
	if p.spec.TrialPictures > 0 && p.spec.TrialPictures < files {
		files = p.spec.TrialPictures
	}
	return files
}

// publishPasteImageFn pastes picker file k; an SVG is drawn to a PNG first
// (CSDN's picture upload takes png/jpg/gif/webp/bmp only).
const publishPasteImageFn = `async function(k, svgToPNG) {
  let f = document.getElementById('__pub_picker').files[k];
  if (svgToPNG && (/svg/i.test(f.type) || /\.svg$/i.test(f.name))) {
    const u = URL.createObjectURL(f);
    const img = new Image();
    await new Promise((res, rej) => { img.onload = res; img.onerror = () => rej(new Error('svg did not load')); img.src = u; });
    const w = img.naturalWidth || 1200, h = img.naturalHeight || 800;
    const s = Math.max(1, Math.min(3, 1600 / w));
    const c = document.createElement('canvas');
    c.width = Math.round(w * s); c.height = Math.round(h * s);
    const g = c.getContext('2d');
    g.fillStyle = '#fff'; g.fillRect(0, 0, c.width, c.height);
    g.drawImage(img, 0, 0, c.width, c.height);
    URL.revokeObjectURL(u);
    const b = await new Promise(r => c.toBlob(r, 'image/png'));
    if (!b) throw new Error('svg could not be converted');
    f = new File([b], f.name.replace(/\.svg$/i, '') + '.png', {type: 'image/png'});
  }
  this.focus();
  const sel = getSelection(); const r = document.createRange(); r.selectNodeContents(this); r.collapse(false); sel.removeAllRanges(); sel.addRange(r);
  const dt = new DataTransfer(); dt.items.add(f);
  this.dispatchEvent(new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true}));
  return f.type || 'file';
}`

// mdDefaultPrepKeys/mdDefaultSettle: before each picture of a markdown body,
// end of text and a new line, after the previous insert settled.
var (
	// MarkdownPictureCaretDefault turns the default on (tests of the
	// recovery mechanism itself turn it off to exercise a caret regression).
	MarkdownPictureCaretDefault = true
	mdDefaultPrepKeys           = []string{"ctrl+End", "Enter"}
	mdDefaultSettle             = 1500 * time.Millisecond
)

// mdPictureWait: one picture's upload and link (CSDN takes 5-15 s). A var
// so a fixture test can shrink the wait instead of sleeping the full
// production budget behind a deliberately stalled upload.
var mdPictureWait = 30 * time.Second

func (p *publishRun) mdText(obj string) string {
	v, _ := p.call(obj, readValueFn)
	return v
}

// setMarkdownTextAPI replaces the markdown document through the editor's
// own API. It is used only to reconcile duplicate picture links after a
// retry; when the editor has no such API the publish stops instead of
// submitting a duplicated draft.
func (p *publishRun) setMarkdownTextAPI(obj, text string) error {
	v, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishMarkdownAPIFn, "arguments": []map[string]interface{}{{"value": text}}, "returnByValue": true})
	if err != nil {
		return err
	}
	if !strings.Contains(string(v), "set") {
		return fmt.Errorf("the markdown editor exposes no document API")
	}
	time.Sleep(300 * time.Millisecond)
	return nil
}

// insertMarkdownLink appends an uploaded picture's URL when the site stored
// the bytes but the editor failed to insert its own markdown link.
func (p *publishRun) insertMarkdownLink(obj, url string) error {
	text := strings.TrimRight(p.mdText(obj), " \t\r\n") + "\n\n![](" + url + ")\n"
	if err := p.setMarkdownTextAPI(obj, text); err != nil {
		return err
	}
	if got := p.mdText(obj); !strings.Contains(got, url) {
		return fmt.Errorf("the uploaded picture link did not stay in the editor")
	}
	return nil
}

// quietUploads waits for the page's writes (uploads, autosave) to settle.
func (p *publishRun) quietUploads(max time.Duration) {
	if p.net != nil {
		p.net.waitQuiet(800*time.Millisecond, max)
	}
}

// settlePictures waits for the page's picture uploads to finish before the
// next picture goes in. Only uploads are waited for: the editor's other
// writes (autosave, analytics) are not a picture's business, and waiting
// for the whole page to fall silent cost the publish run seconds per
// picture on a chatty editor page.
func (p *publishRun) settlePictures(max time.Duration) {
	if p.net != nil {
		p.net.settleUploads(500*time.Millisecond, max)
	}
}

// What to do when the editor's picture input took the file but no link
// showed up in the text in time.
const (
	markdownUploadTakeLink   = "take-stored-link"
	markdownUploadWait       = "wait-for-upload"
	markdownUploadPasteAgain = "paste-again"
)

// markdownUploadDecision: the site stored the picture (stored>0), the
// upload is still in flight (open>0), or nothing reached the site at all.
// Pasting the picture a second time while its upload is still in flight
// uploads it twice and leaves the draft with two links for one picture.
func markdownUploadDecision(stored, open int) string {
	switch {
	case stored > 0:
		return markdownUploadTakeLink
	case open > 0:
		return markdownUploadWait
	}
	return markdownUploadPasteAgain
}

// settleStoredUpload: the editor's picture input was given the file, but
// no link appeared in the text in time. When the site stored the upload —
// or is still storing it — its answer carries the picture's link: take it
// and write it into the document instead of pasting the picture a second
// time. ok is false when nothing was stored, so the caller may paste it
// again.
func (p *publishRun) settleStoredUpload(obj string, k int, known map[string]bool, t0 time.Time) (string, bool) {
	if p.net == nil {
		return "", false
	}
	_, ok, _, open := p.net.uploadStats(t0)
	switch markdownUploadDecision(ok, open) {
	case markdownUploadPasteAgain:
		// The input never reached the site: nothing was stored.
		return "", false
	case markdownUploadWait:
		// The upload is still in flight; give it the same wait a
		// picture gets, then take its answer if it landed.
		end := time.Now().Add(mdPictureWait)
		for time.Now().Before(end) {
			p.net.settleUploads(500*time.Millisecond, 5*time.Second)
			_, ok, _, open = p.net.uploadStats(t0)
			if markdownUploadDecision(ok, open) == markdownUploadTakeLink {
				break
			}
		}
	}
	_, ok, _, _ = p.net.uploadStats(t0)
	if ok == 0 {
		return "", false
	}
	for _, u := range p.net.uploadImageURLsSince(t0) {
		if known[u] {
			continue
		}
		if err := p.insertMarkdownLink(obj, u); err != nil {
			return "", false
		}
		known[u] = true
		p.mdViaInput++
		return u, true
	}
	return "", false
}

// errPictureLost: inserting one picture removed a picture link the editor
// held before. It is measured, not guessed: the earlier link is gone from
// the editor text while the new upload was stored or not.
type errPictureLost struct {
	lost, at int
	stored   bool
	// url is the link the editor dropped. The site's CDN already holds
	// the bytes, so the link can be written back into the document.
	url string
}

func (e errPictureLost) Error() string {
	how := "and no new link for it appeared"
	if e.stored {
		how = "although the site stored its upload"
	}
	return fmt.Sprintf("regression: inserting picture %d removed picture %d's link from the editor text (%s); nothing was submitted", e.at, e.lost, how)
}

// prepInsert runs the strategy's native key chords in the editor before a
// picture goes in (trusted input: editors that keep their own caret update
// it from real keys, not from a script-set selection).
func (p *publishRun) prepInsert(obj string) error {
	if p.spec.InsertSettle > 0 {
		time.Sleep(p.spec.InsertSettle)
	}
	if len(p.spec.InsertPrepKeys) == 0 {
		return nil
	}
	if _, err := p.call(obj, "function(){ this.focus(); return 'ok'; }"); err != nil {
		return err
	}
	for _, chord := range p.spec.InsertPrepKeys {
		if err := p.pressChord(chord); err != nil {
			return fmt.Errorf("key %s: %v", chord, err)
		}
		time.Sleep(60 * time.Millisecond)
	}
	return nil
}

// pasteOneMarkdown pastes picture k and waits for a link not in known; an
// earlier link (have) that disappears meanwhile is a regression.
func (p *publishRun) pasteOneMarkdown(obj string, k int, known map[string]bool, have []string) (string, error) {
	if err := p.prepInsert(obj); err != nil {
		return "", err
	}
	if k < len(p.spec.Files) && !p.mdInputFailed {
		// The editor's own picture input first: one file, the site's own
		// upload path (a synthetic paste into CSDN's editor wiped every
		// second picture in run_5ecb9d6d). No input or no link: paste.
		if in, _ := p.element(mdImageInputJS); in != "" {
			t0 := time.Now()
			// Clearing first: setting the same file path twice fires no
			// change event, so a same-bytes retry would go nowhere
			// (the rich input path in inputImageHere already does this).
			_, _ = p.call(in, `function() { try { this.value = ''; } catch (e) {} return 'ok'; }`)
			if _, err := p.send("DOM.setFileInputFiles", map[string]interface{}{"objectId": in, "files": []string{p.spec.Files[k]}}); err == nil {
				u, werr := p.waitMarkdownLink(obj, k, known, have, t0)
				var lost errPictureLost
				if werr == nil || errors.As(werr, &lost) || strings.Contains(werr.Error(), "upload failed") {
					if werr == nil {
						p.mdViaInput++
					}
					return u, werr
				}
				// The input took the file but no link showed up in time. The
				// upload may still be in flight: pasting the same picture again
				// would upload it twice and leave the draft with two links for
				// one picture. Wait for the upload the site already accepted
				// and write its link instead.
				if u2, ok := p.settleStoredUpload(obj, k, known, t0); ok {
					return u2, nil
				}
				p.mdInputFailed = true
			}
		}
	}
	t0 := time.Now()
	if _, err := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishPasteImageFn, "arguments": []map[string]interface{}{{"value": k}, {"value": true}}, "awaitPromise": true, "returnByValue": true}); err != nil {
		return "", err
	}
	return p.waitMarkdownLink(obj, k, known, have, t0)
}

// mdImageInputJS: the editor's own picture file input (not the run's
// hidden picker, not one inside an open dialog such as a cover upload).
const mdImageInputJS = `(() => { const all = []; const walk = r => { r.querySelectorAll('input[type=file]').forEach(e => all.push(e)); r.querySelectorAll('*').forEach(n => { if (n.shadowRoot) walk(n.shadowRoot); }); }; walk(document); const ok = e => e.id !== '__pub_picker' && !e.disabled && !e.closest('[role=dialog],.el-dialog,.modal,[class*=modal],[class*=dialog]'); const img = all.filter(e => ok(e) && /image|\.(png|jpe?g|gif|webp)/i.test(e.accept || '')); return img[0] || null; })()`

// waitMarkdownLink waits for picture k's own new link after t0; an earlier
// link (have) that disappears meanwhile is a regression.
func (p *publishRun) waitMarkdownLink(obj string, k int, known map[string]bool, have []string, t0 time.Time) (string, error) {
	end := time.Now().Add(mdPictureWait)
	for time.Now().Before(end) {
		time.Sleep(500 * time.Millisecond)
		ok, _, failed, _ := p.net.uploadStats(t0)
		if failed > 0 {
			return "", fmt.Errorf("the site's upload failed: %s", p.net.uploadFailureText(t0))
		}
		text := p.mdText(obj)
		for i, u := range have {
			if !strings.Contains(text, u) {
				// Give the editor a moment: a re-render can drop and
				// restore text; a lost link stays lost.
				time.Sleep(1500 * time.Millisecond)
				if !strings.Contains(p.mdText(obj), u) {
					return "", errPictureLost{lost: i + 1, at: k + 1, stored: ok > 0, url: u}
				}
			}
		}
		var fresh []string
		for _, u := range markdownImageURLs(text) {
			if !known[u] {
				fresh = append(fresh, u)
			}
		}
		if len(fresh) == 0 {
			// The upload can be stored while the editor fails to insert its
			// link. After a short grace period, use the URL from the site's
			// upload answer and insert that link deterministically instead of
			// pasting the same picture again.
			if ok > 0 && time.Since(t0) > 5*time.Second {
				for _, u := range p.net.uploadImageURLsSince(t0) {
					if known[u] {
						continue
					}
					if err := p.insertMarkdownLink(obj, u); err != nil {
						return "", fmt.Errorf("the site stored picture %d but the editor did not insert its link, and the link could not be added (%v)", k+1, err)
					}
					known[u] = true
					return u, nil
				}
			}
			continue
		}
		// The link is in; let the upload and the editor's save finish
		// before the next paste, then take what the text holds now.
		p.settlePictures(8 * time.Second)
		for _, u := range markdownImageURLs(p.mdText(obj)) {
			if !known[u] {
				known[u] = true
			}
		}
		return fresh[0], nil
	}
	return "", fmt.Errorf("no new picture link after %s", mdPictureWait)
}

// freshMarkdownLinks: the picture links the editor holds that are not known
// yet — the ones a new picture brought in.
func freshMarkdownLinks(text string, known map[string]bool) []string {
	var out []string
	for _, u := range markdownImageURLs(text) {
		if !known[u] {
			known[u] = true
			out = append(out, u)
		}
	}
	return out
}

// markdownTextWithLinks: the text the editor held before a picture went in
// plus the links the new picture got, so a link the editor dropped while
// inserting comes back in its place.
func markdownTextWithLinks(preText string, fresh []string) string {
	text := strings.TrimRight(preText, " \t\r\n")
	for _, u := range fresh {
		if !strings.Contains(text, u) {
			text += "\n\n![](" + u + ")"
		}
	}
	return text + "\n"
}

// restoreDroppedMarkdownPicture writes the picture links back into the
// markdown document when the editor dropped one while it inserted the next
// picture: the text the editor held before the insert (every earlier link
// in its place) plus the link the new picture got. The site's CDN already
// holds the bytes, so the link is all that was missing.
func (p *publishRun) restoreDroppedMarkdownPicture(obj, preText string, want, fresh []string) error {
	if err := p.writeMarkdownText(obj, markdownTextWithLinks(preText, fresh)); err != nil {
		return err
	}
	got := p.mdText(obj)
	for _, u := range want {
		if !strings.Contains(got, u) {
			return fmt.Errorf("picture link %s did not stay in the editor", u)
		}
	}
	return nil
}

// writeMarkdownText puts text into the markdown editor and reads it back:
// the editor's own document API first (CodeMirror 5/6 hold the document; no
// key handling runs), then one trusted insert (the way the body is filled),
// then a text paste.
func (p *publishRun) writeMarkdownText(obj, text string) error {
	why := "no method"
	for _, how := range []string{"api", "insert", "paste"} {
		switch how {
		case "api":
			v, _ := p.send("Runtime.callFunctionOn", map[string]interface{}{"objectId": obj, "functionDeclaration": publishMarkdownAPIFn, "arguments": []map[string]interface{}{{"value": text}}, "returnByValue": true})
			if !strings.Contains(string(v), "set") {
				why = "the markdown editor exposes no document API"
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
		got, _ := p.call(obj, readValueFn)
		if holds(got, text) {
			return nil
		}
		why = fmt.Sprintf("read back %d chars (%q)", len([]rune(got)), clipRunes(got, 24))
	}
	return fmt.Errorf("the markdown text could not be written back (%s)", why)
}

// pasteImagesMarkdown puts every picture file into the markdown editor, one
// at a time, and checks each has its own remote link and that no earlier
// one was lost on the way. Facts: pictures_wanted, pictures_kept, and on a
// loss regression=1 lost_item=N.
func (p *publishRun) pasteImagesMarkdown(obj string) (string, error) {
	if _, err := p.loadPicker(); err != nil {
		return "", err
	}
	files := p.markdownPicturePlanCount()
	p.rep.fact("pictures_wanted", float64(files))
	p.rep.fact("regression", 0)
	// The editor's own picture input inserts at the editor's caret, which
	// after a picture sits on that picture's link: CSDN (Nov 11 10:41, twice)
	// had picture 2 replace picture 1's link; Escape did not help, and
	// ctrl+End,Enter with a 1.5 s settle (the run's own recovery) did. With
	// no strategy of its own, every picture goes in on a new last line.
	if MarkdownPictureCaretDefault && len(p.spec.InsertPrepKeys) == 0 && files > 1 {
		p.spec.InsertPrepKeys = mdDefaultPrepKeys
		if p.spec.InsertSettle == 0 {
			p.spec.InsertSettle = mdDefaultSettle
		}
	}
	// A retry can reopen a draft that already holds some or all of the
	// article's picture links. Reuse those links as the head of the plan and
	// upload only the missing tail; never paste the whole plan into the draft
	// again. First collapse duplicate/extra references left by an earlier
	// interrupted attempt, otherwise readback would rightly reject n > want.
	text := p.mdText(obj)
	if len(p.mdCarryLinks) > 0 {
		// fillMarkdown necessarily rewrites the markdown source without
		// picture links. Restore the remote links the same draft already
		// owned (they append at the end in this pipeline), then only the
		// missing tail is uploaded.
		current := map[string]bool{}
		for _, u := range markdownImageURLs(text) {
			current[u] = true
		}
		var restore []string
		for _, u := range p.mdCarryLinks {
			if len(markdownImageURLs(text))+len(restore) >= files {
				break
			}
			if !current[u] {
				restore = append(restore, u)
			}
		}
		if len(restore) > 0 {
			// Without a document API the fallback is to upload the plan
			// again after the rewrite; that wastes uploads but never
			// duplicates a visible picture in the rewritten draft.
			if err := p.setMarkdownTextAPI(obj, markdownAppendLinks(text, restore)); err == nil {
				text = p.mdText(obj)
			}
		}
	}
	if markdownImageRefCount(text) > len(markdownImageURLs(text)) || len(markdownImageURLs(text)) > files {
		cleaned := markdownNormalizeImageLinks(text, files)
		if err := p.setMarkdownTextAPI(obj, cleaned); err != nil {
			return "", fmt.Errorf("the draft carries duplicate/extra picture links from an earlier attempt and they could not be reconciled (%v); nothing was submitted", err)
		}
		text = p.mdText(obj)
	}
	existing := markdownImageURLs(text)
	known := map[string]bool{}
	for _, u := range existing {
		known[u] = true
	}
	links, startAt, alreadyComplete := markdownReusePlan(existing, files)
	var notes []string
	kept := func() {
		text := p.mdText(obj)
		n := 0
		for _, u := range links {
			if strings.Contains(text, u) {
				n++
			}
		}
		p.rep.fact("pictures_kept", float64(n))
	}
	if alreadyComplete {
		p.mdLinks = links
		p.rep.fact("pictures_kept", float64(files))
		return fmt.Sprintf("the draft already holds all %d planned picture link(s); none were pasted again", files), nil
	}
	for k := startAt; k < files; k++ {
		p.settlePictures(8 * time.Second)
		// The text the editor holds before this picture goes in and the
		// moment its upload starts: both are what a link the editor
		// drops on the way is restored from.
		preText := p.mdText(obj)
		preAt := time.Now()
		u, err := p.pasteOneMarkdown(obj, k, known, links)
		var lost errPictureLost
		if err != nil && !errors.As(err, &lost) && !strings.Contains(err.Error(), "upload failed") {
			// One more try; a late link from the first paste counts too.
			// The same bytes again are hopeless when the file itself is why
			// the site never answers (bot_a6fdb830497769d3 2026-12-04: a
			// truncated PNG stalled CSDN's processing twice for the full
			// wait), so the retry goes in as a freshly encoded JPEG. A file
			// that does not even decode is corrupt — stop here and name it
			// instead of burning the second wait.
			if !p.spec.RemoteFiles && publishImageDecodableExt(p.spec.Files[k]) {
				if _, derr := decodePublishImage(p.spec.Files[k]); derr != nil {
					kept()
					return strings.Join(notes, "; "), fmt.Errorf("picture %d of %d was not stored by the site (%v), and its file %s does not decode (%v) — it is corrupt or incomplete; re-download or fix it and publish again; %d of %d picture(s) are in the editor; nothing was submitted", k+1, files, err, p.spec.Files[k], derr, len(links), files)
				}
			}
			// Remote files are bytes in the browser's own filesystem: this
			// process can neither decode nor re-encode them, so the retry
			// re-pastes the same path (the cleared input fires the change
			// event again, so the paste is real).
			re, rerr := "", error(nil)
			if !p.spec.RemoteFiles {
				re, rerr = reencodePublishJPEG(p.spec.Files[k])
			}
			if rerr == nil && re != "" {
				p.spec.Files[k] = re
				if _, lerr := p.loadPicker(); lerr == nil {
					notes = append(notes, fmt.Sprintf("picture %d retried as a freshly encoded jpeg (%v)", k+1, err))
				} else {
					notes = append(notes, fmt.Sprintf("picture %d retried (%v)", k+1, err))
				}
			} else {
				notes = append(notes, fmt.Sprintf("picture %d retried (%v)", k+1, err))
			}
			p.settlePictures(8 * time.Second)
			u, err = p.pasteOneMarkdown(obj, k, known, links)
		}
		if errors.As(err, &lost) {
			// The editor put this picture where the previous one was and
			// dropped that one's link (CSDN, 2026-12-05, bot_090ece09:
			// "inserting picture 2 removed picture 1's link from the
			// editor text although the site stored its upload"). The
			// bytes are on the site's CDN, so the link goes back into the
			// document and the publish continues: the editor's behaviour
			// is not a reason to fail the whole article.
			fresh := freshMarkdownLinks(p.mdText(obj), known)
			if len(fresh) == 0 && p.net != nil {
				// The editor took the picture in but wrote no link for
				// it: the URL the site answered the upload with is the
				// link.
				for _, u := range p.net.uploadImageURLsSince(preAt) {
					if !known[u] {
						fresh = append(fresh, u)
						known[u] = true
					}
				}
			}
			if len(fresh) == 0 {
				kept()
				p.rep.fact("regression", 1)
				p.rep.fact("lost_item", float64(lost.lost))
				return strings.Join(notes, "; "), err
			}
			want := append(append([]string(nil), links...), fresh...)
			if rerr := p.restoreDroppedMarkdownPicture(obj, preText, want, fresh); rerr != nil {
				kept()
				p.rep.fact("regression", 1)
				p.rep.fact("lost_item", float64(lost.lost))
				return strings.Join(notes, "; "), fmt.Errorf("%v; the dropped link could not be written back (%v)", err, rerr)
			}
			p.rep.fact("pictures_restored", p.rep.Facts["pictures_restored"]+1)
			notes = append(notes, fmt.Sprintf("picture %d replaced picture %d's link in the editor; the link was written back", k+1, lost.lost))
			u = fresh[0]
			err = nil
		}
		if err != nil {
			kept()
			return strings.Join(notes, "; "), fmt.Errorf("picture %d of %d was not stored by the site (%v); %d of %d picture(s) are in the editor; nothing was submitted", k+1, files, err, len(links), files)
		}
		links = append(links, u)
	}
	text = p.mdText(obj)
	if markdownImageRefCount(text) > files || len(markdownImageURLs(text)) > files {
		cleaned := markdownNormalizeImageLinks(text, files)
		if err := p.setMarkdownTextAPI(obj, cleaned); err != nil {
			return "", fmt.Errorf("the editor holds duplicate/extra picture links after upload and they could not be reconciled (%v); nothing was submitted", err)
		}
		text = p.mdText(obj)
	}
	have := 0
	for _, u := range links {
		if strings.Contains(text, u) {
			have++
		}
	}
	p.rep.fact("pictures_kept", float64(have))
	if have < files {
		p.rep.fact("regression", 1)
		return "", fmt.Errorf("after pasting, the editor keeps %d of the %d picture link(s); nothing was submitted", have, files)
	}
	p.mdLinks = links
	out := fmt.Sprintf("pasted %d new picture(s) one at a time; reused %d already in the draft; each has its own stored link (links %d->%d)", files-startAt, startAt, startAt, len(markdownImageURLs(text)))
	if p.mdViaInput > 0 {
		out += fmt.Sprintf("; %d through the editor's picture input", p.mdViaInput)
	}
	if len(p.spec.InsertPrepKeys) > 0 {
		out += "; before each picture pressed " + strings.Join(p.spec.InsertPrepKeys, ",")
	}
	if len(notes) > 0 {
		out += "; " + strings.Join(notes, "; ")
	}
	return out, nil
}

// checkMarkdownLinks: the pictures' links are all still in the text.
func (p *publishRun) checkMarkdownLinks(text string) error {
	for i, u := range p.mdLinks {
		if !strings.Contains(text, u) {
			return fmt.Errorf("picture %d's link is no longer in the body", i+1)
		}
	}
	return nil
}

// bodyComplete: the editor holds (nearly) the whole text, not just its
// start and end (a CSDN body once kept 23 characters).
func bodyComplete(got, want string) error {
	g, w := len([]rune(normText(got))), len([]rune(normText(want)))
	if w > 0 && g*10 < w*9 {
		return fmt.Errorf("the editor holds %d of the %d characters of the body", g, w)
	}
	return nil
}
