package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// FindPosted looks for a post with the spec's title (or body opening) in
// the account's own post list (verify_api, then verify_url). It writes
// nothing and clicks nothing: it is the check a run makes before it could
// publish a second time, for example after the person had the desktop while
// a filled editor waited for its publish click. Found: State is PublishLive
// with the link or id the list shows. Not found: State is PublishNotSubmitted.
func FindPosted(d PublishDriver, spec PublishSpec) (*PublishReport, error) {
	if spec.StepBudget <= 0 {
		spec.StepBudget = 20 * time.Second
	}
	p := &publishRun{d: d, spec: spec, rep: &PublishReport{State: PublishNotSubmitted}}
	key := clipRunes(strings.TrimSpace(spec.Title), 12)
	if key == "" {
		key = clipRunes(strings.TrimSpace(spec.Body), 12)
	}
	if key == "" {
		return p.rep, fmt.Errorf("find posted needs a title or body")
	}
	apiNegative := false
	if spec.VerifyAPI != "" {
		_, apiRead, err := p.checkAPIState(key)
		if err == nil {
			p.rep.State, p.rep.Evidence = PublishLive, "list_api_precheck"
			return p.rep, nil
		}
		apiNegative = apiRead
	}
	if spec.VerifyURL == "" {
		if apiNegative {
			p.rep.Evidence = "list_api_read_negative"
			return p.rep, nil
		}
		if spec.VerifyAPI != "" {
			return p.rep, fmt.Errorf("post list API %s was not proven readable, so the missing title is not evidence", spec.VerifyAPI)
		}
		return p.rep, fmt.Errorf("no post list (verify_url / verify_api) is known for this site")
	}
	if err := p.navigate(spec.VerifyURL); err != nil {
		if apiNegative {
			p.rep.Evidence = "list_api_read_negative"
			return p.rep, nil
		}
		return p.rep, err
	}
	if _, err := p.checkResult(key, minDur(spec.StepBudget, 15*time.Second), true); err != nil {
		p.rep.ResultURL = ""
		var checkErr *publishCheckError
		if errors.As(err, &checkErr) && checkErr.matched {
			// The title was seen but its public link was not. That is not
			// negative evidence and must never authorize a retry.
			return p.rep, err
		}
		if evidence, evidenceErr := p.listReadEvidence(); evidenceErr == nil && publishListReadPositive(spec, evidence) {
			p.rep.Evidence = "list_read_negative"
			return p.rep, nil
		}
		if apiNegative {
			p.rep.Evidence = "list_api_read_negative"
			return p.rep, nil
		}
		return p.rep, fmt.Errorf("post list was not proven readable, so its absence is not evidence: %v", err)
	}
	p.rep.State, p.rep.Evidence = PublishLive, "list_precheck"
	return p.rep, nil
}

// publishListReadEvidence is the structural proof that the browser really
// rendered an account post list. "The title did not appear" is meaningful
// only after this proof exists; a login, risk-control or blank page must not
// become a false negative.
type publishListReadEvidence struct {
	URL     string   `json:"url"`
	Login   bool     `json:"login"`
	Empty   bool     `json:"empty"`
	Manage  bool     `json:"manage"`
	Links   []string `json:"links"`
	AttrIDs []string `json:"attr_ids,omitempty"`
}

const publishListReadJS = `(() => {
  const text = document.body ? String(document.body.innerText || '') : '';
  const links = [...document.querySelectorAll('a[href]')].map(a => a.href).slice(0, 500);
  const attrIDs = [];
  const seen = new Set();
  for (const el of document.querySelectorAll('[data-impression],[data-note-id],[data-id],[data-article-id],[data-post-id]')) {
    for (const a of el.attributes) {
      if (!a.name.startsWith('data-') || !a.value) continue;
      for (const m of a.value.matchAll(/(?:"(?:note_id|noteId|id|article_id|articleId|post_id|postId)"\s*:\s*"|^)([0-9a-fA-F]{24}|\d{6,20})(?:"|$)/g)) {
        if (!seen.has(m[1])) { seen.add(m[1]); attrIDs.push(m[1]); }
        if (attrIDs.length >= 20) break;
      }
      if (attrIDs.length >= 20) break;
    }
    if (attrIDs.length >= 20) break;
  }
  const login = /登录|登陆|扫码登录|密码登录|验证码|安全验证|sign in|log in|password/i.test(text) || /login|signin|passport/i.test(location.href);
  const empty = /暂无|没有内容|还没有|无任何|empty|no posts?|no content|nothing here/i.test(text);
  const manage = /创作|管理|文章|笔记|作品|内容|posts?|articles?|notes?|content/i.test(text);
  return JSON.stringify({url: location.href, login, empty, manage, links, attr_ids: attrIDs});
})()`

func (p *publishRun) listReadEvidence() (publishListReadEvidence, error) {
	var out publishListReadEvidence
	raw, err := p.evalWithin(publishListReadJS, 3*time.Second)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &out); err != nil {
		return out, err
	}
	return out, nil
}

// publishListReadPositive accepts only structural evidence of a rendered
// list: at least one public post-shaped row link, a post-id-shaped data
// attribute on a management surface (for SPA post lists that render cards
// without <a href> links), or a visible empty-state on a post-management
// surface. Login/verification pages are never proof.
func publishListReadPositive(spec PublishSpec, evidence publishListReadEvidence) bool {
	if evidence.URL == "" || evidence.Login {
		return false
	}
	if spec.PostURL != "" {
		for _, link := range evidence.Links {
			if postURLMatchesTemplate(spec.PostURL, link) {
				return true
			}
		}
	}
	if evidence.Manage && spec.PostURL != "" && len(evidence.AttrIDs) > 0 {
		for _, id := range evidence.AttrIDs {
			if publishPostIDFits(spec, id) {
				return true
			}
		}
	}
	return evidence.Manage && evidence.Empty
}

// listTitleHit reports that a list row's visible text is this title. The
// list is located by the title's first 12 characters, so a different post
// that only shares that opening is not this one. The row counts when it
// shows the whole title, the title followed by a status, or a long enough
// leading truncation (the list cut it, with or without …).
func listTitleHit(want, got string) bool {
	w := normText(want)
	if w == "" {
		return false
	}
	head, truncated := cutListEllipsis(got)
	g := normText(head)
	if g == "" {
		return false
	}
	if truncated {
		return strings.HasPrefix(w, g) && len([]rune(g)) >= listPrefixMin(w)
	}
	if g == w || strings.HasPrefix(g, w) {
		return true
	}
	return strings.HasPrefix(w, g) && len([]rune(g)) >= listPrefixMin(w)
}

func listPrefixMin(w string) int {
	n := len([]rune(w))
	if n < 12 {
		return n
	}
	return 12
}

func cutListEllipsis(s string) (string, bool) {
	best := -1
	for _, mark := range []string{"…", "...", "⋯"} {
		if i := strings.Index(s, mark); i >= 0 && (best < 0 || i < best) {
			best = i
		}
	}
	if best < 0 {
		return s, false
	}
	return s[:best], true
}

// listWant is the title the list has to show. A body is only a fallback,
// and only its opening is visible in a list, so that case stays the search key.
func (p *publishRun) listWant() string {
	if p == nil {
		return ""
	}
	if t := strings.TrimSpace(p.spec.Title); t != "" {
		return t
	}
	if b := strings.TrimSpace(p.spec.Body); b != "" {
		return clipRunes(b, 12)
	}
	return ""
}
