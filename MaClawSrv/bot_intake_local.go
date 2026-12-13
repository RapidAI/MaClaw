package main

// The local intake decision model.
//
// It answers the intake decision before the remote LLM does, in the same
// contract, so the rest of the path is unchanged and a sure local answer
// saves the 8s remote call.
//
// The model is a decision model, not a fixed classifier: the candidate set
// it chooses from is rebuilt from the state that is running, so the same
// words are a new order or a supplement depending on what is already going
// on. See corelib/intent/decision.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/agentservice"
	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
	"github.com/RapidAI/CodeClaw/corelib/intent/locall3"
)

// The modes, mirroring the local L3 head:
//   off    - the remote decision model decides everything (default until
//           the head is trusted);
//   shadow - the local model decides on paper: its verdict is logged next
//           to the remote one, and the remote one still decides;
//   on     - the local model decides when it is sure enough.
const (
	srvIntakeLocalOff    = "off"
	srvIntakeLocalShadow = "shadow"
	srvIntakeLocalOn     = "on"
)

// srvIntakeLocalModeEnv selects the mode.
const srvIntakeLocalModeEnv = "MACLAW_INTAKE_LOCAL_DECISION"

// srvIntakeLocalHeadName is the decision head file inside the model slot.
const srvIntakeLocalHeadName = "decision_head.json"

// srvLocalIntakeDecider runs the local decision head.
type srvLocalIntakeDecider struct {
	mu          sync.Mutex
	head        *decision.Model
	headErr     error
	headRead    bool
	headRetryAt time.Time
	cache       *decision.VectorCache
	logMu       sync.Mutex
	logFile     *os.File
}

func newSrvLocalIntakeDecider() *srvLocalIntakeDecider {
	return &srvLocalIntakeDecider{cache: decision.NewVectorCache(32)}
}

// srvIntakeLocalMode reads the mode from the environment.
func srvIntakeLocalMode() string {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(srvIntakeLocalModeEnv)))
	switch v {
	case srvIntakeLocalOff, srvIntakeLocalShadow, srvIntakeLocalOn:
		return v
	}
	// The head is a new component: it watches first.
	return srvIntakeLocalShadow
}

// loadHead loads the decision head once it is present on disk, retrying at
// most once per minute while missing so a lazily installed head takes effect
// without restarting MaClawSrv.
func (d *srvLocalIntakeDecider) loadHead() *decision.Model {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.headRead && (d.head != nil || time.Now().Before(d.headRetryAt)) {
		return d.head
	}
	d.headRead = true
	dir := locall3.DefaultHeadDir(embedding.DefaultModelsDir())
	path := filepath.Join(dir, srvIntakeLocalHeadName)
	m, err := decision.LoadModel(path)
	if err != nil {
		d.headErr = err
		d.head = nil
		d.headRetryAt = time.Now().Add(time.Minute)
		return nil
	}
	d.headErr = nil
	d.head = m
	return m
}

// DecideIntake answers the intake decision locally.
func (d *srvLocalIntakeDecider) DecideIntake(ctx context.Context, p agentservice.Principal, in agentservice.BotIntakeInput, content string, running []agentservice.BotIntakeRun) (string, bool) {
	mode := srvIntakeLocalMode()
	if mode == srvIntakeLocalOff {
		return "", false
	}
	m := d.loadHead()
	if m == nil {
		return "", false
	}
	emb := srvCurrentIntentEmbedder()
	if emb == nil {
		return "", false
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return "", false
	}

	// the state: the running tasks and the turn the person came from
	tasks := make([]decision.Task, 0, len(running))
	for _, r := range running {
		id := strings.TrimSpace(r.RunID)
		if id == "" {
			continue
		}
		tasks = append(tasks, decision.Task{ID: id, Text: strings.TrimSpace(r.Task)})
	}

	u, err := embedding.EmbedAs(emb, content, embedding.RoleClassification)
	if err != nil || len(u) == 0 {
		return "", false
	}

	vecs := make([]decision.TaskVector, 0, len(tasks))
	for _, t := range tasks {
		cacheKey := t.ID + "\x00" + t.Text
		v, ok := d.cache.Get(cacheKey)
		if !ok {
			v, err = embedding.EmbedAs(emb, t.Text, embedding.RoleNone)
			if err != nil || len(v) == 0 {
				continue
			}
			d.cache.Put(cacheKey, v)
		}
		vecs = append(vecs, decision.TaskVector{Task: t, Vec: v})
	}

	var prev []float32
	if line := srvLastEarlierUserLine(in.Earlier); line != "" {
		prev, _ = embedding.EmbedAs(emb, line, embedding.RoleNone)
	}

	v, err := m.Decide(u, decision.State{Tasks: tasks, PrevText: prevLine(in.Earlier)}, vecs, prev)
	if err != nil {
		return "", false
	}
	raw := srvIntakeAnswerFromVerdict(v, content, running)
	if raw == "" {
		// the model picked a decision the runtime cannot act on
		d.record(p, content, v, "no_action")
		return "", false
	}
	if mode == srvIntakeLocalShadow {
		d.record(p, content, v, raw)
		return "", false
	}
	d.record(p, content, v, raw)
	return raw, true
}

