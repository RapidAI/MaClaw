import { describe, expect, it } from "vitest";
import type { ChatMessage } from "../useAIAssistant";
import {
    coalesceCodingAgentToolLifecycle,
    codingProgressOwnedByTimeline,
    codingTimelineOwnedProgressTexts,
    compactCodingAgentProgressMessages,
    groupCodingAgentProgressForRender,
    latestCodingToolTrailAt,
    retainAssistantProgressText,
} from "../compactCodingAgentProgressMessages";
import { isCodingAgentBoardProgressContent, isCodingWorkbenchStatusLine, reasoningHasCodingStatusMilestone, stripCodingAgentAuditSections, stripCodingWorkbenchStatusReasoning, stripLeadingCodingWorkbenchStatus } from "../codingAgentUserFinish";

const message = (id: string, content: string): ChatMessage => ({
    id,
    role: "progress",
    content,
    timestamp: 1,
});

describe("compactCodingAgentProgressMessages", () => {
    it("keeps critical quality failures from the latest coding turn", () => {
        const messages = [
            message("start", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"running","task_id":"T1","title":"Fix task","run_id":"run-1","turn_id":"turn-1"}'),
            message("quality", 'Coding Agent Event: {"version":1,"agent":"coding","event":"quality_summary","phase":"result","task_id":"T1","title":"Fix task","run_id":"run-1","turn_id":"turn-1","outcome":"failed","summary":"verification not run","count":1}'),
            message("diff", 'Coding Agent Event: {"version":1,"agent":"coding","event":"diff_summary","phase":"result","task_id":"T1","title":"Fix task","run_id":"run-1","turn_id":"turn-1","detail":"2 files","count":2}'),
        ];

        // Audit banners stay off the chat trail; keep the file-change card.
        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["diff"]);
    });

    it("does not keep non-critical summaries or older-turn failures", () => {
        const messages = [
            message("old-quality", 'Coding Agent Event: {"version":1,"agent":"coding","event":"quality_summary","phase":"result","task_id":"T1","title":"Old task","run_id":"run-1","turn_id":"turn-1","outcome":"failed","summary":"verification not run","count":1}'),
            message("new-quality-pass", 'Coding Agent Event: {"version":1,"agent":"coding","event":"quality_summary","phase":"result","task_id":"T2","title":"New task","run_id":"run-2","turn_id":"turn-2","outcome":"passed","summary":"clean","count":0}'),
            message("new-diff", 'Coding Agent Event: {"version":1,"agent":"coding","event":"diff_summary","phase":"result","task_id":"T2","title":"New task","run_id":"run-2","turn_id":"turn-2","detail":"1 file","count":1}'),
        ];

        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["new-diff"]);
    });

    it("keeps ordinary messages around compacted progress rows", () => {
        const messages = [
            { ...message("user", "Please fix this"), role: "user" as const },
            message("running", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"running","task_id":"T1","title":"Fix task","turn_id":"turn-1"}'),
            message("quality", 'Coding Agent Event: {"version":1,"agent":"coding","event":"quality_summary","phase":"result","task_id":"T1","title":"Fix task","turn_id":"turn-1","outcome":"failed","summary":"verification not run","count":1}'),
            { ...message("assistant", "I will summarize the failure."), role: "assistant" as const },
        ];

        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["user", "running", "assistant"]);
    });

    it("keeps a recent tool trail for the latest turn (not only failures)", () => {
        const messages = [
            message("t1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file","outcome":"success"}'),
            message("t2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"go test"}'),
            message("t3", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"where cl.exe"}'),
        ];
        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["t1", "t2", "t3"]);
    });

    it("drops diff_updated when a write/edit tool already covers the file", () => {
        const messages = [
            message("write", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file","outcome":"success","files":["hello_world.cpp"],"added":8,"removed":0}'),
            message("diff", 'Coding Agent Event: {"version":1,"agent":"coding","event":"diff_updated","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"Edited hello_world.cpp (+8 -0)","files":["hello_world.cpp"]}'),
            message("bash", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"cl"}'),
        ];
        expect(coalesceCodingAgentToolLifecycle(messages).map((m) => m.id)).toEqual(["write", "bash"]);
    });

    it("drops diff_summary when a write/edit tool already covers the files", () => {
        const messages = [
            message("write", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file","outcome":"success","files":["hello_world.cpp"],"added":8,"removed":0}'),
            message("summary", 'Coding Agent Event: {"version":1,"agent":"coding","event":"diff_summary","phase":"result","task_id":"T1","title":"Fix","turn_id":"turn-1","files":["hello_world.cpp"],"file_changes":[{"path":"hello_world.cpp","added":8,"removed":0}]}'),
            message("bash", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"cl"}'),
        ];
        expect(coalesceCodingAgentToolLifecycle(messages).map((m) => m.id)).toEqual(["write", "bash"]);
    });

    it("coalesces tool_started into tool_finished for the same tool", () => {
        const messages = [
            message("start-bash", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash"}'),
            message("fin-bash", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"go test","duration_ms":1200}'),
            message("start-write", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file"}'),
        ];
        expect(coalesceCodingAgentToolLifecycle(messages).map(m => m.id)).toEqual(["fin-bash", "start-write"]);
        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["fin-bash", "start-write"]);
    });

    it("drops intermediate task_status when tool lines exist", () => {
        const messages = [
            message("status", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1"}'),
            message("tool", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
        ];
        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["tool"]);
    });

    it("keeps terminal task_status after tools so phase is not stuck on running", () => {
        const messages = [
            message("running", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1"}'),
            message("tool", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
            message("done", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"completed","task_id":"T1","title":"Fix","turn_id":"turn-1"}'),
        ];
        expect(compactCodingAgentProgressMessages(messages).map(m => m.id)).toEqual(["tool", "done"]);
        expect(coalesceCodingAgentToolLifecycle(messages).map(m => m.id)).toEqual(["tool", "done"]);
    });

    it("pairs multiple same-name tools LIFO when coalescing starts", () => {
        const messages = [
            message("s1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash"}'),
            message("f1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
            message("s2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash"}'),
            message("f2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"cl"}'),
        ];
        expect(coalesceCodingAgentToolLifecycle(messages).map(m => m.id)).toEqual(["f1", "f2"]);
    });

    it("caps the tool trail after coalesce without retaining older failures", () => {
        const messages = Array.from({ length: 21 }, (_, i) =>
            message(
                `ok-${i}`,
                `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"echo ${i}"}`,
            ),
        );
        messages.unshift(
            message(
                "old-fail",
                'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"cl"}',
            ),
        );
        const ids = compactCodingAgentProgressMessages(messages).map((m) => m.id);
        expect(ids).not.toContain("old-fail");
        expect(ids.filter((id) => id.startsWith("ok-")).length).toBe(20);
    });

    it("does not retain older critical tool failures", () => {
        const fails = Array.from({ length: 10 }, (_, i) =>
            message(
                `fail-${i}`,
                `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"cmd ${i}"}`,
            ),
        );
        const oks = Array.from({ length: 21 }, (_, i) =>
            message(
                `ok-${i}`,
                `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"echo ${i}"}`,
            ),
        );
        const ids = compactCodingAgentProgressMessages([...fails, ...oks]).map((m) => m.id);
        const keptFails = ids.filter((id) => id.startsWith("fail-"));
        expect(keptFails.length).toBe(0);
        expect(ids.filter((id) => id.startsWith("ok-")).length).toBe(20);
    });

    it("does not retain older diagnostic probes outside the recent window", () => {
        const probes = Array.from({ length: 8 }, (_, i) =>
            message(
                `probe-${i}`,
                `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"where.exe cl.exe","severity":"diagnostic"}`,
            ),
        );
        const realFail = message(
            "real-fail",
            'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"go test ./..."}',
        );
        const oks = Array.from({ length: 21 }, (_, i) =>
            message(
                `ok-${i}`,
                `Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success","command":"echo ${i}"}`,
            ),
        );
        const ids = compactCodingAgentProgressMessages([...probes, realFail, ...oks]).map((m) => m.id);
        expect(ids).not.toContain("real-fail");
        expect(ids.filter((id) => id.startsWith("probe-")).length).toBe(0);
    });

    it("hides audit banners and keeps the tool trail plus terminal status", () => {
        const messages = [
            message("tool-1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"read_file","outcome":"success"}'),
            message("summary-1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"exploration_summary","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","outcome":"missing"}'),
            message("tool-2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file","outcome":"success"}'),
            message("summary-2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"quality_summary","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","outcome":"failed"}'),
            message("summary-3", 'Coding Agent Event: {"version":1,"agent":"coding","event":"command_summary","phase":"result","task_id":"T1","title":"Fix","turn_id":"turn-1","outcome":"failed","summary":"1 failed"}'),
            message("tool-3", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
            message("done", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"completed","task_id":"T1","title":"Fix","turn_id":"turn-1"}'),
        ];

        expect(compactCodingAgentProgressMessages(messages).map((m) => m.id)).toEqual([
            "tool-1",
            "tool-2",
            "tool-3",
            "done",
        ]);
    });

    it("groups consecutive coding progress into a feed item (including singles)", () => {
        const messages = [
            { ...message("user", "hi"), role: "user" as const },
            message("t1", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"failed","command":"cl"}'),
            message("t2", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"write_file","outcome":"success"}'),
            { ...message("assistant", "done"), role: "assistant" as const },
        ];
        const grouped = groupCodingAgentProgressForRender(messages);
        expect(grouped.map((g) => g.kind)).toEqual(["message", "coding-feed", "message"]);
        if (grouped[1].kind === "coding-feed") {
            expect(grouped[1].messages.map((m) => m.id)).toEqual(["t1", "t2"]);
        }

        const single = groupCodingAgentProgressForRender([messages[1]]);
        expect(single.map((g) => g.kind)).toEqual(["coding-feed"]);
    });

    it("keeps mid-turn engineer notes and drops leftover audit notes", () => {
        const messages = [
            message("note-ok", 'Coding Agent Event: {"version":1,"agent":"coding","event":"assistant_note","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"Compiling the new hello world."}'),
            message("note-audit", 'Coding Agent Event: {"version":1,"agent":"coding","event":"assistant_note","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"## 执行报告 总计：1"}'),
            message("tool", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
            message("done", 'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"completed","task_id":"T1","title":"Fix","turn_id":"turn-1"}'),
        ];
        expect(compactCodingAgentProgressMessages(messages).map((m) => m.id)).toEqual([
            "note-ok",
            "tool",
            "done",
        ]);
    });

    it("does not merge scoped historical turns into an unscoped latest event", () => {
        const messages = [
            message(
                "old-scoped",
                'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Old","turn_id":"turn-old","detail":"bash","outcome":"failed","command":"go test"}',
            ),
            // Latest has no turn/task identifiers (malformed / partial) — must not revive turn-old.
            message(
                "unscoped",
                'Coding Agent Event: {"version":1,"agent":"coding","event":"task_status","phase":"running","title":"Now"}',
            ),
        ];
        expect(compactCodingAgentProgressMessages(messages).map((m) => m.id)).toEqual(["unscoped"]);
    });

    it("keeps a stable feed key across streaming tool events in the same turn", () => {
        const a = message(
            "a",
            'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-99","detail":"bash","outcome":"success"}',
        );
        const b = message(
            "b",
            'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-99","detail":"write_file","outcome":"success"}',
        );
        const g1 = groupCodingAgentProgressForRender([a]);
        const g2 = groupCodingAgentProgressForRender([a, b]);
        expect(g1[0].kind).toBe("coding-feed");
        expect(g2[0].kind).toBe("coding-feed");
        if (g1[0].kind === "coding-feed" && g2[0].kind === "coding-feed") {
            expect(g1[0].key).toBe(g2[0].key);
            expect(g1[0].key).toBe("feed-turn-turn-99");
        }
    });

    it("drops workbench board banners and keeps coding-agent trail lines", () => {
        const messages = [
            message("banner", "全功能编程工作台：开始执行"),
            message("checklist", "执行步骤：\n☐ T1 write files"),
            message("step", "T1/2: write files"),
            message("tool", 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"running","task_id":"T1","title":"Fix","turn_id":"turn-1","detail":"bash","outcome":"success"}'),
        ];
        expect(compactCodingAgentProgressMessages(messages).map((m) => m.id)).toEqual(["tool"]);
        expect(isCodingAgentBoardProgressContent("全功能远程编程：使用 SSH 会话 ssh_1 开始执行")).toBe(true);
        expect(isCodingAgentBoardProgressContent("Coding Agent: running T1 - write files")).toBe(false);
        expect(isCodingAgentBoardProgressContent("正在生成报告")).toBe(false);
    });

    it("lets the next continuation keep a tool row the previous answer does not show", () => {
        const finished = 'Coding Agent Event: {"agent":"coding","event":"tool_finished","detail":"bash","command":"cmake --build build"}';
        const next = 'Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"build\\\\build_now.cmd --clean-first"}';
        const concluded = [
            { kind: "thinking", content: "基线已经对齐。" },
            { kind: "progress", content: finished },
        ];
        expect(codingProgressOwnedByTimeline(concluded, finished)).toBe(true);
        expect(codingProgressOwnedByTimeline(concluded, next)).toBe(false);
        expect(codingProgressOwnedByTimeline(undefined, next)).toBe(false);
        expect(codingProgressOwnedByTimeline([], next)).toBe(false);
        expect(codingProgressOwnedByTimeline(concluded, "普通进度")).toBe(false);
        const owned = codingTimelineOwnedProgressTexts(concluded);
        expect(owned.has(finished)).toBe(true);
        expect(owned.has(next)).toBe(false);
    });

    it("keeps a transcript tool row newer than the painted Read/Edit/$ line", () => {
        const transcript = "工具 · 执行命令 (bash)\nbuild\\build_now.cmd --clean-first";
        const finished = 'Coding Agent Event: {"agent":"coding","event":"tool_finished","detail":"bash","command":"cmake --build build"}';
        const next = 'Coding Agent Event: {"agent":"coding","event":"tool_started","detail":"bash","command":"build\\\\build_now.cmd --clean-first"}';
        const status = 'Coding Agent Event: {"agent":"coding","event":"task_status","phase":"running","task_id":"T1"}';
        const concludedTimeline = [
            { kind: "progress" as const, content: finished, timestamp: 100 },
        ];
        const owned = codingTimelineOwnedProgressTexts(concludedTimeline);
        expect(latestCodingToolTrailAt(concludedTimeline, [{ content: status, timestamp: 250 }])).toBe(100);
        expect(latestCodingToolTrailAt(undefined, [{ role: "progress", content: next, timestamp: 180 }])).toBe(180);
        expect(latestCodingToolTrailAt(concludedTimeline, [{ content: transcript, timestamp: 200 }])).toBe(100);
        expect(retainAssistantProgressText(transcript, owned, 100, 200, [])).toBe(true);
        expect(retainAssistantProgressText(transcript, owned, 150, 100, [])).toBe(false);
        expect(retainAssistantProgressText(transcript, owned, 200, 200, [])).toBe(false);
        expect(retainAssistantProgressText(next, owned, 200, 200, [])).toBe(true);
        expect(retainAssistantProgressText("普通进度", owned, 200, 50, [])).toBe(true);
        expect(retainAssistantProgressText(transcript, owned, 100, 200, [
            { role: "assistant", toolCalls: [{ id: "1", name: "bash", action: "执行命令", detail: "build\\build_now.cmd --clean-first" }] },
        ])).toBe(false);
    });
});

describe("stripCodingAgentAuditSections", () => {
    it("cuts streamed audit and plan-board headings from assistant text", () => {
        expect(stripCodingAgentAuditSections("Created hello.cpp.\n\n## 验证结果\ncl passed\n\n## 涉及文件\nhello.cpp")).toBe("Created hello.cpp.");
        expect(stripCodingAgentAuditSections("Created hello.cpp.\n\n### T2: build\n状态: success")).toBe("Created hello.cpp.");
        expect(stripCodingAgentAuditSections("Created hello.cpp.\n\n## Summary\nall good")).toBe("Created hello.cpp.\n\n## Summary\nall good");
    });

    it("keeps pending plan-approval steps", () => {
        const card = "## \u9700\u8981\u786e\u8ba4\u6267\u884c\u8ba1\u5212\n\nTwo steps.\n\n### T1: write\n### T2: build\n\n`/plan approve`";
        expect(stripCodingAgentAuditSections(card)).toBe(card);
    });
});

describe("stripCodingWorkbenchStatusReasoning", () => {
    it("drops chat status bullets including the early acknowledgement", () => {
        const reasoning = "\u2022 \u6536\u5230\uff0c\u6b63\u5728\u5904\u7406\n\u2022 Task received\nI'll write hello.cpp.";
        expect(reasoningHasCodingStatusMilestone(reasoning)).toBe(true);
        expect(stripCodingWorkbenchStatusReasoning(reasoning)).toBe("I'll write hello.cpp.");
        expect(stripCodingWorkbenchStatusReasoning("\u2022 \u6536\u5230\uff0c\u6b63\u5728\u5904\u7406")).toBe("");
        expect(stripCodingWorkbenchStatusReasoning("\u6536\u5230\uff0c\u6b63\u5728\u5904\u7406")).toBe("");
        expect(stripCodingWorkbenchStatusReasoning("[Status] Task received")).toBe("");
        expect(stripCodingWorkbenchStatusReasoning("已接收任务，正在准备执行路径")).toBe("");
        expect(stripCodingWorkbenchStatusReasoning("• 执行环境已就绪\n• 正在分析任务并开始处理\nI'll write hello.cpp.")).toBe("I'll write hello.cpp.");
        expect(stripCodingWorkbenchStatusReasoning("[Status] Analyzing the task and starting work")).toBe("");
        expect(stripCodingWorkbenchStatusReasoning("[status] Task received")).toBe("");
    });
});

describe("stripLeadingCodingWorkbenchStatus", () => {
    it("drops a leading status run but keeps a later quoted status line", () => {
        const body = [
            "• 执行环境已就绪",
            "• 正在分析任务并开始处理",
            "",
            "泸州菜和成都菜同属川菜，但风格差异挺明显：",
            "有人把“执行环境已就绪”写进了正文，这行必须保留。",
        ].join("\n");
        const stripped = stripLeadingCodingWorkbenchStatus(body);
        expect(stripped.startsWith("泸州菜和成都菜同属川菜")).toBe(true);
        expect(stripped).toContain("有人把“执行环境已就绪”写进了正文，这行必须保留。");
    });

    it("does not treat an official line that only shares a status prefix as a host bullet", () => {
        const answer = "正在分析任务的复杂之处\n然后给出结论。";
        expect(stripLeadingCodingWorkbenchStatus(answer)).toBe(answer);
        expect(stripCodingWorkbenchStatusReasoning(answer)).toBe(answer);
    });

    it("matches the line-split strip for breaks, trailing newlines, and a repeated call", () => {
        const legacy = (text: string) => {
            const lines = (text || "").split(/\r?\n/);
            let index = 0;
            while (index < lines.length) {
                const trimmed = lines[index].trim();
                if (!trimmed || isCodingWorkbenchStatusLine(lines[index])) {
                    index += 1;
                    continue;
                }
                break;
            }
            return lines.slice(index).join("\n").replace(/^\n+|\n+$/g, "");
        };
        const samples = [
            "",
            "Hello",
            "Hello\n",
            "Hello\n\n",
            "\nHello",
            "\n\nHello\n",
            "Hello\r\nworld",
            "Hello\rworld",
            "Hello\r\n",
            "\r\nHello\r\n",
            "• 执行环境已就绪",
            "• 执行环境已就绪\r\n正文",
            "• 执行环境已就绪\n\n正文\n",
            "  \nHello",
            "Hello\n• 执行环境已就绪\nmore",
            "已接收任务，正在准备执行路径\nHello",
            "正在分析任务的复杂之处\n然后给出结论。\n",
        ];
        for (const sample of samples) {
            expect(stripLeadingCodingWorkbenchStatus(sample)).toBe(legacy(sample));
        }
        const stable = "正在分析任务的复杂之处\n然后给出结论。";
        const withStatus = "• 执行环境已就绪\r\nI'll write hello.cpp.\n";
        expect(stripCodingWorkbenchStatusReasoning(stable)).toBe(legacyStatus(stable));
        expect(stripCodingWorkbenchStatusReasoning(stable)).toBe(legacyStatus(stable));
        expect(stripCodingWorkbenchStatusReasoning(withStatus)).toBe(legacyStatus(withStatus));
        expect(stripCodingWorkbenchStatusReasoning(withStatus)).toBe(legacyStatus(withStatus));
    });

    it("recognizes the current English milestone sentences from corelib/i18n", () => {
        // Kept in step with the "en" table in corelib/i18n/i18n.go (MsgStatus*):
        // these are emitted verbatim as "[Status] …" and must still classify.
        const sentences = [
            "Task received",
            "Task received — preparing the execution path",
            "Session checked — preparing context",
            "Session ready — choosing how to run",
            "Context ready — starting the task",
            "Matched a direct action — working on it",
            "Taking the fast path — building the request",
            "Taking the full path — building the request",
            "Preparing the model request",
            "Model request sent — waiting for the response",
            "Preparing the execution path",
            "Execution environment is ready",
            "Syncing conversation context",
            "Analyzing the task",
            // History rendered by an older build: still a milestone.
            "Synchronizing conversation context",
            "Task received, preparing the execution path",
        ];
        for (const sentence of sentences) {
            expect(isCodingWorkbenchStatusLine(`[Status] ${sentence}`)).toBe(true);
            expect(isCodingWorkbenchStatusLine(`• ${sentence}`)).toBe(true);
        }
        expect(isCodingWorkbenchStatusLine("Analyzing the task's complexity")).toBe(false);
    });
});

function legacyStatus(text: string): string {
    const kept = (text || "").split(/\r?\n/).filter((line) => !isCodingWorkbenchStatusLine(line));
    return kept.join("\n").replace(/^\n+|\n+$/g, "");
}
