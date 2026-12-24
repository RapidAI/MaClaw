package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentruntime"
	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/browser"
	"github.com/RapidAI/CodeClaw/corelib/desktop"
)

// desktopTaskSpec is what a run's request asks for, read once from the
// request and kept per run: the target site's editor, where a new post is
// listed, how a published post is edited, and the papers to avoid. The
// publish action takes its targets from here instead of the model having to
// find the editor (XHS-30 called publish on the previous run's Zhihu post).
type desktopTaskSpec struct {
	Site      string
	EditorURL string
	VerifyURL string
	EditURL   string
	Profile   *browser.SiteProfile
	// RequireImages: the person asked for a 图文/配图 post, so a publish
	// call without picture files is incomplete before it even starts.
	RequireImages bool
	// Sites: every site the request names, in the order it names them. A
	// run asked to post to several sites goes through them one by one: the
	// fields above are the site being worked on (desktopTaskSpecFor).
	Sites []*browser.SiteProfile
	Avoid map[string]bool
}

func (s desktopTaskSpec) withSite(p *browser.SiteProfile) desktopTaskSpec {
	if p != nil {
		s.Site, s.EditorURL, s.VerifyURL, s.EditURL, s.Profile = p.ID, p.EditorURL, p.VerifyURL, p.EditURL, p
	}
	return s
}

// site returns the requested site with this profile id (nil: not asked).
func (s desktopTaskSpec) site(id string) *browser.SiteProfile {
	for _, p := range s.Sites {
		if p != nil && p.ID == id {
			return p
		}
	}
	return nil
}

var desktopImagePostAskRe = regexp.MustCompile(`(?i)图文|配图|图片|带图|image post|with images?|pictures?`)

func desktopTaskSpecOf(request string) desktopTaskSpec {
	s := desktopTaskSpec{Avoid: desktopAvoidIDs(request), RequireImages: desktopImagePostAskRe.MatchString(request)}
	if !desktopPublishAskRe.MatchString(request) {
		return s
	}
	// The target site's pages come from its loadable profile
	// (corelib/browser/siteprofiles); no profile leaves them empty and the
	// publish action runs on generic discovery.
	s.Sites = browser.ProfilesForRequest(request)
	if len(s.Sites) > 0 {
		return s.withSite(s.Sites[0])
	}
	return s.withSite(browser.ProfileForRequest(request))
}

var desktopTaskSpecs sync.Map // run id -> desktopTaskSpec

const desktopSessionTaskSpecTTL = 3 * time.Hour

type desktopSessionTaskSpecEntry struct {
	Request string    `json:"request"`
	SavedAt time.Time `json:"saved_at"`
}

var (
	desktopSessionTaskSpecMu sync.Mutex
	desktopSessionTaskSpecs  = map[string]desktopSessionTaskSpecEntry{} // session key -> active publish request
	desktopRunTaskSpecKeys   = map[string]string{}                      // run id -> session key
)

var desktopContinuationReplyRe = regexp.MustCompile(`(?i)^\s*(继续|接着做|接着|重试|再试|再试一次|再来一次|重新试|继续发布|继续发|好了|弄好了|搞定了|登录好了|已完成|已登录|continue|retry|resume|go ahead|go on|proceed|done)[!！。.,，?\s]*$`)

func desktopSessionTaskSpecKey(request agentruntime.TurnRequest) string {
	meta := desktopMessageMeta(request)
	bot := ""
	if meta != nil {
		bot = strings.TrimSpace(meta["bot_id"])
	}
	sess := strings.TrimSpace(request.Scope.SessionID)
	if bot == "" && sess == "" {
		return ""
	}
	return request.Scope.TenantID + "\x00" + request.Scope.UserID + "\x00" + bot + "\x00" + sess
}

func desktopSessionTaskSpecPath(dataDir, key string) string {
	dir := strings.TrimSpace(dataDir)
	if dir == "" {
		dir = strings.TrimSpace(os.Getenv("MACLAW_SRV_DATA_DIR"))
	}
	if dir == "" && !testing.Testing() {
		dir = filepath.Join(os.TempDir(), "maclawsrv-desktop-state")
	}
	if dir == "" || strings.TrimSpace(key) == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, "desktop-task-specs", hex.EncodeToString(sum[:16])+".json")
}

