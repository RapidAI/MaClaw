package browser

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const browserObserveScript = `(function () {
  const __maclawProbe = false;
  function stripInvisible(input) {
    return String(input || '').replace(/[\u200B-\u200F\u202A-\u202E\u2060-\u206F\uFEFF]+/g, '');
  }
  function shortText(input, limit) {
    const s = stripInvisible(input).replace(/\s+/g, ' ').trim();
    return s.length > limit ? s.slice(0, limit) : s;
  }
  let __maclawMainText = null;
  function mainDocumentText() {
    if (__maclawMainText != null) return __maclawMainText;
    try {
      __maclawMainText = stripInvisible((document.body && (document.body.innerText || document.body.textContent)) || '').replace(/\s+/g, ' ').trim();
    } catch (e) {
      __maclawMainText = '';
    }
    return __maclawMainText;
  }
  function pageText() {
    if (__maclawProbe) {
      try { return mainDocumentText().slice(0, 2000); } catch (e) { return ''; }
    }
    const parts = [];
    function collect(root) {
      if (!root) return;
      try {
        if (root.body) parts.push(String(root.body.innerText || root.body.textContent || ''));
        else parts.push(String(root.innerText || root.textContent || ''));
      } catch (e) {}
      let all = [];
      try { all = root.querySelectorAll('*'); } catch (e) { return; }
      for (const el of all) {
        if (el.shadowRoot) collect(el.shadowRoot);
      }
    }
    function walk(d) {
      if (!d) return;
      collect(d);
      for (const f of queryIframes(d)) {
        try { if (f.contentDocument) walk(f.contentDocument); } catch (e) {}
      }
    }
    walk(document);
    return stripInvisible(parts.join(' ')).replace(/\s+/g, ' ').trim();
  }
  // Keep a long leading prefix. Append a payable line or a ship-to line that
  // sits past it. Marker order matches payableMarkers. Payable markers stay on
  // the first hit, the same one payableAmount reads. An address marker inside
  // the prefix is often a header ("管理收货地址"); keep searching so that hit
  // does not hide the ship-to block further down. A page with neither keeps
  // the prefix: swapping in the footer drops the product and the address.
  function excerptSourceForModel(text, limit) {
    const s = String(text || '');
    const prefix = Math.min(s.length, Math.max(limit, 1600));
    if (s.length <= prefix) return s;
    const markers = ["应付总额", "应付金额", "实付款", "实付", "应付", "订单总额", "合计", "总计"];
    const addressMarkers = ["收货地址", "默认地址", "配送至", "送至"];
    let out = s.slice(0, prefix);
    const chosen = [];
    function appendMarker(at) {
      if (at < 0 || at + 80 <= prefix) return;
      for (let c = 0; c < chosen.length; c++) {
        if (Math.abs(chosen[c] - at) < 80) return;
      }
      chosen.push(at);
      const start = Math.max(0, at - 40);
      const end = Math.min(s.length, at + 160);
      out += "…" + s.slice(start, end);
    }
    function firstPastPrefix(marker) {
      let from = 0;
      while (from < s.length) {
        const at = s.indexOf(marker, from);
        if (at < 0) return -1;
        if (at + 80 > prefix) return at;
        from = at + marker.length;
      }
      return -1;
    }
    for (let i = 0; i < markers.length; i++) appendMarker(s.indexOf(markers[i]));
    for (let i = 0; i < addressMarkers.length; i++) appendMarker(firstPastPrefix(addressMarkers[i]));
    return out;
  }
  function cssEscape(value) {
    if (typeof CSS !== 'undefined' && CSS.escape) return CSS.escape(value);
    return String(value || '').replace(/([ #;?%&,.+*~\':"!^$\[\]()=>|\/\\@])/g, '\\$1');
  }
  function nthIndex(el) {
    const parent = el && el.parentElement;
    if (!parent) return 1;
    const tag = el.tagName;
    let idx = 1;
    for (let sib = parent.firstElementChild; sib; sib = sib.nextElementSibling) {
      if (sib === el) return idx;
      if (sib.tagName === tag) idx++;
    }
    return idx;
  }
  function attrSel(name, value) {
    const v = String(value)
      .replace(/\\/g, '\\\\')
      .replace(/"/g, '\\"')
      .replace(/\n/g, '\\a ')
      .replace(/\r/g, '\\d ')
      .replace(/\f/g, '\\c ');
    return '[' + name + '="' + v + '"]';
  }
  const __maclawRootsCache = new WeakMap();
  function queryRootsOf(root) {
    if (!root || !root.querySelectorAll) return [];
    const cached = __maclawRootsCache.get(root);
    if (cached) return cached;
    const roots = [root];
    function walk(node) {
      let all = [];
      try { all = node.querySelectorAll('*'); } catch (e) { return; }
      for (let i = 0; i < all.length; i++) {
        const sr = all[i].shadowRoot;
        if (sr) {
          roots.push(sr);
          walk(sr);
        }
      }
    }
    walk(root);
    __maclawRootsCache.set(root, roots);
    return roots;
  }
  function queryAllDeep(root, selector) {
    const out = [];
    const roots = queryRootsOf(root);
    for (let i = 0; i < roots.length; i++) {
      try { out.push.apply(out, roots[i].querySelectorAll(selector)); } catch (e) {}
    }
    return out;
  }
  function queryIframes(root) {
    const out = [];
    function walk(node) {
      if (!node) return;
      let children = [];
      try { children = node.children ? Array.from(node.children) : []; } catch (e) { return; }
      for (const el of children) {
        const tag = String(el.tagName || '').toLowerCase();
        if (tag === 'iframe' || tag === 'frame') out.push(el);
        if (el.shadowRoot) walk(el.shadowRoot);
        walk(el);
      }
    }
    walk(root.documentElement || root);
    if (root.shadowRoot) walk(root.shadowRoot);
    return out;
  }
  function anySelector(sel) {
    function scan(d) {
      try { if (queryAllDeep(d, sel).length) return true; } catch (e) {}
      for (const f of queryIframes(d)) {
        try { if (f.contentDocument && scan(f.contentDocument)) return true; } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
  function anyIframeSrc(needle, pay) {
    const n = String(needle || '').toLowerCase();
    function scan(d) {
      for (const f of queryIframes(d)) {
        try {
          const src = String(f.src || '').toLowerCase();
          // Stripe.js loads hidden fraud/metrics frames on every page that
          // includes it (huggingface.co); they are not a checkout.
          if (pay && (/js\.stripe\.com\/v3\/(m-outer|m-inner|controller|metrics)/.test(src) || (f.offsetWidth < 3 && f.offsetHeight < 3))) continue;
          if (src.includes(n)) return true;
          if (f.contentDocument && scan(f.contentDocument)) return true;
        } catch (e) {}
      }
      return false;
    }
    return scan(document);
  }
  function isUnique(sel, doc) {
    try {
      const roots = queryRootsOf(doc || document);
      let count = 0;
      for (let i = 0; i < roots.length; i++) {
        count += roots[i].querySelectorAll(sel).length;
        if (count > 1) return false;
      }
      return count === 1;
    } catch (e) {
      return false;
    }
  }
  function selectorCandidatesFor(el) {
    if (!el || !el.tagName) return [];
    const tag = el.tagName.toLowerCase();
    const doc = el.ownerDocument || document;
    const out = [];
    const seen = new Set();
    function pushRaw(sel) {
      if (!sel || seen.has(sel)) return;
      seen.add(sel);
      out.push(sel);
    }
    function pushUnique(sel) {
      if (!sel || seen.has(sel)) return false;
      if (!isUnique(sel, doc)) return false;
      seen.add(sel);
      out.push(sel);
      return true;
    }
    if (el.id) pushUnique('#' + cssEscape(el.id));
    let comboGuaranteed = false;
    let testIdAttr = '';
    if (el.getAttribute) {
      if (el.hasAttribute('data-testid')) testIdAttr = 'data-testid';
      else if (el.hasAttribute('data-test')) testIdAttr = 'data-test';
      else if (el.hasAttribute('data-qa')) testIdAttr = 'data-qa';
    }
    const testId = testIdAttr ? el.getAttribute(testIdAttr) : '';
    if (testId) {
      const bare = attrSel(testIdAttr, testId);
      if (pushUnique(bare)) {
        pushRaw(tag + bare);
        comboGuaranteed = true;
      } else if (pushUnique(tag + bare)) {
        comboGuaranteed = true;
      }
    }
    if (el.name) {
      if (pushUnique(tag + attrSel('name', el.name))) comboGuaranteed = true;
    }
    const role = el.getAttribute && el.getAttribute('role');
    const ariaLabel = el.getAttribute && el.getAttribute('aria-label');
    if (role && ariaLabel) pushUnique(attrSel('role', role) + attrSel('aria-label', ariaLabel));
    const type = el.getAttribute && el.getAttribute('type');
    let combo = tag;
    if (type) combo += attrSel('type', type);
    if (el.name) combo += attrSel('name', el.name);
    if (role) combo += attrSel('role', role);
    if (testId) combo += attrSel(testIdAttr, testId);
    if (combo !== tag) {
      if (comboGuaranteed) pushRaw(combo); else pushUnique(combo);
    }
    const parent = el.parentElement;
    const pos = ':nth-of-type(' + nthIndex(el) + ')';
    if (parent && parent.tagName) {
      const ptag = parent.tagName.toLowerCase();
      let parentSel = '';
      if (parent.id) parentSel = '#' + cssEscape(parent.id);
      else if (parent.getAttribute && parent.getAttribute('data-testid')) parentSel = ptag + attrSel('data-testid', parent.getAttribute('data-testid'));
      else if (parent.getAttribute && parent.getAttribute('role')) parentSel = ptag + attrSel('role', parent.getAttribute('role'));
      else if (parent.name) parentSel = ptag + attrSel('name', parent.name);
      if (parentSel) pushUnique(parentSel + ' > ' + tag + pos);
    }
    if (combo !== tag) {
      if (comboGuaranteed || seen.has(combo)) pushRaw(combo + pos); else pushUnique(combo + pos);
    }
    const legacy = (combo !== tag ? combo : tag) + pos;
    if (isUnique(legacy, doc)) pushRaw(legacy);
    // Credential autocomplete is not the accessible name. Append it last so
    // the primary selector stays the id or name the click already uses.
    const acRaw = el.getAttribute && el.getAttribute('autocomplete');
    if (acRaw) {
      const secretAc = {
        'current-password': 1,
        'new-password': 1,
        'one-time-code': 1,
        'cc-number': 1,
        'cc-exp': 1,
        'cc-csc': 1
      };
      String(acRaw).toLowerCase().split(/\s+/).forEach(function (token) {
        if (secretAc[token]) pushRaw(tag + attrSel('autocomplete', token));
      });
    }
    return out;
  }
  function isDisabled(el) {
    if (!el) return true;
    if (el.disabled) return true;
    if (el.getAttribute && el.getAttribute('aria-disabled') === 'true') return true;
    return false;
  }
  function isHidden(el) {
    if (!el) return true;
    if (el.getAttribute && el.getAttribute('aria-hidden') === 'true') return true;
    let style = null;
    try { style = getComputedStyle(el); } catch (e) { return true; }
    if (style && (style.display === 'none' || style.visibility === 'hidden')) return true;
    return false;
  }
  function isGridRole(role) {
    return role === 'gridcell' || role === 'cell' || role === 'row' || role === 'columnheader' || role === 'rowheader';
  }
  function isPrimaryControl(el, rawRole) {
    const tag = String((el && el.tagName) || '').toLowerCase();
    if (tag === 'a' || tag === 'button' || tag === 'input' || tag === 'textarea' || tag === 'select' || tag === 'option' || tag === 'summary') return true;
    if (el && el.getAttribute && el.getAttribute('contenteditable') === 'true') return true;
    return rawRole === 'button' || rawRole === 'link' || rawRole === 'tab' || rawRole === 'menuitem' || rawRole === 'textbox' || rawRole === 'combobox' || rawRole === 'checkbox' || rawRole === 'radio' || rawRole === 'searchbox' || rawRole === 'switch' || rawRole === 'option';
  }
  function collectFromRoot(root, frameId, refs, seen, idxHolder) {
    const selector = 'a,button,input,textarea,select,option,[role],summary,[onclick],[contenteditable="true"],[tabindex]';
    const rawCandidates = queryAllDeep(root, selector);
    const heavy = rawCandidates.length > 300;
    const heavyMaxRefs = 320;
    const heavyMaxCells = 60;
    let boxW = 0;
    let boxH = 0;
    try {
      const docEl = root.documentElement || (root.ownerDocument && root.ownerDocument.documentElement);
      if (docEl) { boxW = docEl.clientWidth || 0; boxH = docEl.clientHeight || 0; }
    } catch (e) {}
    if (!(boxW > 0)) boxW = innerWidth || 0;
    if (!(boxH > 0)) boxH = innerHeight || 0;

    // On heavy SPA/spreadsheet pages (DingTalk, Feishu, etc. with thousands of
    // [role]/[tabindex] nodes), prioritize visible in-viewport primary controls
    // first, cap repetitive grid cells (counted only when visible), and avoid
    // innerText layout reflows.
    const inViewPrimary = [];
    const inViewOther = [];
    const offViewPrimary = [];
    const offViewOther = [];
    const baseLen = refs.length;
    for (let i = 0; i < rawCandidates.length; i++) {
      const el = rawCandidates[i];
      if (!el || seen.has(el)) continue;
      seen.add(el);
      if (el.getAttribute && el.getAttribute('aria-hidden') === 'true') continue;
      const isOpt = !!(el.matches && el.matches('option'));
      const rect = el.getBoundingClientRect();
      if ((rect.width <= 0 || rect.height <= 0) && !isOpt) continue;
      const inViewport = rect.bottom > 0 && rect.right > 0 && rect.top < boxH && rect.left < boxW;
      if (heavy) {
        const rawRole = String((el.getAttribute && el.getAttribute('role')) || '').toLowerCase();
        const primary = isPrimaryControl(el, rawRole);
        if (!primary && (rawRole === 'presentation' || rawRole === 'none')) continue;
        const isCell = isGridRole(rawRole);
        if (isCell && !inViewport) continue;
        const entry = { el: el, rect: rect, inViewport: inViewport, isCell: isCell };
        if (inViewport) {
          if (primary) inViewPrimary.push(entry);
          else inViewOther.push(entry);
        } else if (primary) {
          if (offViewPrimary.length < heavyMaxRefs) offViewPrimary.push(entry);
        } else if (offViewOther.length < heavyMaxRefs) {
          offViewOther.push(entry);
        }
      } else {
        inViewPrimary.push({ el: el, rect: rect, inViewport: inViewport, isCell: false });
      }
    }
    const ordered = heavy ? inViewPrimary.concat(inViewOther, offViewPrimary, offViewOther) : inViewPrimary;
    let cellCount = 0;
    for (let i = 0; i < ordered.length; i++) {
      if (heavy && refs.length - baseLen >= heavyMaxRefs) break;
      const item = ordered[i];
      if (heavy && item.isCell && cellCount >= heavyMaxCells) continue;
      const el = item.el;
      const rect = item.rect;
      if (isHidden(el)) continue;
      if (heavy && item.isCell) cellCount++;
      const disabled = isDisabled(el);
      const inputType = String((el.getAttribute && (el.getAttribute('type') || el.type)) || '').toLowerCase();
      let role = (el.getAttribute && el.getAttribute('role')) || '';
      if (!role) {
        if (el.tagName === 'INPUT' && (inputType === 'submit' || inputType === 'button' || inputType === 'reset' || inputType === 'image')) role = 'button';
        else if (el.tagName === 'INPUT' && inputType === 'checkbox') role = 'checkbox';
        else if (el.tagName === 'INPUT' && inputType === 'radio') role = 'radio';
        else if (el.tagName === 'INPUT' && inputType === 'search') role = 'searchbox';
        else if (el.tagName === 'A') role = 'link';
        else role = el.tagName.toLowerCase();
      }
      const rawText = heavy ? (el.textContent || '') : (el.innerText || el.textContent || '');
      const text = shortText(rawText, 120);
      const name = shortText(el.getAttribute('aria-label') || el.getAttribute('title') || el.getAttribute('placeholder') || el.getAttribute('name') || text, 120);
      let value = '';
      if (inputType !== 'password') {
        if (el.tagName === 'SELECT') {
          const opt = el.options && el.selectedIndex >= 0 ? el.options[el.selectedIndex] : null;
          value = shortText((opt && (opt.textContent || opt.label)) || el.value || '', 80);
        } else if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
          value = shortText(el.value || '', 40);
        }
      }
      const candidates = selectorCandidatesFor(el);
      const sel = candidates.length > 0 ? candidates[0] : '';
      refs.push({
        ref: '@e' + idxHolder.n++,
        frame_id: frameId,
        tag: el.tagName.toLowerCase(),
        role: role,
        input_type: inputType,
        name: name,
        text: text,
        checked: !!el.checked,
        value: value,
        selector: sel,
        selector_candidates: candidates,
        stable_key: [el.tagName.toLowerCase(), el.id || '', el.getAttribute('name') || '', role || '', name || text || '', String(nthIndex(el))].join('|'),
        bounding_box: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
        stability_score: el.id ? 1 : (el.getAttribute('name') ? 0.92 : ((el.getAttribute('data-testid') || el.getAttribute('data-test') || el.getAttribute('data-qa')) ? 0.9 : 0.72)),
        disabled: disabled,
        visible: true,
        in_viewport: item.inViewport
      });
    }
  }
  const refs = [];
  const seen = new Set();
  const idxHolder = { n: 1 };
  collectFromRoot(document, 'main', refs, seen, idxHolder);
  const cleanTitle = shortText(document.title || '', 200);
  const frames = [{ frame_id: 'main', url: location.href, name: '', title: cleanTitle }];
  function collectFrames(doc, parentId) {
    queryIframes(doc).forEach((frame, i) => {
      const frameId = frame.name || frame.id || (parentId === 'main' ? ('iframe-' + i) : (parentId + '-' + i));
      frames.push({ frame_id: frameId, url: frame.src || '', name: frame.name || '', parent_frame_id: parentId });
      try {
        const child = frame.contentDocument;
        if (child) {
          collectFromRoot(child, frameId, refs, seen, idxHolder);
          collectFrames(child, frameId);
        }
      } catch (e) {}
    });
  }
  collectFrames(document, 'main');
` + browserPageFlagsCollectJS + `
  const excerptSource = __maclawProbe ? mainDocumentText() : fullText;
  return JSON.stringify({
    url: location.href,
    title: cleanTitle,
    ready_state: document.readyState,
    frame_tree: frames,
    page_text_excerpt: excerptSourceForModel(excerptSource, excerptLimit),
    page_text_total: excerptSource.length,
    page_text_offset: 0,
    page_text_has_more: excerptSource.length > excerptLimit,
    page_flags: pageFlags,
    refs: refs
  });
})()`

