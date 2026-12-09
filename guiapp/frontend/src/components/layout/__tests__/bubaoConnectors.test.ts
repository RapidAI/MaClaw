import { describe, expect, it } from "vitest";
import {
    bubaoConnectorBarText,
    bubaoConnectorKeywords,
    bubaoConnectorMatches,
    normalizeBubaoConnectors,
    stewardConnectorHint,
    type BubaoConnector,
} from "../bubaoSteward";

// 布宝能接什么：交待之前用户就该知道，装了什么、能不能用都要说清楚。
//
// 这一层是纯函数：名字里点得出是哪个服务、用户的话命中了哪个、那一句
// 怎么说 —— 都在这里说了算，不靠界面自己猜。

const jd: BubaoConnector = { id: "jd", name: "京东 MCP", source: "market", health: "healthy" };
const feishu: BubaoConnector = { id: "fs", name: "飞书连接器", source: "local", health: "healthy" };
const bare: BubaoConnector = { id: "x", name: "MCP", source: "local", health: "unknown" };

describe("布宝能接什么", () => {
    it("名字里点得出是哪个服务，管道的词不算", () => {
        expect(bubaoConnectorKeywords("京东 MCP")).toEqual(["京东"]);
        expect(bubaoConnectorKeywords("飞书连接器")).toEqual(["飞书"]);
        expect(bubaoConnectorKeywords("Playwright")).toEqual(["playwright"]);
        // 只有管道词的连接器没有自己的名字，永远不匹配。
        expect(bubaoConnectorKeywords("MCP")).toEqual([]);
        // 管道词只在整词时才算：「MCPHub」不能变成「hub」——
        // 否则每句提到 GitHub 的话都会命中它。
        expect(bubaoConnectorKeywords("MCPHub")).toEqual(["mcphub"]);
    });

    it("用户的话点了名才算命中", () => {
        expect(bubaoConnectorMatches("查一下京东价格", [jd, feishu]).map((item) => item.name)).toEqual(["京东 MCP"]);
        expect(bubaoConnectorMatches("写个飞书文档", [jd, feishu]).map((item) => item.name)).toEqual(["飞书连接器"]);
        expect(bubaoConnectorMatches("查一下天气", [jd, feishu])).toEqual([]);
        expect(bubaoConnectorMatches("查一下京东价格", [bare])).toEqual([]);
    });

    it("一个都没装的时候直说没装", () => {
        expect(bubaoConnectorBarText([], "zh")).toContain("还没装连接器");
    });

    it("摆得下的那几个，后面还剩几个", () => {
        const many: BubaoConnector[] = [
            jd,
            feishu,
            bare,
            { id: "4", name: "四号", source: "local", health: "healthy" },
            { id: "5", name: "五号", source: "local", health: "healthy" },
        ];
        const text = bubaoConnectorBarText(many, "zh");
        expect(text).toContain("能接：");
        expect(text).toContain("京东 MCP");
        expect(text).toContain("飞书连接器");
        expect(text).toContain("还有 2 个");
    });

    it("那句话要点名那件事和那个连接器", () => {
        const hint = stewardConnectorHint("京东价格", [jd], "zh");
        expect(hint).toContain("京东价格");
        expect(hint).toContain("京东 MCP");
        expect(stewardConnectorHint("京东价格", [], "zh")).toBe("");
    });

    it("后端给的清单原样收下，没名字的不算连接器", () => {
        const rows = normalizeBubaoConnectors([
            { id: "jd", name: "京东 MCP", source: "market", health: "healthy", tools: 3 },
            { name: "   " },
        ]);
        expect(rows).toHaveLength(1);
        expect(rows[0].tools).toBe(3);
        expect(rows[0].source).toBe("market");
    });
});
