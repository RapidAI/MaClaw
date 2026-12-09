package guiapp

import (
	"errors"
	"strings"
	"testing"
)

// 布宝拆解：一句交待可能要拆成几件，各自建任务、各自报状态。
//
// 拆解这一层的红线有三条：**操作者说别拆就不拆**、**问句不拆**、
// **拆出来的每一件都得说得清自己是谁**。

func TestBubaoBreakdownVetoHonorsTheOperator(t *testing.T) {
	for _, text := range []string{
		"别拆，就一件事",
		"不要拆开做",
		"不用拆，一件做完",
		"别拆了",
	} {
		if !bubaoBreakdownVeto(text) {
			t.Fatalf("the operator said not to split: %q", text)
		}
	}
	for _, text := range []string{
		"把附件扩写并出 PPT、海报、LED、视频、演讲稿",
		"拆成三件做",
		"整理这些材料",
	} {
		if bubaoBreakdownVeto(text) {
			t.Fatalf("this is not a veto: %q", text)
		}
	}
}

func TestBubaoBreakdownLooksSplittableOnlyForMultiPieceWork(t *testing.T) {
	// 几种产出物 —— 文章里最惊艳的那一句。
	if !bubaoBreakdownLooksSplittable("把附件扩写并出 PPT、海报、LED、视频、演讲稿") {
		t.Fatal("five deliverables must be worth splitting")
	}
	// 操作者自己说要拆。
	if !bubaoBreakdownLooksSplittable("这件事拆成三件做") {
		t.Fatal("an explicit split request must be honored")
	}
	// 一件事就是一件事。
	if bubaoBreakdownLooksSplittable("把这份材料整理成周报") {
		t.Fatal("one assignment must stay one task")
	}
	if bubaoBreakdownLooksSplittable("做一份 PPT") {
		t.Fatal("one deliverable must stay one task")
	}
}

func TestBubaoBreakdownIntentMaySplitKeepsQuestionsOut(t *testing.T) {
	for _, intent := range []string{"status_query", "status_census", "status_list"} {
		if bubaoBreakdownIntentMaySplit(intent) {
			t.Fatalf("a management question must not be split: %s", intent)
		}
	}
	if !bubaoBreakdownIntentMaySplit("create_task") {
		t.Fatal("an assignment may be split")
	}
}

func TestParseBubaoBreakdownSubtasksReadsThePieces(t *testing.T) {
	raw := `{"subtasks":[
		{"name":"做 PPT","goal":"把材料扩写成 PPT","deliverable":"PPT","parallel":true},
		{"name":"做海报","goal":"把材料扩写成海报","deliverable":"海报","parallel":true},
		{"name":"","goal":"没有名字的那件","deliverable":"","parallel":true},
		{"name":"做海报","goal":"重名的","deliverable":"","parallel":true}
	]}`
	subtasks, ok := parseBubaoBreakdownSubtasks(raw)
	if !ok {
		t.Fatal("the pieces were rejected")
	}
	if len(subtasks) != 2 {
		t.Fatalf("pieces = %+v", subtasks)
	}
	if subtasks[0].Name != "做 PPT" || subtasks[0].Deliverable != "PPT" {
		t.Fatalf("first piece = %+v", subtasks[0])
	}
	if !subtasks[0].Parallel {
		t.Fatalf("parallel = %+v", subtasks[0])
	}
}

func TestParseBubaoBreakdownSubtasksRejectsWhatCannotBeUsed(t *testing.T) {
	// 一件不算拆。
	if _, ok := parseBubaoBreakdownSubtasks(`{"subtasks":[{"name":"一件","goal":"做一件事"}]}`); ok {
		t.Fatal("a single piece is not a breakdown")
	}
	// 读不出来就不是拆解。
	if _, ok := parseBubaoBreakdownSubtasks("模型今天不想输出 JSON"); ok {
		t.Fatal("unreadable output must not become a breakdown")
	}
	if _, ok := parseBubaoBreakdownSubtasks(""); ok {
		t.Fatal("empty output must not become a breakdown")
	}
}

func TestParseBubaoBreakdownSubtasksClampsToFive(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"subtasks":[`)
	for i := 1; i <= 8; i++ {
		if i > 1 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"第`)
		b.WriteString(string(rune('0' + i)))
		b.WriteString(`件","goal":"做第`)
		b.WriteString(string(rune('0' + i)))
		b.WriteString(`件事"}`)
	}
	b.WriteString(`]}`)
	subtasks, ok := parseBubaoBreakdownSubtasks(b.String())
	if !ok {
		t.Fatal("the pieces were rejected")
	}
	if len(subtasks) != bubaoBreakdownMaxParts {
		t.Fatalf("pieces = %d", len(subtasks))
	}
}

func TestBubaoBreakdownReadsThePieces(t *testing.T) {
	subtasks, ok := BubaoBreakdown(func() (string, error) {
		return `{"subtasks":[{"name":"做 PPT","goal":"做 PPT","deliverable":"PPT"},{"name":"做海报","goal":"做海报","deliverable":"海报"}]}`, nil
	}, BubaoBreakdownRequest{}, "出 PPT 和海报")
	if !ok {
		t.Fatal("the breakdown was rejected")
	}
	if len(subtasks) != 2 || subtasks[0].Name != "做 PPT" {
		t.Fatalf("pieces = %+v", subtasks)
	}
}

func TestBubaoBreakdownKeepsTheAssignmentWholeWhenTheModelFails(t *testing.T) {
	subtasks, ok := BubaoBreakdown(func() (string, error) {
		return "", errors.New("模型不在")
	}, BubaoBreakdownRequest{}, "出 PPT 和海报")
	if ok {
		t.Fatal("a failed model must not become a breakdown")
	}
	if len(subtasks) != 0 {
		t.Fatalf("pieces = %+v", subtasks)
	}
}