// prevLine is the last earlier line, used for the state description.
func prevLine(earlier []string) string {
	return srvLastEarlierUserLine(earlier)
}

// srvLastEarlierUserLine returns the last earlier user message. Hub formats
// journal turns as "用户: ..." and "助手: ..." (or English role prefixes), so
// bot replies are skipped and the user role prefix is stripped before embedding.
func srvLastEarlierUserLine(earlier []string) string {
	for i := len(earlier) - 1; i >= 0; i-- {
		line := strings.TrimSpace(earlier[i])
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(line, "助手:") || strings.HasPrefix(line, "助手：") ||
			strings.HasPrefix(lower, "assistant:") || strings.HasPrefix(lower, "bot:") {
			continue
		}
		for _, prefix := range []string{"用户:", "用户：", "user:", "User:"} {
			if strings.HasPrefix(line, prefix) {
				line = strings.TrimSpace(strings.TrimPrefix(line, prefix))
				break
			}
		}
		if line != "" {
			return line
		}
	}
	return ""
}

// srvIntakeAnswerFromVerdict turns a decision into the intake contract.
//
// An empty string means the verdict cannot be acted on safely (undecided,
// control verbs that need stop vs pause vs continue disambiguation, or a
// supplement/change naming no run). The remote model decides then.
func srvIntakeAnswerFromVerdict(v decision.Verdict, content string, running []agentservice.BotIntakeRun) string {
	if v.Undecided {
		return ""
	}
	run := 0
	if targetID := strings.TrimSpace(v.TaskID); targetID != "" {
		for i, r := range running {
			if strings.TrimSpace(r.RunID) == targetID {
				run = i + 1
				break
			}
		}
	}
	kind := "new"
	pace := "direct"
	switch v.Action {
	case decision.ActionChat:
		kind = "reply"
		pace = "reply"
	case decision.ActionNew:
		kind = "new"
	case decision.ActionStatus:
		kind = "status"
		pace = "status"
	case decision.ActionSupplement:
		kind = "supplement"
	case decision.ActionChange:
		kind = "change"
	case decision.ActionControl:
		// ActionControl aggregates stop, pause, and continue; mapping it to a
		// single kind locally would turn stop/pause into continue. Escalate to
		// the remote decision model to disambiguate the exact control action.
		return ""
	default:
		return ""
	}
	if kind == "supplement" || kind == "change" || kind == "continue" {
		if run == 0 {
			// nothing to steer: the remote model decides
			return ""
		}
	}
	ans := map[string]any{"kind": kind, "pace": pace, "phase": "execute"}
	if run > 0 {
		ans["run"] = run
	}
	if kind == "new" || kind == "supplement" || kind == "change" {
		ans["instruction"] = content
	}
	b, err := json.Marshal(ans)
	if err != nil {
		return ""
	}
	return string(b)
}

// record writes one shadow line: what the local model decided, how sure it
// was, and what it would have done.
func (d *srvLocalIntakeDecider) record(p agentservice.Principal, content string, v decision.Verdict, action string) {
	path := os.Getenv("MACLAW_INTAKE_LOCAL_LOG")
	if path == "" {
		return
	}
	d.logMu.Lock()
	defer d.logMu.Unlock()
	if d.logFile == nil {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return
		}
		d.logFile = f
	}
	rec := map[string]any{
		"ts":     time.Now().Format(time.RFC3339Nano),
		"tenant": p.TenantID,
		"user":   p.UserID,
		"action": v.Action,
		"task":   v.TaskID,
		"conf":   v.Conf,
		"undecided": v.Undecided,
		"answer": action,
		"text":   content,
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_, _ = d.logFile.Write(append(b, '\n'))
}

// srvCurrentIntentEmbedder returns the embedder the process already holds.
//
// The model is 639 MB, so the server must not load a second copy: it uses
// the one the dynamic intent classifier attaches when the model is ready.
func srvCurrentIntentEmbedder() embedding.Embedder {
	c := srvDynamicIntentClassifier
	if c == nil {
		return nil
	}
	c.embedderMu.Lock()
	defer c.embedderMu.Unlock()
	return c.embedder
}

// srvLocalIntakeDeciderEnabled reports whether a local decision head is
// installed at all. The server logs it at startup so an operator can see
// whether the local model is in the path.
func srvLocalIntakeDeciderEnabled() bool {
	d := newSrvLocalIntakeDecider()
	if d.loadHead() == nil {
		return false
	}
	return true
}

var _ = fmt.Sprintf
