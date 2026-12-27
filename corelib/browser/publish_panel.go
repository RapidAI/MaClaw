package browser

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Publish settings panels. Many sites answer the first publish click with
// a dialog or drawer (发文设置, "Publish settings") that holds required
// fields (tags, a category) and a second publish button of its own; the
// post only goes out once that panel is complete and confirmed. The run
// handles every such panel the same way: find the layer that became
// visible after the click, list its required fields, fill them from the
// spec (Tags, Category) or the content, and press the panel's own publish
// button. Nothing here names a site.

// publishPanelMarkJS marks the layers visible before the click, so the
// panel that the click opened is the visible one without the mark.
const publishPanelCandidates = `'[role=dialog],[aria-modal=true],[class*=dialog i],[class*=modal i],[class*=drawer i],[class*=popup i],[class*=panel i],[class*=setting i],[class*=publish i]'`

const publishPanelMarkJS = `(() => {` + publishHelpersJS + `
  let n = 0;
  for (const e of __all(` + publishPanelCandidates + `)) { if (__vis(e)) { e.setAttribute('data-mc-pre', '1'); n++; } }
  return String(n);
})()`

// Shared DOM helpers for detecting tag picker popovers and committed tag chips
// inside a settings panel row. Keeping these in one place guarantees scanPanel,
// panelFieldHasChips, pickPresetTagInField, and dismissPanelPopovers stay in sync.
const (
	publishTagPopoverSel   = `[class*=popover i],[class*=dropdown i],[role=listbox],[role=menu]`
	publishPickerContainer = `[class*=popover i],[class*=dropdown i],[class*=tag-box i],[class*=mark_selection i],[role=listbox],[role=menu]`
	publishTagHintReJS     = `/请选择|暂无|至少|最多|请先|输入|回车|\b(?:select|enter|required|empty)\b|[0-9]+\/[0-9]+/i`
)

