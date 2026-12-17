import { useEffect, useRef, useState, type KeyboardEvent } from "react";
import { cs, setCompanionUiLang } from "../../i18n/mnCompanion";
import { companionQueuedInputPreview, type CompanionQueuedInput } from "./companionInputQueue";

interface CompanionInputQueueTrayProps {
    entries: readonly CompanionQueuedInput[];
    lang?: string;
    onRemove: (id: string) => void;
    // Reword one waiting line in place. false means the rewording was
    // refused, so the row stays open for another try.
    onUpdateText?: (id: string, text: string) => boolean;
    // The file of the line being edited. The host holds that file's queue:
    // a running turn ending must not send the old words under the keystrokes.
    onEditingChange?: (path: string, editing: boolean) => void;
    // Interject this waiting line into the turn that is running now.
    onInject?: (id: string) => void;
    // A turn is running for this file; only then can a line be interjected.
    busy?: boolean;
}

/** The composer input of this window. An edit that closes hands the caret back to it. */
function focusComposer(): void {
    document.querySelector<HTMLTextAreaElement>('[data-testid="file-companion-input"]')?.focus();
}

/**
 * The lines waiting for this file's next free turn. The reader sees what is
 * waiting, can drop a line that is no longer wanted, and can reword a line
 * without losing its place in the queue or the passage it was written about.
 */
