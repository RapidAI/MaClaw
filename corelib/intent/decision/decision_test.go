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
	return testHeadFile(t, testHeadMap(t, tau, scale))
}

// testHeadMap builds the contents of a tiny but complete head.

// The probe weight decides how sharp the head is: scale 0 makes every
// action equally likely, which is what the abstention test needs. The
// favoured actions are the ones whose probe row carries the scale;
// without any, the first four actions each get it on their own
// dimension - the shape the older tests were written against.
func testHeadMap(t *testing.T, tau, scale float64, fav ...int) map[string]any {
	t.Helper()
	dim := 4
	actions := []string{"chat", "new", "status", "supplement", "change", "control", "undecided"}
	rows := make([][]float64, len(actions))
	for i := range rows {
		rows[i] = []float64{0, 0, 0, 0}
	}
	if len(fav) == 0 {
		for i := 0; i < 4 && i < len(rows); i++ {
			rows[i][i] = scale
		}
	} else {
		for _, a := range fav {
			if a < 0 || a >= len(rows) {
				t.Fatalf("favoured action %d out of range", a)
			}
			rows[a][0] = scale
		}
	}
	zeros := func(n int) []float64 { return make([]float64, n) }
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
			"actions": rows,
			"mlp0_w": [][]float64{
				zeros(18),
				zeros(18),
			},
			"mlp0_b": []float64{0, 0},
			"mlp2_w": []float64{0, 0},
			"mlp2_b": []float64{0},
			"bias":   []float64{0, 0, 0, 0, 0, 0, 0},
		},
	}
	return w
}

// testHeadFile writes a head to a temporary file and returns its path.
func testHeadFile(t *testing.T, w map[string]any) string {
	t.Helper()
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

// testEnsembleFile writes an ENSEMBLE head: the members are inlined
// in the file, exactly the way the shipped ensemble carries them.
func testEnsembleFile(t *testing.T, tau float64, members ...map[string]any) string {
	t.Helper()
	w := map[string]any{
		"version":          1,
		"kind":             "intent-decision-pointer",
		"actions":          []string{"chat", "new", "status", "supplement", "change", "control", "undecided"},
		"per_task_actions": []string{"supplement", "change", "control"},
		"abstain":          "undecided",
		"dim":              4,
		"feature":          18,
		"hidden":           2,
		"temperature":      1.0,
		"tau":              tau,
		"encoder":          "qwen3-embedding-0.6b",
		"heads":            members,
	}
	return testHeadFile(t, w)
}

// The ensemble is what the shipped gate needs: several heads of the
// same recipe, averaged by probability. The average has to be exactly
// the mean of the members' distributions, and the gate has to see the
// AVERAGED confidence - two members that disagree have to end in a
// confirmation, not in a coin flip.
func TestEnsembleAveragesTheMembers(t *testing.T) {
	chat := testHeadMap(t, 0, 10, 0)
	newTask := testHeadMap(t, 0, 10, 1)
	ens, err := LoadModel(testEnsembleFile(t, 0.6, chat, newTask))
	if err != nil {
		t.Fatal(err)
	}
	chatModel, err := LoadModel(testHeadFile(t, chat))
	if err != nil {
		t.Fatal(err)
	}
	newModel, err := LoadModel(testHeadFile(t, newTask))
	if err != nil {
		t.Fatal(err)
	}
	u := []float32{1, 0, 0, 0}
	v, err := ens.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	vc, err := chatModel.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	vn, err := newModel.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Probs) != len(vc.Probs) || len(v.Probs) != len(vn.Probs) {
		t.Fatalf("the ensemble has %d probs, the members %d and %d", len(v.Probs), len(vc.Probs), len(vn.Probs))
	}
	for i := range v.Probs {
		want := (vc.Probs[i] + vn.Probs[i]) / 2
		if math.Abs(v.Probs[i]-want) > 1e-9 {
			t.Fatalf("prob %d = %v, want the mean of the members %v", i, v.Probs[i], want)
		}
	}
	// the members disagree, so the averaged confidence is about a half
	// and the gate has to hold the decision back
	if !v.Undecided {
		t.Fatalf("the ensemble answered %q with %v although its members disagree", v.Action, v.Conf)
	}
	// with a gate below the averaged confidence the same ensemble answers
	ens2, err := LoadModel(testEnsembleFile(t, 0.4, chat, newTask))
	if err != nil {
		t.Fatal(err)
	}
	v2, err := ens2.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v2.Undecided {
		t.Fatalf("the ensemble abstained although the gate is 0.4 and the confidence is %v", v2.Conf)
	}
}

