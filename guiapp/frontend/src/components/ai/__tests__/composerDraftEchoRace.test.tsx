// @vitest-environment jsdom
import { useCallback, useEffect, useRef, useState } from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AssistantInputComposer } from "../AssistantInputComposer";
import type { AssistantInputComposerProps } from "../AssistantInputComposerTypes";
import { overlayTheme } from "../aiAssistantPanelTheme";
import { useComposerDraft } from "../useComposerDraft";

vi.mock("../AssistantAttachmentsStrip", () => ({ AssistantAttachmentsStrip: () => null }));
vi.mock("../AssistantInputActions", () => ({
    AssistantInputActionsLeft: () => null,
    AssistantInputActionsRight: () => null,
}));
vi.mock("../InputHistoryAutocomplete", () => ({ InputHistoryAutocomplete: () => null }));
vi.mock("../MemoryUsageRing", () => ({ MemoryUsageRing: () => null }));

/** The owner publishes the draft it was handed on this cadence. */
const ECHO_PUBLISH_DELAY_MS = 120;

function baseProps(updateInputValue: AssistantInputComposerProps["updateInputValue"]): AssistantInputComposerProps {
    return {
        browseFile: vi.fn(),
        canSend: true,
        cancelPending: false,
        exitHistoryBrowsing: vi.fn(() => false),
        finishVoicePointer: vi.fn(),
        handleCancel: vi.fn(),
        handleClearInput: vi.fn(),
        handleDragOver: vi.fn(),
        handleDrop: vi.fn(),
        handlePaste: vi.fn(),
        handleSend: vi.fn(),
        handleVoiceClick: vi.fn(),
        handleVoicePointerDown: vi.fn(),
        handleVoicePointerLeave: vi.fn(),
        inputAreaHeight: null,
        inputLocked: false,
        inputRef: { current: null },
        inputValue: "",
        ownDraft: true,
        inline: false,
        isBusy: false,
        isSelectionCollapsedAtBoundary: vi.fn(() => false),
        lang: "zh-Hans",
        pendingAttachments: [],
        placeholderText: "Ask AI",
        ready: true,
        recallHistory: vi.fn(() => false),
        rememberHistoryEdit: vi.fn(),
        resizeInput: vi.fn(),
        selectedFilePaths: [],
        setPendingAttachments: vi.fn(),
        showBusySpinner: false,
        showMemoryUsage: false,
        showVoiceInput: false,
        theme: overlayTheme,
        themeMode: "dark",
        updateInputValue,
        voiceInput: {} as AssistantInputComposerProps["voiceInput"],
    };
}

interface PanelHandle {
    /** The owner writes the draft itself (restore, clear, template insert). */
    ownerWrite: (next: string) => void;
}

/**
 * Mirrors the AIAssistantPanel draft wiring: the composer owns the text, the
 * owner publishes it on a trailing tick and mirrors the snapshot back, and
 * the mirror says where it came from — an echo of our own text, or a write
 * the owner made on its own. Only the latter may take the field.
 */
function PanelHarness({ handle, renders }: { handle?: PanelHandle; renders?: { count: number } }) {
    const [draftInput, setDraftInput] = useState({ value: "", external: false });
    const draft = useComposerDraft(draftInput.value);
    const pendingEchoRef = useRef<string | null>(null);
    const echoTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const updateInputValue = useCallback((next: string, options?: { deferParent?: boolean }) => {
        if (options?.deferParent) {
            draft.schedule(next);
            // The owner persists the snapshot and mirrors it back later. The
            // mirror carries its origin, so the panel can tell it from a
            // write the owner made on its own.
            pendingEchoRef.current = next;
            if (echoTimerRef.current) clearTimeout(echoTimerRef.current);
            echoTimerRef.current = setTimeout(() => {
                echoTimerRef.current = null;
                const pending = pendingEchoRef.current;
                pendingEchoRef.current = null;
                if (pending !== null) setDraftInput({ value: pending, external: false });
            }, ECHO_PUBLISH_DELAY_MS);
            return;
        }
        draft.replace(next);
        setDraftInput({ value: next, external: true });
    }, [draft]);

    useEffect(() => {
        // Only a write from the outside owns the field. Our own echo lags
        // behind the text the composer owns: adopting it would roll the field
        // back to a snapshot and eat the characters typed since.
        if (!draftInput.external) return;
        draft.adopt(draftInput.value);
    }, [draft, draftInput]);

    useEffect(() => {
        if (!handle) return;
        handle.ownerWrite = (next: string) => updateInputValue(next);
    }, [handle, updateInputValue]);

    if (renders) renders.count += 1;
    return <AssistantInputComposer {...baseProps(updateInputValue)} inputValue={draft.value} draftEpoch={draft.epoch} />;
}

