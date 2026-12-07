// 布宝工作台诊断日志。
//
// 一轮交待走错路径时（比如状态问句被当成新活），没有日志就只能靠猜。
// 这里把工作台的关键决策点写成一行 [frontend-diagnostic]，经
// LogFrontendDiagnostic 落到 ~/.maclaw 主日志，用 tag=bubao-workbench 过滤。
//
// 约定（照 app_frontend_diagnostic.go 的契约）：
// - 只发操作字段，不发用户/助手正文 —— 打字内容只发长度或布尔；
//   净化器还会再裁一遍（含 content/prompt/text/raw* 的键直接丢弃，
//   字符串截到 240 rune）。
// - 诊断绝不能影响工作台本身：桥缺失（预览页、测试）就只留 console。

type Level = "info" | "warn" | "error";

export function logBubaoWorkbench(stage: string, fields: Record<string, unknown> = {}, level: Level = "info"): void {
    const payload = { tag: "bubao-workbench", stage, level, ts: Date.now(), ...fields };
    if (level === "error") console.error("[bubao-workbench]", stage, fields);
    else if (level === "warn") console.warn("[bubao-workbench]", stage, fields);
    else console.info("[bubao-workbench]", stage, fields);
    try {
        const log = (window as any)?.go?.main?.App?.LogFrontendDiagnostic;
        if (typeof log === "function") {
            void Promise.resolve(log(payload)).catch(() => {});
        }
    } catch {
        // Diagnostics must never affect the workbench.
    }
}