// browserProbeScript is the observe script with page-text walking reduced to a
// short main-document sample. Interactive refs and page flags still come back.
var browserProbeScript = strings.Replace(browserObserveScript, "const __maclawProbe = false;", "const __maclawProbe = true;", 1)

var (
	observeOCRMu sync.Mutex
	observeOCR   OCRProvider
)

// SetObserveOCR installs the optional vision-on-empty OCR backend.
func SetObserveOCR(provider OCRProvider) {
	observeOCRMu.Lock()
	observeOCR = provider
	observeOCRMu.Unlock()
}

func getObserveOCR() OCRProvider {
	observeOCRMu.Lock()
	defer observeOCRMu.Unlock()
	return observeOCR
}

type observePayload struct {
	URL             string                 `json:"url"`
	Title           string                 `json:"title"`
	ReadyState      string                 `json:"ready_state"`
	FrameTree       []BrowserFrameSnapshot `json:"frame_tree"`
	PageTextExcerpt string                 `json:"page_text_excerpt"`
	PageTextTotal   int                    `json:"page_text_total"`
	PageTextOffset  int                    `json:"page_text_offset"`
	PageTextHasMore bool                   `json:"page_text_has_more"`
	PageFlags       BrowserPageFlags       `json:"page_flags"`
	Refs            []BrowserElementRef    `json:"refs"`
}

