import { createRoot } from "react-dom/client";
import { lightTheme } from "../components/ai/aiAssistantPanelTheme";
import { ChatSessionLocator } from "../components/ai/ChatSessionLocator";
import type { ChatSessionLocatorTurnDetails } from "../components/ai/chatSessionLocatorModel";

// Throwaway verification harness for the hover-card width fix (not checked
// in): mounts the REAL ChatSessionLocator in a transcript-shaped stage and
// replays the turns from the operator's 2026-12-15 screenshot.
const now = Date.now();
const turns = [
    { id: "t1", label: "根据以下宠物规范，开发一个奇安信公司老虎形象，要求写实", timestamp: now - 8 * 3600 * 1000 },
    { id: "t2", label: "这两台有200G网络", timestamp: now - 2 * 3600 * 1000 },
    { id: "t3", label: "继续", timestamp: now - 20 * 60 * 1000 },
];

const details = (id: string): ChatSessionLocatorTurnDetails | undefined => {
    if (id === "t3") {
        return {
            excerpt: "好，我直接说清楚：这两台机器的 200G 网卡是 RoCE，双端口 ACTIVE，跨机 GPU 通信在硬件和网络层面变得可行——我上一轮基于“千兆网”说“双机走不通”是错的，更正。",
            editedFiles: 14,
        };
    }
    if (id === "t1") {
        return { excerpt: "本轮全部落地并验证完毕。核实结论（不变）。", doc: { path: "D:/repo/设计文档.md", name: "设计文档.md" }, editedFiles: 3 };
    }
    return undefined;
};

const filler = Array.from({ length: 14 }, (_, i) => (
    <p key={i} style={{ margin: "0 0 12px", color: lightTheme.text, opacity: 0.55 }}>
        正文占位 {i + 1}：两台机器的 200G 网卡是 RoCE，双端口 ACTIVE，链路上还有存储库。这确实让跨机 GPU 通信在硬件和网络层面变得可行。
    </p>
));

function App() {
    return (
        <div style={{ padding: "20px 24px", fontFamily: "system-ui, sans-serif" }}>
            <p style={{ margin: "0 0 12px", color: lightTheme.textMuted, fontSize: 13 }}>
                悬停左侧刻度查看话题卡片（复现 2026-12-15 截图场景：继续 · 13:17）。
            </p>
            <div style={{ position: "relative", height: 620, border: "1px dashed #d5e0ef", borderRadius: 12, background: lightTheme.bg }}>
                <div style={{ height: "100%", overflowY: "auto", padding: "8px 10px", fontSize: 14, lineHeight: 1.6, boxSizing: "border-box" }}>
                    {filler}
                </div>
                <ChatSessionLocator
                    turns={turns}
                    lang="zh-Hans"
                    theme={lightTheme}
                    sessionKey="locator-preview"
                    onDetails={details}
                    onJump={(id) => { console.log("jump", id); }}
                    onWarm={() => { }}
                    onTranscriptWheel={() => { }}
                />
            </div>
        </div>
    );
}

createRoot(document.getElementById("root")!).render(<App />);