export function CompanionInputQueueTray({ entries, lang = "zh-Hans", onRemove, onUpdateText, onEditingChange, onInject, busy = false }: CompanionInputQueueTrayProps) {
    setCompanionUiLang(lang);
    const [editingId, setEditingId] = useState("");
    const [draft, setDraft] = useState("");
    const editRef = useRef<HTMLTextAreaElement>(null);
    const editingChangeRef = useRef(onEditingChange);
    editingChangeRef.current = onEditingChange;
    // The file whose line is open for editing. The edited entry can leave the
    // list (tab switch, file close), so the path for releasing the hold
    // outlives it by one render.
    const editingPathRef = useRef("");

    useEffect(() => {
        if (!editingId) return;
        const el = editRef.current;
        if (!el) return;
        el.focus();
        el.setSelectionRange(el.value.length, el.value.length);
    }, [editingId]);

    // The hold on the edited file lives exactly as long as the editor is
    // open. Opened here and released in the cleanup, so EVERY way the editor
    // ends — saved, cancelled, its row leaving the list, the tray unmounting
    // when its file closes — lets the file drain again. The ref reset only
    // takes its own path: a newer startEdit may already point it at the next
    // row.
    useEffect(() => {
        if (!editingId) return;
        const path = editingPathRef.current;
        if (path) editingChangeRef.current?.(path, true);
        return () => {
            if (!path) return;
            editingChangeRef.current?.(path, false);
            if (editingPathRef.current === path) editingPathRef.current = "";
        };
    }, [editingId]);

    // The row being edited can disappear under the editor: the tab switched,
    // or its file closed. Close the editor; the hold cleanup above does the
    // release. Not a user close — the caret stays where the reader put it.
    useEffect(() => {
        if (!editingId) return;
        if (entries.some((entry) => entry.id === editingId)) return;
        setEditingId("");
        setDraft("");
    }, [entries, editingId]);

    if (entries.length === 0) return null;
    const editing = entries.find((entry) => entry.id === editingId) ?? null;

    const startEdit = (entry: CompanionQueuedInput) => {
        editingPathRef.current = entry.path;
        setDraft(entry.text);
        setEditingId(entry.id);
    };
    // A reworded line is not saved on blur — the row closes on Enter or the
    // save button. Buttons keep focus on the textarea (mousedown is
    // prevented) so a click on 保存/取消 never races a blur save.
    const closeEdit = () => {
        setEditingId("");
        setDraft("");
        focusComposer();
    };
    const saveEdit = () => {
        if (!editing) return;
        const trimmed = draft.trim();
        // An emptied row is a cancelled edit, not a deletion; × removes.
        if (!trimmed || trimmed === editing.text) {
            closeEdit();
            return;
        }
        if (onUpdateText?.(editing.id, trimmed) === false) return;
        closeEdit();
    };
    const onEditKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
        if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) return;
        // Only the keys this box owns stop here. Everything else (Ctrl+S,
        // the shortcuts above the window) keeps its usual path.
        if (event.key === "Enter" && !event.shiftKey) {
            event.stopPropagation();
            event.preventDefault();
            saveEdit();
            return;
        }
        if (event.key === "Escape") {
            event.stopPropagation();
            event.preventDefault();
            closeEdit();
        }
    };

    return (
        <div className="file-companion-queue" data-testid="file-companion-queue">
            {entries.map((entry) => {
                if (entry.id === editingId && editing) {
                    return (
                        <div className="file-companion-queue-row is-editing" data-testid="file-companion-queue-row" key={entry.id}>
                            <div className="file-companion-queue-edit-head">
                                <span className="file-companion-queue-badge" data-testid="file-companion-queue-badge">{cs("排队中")}</span>
                                <span className="file-companion-queue-edit-actions">
                                    <button
                                        type="button"
                                        className="file-companion-queue-save"
                                        data-testid={`file-companion-queue-save-${entry.id}`}
                                        onMouseDown={(event) => event.preventDefault()}
                                        onClick={saveEdit}
                                    >{cs("保存")}</button>
                                    <button
                                        type="button"
                                        className="file-companion-queue-cancel"
                                        data-testid={`file-companion-queue-cancel-${entry.id}`}
                                        onMouseDown={(event) => event.preventDefault()}
                                        onClick={closeEdit}
                                    >{cs("取消")}</button>
                                </span>
                            </div>
                            <textarea
                                ref={editRef}
                                className="file-companion-queue-edit-input"
                                data-testid="file-companion-queue-edit-input"
                                aria-label={cs("编辑排队内容")}
                                value={draft}
                                rows={2}
                                onChange={(event) => setDraft(event.target.value)}
                                onKeyDown={onEditKeyDown}
                            />
                        </div>
                    );
                }
                return (
                    <div className="file-companion-queue-row" data-testid="file-companion-queue-row" key={entry.id}>
                        <span className="file-companion-queue-badge" data-testid="file-companion-queue-badge">{cs("排队中")}</span>
                        <span className="file-companion-queue-text" title={entry.text}>{companionQueuedInputPreview(entry.text)}</span>
                        {busy && onInject ? (
                            <button
                                type="button"
                                className="file-companion-queue-inject"
                                data-testid={`file-companion-queue-inject-${entry.id}`}
                                aria-label={cs("插话")}
                                title={cs("插话")}
                                onClick={() => onInject(entry.id)}
                            >{cs("插话")}</button>
                        ) : null}
                        <button
                            type="button"
                            className="file-companion-queue-edit"
                            data-testid={`file-companion-queue-edit-${entry.id}`}
                            aria-label={cs("编辑排队内容")}
                            title={cs("编辑排队内容")}
                            onClick={() => startEdit(entry)}
                        >
                            <svg viewBox="0 0 16 16" width="13" height="13" aria-hidden="true">
                                <path
                                    d="M11.3 1.7a1.7 1.7 0 0 1 2.4 2.4l-8 8L2 13.4l1.3-3.7 8-8Z"
                                    fill="none"
                                    stroke="currentColor"
                                    strokeWidth="1.3"
                                    strokeLinejoin="round"
                                />
                            </svg>
                        </button>
                        <button
                            type="button"
                            className="file-companion-queue-remove"
                            data-testid={`file-companion-queue-remove-${entry.id}`}
                            aria-label={cs("删除排队内容")}
                            title={cs("删除排队内容")}
                            onClick={() => onRemove(entry.id)}
                        >×</button>
                    </div>
                );
            })}
        </div>
    );
}
