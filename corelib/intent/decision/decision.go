// Package decision runs the local intake decision model.
//
// The model is NOT a fixed classifier. Its label set is rebuilt from the
// state that is running when the message arrives, so the same words can be
// a new order or a supplement depending on what is already going on.
//
//	candidates = [chat, new, status, undecided]
//	            + [supplement:<task>, change:<task>, control:<task> ...]
//
// This is the OpenJev-style "Choice" primitive: a dynamic candidate slice,
// a pointer over it, and an explicit abstention slot for the cases the
// model must not decide on its own.
//
// The utterance is embedded by the frozen Qwen3-Embedding-0.6B (the shared
// production embedder, RoleClassification). Every running task is embedded
// once with RoleNone and cached by the caller, so a decision costs one
// utterance embedding plus a matrix of slot scores.
package decision

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"sync"
)

// The actions the model can decide.
const (
	ActionChat       = "chat"
	ActionNew        = "new"
	ActionStatus     = "status"
	ActionSupplement = "supplement"
	ActionChange     = "change"
	ActionControl    = "control"
	ActionUndecided  = "undecided"
)

// Task is a running task a decision can bind to.
//
// Text is the instruction the task was started with, the same text the
// runtime already carries in BotIntakeRun.Task.
type Task struct {
	ID   string
	Text string
}

// State is the context a decision is made in.
//
// PrevText is the last user message before this one. It is what tells the
// model which task a bare addition belongs to: "the password is: ..." looks
// like nothing in particular on its own.
type State struct {
	Tasks    []Task
	PrevText string
}

// Slot is one candidate of the dynamic slice.
type Slot struct {
	ID     string
	Action string
	TaskID string
}

// Verdict is the decision.
//
// Undecided means the model did not reach the threshold: the runtime must
// escalate to the LLM decision model rather than guess. A message that is
// settled wrong starts work that cannot be taken back.
type Verdict struct {
	Action    string
	TaskID    string
	Conf      float64
	Undecided bool
	Slots     []Slot
	Probs     []float64
}

// Model is a loaded decision head. Immutable after LoadModel; safe for
// concurrent use.
type Model struct {
	Actions        []string
	PerTaskActions []string
	Abstain        string
	Dim            int
	Temperature    float64
	// Tau is the confidence a decision needs to be accepted. Below it the
	// model abstains and the caller escalates.
	Tau float64
	// Encoder names the embedder the head was trained on, so a head can
	// refuse to run against a different vector space.
	Encoder string

	actions  [][]float32 // [nActions]Dim
	mean     []float32
	invScale []float32
	mlp0W    [][]float32 // [hidden][nState]
	mlp0B    []float32
	mlp2W    []float32 // [hidden]
	mlp2B    float32
	bias     []float32 // [nActions]
	// gate is the state gate: one offset per action and per
	// running-state (no task running / something running). It carries
	// what the cosines cannot: that "a fresh order" and "a continuation
	// of the running task" are the same sentence, and that "how far
	// along is it" only makes sense while something is running.
	gate [][]float32 // [nActions][2]
	// The text encoder: a two layer MLP over the standardised
	// utterance, added to the linear probe as a residual. Optional -
	// a head without one is a plain linear probe.
	enc1W [][]float32 // [encHidden][dim]
	enc1B []float32
	enc2W [][]float32 // [nActions][encHidden]
	enc2B []float32

	nActions int
	nState   int

	// members holds the heads of an ensemble. A model without members is
	// a single head and scores on its own.
	members []*Model
}

// headFile is the on-disk format.
type headFile struct {
	Version        int      `json:"version"`
	Kind           string   `json:"kind"`
	Actions        []string `json:"actions"`
	PerTaskActions []string `json:"per_task_actions"`
	Abstain        string   `json:"abstain"`
	Dim            int      `json:"dim"`
	Feature        int      `json:"feature"`
	Hidden         int      `json:"hidden"`
	Temperature    float64  `json:"temperature"`
	Tau            float64  `json:"tau"`
	TauS           float64  `json:"tau_s"`
	Encoder        string   `json:"encoder"`
	UtteranceRole  string   `json:"utterance_role"`
	TaskRole       string   `json:"task_role"`
	Weight         struct {
		Actions  [][]float64 `json:"actions"`
		MLP0W    [][]float64 `json:"mlp0_w"`
		MLP0B    []float64   `json:"mlp0_b"`
		MLP2W    []float64   `json:"mlp2_w"`
		MLP2B    []float64   `json:"mlp2_b"`
		Bias     []float64   `json:"bias"`
		Gate     [][]float64 `json:"gate"`
		Mean     []float64   `json:"mean"`
		InvScale []float64   `json:"invscale"`
		Enc1W    [][]float64 `json:"enc1_w"`
		Enc1B    []float64   `json:"enc1_b"`
		Enc2W    [][]float64 `json:"enc2_w"`
		Enc2B    []float64   `json:"enc2_b"`
	} `json:"weight"`
	// Heads holds an ENSEMBLE: several heads, averaged by probability.
	// A file without it is a single head - the format the trainer writes,
	// and still the default.
	Heads []headFile `json:"heads"`
}

