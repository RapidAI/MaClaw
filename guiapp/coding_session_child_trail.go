package guiapp

import (
	"sort"
	"strings"
	"sync"
)

// The workbench subagent chip enumerates this session's admitted read-only
// children through the durable runtime ledger. The ledger deliberately keeps
// only bounded summaries and evidence digests ("transcripts, command
// arguments and raw tool output stay with the host"), so the per-child step
// and file detail the chip's expanded row shows has to come from the child's
// own live callback audit. This file is that in-memory bridge: the child run
// registers its callbacks under the ledger child task id, the binding reads
// a snapshot while the child runs or after it finished, and the entry is
// dropped when the run scope releases it (a restart therefore falls back to
// the durable summary-only row, like the chip already renders).

// codingSessionChildStep is one compact trail entry in execution order.
// Kind is the display vocabulary of the chip row: search (ripgrep/glob/web),
// command (bash), edit and create (file writes).
type codingSessionChildStep struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	OK    bool   `json:"ok"`
	Seq   uint64 `json:"seq,omitempty"`
}

// codingSessionChildTrail is the per-child detail snapshot. Counts are the
// full totals while the lists are display-capped, so the chip can say
// "已搜索 12 次" next to the latest 12 entries.
type codingSessionChildTrail struct {
	Steps         []codingSessionChildStep `json:"steps,omitempty"`
	FilesRead     []string                 `json:"files_read,omitempty"`
	FilesModified []string                 `json:"files_modified,omitempty"`
	FilesCreated  []string                 `json:"files_created,omitempty"`
	SearchCount   int                      `json:"search_count,omitempty"`
	CommandCount  int                      `json:"command_count,omitempty"`
	ReadCount     int                      `json:"read_count,omitempty"`
}

const (
	codingChildTrailStepsMax = 12
	codingChildTrailFilesMax = 24
	// done keeps recently finished children so a completed row keeps its
	// expanded detail until the process ends; a hard cap bounds memory.
	codingChildTrailDoneCap = 64
)

var guiCodingChildTrails = struct {
	mu        sync.Mutex
	live      map[string]*codingSubAgentCallbacks
	done      map[string]codingSessionChildTrail
	doneOrder []string
}{
	live: map[string]*codingSubAgentCallbacks{},
	done: map[string]codingSessionChildTrail{},
}

// registerCodingChildTrail attaches a running ledger child's callbacks so the
// binding can read its audit live. Non-ledger runs (parent roots, synchronous
// nested workers) never set ledgerChildID and never register.
func registerCodingChildTrail(childTaskID string, cb *codingSubAgentCallbacks) {
	childTaskID = strings.TrimSpace(childTaskID)
	if childTaskID == "" || cb == nil {
		return
	}
	guiCodingChildTrails.mu.Lock()
	defer guiCodingChildTrails.mu.Unlock()
	guiCodingChildTrails.live[childTaskID] = cb
}

// releaseCodingChildTrail moves a finished run's live entry to a capped done
// snapshot. Safe to call for an id that never registered.
func releaseCodingChildTrail(childTaskID string) {
	childTaskID = strings.TrimSpace(childTaskID)
	if childTaskID == "" {
		return
	}
	guiCodingChildTrails.mu.Lock()
	defer guiCodingChildTrails.mu.Unlock()
	cb, ok := guiCodingChildTrails.live[childTaskID]
	if !ok {
		return
	}
	delete(guiCodingChildTrails.live, childTaskID)
	guiCodingChildTrails.done[childTaskID] = snapshotCodingChildTrail(cb)
	guiCodingChildTrails.doneOrder = append(guiCodingChildTrails.doneOrder, childTaskID)
	for len(guiCodingChildTrails.doneOrder) > codingChildTrailDoneCap {
		evict := guiCodingChildTrails.doneOrder[0]
		guiCodingChildTrails.doneOrder = guiCodingChildTrails.doneOrder[1:]
		delete(guiCodingChildTrails.done, evict)
	}
}

// codingChildTrailFor returns the current trail: the live audit of a running
// child, else the snapshot a finished run left behind.
func codingChildTrailFor(childTaskID string) (codingSessionChildTrail, bool) {
	childTaskID = strings.TrimSpace(childTaskID)
	if childTaskID == "" {
		return codingSessionChildTrail{}, false
	}
	guiCodingChildTrails.mu.Lock()
	defer guiCodingChildTrails.mu.Unlock()
	if cb, ok := guiCodingChildTrails.live[childTaskID]; ok {
		return snapshotCodingChildTrail(cb), true
	}
	trail, ok := guiCodingChildTrails.done[childTaskID]
	return trail, ok
}

// snapshotCodingChildTrail folds the callbacks' audit into the chip's display
// shape. Steps merge searches and commands in execution order (seq); edits
// surface through the file lists because file sets carry no per-write order.
func snapshotCodingChildTrail(cb *codingSubAgentCallbacks) codingSessionChildTrail {
	if cb == nil {
		return codingSessionChildTrail{}
	}
	audit := collectSubAgentAudit(cb)
	trail := codingSessionChildTrail{
		FilesRead:     limitSubAgentStringSlice(audit.AllFilesRead, codingChildTrailFilesMax),
		FilesModified: limitSubAgentStringSlice(audit.AllFilesModified, codingChildTrailFilesMax),
		FilesCreated:  limitSubAgentStringSlice(audit.AllFilesCreated, codingChildTrailFilesMax),
		SearchCount:   len(audit.AllSearchesRun),
		CommandCount:  len(audit.AllCommandsRun),
		ReadCount:     len(audit.AllFilesRead),
	}
	steps := make([]codingSessionChildStep, 0, len(audit.AllSearchesRun)+len(audit.AllCommandsRun))
	for _, search := range audit.AllSearchesRun {
		label := strings.TrimSpace(search.Query)
		if label == "" {
			label = strings.TrimSpace(search.Tool)
		}
		steps = append(steps, codingSessionChildStep{
			Kind:  "search",
			Label: truncateRunesForSubAgent(label, 120),
			OK:    search.Succeeded,
			Seq:   search.seq,
		})
	}
	for _, command := range audit.AllCommandsRun {
		label := strings.TrimSpace(command.Command)
		if label == "" {
			label = strings.TrimSpace(command.Summary)
		}
		steps = append(steps, codingSessionChildStep{
			Kind:  "command",
			Label: truncateRunesForSubAgent(label, 120),
			OK:    command.Succeeded,
			Seq:   command.seq,
		})
	}
	if len(steps) > 1 {
		sort.SliceStable(steps, func(left, right int) bool {
			return steps[left].Seq < steps[right].Seq
		})
	}
	if len(steps) > codingChildTrailStepsMax {
		steps = steps[len(steps)-codingChildTrailStepsMax:]
	}
	trail.Steps = steps
	return trail
}
