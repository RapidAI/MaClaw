import { describe, expect, it } from "vitest";
import {
    buildBubaoMentionCandidates,
    filterBubaoMentionCandidates,
    findActiveMentionQuery,
    insertBubaoMention,
    resolveSubmittedMentions,
} from "../bubaoMention";
import type { BubaoCatalogTask } from "../bubaoBoard";
import type { StewardTask } from "../bubaoSteward";

describe("bubaoMention", () => {
    const catalog: BubaoCatalogTask[] = [
        {
            name: "已完成日报",
            project_path: "D:/tasks/daily-report",
            working_dir: "D:/work/reports",
            status: "已完成",
            last_activity: "2026-12-25T10:00:00Z",
        },
        {
            name: "Q4 规划方案",
            project_path: "D:/tasks/q4-plan",
            working_dir: "D:/work/planning",
            status: "进行中",
            last_activity: "2026-12-25T12:00:00Z",
        },
        {
            name: "贪吃蛇游戏",
            project_path: "D:/tasks/snake",
            working_dir: "D:/work/snake-cpp",
            status: "已暂停",
            last_activity: "2026-12-25T11:00:00Z",
        },
    ];

    it("merges catalog and steward tasks, deduplicates by path, and sorts active first", () => {
        const stewardTasks: StewardTask[] = [
            {
                id: "t1",
                name: "贪吃蛇游戏",
                goal: "写个贪吃蛇",
                status: "进行中",
                projectPath: "D:\\tasks\\snake",
                recency: Date.parse("2026-12-25T13:00:00Z"),
            } as StewardTask,
            {
                id: "t2",
                name: "新排期任务",
                goal: "检查构建",
                status: "排队中",
                projectPath: "D:/tasks/build-check",
                recency: Date.parse("2026-12-25T09:00:00Z"),
            } as StewardTask,
        ];

        const candidates = buildBubaoMentionCandidates(catalog, stewardTasks, []);
        expect(candidates.map((c) => c.name)).toEqual([
            "贪吃蛇游戏",
            "Q4 规划方案",
            "新排期任务",
            "已完成日报",
        ]);
        expect(candidates[0].status).toBe("进行中");
    });

    it("detects active @ queries at valid boundaries and ignores emails or post-space text", () => {
        expect(findActiveMentionQuery("@", 1)).toEqual({ start: 0, end: 1, query: "" });
        expect(findActiveMentionQuery("@贪吃", 3)).toEqual({ start: 0, end: 3, query: "贪吃" });
        expect(findActiveMentionQuery("帮我看看 @Q4", 8)).toEqual({ start: 5, end: 8, query: "Q4" });
        expect(findActiveMentionQuery("@任务A 停止", 7)).toBeNull();
        expect(findActiveMentionQuery("foo@example.com", 15)).toBeNull();
    });

    it("filters by name, space-insensitive name, project directory, and status", () => {
        const candidates = buildBubaoMentionCandidates(catalog, [], []);
        expect(filterBubaoMentionCandidates(candidates, "").length).toBe(3);
        expect(filterBubaoMentionCandidates(candidates, "q4规划").map((c) => c.name)).toEqual(["Q4 规划方案"]);
        expect(filterBubaoMentionCandidates(candidates, "snake-cpp").map((c) => c.name)).toEqual(["贪吃蛇游戏"]);
        expect(filterBubaoMentionCandidates(candidates, "已暂停").map((c) => c.name)).toEqual(["贪吃蛇游戏"]);
        expect(filterBubaoMentionCandidates(candidates, "不存在的任务")).toEqual([]);
    });

    it("inserts selected mention cleanly and resolves single/multiple mentions on submit", () => {
        const candidates = buildBubaoMentionCandidates(catalog, [], []);
        const active = findActiveMentionQuery("@贪", 2)!;
        const snake = candidates.find((c) => c.name === "贪吃蛇游戏")!;
        const q4 = candidates.find((c) => c.name === "Q4 规划方案")!;

        const inserted = insertBubaoMention("@贪", active, snake);
        expect(inserted.nextText).toBe("@贪吃蛇游戏 ");
        expect(inserted.nextCaret).toBe("@贪吃蛇游戏 ".length);

        // Mention-only -> commandText is empty
        const onlyMention = resolveSubmittedMentions(inserted.nextText, [inserted.selection], candidates);
        expect(onlyMention.mentions.map((m) => m.projectPath)).toEqual(["D:/tasks/snake"]);
        expect(onlyMention.commandText).toBe("");

        // Multiple mentions + command
        const multiText = `@贪吃蛇游戏 @Q4 规划方案 都暂停一下`;
        const multi = resolveSubmittedMentions(
            multiText,
            [
                inserted.selection,
                { token: `@${q4.name}`, name: q4.name, projectPath: q4.projectPath, status: q4.status, workingDir: q4.workingDir },
            ],
            candidates,
        );
        expect(multi.mentions.map((m) => m.name)).toEqual(["Q4 规划方案", "贪吃蛇游戏"]);
        expect(multi.commandText).toBe("都暂停一下");

        // Deleted mention from text -> dropped
        const deleted = resolveSubmittedMentions("随便聊聊", [inserted.selection], candidates);
        expect(deleted.mentions).toEqual([]);
        expect(deleted.commandText).toBe("随便聊聊");

        // Prefix collision: @贪吃蛇 must not match inside @贪吃蛇游戏
        const shortSel = { token: "@贪吃蛇", name: "贪吃蛇", projectPath: "D:/tasks/snake-short", status: "进行中", workingDir: "" };
        const edited = resolveSubmittedMentions("@贪吃蛇游戏 暂停", [shortSel], candidates);
        expect(edited.mentions.map((m) => m.projectPath)).toEqual(["D:/tasks/snake"]);
        expect(edited.commandText).toBe("暂停");

        // Punctuation-only remainder after mention counts as mention-only
        const punctOnly = resolveSubmittedMentions("@贪吃蛇游戏，。！", [inserted.selection], candidates);
        expect(punctOnly.mentions.map((m) => m.projectPath)).toEqual(["D:/tasks/snake"]);
        expect(punctOnly.commandText).toBe("");
    });
});