// One member is a legal ensemble: it has to behave exactly like the
// head it holds.
func TestEnsembleOfOneMatchesTheSingleHead(t *testing.T) {
	m := testHeadMap(t, 0, 10, 0)
	ens, err := LoadModel(testEnsembleFile(t, 0.9, m))
	if err != nil {
		t.Fatal(err)
	}
	single, err := LoadModel(testHeadFile(t, m))
	if err != nil {
		t.Fatal(err)
	}
	if len(ens.EnsembleMembers()) != 1 {
		t.Fatalf("the ensemble has %d members", len(ens.EnsembleMembers()))
	}
	u := []float32{1, 0.5, 0, 0}
	v, err := ens.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := single.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range v.Probs {
		if math.Abs(v.Probs[i]-vs.Probs[i]) > 1e-9 {
			t.Fatalf("prob %d = %v, the single head says %v", i, v.Probs[i], vs.Probs[i])
		}
	}
}

// Members that describe a different decision problem cannot be
// averaged: their probabilities would be about different slots.
func TestEnsembleRejectsMembersThatDisagreeOnTheActionSet(t *testing.T) {
	chat := testHeadMap(t, 0, 10, 0)
	odd := testHeadMap(t, 0, 10, 1)
	odd["actions"] = []string{"chat", "new", "status", "supplement", "change", "control", "undecided2"}
	if _, err := LoadModel(testEnsembleFile(t, 0.9, chat, odd)); err == nil {
		t.Fatal("the ensemble must reject a member with a different action set")
	}
}

func TestEnsembleRejectsMembersWithADifferentDimension(t *testing.T) {
	a := testHeadMap(t, 0, 10, 0)
	b := testHeadMap(t, 0, 10, 1)
	b["dim"] = 8
	if _, err := LoadModel(testEnsembleFile(t, 0.9, a, b)); err == nil {
		t.Fatal("the ensemble must reject a member with a different dimension")
	}
}

// The shipped ensemble: three seeds of the clean recipe, averaged. The
// file lives with the experiments, so the test skips when it is not
// there.
func TestShippedEnsembleLoadsAndAverages(t *testing.T) {
	path := filepath.Join("..", "..", "..", "experiments", "intent_decision", "artifacts", "ensemble", "decision_head_ensemble.json")
	if _, err := os.Stat(path); err != nil {
		t.Skipf("no shipped ensemble: %v", err)
	}
	m, err := LoadModel(path)
	if err != nil {
		t.Fatal(err)
	}
	members := m.EnsembleMembers()
	if len(members) != 3 {
		t.Fatalf("the shipped ensemble has %d members, want 3", len(members))
	}
	u := make([]float32, m.Dim)
	for i := range u {
		u[i] = float32((i%13)-6) / 13
	}
	v, err := m.Decide(u, State{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	mean := make([]float64, len(v.Probs))
	for _, mem := range members {
		mv, err := mem.Decide(u, State{}, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(mv.Probs) != len(mean) {
			t.Fatalf("member has %d probs, the ensemble %d", len(mv.Probs), len(mean))
		}
		for i := range mv.Probs {
			mean[i] += mv.Probs[i] / float64(len(members))
		}
	}
	for i := range v.Probs {
		if math.Abs(v.Probs[i]-mean[i]) > 1e-9 {
			t.Fatalf("prob %d = %v, want the mean of the members %v", i, v.Probs[i], mean[i])
		}
	}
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
	path := filepath.Join("testdata", "parity.json")
	b, err := os.ReadFile(path)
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
	assertParityFixture(t, m, path)
}

// Each member of the shipped ensemble has to reproduce the trainer
// exactly: the parity fixture of its seed says what the trainer
// answered for the same vectors. The ensemble is only as good as the
// members, so this pins all three.
func TestEnsembleMembersMatchTheTrainer(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "experiments", "intent_decision", "artifacts", "ensemble")
	for _, seed := range []int{7, 13, 21} {
		fixture := filepath.Join(dir, fmt.Sprintf("parity_clean_s%d.json", seed))
		head := filepath.Join(dir, fmt.Sprintf("head_clean_s%d.json", seed))
		if _, err := os.Stat(fixture); err != nil {
			t.Skipf("no parity fixture for seed %d: %v", seed, err)
		}
		m, err := LoadModel(head)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		assertParityFixture(t, m, fixture)
	}
}

// assertParityFixture replays the cases the trainer dumped and
// compares what the runtime answers with what the trainer answered.
func assertParityFixture(t *testing.T, m *Model, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(b, &fixture); err != nil {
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
