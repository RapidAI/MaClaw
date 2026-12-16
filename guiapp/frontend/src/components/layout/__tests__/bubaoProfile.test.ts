import { describe, expect, it } from "vitest";
import {
    bubaoProfileBriefingIsSpent,
    bubaoProfileCardRetired,
    bubaoProfileFreeTextOpen,
    bubaoProfileNewestProject,
    bubaoProfilePathTaken,
    bubaoProfileProjectId,
    bubaoProfileProjectNames,
    bubaoProfileScenarioLabel,
    bubaoProfileScenarios,
    bubaoProfileSummary,
    bubaoProfileUnionPaths,
    bubaoProfileUseDecision,
    normalizeBubaoProfileBriefing,
    type BubaoProfileBriefing,
} from "../bubaoProfile";

// 布宝的用户画像卡（前端这一侧）。
//
// 这份模块是后端那张卡的前端形状：读得懂就是一张卡，读不懂就没有 ——
// 宁可不出，也不出一张半张的卡。

const wire = {
    key: "profile-2026-12-10-abcdef",
    greeting: "这台机器上有 3 个项目，最近在动「天气看板」。",
    source: "model",
    generated_at: "2026-12-10T04:00:00Z",
    profile: {
        project_count: 2,
        projects: [
            { name: "天气看板", path: "D:/work/weather", kind: "coding_dev", tags: ["go", "docker"], artifacts: ["weather.pdf"], has_output: true },
            { name: "报表工具", path: "D:/work/report", kind: "coding_dev", tags: ["go"] },
        ],
        focus: "自己手动发起的小活儿",
        threads: ["自己手动发起的小活儿"],
        stalled: ["报表工具"],
        habits: ["你反复在做同一类活：自己手动发起的小活儿（2 个项目都有）", "这几个项目里只有 1 个做出了东西（开了 2 个）"],
        tendency: "你眼下更缺的是把手上这些收尾，不是再开新的。",
        facts: ["项目「天气看板」（目录 D:/work/weather）：类型 自己手动发起的小活儿"],
    },
    suggestions: [
        { title: "把「天气看板」的部署说明补齐", why: "它最近在动，但产出还没写清", prompt: "在「天气看板」里补一份部署说明。", project_path: "D:/work/weather", project_name: "天气看板" },
    ],
};