func desktopSaveSessionTaskSpec(dataDir, key, reqText string, now time.Time) {
	if key == "" || strings.TrimSpace(reqText) == "" {
		return
	}
	desktopSessionTaskSpecMu.Lock()
	desktopSessionTaskSpecs[key] = desktopSessionTaskSpecEntry{Request: reqText, SavedAt: now}
	desktopSessionTaskSpecMu.Unlock()
	path := desktopSessionTaskSpecPath(dataDir, key)
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	raw, err := json.Marshal(desktopSessionTaskSpecEntry{Request: reqText, SavedAt: now})
	if err != nil {
		return
	}
	_ = os.WriteFile(path, raw, 0o600)
}

func desktopLoadSessionTaskSpec(dataDir, key string, now time.Time) string {
	if key == "" {
		return ""
	}
	desktopSessionTaskSpecMu.Lock()
	if ent, ok := desktopSessionTaskSpecs[key]; ok {
		if now.Sub(ent.SavedAt) < desktopSessionTaskSpecTTL && strings.TrimSpace(ent.Request) != "" {
			desktopSessionTaskSpecMu.Unlock()
			return ent.Request
		}
		delete(desktopSessionTaskSpecs, key)
	}
	desktopSessionTaskSpecMu.Unlock()
	path := desktopSessionTaskSpecPath(dataDir, key)
	if path == "" {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var ent desktopSessionTaskSpecEntry
	if err := json.Unmarshal(raw, &ent); err != nil || ent.SavedAt.IsZero() || strings.TrimSpace(ent.Request) == "" {
		return ""
	}
	if now.Sub(ent.SavedAt) >= desktopSessionTaskSpecTTL {
		_ = os.Remove(path)
		return ""
	}
	desktopSessionTaskSpecMu.Lock()
	desktopSessionTaskSpecs[key] = ent
	desktopSessionTaskSpecMu.Unlock()
	return ent.Request
}

// desktopClearSessionTaskSpecByRun forgets the session's active multi-site
// publish spec once every site in that run has settled, so the next unrelated
// user request starts with a clean slate.
func desktopClearSessionTaskSpecByRun(runID string) {
	if strings.TrimSpace(runID) == "" {
		return
	}
	desktopSessionTaskSpecMu.Lock()
	key := desktopRunTaskSpecKeys[runID]
	delete(desktopRunTaskSpecKeys, runID)
	if key != "" {
		delete(desktopSessionTaskSpecs, key)
	}
	desktopSessionTaskSpecMu.Unlock()
	if key != "" {
		if path := desktopSessionTaskSpecPath("", key); path != "" {
			_ = os.Remove(path)
		}
	}
}

func desktopTurnIsTaskContinuation(request agentruntime.TurnRequest) bool {
	if desktopPersonConfirmedPublish(request) {
		return true
	}
	cur := strings.TrimSpace(desktopMessageText(request))
	if desktop.IsReturnControlMessage(cur) || desktopContinuationReplyRe.MatchString(cur) {
		return true
	}
	if strings.Contains(cur, "服务刚重启") {
		return true
	}
	if meta := desktopMessageMeta(request); meta != nil {
		if strings.TrimSpace(meta["bot_ask_id"]) != "" || strings.TrimSpace(meta["bot_ask_run"]) != "" || strings.TrimSpace(meta["task_request"]) != "" {
			return true
		}
	}
	switch input := request.Input.(type) {
	case agentservice.ExecuteRequest:
		if strings.TrimSpace(input.ResolvedUserContent) != "" && strings.TrimSpace(input.ResolvedUserContent) != strings.TrimSpace(input.RawUserContent) {
			return true
		}
	case *agentservice.ExecuteRequest:
		if input != nil && strings.TrimSpace(input.ResolvedUserContent) != "" && strings.TrimSpace(input.ResolvedUserContent) != strings.TrimSpace(input.RawUserContent) {
			return true
		}
	}
	return false
}

// desktopTaskSpecForTurn resolves the publish task request for this turn.
// When the current message names publish site(s), it is saved as the session's
// active publish spec (surviving follow-up turns and restarts). When a
// follow-up turn ("确认发布", "重试", "继续", takeover hand-back, or restart)
// omits the site names, it inherits the session's active publish spec so
// multi-site goal tracking, earlier-post seeding, and recovery lineage stay
// intact.
func desktopTaskSpecForTurn(request agentruntime.TurnRequest) string {
	key := desktopSessionTaskSpecKey(request)
	dataDir := desktopTurnDataDir(request)
	now := time.Now()
	for _, candidate := range []string{
		desktopMessageText(request),
		desktopTurnRawUserContent(request),
		func() string {
			if meta := desktopMessageMeta(request); meta != nil {
				return strings.TrimSpace(meta["task_request"])
			}
			return ""
		}(),
	} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if desktopTaskSpecOf(candidate).namesASite() {
			if key != "" {
				desktopSaveSessionTaskSpec(dataDir, key, candidate, now)
				if runID := strings.TrimSpace(request.Scope.RunID); runID != "" {
					desktopSessionTaskSpecMu.Lock()
					desktopRunTaskSpecKeys[runID] = key
					desktopSessionTaskSpecMu.Unlock()
				}
			}
			return candidate
		}
	}
	if key != "" && desktopTurnIsTaskContinuation(request) {
		if saved := desktopLoadSessionTaskSpec(dataDir, key, now); saved != "" {
			if runID := strings.TrimSpace(request.Scope.RunID); runID != "" {
				desktopSessionTaskSpecMu.Lock()
				desktopRunTaskSpecKeys[runID] = key
				desktopSessionTaskSpecMu.Unlock()
			}
			return saved
		}
	}
	return desktopMessageText(request)
}

