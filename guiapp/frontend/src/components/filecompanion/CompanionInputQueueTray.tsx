import { cs, setCompanionUiLang } from "../../i18n/mnCompanion";
import { companionQueuedInputPreview, type CompanionQueuedInput } from "./companionInputQueue";

interface CompanionInputQueueTrayProps {
    entries: readonly CompanionQueuedInput[];
    lang?: string;
    onRemove: (id: string) => void;
}

/**
 * The lines waiting for this file's next free turn. The reader sees what is
 * waiting and can drop a line that is no longer wanted.
 */
export function CompanionInputQueueTray({ entries, lang = "zh-Hans", onRemove }: CompanionInputQueueTrayProps) {
    setCompanionUiLang(lang);
    if (entries.length === 0) return null;
    return (
        <div className="file-companion-queue" data-testid="file-companion-queue">
            {entries.map((entry) => (
                <div className="file-companion-queue-row" data-testid="file-companion-queue-row" key={entry.id}>
                    <span className="file-companion-queue-badge" data-testid="file-companion-queue-badge">{cs("排队中")}</span>
                    <span className="file-companion-queue-text" title={entry.text}>{companionQueuedInputPreview(entry.text)}</span>
                    <button
                        type="button"
                        className="file-companion-queue-remove"
                        data-testid={`file-companion-queue-remove-${entry.id}`}
                        aria-label={cs("删除排队内容")}
                        title={cs("删除排队内容")}
                        onClick={() => onRemove(entry.id)}
                    >×</button>
                </div>
            ))}
        </div>
    );
}