// Observe captures a structured browser snapshot with compact refs.
func (s *BrowserAgentSession) Observe(_ bool) (*BrowserObservation, error) {
	return s.ObserveFiltered("")
}

// Probe captures interactive refs for planning a task_run, including child
// frames. It skips vision, the accessibility tree, and the page-text excerpt.
func (s *BrowserAgentSession) Probe(query string) (*BrowserObservation, error) {
	return s.observeFiltered(query, true, false)
}

// ProbeForModel is the probe the desktop model reads. Batch planning drops
// the page sample. This call keeps an excerpt packed around the payable
// total. Page flags still read only the first 2000 characters.
func (s *BrowserAgentSession) ProbeForModel(query string) (*BrowserObservation, error) {
	return s.observeFiltered(query, true, true)
}

// dropProbePageText removes the probe sample unless the caller asked to keep it.
func dropProbePageText(probe, keep bool, payload *observePayload) {
	if payload == nil || !probe || keep {
		return
	}
	payload.PageTextExcerpt = ""
	payload.PageTextTotal = 0
	payload.PageTextOffset = 0
	payload.PageTextHasMore = false
}

// finishFastBatch is the snapshot returned after a same-page task_run.
// It uses the probe script and keeps the short main-document text sample.
func (s *BrowserAgentSession) finishFastBatch() (*BrowserObservation, error) {
	return s.observeFiltered("", true, true)
}