describe("布宝的画像卡", () => {
    it("后端那张卡读成前端用的样子", () => {
        const briefing = normalizeBubaoProfileBriefing(wire);
        expect(briefing).not.toBeNull();
        expect(briefing?.key).toBe("profile-2026-12-10-abcdef");
        expect(briefing?.greeting).toContain("天气看板");
        expect(briefing?.suggestions).toHaveLength(1);
        expect(briefing?.suggestions[0].title).toBe("把「天气看板」的部署说明补齐");
        expect(briefing?.suggestions[0].why).toContain("产出还没写清");
        expect(briefing?.suggestions[0].project_path).toBe("D:/work/weather");
        expect(briefing?.profile.projects).toHaveLength(2);
        expect(briefing?.profile.threads).toEqual(["自己手动发起的小活儿"]);
        // 习惯与倾向是画像的内核：用户要看见自己是怎么干活的。
        expect(briefing?.profile.habits).toHaveLength(2);
        expect(briefing?.profile.habits?.[0]).toContain("反复在做同一类活");
        expect(briefing?.profile.tendency).toContain("收尾");
    });

    it("读不懂就是没有：没有键、没有建议，都不算一张卡", () => {
        expect(normalizeBubaoProfileBriefing(null)).toBeNull();
        expect(normalizeBubaoProfileBriefing({})).toBeNull();
        expect(normalizeBubaoProfileBriefing({ key: "k", suggestions: [] })).toBeNull();
        // 建议缺了要发给任务的那句话，也不算数。
        expect(normalizeBubaoProfileBriefing({
            key: "k",
            suggestions: [{ title: "做点什么", why: "因为", prompt: "" }],
        })).toBeNull();
    });

    it("摘要说的是这份画像本身：几个项目、什么主线", () => {
        const briefing = normalizeBubaoProfileBriefing(wire);
        // 组件把界面语言带进来：中文界面读到「N 个项目」。
        const summary = bubaoProfileSummary(briefing!, "zh-Hans");
        expect(summary).toContain("2 个项目");
        expect(summary).toContain("自己手动发起的小活儿");
        // 摘要不再摆一遍习惯：同一句话说两遍就是噪声。
        expect(summary).not.toContain("反复出现");
        // 英文界面读到的不是「N 个项目」；focus 是画像自己的取值，保留原文。
        const english = bubaoProfileSummary(briefing!, "en");
        expect(english).toContain("2 projects");
        expect(english).toContain("自己手动发起的小活儿");
    });

    it("卡用过了就是用过了：接下了哪一条、或者跳过了", () => {
        const briefing = normalizeBubaoProfileBriefing(wire)!;
        expect(bubaoProfileBriefingIsSpent(briefing)).toBe(false);
        expect(bubaoProfileBriefingIsSpent({ ...briefing, picked: "把「天气看板」的部署说明补齐" })).toBe(true);
        expect(bubaoProfileBriefingIsSpent({ ...briefing, skipped: true })).toBe(true);
    });

    it("画像里的项目名字摆出来，供卡片说明依据", () => {
        const briefing = normalizeBubaoProfileBriefing(wire)!;
        expect(bubaoProfileProjectNames(briefing)).toEqual(["天气看板", "报表工具"]);
    });

    it("用过按目录记：点一条只锁这个目录，自写还在，同目录则拒绝", () => {
        const briefing = normalizeBubaoProfileBriefing(wire)!;
        briefing.profile.projects = [
            { name: "天气看板", path: "D:/work/weather", last_activity: "2026-12-01T00:00:00Z" },
            { name: "报表工具", path: "D:/work/report", last_activity: "2026-12-09T08:00:00Z" },
        ];
        briefing.suggestions = [
            ...briefing.suggestions,
            {
                title: "给「报表工具」补一份 README",
                why: "它还没写说明",
                prompt: "在「报表工具」里整理一份 README。",
                project_path: "D:/work/report",
                project_name: "报表工具",
            },
        ];
        const weather = briefing.suggestions[0];
        const pick = bubaoProfileUseDecision(briefing, { kind: "suggestion", suggestion: weather });
        expect(pick.send).toBe(true);
        expect(pick.workingDir).toBe("D:/work/weather");
        expect(pick.mark?.picked_paths).toEqual([bubaoProfileProjectId("D:/work/weather", "天气看板")]);
        expect(pick.mark?.free_text_used).toBeUndefined();
        const taken: BubaoProfileBriefing = {
            ...briefing,
            picked: pick.mark?.picked,
            picked_paths: pick.mark?.picked_paths,
        };
        expect(bubaoProfileBriefingIsSpent(taken)).toBe(false);
        expect(bubaoProfilePathTaken(taken, "d:/work/weather")).toBe(true);
        expect(bubaoProfilePathTaken(taken, "D:/work/report")).toBe(false);
        expect(bubaoProfileFreeTextOpen(taken)).toBe(true);
        const again = bubaoProfileUseDecision(taken, { kind: "suggestion", suggestion: weather });
        expect(again.send).toBe(false);
        expect(again.mark).toBeUndefined();
        const rewritten: BubaoProfileBriefing = {
            ...taken,
            suggestions: taken.suggestions.map((item) =>
                item.project_path === "D:/work/weather" ? { ...item, title: "换成一句新标题" } : item,
            ),
        };
        expect(bubaoProfilePathTaken(rewritten, "D:/work/weather")).toBe(true);
        const newest = bubaoProfileNewestProject(briefing.profile.projects);
        expect(newest?.path).toBe("D:/work/report");
        const typed = bubaoProfileUseDecision(taken, { kind: "free_text", text: "把说明补上" });
        expect(typed.send).toBe(true);
        expect(typed.workingDir).toBe("D:/work/report");
        expect(typed.mark?.free_text_used).toBe(true);
        expect(typed.mark?.picked_paths).toBeUndefined();
        const sameDir: BubaoProfileBriefing = {
            ...briefing,
            picked_paths: ["D:/work/report"],
        };
        const refused = bubaoProfileUseDecision(sameDir, { kind: "free_text", text: "再写一句" });
        expect(refused.send).toBe(false);
        expect(refused.mark).toBeUndefined();
        expect(bubaoProfileFreeTextOpen(sameDir)).toBe(true);
    });

    it("跳过整张作废；旧的整卡已接下把编号和自写都锁上", () => {
        const briefing = normalizeBubaoProfileBriefing(wire)!;
        const skip = bubaoProfileUseDecision(briefing, { kind: "skip" });
        expect(skip.send).toBe(false);
        expect(skip.mark?.skipped).toBe(true);
        const skipped = { ...briefing, skipped: true };
        expect(bubaoProfileCardRetired(skipped)).toBe(true);
        expect(bubaoProfileFreeTextOpen(skipped)).toBe(false);
        expect(bubaoProfileUseDecision(skipped, { kind: "free_text", text: "还想写" }).send).toBe(false);
        const legacy = { ...briefing, picked: "把「天气看板」的部署说明补齐" };
        expect(bubaoProfileBriefingIsSpent(legacy)).toBe(true);
        expect(bubaoProfilePathTaken(legacy, "D:/work/weather")).toBe(true);
        expect(bubaoProfileFreeTextOpen(legacy)).toBe(false);
    });

    it("自写目录就是开场白那个最近活动的项目，空话不发也不标", () => {
        const briefing = normalizeBubaoProfileBriefing({
            ...wire,
            greeting: "最近这些项目里，最近在动「报表工具」。",
            profile: {
                ...wire.profile,
                truncation: "page_full",
                projects: [
                    { name: "天气看板", path: "D:/work/weather", last_activity: "2026-11-01T00:00:00Z" },
                    { name: "报表工具", path: "D:/work/report", last_activity: "2026-12-09T00:00:00+08:00" },
                ],
            },
        })!;
        expect(briefing.greeting).toContain("最近这些");
        expect(briefing.greeting).not.toContain("这台机器上有");
        expect(briefing.profile.truncation).toBe("page_full");
        const decision = bubaoProfileUseDecision(briefing, { kind: "free_text", text: "   " });
        expect(decision.send).toBe(false);
        expect(decision.mark).toBeUndefined();
        const sent = bubaoProfileUseDecision(briefing, { kind: "free_text", text: "补一份说明" });
        expect(sent.workingDir).toBe(bubaoProfileNewestProject(briefing.profile.projects)?.path);
        expect(sent.workingDir).toBe("D:/work/report");
    });

    it("合并时目录名单取并集", () => {
        expect(bubaoProfileUnionPaths(["D:/A"], ["d:/a", "D:/B"])).toEqual(["D:/A", "D:/B"]);
    });
});

