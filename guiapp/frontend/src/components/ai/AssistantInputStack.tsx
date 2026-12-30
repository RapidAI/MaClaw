import { memo } from "react";
import type React from "react";
import { BufferQueuePanel } from "./BufferQueuePanel";
import { AssistantInputComposer } from "./AssistantInputComposer";
import type { Theme } from "./aiAssistantPanelTheme";
import type { ComposeAction, FireSlashCommand, PlusMenuActionId } from "./composeAction";
import type { AttachmentInfo, BufferEntry } from "./useBufferQueue";
import type { PromptHistoryAttachment } from "./promptHistory";
import type { UseVoiceInputResult } from "./useVoiceInput";
import type { AssistantPermissionMode } from "./AssistantInputComposerTypes";
import type { AIAssistantMCPResourceRef } from "../remote/MCPManagementTypes";
import { tailText } from "../../i18n/mnTail"

interface AssistantInputStackProps {
    /** Whether the retained assistant panel is visible in the app shell. */
    active?: boolean;
    attachButtonTestId?: string;
    browseFile: () => void;
    canSend: boolean;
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
    editingEntryId: string | null;
    exitHistoryBrowsing: () => boolean;
    finishVoicePointer: (event: React.PointerEvent<HTMLButtonElement>) => void;
    handleCancel: () => void;
    handleEditEntry: (id: string) => void;
    handleCancelEdit: () => void;
    handleClearInput: () => void;
    handleDragOver: (event: React.DragEvent<HTMLElement>) => void;
    handleDrop: (event: React.DragEvent<HTMLElement>) => void;
    fileDropDisabled?: boolean;
    handlePaste: (event: React.ClipboardEvent<HTMLTextAreaElement>) => void;
    handleSaveEdit: (id: string, text: string, attachments: AttachmentInfo[]) => void;
    handleFireEntry: (id: string) => void;
    handleTextareaClick?: (event: React.MouseEvent<HTMLTextAreaElement>) => void;
    handleTextareaKeyDownBefore?: (event: React.KeyboardEvent<HTMLTextAreaElement>) => boolean;
    handleTextareaKeyUp?: (event: React.KeyboardEvent<HTMLTextAreaElement>) => void;
    isEntryInFlight?: (id: string) => boolean;
    handleSend: () => void;
    handleVoiceClick: () => void;
    handleVoicePointerDown: (event: React.PointerEvent<HTMLButtonElement>) => void;
    handleVoicePointerLeave: (event: React.PointerEvent<HTMLButtonElement>) => void;
    inputAreaHeight: number | null;
    inputBarTestId?: string;
    inputLocked: boolean;
    /** Disables the textarea (no type-ahead), e.g. while record_audio is live. */
    hardLockInput?: boolean;
    inputOverlay?: React.ReactNode;
    allowInputOverflow?: boolean;
    inputRef: React.Ref<HTMLTextAreaElement>;
    inputRowTestId?: string;
    inputValue: string;
    /** See AssistantInputComposerProps.ownDraft */
    ownDraft?: boolean;
    /** See AssistantInputComposerProps.draftEpoch */
    draftEpoch?: number;
    inline: boolean;
    /** See AssistantInputComposerProps.flushBottom */
    flushBottom?: boolean;
    isBusy: boolean;
    isSelectionCollapsedAtBoundary: (direction: "up" | "down") => boolean;
    lang: string;
    onRemoveMCPResource?: (serverId: string, uri: string) => void;
    pendingAttachments: AttachmentInfo[];
    pendingMCPResources?: AIAssistantMCPResourceRef[];
    permissionMode?: AssistantPermissionMode;
    taskCommandAllowed?: boolean;
    showPermissionMode?: boolean;
    showWorkspacePermissionOption?: boolean;
    onPermissionModeChange?: (mode: AssistantPermissionMode) => void;
    pendingAttachmentsTestId?: string;
    placeholderText: string;
    queuePanelTestId?: string;
    queue: BufferEntry[];
    ready: boolean;
    recallHistory: (direction: "up" | "down") => boolean;
    rememberHistoryEdit: (value: string) => void;
    removeEntry: (id: string) => void;
    removeSelectedFile?: (filePath: string) => void;
    reorderEntry: (fromIndex: number, toIndex: number) => void;
    resizeInput: (target?: HTMLTextAreaElement) => void;
    selectedFilePaths: string[];
    setPendingAttachments: React.Dispatch<React.SetStateAction<AttachmentInfo[]>>;
    showBusySpinner: boolean;
    showMemoryUsage?: boolean;
    showResizeHandle?: boolean;
    showVoiceInput?: boolean;
    submittedPrompts?: string[];
    submittedPromptAttachments?: PromptHistoryAttachment[][];
    onHistoryTextAccepted?: (text: string) => void;
    sendButtonStyle?: React.CSSProperties;
    sendButtonTestId?: string;
    startInputResize: (event: React.MouseEvent<HTMLDivElement>) => void;
    textareaAriaLabel?: string;
    textareaTestId?: string;
    theme: Theme;
    themeMode: "light" | "dark";
    toolbarTestId?: string;
    /** Extra content rendered in the left toolbar group, after the permission-mode button. */
    trailingToolbarContent?: React.ReactNode;
    /** Pinned to the right edge of the left toolbar group, in the gap before send. */
    toolbarEndContent?: React.ReactNode;
    updateInputValue: (value: string, options?: { deferParent?: boolean }) => void;
    voiceInput: UseVoiceInputResult;
}

