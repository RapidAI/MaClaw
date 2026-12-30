package guiapp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/RapidAI/CodeClaw/corelib/llm"
)

func TestCraftToolPPTXGuardMessage(t *testing.T) {
	blocked := []map[string]interface{}{
		{"task": "使用 python-pptx 修改 t2.pptx 的标题颜色"},
		{"task": "用 zipfile 解压 ppt/slides/slide1.xml 并替换文字"},
		{"task": "处理模板", "expected_artifacts": []string{"out/demo.pptx"}},
	}
	for i, args := range blocked {
		if msg := craftToolPPTXGuardMessage("craft_tool", args); msg == "" {
			t.Fatalf("case %d: expected craft_tool PPTX task to be blocked", i)
		}
	}
	allowed := map[string]interface{}{
		"task": "解析本地 sales.csv 并汇总月度趋势",
	}
	if msg := craftToolPPTXGuardMessage("craft_tool", allowed); msg != "" {
		t.Fatalf("expected non-PPTX craft_tool task to be allowed, got: %s", msg)
	}
	if msg := craftToolPPTXGuardMessage("office", map[string]interface{}{"task": "t2.pptx"}); msg != "" {
		t.Fatalf("expected non-craft_tool to be ignored, got: %s", msg)
	}
}

func TestBashPPTXMutationGuardMessage(t *testing.T) {
	if msg := bashPPTXMutationGuardMessage("bash", map[string]interface{}{
		"command": `python -c "import zipfile; z=zipfile.ZipFile('t2.pptx','w')"`,
	}, true); msg == "" {
		t.Fatalf("expected bash zipfile mutation on .pptx to be blocked in PPT workflow")
	}
	if msg := bashPPTXMutationGuardMessage("bash", map[string]interface{}{
		"command": `curl -sL https://example.com/a.png -o img1.png && curl -sL https://example.com/b.png -o img2.png`,
	}, true); msg != "" {
		t.Fatalf("expected batch image download via bash to be allowed, got: %s", msg)
	}
	if msg := bashPPTXMutationGuardMessage("bash", map[string]interface{}{
		"command": `ls -la t2.pptx`,
	}, true); msg != "" {
		t.Fatalf("expected read-only ls on .pptx to be allowed, got: %s", msg)
	}
	if msg := bashPPTXMutationGuardMessage("bash", map[string]interface{}{
		"command": `python -c "import zipfile; z=zipfile.ZipFile('t2.pptx','w')"`,
	}, false); msg != "" {
		t.Fatalf("expected non-PPT workflow to not be blocked by PPT guard, got: %s", msg)
	}
}

func TestWriteFilePPTXScriptGuardMessage(t *testing.T) {
	if msg := writeFilePPTXScriptGuardMessage("write_file", map[string]interface{}{
		"path":    "fix_ppt.py",
		"content": "import zipfile\nwith zipfile.ZipFile('t2.pptx', 'w') as z: pass",
	}, true); msg == "" {
		t.Fatalf("expected write_file Python script mutating .pptx to be blocked in PPT workflow")
	}
	if msg := writeFilePPTXScriptGuardMessage("write_file", map[string]interface{}{
		"path":    "notes.md",
		"content": "目标文件 t2.pptx 已生成",
	}, true); msg != "" {
		t.Fatalf("expected markdown notes referencing .pptx to be allowed, got: %s", msg)
	}
	if msg := writeFilePPTXScriptGuardMessage("write_file", map[string]interface{}{
		"path":    "download_imgs.py",
		"content": "# download images for t2.pptx\nimport urllib.request\nurllib.request.urlretrieve('https://example.com/a.png', 'a.png')\n",
	}, true); msg != "" {
		t.Fatalf("expected harmless image-download script mentioning .pptx in comment to be allowed, got: %s", msg)
	}
	if msg := writeFilePPTXScriptGuardMessage("write_file", map[string]interface{}{
		"path":    "fix_ppt.py",
		"content": "import zipfile\nwith zipfile.ZipFile('t2.pptx', 'w') as z: pass",
	}, false); msg != "" {
		t.Fatalf("expected non-PPT workflow write_file to be allowed, got: %s", msg)
	}
}