// ErrNoModel is returned when the head file is missing.
var ErrNoModel = errors.New("decision: no model")

// LoadModel reads and validates a decision head.
//
// The file is either ONE head - the format the trainer writes - or an
// ENSEMBLE: a file with a "heads" array whose members are averaged by
// probability. The ensemble is what the offline evaluation measured
// (the same recipe, three seeds, equal weights), and its gate is the
// file's own tau.
func LoadModel(path string) (*Model, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("decision: read head: %w", err)
	}
	var f headFile
	if err := json.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("decision: parse head: %w", err)
	}
	if len(f.Heads) > 0 {
		return loadEnsemble(&f)
	}
	return parseHead(&f)
}

// loadEnsemble builds the ensemble of several heads.
//
// The members have to describe the SAME decision problem: the same
// actions, the same per-task actions, the same abstain slot and the
// same embedding dimension. Otherwise their probabilities would be
// about different slots and averaging them would be meaningless.
func loadEnsemble(f *headFile) (*Model, error) {
	if f.Kind != "" && f.Kind != "intent-decision-pointer" {
		return nil, fmt.Errorf("decision: head kind %q is not a decision pointer", f.Kind)
	}
	if len(f.Actions) < 3 {
		return nil, fmt.Errorf("decision: head needs at least 3 actions, got %d", len(f.Actions))
	}
	if f.Dim <= 0 {
		return nil, errors.New("decision: head has no dim")
	}
	m := &Model{
		Actions:        f.Actions,
		PerTaskActions: f.PerTaskActions,
		Abstain:        f.Abstain,
		Dim:            f.Dim,
		Temperature:    1,
		Tau:            f.Tau,
		Encoder:        f.Encoder,
		nActions:       len(f.Actions),
	}
	for i := range f.Heads {
		mem, err := parseHead(&f.Heads[i])
		if err != nil {
			return nil, fmt.Errorf("decision: ensemble member %d: %w", i, err)
		}
		if !sameActions(mem.Actions, m.Actions) {
			return nil, fmt.Errorf("decision: ensemble member %d has a different action set", i)
		}
		if !sameActions(mem.PerTaskActions, m.PerTaskActions) {
			return nil, fmt.Errorf("decision: ensemble member %d has different per-task actions", i)
		}
		if mem.Abstain != m.Abstain {
			return nil, fmt.Errorf("decision: ensemble member %d has a different abstain slot", i)
		}
		if mem.Dim != m.Dim {
			return nil, fmt.Errorf("decision: ensemble member %d has dim %d, want %d", i, mem.Dim, m.Dim)
		}
		m.members = append(m.members, mem)
	}
	return m, nil
}

