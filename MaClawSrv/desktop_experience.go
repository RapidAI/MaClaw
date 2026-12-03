package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib"
	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/browser"
)

// Per-site experience (MACLAW_DESKTOP_EXPERIENCE, default on). Notes are
// learned only from validated outcomes: a method whose text was read back in
// place (verify-after-act) becomes a "worked" note; a method that failed with
// a classified error (not_applied, cross_origin_block, ...) becomes an
// "avoid" counter-example. Notes are built from fixed templates (method and
// error class names), never from typed text, URLs with paths, cookies or
// arguments. One small JSON file per tenant+user (a bot has its own user),
// capped per site and in total. When a site is visited (navigate) or was the
// last site of this user, its notes go into the result / tool guidance.

const desktopExperienceEnv = "MACLAW_DESKTOP_EXPERIENCE"

const (
	desktopExperienceMaxSites    = 40
	desktopExperienceMaxPerKind  = 6
	desktopExperienceMaxFileSize = 32 << 10
)

// desktopExperienceRoot overrides the store directory in tests.
var desktopExperienceRoot = ""

var desktopExperienceMu sync.Mutex

type desktopSiteNote struct {
	Note  string `json:"note"`
	Count int    `json:"count"`
	Last  int64  `json:"last"`
}

type desktopSiteExperience struct {
	Worked []desktopSiteNote `json:"worked,omitempty"`
	Avoid  []desktopSiteNote `json:"avoid,omitempty"`
	Seen   int64             `json:"seen"`
}

type desktopExperienceFile struct {
	LastSite string                            `json:"last_site,omitempty"`
	Sites    map[string]*desktopSiteExperience `json:"sites"`
	Recipes  []desktopRecipe                   `json:"recipes,omitempty"`
}

func desktopExperienceEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(desktopExperienceEnv))) {
	case "0", "off", "false", "no":
		return false
	}
	return true
}

func desktopExperiencePath(scope agentruntime.Scope) string {
	root := desktopExperienceRoot
	if root == "" {
		root = filepath.Join(corelib.MaclawDataDir(), "desktop-site-experience")
	}
	sum := sha256.Sum256([]byte(scope.TenantID + "\x00" + scope.UserID))
	return filepath.Join(root, hex.EncodeToString(sum[:12])+".json")
}

func desktopExperienceLoad(path string) *desktopExperienceFile {
	f := &desktopExperienceFile{Sites: map[string]*desktopSiteExperience{}}
	raw, err := os.ReadFile(path)
	if err == nil && len(raw) <= desktopExperienceMaxFileSize*2 {
		_ = json.Unmarshal(raw, f)
	}
	if f.Sites == nil {
		f.Sites = map[string]*desktopSiteExperience{}
	}
	return f
}

func desktopExperienceSave(path string, f *desktopExperienceFile) {
	// Oldest sites go first until the file fits.
	for {
		raw, _ := json.Marshal(f)
		if len(raw) <= desktopExperienceMaxFileSize && len(f.Sites) <= desktopExperienceMaxSites {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return
			}
			tmp := path + ".tmp"
			if os.WriteFile(tmp, raw, 0o600) == nil {
				_ = os.Rename(tmp, path)
			}
			return
		}
		oldest, at := "", int64(1<<62)
		for site, e := range f.Sites {
			if e.Seen < at {
				oldest, at = site, e.Seen
			}
		}
		if oldest == "" {
			return
		}
		delete(f.Sites, oldest)
	}
}

func desktopAddNote(list []desktopSiteNote, note string, now int64) []desktopSiteNote {
	for i := range list {
		if list[i].Note == note {
			list[i].Count++
			list[i].Last = now
			return list
		}
	}
	list = append(list, desktopSiteNote{Note: note, Count: 1, Last: now})
	sort.SliceStable(list, func(i, j int) bool { return list[i].Last > list[j].Last })
	if len(list) > desktopExperienceMaxPerKind {
		list = list[:desktopExperienceMaxPerKind]
	}
	return list
}