func TestLoopContextCraftToolBudgetAndIsolation(t *testing.T) {
	loopA := &LoopContext{ID: "loop-a"}
	loopB := &LoopContext{ID: "loop-b"}

	// Consecutive streak breaker at 3.
	for i := 0; i < maxCraftToolConsecutiveStreak; i++ {
		if msg := loopA.checkCraftToolBudget(); msg != "" {
			t.Fatalf("unexpected block at call %d: %s", i, msg)
		}
		loopA.recordCraftToolRun(5 * time.Second)
	}
	if msg := loopA.checkCraftToolBudget(); !strings.Contains(msg, "连续") {
		t.Fatalf("expected consecutive streak block, got: %q", msg)
	}
	// Resetting streak after productive office call allows the 4th call.
	loopA.resetCraftToolStreak()
	if msg := loopA.checkCraftToolBudget(); msg != "" {
		t.Fatalf("expected 4th call allowed after streak reset, got: %s", msg)
	}
	loopA.recordCraftToolRun(5 * time.Second)
	// Call count cap at 4.
	if msg := loopA.checkCraftToolBudget(); !strings.Contains(msg, "上限") {
		t.Fatalf("expected call-count cap block, got: %q", msg)
	}
	// Separate loop remains isolated.
	if msg := loopB.checkCraftToolBudget(); msg != "" {
		t.Fatalf("expected loopB to stay isolated from loopA, got: %s", msg)
	}
	// Cumulative elapsed cap at 120s.
	loopB.recordCraftToolRun(121 * time.Second)
	if msg := loopB.checkCraftToolBudget(); !strings.Contains(msg, "累计耗时") {
		t.Fatalf("expected elapsed cap block, got: %q", msg)
	}
	// Starting a new user turn on a reused chat LoopContext resets the budget.
	loopB.releaseTurnIterationExtension(50)
	if msg := loopB.checkCraftToolBudget(); msg != "" {
		t.Fatalf("expected craft_tool budget reset on new turn, got: %s", msg)
	}

	// Concurrent safety smoke test.
	loopC := &LoopContext{ID: "loop-c"}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = loopC.checkCraftToolBudget()
			loopC.recordCraftToolRun(time.Second)
		}()
	}
	wg.Wait()
}

func TestWithCraftToolRequestTrace(t *testing.T) {
	loop := &LoopContext{
		ID:        "chat-loop-1",
		iteration: 7,
		Runtime:   RuntimeContext{RequestID: "req-42"},
	}
	ctx := withCraftToolRequestTrace(context.Background(), "desktop-user", loop)
	trace, ok := llm.RequestTraceFromContext(ctx)
	if !ok {
		t.Fatalf("expected request trace on context")
	}
	if trace.Caller != "craft_tool" || trace.OwnerID != "desktop-user" || trace.RequestID != "req-42" || trace.LoopID != "chat-loop-1" || trace.Iteration != 7 {
		t.Fatalf("unexpected trace: %+v", trace)
	}
}