// publishPanelScanJS finds the newest visible panel that holds a publish
// verb button and is not the editor; it marks it data-mc-panel, its
// confirm button data-mc-confirm and its fields data-mc-field=<i>, and
// lists the fields with their label, kind (tags/category/other), whether
// they are required and still empty.
const publishPanelScanJS = `((verbs, not) => {` + publishHelpersJS + `
  const vre = new RegExp('^(' + verbs.map(v => v.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')).join('|') + ')', 'i');
  const nre = new RegExp(not, 'i');
  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
  // A settings label may carry the required marker: "*文章标签" is the row's
  // own label, not a tag that is already there. Left as it was, the label
  // counted as an existing chip, the row looked filled and the tag was
  // never added - the site then refused the publish (2026-12-06).
  const labelText = t => z(t).replace(/^[*＊•·]+/, '');
  const body = __body('', null);
  const ctlSel = 'input,textarea,select,button,[role=button],[contenteditable=true]';
  const settingLabel = t => /^(文章)?(标签|话题|关键词|摘要|简介|封面|分类专栏|分类|栏目|类型|可见范围)|^((article|post)\s*)?(tags?|topics?|keywords?|summary|description|cover|category|type|visibility)(\b|:)/i.test(t);
  const btnOf = p => { const bs = [...p.querySelectorAll('button,[role=button],a,input[type=submit],input[type=button]')].filter(b => __vis(b) && !b.disabled && b.getAttribute('aria-disabled') !== 'true'); const ok = bs.filter(b => { const t = z(b.innerText || b.value); return t && t.length <= 10 && vre.test(t) && !nre.test(t); }); return ok[ok.length - 1] || null; };
  // A panel that owns settings is one the scan can fill. A button bar is
  // not: Element Plus keeps the dialog's buttons in a separate footer, and
  // that footer holds the publish button but no fields at all.
  const ownsSettings = e => {
    if (e.querySelector('input:not([type=hidden]):not([type=file]),textarea,select,[contenteditable=true]')) return true;
    for (const lab of e.querySelectorAll('label,[class*=label i],[class*=title i],[class*=required i]')) {
      const t = labelText(lab.innerText);
      if (t && t.length <= 20 && settingLabel(t)) return true;
    }
    return false;
  };
  const cands = __all(` + publishPanelCandidates + `);
  let best = null, bestArea = 0;
  for (const e of cands) {
    if (e.getAttribute('data-mc-pre') || !__vis(e) || (body && (e.contains(body) || e === body))) continue;
    const a = __area(e); if (a < 20000) continue;
    const b = btnOf(e); if (!b) continue;
    if (!best || a < bestArea) { best = e; bestArea = a; }
  }
  document.querySelectorAll('[data-mc-panel],[data-mc-confirm],[data-mc-field]').forEach(e => { e.removeAttribute('data-mc-panel'); e.removeAttribute('data-mc-confirm'); e.removeAttribute('data-mc-field'); });
  if (!best) return JSON.stringify({panel: false});
  // The publish button often sits in a button bar inside the dialog. That
  // bar is smaller than the dialog and wins the smallest-area rule above,
  // but it holds no settings: the scan then finds no fields, fills nothing,
  // and the site refuses the write (CSDN, 2026-12-06: the click went out
  // and no publish write ever reached the site). Climb to the nearest
  // ancestor panel that owns the settings.
  if (!ownsSettings(best)) {
    for (let r = best.parentElement; r; r = r.parentElement) {
      if (r.getAttribute('data-mc-pre') || !__vis(r) || (body && (r.contains(body) || r === body))) continue;
      if (!cands.includes(r)) continue;
      if (!ownsSettings(r)) continue;
      best = r;
      break;
    }
  }
  best.setAttribute('data-mc-panel', '1');
  btnOf(best).setAttribute('data-mc-confirm', '1');
  const rows = [];
  const seen = new Set();
  // A settings label: a label element, or a plain text holder that does
  // not wrap one. A wrapper that holds the label is not a second label
  // (CSDN: the label sits in a custom-tooltip-wrap inside the form row).
  // Counting the wrapper made the row look like two labels, so rowOf
  // climbed past the real row and every field was reported twice: once
  // with its control and once as the bare label. The copy without the
  // control stayed empty after the fill, so the panel was never
  // confirmed and the site only saved a draft (2026-12-06).
  const labelCount = r => {
    const seen = new Set();
    let n = 0;
    for (const e of r.querySelectorAll('label,[class*=label i],[class*=title i],span,div')) {
      if (e.querySelector(ctlSel)) continue;
      const t = labelText(e.innerText);
      if (!t || t.length > 20 || !settingLabel(t)) continue;
      if (e.querySelector('label,[class*=label i],[class*=title i]')) continue;
      if (seen.has(t)) continue;
      seen.add(t);
      n++;
    }
    return n;
  };
  // Choose the smallest row that owns one labelled control. A modal body
  // wraps several rows on real sites; climbing only by text length can merge
  // tags, summary and type into one unserviceable mega-row.
  const rowOf = el => {
    let r = el;
    for (let i = 0; i < 6 && r && r !== best; i++) {
      const t = z(r.innerText);
      if (t.length > 2 && t.length < 240 && r.querySelector(ctlSel) && labelCount(r) <= 1) return r;
      if (!r.parentElement || r.parentElement === best) break;
      r = r.parentElement;
    }
    return el;
  };
  const labelOf = r => z(r.innerText).slice(0, 40);
  const fields = [...best.querySelectorAll('input:not([type=hidden]):not([type=file]),textarea,select,[contenteditable=true]')];
  // Rows marked required with a star whose input appears only after an
  // "add" button: list the button.
  for (const lab of best.querySelectorAll('label,[class*=label i],[class*=title i],[class*=required i],span,div')) {
    const t = z(lab.innerText);
    // Publishing panels often show semantic settings labels without any
    // DOM required marker. CSDN's tag row is only "文章标签 / 添加文章标签"
    // until the add control is pressed, so requiring a visible input or a
    // star makes the row invisible exactly when it must be filled.
    const semantic = settingLabel(labelText(t));
    const req = /[*＊]/.test(t + (getComputedStyle(lab, '::before').content || '') + (getComputedStyle(lab, '::after').content || '')) || /required/i.test(lab.className || '');
    if (!t || t.length > 20 || (!req && !semantic)) continue;
    const r = rowOf(lab);
    if (seen.has(r)) continue;
    seen.add(r);
    rows.push({row: r, required: req});
  }
  for (const f of fields) { if (!__vis(f)) continue; const r = rowOf(f); if (seen.has(r)) continue; seen.add(r); rows.push({row: r, required: !!(f.required || f.getAttribute('aria-required') === 'true' || /required/i.test(r.className || ''))}); }
  const out = [];
  rows.forEach((x, i) => {
    const r = x.row;
    const label = labelOf(r);
    const kind = /标签|话题|关键词|tag|topic|keyword/i.test(label) ? 'tags' : /摘要|简介|summary|description/i.test(label) ? 'summary' : /分类|栏目|类型|类别|category|column|type/i.test(label) ? 'category' : 'other';
    const input = [...r.querySelectorAll('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox]),textarea,[contenteditable=true]')].find(__vis);
    const radios = [...r.querySelectorAll('input[type=radio],[role=radio]')];
    const select = r.querySelector('select');
    const popSel = '` + publishTagPopoverSel + `';
    const hintRe = ` + publishTagHintReJS + `;
    let chips = [...r.querySelectorAll('[class*=tag i],[class*=chip i],[class*=selected i]')].filter(e => {
      if (!__vis(e) || e.closest(popSel)) return false;
      const t = labelText(e.innerText);
      return t && !/添加|add|\+/i.test(t) && !settingLabel(t) && !hintRe.test(t);
    }).length;
    if (kind === 'tags' && chips === 0) {
      // Sites rename their chip classes. In a tag row, a small visible leaf
      // that is neither the label nor the add control is an existing tag;
      // do not rely on class names when deciding whether to add duplicates.
      chips = [...r.querySelectorAll('span,div')].filter(e => {
        if (!__vis(e) || e.closest(popSel)) return false;
        const t = labelText(e.innerText);
        return t.length > 0 && t.length <= 24 && !e.querySelector(ctlSel) && !settingLabel(t) && !/^(\+|＋)?(添加|新增|add)/i.test(t) && !hintRe.test(t);
      }).length;
    }
    let empty = true;
    if (input && (input.value || (input.isContentEditable && z(input.innerText)))) empty = false;
    if (chips > 0) empty = false;
    if (radios.length && radios.some(o => o.checked || o.getAttribute('aria-checked') === 'true')) empty = false;
    if (select && select.value) empty = false;
    const add = [...r.querySelectorAll('button,[role=button],span,a,div')].filter(e => __vis(e) && e.children.length <= 2 && /^(\+|＋)?(添加|新增|add)/i.test(z(e.innerText)) && z(e.innerText).length <= 12).pop();
    r.setAttribute('data-mc-field', String(i));
    if (input) input.setAttribute('data-mc-input', String(i));
    if (add) add.setAttribute('data-mc-add', String(i));
    out.push({i, label, kind, required: x.required, empty, input: !!input, add: !!add, radios: radios.length, select: !!select, options: select ? [...select.options].map(o => o.text).slice(0, 20) : radios.map(o => z((o.closest('label') || o.parentElement || o).innerText)).slice(0, 20)});
  });
  return JSON.stringify({panel: true, text: z(best.innerText).slice(0, 160), confirm: z(btnOf(best).innerText || btnOf(best).value), fields: out});
})`

type panelField struct {
	I        int      `json:"i"`
	Label    string   `json:"label"`
	Kind     string   `json:"kind"`
	Required bool     `json:"required"`
	Empty    bool     `json:"empty"`
	Input    bool     `json:"input"`
	Add      bool     `json:"add"`
	Radios   int      `json:"radios"`
	Select   bool     `json:"select"`
	Options  []string `json:"options"`
}

type panelScan struct {
	Panel   bool         `json:"panel"`
	Text    string       `json:"text"`
	Confirm string       `json:"confirm"`
	Fields  []panelField `json:"fields"`
}

func (p *publishRun) scanPanel() (panelScan, error) {
	verbs, _ := json.Marshal(append(append([]string(nil), p.spec.SubmitTexts...), submitVerbs...))
	out, err := p.evalWithin(publishPanelScanJS+"("+string(verbs)+", "+jsq(strings.TrimPrefix(submitNot.String(), "(?i)"))+")", 5*time.Second)
	var sc panelScan
	if err != nil {
		return sc, err
	}
	err = json.Unmarshal([]byte(out), &sc)
	for i := range sc.Fields {
		if panelFieldRequired(p.spec.PanelRequired, sc.Fields[i]) {
			sc.Fields[i].Required = true
		}
	}
	return sc, err
}

