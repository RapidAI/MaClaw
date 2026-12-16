package guiapp

// intake_decision_shadow.go — shadow-mode deployment of the local dynamic
// intake decision head inside the desktop app.
//
// The decision head (corelib/intent/decision, head kind
// "intent-decision-pointer") chooses among dynamically built candidates:
// chat / new / status / supplement:<task> / change:<task> / control:<task> /
// undecided. On the server it watches bot-intake decisions in shadow mode.
// Here it watches the same decisions made from the desktop app:
//
//   - local  record: the message, the GUI-visible running desktop runs, the
//                   previous user line read from the local transcript, and
//                   the head's verdict/confidence;
//   - remote record: the outcome the existing path actually produced (the
//                   intake kind Hub returned for this exact send).
//
// Both records carry request_id and content_sha1 so they can be paired by
// the existing shadow_to_corpus.py script, and the fields match the schema
// written by MaClawSrv/bot_intake_local.go. Raw text stays in the local log
// file only; it is never sent anywhere and never printed.
//
// Shadow mode never changes the request, its routing, or the returned reply:
// the head runs on a bounded background queue, after the network call has
// already returned, and every failure is swallowed. Off with
// MACLAW_INTAKE_LOCAL_DECISION=off; enabled by default (shadow) once the head
// file exists under <base>/models/intent_heads/decision_head.json.
//
// Environment (same names as MaClawSrv):
//
//	MACLAW_INTAKE_LOCAL_DECISION=off    disable (default: shadow)
//	MACLAW_INTAKE_LOCAL_LOG=<file>      override log path
//	                                    (default <base>/logs/intake_local_shadow.jsonl)

import (
	"crypto/sha1"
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

	"github.com/RapidAI/CodeClaw/corelib/embedding"
	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
	"github.com/RapidAI/CodeClaw/corelib/intent/locall3"
)

const (
	guiIntakeLocalModeEnv = "MACLAW_INTAKE_LOCAL_DECISION"
	guiIntakeLocalLogEnv  = "MACLAW_INTAKE_LOCAL_LOG"
	guiIntakeLocalHead    = "decision_head.json"
	guiIntakeShadowSource = "gui"
	guiIntakeShadowQueue  = 32
)