func TestInjectPPTArtifactAnchorIntoCheckpoint(t *testing.T) {
	before := []interface{}{
		map[string]interface{}{"role": "system", "content": "你是 PPT 制作专家"},
		map[string]interface{}{"role": "tool", "content": `{"id":"tpl-dark-01","usage":"已注册为导入模板 id=\"tpl-dark-01\"，后续直接调用 office"}`},
		map[string]interface{}{"role": "tool", "content": "已成功写入 PPTX 文件: D:\\work\\t2.pptx"},
	}
	after := []interface{}{
		map[string]interface{}{"role": "system", "content": "你是 PPT 制作专家"},
		map[string]interface{}{"role": "user", "content": "继续优化"},
	}
	out := injectPPTArtifactAnchorIntoCheckpoint(before, after)
	if len(out) != 3 {
		t.Fatalf("expected anchor message injected, got len=%d", len(out))
	}
	injected := out[1].(map[string]interface{})["content"].(string)
	if !strings.Contains(injected, "tpl-dark-01") || !strings.Contains(injected, `D:\work\t2.pptx`) {
		t.Fatalf("expected template ID and PPTX path in anchor, got: %s", injected)
	}
	// Idempotent on second pass.
	out2 := injectPPTArtifactAnchorIntoCheckpoint(before, out)
	if len(out2) != 3 {
		t.Fatalf("expected idempotent injection, got len=%d", len(out2))
	}

	// Follow-up turn without "ppt" keyword still recognizes PPT workflow via conversation anchor.
	loop := &LoopContext{ID: "chat-followup", Conversation: before}
	if !isPPTWorkflowContext("把第三页改好看点", loop) {
		t.Fatalf("expected follow-up turn with prior PPTX artifact to be recognized as PPT workflow")
	}
}

func TestInjectPPTArtifactAnchorIntoCheckpoint_MultiCheckpointPreservesAndMerges(t *testing.T) {
	// Simulate checkpoint #2 where earlier tool messages were already dropped
	// and only the checkpoint #1 system anchor + a new v2 PPTX tool result exist.
	beforeRound2 := []interface{}{
		map[string]interface{}{"role": "system", "content": "你是 PPT 制作专家"},
		map[string]interface{}{
			"role":    "system",
			"content": `[已保留PPT产物状态] 已导入模板ID=tpl-dark-01；已生成PPTX=D:\work\v1.pptx（继续修改请直接调整 data 并调用 office write_pptx，严禁用 craft_tool/bash 手改 .pptx）`,
		},
		map[string]interface{}{"role": "tool", "content": `已成功写入 PPTX 文件: D:\work\v2.pptx`},
	}

	// Case A: checkpoint #2 rebuilt after without the old system anchor.
	afterFresh := []interface{}{
		map[string]interface{}{"role": "system", "content": "你是 PPT 制作专家"},
		map[string]interface{}{"role": "user", "content": "继续调整"},
	}
	mergedFresh := injectPPTArtifactAnchorIntoCheckpoint(beforeRound2, afterFresh)
	if len(mergedFresh) != 3 {
		t.Fatalf("expected 3 messages after checkpoint #2, got %d", len(mergedFresh))
	}
	anchorA := mergedFresh[1].(map[string]interface{})["content"].(string)
	if !strings.Contains(anchorA, "tpl-dark-01") || !strings.Contains(anchorA, `D:\work\v1.pptx`) || !strings.Contains(anchorA, `D:\work\v2.pptx`) {
		t.Fatalf("expected merged anchor to retain tpl-dark-01, v1.pptx and v2.pptx, got: %s", anchorA)
	}

	// Case B: checkpoint #2 kept the stale system anchor -> should update in place without duplicating.
	afterStale := []interface{}{
		map[string]interface{}{"role": "system", "content": "你是 PPT 制作专家"},
		map[string]interface{}{
			"role":    "system",
			"content": `[已保留PPT产物状态] 已导入模板ID=tpl-dark-01；已生成PPTX=D:\work\v1.pptx（继续修改请直接调整 data 并调用 office write_pptx，严禁用 craft_tool/bash 手改 .pptx）`,
		},
		map[string]interface{}{"role": "user", "content": "继续调整"},
	}
	mergedStale := injectPPTArtifactAnchorIntoCheckpoint(beforeRound2, afterStale)
	if len(mergedStale) != 3 {
		t.Fatalf("expected stale anchor to be updated in place (len=3), got %d", len(mergedStale))
	}
	anchorB := mergedStale[1].(map[string]interface{})["content"].(string)
	if !strings.Contains(anchorB, "tpl-dark-01") || !strings.Contains(anchorB, `D:\work\v1.pptx`) || !strings.Contains(anchorB, `D:\work\v2.pptx`) {
		t.Fatalf("expected updated anchor to contain tpl-dark-01, v1.pptx and v2.pptx, got: %s", anchorB)
	}
}