// panelFieldRequired applies the site's declared semantic requirements.
// The panel itself often does not mark those fields required even though
// its front-end validation refuses to send the publish write while they
// are empty.
func panelFieldRequired(reqs []string, f panelField) bool {
	if len(reqs) == 0 {
		return false
	}
	label := strings.ToLower(normText(f.Label))
	for _, req := range reqs {
		switch strings.ToLower(normText(req)) {
		case "tag", "tags", "topic", "topics", "标签", "文章标签", "话题", "关键词":
			if f.Kind == "tags" || strings.Contains(label, "标签") || strings.Contains(label, "tag") || strings.Contains(label, "话题") {
				return true
			}
		case "summary", "description", "abstract", "摘要", "文章摘要", "简介":
			if f.Kind == "summary" || strings.Contains(label, "摘要") || strings.Contains(label, "summary") || strings.Contains(label, "description") {
				return true
			}
		case "category", "column", "分类", "分类专栏", "栏目", "类别":
			if f.Kind == "category" || strings.Contains(label, "分类") || strings.Contains(label, "栏目") || strings.Contains(label, "category") {
				return true
			}
		case "cover", "封面":
			if strings.Contains(label, "封面") || strings.Contains(label, "cover") {
				return true
			}
		default:
			if strings.Contains(label, strings.ToLower(normText(req))) {
				return true
			}
		}
	}
	return false
}

// hashtagRe: #tags written in the body ("#AI #论文").
var hashtagRe = regexp.MustCompile(`(?:^|\s)#([\p{L}\p{N}_+.-]{1,20})`)

// panelTags is what goes into a tag field: the spec's tags, else the body's
// #hashtags, else up to two short pieces of the title.
func (p *publishRun) panelTags() []string {
	if len(p.spec.Tags) > 0 {
		return p.spec.Tags
	}
	return contentTags(p.spec.Title, p.spec.Body)
}

var (
	panelImageAnchorRe  = regexp.MustCompile(`\[\[img:[^\]]+\]\]`)
	panelMarkdownImgRe  = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	panelMarkdownLinkRe = regexp.MustCompile(`\[([^\]]+)\]\([^)]*\)`)
	panelHTMLTagRe      = regexp.MustCompile(`<[^>]+>`)
	panelListMarkerRe   = regexp.MustCompile(`^[-*+]\s+`)
	panelURLRe          = regexp.MustCompile(`^https?://\S+$`)
)

// contentSummary is the short article summary a publish panel can accept:
// the first meaningful prose lines, without image anchors or markdown
// punctuation. It is derived from the post, not invented outside it.
func contentSummary(title, body string) string {
	body = panelImageAnchorRe.ReplaceAllString(body, " ")
	body = panelMarkdownImgRe.ReplaceAllString(body, " ")
	body = panelMarkdownLinkRe.ReplaceAllString(body, "$1")
	body = panelHTMLTagRe.ReplaceAllString(body, " ")
	var parts []string
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#> ")
		line = panelListMarkerRe.ReplaceAllString(line, "")
		line = strings.NewReplacer("**", "", "__", "", "`", "").Replace(line)
		line = strings.Join(strings.Fields(line), " ")
		if len([]rune(line)) < 8 || panelURLRe.MatchString(line) {
			continue
		}
		parts = append(parts, line)
		if len(parts) == 2 {
			break
		}
	}
	out := strings.Join(parts, "；")
	if out == "" {
		out = strings.TrimSpace(title)
	}
	return clipRunes(out, 120)
}

func (p *publishRun) panelSummary() string {
	if strings.TrimSpace(p.spec.Summary) != "" {
		return clipRunes(strings.TrimSpace(p.spec.Summary), 120)
	}
	return contentSummary(p.spec.Title, p.spec.Body)
}

func contentTags(title, body string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t != "" && !seen[strings.ToLower(t)] && len(out) < 3 {
			seen[strings.ToLower(t)] = true
			out = append(out, t)
		}
	}
	for _, m := range hashtagRe.FindAllStringSubmatch(body, -1) {
		add(m[1])
	}
	if len(out) > 0 {
		return out
	}
	for _, part := range regexp.MustCompile(`[\s:：|｜,，。、;；!！?？'"“”‘’()（）《》\[\]【】—-]+`).Split(title, -1) {
		if r := []rune(part); len(r) >= 2 && len(r) <= 10 {
			add(part)
		}
		if len(out) >= 2 {
			break
		}
	}
	return out
}

var placeholderOptionRE = regexp.MustCompile(`请选择|select|choose|--`)

// pickOption: the option naming want, else the first non-placeholder one.
func pickOption(options []string, want string) int {
	if want != "" {
		wantNorm := normText(want)
		for i, o := range options {
			if strings.Contains(normText(o), wantNorm) {
				return i
			}
		}
	}
	for i, o := range options {
		if t := normText(o); t != "" && !placeholderOptionRE.MatchString(strings.ToLower(t)) {
			return i
		}
	}
	return -1
}

// typeInto focuses an element (real click, else focus()) and types text.
// The click can land on the wrong place - the element sits outside the
// panel's visible area (CSDN: the tag picker pushes the summary row down
// when it opens) - and the text then goes to whatever had the focus. The
// value is read back and the text is typed into the element itself when
// it did not land.
func (p *publishRun) typeInto(obj, text string, enter bool) error {
	if err := p.clickObject(obj); err != nil {
		_, _ = p.call(obj, `function(){ this.scrollIntoView({block:'center'}); this.focus(); }`)
	}
	if _, err := p.send("Input.insertText", map[string]interface{}{"text": text}); err != nil {
		return err
	}
	if !p.valueHolds(obj, text) {
		_, _ = p.call(obj, `function(){ this.scrollIntoView({block:'center'}); this.focus(); }`)
		if _, err := p.send("Input.insertText", map[string]interface{}{"text": text}); err != nil {
			return err
		}
	}
	if enter {
		time.Sleep(400 * time.Millisecond)
		return p.key("Enter", "Enter", 13, 0, nil)
	}
	return nil
}

// valueHolds reports that the element holds the text that was typed.
func (p *publishRun) valueHolds(obj, text string) bool {
	got, err := p.call(obj, readValueFn)
	if err != nil {
		return false
	}
	return strings.Contains(got, text)
}