// guiIntakeShadowHeadPath returns the decision head path for this App.
// It prefers the same directory the local L3 runtime reads
// (embedding.DefaultModelsDir()/intent_heads), falling back to the App's
// own base directory; whichever exists wins.
var guiIntakeShadowHeadPath = func(a *App) string {
	var candidates []string
	if dir := locall3.DefaultHeadDir(embedding.DefaultModelsDir()); dir != "" {
		candidates = append(candidates, filepath.Join(dir, guiIntakeLocalHead))
	}
	if a != nil {
		if base := strings.TrimSpace(a.getMaclawBaseDir()); base != "" {
			if dir := locall3.DefaultHeadDir(filepath.Join(base, "models")); dir != "" {
				candidates = append(candidates, filepath.Join(dir, guiIntakeLocalHead))
			}
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if len(candidates) > 0 {
		return candidates[0]
	}
	return ""
}

var guiIntakeShadowLogPath = func(a *App) string {
	if p := strings.TrimSpace(os.Getenv(guiIntakeLocalLogEnv)); p != "" {
		return p
	}
	base := ""
	if a != nil {
		base = strings.TrimSpace(a.getMaclawBaseDir())
	}
	if base == "" {
		if dir := embedding.DefaultModelsDir(); dir != "" {
			base = filepath.Dir(dir)
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "logs", "intake_local_shadow.jsonl")
}

// guiIntakeShadowMode reports whether the shadow is active. Anything other
// than an explicit off value keeps the head watching: this process never lets
// the head decide.
func guiIntakeShadowMode() string {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(guiIntakeLocalModeEnv))) {
	case "off", "0", "false", "no", "disabled":
		return "off"
	default:
		return "shadow"
	}
}

type guiIntakeShadowOutcome struct {
	at           time.Time
	kind         string
	externalKind string
	runID        string
	pace         string
	phase        string
	spec         bool
	undecided    bool
	status       string
	accepted     bool
	queued       bool
	held         bool
}

type guiIntakeShadowSnap struct {
	at        time.Time
	source    string
	botID     string
	requestID string
	text      string
	phase     string
	askRun    string
	prev      string
	running   []decision.Task
	logPath   string
	model     *decision.Model
	embedder  embedding.Embedder
}

type guiIntakeShadowJob struct {
	snap guiIntakeShadowSnap
	out  guiIntakeShadowOutcome
}

type guiIntakeShadowState struct {
	mu          sync.Mutex
	head        *decision.Model
	headRead    bool
	headRetryAt time.Time
	cache       *decision.VectorCache

	startOnce sync.Once
	queue     chan guiIntakeShadowJob
	logMu     sync.Mutex
}

var guiIntakeShadow = newGUIIntakeShadowState()

func newGUIIntakeShadowState() *guiIntakeShadowState {
	return &guiIntakeShadowState{cache: decision.NewVectorCache(32)}
}

func (s *guiIntakeShadowState) loadHead(a *App) (*decision.Model, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.headRead && (s.head != nil || time.Now().Before(s.headRetryAt)) {
		return s.head, s.head != nil
	}
	s.headRead = true
	path := strings.TrimSpace(guiIntakeShadowHeadPath(a))
	if path == "" {
		s.head = nil
		s.headRetryAt = time.Now().Add(time.Minute)
		return nil, false
	}
	if _, err := os.Stat(path); err != nil {
		// No head installed yet: stay quiet and check again in a minute, so a
		// head dropped in later starts working without a restart.
		s.head = nil
		s.headRetryAt = time.Now().Add(time.Minute)
		return nil, false
	}
	m, err := decision.LoadModel(path)
	if err != nil {
		log.Printf("[intake-shadow] head not loaded: %v", err)
		s.head = nil
		s.headRetryAt = time.Now().Add(time.Minute)
		return nil, false
	}
	s.head = m
	log.Printf("[intake-shadow] decision head loaded: path=%s actions=%d tau=%.2f", path, len(m.Actions), m.Tau)
	return m, true
}

// guiIntakeShadowPrepare returns the model and shared embedder when shadow
// recording can run. It is a cheap, lock-bounded check on the message path.
func (a *App) guiIntakeShadowPrepare() (*decision.Model, embedding.Embedder) {
	if a == nil || guiIntakeShadowMode() == "off" {
		return nil, nil
	}
	emb := a.activeInterruptEmbedder()
	if emb == nil || embedding.IsNoop(emb) {
		return nil, nil
	}
	m, ok := guiIntakeShadow.loadHead(a)
	if !ok || m == nil {
		return nil, nil
	}
	return m, emb
}

// guiIntakeShadowCapture snapshots the state the head should see for one
// outgoing desktop-bot message. It returns nil when shadow is disabled,
// unavailable, or the turn is not an intake decision (button/action commands
// and explicit-new continuations take server paths that skip intake).
func (a *App) guiIntakeShadowCapture(botID, requestID, text, phase, action, continueSession, askRun string) (snap *guiIntakeShadowSnap) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[intake-shadow] capture failed: panic %v", r)
			snap = nil
		}
	}()
	botID = strings.TrimSpace(botID)
	text = strings.TrimSpace(text)
	if botID == "" || text == "" {
		return nil
	}
	if strings.TrimSpace(action) != "" {
		return nil
	}
	// Hub treats continue_session == bot id as an explicit new message and
	// skips intake entirely.
	if cs := strings.TrimSpace(continueSession); cs != "" && cs == botID {
		return nil
	}
	model, emb := a.guiIntakeShadowPrepare()
	if model == nil || emb == nil {
		return nil
	}
	logPath := strings.TrimSpace(guiIntakeShadowLogPath(a))
	if logPath == "" {
		return nil
	}
	running := guiIntakeShadowRunningTasks(botID, requestID)
	prev := guiIntakeShadowPrevText(a, botID, text)
	return &guiIntakeShadowSnap{
		at:        time.Now(),
		source:    guiIntakeShadowSource,
		botID:     botID,
		requestID: strings.TrimSpace(requestID),
		text:      text,
		phase:     strings.TrimSpace(phase),
		askRun:    strings.TrimSpace(askRun),
		prev:      prev,
		running:   running,
		logPath:   logPath,
		model:     model,
		embedder:  emb,
	}
}