describe("布宝的画像卡：场景与兜底", () => {
    it("新字段读得回来：origin、场景、缓存与兜底", () => {
        const fallback = normalizeBubaoProfileBriefing({
            key: "profile-2026-12-10-fallback",
            source: "template",
            fallback: true,
            greeting: "",
            profile: { projects: [] },
            suggestions: [
                { title: "写一篇对外发布稿", why: "", prompt: "用我手头的素材写一篇对外发布稿。", origin: "fallback", class: "content-piece" },
            ],
        });
        expect(fallback?.fallback).toBe(true);
        expect(fallback?.suggestions[0].origin).toBe("fallback");
        expect(fallback?.suggestions[0].class).toBe("content-piece");
        const switched = normalizeBubaoProfileBriefing({
            key: "profile-2026-12-10-abcdef",
            greeting: "这台机器上有 2 个项目。",
            active_class: "finish",
            scenarios: ["schedule", "finish", "content-piece"],
            alternatives: {
                schedule: [{ title: "排期", why: "依据", prompt: "排成定时任务", class: "schedule", origin: "profile" }],
                finish: [],
            },
            profile: { projects: [{ name: "天气看板", path: "D:/work/weather" }] },
            suggestions: [],
        });
        expect(switched).not.toBeNull();
        expect(switched?.active_class).toBe("finish");
        expect(switched?.scenarios).toEqual(["schedule", "finish", "content-piece"]);
        expect(switched?.alternatives?.schedule?.[0].origin).toBe("profile");
        expect(switched?.alternatives?.finish).toEqual([]);
        expect(bubaoProfileScenarios(switched)).toEqual(["schedule", "finish", "content-piece"]);
        // 普通卡没有建议仍是读不懂。
        expect(normalizeBubaoProfileBriefing({ key: "k", profile: {} })).toBeNull();
    });

    it("兜底模板点选只给草稿：不发送、不带标记、不伪造目录", () => {
        const fallback = normalizeBubaoProfileBriefing({
            key: "profile-2026-12-10-fallback",
            fallback: true,
            profile: { projects: [] },
            suggestions: [
                { title: "写一篇对外发布稿", prompt: "用我手头的素材写一篇对外发布稿。", origin: "fallback", class: "content-piece" },
            ],
        })!;
        const decision = bubaoProfileUseDecision(fallback, { kind: "suggestion", suggestion: fallback.suggestions[0] });
        expect(decision.send).toBe(false);
        expect(decision.mark).toBeUndefined();
        expect(decision.workingDir).toBe("");
        expect(decision.draft).toBe("用我手头的素材写一篇对外发布稿。");
        expect(bubaoProfileUseDecision(fallback, { kind: "skip" }).mark?.skipped).toBe(true);
    });

    it("场景短名认得注册表里的七个类", () => {
        expect(bubaoProfileScenarioLabel("content-piece", "zh")).toContain("内容创作");
        expect(bubaoProfileScenarioLabel("news-brief", "zh")).toContain("新闻简报");
        expect(bubaoProfileScenarioLabel("schedule", "en")).toContain("Schedule");
        expect(bubaoProfileScenarioLabel("unknown", "zh")).toBe("unknown");
    });
});