// panelFieldControlJS finds the control of a panel field inside that
// field's own row. The scan marks one control per row, but two rows can
// hold the same control: CSDN's summary row and the inner div that
// carries the textarea and its counter both hold the one textarea, and
// the later row's marker overwrote the earlier one's. The fill then
// looked for a marker that no longer existed, called the field "no
// input appeared", left the summary empty and never confirmed the
// panel - the site kept a draft (2026-12-06). Looking the control up
// inside the row cannot be taken away by another row.
func panelFieldControlJS(i int) string {
	return `(() => {` + publishHelpersJS + `
  const r = document.querySelector('[data-mc-field="` + fmt.Sprint(i) + `"]');
  if (!r) return null;
  return [...r.querySelectorAll('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox]),textarea,[contenteditable=true]')].find(__vis) || null;
})()`
}

// panelFieldAddJS finds a row's "add" control the way the scan does,
// inside the row itself: a second row can hold the same add button (the
// panel body holds every row), and the later row's marker overwrote the
// earlier one's exactly like the control marker did.
func panelFieldAddJS(i int) string {
	return `(() => {` + publishHelpersJS + `
  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
  const r = document.querySelector('[data-mc-field="` + fmt.Sprint(i) + `"]');
  if (!r) return null;
  return [...r.querySelectorAll('button,[role=button],span,a,div')].filter(e => __vis(e) && e.children.length <= 2 && /^(\+|＋)?(添加|新增|add)/i.test(z(e.innerText)) && z(e.innerText).length <= 12).pop() || null;
})()`
}

// fillPanel fills the panel's required empty fields; it returns what it did.
func (p *publishRun) fillPanel(sc panelScan) ([]string, []string) {
	var did, left []string
	for _, f := range sc.Fields {
		if !f.Required || !f.Empty {
			continue
		}
		sel := fmt.Sprintf(`[data-mc-field="%d"]`, f.I)
		switch {
		case f.Kind == "tags" || (f.Input && f.Kind == "other" && f.Radios == 0 && !f.Select):
			vals := p.panelTags()
			if f.Kind == "other" {
				left = append(left, f.Label)
				continue
			}
			if len(vals) == 0 {
				left = append(left, f.Label+" (no tags in the spec or content)")
				continue
			}
			hasChip := false
			for _, tag := range vals {
				obj, _ := p.element(panelFieldControlJS(f.I))
				if obj == "" || !f.Input {
					// The input shows after the row's add button.
					if add, _ := p.element(panelFieldAddJS(f.I)); add != "" {
						if err := p.clickObject(add); err != nil {
							_, _ = p.call(add, `function(){ this.click(); }`)
						}
						time.Sleep(600 * time.Millisecond)
					}
					obj, _ = p.element(`(() => { const a = document.activeElement; if (a && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA' || a.isContentEditable)) return a; ` + publishHelpersJS + ` const r = document.querySelector('` + sel + `'); const c = __all('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox])').filter(e => __vis(e) && !e.value && (!r || r.contains(e) || /标签|tag|话题|回车|enter|搜索/i.test((e.placeholder || '')))); return c[c.length - 1] || null; })()`)
				}
				if obj == "" {
					left = append(left, f.Label+" (no input appeared)")
					break
				}
				// Clear any leftover uncommitted search text from a previous
				// tag attempt before typing the next tag.
				p.clearInput(obj)
				if err := p.typeInto(obj, tag, false); err == nil {
					// Give async suggestion dropdowns a brief window to render
					// before falling back to Enter.
					clicked := false
					for attempt := 0; attempt < 4; attempt++ {
						time.Sleep(150 * time.Millisecond)
						if p.clickInlineSuggestion(tag) {
							clicked = true
							break
						}
					}
					committed := clicked
					if !clicked {
						_ = p.key("Enter", "Enter", 13, 0, nil)
						committed = p.waitTagCommittedInField(f.I, 600*time.Millisecond)
					}
					if committed {
						hasChip = true
						did = append(did, f.Label+"="+tag)
					}
				}
			}
			// Fallback for sites whose tag picker only accepts preset/recommended
			// tags from its own taxonomy (rejecting arbitrary typed words): clear
			// any leftover search text so the default preset list reappears, ensure
			// the picker is open, and click a visible selectable tag option until
			// the tag row actually holds a committed chip.
			if !hasChip || !p.panelFieldHasChips(f.I) {
				if picked := p.pickPresetTagInField(f.I); picked != "" {
					did = append(did, f.Label+"="+picked)
				}
			}
		case f.Kind == "summary":
			val := p.panelSummary()
			if val == "" {
				left = append(left, f.Label+" (no summary could be derived)")
				continue
			}
			obj, _ := p.element(panelFieldControlJS(f.I))
			if obj == "" {
				left = append(left, f.Label+" (no input appeared)")
				continue
			}
			if err := p.typeInto(obj, val, false); err == nil {
				did = append(did, f.Label+"="+clipRunes(val, 20))
			}
		case f.Radios > 0 || f.Select:
			i := pickOption(f.Options, p.spec.Category)
			if i < 0 {
				left = append(left, f.Label)
				continue
			}
			v, err := p.evalWithin(`(() => { const r = document.querySelector('`+sel+`'); if (!r) return 'gone'; const s = r.querySelector('select'); if (s) { s.selectedIndex = `+fmt.Sprint(i)+`; s.dispatchEvent(new Event('input', {bubbles: true})); s.dispatchEvent(new Event('change', {bubbles: true})); return s.options[s.selectedIndex]?.text || ''; } const o = [...r.querySelectorAll('input[type=radio],[role=radio]')][`+fmt.Sprint(i)+`]; if (!o) return 'gone'; (o.closest('label') || o).click(); return (o.closest('label') || o.parentElement || o).innerText; })()`, 3*time.Second)
			if err != nil || v == "gone" {
				left = append(left, f.Label+" (option disappeared)")
				continue
			}
			did = append(did, f.Label+"="+clipRunes(v, 20))
		default:
			left = append(left, f.Label)
		}
	}
	return did, left
}