afterEach(() => {
    vi.useRealTimers();
});

describe("composer draft echo race", () => {
    it("keeps every character when a keystroke lands while the owner echo applies", () => {
        vi.useFakeTimers();
        render(<PanelHarness />);
        const textarea = screen.getByTestId("ai-input") as HTMLTextAreaElement;

        act(() => {
            fireEvent.change(textarea, { target: { value: "a" } });
        });
        expect(textarea.value).toBe("a");

        // The owner's trailing publish hands back "a" — but the user keeps
        // typing before that echo reaches the draft.
        act(() => {
            vi.advanceTimersByTime(ECHO_PUBLISH_DELAY_MS);
            fireEvent.change(textarea, { target: { value: "ab" } });
        });

        // The echo of "a" must not roll the composer back to "a".
        expect(textarea.value).toBe("ab");
    });

    it("keeps a whole fast burst when the owner echo lands between keystrokes", () => {
        vi.useFakeTimers();
        render(<PanelHarness />);
        const textarea = screen.getByTestId("ai-input") as HTMLTextAreaElement;

        act(() => {
            fireEvent.change(textarea, { target: { value: "a" } });
            vi.advanceTimersByTime(ECHO_PUBLISH_DELAY_MS);
            fireEvent.change(textarea, { target: { value: "ab" } });
            vi.advanceTimersByTime(ECHO_PUBLISH_DELAY_MS);
            fireEvent.change(textarea, { target: { value: "abc" } });
        });

        expect(textarea.value).toBe("abc");

        // The owner catches up after the burst.
        act(() => { vi.advanceTimersByTime(500); });
        expect(textarea.value).toBe("abc");
    });

    it("does not spend an extra render on the owner's lagging echo", () => {
        vi.useFakeTimers();
        const renders = { count: 0 };
        render(<PanelHarness renders={renders} />);
        const textarea = screen.getByTestId("ai-input") as HTMLTextAreaElement;

        act(() => {
            fireEvent.change(textarea, { target: { value: "a" } });
        });
        const afterFirstKeystroke = renders.count;

        // The owner's echo lands and the user keeps typing in the same window.
        act(() => {
            vi.advanceTimersByTime(ECHO_PUBLISH_DELAY_MS);
            fireEvent.change(textarea, { target: { value: "ab" } });
        });

        // One render for the keystroke. The stale echo must not add a second
        // one: it used to rewrite the field and re-render the panel with the
        // rolled-back text.
        expect(renders.count - afterFirstKeystroke).toBe(1);
    });

    it("lets an outside write take the field", () => {
        vi.useFakeTimers();
        const handle: PanelHandle = { ownerWrite: () => undefined };
        render(<PanelHarness handle={handle} />);
        const textarea = screen.getByTestId("ai-input") as HTMLTextAreaElement;

        act(() => {
            fireEvent.change(textarea, { target: { value: "typed" } });
        });
        expect(textarea.value).toBe("typed");

        // An external write (restore, template insert) owns the field.
        act(() => {
            handle.ownerWrite("restored");
        });
        expect(textarea.value).toBe("restored");
    });

    it("empties the field when the owner clears the draft from the outside", () => {
        vi.useFakeTimers();
        const handle: PanelHandle = { ownerWrite: () => undefined };
        render(<PanelHarness handle={handle} />);
        const textarea = screen.getByTestId("ai-input") as HTMLTextAreaElement;

        act(() => {
            fireEvent.change(textarea, { target: { value: "half written" } });
        });
        expect(textarea.value).toBe("half written");

        // Clearing the conversation from the outside empties the field, even
        // though the owner had already mirrored an empty draft earlier.
        act(() => {
            handle.ownerWrite("");
        });
        expect(textarea.value).toBe("");
    });
});