func sameActions(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// parseHead reads ONE head out of the file.
func parseHead(f *headFile) (*Model, error) {
	if f.Kind != "" && f.Kind != "intent-decision-pointer" {
		return nil, fmt.Errorf("decision: head kind %q is not a decision pointer", f.Kind)
	}
	if len(f.Actions) < 3 {
		return nil, fmt.Errorf("decision: head needs at least 3 actions, got %d", len(f.Actions))
	}
	if f.Dim <= 0 {
		return nil, errors.New("decision: head has no dim")
	}
	if len(f.Weight.Actions) != len(f.Actions) {
		return nil, fmt.Errorf("decision: head has %d action vectors for %d actions", len(f.Weight.Actions), len(f.Actions))
	}
	m := &Model{
		Actions:        f.Actions,
		PerTaskActions: f.PerTaskActions,
		Abstain:        f.Abstain,
		Dim:            f.Dim,
		Temperature:    f.Temperature,
		Tau:            f.Tau,
		Encoder:        f.Encoder,
		actions:        make([][]float32, len(f.Actions)),
		nActions:       len(f.Actions),
	}
	if m.Temperature <= 0 {
		m.Temperature = 1
	}
	for i, row := range f.Weight.Actions {
		if len(row) != f.Dim {
			return nil, fmt.Errorf("decision: action vector %d has %d dims, want %d", i, len(row), f.Dim)
		}
		v := make([]float32, f.Dim)
		for j, x := range row {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return nil, fmt.Errorf("decision: action vector %d has a non-finite weight", i)
			}
			v[j] = float32(x)
		}
		m.actions[i] = v
	}
	if len(f.Weight.Mean) == f.Dim && len(f.Weight.InvScale) == f.Dim {
		m.mean = make([]float32, f.Dim)
		m.invScale = make([]float32, f.Dim)
		for i := range m.mean {
			m.mean[i] = float32(f.Weight.Mean[i])
			m.invScale[i] = float32(f.Weight.InvScale[i])
		}
	}
	m.bias = make([]float32, len(f.Actions))
	for i, x := range f.Weight.Bias {
		if i < len(m.bias) {
			m.bias[i] = float32(x)
		}
	}
	// The state gate is optional: a head without one still runs.
	if len(f.Weight.Gate) > 0 {
		m.gate = make([][]float32, len(f.Weight.Gate))
		for i, row := range f.Weight.Gate {
			v := make([]float32, len(row))
			for j, x := range row {
				v[j] = float32(x)
			}
			m.gate[i] = v
		}
	}
	if len(f.Weight.MLP0W) > 0 {
		hidden := len(f.Weight.MLP0W)
		m.mlp0W = make([][]float32, hidden)
		m.mlp0B = make([]float32, hidden)
		m.mlp2W = make([]float32, hidden)
		m.nState = len(f.Weight.MLP0W[0])
		for i, row := range f.Weight.MLP0W {
			if len(row) != m.nState {
				return nil, fmt.Errorf("decision: mlp0 row %d has %d inputs, want %d", i, len(row), m.nState)
			}
			v := make([]float32, m.nState)
			for j, x := range row {
				v[j] = float32(x)
			}
			m.mlp0W[i] = v
			if i < len(f.Weight.MLP0B) {
				m.mlp0B[i] = float32(f.Weight.MLP0B[i])
			}
			if i < len(f.Weight.MLP2W) {
				m.mlp2W[i] = float32(f.Weight.MLP2W[i])
			}
		}
		if len(f.Weight.MLP2B) > 0 {
			m.mlp2B = float32(f.Weight.MLP2B[0])
		}
	}
	// The text encoder is optional: a head without one still runs, it
	// is just a linear probe.
	if len(f.Weight.Enc1W) > 0 && len(f.Weight.Enc2W) > 0 {
		h := len(f.Weight.Enc1W)
		if len(f.Weight.Enc2W[0]) != h {
			return nil, fmt.Errorf("decision: encoder width mismatch: hidden %d, out %d", h, len(f.Weight.Enc2W[0]))
		}
		m.enc1W = make([][]float32, h)
		m.enc1B = make([]float32, h)
		for i, row := range f.Weight.Enc1W {
			if len(row) != f.Dim {
				return nil, fmt.Errorf("decision: encoder row %d has %d dims, want %d", i, len(row), f.Dim)
			}
			v := make([]float32, len(row))
			for j, x := range row {
				v[j] = float32(x)
			}
			m.enc1W[i] = v
			if i < len(f.Weight.Enc1B) {
				m.enc1B[i] = float32(f.Weight.Enc1B[i])
			}
		}
		m.enc2W = make([][]float32, len(f.Weight.Enc2W))
		m.enc2B = make([]float32, len(f.Weight.Enc2W))
		for i, row := range f.Weight.Enc2W {
			if len(row) != h {
				return nil, fmt.Errorf("decision: encoder out row %d has %d inputs, want %d", i, len(row), h)
			}
			v := make([]float32, len(row))
			for j, x := range row {
				v[j] = float32(x)
			}
			m.enc2W[i] = v
			if i < len(f.Weight.Enc2B) {
				m.enc2B[i] = float32(f.Weight.Enc2B[i])
			}
		}
	}
	return m, nil
}

// TaskVector carries the embedded task text for one running task.
//
// The caller embeds each task once and keeps it; the decision itself never
// re-embeds anything but the utterance.
type TaskVector struct {
	Task Task
	Vec  []float32
}