// Inline publish settings. Zhihu's 发布设置 is not a dialog that appears
// after the click: the topic row is already in the page below the editor.
// publishPanelScanJS deliberately ignores pre-existing layers, so the first
// click only validated the empty topic and the run stayed in the editor.
// These rows are small, labelled controls outside the body editor; fill an
// empty topic/tag row before the submit click. Nothing here names a site.
const publishInlineRowsJS = `(() => {` + publishHelpersJS + `
  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
  const body = __body('', null);
  const addOf = row => [...row.querySelectorAll('button,[role=button],a,span,div')].filter(e => __vis(e) && e.children.length <= 2 && /^(\+|＋)?(添加|新增|add)/i.test(z(e.innerText)) && z(e.innerText).length <= 16).pop();
  const rows = [];
  const seen = new Set();
  document.querySelectorAll('[data-mc-inline-row],[data-mc-inline-add]').forEach(e => { e.removeAttribute('data-mc-inline-row'); e.removeAttribute('data-mc-inline-add'); });
  for (const lab of __all('label,span,div')) {
    const lt = z(lab.innerText);
    if (!/^(文章)?(话题|标签)$|^(topics?|tags?)$/i.test(lt)) continue;
    let row = lab, add = null;
    for (let k = 0; row && k < 5; k++, row = row.parentElement) {
      if (!row || (body && (row === body || row.contains(body)))) break;
      const rt = z(row.innerText);
      if (rt.length > 180) break;
      add = addOf(row);
      if (add) break;
    }
    if (!row || !add || seen.has(row) || (body && (row === body || row.contains(body)))) continue;
    const rt = z(row.innerText);
    if (!rt || rt.length > 180) continue;
    seen.add(row);
    const i = rows.length;
    row.setAttribute('data-mc-inline-row', String(i));
    add.setAttribute('data-mc-inline-add', String(i));
    rows.push({i, label: lt.slice(0, 30), text: rt.slice(0, 160)});
  }
  return JSON.stringify({rows});
})()`

type inlineSettingRow struct {
	I     int    `json:"i"`
	Label string `json:"label"`
	Text  string `json:"text"`
}

func (p *publishRun) inlineSettingRows() ([]inlineSettingRow, error) {
	out, err := p.evalWithin(publishInlineRowsJS, 4*time.Second)
	if err != nil {
		return nil, err
	}
	var sc struct {
		Rows []inlineSettingRow `json:"rows"`
	}
	if json.Unmarshal([]byte(out), &sc) != nil {
		return nil, fmt.Errorf("inline settings scan was not understood")
	}
	return sc.Rows, nil
}

// clickInlineSuggestion chooses the autocomplete suggestion for a typed
// tag. Some editors (Zhihu's topic search) do not accept Enter as a choice:
// Enter leaves the text in the search box and the publish click is then
// rejected for a missing topic. The visible choice is a small button/option
// near the input, usually inside a popover; click the exact text first.
func (p *publishRun) clickInlineSuggestion(tag string) bool {
	want, _ := json.Marshal(normText(tag))
	expr := `(() => {` + publishHelpersJS + `
	  const want = ` + string(want) + `;
	  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
	  const body = __body('', null);
	  const a = document.activeElement;
	  const ar = a && a.getBoundingClientRect ? a.getBoundingClientRect() : null;
	  let best = null, bestScore = 1e9, ctl = null, ctlScore = 1e9;
	  for (const e of __all('button,[role=option],[role=menuitem],li,a,span,div')) {
	    if (!__vis(e) || (body && (e === body || body.contains(e)))) continue;
	    const t = z(e.innerText);
	    if (!t || t.length > Math.max(30, want.length + 8)) continue;
	    // A prefix match is a choice only when the element belongs to a
	    // list of choices. A plain button whose text merely starts with
	    // the tag is not one: "AI提取摘要" is the summary button, and
	    // clicking it instead of the tag left the tag uncommitted, the
	    // site's own validation refused the publish and the post stayed
	    // a draft (2026-12-06).
	    const isChoice = e => e.matches('li,[role=option],[role=menuitem]') || !!e.closest('[class*=popover i],[class*=popper i],[class*=suggest i],[class*=autocomplete i],[class*=dropdown i],[class*=select-dropdown i],[role=listbox],[role=menu],ul,ol');
	    let score = -1;
	    if (t === want) score = 0;
	    else if (t.indexOf(want) === 0 && isChoice(e)) score = 20;
	    else continue;
	    const r = e.getBoundingClientRect();
	    if (ar) {
	      const dy = r.top - ar.bottom;
	      if (dy < -20 || dy > 320) score += 100;
	      else score += Math.max(0, dy) / 20;
	      score += Math.abs(r.left - ar.left) / 100;
	    }
	    if (e.closest('[class*=popover i],[class*=suggest i],[class*=dropdown i],[role=listbox],[role=menu]')) score -= 5;
	    if (score < bestScore) { bestScore = score; best = e; }
	    // The choice is the control, not the box around it: the popover
	    // and the button in it carry the same text, and clicking the box
	    // does nothing. Zhihu's topic search was clicked on the box, the
	    // topic was never committed, and the site refused the post
	    // ("请至少添加一个话题", 2026-12-06).
	    if (e.matches('button,[role=option],[role=menuitem],li') && score < ctlScore) { ctlScore = score; ctl = e; }
	  }
	  // The control only wins when it sits where the choice is (the popover
	  // bonus is 5 points): a same-named button somewhere else on the page
	  // must not take the click.
	  return (ctl && ctlScore <= bestScore + 10) ? ctl : best;
	})()`
	obj, _ := p.element(expr)
	if obj == "" {
		return false
	}
	if err := p.clickObject(obj); err != nil {
		_, _ = p.call(obj, `function(){ this.click(); }`)
	}
	// The site's picker commits the choice in its own time: wait for the
	// chip to show up instead of sleeping a fixed 700 ms. On CSDN the
	// chip is there in a few dozen milliseconds, and the fixed sleep
	// added a second to every publish of an article with two tags
	// (2026-12-06).
	p.waitTagCommitted(tag, 1500*time.Millisecond)
	return true
}

// clearInput empties a text input/textarea and fires input/change events so
// React/Vue search pickers reset their filter before the next query or preset
// fallback.
func (p *publishRun) clearInput(obj string) {
	if obj == "" {
		return
	}
	_, _ = p.call(obj, `function(){
  if (this.tagName === 'INPUT' || this.tagName === 'TEXTAREA') {
    if (!this.value) return '';
    const proto = this.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
    if (setter) setter.call(this, ''); else this.value = '';
    this.dispatchEvent(new Event('input', {bubbles: true}));
    this.dispatchEvent(new Event('change', {bubbles: true}));
  } else if (this.isContentEditable) {
    if (!this.innerText) return '';
    this.innerText = '';
    this.dispatchEvent(new Event('input', {bubbles: true}));
  }
  return '1';
}`)
}

