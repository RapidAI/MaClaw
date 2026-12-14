package decision

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// testHead builds a tiny but complete head: four dims, two hidden units.
// The probe weight decides how sharp the head is: scale 0 makes every
// action equally likely, which is what the abstention test needs.
func testHead(t *testing.T, tau float64) string {
	return testHeadScale(t, tau, 10)
}

func testHeadScale(t *testing.T, tau, scale float64) string {
	t.Helper()
	dim := 4
	actions := []string{"chat", "new", "status", "supplement", "change", "control", "undecided"}
	w := map[string]any{
		"version":          1,
		"kind":             "intent-decision-pointer",
		"actions":          actions,
		"per_task_actions": []string{"supplement", "change", "control"},
		"abstain":          "undecided",
		"dim":              dim,
		"feature":          18,
		"hidden":           2,
		"temperature":      1.0,
		"tau":              tau,
		"encoder":          "qwen3-embedding-0.6b",
		"utterance_role":   "classification",
		"task_role":        "none",
		"weight": map[string]any{
			"actions": [][]float64{
				{scale, 0, 0, 0},
				{0, scale, 0, 0},
				{0, 0, scale, 0},
				{0, 0, 0, scale},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
			},
			"mlp0_w": [][]float64{
				{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
				{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0},
			},
			"mlp0_b": []float64{0, 0},
			"mlp2_w": []float64{0, 0},
			"mlp2_b": []float64{0},
			"bias":   []float64{0, 0, 0, 0, 0, 0, 0},
		},
	}
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "head.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadModelRejectsBrokenHeads(t *testing.T) {
	if _, err := LoadModel(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("a missing head loaded")
	}
	dir := t.TempDir()
	cases := map[string]string{
		"wrong kind": "{\"kind\":\"something-else\",\"actions\":[\"a\",\"b\",\"c\"],\"dim\":2,\"weight\":{\"actions\":[[0,0],[0,0],[0,0]]}}",
		"too few":    "{\"actions\":[\"a\"],\"dim\":2,\"weight\":{\"actions\":[[0,0]]}}",
		"bad dim":    "{\"actions\":[\"a\",\"b\",\"c\"],\"dim\":2,\"weight\":{\"actions\":[[0,0],[0,0],[0,0,0]]}}",
		"non finite": "{\"actions\":[\"a\",\"b\",\"c\"],\"dim\":2,\"weight\":{\"actions\":[[0,0],[0,0],[1e999,0]]}}",
	}
	for name, body := range cases {
		p := filepath.Join(dir, name+".json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadModel(p); err == nil {
			t.Fatalf("%s: a broken head loaded", name)
		}
	}
}

func TestCandidateSliceIsDynamic(t *testing.T) {
	p := testHead(t, 0)
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	u := []float32{1, 0, 0, 0}

	v, err := m.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v.Slots {
		if s.TaskID != "" {
			t.Fatalf("a task slot appeared with no task running: %+v", s)
		}
	}
	if len(v.Slots) != 3 {
		t.Fatalf("slots = %d, want 3 (chat, new, undecided): %+v", len(v.Slots), v.Slots)
	}

	state := State{Tasks: []Task{{ID: "r1", Text: "clean the disk"}, {ID: "r2", Text: "write the report"}}}
	v2, err := m.Decide(u, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v2.Slots) != 4+3*2 {
		t.Fatalf("slots = %d, want %d: %+v", len(v2.Slots), 4+3*2, v2.Slots)
	}
	seen := map[string]bool{}
	for _, s := range v2.Slots {
		if seen[s.ID] {
			t.Fatalf("duplicate slot %q", s.ID)
		}
		seen[s.ID] = true
	}
	for _, want := range []string{"chat", "new", "status", "undecided", "supplement:r1", "change:r2", "control:r1"} {
		if !seen[want] {
			t.Fatalf("slot %q is missing: %+v", want, v2.Slots)
		}
	}
}

func TestDecideAbstainsBelowTau(t *testing.T) {
	p := testHeadScale(t, 0.99, 0)
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := m.Decide([]float32{1, 0, 0, 0}, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !v.Undecided {
		t.Fatalf("a flat head accepted a decision: %+v", v)
	}
	if v.Action != ActionUndecided {
		t.Fatalf("action = %q, want %q", v.Action, ActionUndecided)
	}
	if v.TaskID != "" {
		t.Fatalf("an abstained verdict still names a task: %+v", v)
	}
}

func TestDecidePicksTheActionTheProbeFavours(t *testing.T) {
	p := testHead(t, 0)
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		u    []float32
		want string
	}{
		{[]float32{1, 0, 0, 0}, ActionChat},
		{[]float32{0, 1, 0, 0}, ActionNew},
	}
	for _, c := range cases {
		v, err := m.Decide(c.u, State{}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v.Action != c.want {
			t.Fatalf("action = %q, want %q", v.Action, c.want)
		}
		if v.Conf < 0.99 {
			t.Fatalf("conf = %v for a clean probe", v.Conf)
		}
	}

	// "How far along is it" is only a candidate while something runs:
	// with no task running there is no status to report.
	v, err := m.Decide([]float32{0, 0, 1, 0}, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Action == ActionStatus {
		t.Fatalf("status was offered with no task running: %+v", v)
	}
	running := State{Tasks: []Task{{ID: "r1", Text: "clean the disk"}}}
	tvs := []TaskVector{{Task: running.Tasks[0], Vec: []float32{1, 0, 0, 0}}}
	v2, err := m.Decide([]float32{0, 0, 1, 0}, running, tvs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Action != ActionStatus {
		t.Fatalf("action = %q, want %q", v2.Action, ActionStatus)
	}
}

func TestDecideRejectsAWrongSizedVector(t *testing.T) {
	p := testHead(t, 0)
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Decide([]float32{1, 2}, State{}, nil, nil); err == nil {
		t.Fatal("a wrong sized vector was accepted")
	}
}

func TestVectorCacheEvictsTheOldest(t *testing.T) {
	c := NewVectorCache(2)
	c.Put("a", []float32{1})
	c.Put("b", []float32{2})
	if _, ok := c.Get("a"); !ok {
		t.Fatal("a was evicted too early")
	}
	c.Put("c", []float32{3})
	if _, ok := c.Get("a"); ok {
		t.Fatal("the oldest entry survived")
	}
	if _, ok := c.Get("b"); !ok {
		t.Fatal("b was evicted too early")
	}
	c.Purge()
	if _, ok := c.Get("b"); ok {
		t.Fatal("Purge left an entry behind")
	}
}

// The shipped head must reproduce the Python trainer exactly. The cases
// were dumped by the trainer; a drift here is a drift in the product.
func TestShippedHeadMatchesTheTrainer(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
	if err != nil {
		t.Skipf("no parity fixture: %v", err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	headPath, _ := fixture["head"].(string)
	if headPath == "" {
		t.Fatal("the parity fixture names no head")
	}
	// the head the fixture was dumped from sits next to the fixture
	m, err := LoadModel(filepath.Join("testdata", headPath))
	if err != nil {
		t.Fatal(err)
	}
	cases, _ := fixture["cases"].([]any)
	if len(cases) == 0 {
		t.Fatal("the parity fixture has no cases")
	}
	for i, raw := range cases {
		c, _ := raw.(map[string]any)
		u := toF32(c["u"])
		prev := toF32(c["prev"])
		var tvs []TaskVector
		var tasks []Task
		for _, rt := range toList(c["tasks"]) {
			tm, _ := rt.(map[string]any)
			id, _ := tm["id"].(string)
			tasks = append(tasks, Task{ID: id})
			tvs = append(tvs, TaskVector{Task: Task{ID: id}, Vec: toF32(tm["vec"])})
		}
		want, _ := c["want"].(map[string]any)
		action, _ := want["action"].(string)
		taskID, _ := want["task_id"].(string)
		v, err := m.Decide(u, State{Tasks: tasks}, tvs, prev)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if v.Action != action {
			t.Fatalf("case %d: action = %q, want %q", i, v.Action, action)
		}
		if v.TaskID != taskID {
			t.Fatalf("case %d: task = %q, want %q", i, v.TaskID, taskID)
		}
		for j, p := range toF64(want["probs"]) {
			if j >= len(v.Probs) {
				t.Fatalf("case %d: the trainer had %d probs, the runtime %d", i, j+1, len(v.Probs))
			}
			if math.Abs(v.Probs[j]-p) > 1e-4 {
				t.Fatalf("case %d: prob %d = %v, want %v", i, j, v.Probs[j], p)
			}
		}
	}
}

// The state has to be able to change the answer, and the correction
// has to know WHICH action it is correcting: a head whose correction
// reacts to the utterance matching the running task must pick the task
// slot even though the probe prefers "new", and it must pick the slot of
// the action it was told to favour.
func TestDecideLetsTheStateAndTheActionOverrideTheProbe(t *testing.T) {
	dim := 4
	actions := []string{"chat", "new", "status", "supplement", "change", "control", "undecided"}
	w := map[string]any{
		"version":          1,
		"kind":             "intent-decision-pointer",
		"actions":          actions,
		"per_task_actions": []string{"supplement", "change", "control"},
		"abstain":          "undecided",
		"dim":              dim,
		"feature":          18,
		"hidden":           1,
		"temperature":      1.0,
		"tau":              0,
		"encoder":          "qwen3-embedding-0.6b",
		"utterance_role":   "classification",
		"task_role":        "none",
		"weight": map[string]any{
			// the probe always says "new"
			"actions": [][]float64{
				{0, 0, 0, 0},
				{10, 0, 0, 0},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
				{0, 0, 0, 0},
			},
			// the correction reads f1 (slot 0) and the "change" one-hot
			// (slot 11 + the index of change = 15)
			"mlp0_w": [][]float64{{1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0}},
			"mlp0_b": []float64{0},
			"mlp2_w": []float64{6},
			"mlp2_b": []float64{0},
			"bias":   []float64{0, 0, 0, 0, 0, 0, 0},
		},
	}
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "head.json")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	u := []float32{1, 0, 0, 0}
	tasks := []Task{{ID: "r1", Text: "clean the disk"}}
	tvs := []TaskVector{{Task: tasks[0], Vec: []float32{1, 0, 0, 0}}}

	v, err := m.Decide(u, State{Tasks: tasks}, tvs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v.Action != ActionChange || v.TaskID != "r1" {
		t.Fatalf("a matching task did not beat the probe: %+v", v)
	}

	// the same words against an unrelated task: the state says nothing,
	// so the probe decides and the answer is a new order.
	tvs[0].Vec = []float32{0, 1, 0, 0}
	v2, err := m.Decide(u, State{Tasks: tasks}, tvs, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Action != ActionNew {
		t.Fatalf("an unrelated task still won: %+v", v2)
	}
}

func toList(v any) []any {
	l, _ := v.([]any)
	return l
}

func toF32(v any) []float32 {
	l, _ := v.([]any)
	out := make([]float32, 0, len(l))
	for _, x := range l {
		f, _ := x.(float64)
		out = append(out, float32(f))
	}
	return out
}

func toF64(v any) []float64 {
	l, _ := v.([]any)
	out := make([]float64, 0, len(l))
	for _, x := range l {
		f, _ := x.(float64)
		out = append(out, f)
	}
	return out
}

var _ = fmt.Sprintf

func TestDecideMarksAbstainSlotWinnerAsUndecidedAndRejectsNaN(t *testing.T) {
	p := testHead(t, 0.1)
	m, err := LoadModel(p)
	if err != nil {
		t.Fatal(err)
	}
	// Give the explicit abstain slot ("undecided", index 6) a high bias so it
	// wins argmax with Conf >= Tau; Decide must still mark Undecided=true.
	m.bias[6] = 20
	v, err := m.Decide([]float32{0, 0, 0, 1}, State{}, nil, nil)
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if !v.Undecided || v.Action != ActionUndecided {
		t.Fatalf("abstain slot winner must set Undecided=true: %+v", v)
	}

	nan := float32(math.NaN())
	if _, err := m.Decide([]float32{nan, 0, 0, 0}, State{}, nil, nil); err == nil {
		t.Fatal("Decide accepted NaN utterance vector instead of returning error")
	}
}
