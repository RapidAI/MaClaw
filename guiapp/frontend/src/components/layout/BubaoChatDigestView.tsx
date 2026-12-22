// 布宝工作台的对话摘要只读展示（P1-3）。
//
// 只用于「查看历史消息」顶部与历史场次详情：标注为摘要，不当作回复上屏。

import { memo } from "react";
import { localizeText } from "../../i18n";
import type { BubaoChatDigest, BubaoChatDigestSections } from "./bubaoChatDigest";

const DIGEST_ROWS: Array<{
    key: keyof BubaoChatDigestSections;
    en: string;
    zh: string;
    zht: string;
}> = [
    { key: "decisions", en: "Decided", zh: "已定下的", zht: "已定下的" },
    { key: "preferences", en: "Preferences", zh: "偏好与约束", zht: "偏好與約束" },
    { key: "open_questions", en: "Open questions", zh: "还没结论的", zht: "還沒結論的" },
    { key: "files", en: "Files", zh: "提到的文件", zht: "提到的檔案" },
    { key: "task_names", en: "Tasks", zh: "涉及的任务", zht: "涉及的任務" },
];

function digestHasRows(digest: BubaoChatDigest | null | undefined): boolean {
    if (!digest?.sections) return false;
    return DIGEST_ROWS.some((row) => (digest.sections[row.key] || []).length > 0);
}

export const BubaoChatDigestView = memo(function BubaoChatDigestView({ digest, lang, testId }: {
    digest?: BubaoChatDigest | null;
    lang?: string;
    testId?: string;
}) {
    if (!digest || !digestHasRows(digest)) return null;
    const id = testId || "bubao-chat-digest";
    return (
        <section
            className="bubao-history__digest"
            data-testid={id}
            aria-label={localizeText(lang, "Earlier conversation digest (read-only)", "较早对话摘要（只读）", "較早對話摘要（唯讀）")}
        >
            <div className="bubao-history__digest-title">
                {localizeText(lang, "Earlier conversation digest (read-only)", "较早对话摘要（只读）", "較早對話摘要（唯讀）")}
            </div>
            {DIGEST_ROWS.map((row) => {
                const items = (digest.sections[row.key] || []).filter((item) => item.trim() !== "");
                if (items.length === 0) return null;
                return (
                    <div
                        key={row.key}
                        className="bubao-history__digest-row"
                        data-testid="bubao-chat-digest-row"
                        data-section={row.key}
                    >
                        <span className="bubao-history__digest-label">
                            {localizeText(lang, row.en, row.zh, row.zht)}
                        </span>
                        <ul className="bubao-history__digest-items">
                            {items.map((item, index) => (
                                <li
                                    key={`${row.key}-${index}`}
                                    className="bubao-history__digest-item"
                                    data-testid="bubao-chat-digest-item"
                                >
                                    {item}
                                </li>
                            ))}
                        </ul>
                    </div>
                );
            })}
        </section>
    );
});