// panelFieldHasChips reports whether the panel's tag row [data-mc-field=i]
// currently holds at least one committed tag chip. Scoped to the row itself so
// matching words in the article preview behind the modal never count as tags.
func (p *publishRun) panelFieldHasChips(fieldIdx int) bool {
	expr := `(() => {` + publishHelpersJS + `
  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
  const labelText = t => z(t).replace(/^[*＊•·]+/, '');
  const ctlSel = 'input,textarea,select,button,[role=button],[contenteditable=true]';
  const popSel = '` + publishTagPopoverSel + `';
  const hintRe = ` + publishTagHintReJS + `;
  const settingLabel = t => /^(文章)?(标签|话题|关键词|摘要|简介|封面|分类专栏|分类|栏目|类型|可见范围)|^((article|post)\s*)?(tags?|topics?|keywords?|summary|description|cover|category|type|visibility)(\b|:)/i.test(t);
  const r = document.querySelector('[data-mc-field="` + fmt.Sprint(fieldIdx) + `"]');
  if (!r) return '';
  let chips = [...r.querySelectorAll('[class*=tag i],[class*=chip i],[class*=selected i]')].filter(e => {
    if (!__vis(e) || e.closest(popSel)) return false;
    const t = labelText(e.innerText);
    return t && !/添加|add|\+/i.test(t) && !settingLabel(t) && !hintRe.test(t);
  }).length;
  if (chips === 0) {
    chips = [...r.querySelectorAll('span,div')].filter(e => {
      if (!__vis(e) || e.closest(popSel)) return false;
      const t = labelText(e.innerText);
      return t.length > 0 && t.length <= 24 && !e.querySelector(ctlSel) && !settingLabel(t) && !/^(\+|＋)?(添加|新增|add)/i.test(t) && !hintRe.test(t);
    }).length;
  }
  return chips > 0 ? '1' : '';
})()`
	v, _ := p.evalWithin(expr, 2*time.Second)
	return v == "1"
}