// desktopExperienceOutcome is the validated lesson of one step, if any:
// worked=true for a method whose success was verified, false for a
// classified failure. Success needs a witness: text entry gets one from the
// read-back marker, a deterministic action gets one from its own verified
// result — without both, the store can only fill with avoid notes.
func desktopExperienceOutcome(action, intent, out string, err error) (note string, worked bool, ok bool) {
	if err == nil {
		if strings.Contains(out, desktopAppliedMarker) {
			return fmt.Sprintf("%s entered text and it was verified by read-back", desktopIntentLabel(intent)), true, true
		}
		if n, yes := desktopDeterministicWorkedNote(action, out); yes {
			return n, true, true
		}
	}
	// A no-error result can still be a classified failure: the not-applied
	// advice and the login-wall marker live in the output text.
	if class := desktopErrorClass(out, err); class != "" {
		if class == "infra_timeout" {
			return "", false, false // the infrastructure failed, not the method
		}
		note := fmt.Sprintf("%s failed with %s", desktopIntentLabel(intent), class)
		if intent == "script" {
			// "Do not script" alone sends the model to the next bad idea;
			// the lesson names the way out that deterministic actions give.
			note += "; a hand-written page script is the last resort — prefer the dedicated action for the page type (search/list: shop_pick, product: shop_buy, editor: publish) or click with ref/text"
		}
		return note, false, true
	}
	return "", false, false
}

// desktopDeterministicWorkedNote is the success lesson a dedicated action
// leaves: its result is verified by what the action itself read back or
// navigated to, so the store learns what worked, not only what failed.
func desktopDeterministicWorkedNote(action, out string) (string, bool) {
	switch action {
	case "shop_pick":
		if strings.Contains(out, "selected product") {
			return "shop_pick chose the product card and opened the product page", true
		}
	case "shop_checkout":
		if strings.Contains(out, "clicked:") || strings.Contains(out, "order/payment review page") {
			return "shop_checkout reached the order review page", true
		}
	case "shop_submit":
		if strings.Contains(out, "clicked:") {
			return "shop_submit clicked the final order submit control after confirmation", true
		}
	case "shop_buy":
		if strings.Contains(out, "clicked:") {
			return "shop_buy clicked the product buy bar", true
		}
	}
	return "", false
}

func desktopIntentLabel(intent string) string {
	switch intent {
	case "type":
		return "browser type (DOM ref)"
	case "script":
		return "page script DOM write"
	case "app_run:text_input", "computer:text_input":
		return "real keyboard/clipboard input (" + strings.SplitN(intent, ":", 2)[0] + ")"
	}
	return intent
}

// desktopExperienceRecord stores the lesson of one step for the site.
func desktopExperienceRecord(scope agentruntime.Scope, site, action string, args map[string]any, out string, err error) {
	if !desktopExperienceEnabled() || site == "" || desktopRepeatExempt[action] {
		return
	}
	note, worked, ok := desktopExperienceOutcome(action, desktopIntentClass(action, args), out, err)
	if !ok {
		return
	}
	desktopExperienceMu.Lock()
	defer desktopExperienceMu.Unlock()
	path := desktopExperiencePath(scope)
	f := desktopExperienceLoad(path)
	e := f.Sites[site]
	if e == nil {
		e = &desktopSiteExperience{}
		f.Sites[site] = e
	}
	now := time.Now().Unix()
	e.Seen = now
	if worked {
		e.Worked = desktopAddNote(e.Worked, note, now)
	} else {
		e.Avoid = desktopAddNote(e.Avoid, note, now)
	}
	f.LastSite = site
	desktopExperienceSave(path, f)
	log.Printf("[desktop-experience] write site=%s worked=%t note=%q", site, worked, note)
	kind := "avoid"
	if worked {
		kind = "worked"
	}
	desktopEmit(scope, desktopEvent{Event: "experience_write", Site: site, Action: action, Result: kind, Reason: desktopStepClip(note, 160)})
}