// observePayload runs the observe script and parses the page payload.
func (s *BrowserAgentSession) observePayload(sess *Session, script string, probe, keepProbeText bool) (observePayload, error) {
	result, err := sess.evalIsolated(script, false, DefaultCmdTimeout)
	if err != nil {
		return observePayload{}, err
	}
	var payload observePayload
	if err := json.Unmarshal([]byte(result), &payload); err != nil {
		return observePayload{}, fmt.Errorf("parse browser observation: %w", err)
	}
	dropProbePageText(probe, keepProbeText, &payload)
	return payload, nil
}

// ObserveFiltered captures a snapshot, optionally keeping refs whose name/text/role match query.
func (s *BrowserAgentSession) ObserveFiltered(query string) (*BrowserObservation, error) {
	return s.observeFiltered(query, false, false)
}

func (s *BrowserAgentSession) observeFiltered(query string, probe, keepProbeText bool) (*BrowserObservation, error) {
	if s == nil {
		return nil, fmt.Errorf("browser session is nil")
	}
	if !s.IsTargetAlive() {
		return nil, fmt.Errorf("browser target is gone (destroyed or detached); retry the operation — session will auto-recover")
	}
	s.mu.Lock()
	sess := s.session
	s.mu.Unlock()
	if sess == nil {
		return nil, fmt.Errorf("browser session not connected")
	}
	script := browserObserveScript
	if probe {
		script = browserProbeScript
	}
	payload, err := s.observePayload(sess, script, probe, keepProbeText)
	if err != nil {
		return nil, err
	}

	// The attached tab can come back empty while the site this run opened is
	// still open in another tab: the browser restored its start tab. Read the
	// tab that holds the site, so the run keeps working on the page it opened
	// instead of reloading it.
	adopted := false
	siteTabFound := false
	if blankDesktopPageURL(payload.URL) && sess.lastNavigatedHost() != "" {
		target, found := adoptNavigatedSiteTab(sess)
		siteTabFound = found
		if target != "" {
			adopted = true
			// The switch closed the old CDP client: the target, the snapshots
			// and the event pump have to follow the tab we moved to.
			s.adoptSwitchedTab()
			payload, err = s.observePayload(sess, script, probe, keepProbeText)
			if err != nil {
				return nil, err
			}
		}
	}
	// An empty page in a row is counted: after a few of them the run stops
	// navigating and asks the person instead of reloading forever.
	blankRetries := 0
	if blankDesktopPageURL(payload.URL) {
		if sess.lastNavigatedHost() != "" {
			blankRetries = sess.noteBlankPage()
		}
	} else {
		sess.notePageSeen()
	}
	challengeNote := sess.waitForChallengeSnapshot()
	jsFrames := payload.FrameTree
	cdpFrames := sess.frameTree()
	if len(cdpFrames) > 0 {
		remapRefFrameIDs(payload.Refs, cdpFrames, jsFrames)
		payload.FrameTree = cdpFrames
	}
	if !probe {
		axRefs := sess.axInteractiveRefs()
		payload.Refs = mergeAXRefs(payload.Refs, axRefs)
	}
	frameScript := browserObserveScript
	if probe {
		frameScript = browserProbeScript
	}
	crossRefs := sess.observeAttachedFramesWith(len(payload.Refs)+1, frameScript)
	payload.Refs = append(payload.Refs, crossRefs...)

	query = strings.TrimSpace(query)
	if query != "" {
		payload.Refs = filterRefsByQuery(payload.Refs, query)
	}

	now := time.Now().UnixMilli()
	snapshotID := "browser-snapshot-" + generateID()
	for i := range payload.Refs {
		payload.Refs[i].SnapshotID = snapshotID
		if payload.Refs[i].FrameID == "" {
			payload.Refs[i].FrameID = "main"
		}
		payload.Refs[i].Ref = fmt.Sprintf("@e%d", i+1)
	}
	kept, truncated := truncateRefs(payload.Refs, compactRefLimit)
	internalRefs := payload.Refs
	if truncated {
		// Keep full refs internally so stale-handle recovery still works.
		_ = kept
	} else {
		internalRefs = kept
	}

	visionExcerpt := ""
	if !probe && shouldUseVision(payload.PageFlags, payload.Refs) {
		if excerpt := sess.visionExcerptOnce(); excerpt != "" {
			visionExcerpt = excerpt
			payload.PageFlags.VisionUsed = true
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session == nil {
		return nil, fmt.Errorf("browser session not connected")
	}

	consoleSummary := ""
	networkSummary := ""
	if !probe {
		consoleSummary = strings.Join(s.recentConsole, "\n")
		networkSummary = strings.Join(s.recentNetwork, "\n")
	}
	snapshot := BrowserSnapshot{
		SnapshotID:      snapshotID,
		SessionID:       s.ID,
		TargetID:        s.TargetID,
		CreatedAt:       now,
		URL:             payload.URL,
		Title:           payload.Title,
		ReadyState:      payload.ReadyState,
		FrameTree:       payload.FrameTree,
		Refs:            internalRefs,
		PageTextExcerpt: payload.PageTextExcerpt,
		PageTextTotal:   payload.PageTextTotal,
		PageTextOffset:  payload.PageTextOffset,
		PageTextHasMore: payload.PageTextHasMore,
		ConsoleSummary:  consoleSummary,
		NetworkSummary:  networkSummary,
		Screenshot:      "",
		PageFlags:       payload.PageFlags,
		RefsTruncated:   truncated,
		VisionExcerpt:   visionExcerpt,
		Probe:           probe,
	}
	s.addSnapshot(snapshot)
	display := formatObserveDisplay(snapshot)
	if adopted {
		display += "; the page moved to the tab that holds the site, and the element refs of the previous page are gone — probe again before clicking"
	}
	if note := desktopBlankPageNoteFor(snapshot.URL, sess.lastNavigatedHost(), blankPageState{
		SiteTabFound: siteTabFound,
		Moved:        adopted,
		Desktop:      sess.desktopRun(),
		Retries:      blankRetries,
	}); note != "" {
		display += note
	}
	if challengeNote != "" {
		display += "\n" + challengeNote
	}
	extra := s.noteFrequencyRefusalLocked(snapshot)
	if extra != "" {
		display += "\n" + extra
	}
	data := observeDataFromSnapshot(snapshot)
	if excerpt := lastExpectExcerpt(s.lastExpect); excerpt != nil {
		data["last_expect"] = excerpt
	}
	obs := &BrowserObservation{
		Snapshot: snapshot,
		PageState: map[string]interface{}{
			"url":         snapshot.URL,
			"title":       snapshot.Title,
			"ready_state": snapshot.ReadyState,
		},
		Display:       display,
		Data:          data,
		frequencyHold: extra,
		challengeNote: challengeNote,
	}
	s.recentTrace = appendCappedTrace(s.recentTrace, BrowserTraceEvent{Kind: "observe", Summary: display, CreatedAt: now}, browserAgentConsoleLimit)
	s.activityLog = appendCapped(s.activityLog, display, browserAgentConsoleLimit)
	return obs, nil
}

// blankPageState is what the browser layer knows about an empty page.
type blankPageState struct {
	// SiteTabFound: another tab holds the site the run opened.
	SiteTabFound bool
	// Moved: the run just moved to the tab that holds the site.
	Moved bool
	// Desktop: a desktop run owns the session, so request_takeover is an
	// action the model can actually take.
	Desktop bool
	// Retries: empty pages in a row.
	Retries int
}

// desktopBlankPageNoteFor is the note for a page that came back empty while
// the run had already opened a site. A fresh session on a blank start tab is
// normal, so the site has to be there before the note applies.
//
// The advice follows what is true, because the wrong advice is worse than no
// advice: telling the run not to navigate again on a page whose site is gone
// strands it, and telling it to navigate again on a page that holds the site
// starts the reload loop the person watches.
func desktopBlankPageNoteFor(url, lastNavHost string, state blankPageState) string {
	if lastNavHost == "" || !blankDesktopPageURL(url) {
		return ""
	}
	var note string
	switch {
	case state.Moved:
		note = desktopBlankPageEmptySiteNote
	case state.SiteTabFound:
		note = desktopBlankPageOtherTabNote
	case state.Retries >= desktopBlankRetryLimit:
		note = desktopBlankPageGiveUpNote
	default:
		note = desktopBlankPageSiteGoneNote
	}
	if state.Desktop {
		note += desktopBlankPageTakeoverNote
	}
	return note
}

// desktopBlankRetryLimit is how many empty pages in a row the run may meet
// before it stops navigating and asks the person. Navigating again is the
// right way back from an empty page, but only a few times.
const desktopBlankRetryLimit = 3

// desktopBlankPageEmptySiteNote names the empty page on the tab that holds
// the site: the site itself is not serving the run.
const desktopBlankPageEmptySiteNote = "; this page is empty even on the tab that holds the site, so the site itself is not serving the run. Do not navigate again and do not start your own browser"

// desktopBlankPageOtherTabNote names the empty page whose site is open in a
// tab the run may not move to.
const desktopBlankPageOtherTabNote = "; this page is empty and the site you opened is open in another tab that the run may not move to. Do not navigate again and do not start your own browser"

// desktopBlankPageSiteGoneNote names the empty page whose site is in no tab
// any more. Navigating again is the way back: the site keeps the person's
// login.
const desktopBlankPageSiteGoneNote = "; this page is empty and the tab that held the site is gone. Navigating again is the right way back — the site keeps the person's login — but do not start your own browser"

// desktopBlankPageGiveUpNote names the empty page that stayed empty through
// every retry.
const desktopBlankPageGiveUpNote = "; this page stayed empty through every retry and the site is not in any tab. Stop navigating and do not start your own browser"

// desktopBlankPageTakeoverNote hands the window to the person. It is only
// added for a desktop run: request_takeover is a desktop action.
const desktopBlankPageTakeoverNote = ": take action=screenshot to see the window, and call action=request_takeover so the person can look at it (a site that asks for a login shows that login page there)"

func formatObserveDisplay(snapshot BrowserSnapshot) string {
	verb := "observed"
	if snapshot.Probe {
		verb = "probed"
	}
	display := fmt.Sprintf("%s page %s (%s), interactive elements: %d", verb, firstNonEmpty(snapshot.Title, snapshot.URL), snapshot.URL, len(snapshot.Refs))
	if snapshot.RefsTruncated {
		display += fmt.Sprintf(" (showing %d)", compactRefLimit)
	}
	flags := []string{}
	if snapshot.PageFlags.BlockingNotice != "" {
		flags = append(flags, "blocking_notice="+strconv.Quote(clipRunes(snapshot.PageFlags.BlockingNotice, 120)))
	}
	if snapshot.PageFlags.CaptchaWidget {
		flags = append(flags, "captcha_widget")
	}
	if snapshot.PageFlags.Captcha {
		flags = append(flags, "captcha")
	}
	if snapshot.PageFlags.LoginQR {
		flags = append(flags, "login_qr")
	}
	if snapshot.PageFlags.LoginWall {
		flags = append(flags, "login_wall")
	}
	if snapshot.PageFlags.MFA {
		flags = append(flags, "mfa")
	}
	if snapshot.PageFlags.Canvas {
		flags = append(flags, "canvas")
	}
	if snapshot.PageFlags.PaymentConfirm {
		flags = append(flags, "payment_confirm")
	}
	if snapshot.PageFlags.ConsentDialog {
		flags = append(flags, "consent_dialog")
	}
	if snapshot.PageFlags.CaptchaWidget {
		display += "; page flags: " + strings.Join(flags, ",") + " — solve the captcha in the browser, then probe before clicking"
	} else if len(flags) > 0 {
		display += "; page flags: " + strings.Join(flags, ",")
	}
	// The login wall and the QR code are the person's step, and the desktop
	// layer turns these flags into one structured question. A second
	// instruction here would push the model to hand the window over on the
	// first typeable sign-in form, which the repo's rule (a sign-in page is
	// not a takeover by itself) does not allow.
	if snapshot.VisionExcerpt != "" {
		display += "; vision excerpt available"
	}
	return display
}

func shouldUseVision(flags BrowserPageFlags, refs []BrowserElementRef) bool {
	if flags.CaptchaWidget {
		return false
	}
	if flags.Canvas {
		return true
	}
	interactive := 0
	for _, ref := range refs {
		if !ref.Disabled {
			interactive++
		}
	}
	return interactive < visionEmptyRefThreshold
}

func filterRefsByQuery(refs []BrowserElementRef, query string) []BrowserElementRef {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return refs
	}
	out := make([]BrowserElementRef, 0)
	for _, ref := range refs {
		hay := strings.ToLower(strings.Join([]string{ref.Name, ref.Text, ref.Role, ref.Tag}, " "))
		if strings.Contains(hay, q) {
			out = append(out, ref)
		}
	}
	return out
}

func remapRefFrameIDs(refs []BrowserElementRef, cdp, js []BrowserFrameSnapshot) {
	if len(refs) == 0 || len(cdp) == 0 {
		return
	}
	byURL := map[string]string{}
	byName := map[string]string{}
	cdpRoot := ""
	for _, frame := range cdp {
		if frame.ParentFrameID == "" {
			cdpRoot = frame.FrameID
		}
		if frame.URL != "" {
			byURL[strings.TrimRight(frame.URL, "/")] = frame.FrameID
		}
		if frame.Name != "" {
			byName[frame.Name] = frame.FrameID
		}
	}
	jsRoot := ""
	jsURL := map[string]string{}
	for _, frame := range js {
		if frame.ParentFrameID == "" {
			jsRoot = frame.FrameID
		}
		if frame.URL != "" {
			jsURL[frame.FrameID] = strings.TrimRight(frame.URL, "/")
		}
	}
	if jsRoot == "" {
		jsRoot = "main"
	}

	childrenOf := func(frames []BrowserFrameSnapshot) map[string][]BrowserFrameSnapshot {
		out := make(map[string][]BrowserFrameSnapshot)
		for _, frame := range frames {
			if frame.ParentFrameID == "" {
				continue
			}
			out[frame.ParentFrameID] = append(out[frame.ParentFrameID], frame)
		}
		return out
	}
	jsKids := childrenOf(js)
	cdpKids := childrenOf(cdp)

	jsToCDP := map[string]string{}
	usedCDP := map[string]bool{}
	if cdpRoot != "" {
		jsToCDP[jsRoot] = cdpRoot
		usedCDP[cdpRoot] = true
	}
	for _, frame := range js {
		if frame.FrameID == jsRoot {
			continue
		}
		if frame.Name != "" {
			if id, ok := byName[frame.Name]; ok && !usedCDP[id] {
				jsToCDP[frame.FrameID] = id
				usedCDP[id] = true
				continue
			}
		}
		if url := strings.TrimRight(frame.URL, "/"); url != "" {
			if id, ok := byURL[url]; ok && !usedCDP[id] {
				jsToCDP[frame.FrameID] = id
				usedCDP[id] = true
			}
		}
	}
	var walk func(jsParent string)
	walk = func(jsParent string) {
		cdpParent := jsToCDP[jsParent]
		if cdpParent == "" {
			return
		}
		remaining := make([]BrowserFrameSnapshot, 0)
		for _, child := range cdpKids[cdpParent] {
			if !usedCDP[child.FrameID] {
				remaining = append(remaining, child)
			}
		}
		ri := 0
		for _, child := range jsKids[jsParent] {
			if _, ok := jsToCDP[child.FrameID]; ok {
				walk(child.FrameID)
				continue
			}
			if ri >= len(remaining) {
				continue
			}
			jsToCDP[child.FrameID] = remaining[ri].FrameID
			usedCDP[remaining[ri].FrameID] = true
			ri++
			walk(child.FrameID)
		}
	}
	walk(jsRoot)

	for i := range refs {
		id := refs[i].FrameID
		if id == "" || id == "main" {
			continue
		}
		if mapped, ok := jsToCDP[id]; ok {
			refs[i].FrameID = mapped
			continue
		}
		if mapped, ok := byName[id]; ok {
			refs[i].FrameID = mapped
			continue
		}
		if url := jsURL[id]; url != "" {
			if mapped, ok := byURL[url]; ok {
				refs[i].FrameID = mapped
			}
		}
	}
}

func mergeAXRefs(existing, ax []BrowserElementRef) []BrowserElementRef {
	if len(ax) == 0 {
		return existing
	}
	seen := map[string]int{}
	for i, ref := range existing {
		key := strings.ToLower(ref.Role + "|" + firstNonEmpty(ref.Name, ref.Text))
		if key != "|" {
			seen[key] = i
		}
	}
	next := existing
	idx := len(existing) + 1
	for _, ref := range ax {
		key := strings.ToLower(ref.Role + "|" + firstNonEmpty(ref.Name, ref.Text))
		if key == "|" {
			continue
		}
		if i, ok := seen[key]; ok {
			if next[i].BackendNodeID == 0 && ref.BackendNodeID != 0 {
				next[i].BackendNodeID = ref.BackendNodeID
			}
			continue
		}
		seen[key] = len(next)
		ref.Ref = fmt.Sprintf("@e%d", idx)
		idx++
		next = append(next, ref)
	}
	return next
}

func appendCappedTrace(items []BrowserTraceEvent, item BrowserTraceEvent, limit int) []BrowserTraceEvent {
	items = append(items, item)
	if limit > 0 && len(items) > limit {
		items = items[len(items)-limit:]
	}
	return items
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
