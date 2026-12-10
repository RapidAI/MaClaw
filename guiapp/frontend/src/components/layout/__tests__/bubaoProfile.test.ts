import { describe, expect, it } from "vitest";
import {
    bubaoProfileBriefingIsSpent,
    bubaoProfileProjectNames,
    bubaoProfileSummary,
    normalizeBubaoProfileBriefing,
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
        const summary = bubaoProfileSummary(briefing!);
        expect(summary).toContain("2 个项目");
        expect(summary).toContain("自己手动发起的小活儿");
        // 摘要不再摆一遍习惯：同一句话说两遍就是噪声。
        expect(summary).not.toContain("反复出现");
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
});
