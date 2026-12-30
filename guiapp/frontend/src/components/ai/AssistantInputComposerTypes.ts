import type { ClipboardEvent, CSSProperties, Dispatch, DragEvent, KeyboardEvent, MouseEvent, PointerEvent, ReactNode, Ref, SetStateAction } from "react";
import type { AttachmentInfo } from "./useBufferQueue";
import type { PromptHistoryAttachment } from "./promptHistory";
import type { ComposeAction, FireSlashCommand, PlusMenuActionId } from "./composeAction";
import type { UseVoiceInputResult } from "./useVoiceInput";
import type { Theme } from "./aiAssistantPanelTheme";
import type { AIAssistantMCPResourceRef } from "../remote/MCPManagementTypes";

/** request=interactive; workspace=session path trust (pure coding); full=global full access */
export type AssistantPermissionMode = "request" | "workspace" | "full";

export interface AssistantInputComposerProps {
    /** Whether the retained assistant panel is visible in the app shell. */
    active?: boolean;
    browseFile: () => void;
    canSend: boolean;
    attachButtonTestId?: string;
    composeAction?: ComposeAction | null;
    onComposeActionChange?: (action: ComposeAction | null) => void;
    onFireSlashCommand?: (command: FireSlashCommand) => void;
    onInsertTemplate?: (template: string) => void;
    onPlusMenuAction?: (actionId: PlusMenuActionId) => void;
    cancelPending: boolean;
    cancelSession?: unknown;
    /** Stop-button tooltip override — a mirrored remote/cloud task stops remotely. */
    cancelTitle?: string;
    clearSelectedFile?: () => void;
    exitHistoryBrowsing: () => boolean;
    finishVoicePointer: (event: PointerEvent<HTMLButtonElement>) => void;
    handleCancel: () => void;
    handleClearInput: () => void;
    handleDragOver: (event: DragEvent<HTMLElement>) => void;
    handleDrop: (event: DragEvent<HTMLElement>) => void;
    /** Disables native file-drop target registration/highlight (e.g. remote/read-only sessions). */
    fileDropDisabled?: boolean;
    handlePaste: (event: ClipboardEvent<HTMLTextAreaElement>) => void;
    handleSend: () => void;
    handleTextareaClick?: (event: MouseEvent<HTMLTextAreaElement>) => void;
    handleTextareaKeyDownBefore?: (event: KeyboardEvent<HTMLTextAreaElement>) => boolean;
    handleTextareaKeyUp?: (event: KeyboardEvent<HTMLTextAreaElement>) => void;
    handleVoiceClick: () => void;
    handleVoicePointerDown: (event: PointerEvent<HTMLButtonElement>) => void;
    handleVoicePointerLeave: (event: PointerEvent<HTMLButtonElement>) => void;
    inputAreaHeight: number | null;
    inputLocked: boolean;
    /**
     * Stronger lock than inputLocked: disables the textarea itself (no type-ahead).
     * Used while an interactive record_audio session is live.
     */
    hardLockInput?: boolean;
    inputBarTestId?: string;
    inputRef: Ref<HTMLTextAreaElement>;
    inputOverlay?: ReactNode;
    inputRowTestId?: string;
    inputValue: string;
    /**
     * The owner publishes the draft on a trailing tick, so the composer keeps
     * the text the user typed and renders it itself. Owners that publish
     * synchronously leave this off and keep driving the value through
     * `inputValue`.
     */
    ownDraft?: boolean;
    /**
     * Bumped when the owner replaced the draft from the outside (template
     * insert, history recall, tab switch). Only meaningful with `ownDraft`:
     * the composer owns the draft while the user types and only drops it when
     * this changes.
     */
    draftEpoch?: number;
    inline: boolean;
    /**
     * Drop floating-card bottom margin when a footer (quick-settings bar)
     * sits directly under the composer. Main chat and VE/group tabs pass true;
     * default false keeps breathing room when no footer chrome is present.
     */
    flushBottom?: boolean;
    isBusy: boolean;
    isSelectionCollapsedAtBoundary: (direction: "up" | "down") => boolean;
    lang: string;
    onRemoveMCPResource?: (serverId: string, uri: string) => void;
    pendingAttachments: AttachmentInfo[];
    pendingMCPResources?: AIAssistantMCPResourceRef[];
    permissionMode?: AssistantPermissionMode;
    /** Current task chose 以后允许; the mode button itself stays unchanged. */
    taskCommandAllowed?: boolean;
    /** Hide the generic coding-agent permission selector for constrained chat surfaces. */
    showPermissionMode?: boolean;
    showWorkspacePermissionOption?: boolean;
    onPermissionModeChange?: (mode: AssistantPermissionMode) => void;
    pendingAttachmentsTestId?: string;
    placeholderText: string;
    ready: boolean;
    recallHistory: (direction: "up" | "down") => boolean;
    rememberHistoryEdit: (value: string) => void;
    removeSelectedFile?: (filePath: string) => void;
    resizeInput: (target?: HTMLTextAreaElement) => void;
    selectedFilePaths: string[];
    setPendingAttachments: Dispatch<SetStateAction<AttachmentInfo[]>>;
    showBusySpinner: boolean;
    showMemoryUsage?: boolean;
    showVoiceInput?: boolean;
    /** Recent submitted prompts used for prefix autocomplete. */
    submittedPrompts?: string[];
    /** Files attached to each submitted prompt, same index order. */
    submittedPromptAttachments?: PromptHistoryAttachment[][];
    /** Called after a history suggestion replaces the draft, so images can be restored. */
    onHistoryTextAccepted?: (text: string) => void;
    sendButtonTestId?: string;
    sendButtonStyle?: CSSProperties;
    textareaAriaLabel?: string;
    textareaTestId?: string;
    theme: Theme;
    themeMode: "light" | "dark";
    toolbarTestId?: string;
    /** Extra content rendered in the left toolbar group, after the permission-mode button. */
    trailingToolbarContent?: ReactNode;
    /** Pinned to the right edge of the left toolbar group, in the gap before send. */
    toolbarEndContent?: ReactNode;
    /** Extra content rendered in the footer toolbar row, after the 📎/🎤 actions and before the hint/send group (e.g. the welcome-page TaskConfigBar). */
    toolbarAddon?: ReactNode;
    updateInputValue: (value: string, options?: { deferParent?: boolean }) => void;
    voiceInput: UseVoiceInputResult;
}