// Decide scores the dynamic candidate slice and returns the verdict.
//
// u is the utterance vector (RoleClassification), taskVecs the embedded
// running tasks, prevVec the embedded previous user turn (may be nil).
func (m *Model) Decide(u []float32, state State, taskVecs []TaskVector, prevVec []float32) (Verdict, error) {
	if m == nil {
		return Verdict{}, ErrNoModel
	}
	if len(u) != m.Dim {
		return Verdict{}, fmt.Errorf("decision: utterance vector has %d dims, want %d", len(u), m.Dim)
	}
	slots := m.slots(state.Tasks)
	if len(slots) == 0 {
		return Verdict{}, errors.New("decision: no candidate slots")
	}
	probs, err := m.probs(u, slots, state, taskVecs, prevVec)
	if err != nil {
		return Verdict{}, err
	}
	best := 0
	for i, p := range probs {
		if p > probs[best] {
			best = i
		}
	}
	v := Verdict{Action: slots[best].Action, TaskID: slots[best].TaskID, Conf: probs[best], Slots: slots, Probs: probs}
	if v.Action == ActionUndecided || (m.Abstain != "" && v.Action == m.Abstain) || (m.Tau > 0 && v.Conf < m.Tau) {
		v.Undecided = true
		v.Action = ActionUndecided
		v.TaskID = ""
	}
	return v, nil
}

// probs returns the probability of every candidate slot.
//
// A single head answers with its own temperature-scaled softmax. An
// ENSEMBLE averages the members' distributions slot by slot: the
// members are the same recipe trained with different seeds, the average
// is what the offline evaluation measured, and the gate that follows
// sees the AVERAGED confidence - which is what makes the ensemble safer
// than the single head it replaces.
func (m *Model) probs(u []float32, slots []Slot, state State, taskVecs []TaskVector, prevVec []float32) ([]float64, error) {
	if len(m.members) == 0 {
		// The standardised utterance and the encoder's opinion on it are
		// computed ONCE per message: neither depends on which slot is being
		// scored, and the encoder is the expensive part.
		us := m.standardize(u)
		enc := m.encoderScores(us)
		return m.softmax(u, us, enc, slots, state, taskVecs, prevVec)
	}
	acc := make([]float64, len(slots))
	for _, mem := range m.members {
		us := mem.standardize(u)
		enc := mem.encoderScores(us)
		p, err := mem.softmax(u, us, enc, slots, state, taskVecs, prevVec)
		if err != nil {
			return nil, err
		}
		for i := range p {
			acc[i] += p[i]
		}
	}
	n := float64(len(m.members))
	for i := range acc {
		acc[i] /= n
	}
	return acc, nil
}

// softmax scores the slice with THIS head and returns its
// temperature-scaled distribution over the slots.
func (m *Model) softmax(u []float32, us []float64, enc []float64, slots []Slot, state State, taskVecs []TaskVector, prevVec []float32) ([]float64, error) {
	probs := make([]float64, len(slots))
	maxLogit := math.Inf(-1)
	logits := make([]float64, len(slots))
	for i, sl := range slots {
		lg := m.score(u, us, enc, sl, state, taskVecs, prevVec)
		if math.IsNaN(lg) || math.IsInf(lg, 0) {
			return nil, errors.New("decision: non-finite logit")
		}
		logits[i] = lg
		if lg > maxLogit {
			maxLogit = lg
		}
	}
	total := 0.0
	for i, lg := range logits {
		p := math.Exp((lg - maxLogit) / m.Temperature)
		probs[i] = p
		total += p
	}
	if math.IsNaN(total) || math.IsInf(total, 0) || total <= 0 {
		return nil, errors.New("decision: degenerate distribution")
	}
	for i := range probs {
		probs[i] /= total
	}
	return probs, nil
}

// EnsembleMembers returns the members of an ensemble head, or nil for a
// single head. A diagnostic can report how many heads are averaged and
// with which temperatures; a test compares the average against them.
func (m *Model) EnsembleMembers() []*Model {
	return m.members
}