// guiIntakeShadowRunningTasks snapshots the desktop runs the GUI knows are
// live for this bot. The current request is still registered in the map while
// it relays, so it is excluded; WaitingForUser runs are over and excluded as
// the server does.
func guiIntakeShadowRunningTasks(botID, requestID string) []decision.Task {
	botID = strings.TrimSpace(botID)
	requestID = strings.TrimSpace(requestID)
	type row struct {
		task    decision.Task
		started time.Time
	}
	activeDesktopRunsMu.Lock()
	rows := make([]row, 0, len(activeDesktopRuns))
	for _, run := range activeDesktopRuns {
		if run == nil || run.WaitingForUser {
			continue
		}
		if strings.TrimSpace(run.BotID) != botID {
			continue
		}
		if requestID != "" && strings.TrimSpace(run.RequestID) == requestID {
			continue
		}
		id := strings.TrimSpace(run.RunID)
		if id == "" {
			continue
		}
		rows = append(rows, row{
			task:    decision.Task{ID: id, Text: strings.TrimSpace(run.TaskText)},
			started: run.StartedAt,
		})
	}
	activeDesktopRunsMu.Unlock()
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].started.Equal(rows[j].started) {
			return rows[i].started.Before(rows[j].started)
		}
		return rows[i].task.ID < rows[j].task.ID
	})
	out := make([]decision.Task, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.task)
	}
	return out
}

type guiIntakeShadowTranscriptMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	Deleted   bool   `json:"deleted"`
	Retracted bool   `json:"retracted"`
}

func (a *App) guiIntakeShadowTranscriptMessages(botID string) ([]guiIntakeShadowTranscriptMessage, error) {
	desktopBotLocalStoreMu.Lock()
	defer desktopBotLocalStoreMu.Unlock()
	db, releaseDB, err := acquireDesktopBotLocalStoreDBLocked(a.desktopBotLocalStoreDBPath())
	if err != nil {
		return nil, err
	}
	defer releaseDB()
	var raw string
	if err := db.QueryRow("SELECT messages FROM bot_transcript WHERE bot_id = ? ORDER BY updated_at DESC LIMIT 1", strings.TrimSpace(botID)).Scan(&raw); err != nil {
		return nil, err
	}
	var msgs []guiIntakeShadowTranscriptMessage
	if err := json.Unmarshal([]byte(raw), &msgs); err != nil {
		return nil, err
	}
	return msgs, nil
}

// guiIntakeShadowPrevText returns the last user line before the current
// message from the durable local transcript. The transcript can already hold
// the current message (and its pending reply bubble), so the newest user line
// is skipped when it is the current text and the one before it is returned.
func guiIntakeShadowPrevText(a *App, botID, current string) string {
	if a == nil {
		return ""
	}
	msgs, err := a.guiIntakeShadowTranscriptMessages(botID)
	if err != nil {
		return ""
	}
	current = strings.TrimSpace(current)
	skippedCurrent := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Deleted || m.Retracted || strings.TrimSpace(m.Role) != "user" {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		if !skippedCurrent {
			if content == current {
				skippedCurrent = true
				continue
			}
			return content
		}
		return content
	}
	return ""
}

// guiIntakeShadowComplete enqueues the local verdict alongside the outcome
// Hub returned. The call is non-blocking; a full queue drops the sample
// rather than delaying the person's turn.
func (a *App) guiIntakeShadowComplete(snap *guiIntakeShadowSnap, out guiIntakeShadowOutcome) {
	if snap == nil {
		return
	}
	if out.at.IsZero() {
		out.at = time.Now()
	}
	guiIntakeShadow.enqueue(guiIntakeShadowJob{snap: *snap, out: out})
}

// guiIntakeShadowExternal is one turn from a GUI surface that is not the
// desktop-bot relay (the Bubao workbench and the AI assistant input area).
// The surface supplies the state the person saw (running tasks + previous
// line) and the outcome its existing path produced; the head only observes.
type guiIntakeShadowExternal struct {
	source       string
	botID        string
	requestID    string
	text         string
	prev         string
	phase        string
	running      []decision.Task
	outcomeKind  string
	externalKind string
	runID        string
	accepted     bool
	queued       bool
	held         bool
}