// desktopExperienceNoteSite remembers the last site this user worked on.
func desktopExperienceNoteSite(scope agentruntime.Scope, site string) {
	if !desktopExperienceEnabled() || site == "" {
		return
	}
	desktopExperienceMu.Lock()
	defer desktopExperienceMu.Unlock()
	path := desktopExperiencePath(scope)
	f := desktopExperienceLoad(path)
	if f.LastSite == site {
		return
	}
	if _, known := f.Sites[site]; !known {
		// Only sites with lessons are kept; the last-site pointer alone is
		// not worth a write.
		return
	}
	f.LastSite = site
	desktopExperienceSave(path, f)
}

// desktopExperienceText is the guidance for site ("" = this user's last
// site), or "" when nothing is known. Seeded site playbooks (site profile playbooks)
// come first, then notes learned from verified runs. Every hit is logged and
// written to the run event stream as experience_hit.
func desktopExperienceText(scope agentruntime.Scope, site string) string {
	if !desktopExperienceEnabled() {
		return ""
	}
	desktopExperienceMu.Lock()
	f := desktopExperienceLoad(desktopExperiencePath(scope))
	desktopExperienceMu.Unlock()
	if site == "" {
		site = f.LastSite
	}
	seed := desktopSeedNotesFor(site)
	e := f.Sites[site]
	learned := e != nil && len(e.Worked)+len(e.Avoid) > 0
	var b strings.Builder
	// Generic batch default for every site (Zhihu is only a validation scenario).
	fmt.Fprintf(&b, "Browser default on every site: observe once (one probe), then ONE action=batch whose plan is the rest of the form/flow, then one read-back; do not click/type step by step. ")
	if len(seed) > 0 {
		fmt.Fprintf(&b, "Site playbook for %s:", site)
		for _, n := range seed {
			fmt.Fprintf(&b, " %s;", n)
		}
		b.WriteString(" ")
	}
	if learned {
		fmt.Fprintf(&b, "Experience on %s from earlier verified runs:", site)
		for _, n := range e.Worked {
			fmt.Fprintf(&b, " worked: %s (x%d);", n.Note, n.Count)
		}
		for _, n := range e.Avoid {
			fmt.Fprintf(&b, " avoid: %s (x%d);", n.Note, n.Count)
		}
	}
	source := "batch-default"
	switch {
	case len(seed) > 0 && learned:
		source = "seed+learned"
	case len(seed) > 0:
		source = "seed"
	case learned:
		source = "learned"
	}
	nLearned := 0
	if learned {
		nLearned = len(e.Worked) + len(e.Avoid)
	}
	log.Printf("[desktop-experience] hit site=%s source=%s seed=%d learned=%d", site, source, len(seed), nLearned)
	desktopEmit(scope, desktopEvent{Event: "experience_hit", Site: site, Result: source, Reason: fmt.Sprintf("seed=%d learned=%d", len(seed), nLearned)})
	return strings.TrimSuffix(strings.TrimSpace(b.String()), ";") + ". "
}

// desktopSeedNotesOff turns the profile playbooks off (tests of learned notes).
var desktopSeedNotesOff bool

// desktopSeedNotesFor is the site profile's playbook for a host (profiles
// are data in corelib/browser/siteprofiles; subdomains match by suffix).
func desktopSeedNotesFor(site string) []string {
	site = strings.ToLower(strings.TrimSpace(site))
	if site == "" || desktopSeedNotesOff {
		return nil
	}
	if p := browser.ProfileForURL("https://" + site + "/"); p != nil {
		return p.Playbook
	}
	return nil
}

// desktopActionSite is the host an action names before it runs. The step
// log uses it so the start line and the end line are the same site when
// the action itself carries the address.
func desktopActionSite(action string, args map[string]any) string {
	var raw string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "navigate":
		raw = desktopArg(args, "url")
	case "publish":
		raw = desktopArg(args, "editor_url")
	}
	return browser.HostOfURL(raw)
}

// desktopSiteOf is the host a step is about: a navigate's URL, else the
// attached page.
func desktopSiteOf(action string, args map[string]any, session *browser.BrowserAgentSession) string {
	if action == "navigate" {
		if h := browser.HostOfURL(desktopArg(args, "url")); h != "" {
			return h
		}
	}
	if session == nil || !desktopSessionConnected(session) {
		return ""
	}
	return session.PageHost()
}
