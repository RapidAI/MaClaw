import { describe, expect, it } from "vitest";
import {
    bubaoConnectorKeywords,
    bubaoConnectorMatches,
    normalizeBubaoConnectors,
    stewardConnectorHint,
    type BubaoConnector,
} from "../bubaoSteward";

// 布宝能接什么：连接器只在聊天里被点名时才提 —— 输入区不摆清单
// （装没装都不摆，那是配置，不是布宝要说的事）。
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