// guiIntakeShadowRecordExternal enqueues one local+outcome pair for a GUI
// surface. It never blocks or fails the caller: the head runs on the same
// bounded background worker as the desktop-bot shadow, and every failure is
// swallowed. source distinguishes surfaces in the log and in pairing
// (gui-bubao / gui-agent); the remaining fields keep the schema shared with
// MaClawSrv/bot_intake_local.go so the analysis scripts parse them unchanged.
func (a *App) guiIntakeShadowRecordExternal(in guiIntakeShadowExternal) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[intake-shadow] external record failed: panic %v", r)
		}
	}()
	if a == nil || guiIntakeShadowMode() == "off" {
		return
	}
	text := strings.TrimSpace(in.text)
	if text == "" {
		return
	}
	model, emb := a.guiIntakeShadowPrepare()
	if model == nil || emb == nil {
		return
	}
	logPath := strings.TrimSpace(guiIntakeShadowLogPath(a))
	if logPath == "" {
		return
	}
	source := strings.TrimSpace(in.source)
	if source == "" {
		source = guiIntakeShadowSource
	}
	botID := strings.TrimSpace(in.botID)
	if botID == "" {
		botID = source
	}
	requestID := strings.TrimSpace(in.requestID)
	if requestID == "" {
		requestID = fmt.Sprintf("%s-%d", botID, time.Now().UnixNano())
	}
	running := make([]decision.Task, 0, len(in.running))
	for _, t := range in.running {
		id := strings.TrimSpace(t.ID)
		txt := strings.TrimSpace(t.Text)
		if id == "" || txt == "" {
			continue
		}
		running = append(running, decision.Task{ID: id, Text: txt})
	}
	now := time.Now()
	snap := &guiIntakeShadowSnap{
		at:        now,
		source:    source,
		botID:     botID,
		requestID: requestID,
		text:      text,
		phase:     strings.TrimSpace(in.phase),
		prev:      strings.TrimSpace(in.prev),
		running:   running,
		logPath:   logPath,
		model:     model,
		embedder:  emb,
	}
	out := guiIntakeShadowOutcome{
		at:           now,
		kind:         strings.TrimSpace(in.outcomeKind),
		externalKind: strings.TrimSpace(in.externalKind),
		runID:        strings.TrimSpace(in.runID),
		phase:        strings.TrimSpace(in.phase),
		accepted:     in.accepted,
		queued:       in.queued,
		held:         in.held,
	}
	a.guiIntakeShadowComplete(snap, out)
}

func (s *guiIntakeShadowState) enqueue(job guiIntakeShadowJob) {
	s.ensureWorker()
	select {
	case s.queue <- job:
	default:
	}
}

func (s *guiIntakeShadowState) ensureWorker() {
	s.startOnce.Do(func() {
		s.queue = make(chan guiIntakeShadowJob, guiIntakeShadowQueue)
		go func() {
			for job := range s.queue {
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("[intake-shadow] job failed: panic %v", r)
						}
					}()
					s.process(job)
				}()
			}
		}()
	})
}

func guiIntakeContentHash(content string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(content)))
	return hex.EncodeToString(sum[:])
}