// desktopNoteTaskSpec keeps the spec of a run's request (first one wins).
func (s desktopTaskSpec) namesASite() bool {
	return len(s.Sites) > 0 || s.Profile != nil
}

func desktopNoteTaskSpec(runID, request string) {
	if runID == "" || request == "" {
		return
	}
	spec := desktopTaskSpecOf(request)
	// A restart sentence ("服务刚重启，这项任务接着做。") names no site.
	// Storing it would lock the run to an empty list, so Zhihu and
	// Xiaohongshu disappear from the reply after a process restart.
	if !spec.namesASite() {
		return
	}
	desktopTaskSpecs.LoadOrStore(runID, spec)
}

func desktopTaskSpecBase(runID string) desktopTaskSpec {
	if v, ok := desktopTaskSpecs.Load(runID); ok {
		return v.(desktopTaskSpec)
	}
	return desktopTaskSpec{}
}

// desktopTaskSpecFor is the run's spec for the site it works on now: the
// current record's site while it is unsettled, else the first requested
// site without a settled record.
func desktopTaskSpecFor(runID string) desktopTaskSpec {
	s := desktopTaskSpecBase(runID)
	if len(s.Sites) < 2 {
		return s
	}
	if r, ok := desktopPublishRecordOf(runID); ok && !r.settled() {
		if p := s.site(r.Site); p != nil {
			return s.withSite(p)
		}
	}
	if pend := desktopTaskSitesPending(runID); len(pend) > 0 {
		return s.withSite(pend[0])
	}
	return s
}

// desktopTaskSitesPending: the requested sites (of a run naming two or
// more) that have no settled record yet, in request order.
func desktopTaskSitesPending(runID string) []*browser.SiteProfile {
	s := desktopTaskSpecBase(runID)
	if len(s.Sites) < 2 {
		return nil
	}
	settled := map[string]bool{}
	for _, r := range desktopPublishRunRecords(runID) {
		if r.settled() {
			settled[r.Site] = true
		}
	}
	var out []*browser.SiteProfile
	for _, p := range s.Sites {
		if !settled[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

// desktopSiteName is how the person names the site (its first request word).
func desktopSiteName(p *browser.SiteProfile) string {
	if p == nil {
		return ""
	}
	if len(p.RequestWords) > 0 && p.RequestWords[0] != "" {
		return p.RequestWords[0]
	}
	return p.ID
}
