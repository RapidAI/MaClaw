import { useCallback, useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { cs, setCompanionUiLang } from "../../i18n/mnCompanion";
import { InputHistoryAutocomplete } from "../ai/InputHistoryAutocomplete";
import { useCompanionAppearance } from "./useCompanionAppearance";
import { useAssistantInputHistory } from "../ai/useAssistantInputHistory";
import { useBufferedComposerValue } from "../ai/useBufferedComposerValue";
import { useInputHistoryAutocomplete } from "../ai/useInputHistoryAutocomplete";
import { useTextCompositionGuard } from "../ai/useTextCompositionGuard";
import { isHistoryResetCommandText } from "../ai/composeAction";
import { fileCompanionInputHistory, rememberFileCompanionInput } from "./fileCompanionInputHistory";
import { subscribeCompanionReaderState } from "./companionReaderState";

interface FileCompanionComposerProps {
    path: string;
    value: string;
    // Bumped when the parent programmatically resets/overwrites the draft
    // (e.g. after submit or /clear) while keeping live keystrokes decoupled
    // from parent state.
    draftVersion?: number;
    onChange: (next: string, forPath?: string) => void;
    // false means the turn was not accepted, so the line stays out of history.
    onSubmit: () => void | boolean | Promise<void | boolean>;
    // A line typed while a turn is running waits in the pre-input queue.
    // false means the queue refused it, so the line stays in the box.
    onQueue?: (text: string) => void | boolean | Promise<void | boolean>;
    busy?: boolean;
    lang?: string;
    onCancel?: () => void;
}

export function FileCompanionComposer({ path, value, draftVersion = 0, onChange, onSubmit, onQueue, busy = false, lang = "zh-Hans", onCancel }: FileCompanionComposerProps) {
    setCompanionUiLang(lang);
    const { assistantTheme } = useCompanionAppearance();
    const inputRef = useRef<HTMLTextAreaElement>(null);
    const pathRef = useRef(path);
    const currentPathRef = useRef(path);
    currentPathRef.current = path;
    const textComposition = useTextCompositionGuard();
    const [history, setHistory] = useState<string[]>(() => fileCompanionInputHistory());
    const [draftState, setDraftState] = useState(() => ({
        path,
        value,
        draftVersion,
        local: value,
    }));
    const externalChanged =
        draftState.path !== path
        || draftState.value !== value
        || draftState.draftVersion !== draftVersion;
    if (externalChanged) {
        setDraftState({ path, value, draftVersion, local: value });
    }
    const localValue = externalChanged ? value : draftState.local;
    const listboxDomId = useId();
    const historyListboxId = `file-companion-input-history-${listboxDomId}`;

    // A slow host read can finish after this composer mounted.
    useEffect(() => subscribeCompanionReaderState(() => {
        setHistory(fileCompanionInputHistory());
    }), []);

    const commitDraft = useCallback((next: string, targetPath: string) => {
        if (currentPathRef.current === targetPath) {
            setDraftState((prev) => (prev.local === next ? prev : { ...prev, local: next }));
        }
        onChange(next, targetPath);
    }, [onChange]);

    const applyInputValue = useCallback((next: string) => {
        const target = path;
        commitDraft(next, target);
        requestAnimationFrame(() => {
            // A file switch restores the previous draft after this box already
            // shows the other file. Do not move the caret there.
            if (pathRef.current !== target) return;
            const el = inputRef.current;
            if (!el) return;
            el.focus();
            el.setSelectionRange(next.length, next.length);
        });
    }, [commitDraft, path]);

    const { exitHistoryBrowsing, isSelectionCollapsedAtBoundary, recallHistory, rememberHistoryEdit, resetHistoryBrowsing } = useAssistantInputHistory({
        applyInputValue,
        inputRef,
        inputValue: localValue,
        submittedPrompts: history,
    });

    const buffered = useBufferedComposerValue(localValue, useCallback((next: string) => {
        rememberHistoryEdit(next);
        commitDraft(next, path);
    }, [commitDraft, path, rememberHistoryEdit]));
    const composerHint = cs("Enter 发送 · Shift+Enter 换行 · ↑↓ 翻看已发送 · /clear 清空");

    // pathRef stays on the file this walk belongs to until the effect below
    // restores that file's draft. Updating it during render would point the
    // restore at the file just opened.
    const restoreRef = useRef(exitHistoryBrowsing);
    if (pathRef.current === path) {
        restoreRef.current = exitHistoryBrowsing;
    }
    useEffect(() => {
        if (pathRef.current === path) return;
        restoreRef.current();
        pathRef.current = path;
        restoreRef.current = () => false;
    }, [path]);

    const applyAutocompleteValue = useCallback((next: string) => {
        rememberHistoryEdit(next);
        commitDraft(next, path);
    }, [commitDraft, path, rememberHistoryEdit]);

    const autocomplete = useInputHistoryAutocomplete({
        inputValue: buffered.value,
        submittedPrompts: history,
        applyInputValue: applyAutocompleteValue,
        inputRef,
        disabled: buffered.isComposing || busy,
    });

    const commitTyped = (text: string) => {
        setHistory(rememberFileCompanionInput(text));
        // Acceptance can land after the user has switched files or replaced
        // the draft (↑, or typing while a dirty save is still in flight).
        // Resetting the walk then drops the draft they were putting back.
        if (pathRef.current !== path) return;
        const shown = (inputRef.current?.value ?? "").trim();
        if (shown !== "" && shown !== text) return;
        resetHistoryBrowsing();
    };

    const cancelBusy = () => {
        if (!busy) return;
        onCancel?.();
    };

    // A host that already took the line records it in this turn. `await`
    // would defer the write by a microtask, so ↑ in the same turn would still
    // walk the previous list. A promise records when it settles to anything
    // other than false — the window resolves at acceptance, before the model
    // reply.
    const settleAccepted = (accepted: void | boolean | Promise<void | boolean>, text: string) => {
        if (accepted && typeof accepted === "object" && typeof accepted.then === "function") {
            void accepted.then((ok) => {
                if (ok === false) return;
                commitTyped(text);
            }, () => undefined);
            return;
        }
        if (accepted === false) return;
        commitTyped(text);
    };

    // A running turn does not eat the line. It waits in the pre-input
    // queue and goes out as the next turn of this file.
    const queueTyped = (text: string) => {
        if (!onQueue) return;
        // /clear is a local command, not a question. It runs now, the way
        // Enter runs it. A queued reset would wipe the conversation later,
        // without the reader expecting it, and would push that wipe to the
        // share.
        if (isHistoryResetCommandText(text)) {
            settleAccepted(onSubmit(), text);
            return;
        }
        const accepted = onQueue(text);
        const settle = (ok: boolean | void) => {
            if (ok === false) return;
            commitDraft("", path);
            commitTyped(text);
        };
        if (accepted && typeof accepted === "object" && typeof accepted.then === "function") {
            void accepted.then(settle, () => undefined);
            return;
        }
        if (accepted === false) return;
        settle(true);
    };

    const submitTyped = () => {
        const text = localValue.trim();
        if (!text) return;
        // /clear still runs while a reply is on the way. Other text waits.
        if (busy && !isHistoryResetCommandText(text)) {
            queueTyped(text);
            return;
        }
        settleAccepted(onSubmit(), text);
    };

    const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
        if (textComposition.shouldIgnoreKeyDown(event)) return;
        if (autocomplete.handleKeyDown(event)) return;
        if (event.key === "ArrowUp" && isSelectionCollapsedAtBoundary("up")) {
            if (recallHistory("up")) {
                event.preventDefault();
                return;
            }
        }
        if (event.key === "ArrowDown" && isSelectionCollapsedAtBoundary("down")) {
            if (recallHistory("down")) {
                event.preventDefault();
                return;
            }
        }
        if (event.key === "Escape") {
            if (exitHistoryBrowsing()) event.preventDefault();
            return;
        }
        const native = event.nativeEvent;
        if (event.key !== "Enter" || event.shiftKey || native.isComposing || native.keyCode === 229) return;
        event.preventDefault();
        submitTyped();
    };

    return (
        <form
            className="file-companion-composer"
            onSubmit={(event) => {
                event.preventDefault();
                if (busy) {
                    cancelBusy();
                    return;
                }
                submitTyped();
            }}
        >
            <InputHistoryAutocomplete
                open={autocomplete.open}
                matches={autocomplete.matches}
                selectedIndex={autocomplete.selectedIndex}
                prefix={buffered.value}
                listboxId={historyListboxId}
                onSelectIndex={autocomplete.setSelectedIndex}
                onAccept={autocomplete.accept}
                theme={assistantTheme}
                lang={lang}
                testId="file-companion-input-history"
                itemTestIdPrefix="file-companion-input-history-item"
            />
            <div className="file-companion-composer-box" data-busy={busy || undefined}>
                <textarea
                    ref={inputRef}
                    className="file-companion-composer-input"
                    data-testid="file-companion-input"
                    aria-autocomplete="list"
                    aria-expanded={autocomplete.open}
                    aria-controls={autocomplete.open ? historyListboxId : undefined}
                    aria-activedescendant={autocomplete.open ? `${historyListboxId}-option-${autocomplete.selectedIndex}` : undefined}
                    value={buffered.value}
                    placeholder={busy ? cs("任务运行中，输入后回车将排队") : cs("输入问题，Enter 发送")}
                    onChange={buffered.onChange}
                    onCompositionStart={(event) => {
                        buffered.onCompositionStart(event);
                        textComposition.onCompositionStart();
                    }}
                    onCompositionEnd={(event) => {
                        buffered.onCompositionEnd(event);
                        textComposition.onCompositionEnd();
                    }}
                    onKeyDown={onKeyDown}
                />
                <div className="file-companion-composer-toolbar">
                    <p className="file-companion-composer-hint" title={composerHint}>
                        {composerHint}
                    </p>
                    <div className="file-companion-composer-actions">
                        {busy ? (
                            <button
                                type="button"
                                className="file-companion-queue-send"
                                data-testid="file-companion-queue-send"
                                disabled={!onQueue || !localValue.trim()}
                                aria-label={cs("排队")}
                                title={cs("排队")}
                                onClick={() => queueTyped(localValue.trim())}
                            >{cs("排队")}</button>
                        ) : null}
                        <button
                            type={busy ? "button" : "submit"}
                            className="file-companion-send"
                            data-testid="file-companion-send"
                            disabled={!busy && !localValue.trim()}
                            aria-busy={busy}
                            aria-label={busy ? cs("取消") : cs("发送")}
                            title={busy ? cs("取消") : undefined}
                            onClick={busy ? (event) => {
                                event.preventDefault();
                                cancelBusy();
                            } : undefined}
                        >{busy ? cs("处理中") : cs("发送")}</button>
                    </div>
                </div>
            </div>
        </form>
    );
}
