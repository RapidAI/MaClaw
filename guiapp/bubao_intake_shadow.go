package guiapp

// bubao_intake_shadow.go — shadow-mode intake decision-head recording for the
// Bubao workbench.
//
// The workbench classifies each host line in the frontend (bubaoSteward.ts
// planStewardTurn) and completes many status turns locally. That decision is
// made before any router runs, so this is where the local head should watch if
// it is to take over one day. The frontend hands over the exact state the
// person saw (running board rows, previous user line) and the steward kind the
// existing path actually produced; the head runs in the same bounded shadow
// worker as the desktop-bot relay and never changes a plan, a reply, or a
// route.
//
// Records use source "gui-bubao" so pairing and analysis can separate this
// surface from the desktop-bot relay ("gui") and the AI assistant
// ("gui-agent"). Raw text stays in the local shadow log file only.

import (
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/intent/decision"
)

const (
	bubaoIntakeShadowSource = "gui-bubao"
	bubaoIntakeShadowBotID  = "bubao-workbench"
)

// BubaoIntakeShadowTask is one running board row as the head should see it.
type BubaoIntakeShadowTask struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// BubaoIntakeShadowRequest is one completed workbench turn. It is a Wails
// binding argument; all fields are optional so a partial/old caller is safe.
type BubaoIntakeShadowRequest struct {
	RequestID string                  `json:"request_id"`
	Text      string                  `json:"text"`
	Prev      string                  `json:"prev"`
	Kind      string                  `json:"kind"`
	Phase     string                  `json:"phase"`
	TargetID  string                  `json:"target_id"`
	Tasks     []BubaoIntakeShadowTask `json:"tasks"`
}

// bubaoIntakeShadowOutcomeKind maps a steward plan kind onto the intake label
// space shared with MaClawSrv (new/status/supplement/change, plus the control
// kinds stop/pause/continue). Kinds outside that taxonomy stay unmapped: the
// raw steward kind is still written as external_kind, and the corpus builder
// skips unknown outcome kinds instead of training on a guessed label.
func bubaoIntakeShadowOutcomeKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case "create_task", "schedule", "manage_local", "manage_cloud", "manage_mbot":
		return "new"
	case "status_query", "status_census", "status_list":
		return "status"
	case "pause":
		return "pause"
	case "resume":
		return "continue"
	case "delete":
		return "stop"
	case "command":
		return "supplement"
	case "improve":
		return "change"
	default:
		return ""
	}
}

// BubaoRecordIntakeShadow records one workbench turn in shadow mode (Wails
// binding). It returns immediately: the head runs on a background worker, and
// the call never alters the turn's plan or reply.
func (a *App) BubaoRecordIntakeShadow(req BubaoIntakeShadowRequest) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return
	}
	running := make([]decision.Task, 0, len(req.Tasks))
	for _, t := range req.Tasks {
		id := strings.TrimSpace(t.ID)
		txt := strings.TrimSpace(t.Text)
		if id == "" || txt == "" {
			continue
		}
		running = append(running, decision.Task{ID: id, Text: txt})
	}
	kind := strings.TrimSpace(req.Kind)
	a.guiIntakeShadowRecordExternal(guiIntakeShadowExternal{
		source:       bubaoIntakeShadowSource,
		botID:        bubaoIntakeShadowBotID,
		requestID:    strings.TrimSpace(req.RequestID),
		text:         text,
		prev:         strings.TrimSpace(req.Prev),
		phase:        strings.TrimSpace(req.Phase),
		running:      running,
		outcomeKind:  bubaoIntakeShadowOutcomeKind(kind),
		externalKind: kind,
		runID:        strings.TrimSpace(req.TargetID),
	})
}