// slots builds the dynamic candidate slice for a state.
func (m *Model) slots(tasks []Task) []Slot {
	out := make([]Slot, 0, 3+len(m.PerTaskActions)*len(tasks)+1)
	for _, a := range []string{ActionChat, ActionNew} {
		if m.hasAction(a) {
			out = append(out, Slot{ID: a, Action: a})
		}
	}
	// "How far along is it" only makes sense while something is running.
	// With no task running there is no status to report, so the candidate
	// is not on the table.
	if len(tasks) > 0 && m.hasAction(ActionStatus) {
		out = append(out, Slot{ID: ActionStatus, Action: ActionStatus})
	}
	for _, t := range tasks {
		for _, a := range m.PerTaskActions {
			if !m.hasAction(a) {
				continue
			}
			out = append(out, Slot{ID: a + ":" + t.ID, Action: a, TaskID: t.ID})
		}
	}
	if m.hasAction(m.Abstain) {
		out = append(out, Slot{ID: m.Abstain, Action: m.Abstain})
	}
	return out
}

func (m *Model) hasAction(a string) bool {
	for _, x := range m.Actions {
		if x == a {
			return true
		}
	}
	return false
}

// score is the logit of one slot.
//
// f0 is the action probe over the standardised utterance - the same shape
// as the fixed linear head, which is what keeps the action decision honest.
// The task-scoped features are cosines on the raw vectors and only exist
// for a slot that names a task: they are what the state contributes to the
// choice BETWEEN the running tasks.
//
// The global block is what the task-free slots get to see: is something
// running at all, how well does the utterance match the running task, does
// it continue the previous turn. Without it the "new" slot is blind and can
// never lose to the supplement slot when the sentence is an addition to the
// task that is already running.
func (m *Model) score(u []float32, us []float64, enc []float64, sl Slot, state State, taskVecs []TaskVector, prevVec []float32) float64 {
	ai := m.actionIndex(sl.Action)
	if ai < 0 {
		return math.Inf(-1)
	}
	w := m.actions[ai]
	f0 := 0.0
	if us != nil {
		for i := range us {
			f0 += us[i] * float64(w[i])
		}
	} else {
		for i := range u {
			f0 += float64(u[i]) * float64(w[i])
		}
	}
	// The encoder is a residual on the probe: it can move the action
	// scores, but it cannot turn a wrong slot into the right one on
	// its own - the state still decides that.
	if enc != nil && ai < len(enc) {
		f0 += enc[ai]
	}
	// The state vector of the correction MLP: six cosines, the action
	// probe's own (bounded) opinion, and a one-hot of the action the slot
	// is for. The one-hot is what makes the correction a decision and not
	// a score - "the utterance matches the running task" has to raise
	// supplement and not raise new. The bounded probe value lets the
	// correction know how sure the probe was before it overrules it.
	f := make([]float64, 0, 11+len(m.Actions))
	f = append(f, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if sl.TaskID != "" {
		for _, tv := range taskVecs {
			if tv.Task.ID != sl.TaskID {
				continue
			}
			v := tv.Vec
			if len(v) != len(u) {
				break
			}
			f1, f2, f4 := 0.0, 0.0, 0.0
			for i := range u {
				uv := float64(u[i])
				vv := float64(v[i])
				f1 += uv * vv
				us, vs := uv, vv
				if m.mean != nil {
					us = (us - float64(m.mean[i])) * float64(m.invScale[i])
					vs = (vs - float64(m.mean[i])) * float64(m.invScale[i])
				}
				f2 += us * vs * float64(w[i])
				d := uv - vv
				f4 += d * d
			}
			f[0] = f1
			f[1] = f2
			f[2] = f1 * f2
			f[3] = math.Sqrt(f4)
			if prevVec != nil && len(prevVec) == len(u) {
				f5, f6 := 0.0, 0.0
				for i := range u {
					f5 += float64(v[i]) * float64(prevVec[i])
					f6 += float64(u[i]) * float64(prevVec[i])
				}
				f[4] = f5
				f[5] = f6
			}
			break
		}
	}
	f[6] = math.Tanh(f0 / 10.0)
	// The global block: the same numbers for every slot of the row. They
	// say what is running, not which slot is being scored - that is what
	// lets the task-free slots ("new", "chat", "status") take the running
	// task into account at all.
	nTasks := 0
	maxCos := 0.0
	for _, t := range state.Tasks {
		for _, tv := range taskVecs {
			if tv.Task.ID != t.ID || len(tv.Vec) != len(u) {
				continue
			}
			c := 0.0
			for i := range u {
				c += float64(u[i]) * float64(tv.Vec[i])
			}
			nTasks++
			if c > maxCos {
				maxCos = c
			}
			break
		}
	}
	hasTask := 0.0
	if nTasks > 0 {
		hasTask = 1.0
	}
	nNorm := float64(nTasks) / 4.0
	if nNorm > 1.0 {
		nNorm = 1.0
	}
	cosPrev := 0.0
	if prevVec != nil && len(prevVec) == len(u) {
		for i := range u {
			cosPrev += float64(u[i]) * float64(prevVec[i])
		}
	}
	f[7] = hasTask
	f[8] = maxCos
	f[9] = cosPrev
	f[10] = nNorm
	for i := range m.Actions {
		if i == ai {
			f = append(f, 1)
		} else {
			f = append(f, 0)
		}
	}
	corr := 0.0
	if len(m.mlp0W) > 0 && m.nState == len(f) {
		h := make([]float64, len(m.mlp0W))
		for i := range m.mlp0W {
			s := float64(m.mlp0B[i])
			for j := range f {
				s += f[j] * float64(m.mlp0W[i][j])
			}
			if s < 0 {
				s = 0
			}
			h[i] = s
		}
		for i := range h {
			corr += h[i] * float64(m.mlp2W[i])
		}
		corr += float64(m.mlp2B)
	}
	// The state gate: the offset this action carries while a task is
	// running (or while none is). It is added after the correction, so
	// the correction's own opinion of the probe is not disturbed.
	gateTerm := 0.0
	if len(m.gate) > ai {
		col := 0
		if hasTask > 0 {
			col = 1
		}
		if len(m.gate[ai]) > col {
			gateTerm = float64(m.gate[ai][col])
		}
	}
	return f0 + corr + float64(m.bias[ai]) + gateTerm
}

// standardize applies the training-time per-dimension standardisation.
//
// It returns nil for a head without a standardiser, and the scoring path
// then uses the raw vector.
func (m *Model) standardize(u []float32) []float64 {
	if m.mean == nil || len(m.mean) != len(u) {
		return nil
	}
	out := make([]float64, len(u))
	for i := range u {
		out[i] = (float64(u[i]) - float64(m.mean[i])) * float64(m.invScale[i])
	}
	return out
}

// encoderScores is the encoder's per-action opinion on the utterance.
//
//	h = relu(W1 u + b1)
//	e = W2 h + b2
//
// e[a] is added to the probe's score for action a. The utterance is read
// once per message, not once per slot: the slot does not change what the
// words say.
func (m *Model) encoderScores(us []float64) []float64 {
	if len(m.enc1W) == 0 || len(m.enc2W) == 0 || us == nil {
		return nil
	}
	h := make([]float64, len(m.enc1W))
	for i := range m.enc1W {
		s := float64(m.enc1B[i])
		row := m.enc1W[i]
		for j := 0; j < len(row) && j < len(us); j++ {
			s += us[j] * float64(row[j])
		}
		if s < 0 {
			s = 0
		}
		h[i] = s
	}
	out := make([]float64, len(m.enc2W))
	for i, row := range m.enc2W {
		s := 0.0
		for j := 0; j < len(row) && j < len(h); j++ {
			s += h[j] * float64(row[j])
		}
		out[i] = s + float64(m.enc2B[i])
	}
	return out
}

func (m *Model) actionIndex(a string) int {
	for i, x := range m.Actions {
		if x == a {
			return i
		}
	}
	return -1
}

// VectorCache keeps the embedded text of the running tasks.
//
// A task text does not change while the task runs, so the embedding is
// computed once and reused for every message that arrives in between. The
// cache is bounded: a busy desktop can have more tasks over a day than it
// has at any moment.
type VectorCache struct {
	mu    sync.Mutex
	items map[string][]float32
	order []string
	max   int
}

// NewVectorCache returns a cache holding at most max task vectors.
func NewVectorCache(max int) *VectorCache {
	if max <= 0 {
		max = 16
	}
	return &VectorCache{items: map[string][]float32{}, max: max}
}

// Get returns the cached vector for id.
func (c *VectorCache) Get(id string) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.items[id]
	return v, ok
}

// Put stores a vector, evicting the oldest when the cache is full.
func (c *VectorCache) Put(id string, v []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[id]; !ok {
		c.order = append(c.order, id)
	}
	c.items[id] = v
	for len(c.order) > c.max {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.items, oldest)
	}
}

// Purge drops every cached vector.
func (c *VectorCache) Purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = map[string][]float32{}
	c.order = nil
}

// SortedIDs lists the cached ids, oldest first. It exists for diagnostics.
func (c *VectorCache) SortedIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]string(nil), c.order...)
	sort.Strings(out)
	return out
}