// waitTagCommittedInField waits until the tag row holds a chip, or the budget
// is spent. It returns whether a chip was observed.
func (p *publishRun) waitTagCommittedInField(fieldIdx int, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for {
		if p.panelFieldHasChips(fieldIdx) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// pickPresetTagInField selects a visible preset/recommended tag option inside
// an open tag-picker popover when typed tags were not accepted by a
// taxonomy-constrained picker. It ensures the picker is open, clears any
// leftover search filter so default recommendations reappear, and tries up to
// 4 distinct visible options (preferring non-tab/non-category items first)
// until the tag row holds a committed chip.
func (p *publishRun) pickPresetTagInField(fieldIdx int) string {
	// Ensure a nested tag picker popover is open (never count the panel itself
	// or an outer wrapper that happens to share a popover/dropdown class).
	hasOpenPicker, _ := p.evalWithin(`(() => {`+publishHelpersJS+`
  const panel = document.querySelector('[data-mc-panel]');
  for (const pop of __all('`+publishPickerContainer+`')) {
    if (!__vis(pop) || (panel && (pop === panel || pop.contains(panel)))) continue;
    return '1';
  }
  return '';
})()`, 2*time.Second)
	if hasOpenPicker != "1" {
		if add, _ := p.element(panelFieldAddJS(fieldIdx)); add != "" {
			if err := p.clickObject(add); err != nil {
				_, _ = p.call(add, `function(){ this.click(); }`)
			}
			time.Sleep(500 * time.Millisecond)
		}
	}
	// Clear any search input inside open popovers or the tag row so default
	// preset/recommended tags reappear instead of an empty search result.
	defer func() {
		_, _ = p.evalWithin(`document.querySelectorAll('[data-mc-tag-tried]').forEach(e => e.removeAttribute('data-mc-tag-tried'))`, 2*time.Second)
	}()
	cleared, _ := p.evalWithin(`(() => {`+publishHelpersJS+`
  const panel = document.querySelector('[data-mc-panel]');
  const roots = [...__all('`+publishPickerContainer+`')].filter(pop => __vis(pop) && !(panel && (pop === panel || pop.contains(panel))));
  const row = document.querySelector('[data-mc-field="`+fmt.Sprint(fieldIdx)+`"]');
  if (row) roots.push(row);
  let cleared = 0;
  for (const root of roots) {
    for (const inp of root.querySelectorAll('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox]),textarea')) {
      if (!__vis(inp) || !inp.value) continue;
      const proto = inp.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
      if (setter) setter.call(inp, ''); else inp.value = '';
      inp.dispatchEvent(new Event('input', {bubbles: true}));
      inp.dispatchEvent(new Event('change', {bubbles: true}));
      cleared++;
    }
  }
  document.querySelectorAll('[data-mc-tag-tried]').forEach(e => e.removeAttribute('data-mc-tag-tried'));
  return String(cleared);
})()`, 2*time.Second)
	if cleared != "" && cleared != "0" {
		time.Sleep(350 * time.Millisecond)
	}

	for attempt := 0; attempt < 4; attempt++ {
		obj, err := p.element(`(() => {
` + publishHelpersJS + `
  const z = s => String(s || '').replace(/\s+/g, ' ').trim();
  const skip = /^(推荐|标签|热门|全部|添加|新建|取消|确定|关闭|搜索|返回|更多|展开|收起|暂无|没有|recommend|tags?|all|add|cancel|close|search|none|empty)$/i;
  const panel = document.querySelector('[data-mc-panel]');
  const isNav = el => !!el.closest('[role=tablist],[role=tab],[class*=tab i],[class*=nav i],[class*=header i],[class*=left i],[class*=aside i],[class*=category i],[class*=cate i],[class*=sidebar i]');
  const pickFrom = (allowNav) => {
    for (const pop of __all('`+publishPickerContainer+`')) {
      if (!__vis(pop) || (panel && (pop === panel || pop.contains(panel)))) continue;
      for (const el of pop.querySelectorAll('[role=option], li, span, a, button')) {
        if (!__vis(el) || el.disabled || el.children.length > 1 || el.hasAttribute('data-mc-tag-tried') || el.hasAttribute('data-mc-confirm')) continue;
        if (!allowNav && isNav(el)) continue;
        const t = z(el.innerText);
        if (!t || t.length < 2 || t.length > 18 || skip.test(t) || /[0-9]+\/[0-9]+/.test(t) || /请|输入|回车|搜索|\benter\b/i.test(t)) continue;
        return el;
      }
    }
    return null;
  };
  const chosen = pickFrom(false) || pickFrom(true);
  if (chosen) chosen.setAttribute('data-mc-tag-tried', '1');
  return chosen;
})()`)
		if err != nil || obj == "" {
			break
		}
		label, _ := p.call(obj, `function(){ return String(this.innerText || '').trim(); }`)
		if err := p.clickObject(obj); err != nil {
			_, _ = p.call(obj, `function(){ this.click(); }`)
		}
		time.Sleep(350 * time.Millisecond)
		if p.panelFieldHasChips(fieldIdx) {
			return strings.TrimSpace(label)
		}
	}
	return ""
}

// tagCommitted: the tag is now a chip on the page (the site's own picker
// took it). The suggestion that was clicked is not a chip: it lives in a
// popover and disappears with the choice.
func (p *publishRun) tagCommitted(tag string) bool {
	want, _ := json.Marshal(normText(tag))
	expr := `(() => { const want = ` + string(want) + `;
	  const z = s => String(s || '').replace(/[\s\u200b\u200c\u200d\ufeff]+/g, '');
	  for (const e of document.querySelectorAll('span,div,a,li,button,label')) {
	    if (z(e.innerText) !== want) continue;
	    if (e.closest('[class*=popover i],[class*=suggest i],[class*=autocomplete i],[class*=dropdown i],[role=listbox],[role=menu]')) continue;
	    const r = e.getBoundingClientRect();
	    if (r.width > 0 && r.height > 0) return '1';
	  }
	  return ''; })()`
	v, _ := p.evalWithin(expr, 2*time.Second)
	return v == "1"
}

// waitTagCommitted waits until the tag is a chip on the page, or the budget
// is spent.
func (p *publishRun) waitTagCommitted(tag string, budget time.Duration) {
	deadline := time.Now().Add(budget)
	for {
		if p.tagCommitted(tag) {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// fillInlineSettings adds missing content tags to visible topic/tag rows
// before the first publish click. It never invents required non-tag values;
// those still belong to the post-click panel flow.
func (p *publishRun) fillInlineSettings() string {
	tags := p.panelTags()
	if len(tags) == 0 {
		return ""
	}
	if len(tags) > 2 {
		tags = tags[:2]
	}
	var did []string
	for _, tag := range tags {
		if tag = strings.TrimSpace(tag); tag == "" {
			continue
		}
		rows, err := p.inlineSettingRows()
		if err != nil || len(rows) == 0 {
			break
		}
		already := false
		rowI := -1
		for _, r := range rows {
			if strings.Contains(normText(r.Text), normText(tag)) {
				already = true
				break
			}
			if rowI < 0 {
				rowI = r.I
			}
		}
		if already || rowI < 0 {
			continue
		}
		add, _ := p.element(`document.querySelector('[data-mc-inline-add="` + fmt.Sprint(rowI) + `"]')`)
		if add == "" {
			continue
		}
		if err := p.clickObject(add); err != nil {
			_, _ = p.call(add, `function(){ this.click(); }`)
		}
		time.Sleep(500 * time.Millisecond)
		obj, _ := p.element(`(() => { const a = document.activeElement; if (a && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA' || a.isContentEditable)) return a; ` + publishHelpersJS + ` const row = document.querySelector('[data-mc-inline-row="` + fmt.Sprint(rowI) + `"]'); let c = row ? [...row.querySelectorAll('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox]),textarea,[contenteditable=true]')].filter(__vis) : []; if (!c.length) c = __all('input:not([type=hidden]):not([type=file]):not([type=radio]):not([type=checkbox])').filter(e => __vis(e) && /话题|标签|tag|topic|搜索|search/i.test((e.placeholder || '') + ' ' + (e.getAttribute('aria-label') || ''))); return c[c.length - 1] || null; })()`)
		if obj == "" {
			continue
		}
		if err := p.typeInto(obj, tag, false); err != nil {
			continue
		}
		time.Sleep(800 * time.Millisecond)
		if !p.clickInlineSuggestion(tag) {
			// Simpler editors accept Enter directly; keep that as the fallback.
			_ = p.key("Enter", "Enter", 13, 0, nil)
			time.Sleep(700 * time.Millisecond)
		}
		if rows, err := p.inlineSettingRows(); err == nil {
			for _, r := range rows {
				if strings.Contains(normText(r.Text), normText(tag)) {
					did = append(did, r.Label+"="+tag)
					break
				}
			}
		}
	}
	return strings.Join(did, ", ")
}

// hasOpenPanel reports whether a publish settings panel is currently open.
func (p *publishRun) hasOpenPanel() bool {
	sc, err := p.scanPanel()
	return err == nil && sc.Panel
}

// dismissPanelPopovers closes floating sub-popovers opened while filling
// fields inside a settings panel (e.g. a tag picker dropdown that overlaps
// the panel's bottom confirm button) without closing the panel itself.
func (p *publishRun) dismissPanelPopovers() {
	_, _ = p.evalWithin(`(() => {`+publishHelpersJS+`
  const a = document.activeElement;
  if (a && typeof a.blur === 'function' && (a.tagName === 'INPUT' || a.tagName === 'TEXTAREA')) a.blur();
  const panel = document.querySelector('[data-mc-panel]');
  if (!panel) return '';
  // Click any explicit close control inside a nested visible popover/dropdown
  // (never the modal's own header close, and never a chip/tag remove icon).
  for (const pop of __all('`+publishPickerContainer+`')) {
    if (pop === panel || pop.contains(panel) || !__vis(pop)) continue;
    for (const closeBtn of pop.querySelectorAll('[class*=close i], button[aria-label*=close i], button[aria-label*=关闭]')) {
      if (!__vis(closeBtn) || closeBtn.closest('[class*=tag i],[class*=chip i],[class*=selected i]')) continue;
      if (typeof closeBtn.click === 'function') { closeBtn.click(); return 'popover_close'; }
    }
  }
  // Clicking the panel's own title/header (never a button/input/close icon) dismisses click-outside popovers.
  const hdr = panel.querySelector('h1,h2,h3,h4,[class*=title i],[class*=header i]');
  if (hdr && __vis(hdr) && !hdr.closest('button,a,input,[class*=close i]')) {
    const r = hdr.getBoundingClientRect();
    if (r.width > 20 && r.height > 8) {
      hdr.dispatchEvent(new MouseEvent('mousedown', {bubbles: true, clientX: r.left + 12, clientY: r.top + r.height / 2}));
      hdr.dispatchEvent(new MouseEvent('mouseup', {bubbles: true, clientX: r.left + 12, clientY: r.top + r.height / 2}));
      hdr.click();
      return 'panel_header';
    }
  }
  return '';
})()`, 2*time.Second)
	time.Sleep(250 * time.Millisecond)
}

// handlePanel fills and confirms a settings panel the click opened. ok is
// true when the panel's own publish button was pressed.
func (p *publishRun) handlePanel() (string, bool) {
	sc, err := p.scanPanel()
	if err != nil || !sc.Panel {
		return "", false
	}
	did, left := p.fillPanel(sc)
	if c := p.panelCover(); c != "" {
		did = append(did, c)
	}
	if len(did) > 0 {
		p.dismissPanelPopovers()
		time.Sleep(300 * time.Millisecond)
		if again, err := p.scanPanel(); err == nil && again.Panel {
			sc = again
		}
	}
	var still []string
	for _, f := range sc.Fields {
		if !f.Required || !f.Empty {
			continue
		}
		if f.Input || f.Add || f.Radios > 0 || f.Select {
			still = append(still, f.Label)
			continue
		}
		// A row without any control cannot be filled. It is the label
		// of a row the scan already reported, not a field that is
		// still empty; blocking the confirm on it would leave the post
		// a draft forever (CSDN, 2026-12-06).
	}
	detail := fmt.Sprintf("settings panel %q", clipRunes(sc.Text, 40))
	if len(did) > 0 {
		detail += " filled " + strings.Join(did, ", ")
	}
	if len(still) > 0 {
		return detail + "; required field(s) still empty: " + strings.Join(still, ", ") + " " + strings.Join(left, ", "), false
	}
	obj, _ := p.element(`document.querySelector('[data-mc-confirm]')`)
	if obj == "" {
		return detail + "; its publish button is gone", false
	}
	if err := p.clickObject(obj); err != nil {
		return detail + "; its publish button could not be clicked: " + err.Error(), false
	}
	return detail + "; pressed " + sc.Confirm, true
}

// panelCoverJS: the open panel's empty picture input (a cover such as
// CSDN's 添加封面 / 从本地上传 el-upload__input) when the panel shows no
// cover picture yet.
const panelCoverJS = `(() => { const p0 = document.querySelector('[data-mc-panel]'); if (!p0) return null; const pn = p0.closest('[role=dialog],.el-dialog,.modal,[class*=modal i],[class*=dialog i],[class*=drawer i]') || p0; const ins = [...pn.querySelectorAll('input[type=file]')].filter(e => !e.disabled && (!e.accept || /image|\.(png|jpe?g|gif|webp)/i.test(e.accept)) && !(e.files && e.files.length)); if (!ins.length) return null; const box = (ins[0].parentElement && ins[0].parentElement.closest('[class*=cover i],[class*=upload i]')) || ins[0].parentElement; if (box && [...box.querySelectorAll('img')].some(i => i.naturalWidth > 0 || /^(https?|blob|data):/.test(i.src))) return null; return ins[0]; })()`

// panelCover puts the post's first picture on the panel's empty cover
// input (run_5ecb9d6d went out with an empty CSDN cover). A cover the
// panel already shows is left as it is.
func (p *publishRun) panelCover() string {
	if len(p.spec.Files) == 0 || p.coverSet || !isImageExt(fileExt(p.spec.Files[:1])) {
		return ""
	}
	in, _ := p.element(panelCoverJS)
	if in == "" {
		return ""
	}
	if _, err := p.send("DOM.setFileInputFiles", map[string]interface{}{"objectId": in, "files": []string{p.spec.Files[0]}}); err != nil {
		return ""
	}
	p.coverSet = true
	// Wait until the panel shows the cover (its upload answered) before
	// the confirm click; the site reads the cover at that click.
	// Some editors open an intermediate image-crop / cover-preview sub-dialog
	// (e.g. "图片编辑 / 封面图预览 / 确认上传") after setFileInputFiles;
	// click its confirm control once so the cover actually uploads and the
	// sub-dialog does not block the publish button underneath.
	cropConfirmed := false
	end := time.Now().Add(15 * time.Second)
	for time.Now().Before(end) {
		time.Sleep(400 * time.Millisecond)
		if !cropConfirmed {
			if obj, _ := p.element(panelCoverConfirmJS); obj != "" {
				if err := p.clickObject(obj); err != nil {
					_, _ = p.call(obj, `function(){ this.click(); }`)
				}
				cropConfirmed = true
				time.Sleep(400 * time.Millisecond)
			}
		}
		if v, _ := p.evalWithin(panelCoverShownJS, 3*time.Second); v == "1" {
			p.rep.fact("cover_set", 1)
			return "cover (first picture)"
		}
	}
	p.quietUploads(5 * time.Second)
	return "cover (first picture, not shown yet)"
}

// panelCoverConfirmJS locates a visible confirm button inside a cover
// crop/preview sub-dialog (never the publish panel's own [data-mc-confirm]).
const panelCoverConfirmJS = `(() => {
` + publishHelpersJS + `
  const z = s => String(s || '').replace(/\s+/g, ' ').trim();
  const re = /^(确认上传|确认裁剪|完成裁剪|保存封面|裁剪并上传|确认使用|使用此图|confirm upload|apply crop|save cover)$/i;
  for (const sel of ['button, [role=button], a', 'span, div']) {
    for (const el of __all(sel)) {
      if (!__vis(el) || el.disabled || el.getAttribute('aria-disabled') === 'true' || el.closest('[data-mc-confirm]')) continue;
      if (el.children.length > 2) continue;
      const t = z(el.innerText || el.value);
      if (!t || t.length > 20 || !re.test(t)) continue;
      return el.closest('button, [role=button], a') || el;
    }
  }
  return null;
})()`

// panelCoverShownJS: the open panel shows a cover picture.
const panelCoverShownJS = `(() => { const p0 = document.querySelector('[data-mc-panel]'); if (!p0) return '0'; const pn = p0.closest('[role=dialog],.el-dialog,.modal,[class*=modal i],[class*=dialog i],[class*=drawer i]') || p0; for (const e of pn.querySelectorAll('input[type=file]')) { const box = (e.parentElement && e.parentElement.closest('[class*=cover i],[class*=upload i]')) || e.parentElement; if (box && [...box.querySelectorAll('img')].some(i => /^(https?|blob|data):/.test(i.src))) return '1'; } return '0'; })()`