function AssistantInputStackImpl(props: AssistantInputStackProps) {
    const {
        active = true, attachButtonTestId, browseFile, canSend, cancelPending, cancelSession, cancelTitle, clearSelectedFile, composeAction, editingEntryId,
        exitHistoryBrowsing, finishVoicePointer, handleCancel, handleEditEntry, handleCancelEdit, handleClearInput, handleDragOver, handleDrop, fileDropDisabled, handlePaste,
        handleSaveEdit, handleFireEntry, handleSend, handleTextareaClick, handleTextareaKeyDownBefore, handleTextareaKeyUp,
        handleVoiceClick, handleVoicePointerDown, handleVoicePointerLeave, inputAreaHeight, inputBarTestId,
        isEntryInFlight,
        inputLocked, hardLockInput = false, inputOverlay, allowInputOverflow = true, inputRef, inputRowTestId, inputValue, ownDraft, draftEpoch, inline, flushBottom = false, isBusy, isSelectionCollapsedAtBoundary, lang, onComposeActionChange, onFireSlashCommand, onInsertTemplate, onPlusMenuAction, onRemoveMCPResource, pendingAttachments, pendingMCPResources,
        pendingAttachmentsTestId, permissionMode, taskCommandAllowed, showPermissionMode, showWorkspacePermissionOption, onPermissionModeChange, placeholderText, queue, queuePanelTestId, ready, recallHistory, rememberHistoryEdit, removeEntry, removeSelectedFile, reorderEntry,
        resizeInput, selectedFilePaths, setPendingAttachments, showBusySpinner, showMemoryUsage, showResizeHandle = true,
        showVoiceInput, submittedPrompts, submittedPromptAttachments, onHistoryTextAccepted, sendButtonStyle, sendButtonTestId, startInputResize, textareaAriaLabel, textareaTestId, theme: t,
        themeMode, toolbarEndContent, toolbarTestId, trailingToolbarContent, updateInputValue, voiceInput,
    } = props;

    const queuePanel = queue.length > 0 ? (
        <BufferQueuePanel
            queue={queue}
            lang={lang}
            theme={t}
            themeMode={themeMode}
            editingEntryId={editingEntryId}
            onEdit={handleEditEntry}
            onCancelEdit={handleCancelEdit}
            onSaveEdit={handleSaveEdit}
            onDelete={removeEntry}
            onReorder={reorderEntry}
            onFireEntry={handleFireEntry}
            isEntryInFlight={isEntryInFlight}
        />
    ) : null;

    return (
        <>
            {showResizeHandle && <div
                data-testid="ai-input-resize-handle"
                onMouseDown={startInputResize}
                title={tailText(lang ?? "", "Drag to resize the input area", "拖动调整输入区高度")}
                style={{
                    height: "8px",
                    cursor: "ns-resize",
                    background: "transparent",
                    borderTop: inline ? `1px solid ${t.divider}` : "none",
                    borderBottom: inline ? `1px solid ${t.inputBarBorder}` : "none",
                    flexShrink: 0,
                    display: "flex",
                    alignItems: "center",
                    justifyContent: "center",
                    ['--wails-draggable' as any]: 'no-drag',
                }}
            >
                <span style={{ width: "42px", height: "2px", borderRadius: "999px", background: t.textMuted, opacity: 0.42, pointerEvents: "none" }} />
            </div>}
            <div
                data-testid="ai-input-stack"
                className="mc-input-stack"
                style={{
                    display: "flex",
                    flexDirection: "column",
                    flexShrink: 0,
                    minHeight: inputAreaHeight ? "72px" : undefined,
                    maxHeight: "55%",
                    height: inputAreaHeight ? `${inputAreaHeight}px` : undefined,
                    minWidth: 0,
                    overflow: allowInputOverflow ? "visible" : "hidden",
                    background: inline ? t.inputBarBg : "transparent",
                    borderTop: inline ? `1px solid ${t.inputBarBorder}` : "none",
                    ['--wails-draggable' as any]: 'no-drag',
                }}
            >
                {queuePanelTestId && queuePanel ? <div data-testid={queuePanelTestId}>{queuePanel}</div> : queuePanel}
                <AssistantInputComposer
                    active={active}
                    attachButtonTestId={attachButtonTestId}
                    browseFile={browseFile}
                    canSend={canSend}
                    cancelPending={cancelPending}
                    cancelSession={cancelSession}
                    cancelTitle={cancelTitle}
                    clearSelectedFile={clearSelectedFile}
                    composeAction={composeAction}
                    exitHistoryBrowsing={exitHistoryBrowsing}
                    onComposeActionChange={onComposeActionChange}
                    onFireSlashCommand={onFireSlashCommand}
                    onInsertTemplate={onInsertTemplate}
                    onPlusMenuAction={onPlusMenuAction}
                    finishVoicePointer={finishVoicePointer}
                    handleCancel={handleCancel}
                    handleClearInput={handleClearInput}
                    handleDragOver={handleDragOver}
                    handleDrop={handleDrop}
                    fileDropDisabled={fileDropDisabled}
                    handlePaste={handlePaste}
                    handleSend={handleSend}
                    handleTextareaClick={handleTextareaClick}
                    handleTextareaKeyDownBefore={handleTextareaKeyDownBefore}
                    handleTextareaKeyUp={handleTextareaKeyUp}
                    handleVoiceClick={handleVoiceClick}
                    handleVoicePointerDown={handleVoicePointerDown}
                    handleVoicePointerLeave={handleVoicePointerLeave}
                    inputAreaHeight={inputAreaHeight}
                    inputBarTestId={inputBarTestId}
                    inputLocked={inputLocked}
                    hardLockInput={hardLockInput}
                    inputOverlay={inputOverlay}
                    inputRef={inputRef}
                    inputRowTestId={inputRowTestId}
                    inputValue={inputValue}
                    ownDraft={ownDraft}
                    draftEpoch={draftEpoch}
                    inline={inline}
                    flushBottom={flushBottom}
                    isBusy={isBusy}
                    isSelectionCollapsedAtBoundary={isSelectionCollapsedAtBoundary}
                    lang={lang}
                    onRemoveMCPResource={onRemoveMCPResource}
                    pendingAttachments={pendingAttachments}
                    pendingMCPResources={pendingMCPResources}
                    pendingAttachmentsTestId={pendingAttachmentsTestId}
                    permissionMode={permissionMode}
                    taskCommandAllowed={taskCommandAllowed}
                    showPermissionMode={showPermissionMode}
                    showWorkspacePermissionOption={showWorkspacePermissionOption}
                    onPermissionModeChange={onPermissionModeChange}
                    placeholderText={placeholderText}
                    ready={ready}
                    recallHistory={recallHistory}
                    rememberHistoryEdit={rememberHistoryEdit}
                    removeSelectedFile={removeSelectedFile}
                    resizeInput={resizeInput}
                    selectedFilePaths={selectedFilePaths}
                    setPendingAttachments={setPendingAttachments}
                    showBusySpinner={showBusySpinner}
                    showMemoryUsage={showMemoryUsage}
                    showVoiceInput={showVoiceInput}
                    submittedPrompts={submittedPrompts}
                    submittedPromptAttachments={submittedPromptAttachments}
                    onHistoryTextAccepted={onHistoryTextAccepted}
                    sendButtonStyle={sendButtonStyle}
                    sendButtonTestId={sendButtonTestId}
                    textareaAriaLabel={textareaAriaLabel}
                    textareaTestId={textareaTestId}
                    theme={t}
                    themeMode={themeMode}
                    toolbarTestId={toolbarTestId}
                    toolbarEndContent={toolbarEndContent}
                    trailingToolbarContent={trailingToolbarContent}
                    updateInputValue={updateInputValue}
                    voiceInput={voiceInput}
                />
            </div>
        </>
    );
}

export const AssistantInputStack = memo(AssistantInputStackImpl);