// guiIntakeAnswerFromVerdict mirrors MaClawSrv's local answer contract so the
// local record's answer field is parsed by the same analysis scripts.
func guiIntakeAnswerFromVerdict(v decision.Verdict, content string, running []decision.Task) string {
	if v.Undecided {
		return ""
	}
	run := 0
	if targetID := strings.TrimSpace(v.TaskID); targetID != "" {
		for i, t := range running {
			if strings.TrimSpace(t.ID) == targetID {
				run = i + 1
				break
			}
		}
	}
	kind, pace := "new", "direct"
	switch v.Action {
	case decision.ActionChat:
		kind, pace = "reply", "reply"
	case decision.ActionNew:
		kind = "new"
	case decision.ActionStatus:
		kind, pace = "status", "status"
	case decision.ActionSupplement:
		kind = "supplement"
	case decision.ActionChange:
		kind = "change"
	case decision.ActionControl:
		// stop/pause/continue need the remote disambiguation.
		return ""
	default:
		return ""
	}
	if (kind == "supplement" || kind == "change") && run == 0 {
		return ""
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

func (s *guiIntakeShadowState) process(job guiIntakeShadowJob) {
	snap := job.snap
	if snap.model == nil || snap.embedder == nil || strings.TrimSpace(snap.logPath) == "" || strings.TrimSpace(snap.text) == "" {
		return
	}
	u, err := embedding.EmbedAs(snap.embedder, snap.text, embedding.RoleClassification)
	if err != nil || len(u) == 0 || len(u) != snap.model.Dim {
		return
	}
	vecs := make([]decision.TaskVector, 0, len(snap.running))
	for _, t := range snap.running {
		key := t.ID + "\x00" + t.Text
		v, ok := s.cache.Get(key)
		if !ok {
			v, err = embedding.EmbedAs(snap.embedder, t.Text, embedding.RoleNone)
			if err != nil || len(v) == 0 || len(v) != len(u) {
				continue
			}
			s.cache.Put(key, v)
		}
		vecs = append(vecs, decision.TaskVector{Task: t, Vec: v})
	}
	var prevVec []float32
	if snap.prev != "" {
		prevVec, _ = embedding.EmbedAs(snap.embedder, snap.prev, embedding.RoleNone)
		if len(prevVec) != len(u) {
			prevVec = nil
		}
	}
	v, err := snap.model.Decide(u, decision.State{Tasks: snap.running, PrevText: snap.prev}, vecs, prevVec)
	if err != nil {
		return
	}
	answer := guiIntakeAnswerFromVerdict(v, snap.text, snap.running)
	if answer == "" {
		answer = "no_action"
	}
	running := make([]map[string]string, 0, len(snap.running))
	for _, t := range snap.running {
		running = append(running, map[string]string{"run_id": strings.TrimSpace(t.ID), "task": strings.TrimSpace(t.Text)})
	}
	contentHash := guiIntakeContentHash(snap.text)
	source := strings.TrimSpace(snap.source)
	if source == "" {
		source = guiIntakeShadowSource
	}
	local := map[string]any{
		"ts":           snap.at.Format(time.RFC3339Nano),
		"type":         "local",
		"source":       source,
		"tenant":       "",
		"user":         "",
		"bot_id":       snap.botID,
		"request_id":   snap.requestID,
		"content_sha1": contentHash,
		"content_len":  len(snap.text),
		"text":         snap.text,
		"lang":         "",
		"phase":        snap.phase,
		"no_desktop":   false,
		"ask_run":      snap.askRun,
		"opening":      len(snap.running) == 0,
		"prev":         snap.prev,
		"running":      running,
		"action":       v.Action,
		"task":         v.TaskID,
		"conf":         v.Conf,
		"undecided":    v.Undecided,
		"answer":       answer,
	}
	remote := map[string]any{
		"ts":           job.out.at.Format(time.RFC3339Nano),
		"type":         "remote",
		"source":       source,
		"tenant":       "",
		"user":         "",
		"bot_id":       snap.botID,
		"request_id":   snap.requestID,
		"content_sha1": contentHash,
		"content_len":  len(snap.text),
		"kind":         strings.TrimSpace(job.out.kind),
		"run_id":       strings.TrimSpace(job.out.runID),
		"pace":         strings.TrimSpace(job.out.pace),
		"phase":        strings.TrimSpace(job.out.phase),
		"spec":         job.out.spec,
		"undecided":    job.out.undecided,
		"accepted":     job.out.accepted,
		"queued":       job.out.queued,
		"held":         job.out.held,
		"status":       strings.TrimSpace(job.out.status),
	}
	if ext := strings.TrimSpace(job.out.externalKind); ext != "" {
		remote["external_kind"] = ext
	}
	s.appendRecords(snap.logPath, local, remote)
}

func (s *guiIntakeShadowState) appendRecords(path string, records ...map[string]any) {
	var buf []byte
	for _, rec := range records {
		line, err := json.Marshal(rec)
		if err != nil {
			continue
		}
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	if len(buf) == 0 {
		return
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(buf)
	_ = f.Close()
}
