import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { companionCommandBubble, companionFill, companionNoteAlias, companionPaperAlias, companionPaperNotice, companionSay, cs, getCompanionUiLang, setCompanionUiLang } from "../../i18n/mnCompanion";
import { normalizeLang } from "../../i18n/langSelect";
import {
    ChooseFileCompanionFiles,
    CancelFileCompanionGeneration,
    CancelFileCompanionTurn,
    CancelFileCompanionWebGeneration,
    CancelFileCompanionWebTurn,
    StopFileCompanionWebNote,
    FileCompanionDiscardWebNote,
    FileCompanionWebPlayerLeft,
    ClearFileCompanionChat,
    ClearFileCompanionWebChat,
    FileCompanionChooseConvertDestination,
    FileCompanionConvertScan,
    FileCompanionExportChatCloud,
    FileCompanionExportChatPDF,
    FileCompanionExportChatTeX,
    FileCompanionExportPDF,
    FileCompanionExportProject,
    FileCompanionExportTeX,
    FileCompanionExportWebChatCloud,
    FileCompanionExportWebChatPDF,
    FileCompanionExportWebChatTeX,
    FileCompanionExportWebPDF,
    FileCompanionExportWebTeX,
    FileCompanionFigureDataURL,
    FileCompanionImportKnowledge,
    FileCompanionOpen,
    FileCompanionOpenArxiv,
    FileCompanionOpenRemoteFile,
    FileCompanionSearchArxiv,
    FileCompanionOpenWebPage,
    ImportFileCompanionShare,
    FileCompanionPDFScan,
    FileCompanionPlayerHide,
    FileCompanionPlayerPlace,
    FileCompanionPlayerSupported,
    FileCompanionReplaceOffice,
    FileCompanionResumePaths,
    FileCompanionSaveText,
    FileCompanionUIReady,
    FileCompanionUploadCloud,
    ShowItemInFolder,
    GetBrandInfo,
    GetCurrentLanguage,
    GetFileCompanionBoot,
    FileCompanionTakeLibraryView,
    FileCompanionTakePlaces,
    ListFileCompanionLibrary,
    SetFileCompanionOpenSet,
    AddFileCompanionShareNote,
    ReviewFileCompanionShareNote,
    InjectFileCompanionGuideReference,
    SendFileCompanionMessage,
    SendFileCompanionWebMessage,
    SyncFileCompanionShare,
    SyncFileCompanionShareMarks,
    SyncFileCompanionShareChat,
    FetchFileCompanionShareMarks,
    FetchFileCompanionShareChat,
} from "../../../wailsjs/go/main/App";
import { FileCompanionTalkPane, dropTalkForTokens, forgetTalkPath, noteTalkBroadcast, registerTalkOffer, revealTalkQuote, selectedTalkRoom, setTalkMode, setTalkQuote, talkMode, talkRooms, talkUnread, useTalkStore, type TalkPart } from "./FileCompanionTalk";
import { EventsOn, WindowFullscreen, WindowGetPosition, WindowGetSize, WindowHide, WindowSetPosition, WindowSetSize, WindowUnfullscreen } from "../../../wailsjs/runtime";
import { createWindowMaximizeRestoreSession } from "../../utils/windowRestoreGeometry";
import { useToast } from "../Toast";
import { companionDiscussionCounts, companionHostShares, companionLibrarySnapshotKey, companionLibrarySync, companionMineShares, companionNoteDecision, companionNoteKey, companionNotePost, companionNotesFrom, companionNotesRevisionWins, companionShareHosts, companionShareNotes, companionSharePathKey, companionInstalledSharePath, companionShouldPullShareMarks, companionShouldPullShareChat, companionShareChatBehind, companionZipKeepsAppliedMarks, companionShareMarksBehind, companionShareDocumentCatchUp, companionWithdrawnNotice, sameCompanionMineShare, takeCompanionLibraryList, CompanionGroupsDialog, CompanionImportDialog, CompanionLibraryView, CompanionPlaceDialog, CompanionShareDialog, type CompanionShareHost, type CompanionShareNote, type CompanionShareRow, type CompanionShareUpdate } from "./FileCompanionLibrary";
import { AssistantReasoningPanel } from "../ai/AssistantReasoningPanel";
import { useReasoningFoldOpen } from "../ai/assistantReasoningFold";
import { useGrowingReasoningBody } from "../ai/assistantReasoningStream";
import { createStreamCoalescer } from "../ai/streamCoalescer";
import { copyTextToClipboard } from "../ai/AssistantReplyCopyButton";
import { MessageContentRenderer } from "../ai/MessageContentRenderer";
import { renderContentWithCodeBlocks, renderInlineMarkdown } from "../ai/aiAssistantMarkdown";
import { lightTheme } from "../ai/aiAssistantPanelTheme";
import type { Theme as AssistantTheme } from "../ai/aiAssistantPanelTheme";
import { isMermaidCodeFence, renderMermaidFenceToPNGDataURL } from "../ai/AssistantMermaidDiagram";
import { isHistoryResetCommandText } from "../ai/composeAction";
import { capReasoningForDisplay, cleanReasoningTrailForBody, resolveVisibleAssistantReply } from "../ai/assistantReasoningBody";
import { createReasoningTrailCleanCache, rememberReasoningTrailClean } from "../ai/reasoningTrailCleanCache";
import { stripAssistantToolCallMarkers } from "../ai/assistantToolCall";
import { useAssistantOutputScroll } from "../ai/useAssistantOutputScroll";
import { CompanionStatus } from "./CompanionNoteStatus";
import { noteClockFor, noteMediaFromKind, type NoteMedia } from "./noteStatusModel";
import { FileCompanionComposer } from "./FileCompanionComposer";
import { CompanionInputQueueTray } from "./CompanionInputQueueTray";
import { useCompanionInputQueue } from "./companionInputQueue";
import { CompanionFigureStrip, type CompanionFigure } from "./CompanionFigureStrip";
import { companionVisibleText, finishCompanionReply, splitCompanionStreamDelta } from "./companionReasoning";
import { companionCodeMathToTex } from "./companionMathMarkdown";
import { PaperResultCard } from "./PaperResultCard";
import { CompanionPaperExportDialog, CompanionSnippetDialog, CompanionTeachingDialog, type CompanionTeachingKind } from "./CompanionToolDialogs";
import { CompanionFileCard, type CompanionFile } from "./CompanionFileCard";
import { NoteResultCard } from "./NoteResultCard";
import { FILE_COMPANION_OPEN_HINT, companionVideoNotePhrase, looksLikeArxivReference, looksLikeCompanionShare, looksLikeDirectFileURL, noteStampAtLineStart, type NoteStampLine } from "./companionNoteSeek";
import { companionDiskPreviewRevision, companionPreviewEpochOnReopen } from "./companionPreviewEpoch";
import { rememberCompanionRequestEpoch, rememberCompanionRequestId } from "./companionRequestRetention";
import { isWindowDragArmTarget, windowDragHandleProps, windowNoDragRegionProps } from "../../utils/windowDrag";
import { AssistantTitleBarNotifications } from "../ai/AssistantTitleBarNotifications";
import { BotCollabChatHost } from "../bots/collab/BotCollabChatHost";
import { BugReportButton } from "../ai/BugReportButton";
import { CompanionAppearanceProvider, useCompanionAppearance } from "./useCompanionAppearance";
import { companionProjectExportJSON, companionProjectMarksJSON, loadPdfBookmarks, PDF_BOOKMARKS_CHANGED_EVENT, savePdfBookmarks } from "./pdfBookmarks";
import { loadPdfMarks, PDF_MARKS_CHANGED_EVENT, savePdfMarks } from "./pdfMarks";
import { loadPdfTranslations, PDF_ANNOTATIONS_CHANGED_EVENT, savePdfTranslations } from "./pdfTranslations";
import { loadPdfDrawings, PDF_DRAWINGS_CHANGED_EVENT, savePdfDrawings } from "./pdfDrawings";
import { CHAT_ANNOTATIONS_CHANGED_EVENT, clipPdfAnnotationBody, clipPdfAnnotationName, loadChatAnnotations, mergeSharedChatAnnotations, newChatAnnotationId, saveChatAnnotations, type ChatAnnotation, type ChatAnnotationPlace, type ChatAnnotationSize } from "./chatAnnotations";
import { CHAT_MARKS_CHANGED_EVENT, CHAT_MARK_TEXT_MAX, loadChatMarks, saveChatMarks, type ChatMark, type ChatMarkColor, type ChatMarkStyle } from "./chatMarks";
import { CompanionChatAnnotationLayer } from "./CompanionChatAnnotations";
import { applyChatHighlights, chatHighlightsSupported, chatMarkAtOffset, chatMessageIndexAt, chatMessageRoot, chatOffsetForPoint, chatSelectionSlices, chatTextSpans, clearChatHighlights, type ChatSelectionSlice } from "./chatMarkAnchors";
import { CompanionChatMarkMenu } from "./CompanionChatMarkMenu";
import { subscribeCompanionReaderState } from "./companionReaderState";
import { FilePreviewView } from "../preview/FilePreviewView";
import { filePreviewKindFromName, type FilePreviewKind } from "../preview/filePreviewKind";

const CLOUD_DISABLE_BYTES = 400 * 1024 * 1024;
// Asked once when a new document has no transcript. A selection is not sent:
// the host would write the reply back into the file.
const FILE_COMPANION_INTRO = "这篇文档是什么？";
// An open share polls often enough that a new reader note, a host decision,
// the host agent's reply, and the host's own new chat show up while the
// discussion is still going. The tick asks only whether anything moved. The
// transcript itself is fetched when its revision changes, so a quiet poll
// stays small. A window with no share keeps the slow cadence. The tick stays
// short because a share can arrive while the window is already open.
const COMPANION_POLL_TICK_MS = 5000;
const COMPANION_POLL_SLOW_TICKS = 12;

export function companionLibraryPollFast(tabs: { shareToken?: string; shareMine?: boolean }[]): boolean {
    return tabs.some((tab) => Boolean(tab.shareToken));
}

// A cleared chat bumps the session generation. Events bound to an older
// generation, and any unbound event after the first clear, stay off the log.
function companionEventCurrent(epochs: Map<string, number>, requests: Map<string, number>, sessionId: string, requestID: string): boolean {
    const current = epochs.get(sessionId) ?? 0;
    const bound = requests.get(requestID);
    if (bound === undefined) return current === 0;
    return bound === current;
}

const COMPANION_CHAT_MIN = 280;
const COMPANION_PREVIEW_MIN = 240;
const COMPANION_SPLIT_HANDLE = 12;

export function clampCompanionChatWidth(next: number, total: number): number {
    const roomForPreview = total - COMPANION_PREVIEW_MIN - COMPANION_SPLIT_HANDLE;
    const max = roomForPreview >= COMPANION_CHAT_MIN ? roomForPreview : COMPANION_CHAT_MIN;
    return Math.min(max, Math.max(COMPANION_CHAT_MIN, Math.round(next)));
}

/** Move only the filename row. scrollIntoView also scrolls the title bar and the page. */
export function revealCompanionTab(
    scrollport: Pick<HTMLElement, "scrollLeft" | "getBoundingClientRect">,
    tab: Pick<HTMLElement, "getBoundingClientRect">,
) {
    const port = scrollport.getBoundingClientRect();
    const item = tab.getBoundingClientRect();
    if (item.left < port.left) {
        scrollport.scrollLeft -= port.left - item.left;
    } else if (item.right > port.right) {
        scrollport.scrollLeft += item.right - port.right;
    }
}

const COMPANION_TAB_EDGE = 1;
const COMPANION_TAB_NUDGE_SLIVER = 24;

export type CompanionTabBox = { left: number; right: number };

// The companion window's screens: the document reader, the 文档管理 screen,
// and the 阅读群组 screen. 分享 overlays as a dialog on any of them.
export type CompanionView = "read" | "library" | "groups";

export type CompanionTabEnds = {
    overflow: boolean;
    canLeft: boolean;
    canRight: boolean;
};

export function companionTabScrollEnds(scrollLeft: number, scrollWidth: number, clientWidth: number): CompanionTabEnds {
    const maxScroll = Math.max(0, scrollWidth - clientWidth);
    const overflow = maxScroll > 1;
    return {
        overflow,
        canLeft: overflow && scrollLeft > 1,
        canRight: overflow && scrollLeft < maxScroll - 1,
    };
}

export function clampCompanionTabScroll(scrollLeft: number, maxScroll: number): number {
    const limit = Math.max(0, maxScroll);
    if (scrollLeft < 0) return 0;
    if (scrollLeft > limit) return limit;
    return scrollLeft;
}

/** Show an end button only when that click would move a filename. A few spare scroll pixels with every name already visible stay button-free. */
export function companionTabEndsFromBoxes(
    scrollLeft: number,
    maxScroll: number,
    port: CompanionTabBox,
    tabs: CompanionTabBox[],
): CompanionTabEnds {
    const limit = Math.max(0, maxScroll);
    const canLeft = limit > 1 && scrollLeft > 1 && companionTabNudgeDelta(port, tabs, -1) > 0;
    const canRight = limit > 1 && scrollLeft < limit - 1 && companionTabNudgeDelta(port, tabs, 1) > 0;
    return {
        overflow: canLeft || canRight,
        canLeft,
        canRight,
    };
}

function companionTabBoxes(node: HTMLElement): CompanionTabBox[] {
    return [...node.querySelectorAll<HTMLElement>('[role="tab"]')].map((tab) => {
        const rect = tab.getBoundingClientRect();
        return { left: rect.left, right: rect.right };
    });
}

function readCompanionTabEnds(node: HTMLElement): CompanionTabEnds {
    const maxScroll = Math.max(0, node.scrollWidth - node.clientWidth);
    const port = node.getBoundingClientRect();
    const boxes = companionTabBoxes(node);
    const widthKnown = port.right > port.left + 1 && boxes.some((box) => box.right > box.left + 1);
    if (!widthKnown) return companionTabScrollEnds(node.scrollLeft, node.scrollWidth, node.clientWidth);
    return companionTabEndsFromBoxes(node.scrollLeft, maxScroll, { left: port.left, right: port.right }, boxes);
}

function assignTabEnds(current: CompanionTabEnds, next: CompanionTabEnds): CompanionTabEnds {
    if (current.overflow === next.overflow && current.canLeft === next.canLeft && current.canRight === next.canRight) return current;
    return next;
}

/** Distance that brings the next clipped filename fully into the row. A sliver jumps one more tab so the click shows a new name. */
export function companionTabNudgeDelta(port: CompanionTabBox, tabs: CompanionTabBox[], direction: -1 | 1): number {
    if (direction > 0) {
        const index = tabs.findIndex((tab) => tab.right > port.right + COMPANION_TAB_EDGE);
        if (index < 0) return 0;
        const item = tabs[index];
        const sliver = item.left >= port.left - COMPANION_TAB_EDGE && item.right - port.right < COMPANION_TAB_NUDGE_SLIVER;
        const target = sliver && index + 1 < tabs.length ? tabs[index + 1] : item;
        return Math.max(0, target.right - port.right);
    }
    let index = -1;
    for (let i = tabs.length - 1; i >= 0; i -= 1) {
        if (tabs[i].left < port.left - COMPANION_TAB_EDGE) {
            index = i;
            break;
        }
    }
    if (index < 0) return 0;
    const item = tabs[index];
    const sliver = item.right <= port.right + COMPANION_TAB_EDGE && port.left - item.left < COMPANION_TAB_NUDGE_SLIVER;
    const target = sliver && index > 0 ? tabs[index - 1] : item;
    return Math.max(0, port.left - target.left);
}

type CompanionDoc = {
    path?: string;
    Path?: string;
    name?: string;
    Name?: string;
    editable?: boolean;
    Editable?: boolean;
    readOnly?: boolean;
    ReadOnly?: boolean;
    canExport?: boolean;
    CanExport?: boolean;
    content?: string;
    Content?: string;
    loadedHash?: string;
    LoadedHash?: string;
    sessionId?: string;
    SessionID?: string;
    size?: number;
    Size?: number;
    modified?: number;
    Modified?: number;
    error?: string;
    Error?: string;
    readOnlyReason?: string;
    ReadOnlyReason?: string;
    messages?: CompanionMessageDoc[];
    Messages?: CompanionMessageDoc[];
    highlights?: unknown;
    Highlights?: unknown;
    // A project zip also carries the host's answer marks, placed notes, and
    // freehand drawings. Older projects omit the latter fields.
    chatMarks?: unknown;
    ChatMarks?: unknown;
    chatAnnotations?: unknown;
    ChatAnnotations?: unknown;
    annotations?: unknown;
    Annotations?: unknown;
    drawings?: unknown;
    Drawings?: unknown;
    bookmarks?: unknown;
    Bookmarks?: unknown;
    notes?: unknown;
    Notes?: unknown;
    translations?: unknown;
    Translations?: unknown;
    imported?: boolean;
    Imported?: boolean;
};

type CompanionMessageDoc = { role?: string; Role?: string; text?: string; Text?: string; reasoning?: string; Reasoning?: string; resultPath?: string; ResultPath?: string; noteCardPath?: string; NoteCardPath?: string; webNote?: boolean; WebNote?: boolean; figures?: unknown[]; Figures?: unknown[]; files?: unknown[]; Files?: unknown[] };

type SaveResult = {
    saved?: boolean;
    Saved?: boolean;
    conflict?: boolean;
    Conflict?: boolean;
    diskHash?: string;
    DiskHash?: string;
    error?: string;
    Error?: string;
};

// Mirrors guiapp.CompanionChatTurn. Declared here rather than imported from
// models.ts so this component owns the shape the Go side accepts: a role and
// the Markdown body, nothing else.
type CompanionChatTurn = { role: "user" | "assistant"; content: string };

type ChatMessage = { id: string; role: "user" | "assistant"; text: string; reasoning?: string; resultPath?: string; noteCardPath?: string; webNote?: boolean; injected?: boolean; figures?: CompanionFigure[]; files?: CompanionFile[]; discussion?: { askedBy: string; question: string } };
// Stable identity keeps the scroll-follow effect from re-planning on every
// render while no file is open.
const NO_COMPANION_MESSAGES: ChatMessage[] = [];
const NO_CHAT_MARKS: ChatMark[] = [];
const NO_CHAT_ANNOTATIONS: ChatAnnotation[] = [];
// One stable empty result for an idle window, so an export that has nothing to
// build does not hand a new object to every effect that depends on it.
const EMPTY_CHAT_EXPORT: CompanionChatExport = { turns: [], missingFigures: 0, missingDiagrams: 0 };

// Figures come from Go with lower-case JSON tags and from tests and restored
// history as plain objects, so both spellings of each field are read.
function figureFromValue(value: unknown): CompanionFigure | null {
    if (!value || typeof value !== "object") return null;
    const item = value as { label?: unknown; Label?: unknown; caption?: unknown; Caption?: unknown; path?: unknown; Path?: unknown };
    const path = String(item.path ?? item.Path ?? "").trim();
    if (!path) return null;
    const label = String(item.label ?? item.Label ?? "").trim();
    const caption = String(item.caption ?? item.Caption ?? "").trim();
    return { label, caption, path };
}

function figuresFromValue(raw: unknown): CompanionFigure[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: CompanionFigure[] = [];
    list.forEach((entry) => {
        const figure = figureFromValue(entry);
        if (figure) out.push(figure);
    });
    return out;
}

// Produced files come from Go with lower-case JSON tags and from restored
// history as plain objects, so both spellings of each field are read.
function fileFromValue(value: unknown): CompanionFile | null {
    if (!value || typeof value !== "object") return null;
    const item = value as { label?: unknown; Label?: unknown; path?: unknown; Path?: unknown; size?: unknown; Size?: unknown };
    const path = String(item.path ?? item.Path ?? "").trim();
    if (!path) return null;
    const label = String(item.label ?? item.Label ?? "").trim();
    const size = Number(item.size ?? item.Size ?? 0);
    return { label, path, size: Number.isFinite(size) && size > 0 ? size : undefined };
}

function filesFromValue(raw: unknown): CompanionFile[] {
    const list = Array.isArray(raw) ? raw : [];
    const out: CompanionFile[] = [];
    list.forEach((entry) => {
        const file = fileFromValue(entry);
        if (file) out.push(file);
    });
    return out;
}

const assistantMark = ":assistant";

function paperRequestOf(messageID: string): string {
    return messageID.endsWith(assistantMark) ? messageID.slice(0, -assistantMark.length) : "";
}

type CompanionTab = {
    path: string;
    name: string;
    editable: boolean;
    readOnly: boolean;
    canExport: boolean;
    content: string;
    loadedHash: string;
    sessionId: string;
    size: number;
    modified: number;
    error: string;
    draft: string;
    selection: string;
    selectionStart: number;
    messages: ChatMessage[];
    readOnlyReason: string;
    status: string;
    noteStartedAt?: number;
    phaseStartedAt?: number;
    dirty: boolean;
    conflict: boolean;
    diskHash: string;
    confirmOverwrite: boolean;
    previewEpoch: number;
    shareToken?: string;
    shareMine?: boolean;
    notes?: CompanionShareNote[];
    saveError: string;
    /** Rendered view for HTML tabs; source editing when false. */
    preview: boolean;
    kind?: "web";
    frameUrl?: string;
};

function tabNoteKind(tab: { kind?: "web"; name: string }): NoteMedia {
    return tab.kind === "web" ? "web" : noteMediaFromKind(filePreviewKindFromName(tab.name), tab.name);
}

// The backend emits this when the main window writes a new language.
// The string matches guiapp/ui_language.go.
export const COMPANION_UI_LANGUAGE_EVENT = "ui-language:changed";

function companionLanguagePayload(payload: unknown): string {
    // Wails Notify hands the callback the data array. The test runtime emits
    // the string itself. A dropped array leaves the window on its startup language.
    const raw = Array.isArray(payload) ? payload[0] : payload;
    if (typeof raw === "string") return raw.trim();
    if (raw && typeof raw === "object") {
        const value = (raw as { language?: unknown }).language;
        if (typeof value === "string") return value.trim();
    }
    return "";
}

type ConvertDoneBody = {
    path: string;
    ok: boolean;
    scan: boolean;
    complete: boolean;
    pending: boolean;
    pdf: string;
    message: string;
    saveFailed: boolean;
};

function readConvertDone(payload: unknown): ConvertDoneBody | null {
    if (!payload || typeof payload !== "object") return null;
    const body = payload as Record<string, unknown>;
    const path = String(body.path ?? body.Path ?? "").trim();
    if (!path) return null;
    return {
        path,
        ok: (body.ok ?? body.OK) === true,
        scan: (body.scan ?? body.Scan) !== false,
        complete: (body.complete ?? body.Complete) === true,
        pending: (body.pending ?? body.Pending) === true,
        pdf: String(body.pdf ?? body.Pdf ?? "").trim(),
        message: String(body.message ?? body.Message ?? "").trim(),
        saveFailed: (body.save_failed ?? body.SaveFailed) === true,
    };
}

function withConvertFile(path: string, text: string): string {
    const name = path.split(/[/\\]/).pop() || "";
    if (!name) return text;
    const lead = `「${name}」`;
    return text.startsWith(lead) ? text : lead + text;
}

function field<T>(doc: CompanionDoc, lower: keyof CompanionDoc, upper: keyof CompanionDoc, fallback: T): T {
    const value = doc[lower] ?? doc[upper];
    return (value === undefined || value === null ? fallback : value) as T;
}

function companionDocumentPaths(raw: unknown): string[] {
    if (!Array.isArray(raw)) return [];
    return raw.filter((item): item is string => typeof item === "string" && item.trim() !== "");
}

function bootPaths(boot: { paths?: unknown; Paths?: unknown } | null | undefined): string[] {
    return companionDocumentPaths(boot?.paths ?? boot?.Paths);
}

function bootPlaces(boot: { place?: unknown; Place?: unknown } | null | undefined): string[] {
    const value = boot?.place ?? boot?.Place;
    return Array.isArray(value) ? value.filter((item): item is string => typeof item === "string" && item.trim() !== "") : [];
}

// placeKey folds the spellings one browser add uses for the same file.
// The open call and the category request can arrive in either order, and
// Windows paths differ by slash and drive-letter case.
function placeKey(path: string): string {
    return path.trim().replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

// A category request is paired with one open. serial 0 is the next open of
// that file. A later open gets a new serial, so an older failure cannot
// answer it.
type PlaceWant = { gen: number; serial: number };

function bootNotice(boot: { notice?: unknown; Notice?: unknown } | null | undefined): string {
    const value = boot?.notice ?? boot?.Notice;
    return typeof value === "string" ? value.trim() : "";
}

function noticeCodeFromEvent(payload: unknown): string {
    const raw = Array.isArray(payload) ? payload[0] : payload;
    if (typeof raw === "string") return raw.trim();
    if (raw && typeof raw === "object") {
        const body = raw as { notice?: unknown; code?: unknown };
        const value = body.notice ?? body.code;
        if (typeof value === "string") return value.trim();
    }
    return "";
}

function companionTabStaysInOpenSet(tab: { path: string; error?: string }): boolean {
    if (!tab.path) return false;
    switch (tab.error) {
        case "file not found":
        case "directories are not opened as tabs":
        case "empty path":
        case "path contains NUL":
            return false;
        default:
            return true;
    }
}

export function companionOpenSetPaths(tabs: { path: string; error?: string }[], active: string): string[] {
    const paths: string[] = [];
    const activeTab = tabs.find((tab) => tab.path === active && companionTabStaysInOpenSet(tab));
    if (activeTab?.path) paths.push(activeTab.path);
    for (const tab of tabs) {
        if (!companionTabStaysInOpenSet(tab) || paths.includes(tab.path)) continue;
        paths.push(tab.path);
    }
    return paths;
}

function isDirectoryError(error: string): boolean {
    return /director/i.test(error);
}

function fileErrorText(error: string): string {
    switch (error) {
        case "file is not readable":
        case "path is not readable":
            return cs("没有读取权限");
        case "file not found":
            return cs("找不到文件");
        case "directories are not opened as tabs":
            return cs("不支持打开文件夹");
        default:
            return cs(error);
    }
}

function turnErrorText(error: string): string {
    switch (error) {
        case "truncated extract cannot be written":
            return cs("摘录被截断，已拒绝写回");
        case "file changed on disk":
            return cs("文件在磁盘上已被修改");
        case "file is read only":
        case "file is not writable":
            return cs("没有写入权限");
        case "path is outside the open file":
            return cs("这个文件没有打开");
        default:
            return cs(error);
    }
}

function exportSaveError(raw: string): string {
    const lower = raw.toLowerCase();
    if (lower.includes("not enough space") || lower.includes("no space left") || lower.includes("disk full")) return cs("磁盘已满");
    if (lower.includes("access is denied") || lower.includes("permission denied")) return cs("没有写入权限");
    return cs("无法保存到该位置");
}

// Wails rejects a Go error as a plain string: window.wails.Callback passes
// message.error through, and that value is not an Error. Reading only
// Error.message hides 需要分享密码, so the password box never opens.
function bindingErrorText(err: unknown): string {
    if (err instanceof Error) return err.message.trim();
    if (typeof err === "string") return err.trim();
    return "";
}

// Wails delivers a Go error as a string, not an Error. Read that sentence
// first, then translate once. Callers that match 需要分享密码 must keep the
// raw sentence from bindingErrorText.
function shownHostError(err: unknown, fallbackZh: string): string {
    return turnErrorText(bindingErrorText(err) || fallbackZh);
}

function exportErrorText(err: unknown): string {
    const raw = bindingErrorText(err);
    if (raw.includes("MaClaw Hub login is required")) return cs("需要先在主窗口登录，才能上传到云盘");
    if (raw.includes("upload mobile document failed") || raw.includes("Hub upload") || raw.includes("decode upload response")) return cs("上传到云盘失败，请稍后重试");
    if (raw === "web session is not open") return cs("这个页面没有打开");
    if (raw === "path is outside the open file") return cs("这个文件没有打开");
    if (raw === "file is empty") return cs("文件是空的");
    // Only the upload of a folder uses this sentence. A save error such as
    // "The directory name is invalid", or a path that contains "director",
    // is a failed PDF write.
    if (raw === "path is a directory") return cs("不支持上传文件夹");
    if (raw.includes("创建目录失败") || raw.includes("写入 PDF 失败") || raw.includes("写入 LaTeX 失败")) return exportSaveError(raw);
    if (raw === "file too large to compress safely") return cs("文件太大，无法上传到云盘");
    return (raw && cs(raw)) || cs("操作失败");
}

function knowledgeResultText(result: { imported_files?: number; failed_files?: number; skipped_files?: number; last_item_reason?: string } | null | undefined): { ok: boolean; text: string } {
    const imported = Number(result?.imported_files ?? 0);
    const failed = Number(result?.failed_files ?? 0);
    const skipped = Number(result?.skipped_files ?? 0);
    if (failed > 0 && imported === 0) {
        const reason = String(result?.last_item_reason ?? "").trim();
        return { ok: false, text: reason ? companionFill(getCompanionUiLang(), "导入知识库失败：${reason}", { reason: cs(reason) }) : cs("导入知识库失败") };
    }
    if (imported === 0 && skipped > 0) return { ok: true, text: cs("文件已在桌面知识库中") };
    return { ok: true, text: cs("已进入桌面知识库") };
}

function docFieldJSON(doc: CompanionDoc, lower: string, upper: string): string {
    const has = Object.prototype.hasOwnProperty.call(doc, lower) || Object.prototype.hasOwnProperty.call(doc, upper);
    if (!has) return "[]";
    const value = (doc as Record<string, unknown>)[lower] ?? (doc as Record<string, unknown>)[upper];
    return JSON.stringify(value ?? []);
}

function messagesFromDoc(doc: CompanionDoc): ChatMessage[] {
    const raw = doc.messages ?? doc.Messages;
    if (!Array.isArray(raw)) return [];
    const out: ChatMessage[] = [];
    raw.forEach((item, index) => {
        if (!item || typeof item !== "object") return;
        const role = item.role ?? item.Role;
        if (role !== "user" && role !== "assistant") return;
        const text = companionVisibleText(String(item.text ?? item.Text ?? ""));
        const reasoning = role === "assistant" ? companionVisibleText(String(item.reasoning ?? item.Reasoning ?? "")) : "";
        const resultPath = role === "assistant" ? String(item.resultPath ?? item.ResultPath ?? "").trim() : "";
        const noteCardPath = role === "assistant" ? String(item.noteCardPath ?? item.NoteCardPath ?? "").trim() : "";
        const webNote = role === "assistant" && (item.webNote === true || item.WebNote === true);
        const figures = role === "assistant" ? figuresFromValue(item.figures ?? item.Figures) : [];
        const files = role === "assistant" ? filesFromValue(item.files ?? item.Files) : [];
        if (!text.trim() && !reasoning.trim() && !resultPath && !noteCardPath) return;
        out.push({ id: `restored:${index}`, role, text, reasoning, resultPath: resultPath || undefined, noteCardPath: noteCardPath || undefined, webNote, figures: figures.length > 0 ? figures : undefined, files: files.length > 0 ? files : undefined });
    });
    return out;
}

function eventBody(payload: unknown): Record<string, unknown> | null {
    if (typeof payload === "string") {
        const trimmed = payload.trim();
        if (!trimmed) return null;
        try {
            const parsed = JSON.parse(trimmed) as unknown;
            if (parsed && typeof parsed === "object") return parsed as Record<string, unknown>;
        } catch {
            return { text: payload };
        }
        return null;
    }
    if (payload && typeof payload === "object") return payload as Record<string, unknown>;
    return null;
}

function eventString(body: Record<string, unknown>, ...keys: string[]): string {
    for (const key of keys) {
        const value = body[key];
        if (typeof value === "string") return value;
    }
    return "";
}

function officePayloadJSON(text: string, name: string): string {
    const ext = name.toLowerCase().split(".").pop() || "";
    if (ext !== "xlsx" && ext !== "pptx") return "";
    let raw = text.trim();
    if (raw.startsWith("```")) {
        const nl = raw.indexOf("\n");
        if (nl >= 0) raw = raw.slice(nl + 1);
        raw = raw.trim().replace(/```$/, "").trim();
    }
    const start = raw.indexOf("{");
    const end = raw.lastIndexOf("}");
    if (start < 0 || end <= start) return "";
    const body = raw.slice(start, end + 1);
    try {
        const parsed = JSON.parse(body) as Record<string, unknown>;
        if (ext === "xlsx" && !Object.prototype.hasOwnProperty.call(parsed, "sheets")) return "";
        if (ext === "pptx" && !Object.prototype.hasOwnProperty.call(parsed, "slides")) return "";
        return body;
    } catch {
        return "";
    }
}

function notesFromDoc(doc: CompanionDoc): CompanionShareNote[] | undefined {
    const has = Object.prototype.hasOwnProperty.call(doc, "notes") || Object.prototype.hasOwnProperty.call(doc, "Notes");
    if (!has) return undefined;
    const value = (doc as Record<string, unknown>).notes ?? (doc as Record<string, unknown>).Notes;
    return companionNotesFrom(value);
}

function tabFromDoc(doc: CompanionDoc, fallbackPath: string): CompanionTab {
    const path = field(doc, "path", "Path", fallbackPath);
    const name = field(doc, "name", "Name", path.split(/[/\\]/).pop() || path);
    const content = field(doc, "content", "Content", "");
    return {
        path,
        name,
        editable: field(doc, "editable", "Editable", false),
        readOnly: field(doc, "readOnly", "ReadOnly", !field(doc, "editable", "Editable", false)),
        canExport: field(doc, "canExport", "CanExport", false),
        content,
        loadedHash: field(doc, "loadedHash", "LoadedHash", ""),
        sessionId: field(doc, "sessionId", "SessionID", ""),
        size: Number(field(doc, "size", "Size", 0)) || 0,
        modified: Number(field(doc, "modified", "Modified", 0)) || 0,
        error: field(doc, "error", "Error", ""),
        draft: "",
        selection: "",
        selectionStart: -1,
        messages: messagesFromDoc(doc),
        readOnlyReason: field(doc, "readOnlyReason", "ReadOnlyReason", ""),
        status: "",
        dirty: false,
        conflict: false,
        diskHash: "",
        confirmOverwrite: false,
        previewEpoch: 0,
        saveError: "",
        preview: false,
        notes: notesFromDoc(doc),
    };
}

// The rendered view survives a reload only while the fresh doc still has text
// to render; an emptied file drops back to the source side.
function keepsPreviewAcrossReload(next: CompanionTab, wasPreviewing: boolean): boolean {
    return wasPreviewing && next.content.trim() !== "";
}

function selectionOffset(text: string, selectionStart: number): number {
    const start = Number.isFinite(selectionStart) ? selectionStart : text.length;
    return text.slice(0, start).replace(/\r\n/g, "\n").length;
}

function selectionFromEditor(text: string, start: number, end: number): { selection: string; selectionStart: number } {
    const selection = text.slice(start, end);
    if (!selection) return { selection: "", selectionStart: -1 };
    return { selection, selectionStart: selectionOffset(text, start) };
}

function sameSelectionAnchor(content: string, selection: string, selectionStart: number): boolean {
    if (!selection) return selectionStart < 0;
    if (selectionStart < 0) return false;
    const normSelection = selection.replace(/\r\n/g, "\n");
    const normContent = content.replace(/\r\n/g, "\n");
    return normContent.slice(selectionStart, selectionStart + normSelection.length) === normSelection;
}

// 22px is the title-bar size: it leaves 4px of air inside the 30px icon-only
// squares. Compact rows such as the 打开 menu pass their own smaller size.
function CompanionActionIcon({ name, size = 22 }: { name: "paper" | "knowledge" | "cloud" | "sync" | "close" | "markdown" | "latex" | "pdf" | "check" | "open" | "maximize" | "restore" | "project" | "library" | "convert" | "note" | "stop" | "share" | "groups" | "tools" | "science" | "teaching"; size?: number }) {
    const common = {
        fill: "none",
        stroke: "currentColor",
        strokeWidth: 1.8,
        strokeLinecap: "round" as const,
        strokeLinejoin: "round" as const,
    };
    return (
        <svg className="file-companion-tool-icon" data-icon={name} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
            {name === "markdown" && (
                <>
                    <path {...common} d="M3.6 17.2V7.2L8 12.6l4.4-5.4v10" />
                    <path {...common} d="M16.2 8.2v7.2" />
                    <path {...common} d="m13.4 12.8 2.8 2.6 2.8-2.6" />
                </>
            )}
            {name === "latex" && (
                <>
                    <path {...common} d="M3.6 6.4h5.2" />
                    <path {...common} d="M6.2 6.4v7.8" />
                    <path {...common} d="M13.6 10.4h-3.4v5.4h3.4" />
                    <path {...common} d="M10.2 13h3" />
                    <path {...common} d="m14.9 10.4 4.6 6.6" />
                    <path {...common} d="m19.5 10.4-4.6 6.6" />
                </>
            )}
            {name === "project" && (
                <>
                    <path {...common} d="M12 3.4 20.2 8v8L12 20.6 3.8 16V8z" />
                    <path {...common} d="M3.8 8 12 12.6l8.2-4.6" />
                    <path {...common} d="M12 12.6v8" />
                    <path {...common} d="m7.9 5.7 8.2 4.6" />
                </>
            )}
            {name === "pdf" && (
                <>
                    <path {...common} d="M12.6 4.5H7.4a1.8 1.8 0 0 0-1.8 1.8v11.4a1.8 1.8 0 0 0 1.8 1.8h9.2a1.8 1.8 0 0 0 1.8-1.8V10z" />
                    <path {...common} d="M12.6 4.5V10h5.8" />
                    <path {...common} d="M12 13.4v4.2" />
                    <path {...common} d="m9.9 15.4 2.1 2.2 2.1-2.2" />
                </>
            )}
            {name === "note" && (
                <>
                    <path {...common} d="M5.5 4.5h9L18 8v11.5h-12.5z" />
                    <path {...common} d="M14.5 4.5V8H18" />
                    <path {...common} d="m9.4 14.6 4.9-4.9 1.9 1.9-4.9 4.9-2.1.2z" />
                </>
            )}
            {name === "share" && (
                <>
                    <circle {...common} cx="18" cy="5.4" r="2.7" />
                    <circle {...common} cx="6" cy="12" r="2.7" />
                    <circle {...common} cx="18" cy="18.6" r="2.7" />
                    <path {...common} d="m8.4 10.8 7-4" />
                    <path {...common} d="m8.4 13.2 7 4" />
                </>
            )}
            {name === "groups" && (
                <>
                    <circle {...common} cx="9" cy="8" r="2.2" />
                    <circle {...common} cx="16" cy="9.2" r="1.8" />
                    <path {...common} d="M4.8 18.2c.5-2.5 2.3-3.8 4.2-3.8s3.7 1.3 4.2 3.8" />
                    <path {...common} d="M13.6 14.8c1.5-.2 3 .5 3.8 2.2" />
                </>
            )}
            {name === "tools" && (
                <>
                    <path {...common} d="M14.7 6.3a4 4 0 0 0-5.2 5.2L4 17l3 3 5.5-5.5a4 4 0 0 0 5.2-5.2l-2.6 2.6-2.4-.6-.6-2.4 2.6-2.6z" />
                </>
            )}
            {name === "science" && (
                <>
                    <path {...common} d="M9 3h6" />
                    <path {...common} d="M10 3v6.5L5.2 18.2A2 2 0 0 0 7 21h10a2 2 0 0 0 1.8-2.8L14 9.5V3" />
                    <path {...common} d="M8.2 15.5h7.6" />
                </>
            )}
            {name === "teaching" && (
                <>
                    <path {...common} d="M3 9.3 12 5l9 4.3-9 4.3z" />
                    <path {...common} d="M6.5 11.4v4.3c1.3 1.3 3.3 2 5.5 2s4.2-.7 5.5-2v-4.3" />
                    <path {...common} d="M21 9.3v5.2" />
                </>
            )}
            {name === "stop" && <rect {...common} x="7.2" y="7.2" width="9.6" height="9.6" rx="1.6" />}
            {name === "check" && <path {...common} d="m5 12.8 4.4 4.2L19 6.6" />}
            {name === "paper" && (
                <>
                    <path {...common} d="M6.5 3.5h6.8L17.5 8v12.5h-11z" />
                    <path {...common} d="M13.3 3.5V8h4.2" />
                    <path {...common} d="M9 11.5h3.6" />
                    <path {...common} d="M9 14.5h2.2" />
                    <circle {...common} cx="16.3" cy="16.3" r="2.7" />
                    <path {...common} d="m18.3 18.3 2 2" />
                </>
            )}
            {name === "library" && (
                <>
                    <path {...common} d="M4.2 19.6h15.6" />
                    <path {...common} d="M5.8 8h6.8v11.6H5.8z" />
                    <path {...common} d="M9.2 8v11.6" />
                    <path {...common} d="M14.4 19.6 17.3 9.5l2.3.7-3 9.4z" />
                </>
            )}
            {name === "open" && (
                <>
                    <path {...common} d="M4 17.5V6.8a2 2 0 0 1 2-2h3.4a2 2 0 0 1 1.6.8l.9 1.2h8.1a2 2 0 0 1 2 2v1.7" />
                    <path {...common} d="M4.8 10.5h15a1.8 1.8 0 0 1 1.7 2.3l-1.6 5a2 2 0 0 1-1.9 1.4H5.3a1.8 1.8 0 0 1-1.8-2.2z" />
                </>
            )}
            {name === "convert" && (
                <>
                    <path {...common} d="M7 4.4h6.2L17 8.2v11.4H7z" />
                    <path {...common} d="M13.2 4.4v3.8H17" />
                    <path {...common} d="M9.4 13.2h5" />
                    <path {...common} d="m12.7 11.4 1.8 1.8-1.8 1.8" />
                    <path {...common} d="M14.6 16.9h-5" />
                    <path {...common} d="m11.3 15.1-1.8 1.8 1.8 1.8" />
                </>
            )}
            {name === "knowledge" && (
                <>
                    <path {...common} d="M4 19.5v-15A2.5 2.5 0 0 1 6.5 2H20v20H6.5a2.5 2.5 0 0 1 0-5H20" />
                    <path {...common} d="M12 5.4v6.6" />
                    <path {...common} d="m9.6 9.7 2.4 2.4 2.4-2.4" />
                </>
            )}
            {name === "cloud" && (
                <>
                    <path {...common} d="M6.5 12.2h11a3.5 3.5 0 0 0 .2-7 5.5 5.5 0 0 0-10.6 1.5A3.2 3.2 0 0 0 6.5 12.2Z" />
                    <path {...common} d="M12 21.6V16.6" />
                    <path {...common} d="m9.3 18.9 2.7-2.7 2.7 2.7" />
                </>
            )}
            {name === "sync" && (
                <>
                    <path {...common} d="M6.5 12.2h11a3.5 3.5 0 0 0 .2-7 5.5 5.5 0 0 0-10.6 1.5A3.2 3.2 0 0 0 6.5 12.2Z" />
                    <path {...common} d="M9.6 21.4v-4.9" />
                    <path {...common} d="m7.7 18.4 1.9-1.9 1.9 1.9" />
                    <path {...common} d="M14.4 15.7v4.4" />
                    <path {...common} d="m12.5 18.2 1.9 1.9 1.9-1.9" />
                </>
            )}
            {name === "close" && (
                <>
                    <path {...common} d="M5.2 5.2 18.8 18.8" />
                    <path {...common} d="M18.8 5.2 5.2 18.8" />
                </>
            )}
            {/* The window controls draw the Windows caption glyphs (maximize
               square, stacked restore squares, close X) so the two title-bar
               buttons read as the standard window chrome. */}
            {name === "maximize" && <rect {...common} x="4.6" y="4.6" width="14.8" height="14.8" rx="1.3" />}
            {name === "restore" && (
                <>
                    <rect {...common} x="3.4" y="6.8" width="13" height="13" rx="1.2" />
                    <path {...common} d="M7.6 6.8V4.5a1.1 1.1 0 0 1 1.1-1.1h10.7a1.1 1.1 0 0 1 1.1 1.1v10.7a1.1 1.1 0 0 1-1.1 1.1h-2.3" />
                </>
            )}
        </svg>
    );
}

type CompanionToolMenuKey = "tools" | "science" | "teaching";

function CompanionToolbarMenu({ menu, open, onToggle, label, title, children }: { menu: CompanionToolMenuKey; open: boolean; onToggle: () => void; label: string; title: string; children: ReactNode }) {
    const panelId = `file-companion-${menu}-menu-panel`;
    return (
        <div className="file-companion-tool-menu-anchor" data-menu={menu} data-testid={`file-companion-${menu}-menu-anchor`}>
            <button
                type="button"
                className="file-companion-tool file-companion-tool--icon file-companion-tool--menu"
                data-testid={`file-companion-${menu}-menu`}
                aria-haspopup="menu"
                aria-expanded={open}
                aria-controls={panelId}
                aria-label={label}
                title={title}
                onClick={onToggle}
            >
                <CompanionActionIcon name={menu} size={20} />
                <svg className="file-companion-tool-menu-caret" viewBox="0 0 10 6" width="8" height="5" aria-hidden="true" focusable="false"><path d="M1 1l4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" /></svg>
                <span className="file-companion-sr">{label}</span>
            </button>
            <div className="file-companion-tool-menu" id={panelId} data-testid={panelId} role="menu" aria-label={label} hidden={!open}>
                {children}
            </div>
        </div>
    );
}

function CompanionToolMenuItem({ icon, label, hint, testId, disabled, busy, title, onClick }: { icon: Parameters<typeof CompanionActionIcon>[0]["name"]; label: string; hint?: string; testId: string; disabled?: boolean; busy?: boolean; title?: string; onClick: () => void }) {
    return (
        <button
            type="button"
            role="menuitem"
            className="file-companion-tool-menu-item"
            data-testid={testId}
            aria-label={label}
            disabled={disabled}
            aria-busy={busy ? true : false}
            title={title || hint || label}
            onClick={(event) => {
                event.preventDefault();
                event.stopPropagation();
                onClick();
            }}
        >
            <CompanionActionIcon name={icon} size={16} />
            <span className="file-companion-tool-menu-item-label">{label}</span>
            {hint ? <span className="file-companion-tool-menu-item-hint">{hint}</span> : null}
        </button>
    );
}

type CompanionActionState = "idle" | "busy" | "ok" | "err";

const COMPANION_ACTION_STATE_MS = 1600;

function CompanionBubbleAction({
    name,
    label,
    doneLabel,
    failedLabel,
    state,
    testId,
    onClick,
}: {
    name: Parameters<typeof CompanionActionIcon>[0]["name"];
    label: string;
    doneLabel: string;
    failedLabel: string;
    state: CompanionActionState;
    testId: string;
    onClick: () => void;
}) {
    return (
        <button
            type="button"
            className="file-companion-bubble-action"
            data-testid={testId}
            data-state={state}
            aria-label={label}
            title={state === "ok" ? doneLabel : state === "err" ? failedLabel : label}
            aria-busy={state === "busy"}
            disabled={state === "busy"}
            onClick={(event) => {
                event.preventDefault();
                event.stopPropagation();
                onClick();
            }}
        >
            {state === "ok" ? <CompanionActionIcon name="check" size={16} /> : <CompanionActionIcon name={name} size={16} />}
        </button>
    );
}

/**
 * One control's result tick: a green check after a success, a red glyph after a
 * failure, both back to the plain icon on their own. Two controls on a bubble
 * each keep their own tick, so a finished copy does not look like a finished
 * export.
 */
function useCompanionActionState(): [CompanionActionState, (next: CompanionActionState) => void] {
    const [state, setState] = useState<CompanionActionState>("idle");
    const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
    const mounted = useRef(true);
    useEffect(() => () => {
        mounted.current = false;
        if (timer.current) clearTimeout(timer.current);
    }, []);
    const settle = (next: CompanionActionState) => {
        if (!mounted.current) return;
        setState(next);
        if (timer.current) clearTimeout(timer.current);
        if (next === "idle") return;
        timer.current = setTimeout(() => {
            if (mounted.current) setState("idle");
        }, COMPANION_ACTION_STATE_MS);
    };
    return [state, settle];
}

/**
 * The text one message contributes to anything outside the bubble: the copy
 * and export controls, and the whole-transcript export.
 *
 * Sharing this matters because a paper turn's text is not its answer. Its
 * question says "已生成论文解读" only while the narration is still being
 * written, and the real content lives in a separate result card. Copying
 * message.text straight out would put that placeholder in a PDF that then
 * claims nothing was produced.
 */
function companionMessageExportText(message: ChatMessage, streaming: boolean): string {
    // The cap runs first: the cleaner walks the text with several regex
    // passes, and a megabyte-long thought would make that the dominant
    // cost of an export.
    const cleanedReasoning = cleanReasoningTrailForBody(capReasoningForDisplay(message.reasoning || ""));
    const visible = resolveVisibleAssistantReply(message.text, cleanedReasoning, { live: streaming });
    // Copy, share and PDF export receive the same formula form the bubble
    // shows; a code-wrapped formula would otherwise leave the answer as source.
    return companionCodeMathToTex(visible.content);
}

/** What a transcript export managed to include, and what it could not. */
type CompanionChatExport = {
    turns: CompanionChatTurn[];
    missingFigures: number;
    missingDiagrams: number;
};

/**
 * Text of one turn that belongs in an exported transcript, or "" when it does not.
 *
 * Skipped: a reply still streaming (a half-written answer is not what the
 * reader asked to keep), a paper card (its body is a separate PDF; the bubble
 * only says 已生成论文解读), and an empty bubble.
 */
function companionChatTurnBody(message: ChatMessage, index: number, lastIndex: number, tabBusy: boolean): string {
    const mine = message.role === "user";
    if (message.resultPath) return "";
    if (!mine && tabBusy && index === lastIndex) return "";
    const content = mine ? message.text : companionMessageExportText(message, false);
    return content.trim() ? content : "";
}

function companionChatHasExportableTurn(messages: ChatMessage[], tabBusy: boolean): boolean {
    const lastIndex = messages.length - 1;
    return messages.some((message, index) => companionChatTurnBody(message, index, lastIndex, tabBusy) !== "");
}

/**
 * Every turn that belongs in an exported transcript.
 *
 * What is left is paired question and answer text, which is the only form in
 * which most answers read correctly.
 *
 * Figures are fetched as bytes and appended to their answer. The bytes have to
 * travel with the text because a path cannot be resolved on the reader's side
 * of a save dialog — the bubbles already hold these images for that reason.
 *
 * Failures are counted rather than swallowed. A figure that cannot be read
 * leaves a gap in the document, and a gap the reader was never told about is
 * indistinguishable from the export having lost it.
 */
async function companionChatExportTurns(
    messages: ChatMessage[],
    tabBusy: boolean,
    theme: AssistantTheme,
): Promise<CompanionChatExport> {
    const lastIndex = messages.length - 1;
    const turns: CompanionChatTurn[] = [];
    let missingFigures = 0;
    let missingDiagrams = 0;
    for (const [index, message] of messages.entries()) {
        let content = companionChatTurnBody(message, index, lastIndex, tabBusy);
        if (!content) continue;
        const mine = message.role === "user";
        if (!mine) {
            const inlined = await inlineCompanionDiagrams(content, theme);
            content = inlined.text;
            missingDiagrams += inlined.missing;
        }
        if (!mine) {
            const withFigures = await appendCompanionFigures(content, message.figures);
            content = withFigures.text;
            missingFigures += withFigures.missing;
        }
        turns.push({ role: mine ? "user" : "assistant", content });
    }
    return { turns, missingFigures, missingDiagrams };
}

/**
 * An answer's text with the drawings the window shows beneath it.
 *
 * Shared by both exports, because both are the answer as the reader saw it: a
 * single answer is exported with its own figures, a transcript with each
 * answer's. Figures are fetched together rather than one after another — each
 * is its own round trip to the host and the reader is waiting on all of them
 * either way — while order is kept by indexing, not by awaiting in turn.
 */
async function appendCompanionFigures(
    content: string,
    figures: CompanionFigure[] | undefined,
): Promise<{ text: string; missing: number }> {
    if (!figures?.length) return { text: content, missing: 0 };
    const loaded = await Promise.all(figures.map((figure) => loadCompanionFigureDataURL(figure.path)));
    const blocks: string[] = [];
    let missing = 0;
    figures.forEach((figure, index) => {
        const dataURL = loaded[index];
        if (!dataURL) {
            missing += 1;
            return;
        }
        blocks.push(companionFigureMarkdown(figure, dataURL));
    });
    if (blocks.length === 0) return { text: content, missing };
    return { text: `${content.trim()}\n\n${blocks.join("\n\n")}`, missing };
}

/**
 * One figure as Markdown, carrying the caption the window shows beneath it.
 *
 * The answer says "图 8.1"; a picture with no label leaves the reader matching
 * numbers to drawings themselves. Markdown ends an image's alt text at the
 * first bracket or parenthesis, so those become spaces instead of truncating
 * the caption.
 */
function companionFigureMarkdown(figure: CompanionFigure, dataURL: string): string {
    const label = [figure.label, figure.caption].filter(Boolean).join(" ").trim();
    const alt = label.replace(/[[\]()]/g, " ").replace(/\s+/g, " ").trim();
    return `![${alt}](${dataURL})`;
}

// The renderer's own fence rule: three or more backticks or tildes.
const COMPANION_FENCE_RE = /^(\s*)(`{3,}|~{3,})(.*)$/;

/**
 * Replace each Mermaid fence with the diagram it draws.
 *
 * The window draws these diagrams; the document layer cannot, having no
 * JavaScript. Handing it the picture is what keeps a diagram a diagram rather
 * than a page of Mermaid source. A fence that will not draw keeps its source,
 * which is what the reader would have seen anyway.
 */
async function inlineCompanionDiagrams(markdown: string, theme: AssistantTheme): Promise<{ text: string; missing: number }> {
    if (!markdown.includes("```") && !markdown.includes("~~~")) {
        return { text: markdown, missing: 0 };
    }
    const lines = markdown.split("\n");
    const out: string[] = [];
    let missing = 0;
    for (let i = 0; i < lines.length; i += 1) {
        const open = lines[i].match(COMPANION_FENCE_RE);
        if (!open) {
            out.push(lines[i]);
            continue;
        }
        const marker = open[2];
        let close = -1;
        for (let j = i + 1; j < lines.length; j += 1) {
            const candidate = lines[j].match(COMPANION_FENCE_RE);
            if (candidate && candidate[2][0] === marker[0] && candidate[2].length >= marker.length && candidate[3].trim() === "") {
                close = j;
                break;
            }
        }
        // An unclosed fence runs to the end of the text. The lines inside it
        // stay in that block: a later marker is not a new fence, which is how
        // an unclosed fence stays one block on screen.
        if (close < 0) {
            out.push(...lines.slice(i));
            break;
        }
        if (!isMermaidCodeFence(open[3])) {
            out.push(...lines.slice(i, close + 1));
            i = close;
            continue;
        }
        const png = await renderMermaidFenceToPNGDataURL(lines.slice(i + 1, close).join("\n"), theme);
        if (png) {
            out.push(`![](${png})`);
        } else {
            missing += 1;
            out.push(...lines.slice(i, close + 1));
        }
        i = close;
    }
    return { text: out.join("\n"), missing };
}

// One figure's bytes, already kept by the display layer. A failure yields an
// empty string; the caller counts it so the reader is told.
async function loadCompanionFigureDataURL(path: string): Promise<string> {
    try {
        return (await FileCompanionFigureDataURL(path)) || "";
    } catch {
        return "";
    }
}

/**
 * What to tell the reader once the document is written.
 *
 * The export succeeds either way; what differs is whether the reader learns
 * that part of it is missing. A figure dropped in silence reads exactly like a
 * complete export until somebody opens it.
 */
function companionJoin(parts: string[]): string {
    const lang = getCompanionUiLang();
    return parts.join(lang === "zh-Hans" || lang === "zh-Hant" ? "、" : ", ");
}

function companionMissingBits(missingFigures: number, missingDiagrams: number): string {
    const lang = getCompanionUiLang();
    const missing: string[] = [];
    if (missingFigures > 0) missing.push(companionFill(lang, "${n} 张配图", { n: missingFigures }));
    if (missingDiagrams > 0) missing.push(companionFill(lang, "${n} 张流程图", { n: missingDiagrams }));
    return companionJoin(missing);
}

function companionCloudDuplicate(held: string): string {
    const lang = getCompanionUiLang();
    const mark = held.trim() ? companionFill(lang, "（${held}）", { held: held.trim() }) : "";
    return companionFill(lang, "云盘中已有相同内容${held}，未再次上传", { held: mark });
}

function companionExportNotice(missingFigures: number, missingDiagrams: number): string {
    const missing = companionMissingBits(missingFigures, missingDiagrams);
    if (!missing) return cs("已导出 PDF");
    return companionFill(getCompanionUiLang(), "已导出 PDF，但 ${missing}未能读取，未包含在内", { missing });
}

function companionTeXNotice(missingFigures: number, missingDiagrams: number): string {
    const missing = companionMissingBits(missingFigures, missingDiagrams);
    if (!missing) return cs("已导出 LaTeX");
    return companionFill(getCompanionUiLang(), "已导出 LaTeX，但 ${missing}未能读取，未包含在内", { missing });
}

function companionExportNoticeKind(missingFigures: number, missingDiagrams: number): "success" | "warning" {
    return missingFigures > 0 || missingDiagrams > 0 ? "warning" : "success";
}

function companionCloudExportNotice(uploaded: { duplicate?: boolean; duplicate_of_title?: string; title?: string } | null | undefined, missingFigures: number, missingDiagrams: number): string {
    const held = uploaded?.duplicate_of_title || uploaded?.title || "";
    const base = uploaded?.duplicate
        ? companionCloudDuplicate(held)
        : cs("已上传到云盘，手机端「文档」可打开");
    const missing = companionMissingBits(missingFigures, missingDiagrams);
    if (!missing) return base;
    return companionFill(getCompanionUiLang(), "${base}，但 ${missing}未能读取，未包含在内", { base, missing });
}

/**
 * Top-right controls on one companion answer: copy the Markdown source, and
 * render it into a PDF the reader names.
 */
function CompanionMessageActions({ path, markdown, messageId, figures, webSession }: { path: string; markdown: string; messageId: string; figures?: CompanionFigure[]; webSession?: string }) {
    const [copyState, settleCopy] = useCompanionActionState();
    const [exportState, settleExport] = useCompanionActionState();
    const [texState, settleTex] = useCompanionActionState();
    const { showToast } = useToast();
    const runCopy = async () => {
        settleCopy("busy");
        settleCopy((await copyTextToClipboard(markdown)) ? "ok" : "err");
    };
    const runExport = async () => {
        settleExport("busy");
        try {
            // The same two substitutions the transcript export makes. This path
            // hands the document layer one answer's Markdown, and without them
            // a diagram would reach the page as Mermaid source and the drawings
            // the reader saw under the answer would be missing.
            const withDiagrams = await inlineCompanionDiagrams(markdown, lightTheme);
            const withFigures = await appendCompanionFigures(withDiagrams.text, figures);
            const dest = webSession
                ? await FileCompanionExportWebPDF(webSession, withFigures.text)
                : await FileCompanionExportPDF(path, withFigures.text);
            // An empty path is the reader cancelling the save dialog.
            if (dest) {
                // The two counts stay apart: a missing picture and a missing
                // diagram are different things to the reader, and adding them
                // up would report one as the other.
                showToast(
                    companionExportNotice(withFigures.missing, withDiagrams.missing),
                    companionExportNoticeKind(withFigures.missing, withDiagrams.missing),
                    6000,
                );
            }
            settleExport(dest ? "ok" : "idle");
        } catch (err) {
            showToast(exportErrorText(err), "error", 6000);
            settleExport("err");
        }
    };
    const runTeX = async () => {
        settleTex("busy");
        try {
            const withDiagrams = await inlineCompanionDiagrams(markdown, lightTheme);
            const withFigures = await appendCompanionFigures(withDiagrams.text, figures);
            const dest = webSession
                ? await FileCompanionExportWebTeX(webSession, withFigures.text)
                : await FileCompanionExportTeX(path, withFigures.text);
            if (dest) {
                showToast(
                    companionTeXNotice(withFigures.missing, withDiagrams.missing),
                    companionExportNoticeKind(withFigures.missing, withDiagrams.missing),
                    6000,
                );
            }
            settleTex(dest ? "ok" : "idle");
        } catch (err) {
            showToast(exportErrorText(err), "error", 6000);
            settleTex("err");
        }
    };
    return (
        // Above a note chip (z-index 3) and under an open note card (z-index 5).
        // The chip hangs over this row when the quote starts on the first line.
        <div className="file-companion-bubble-actions" data-testid={`file-companion-actions-${messageId}`} style={{ position: "relative", zIndex: 4 }}>
            <CompanionBubbleAction
                name="markdown"
                label={cs("复制为 Markdown")}
                doneLabel={cs("已复制")}
                failedLabel={cs("复制失败")}
                state={copyState}
                testId={`file-companion-copy-${messageId}`}
                onClick={() => { void runCopy(); }}
            />
            <CompanionBubbleAction
                name="pdf"
                label={cs("导出为 PDF")}
                doneLabel={cs("已导出")}
                failedLabel={cs("导出失败")}
                state={exportState}
                testId={`file-companion-export-pdf-${messageId}`}
                onClick={() => { void runExport(); }}
            />
            <CompanionBubbleAction
                name="latex"
                label={cs("导出为 LaTeX")}
                doneLabel={cs("已导出")}
                failedLabel={cs("导出失败")}
                state={texState}
                testId="file-companion-export-tex"
                onClick={() => { void runTeX(); }}
            />
        </div>
    );
}

type NoteAnswerBlock = { kind: "text"; text: string } | { kind: "stamp"; stamp: NoteStampLine };

// A seekable stamp is one line. Everything else stays one markdown document so a
// $$ block, a table, or a fence is not split at each newline. The stamp's own
// sentence still goes through the inline renderer, including $...$.
// A formula row that starts with a time stays inside the open block. A chapter
// sentence, or a heading, ends a block that was left open.
function noteDisplayMathOpens(line: string): "$$" | "\\[" | "" {
    const trim = line.trim();
    if (trim.startsWith("$$") && trim.endsWith("$$") && trim.length > 4) return "";
    if (trim.startsWith("\\[") && trim.endsWith("\\]") && trim.length > 4) return "";
    if (trim === "$$" || (trim.startsWith("$$") && trim.length > 2)) return "$$";
    if (trim === "\\[" || (trim.startsWith("\\[") && trim.length > 2)) return "\\[";
    return "";
}

function noteDisplayMathCloses(line: string, open: "$$" | "\\["): boolean {
    const trim = line.trim();
    const close = open === "$$" ? "$$" : "\\]";
    return trim === close || (trim.length > close.length && trim.endsWith(close));
}

function noteFormulaBody(rest: string): boolean {
    if (rest.includes("\\") || rest.includes("&")) return true;
    const prose = rest.trim();
    if (!prose) return false;
    return !/\p{Script=Han}/u.test(prose);
}

function noteAnswerBlocks(text: string): NoteAnswerBlock[] {
    const blocks: NoteAnswerBlock[] = [];
    const pending: string[] = [];
    let math: "$$" | "\\[" | "" = "";
    const flush = () => {
        if (pending.length === 0) return;
        blocks.push({ kind: "text", text: pending.join("\n") });
        pending.length = 0;
    };
    for (const line of text.split("\n")) {
        if (math) {
            if (noteDisplayMathCloses(line, math)) {
                pending.push(line);
                math = "";
                continue;
            }
            if (line.trim().startsWith("## ")) {
                flush();
                math = "";
                pending.push(line);
                continue;
            }
            const inside = noteStampAtLineStart(line);
            if (inside && !noteFormulaBody(inside.rest)) {
                flush();
                math = "";
                blocks.push({ kind: "stamp", stamp: inside });
                continue;
            }
            pending.push(line);
            continue;
        }
        const opened = noteDisplayMathOpens(line);
        if (opened) {
            pending.push(line);
            math = opened;
            continue;
        }
        const stamp = noteStampAtLineStart(line);
        if (!stamp) {
            pending.push(line);
            continue;
        }
        flush();
        blocks.push({ kind: "stamp", stamp });
    }
    flush();
    return blocks;
}

const NoteStampAnswer = memo(function NoteStampAnswer({ text, path, web, previewOpen, messageId, streaming, onBlocked }: {
    text: string;
    path: string;
    web: boolean;
    previewOpen: boolean;
    messageId: string;
    streaming: boolean;
    onBlocked: (sentence: string) => void;
}) {
    const { assistantTheme } = useCompanionAppearance();
    // `text` is already companionCodeMathToTex output from the row. Scanning
    // again re-parses KaTeX on every parent render.
    const blocks = useMemo(() => noteAnswerBlocks(text), [text]);
    if (!blocks.some((block) => block.kind === "stamp")) {
        return (
            <MessageContentRenderer
                content={text}
                theme={assistantTheme}
                isUser={false}
                isStreaming={streaming}
                messageId={messageId}
            />
        );
    }
    return (
        <div>
            {blocks.map((block, index) => {
                if (block.kind === "text") {
                    return (
                        <MessageContentRenderer
                            key={`${messageId}-${index}`}
                            content={block.text}
                            theme={assistantTheme}
                            isUser={false}
                            isStreaming={streaming && index === blocks.length - 1}
                            messageId={`${messageId}-${index}`}
                        />
                    );
                }
                const stamp = block.stamp;
                return (
                    <div key={`${messageId}-stamp-${index}`}>
                        <button
                            type="button"
                            data-testid="file-companion-seek"
                            data-seconds={String(stamp.seconds)}
                            onClick={() => {
                                if (web) {
                                    onBlocked(cs("网页笔记不能跳回播放位置"));
                                    return;
                                }
                                if (!previewOpen) {
                                    onBlocked(cs("预览还没打开，无法跳转"));
                                    return;
                                }
                                window.dispatchEvent(new CustomEvent("file-companion:seek", { detail: { path, seconds: stamp.seconds } }));
                            }}
                        >
                            {stamp.label}
                        </button>
                        {stamp.rest ? <span>{" "}{renderInlineMarkdown(stamp.rest, assistantTheme)}</span> : null}
                    </div>
                );
            })}
        </div>
    );
});

const CompanionReasoningBody = memo(function CompanionReasoningBody({
    text,
    theme,
    live,
}: {
    text: string;
    theme: AssistantTheme;
    live: boolean;
}) {
    const foldOpen = useReasoningFoldOpen();
    const expanded = foldOpen === null ? true : foldOpen;
    const body = useGrowingReasoningBody(text, theme, expanded, live);
    return <>{body}</>;
});

const CompanionChatMessageRow = memo(function CompanionChatMessageRow({
    message,
    index,
    streaming,
    messageReview,
    path,
    sessionId,
    web,
    uiLang,
    theme,
    previewOpen,
    onBlocked,
    paperRequestIds,
    resultLabels,
    raised,
}: {
    message: ChatMessage;
    index: number;
    streaming: boolean;
    messageReview: ReturnType<typeof companionMessageReview>;
    path: string;
    sessionId: string;
    web: boolean;
    uiLang: string;
    theme: AssistantTheme;
    previewOpen: boolean;
    onBlocked: (sentence: string) => void;
    paperRequestIds: { current: Set<string> };
    resultLabels: { current: Map<string, { done: string; pending: string }> };
    raised: boolean;
}) {
    const mine = message.role === "user";
    // Same treatment as the main panel's thinking trail: cap first (the
    // sanitize pipeline and the markdown parse below are per-flush costs,
    // and a megabyte trail made transcript restore multi-second there),
    // then clean incrementally — streaming only appends, so each message's
    // cursor reuses its stable prefix instead of re-walking the whole
    // thought on every token.
    const trailCleanRef = useRef(createReasoningTrailCleanCache());
    const cleanedReasoning = mine ? "" : rememberReasoningTrailClean(
        trailCleanRef.current,
        message.id,
        capReasoningForDisplay(message.reasoning || ""),
    );
    const visibleReply = mine
        ? { content: message.text, reasoning: "" }
        : resolveVisibleAssistantReply(message.text, cleanedReasoning, { live: streaming });
    const displayReasoning = stripAssistantToolCallMarkers(visibleReply.reasoning).trim();
    const paperPending = !mine && !message.resultPath && paperRequestIds.current.has(paperRequestOf(message.id));
    // Memoize companionCodeMathToTex so unrelated parent/row re-renders do not
    // re-run the 1,400-line multi-pass formula rewriter on unchanged content.
    const rewrittenAssistantBody = useMemo(
        () => (mine || message.resultPath || paperPending ? "" : companionCodeMathToTex(visibleReply.content)),
        [mine, message.resultPath, paperPending, visibleReply.content],
    );
    const answerSource = message.resultPath || paperPending
        ? ""
        : mine
            ? companionMessageExportText(message, streaming)
            : rewrittenAssistantBody;
    const resultLabel = paperPending ? resultLabels.current.get(paperRequestOf(message.id)) : undefined;
    const answerText = companionCommandBubble(uiLang, message.resultPath ? (message.text.trim() || cs("已生成论文解读")) : paperPending ? (resultLabel?.pending || cs("正在生成论文解读…")) : answerSource);
    // Both controls work on finished Markdown. Mid-stream text would copy a
    // half answer, and the paper reply exports through its own result card.
    const shareable = !mine && !streaming && !message.resultPath && !paperPending && answerText.trim().length > 0;
    // The card hangs into the next answer. The same z-index lets that later
    // row paint over it, so an earlier answer sits higher. 70 stays under the
    // text menu, which is 80.
    const raisedZ = raised ? Math.max(2, 70 - index) : undefined;
    return (
        <div style={{ display: "flex", justifyContent: mine ? "flex-end" : "flex-start", position: raised ? "relative" : undefined, zIndex: raisedZ }}>
            <div
                data-testid={`file-companion-message-${message.role}`}
                data-chat-message={mine ? undefined : index}
                style={{
                    margin: 0,
                    maxWidth: "86%",
                    minWidth: 0,
                    position: "relative",
                    padding: "8px 12px",
                    borderRadius: mine ? "14px 14px 4px 14px" : "14px 14px 14px 4px",
                    background: mine ? "var(--theme-primary, #2e75cb)" : "var(--theme-surface, #ffffff)",
                    color: mine ? "var(--theme-on-primary, #ffffff)" : "var(--theme-text-primary, #1e293b)",
                    border: mine ? "none" : "1px solid var(--theme-border, #e2e8f0)",
                    fontSize: 14,
                    lineHeight: 1.55,
                    overflowWrap: "anywhere",
                }}
            >
                {shareable ? <CompanionMessageActions path={path} markdown={answerText} messageId={message.id} figures={message.figures} webSession={web ? sessionId : undefined} /> : null}
                {displayReasoning ? (
                    <div data-chat-mark-skip>
                        <AssistantReasoningPanel
                            label={streaming ? cs("正在思考") : cs("思考过程")}
                            theme={theme}
                            live={streaming}
                        >
                            <CompanionReasoningBody text={displayReasoning} theme={theme} live={streaming} />
                        </AssistantReasoningPanel>
                    </div>
                ) : null}
                <div data-testid={mine ? undefined : "file-companion-answer"}>
                    {mine && message.injected ? (
                        <span
                            data-testid="file-companion-injected-badge"
                            style={{
                                display: "inline-block",
                                marginBottom: 4,
                                padding: "1px 6px",
                                borderRadius: 999,
                                background: "rgba(255, 255, 255, 0.18)",
                                color: "inherit",
                                fontSize: 10,
                                fontWeight: 600,
                                lineHeight: 1.5,
                            }}
                        >{cs("已插话")}</span>
                    ) : null}
                    {mine || message.resultPath ? (
                        <MessageContentRenderer
                            content={answerText}
                            theme={theme}
                            isUser={mine}
                            isStreaming={streaming && !message.resultPath}
                            messageId={message.id}
                        />
                    ) : (
                        <NoteStampAnswer
                            text={answerText}
                            path={path}
                            web={Boolean(message.webNote || web)}
                            previewOpen={previewOpen}
                            messageId={message.id}
                            streaming={streaming}
                            onBlocked={onBlocked}
                        />
                    )}
                    {message.resultPath ? <PaperResultCard filePath={message.resultPath} messageId={message.id} lang={uiLang} /> : null}
                    {message.noteCardPath ? <NoteResultCard filePath={message.noteCardPath} messageId={message.id} lang={uiLang} /> : null}
                    {message.files && message.files.length > 0 ? <CompanionFileCard files={message.files} messageId={message.id} lang={uiLang} /> : null}
                    {!mine && message.figures && message.figures.length > 0 ? (
                        <CompanionFigureStrip figures={message.figures} messageId={message.id} lang={uiLang} docPath={path} />
                    ) : null}
                    {messageReview ? (
                        <p data-testid={`file-companion-message-review-${messageReview.noteId}`} data-tone={messageReview.tone} style={{ margin: "6px 0 0", fontSize: 12, lineHeight: 1.4, opacity: 0.92 }}>{messageReview.label}</p>
                    ) : null}
                </div>
            </div>
        </div>
    );
});

const CompanionDiscussionReplyRow = memo(function CompanionDiscussionReplyRow({ message, path, uiLang, theme }: {
    message: ChatMessage;
    path: string;
    uiLang: string;
    theme: AssistantTheme;
}) {
    const replyMarkdown = useMemo(() => companionCodeMathToTex(message.text), [message.text]);
    return (
        <div
            data-testid={`file-companion-share-reply-${message.id.replace(/^share-note-/, "")}`}
            style={{ display: "flex", justifyContent: "flex-start" }}
        >
            <div
                style={{
                    margin: 0,
                    maxWidth: "86%",
                    minWidth: 0,
                    padding: "8px 12px",
                    borderRadius: "14px 14px 14px 4px",
                    background: "var(--theme-surface, #ffffff)",
                    color: "var(--theme-text-primary, #1e293b)",
                    border: "1px solid var(--theme-border, #e2e8f0)",
                    fontSize: 14,
                    lineHeight: 1.55,
                    overflowWrap: "anywhere",
                }}
            >
                <CompanionMessageActions path={path} markdown={replyMarkdown} messageId={message.id} />
                <p data-testid="file-companion-share-reply-kicker" style={{ margin: "0 0 4px", fontSize: 12, color: "var(--theme-text-muted, #5b6b80)" }}>
                    {cs("主持人回复")}
                </p>
                {message.discussion?.question ? (
                    <p data-testid="file-companion-share-reply-question" style={{ margin: "0 0 6px", fontSize: 12, color: "var(--theme-text-muted, #5b6b80)", borderLeft: "2px solid var(--theme-border, #cbd5e1)", paddingLeft: 8 }}>
                        {companionFill(uiLang, "回复 ${name}：${question}", { name: message.discussion.askedBy || cs("读者"), question: message.discussion.question })}
                    </p>
                ) : null}
                <MessageContentRenderer
                    content={replyMarkdown}
                    theme={theme}
                    isUser={false}
                    isStreaming={false}
                    messageId={message.id}
                />
            </div>
        </div>
    );
});

const CompanionChatMessages = memo(function CompanionChatMessages({
    messages,
    discussionReplies,
    path,
    sessionId,
    web,
    shareMine,
    notes,
    reviewOn,
    turnLive,
    uiLang,
    theme,
    previewOpen,
    onBlocked,
    paperRequestIds,
    resultLabels,
    annotatedMessages,
}: {
    messages: ChatMessage[];
    discussionReplies: ChatMessage[];
    path: string;
    sessionId: string;
    web: boolean;
    shareMine: boolean;
    notes?: CompanionShareNote[];
    reviewOn: boolean;
    turnLive: boolean;
    uiLang: string;
    theme: AssistantTheme;
    previewOpen: boolean;
    onBlocked: (sentence: string) => void;
    paperRequestIds: { current: Set<string> };
    resultLabels: { current: Map<string, { done: string; pending: string }> };
    annotatedMessages: ReadonlySet<number>;
}) {
    const reviewCacheRef = useRef<{
        userMessages: ChatMessage[];
        notes?: CompanionShareNote[];
        shareMine: boolean;
        reviewOn: boolean;
        uiLang: string;
        reviews: Map<string, ReturnType<typeof companionMessageReview>>;
    } | null>(null);
    const userMessages = !shareMine && reviewOn ? messages.filter((message) => message.role === "user") : NO_COMPANION_MESSAGES;
    let reviewCache = reviewCacheRef.current;
    const reviewCacheCurrent = reviewCache
        && reviewCache.notes === notes
        && reviewCache.shareMine === shareMine
        && reviewCache.reviewOn === reviewOn
        && reviewCache.uiLang === uiLang
        && reviewCache.userMessages.length === userMessages.length
        && reviewCache.userMessages.every((message, index) => message === userMessages[index]);
    if (!reviewCacheCurrent) {
        const used = new Set<string>();
        const reviews = new Map<string, ReturnType<typeof companionMessageReview>>();
        for (const message of userMessages) {
            const review = companionMessageReview(message.text, notes, used);
            if (review) reviews.set(message.id, review);
        }
        reviewCache = { userMessages, notes, shareMine, reviewOn, uiLang, reviews };
        reviewCacheRef.current = reviewCache;
    }
    const reviews = reviewCacheRef.current!.reviews;
    return (
        <>
            {messages.map((message, index) => {
                const mine = message.role === "user";
                const messageReview = reviews.get(message.id) ?? null;
                return (
                    <CompanionChatMessageRow
                        key={message.id}
                        message={message}
                        index={index}
                        streaming={!mine && turnLive && index === messages.length - 1}
                        messageReview={messageReview}
                        path={path}
                        sessionId={sessionId}
                        web={web}
                        uiLang={uiLang}
                        theme={theme}
                        previewOpen={previewOpen}
                        onBlocked={onBlocked}
                        paperRequestIds={paperRequestIds}
                        resultLabels={resultLabels}
                        raised={annotatedMessages.has(index)}
                    />
                );
            })}
            {discussionReplies.map((message) => (
                <CompanionDiscussionReplyRow
                    key={message.id}
                    message={message}
                    path={path}
                    uiLang={uiLang}
                    theme={theme}
                />
            ))}
        </>
    );
});

// companionMessageReview labels the chat line a participant just sent, once
// the shared note comes back. The note may carry the selected passage after
// the question; each note is claimed once, in chat order.
export function companionMessageReview(messageText: string, notes: CompanionShareNote[] | undefined, used: Set<string>): { noteId: string; tone: "pending" | "ignored" | "approved"; label: string } | null {
    const text = messageText.trim();
    if (!text || !notes) return null;
    for (const note of notes) {
        if (note.host || used.has(note.id)) continue;
        const body = note.text.trim();
        if (body !== text && !body.startsWith(`${text}\n\n选中的原文：`)) continue;
        used.add(note.id);
        const answered = notes.some((other) => other.host && companionNoteKey(other.replyTo) === companionNoteKey(note.id));
        const decision = companionNoteDecision(note);
        if (decision === "ignored") return { noteId: note.id, tone: "ignored", label: cs("主持人已忽略这条讨论") };
        if (decision === "approved" && !answered) return { noteId: note.id, tone: "approved", label: cs("已通过，等待主持人 Agent 回复") };
        if (answered) return null;
        return { noteId: note.id, tone: "pending", label: cs("等待主持人审核") };
    }
    return null;
}

export { companionDiscussionCounts } from "./FileCompanionLibrary";

// Folded, the title keeps the thread length and the queue is a separate label
// so a narrow column cannot clip it. Open, the queue is named only for the
// person who can decide it, and only while it is non-empty.
export function companionDiscussionKicker(lang: string, total: number, pending: number, collapsed: boolean, reviewOn: boolean, hostReviewer: boolean): { title: string; pendingLabel: string } {
    if (!collapsed) {
        if (reviewOn && hostReviewer && pending > 0) {
            return { title: companionFill(lang, "讨论 · 待审核 ${count}", { count: pending }), pendingLabel: "" };
        }
        return { title: companionSay(lang, "讨论"), pendingLabel: "" };
    }
    const title = companionFill(lang, "讨论 ${count}", { count: total });
    if (!reviewOn) return { title, pendingLabel: "" };
    return { title, pendingLabel: companionFill(lang, "待审核 ${count}", { count: pending }) };
}

function companionBoldMarkCount(line: string): number {
    let count = 0;
    for (let i = 0; i < line.length - 1; i++) {
        if (line[i] === "*" && line[i + 1] === "*") {
            count++;
            i++;
        }
    }
    return count;
}

function companionBoldContinues(line: string): boolean {
    const trimmed = line.trim();
    if (!trimmed) return false;
    if (/^(?:[-*+]|\u2022|\u00b7)\s/.test(trimmed)) return false;
    if (/^\d+[.)]\s/.test(trimmed)) return false;
    if (/^#{1,6}\s/.test(trimmed)) return false;
    if (trimmed.startsWith(">") || trimmed.startsWith("|")) return false;
    return true;
}

function companionJoinBoldLine(prev: string, next: string): string {
    if (prev.endsWith(" ") || prev.endsWith("\u3000")) return prev + next;
    const prevLast = prev.match(/.$/u)?.[0] ?? "";
    const nextFirst = next.match(/^./u)?.[0] ?? "";
    if (/[\p{Script=Han}]/u.test(prevLast) && /[\p{Script=Han}]/u.test(nextFirst)) return prev + next;
    return `${prev} ${next}`;
}

// The chat painter only recognizes **bold** on a single line. A host reply
// often breaks a name across the wrap, which would otherwise leave the
// asterisks on screen. Join a short prose continuation only: a blank line,
// a list, or a heading ends the bold instead of being glued into it.
export function companionAnnotationMarkdown(text: string): string {
    if (!text.includes("**")) return text;
    const lines = text.split("\n");
    const out: string[] = [];
    let open = false;
    let joined = 0;
    let fence = false;
    for (const line of lines) {
        const trimmed = line.trimStart();
        if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
            fence = !fence;
            open = false;
            joined = 0;
            out.push(line);
            continue;
        }
        if (fence) {
            out.push(line);
            continue;
        }
        const marks = companionBoldMarkCount(line);
        if (open) {
            if (joined < 3 && companionBoldContinues(line)) {
                out[out.length - 1] = companionJoinBoldLine(out[out.length - 1], line.trimStart());
                joined++;
                if (marks % 2 === 1) {
                    open = false;
                    joined = 0;
                }
                continue;
            }
            open = false;
            joined = 0;
        }
        out.push(line);
        open = marks % 2 === 1;
        joined = 0;
    }
    return out.join("\n");
}

// A stored note does not stream. Memoize the parse so typing in the composer
// does not re-render every annotation, and drop the blank-line spacers the
// chat uses: this strip is only a few lines tall.
const CompanionAnnotationBody = memo(function CompanionAnnotationBody({ noteId, text, theme, host }: { noteId: string; text: string; theme: Parameters<typeof renderContentWithCodeBlocks>[1]; host?: boolean }) {
    // A host note is the agent's answer. A reader's note keeps its code spans
    // literal, because the reader wrote them on purpose.
    const body = useMemo(
        () => renderContentWithCodeBlocks(companionAnnotationMarkdown(host ? companionCodeMathToTex(text) : text), theme, { omitBlankSpacers: true }),
        [host, text, theme],
    );
    return (
        <div className="file-companion-annotation-body" data-testid={`file-companion-annotation-body-${noteId}`}>
            {body}
        </div>
    );
});

function sameShareNotes(left: CompanionShareNote[], right: CompanionShareNote[]): boolean {
    if (left.length !== right.length) return false;
    for (let i = 0; i < left.length; i++) {
        if (left[i].id !== right[i].id || left[i].text !== right[i].text || left[i].author !== right[i].author) return false;
        if (Boolean(left[i].host) !== Boolean(right[i].host) || (left[i].replyTo ?? "") !== (right[i].replyTo ?? "")) return false;
        if ((left[i].decision ?? "") !== (right[i].decision ?? "")) return false;
    }
    return true;
}

type SharePart = { token: string; mine: boolean; revision: number; notes: CompanionShareNote[]; visibility?: string; target?: string; groupId?: string; hubOrigin?: string };
type ShareBind = { mine: boolean; notes: CompanionShareNote[]; parts: SharePart[] };
type PendingShareNote = { path: string; text: string; requestId?: string; held?: boolean };
const pendingShareNoteCap = 20;

// One open file can belong to more than one share. The page shows every
// share's notes. A later row must not replace an earlier share's newer list.
function shareBindFromParts(parts: SharePart[]): ShareBind {
    const notes: CompanionShareNote[] = [];
    const seen = new Set<string>();
    let mine = parts.length > 0;
    for (const part of parts) {
        if (!part.mine) mine = false;
        for (const note of part.notes) {
            if (seen.has(note.id)) continue;
            seen.add(note.id);
            notes.push(note);
        }
    }
    return { mine, notes, parts };
}

function sharePartsFromRows(prev: ShareBind | undefined, rows: { token: string; mine: boolean; revision: number; notes: CompanionShareNote[]; visibility?: string; target?: string; groupId?: string; hubOrigin?: string }[]): SharePart[] {
    const parts: SharePart[] = [];
    const seen = new Set<string>();
    for (const row of rows) {
        if (seen.has(row.token)) continue;
        seen.add(row.token);
        const old = prev?.parts.find((part) => part.token === row.token);
        if (old && !companionNotesRevisionWins(old.revision, row.revision)) {
            parts.push(old);
            continue;
        }
        const revision = old ? Math.max(old.revision, row.revision) : row.revision;
        const audience = {
            visibility: row.visibility ?? "",
            target: row.target ?? "",
            groupId: row.groupId ?? "",
            hubOrigin: row.hubOrigin ?? "",
        };
        if (old && old.mine === row.mine && old.revision === revision && sameShareNotes(old.notes, row.notes)
            && (old.visibility ?? "") === audience.visibility && (old.target ?? "") === audience.target
            && (old.groupId ?? "") === audience.groupId && (old.hubOrigin ?? "") === audience.hubOrigin) {
            parts.push(old);
            continue;
        }
        parts.push({ token: row.token, mine: row.mine, revision, notes: row.notes, ...audience });
    }
    return parts;
}

function shareBindToken(bind: ShareBind): string {
    return bind.parts[0]?.token ?? "";
}

function SharePasswordGlyph({ name }: { name: "lock" | "eye" | "eye-off" }) {
    const stroke = {
        fill: "none",
        stroke: "currentColor",
        strokeWidth: 1.8,
        strokeLinecap: "round" as const,
        strokeLinejoin: "round" as const,
    };
    return (
        <svg viewBox="0 0 24 24" width="16" height="16" aria-hidden="true" focusable="false">
            {name === "lock" ? (
                <>
                    <rect {...stroke} x="6" y="10.5" width="12" height="8.8" rx="1.6" />
                    <path {...stroke} d="M8.6 10.5V8.1a3.4 3.4 0 0 1 6.8 0v2.4" />
                </>
            ) : null}
            {name === "eye" ? (
                <>
                    <path {...stroke} d="M3.2 12s3.4-5 8.8-5 8.8 5 8.8 5-3.4 5-8.8 5-8.8-5-8.8-5Z" />
                    <circle {...stroke} cx="12" cy="12" r="2.1" />
                </>
            ) : null}
            {name === "eye-off" ? (
                <>
                    <path {...stroke} d="M3.2 12s3.4-5 8.8-5 8.8 5 8.8 5-3.4 5-8.8 5-8.8-5-8.8-5Z" />
                    <circle {...stroke} cx="12" cy="12" r="2.1" />
                    <path {...stroke} d="M5.2 18.8 18.8 5.2" />
                </>
            ) : null}
        </svg>
    );
}

type CompanionArxivHit = {
    id: string;
    title: string;
    abstract: string;
    authors: string;
    published: string;
    categories: string[];
};

type CompanionArxivGroup = {
    terms: string[];
    category: string;
};

type CompanionArxivPage = {
    hits: CompanionArxivHit[];
    page: number;
    pageSize: number;
    total: number;
    interpreted: string;
    groups: CompanionArxivGroup[];
    fallback: boolean;
};

const companionArxivPageSize = 20;

function companionArxivSearchStatus(error: string, query: string, submitted: string, searched: boolean, count: number, busy: boolean, paging: boolean, page: number, total: number, pageSize: number, fallback: boolean): string {
    if (error) return error;
    // A fresh search is still asking the model what to look for. A page turn
    // already has that plan, so it only says it is fetching the next slice.
    if (busy && !paging) return cs("正在理解研究目标并检索…");
    if (busy) return cs("正在检索…");
    // The count describes the list on screen. It stays true only while the
    // box still holds the goal that produced that list; a keystroke must
    // not leave "约 N 篇" attached to a different sentence.
    const current = searched && query.trim() === submitted;
    // A fallback searched only the words arXiv can match, which are usually
    // the English terms inside a Chinese goal — not the goal itself. Saying
    // "已按原文检索" would describe a query that was never sent.
    const lang = getCompanionUiLang();
    const head = fallback ? cs("未能扩展关键词，已用原文中的英文词检索。") : "";
    if (current && count === 0 && page <= 1) {
        return companionFill(lang, "${head}检索完成，没有结果", { head });
    }
    // A later page can come back empty when the previous total was only a
    // lower bound. Saying "第 1 页" here would hide that the reader is stuck
    // past the last paper; the pager stays so they can go back.
    if (current && count === 0 && page > 1) {
        return companionFill(lang, "${head}这一页没有论文", { head });
    }
    if (current) {
        const size = pageSize > 0 ? pageSize : companionArxivPageSize;
        const safeTotal = Math.max(total, (Math.max(page, 1) - 1) * size + count);
        const pages = Math.max(1, Math.ceil(safeTotal / size));
        const shown = Math.min(Math.max(page, 1), pages);
        return companionFill(lang, "${head}约 ${total} 篇，第 ${page} / ${pages} 页", { head, total: safeTotal, page: shown, pages });
    }
    // A later page with no rows is still a result. Changing the box must say
    // the goal moved, not the idle hint that belongs to an empty first page.
    // Once the result itself has been cleared, there is nothing to revise.
    if (searched && (page > 1 || count > 0)) return cs("目标已修改，请重新检索");
    return cs("描述研究目标、关键字，或 arXiv 编号");
}

function companionArxivHits(raw: unknown): CompanionArxivHit[] {
    if (!Array.isArray(raw)) return [];
    const hits: CompanionArxivHit[] = [];
    for (const item of raw) {
        if (!item || typeof item !== "object") continue;
        const row = item as Record<string, unknown>;
        const id = String(row.id ?? row.ID ?? "").trim();
        const title = String(row.title ?? row.Title ?? "").trim();
        const abstract = String(row.abstract ?? row.Abstract ?? "").trim();
        const authors = String(row.authors ?? row.Authors ?? "").trim();
        const published = String(row.published ?? row.Published ?? "").trim();
        const rawCategories = row.categories ?? row.Categories;
        const categories = Array.isArray(rawCategories)
            ? rawCategories.map((name) => String(name ?? "").trim()).filter(Boolean)
            : [];
        if (!id || !title) continue;
        hits.push({ id, title, abstract, authors, published, categories });
    }
    return hits;
}

function companionArxivGroups(raw: unknown): CompanionArxivGroup[] {
    if (!Array.isArray(raw)) return [];
    const groups: CompanionArxivGroup[] = [];
    for (const item of raw) {
        if (!item || typeof item !== "object") continue;
        const row = item as Record<string, unknown>;
        const rawTerms = row.terms ?? row.Terms;
        const terms = Array.isArray(rawTerms)
            ? rawTerms.map((term) => String(term ?? "").trim()).filter(Boolean)
            : [];
        const category = String(row.category ?? row.Category ?? "").trim();
        if (terms.length === 0) continue;
        groups.push({ terms, category });
    }
    return groups;
}

function companionArxivPage(raw: unknown): CompanionArxivPage {
    const empty: CompanionArxivPage = {
        hits: [],
        page: 1,
        pageSize: companionArxivPageSize,
        total: 0,
        interpreted: "",
        groups: [],
        fallback: false,
    };
    // Older callers, and the tests that still resolve a bare list, have no
    // page envelope. Treat that list as page 1 of itself.
    if (Array.isArray(raw)) {
        const hits = companionArxivHits(raw);
        return { ...empty, hits, total: hits.length };
    }
    if (!raw || typeof raw !== "object") return empty;
    const row = raw as Record<string, unknown>;
    const hits = companionArxivHits(row.hits ?? row.Hits);
    const page = Math.max(1, Number(row.page ?? row.Page) || 1);
    const pageSize = Math.max(1, Number(row.pageSize ?? row.PageSize) || companionArxivPageSize);
    let total = Number(row.total ?? row.Total);
    if (!Number.isFinite(total) || total < 0) total = hits.length;
    if (total < hits.length) total = hits.length;
    return {
        hits,
        page,
        pageSize,
        total,
        interpreted: String(row.interpreted ?? row.Interpreted ?? "").trim(),
        groups: companionArxivGroups(row.groups ?? row.Groups),
        fallback: Boolean(row.fallback ?? row.Fallback),
    };
}

// The open panel folds down onto its label; the closed bar opens back up.
function CompanionAnnotationsFoldIcon({ collapsed }: { collapsed: boolean }) {
    return (
        <svg data-icon={collapsed ? "expand" : "collapse"} viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" focusable="false">
            <path d="M2.25 13.25h11.5" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
            <path
                d={collapsed ? "M4 9.25 8 5.25l4 4" : "M4 5.75 8 9.75l4-4"}
                fill="none"
                stroke="currentColor"
                strokeWidth="1.5"
                strokeLinecap="round"
                strokeLinejoin="round"
            />
        </svg>
    );
}

function FileCompanionWindowBody({ askOnOpen = true }: { askOnOpen?: boolean } = {}) {
    const appearance = useCompanionAppearance();
    const [tabs, setTabs] = useState<CompanionTab[]>([]);
    const [active, setActive] = useState("");
    useTalkStore();
    // Highlights the reader painted on the agent's answers, keyed by the
    // document they belong to. The store mirror keeps them across restarts;
    // keying the state by path means a tab switch never paints the previous
    // file's marks on the new transcript.
    const [chatMarksState, setChatMarksState] = useState<{ path: string; marks: ChatMark[] }>({ path: "", marks: NO_CHAT_MARKS });
    const [chatAnnotationsState, setChatAnnotationsState] = useState<{ path: string; notes: ChatAnnotation[] }>({ path: "", notes: NO_CHAT_ANNOTATIONS });
    // Closed cards stay chips until this window is reloaded. A fresh open
    // shows every card so a shared reader sees the opinion.
    const [closedChatAnnotationIds, setClosedChatAnnotationIds] = useState<ReadonlySet<string>>(() => new Set());
    // Right-click menu over a selection in the answer. slices is what 高亮
    // paints; hit indexes the stored mark 取消高亮 removes, or -1. selected is
    // the browser's own selection text, which keeps block breaks for 复制.
    // annotationId is set when the click landed on the reader's own note card.
    const [chatMenu, setChatMenu] = useState<{ x: number; y: number; slices: ChatSelectionSlice[]; hit: number; selected: string; annotationId: string } | null>(null);
    const [tabEnds, setTabEnds] = useState<CompanionTabEnds>({ overflow: false, canLeft: false, canRight: false });
    const [dropMessage, setDropMessage] = useState("");
    // The 打开 menu: one button, two ways in. A local file goes straight to the
    // system dialog; an arXiv reference is fetched and opened as a tab.
    // The same window is shipped under every OEM brand, so the product name in
    // the title has to come from the backend instead of a literal. MaClaw is
    // the default so a failed call leaves the label exactly as it was.
    const [brandName, setBrandName] = useState("MaClaw");
    // The test binding omits GetCurrentLanguage, and those tests still expect the old Chinese card labels.
    // Vitest 4 throws when that export is missing, so a failed lookup is the same as no binding.
    // Production always has the binding. Until it answers, and if it fails, the language is English.
    const languageBinding = (() => {
        try {
            return typeof GetCurrentLanguage === "function";
        } catch {
            return false;
        }
    })();
    const [uiLang, setUiLang] = useState(() => (languageBinding ? "en" : "zh-Hans"));
    setCompanionUiLang(uiLang);
    useEffect(() => {
        if (!languageBinding) return undefined;
        let live = true;
        // A language event can arrive while the startup read is still in flight.
        // The startup tag is the language at process start, so it must not
        // paint over a switch that already happened.
        let eventApplied = false;
        const apply = (value: string) => {
            setUiLang(normalizeLang(value));
        };
        const onChange = (payload: unknown) => {
            const value = companionLanguagePayload(payload);
            if (!value) return;
            eventApplied = true;
            apply(value);
        };
        const offLanguage = EventsOn(COMPANION_UI_LANGUAGE_EVENT, onChange);
        void GetCurrentLanguage().then((value) => {
            if (!live || eventApplied) return;
            apply(String(value || ""));
        }).catch(() => {
            if (live && !eventApplied) setUiLang("en");
        });
        return () => {
            live = false;
            offLanguage?.();
        };
    }, [languageBinding]);
    const [openMenu, setOpenMenu] = useState(false);
    const [toolMenu, setToolMenu] = useState<CompanionToolMenuKey | "">("");
    const [pdfSelection, setPdfSelection] = useState<{ path: string; text: string; page: number } | null>(null);
    const [snippetDraft, setSnippetDraft] = useState<{ text: string; page?: number } | null>(null);
    const [paperExportPath, setPaperExportPath] = useState("");
    const [teachingDialog, setTeachingDialog] = useState<CompanionTeachingKind | "">("");
    const [paperNoticeCode, setPaperNoticeCode] = useState("");
    const [placePath, setPlacePath] = useState("");
    const placePathRef = useRef("");
    const placeQueueRef = useRef<string[]>([]);
    // A browser add asks for a category only after that file is in the library.
    // The open and the request arrive as two events, in either order. A failed
    // open drops its own request and does not block a later add of the same path.
    const placeWantedRef = useRef(new Map<string, PlaceWant>());
    const placeGenRef = useRef(new Map<string, number>());
    const placeSettledRef = useRef(new Map<string, "ok" | "fail">());
    const placeResolvedRef = useRef(new Map<string, string>());
    const placeInflightRef = useRef(new Map<string, Set<number>>());
    const placeDoneRef = useRef(new Map<string, number>());
    const enqueuePlaceRef = useRef<(paths: string[]) => void>(() => undefined);
    // 独立界面 state: the window switches between the reading view, the
    // 文档管理 screen, and the 阅读群组 screen. 分享 opens over either.
    const [view, setView] = useState<CompanionView>("read");
    const [shareDialogPath, setShareDialogPath] = useState("");
    // The cloud row 修改 edits. 分享 leaves it empty and publishes a new link.
    const [shareDialogRow, setShareDialogRow] = useState<CompanionShareRow | null>(null);
    const [importDialogOpen, setImportDialogOpen] = useState(false);
    // A link pasted into 导入分享, or the one carried by a cloud row that has
    // no local copy yet. The dialog opens on it either way.
    const [importDialogLink, setImportDialogLink] = useState("");
    const [readingFull, setReadingFull] = useState(false);
    const [arxivInput, setArxivInput] = useState("");
    const [arxivBusy, setArxivBusy] = useState(false);
    const [arxivMessage, setArxivMessage] = useState("");
    const [arxivSearchOpen, setArxivSearchOpen] = useState(false);
    const [arxivSearchQuery, setArxivSearchQuery] = useState("");
    const [arxivSearchBusy, setArxivSearchBusy] = useState(false);
    const [arxivSearchError, setArxivSearchError] = useState("");
    const [arxivSearchHits, setArxivSearchHits] = useState<CompanionArxivHit[]>([]);
    const [arxivSearched, setArxivSearched] = useState(false);
    const [arxivSearchFor, setArxivSearchFor] = useState("");
    const [arxivSearchPage, setArxivSearchPage] = useState(1);
    const [arxivSearchTotal, setArxivSearchTotal] = useState(0);
    const [arxivSearchPageSize, setArxivSearchPageSize] = useState(companionArxivPageSize);
    const [arxivSearchGroups, setArxivSearchGroups] = useState<CompanionArxivGroup[]>([]);
    const [arxivSearchInterpreted, setArxivSearchInterpreted] = useState("");
    const [arxivSearchFallback, setArxivSearchFallback] = useState(false);
    const [arxivSearchPaging, setArxivSearchPaging] = useState(false);
    const [arxivOpeningId, setArxivOpeningId] = useState("");
    const [sharePasswordLink, setSharePasswordLink] = useState("");
    const [sharePasswordValue, setSharePasswordValue] = useState("");
    const [sharePasswordError, setSharePasswordError] = useState("");
    const [sharePasswordVisible, setSharePasswordVisible] = useState(false);
    const arxivBusyRef = useRef(false);
    const sharePasswordRef = useRef("");
    sharePasswordRef.current = sharePasswordLink;
    // Search is a modal over this menu. Escape and outside clicks belong to
    // it, the same way the share-password box does.
    const arxivSearchRef = useRef(false);
    arxivSearchRef.current = arxivSearchOpen;
    const arxivSearchBusyRef = useRef(false);
    const arxivSearchGenRef = useRef(0);
    const arxivSearchInputRef = useRef<HTMLTextAreaElement | null>(null);
    const arxivSearchButtonRef = useRef<HTMLButtonElement | null>(null);
    const arxivSearchDialogRef = useRef<HTMLDivElement | null>(null);
    const arxivSearchListRef = useRef<HTMLDivElement | null>(null);
    const closeArxivSearchRef = useRef<() => void>(() => undefined);
    const sharePasswordInputRef = useRef<HTMLInputElement | null>(null);
    const sharePasswordDialogRef = useRef<HTMLDivElement | null>(null);
    const closeSharePasswordRef = useRef<() => void>(() => undefined);
    const openMenuRef = useRef(false);
    openMenuRef.current = openMenu;
    const toolMenuRef = useRef<HTMLDivElement | null>(null);
    const toolMenuOpenRef = useRef(false);
    toolMenuOpenRef.current = toolMenu !== "";
    // 分享 opens on a path. 修改 opens on a cloud row, which may have no local
    // copy on this machine, so the row alone is enough to open the dialog.
    const shareDialogOpen = Boolean(shareDialogPath) || Boolean(shareDialogRow);
    // Escape ownership: a full screen (文档管理 / 阅读群组) or a popup
    // (分享 / 导入) takes Escape before a fullscreen exit may run.
    const overlayRef = useRef(false);
    overlayRef.current = view !== "read" || shareDialogOpen || importDialogOpen || arxivSearchOpen;
    // The share dialog names the project it is sharing. The row that opened it
    // is the truth; the open tab is the fallback for the title-bar button.
    const shareDialogName = useMemo(() => {
        if (!shareDialogPath) return shareDialogRow?.name ?? "";
        const tab = tabs.find((item) => companionSharePathKey(item.path) === companionSharePathKey(shareDialogPath));
        if (tab) return tab.name;
        const base = shareDialogPath.replace(/\\/g, "/").split("/").pop() ?? "";
        return base;
    }, [shareDialogPath, shareDialogRow, tabs]);
    // The size written back by 恢复原始大小 is the window before 全屏, not the
    // launch size. Frameless Unfullscreen can keep the monitor rect, so the
    // captured geometry is applied again after the OS restore.
    const readingFrameRef = useRef(createWindowMaximizeRestoreSession({
        getSize: WindowGetSize,
        getPosition: WindowGetPosition,
        setSize: WindowSetSize,
        setPosition: (x, y) => { WindowSetPosition(x, y); },
    }));
    const readingFullRef = useRef(false);
    const readingToggleRef = useRef(false);
    const openWrapRef = useRef<HTMLDivElement | null>(null);
    const arxivInputRef = useRef<HTMLInputElement | null>(null);
    const chooseButtonRef = useRef<HTMLButtonElement | null>(null);
    const tabsRef = useRef(tabs);
    tabsRef.current = tabs;
    const activeRef = useRef(active);
    activeRef.current = active;
    // Live composer drafts live in a ref map so typing never clones `tabs`
    // or re-renders the whole FileCompanionWindow tree on every keystroke.
    const draftsByPathRef = useRef(new Map<string, string>());
    const [draftEpoch, setDraftEpoch] = useState(0);
    const handleDraftChange = useCallback((draft: string, targetPath?: string) => {
        const key = targetPath || activeRef.current;
        if (!key) return;
        draftsByPathRef.current.set(key, draft);
    }, []);
    // A cleared chat bumps this generation. A synced transcript does the same
    // for that file, so the reply already on the way cannot land on top of it.
    const chatEpochRef = useRef(new Map<string, number>());
    const shareByPathRef = useRef(new Map<string, ShareBind>());
    const releaseTalk = (path: string) => {
        const key = companionSharePathKey(path);
        const parts = shareByPathRef.current.get(key)?.parts ?? [];
        dropTalkForTokens(parts.map((part) => part.token));
        forgetTalkPath(path);
    };
    // The shares this person created, by path. The title bar offers 修改
    // instead of 分享 for a document that already has one: publishing again
    // would leave two links to the same paper.
    const [mineSharesByPath, setMineSharesByPath] = useState<Map<string, CompanionShareRow>>(() => new Map());
    const mineSharesByPathRef = useRef(mineSharesByPath);
    mineSharesByPathRef.current = mineSharesByPath;
    // Every live share of a file, not only the one the title bar edits. Adding
    // a share has to know which audiences are already taken.
    const [mineShareLists, setMineShareLists] = useState<Map<string, CompanionShareRow[]>>(() => new Map());
    // The auto-push seat is the current host, not whoever created the share.
    const [hostSharesByPath, setHostSharesByPath] = useState<Map<string, CompanionShareRow>>(() => new Map());
    const hostSharesByPathRef = useRef(hostSharesByPath);
    hostSharesByPathRef.current = hostSharesByPath;
    // Who hosts each shared file: the share's creator. A host badge marks the
    // document here and on every participant's screen at the same place.
    const [shareHosts, setShareHosts] = useState<Map<string, CompanionShareHost>>(() => new Map());
    // The Hub reviews reader notes before the host agent sees them. The
    // approval buttons only appear when the list said this Hub supports it.
    const [notesReview, setNotesReview] = useState(false);
    const [reviewingNoteID, setReviewingNoteID] = useState("");
    // Folded per document. One shared flag would hide the next paper's notes.
    const [collapsedAnnotationKeys, setCollapsedAnnotationKeys] = useState<ReadonlySet<string>>(() => new Set());
    const annotationScrollsRef = useRef(new Map<string, number>());
    const annotationBodyRef = useRef<HTMLDivElement | null>(null);
    // The path whose list is on screen. Updated after the offset is restored,
    // so a scroll event from the swap cannot file the previous place under the new path.
    const appliedAnnotationKeyRef = useRef("");
    // A second click can land before React re-renders the disabled buttons, so
    // the guard also keeps the note in a ref.
    const reviewingNoteRef = useRef("");
    // The revocation notice reads this before the list that removes the share
    // replaces the map, so it can still name the host.
    const shareHostsRef = useRef(shareHosts);
    shareHostsRef.current = shareHosts;
    // Shares the host cancelled during this window. The library refresh can
    // arrive before boot has put the article on screen; the key stays so that
    // later open still closes, and told keeps the notice to the first close.
    const withdrawnSharesRef = useRef(new Map<string, { host: string; told: boolean }>());
    const closeWithdrawnOpenTabsRef = useRef<() => void>(() => undefined);
    const refuseWithdrawnShareRef = useRef<(path: string) => boolean>(() => false);
    // A host's new chat line and its answer reach the hub without a manual
    // 同步. One upload per burst, and a line that arrives mid-upload is sent
    // again after it, so the newest transcript always lands last.
    const pushShareTranscriptRef = useRef<(path: string) => void>(() => undefined);
    const sharePushTimerRef = useRef(new Map<string, number>());
    const sharePushInFlightRef = useRef(new Set<string>());
    // What a line that arrived mid-upload needs: another full sync, or only the
    // transcript blob. A full sync covers a chat line, so "full" wins while it
    // is queued.
    const sharePushPendingRef = useRef(new Map<string, "full" | "chat">());
    // A chat line on the downloaded host copy, held until the marks fetch
    // lands. The key is the path identity; the value is the path to upload.
    const sharePushWaitMarksRef = useRef(new Map<string, string>());
    // Document revision advertised for a downloaded host copy, and the
    // revision whose zip is already on disk. A syncing list can advertise a
    // newer zip before the download finishes; uploading then would replace
    // questions that zip still carries.
    const shareDocListedRef = useRef(new Map<string, number>());
    const shareDocAppliedRef = useRef(new Map<string, number>());
    const shareDocKnownRef = useRef(new Set<string>());
    // Reader marks (highlights, annotations, drawings, bookmarks, answer
    // marks) travel separately from the transcript: kilobytes instead of the
    // whole project zip with the paper. A marks push that the Hub cannot take
    // (an older Hub without the endpoint) falls back to the full transcript
    // push, which is the behavior readers had before.
    const pushShareMarksRef = useRef<(path: string) => void>(() => undefined);
    const shareMarksTimerRef = useRef(new Map<string, number>());
    const shareMarksInFlightRef = useRef(new Set<string>());
    const shareMarksPendingRef = useRef(new Set<string>());
    // Participant side: the marks revision already applied per path, and the
    // paths currently fetching, so one library list does not stack requests.
    // wanted keeps a newer revision that arrived while a fetch was in flight.
    const appliedShareMarksRef = useRef(new Map<string, number>());
    const wantedShareMarksRef = useRef(new Map<string, number>());
    const pullingShareMarksRef = useRef(new Set<string>());
    // The latest marks revision per path, so opening the file fetches at once
    // instead of waiting for the next library poll.
    const shareMarksRevisionRef = useRef(new Map<string, number>());
    const pullShareMarksRef = useRef<(path: string, revision: number) => void>(() => undefined);
    // Host transcript, same shape as the marks sequence: listed is what the
    // library advertised, applied is the blob already on screen. A downloaded
    // host copy waits to upload until applied catches listed.
    const shareChatRevisionRef = useRef(new Map<string, number>());
    const appliedShareChatRef = useRef(new Map<string, number>());
    const wantedShareChatRef = useRef(new Map<string, number>());
    const pullingShareChatRef = useRef(new Set<string>());
    // Set when an open landed while a fetch was already out, so that fetch's
    // result is applied again once the tab exists.
    const shareChatForceRef = useRef(new Set<string>());
    const pullShareChatRef = useRef<(path: string, revision: number, force?: boolean) => void>(() => undefined);
    // A document whose automatic upload failed is reported once, not on every
    // turn while the network is down.
    const sharePushWarnedRef = useRef(new Set<string>());
    // A line sent before the library list returns does not yet know whether
    // this file is the host's. It waits here and is posted only if the reader
    // is not the host.
    const pendingShareNotesRef = useRef(new Map<string, PendingShareNote[]>());
    // A restored received copy is named by its library-files folder. Until the
    // library list classifies it, a chat line waits instead of starting a
    // private answer that the host never sees.
    const libraryReadyRef = useRef(false);
    const releaseHeldShareNotesRef = useRef<() => void>(() => undefined);
    // A highlight painted before the list says this file is hosted waits here.
    const pendingShareMarksRef = useRef(new Set<string>());
    const publishShareNoteRef = useRef<(path: string, text: string) => Promise<boolean>>(async () => false);
    // The Hub records host replies only on the newer protocol. Until a list
    // says otherwise, keep the old behavior: the reader's own turn answers.
    const notesReplyRef = useRef(true);
    const flushPendingShareNotesRef = useRef<() => void>(() => undefined);
    const applyShareNotesRef = useRef<(listed: unknown) => void>(() => undefined);
    const applyLibraryListRef = useRef<(listed: unknown) => boolean>(() => false);
    // A list request records this value when it starts. Delete increments it
    // after the project is gone, so that request cannot paint the project back.
    const libraryDeleteGen = useRef(0);
    // The list a share/import dialog fetched. The library view paints this
    // snapshot so a save or delete lands without asking the hub again. Only a
    // mounted library needs it; the poll must not re-render the window for it.
    const [libraryListSnapshot, setLibraryListSnapshot] = useState<unknown>(null);
    const libraryViewOpenRef = useRef(false);
    libraryViewOpenRef.current = view === "library";
    // The poll applies lists while 文档管理 is closed, and that uses up the
    // generation. Remember the latest one so the next open can paint it.
    // The state snapshot stays empty while the view is closed: writing it on
    // every poll would re-render the window.
    const lastLibraryListRef = useRef<unknown>(null);
    const lastLibrarySnapshotKeyRef = useRef("");
    useEffect(() => {
        if (view !== "library") setLibraryListSnapshot(null);
    }, [view]);
    const clearShareNotes = (keys: Set<string> | null) => {
        setTabs((current) => {
            let changed = false;
            const next = current.map((tab) => {
                const key = companionSharePathKey(tab.path);
                if (keys && !keys.has(key)) return tab;
                if (!tab.shareToken && !tab.shareMine && (!tab.notes || tab.notes.length === 0)) return tab;
                changed = true;
                return { ...tab, shareToken: "", shareMine: false, notes: [] };
            });
            return changed ? next : current;
        });
    };
    applyShareNotesRef.current = (listed) => {
        // Every list carries the cloud rows, so the title bar's 分享/修改
        // decision is refreshed from the same snapshot as the notes.
        const nextMine = new Map<string, CompanionShareRow>();
        const nextLists = new Map<string, CompanionShareRow[]>();
        for (const row of companionMineShares(listed)) {
            const key = companionSharePathKey(row.path);
            if (!key) continue;
            if (!nextMine.has(key)) nextMine.set(key, row);
            const list = nextLists.get(key);
            if (list) list.push(row);
            else nextLists.set(key, [row]);
        }
        setMineSharesByPath((current) => {
            const same = nextMine.size === current.size
                && [...nextMine].every(([key, row]) => sameCompanionMineShare(current.get(key), row));
            return same ? current : nextMine;
        });
        setMineShareLists((current) => {
            if (current.size !== nextLists.size) return nextLists;
            for (const [key, rows] of nextLists) {
                const held = current.get(key);
                if (!held || held.length !== rows.length || rows.some((row, index) => !sameCompanionMineShare(held[index], row))) return nextLists;
            }
            return current;
        });
        const nextHostSeats = new Map<string, CompanionShareRow>();
        for (const row of companionHostShares(listed)) {
            const key = companionSharePathKey(row.path);
            if (key && !nextHostSeats.has(key)) nextHostSeats.set(key, row);
        }
        setHostSharesByPath((current) => {
            const same = nextHostSeats.size === current.size
                && [...nextHostSeats].every(([key, row]) => current.get(key)?.token === row.token);
            return same ? current : nextHostSeats;
        });
        const nextHosts = companionShareHosts(listed);
        setShareHosts((current) => {
            const same = nextHosts.size === current.size
                && [...nextHosts].every(([key, host]) => current.get(key)?.owner === host.owner && current.get(key)?.mine === host.mine);
            return same ? current : nextHosts;
        });
        const rows = companionShareNotes(listed);
        const listedRecord = listed && typeof listed === "object" ? listed as Record<string, unknown> : null;
        const syncing = listedRecord?.syncing === true || listedRecord?.Syncing === true;
        const catalog = listedRecord?.catalog === true || listedRecord?.Catalog === true;
        if (rows.length === 0) {
            // No share rows. Notes for a share the hub no longer has should
            // leave the page. A line sent before any list returns stays queued.
            if (shareByPathRef.current.size > 0) {
                shareByPathRef.current.clear();
                clearShareNotes(null);
            }
            return;
        }
        // Reader marks move on their own revision. A received share, and the
        // host's downloaded copy on another machine, fetch that blob when its
        // revision is newer. The machine that still has the authoring paper
        // does not: a pull there would cover the highlights being painted.
        // The project zip only downloads when the document revision moves.
        const revisions = shareMarksRevisionRef.current;
        const chatRevisions = shareChatRevisionRef.current;
        const liveMarks = new Set<string>();
        for (const row of rows) {
            const key = companionSharePathKey(row.path);
            if (key) {
                liveMarks.add(key);
                if (row.marksRevision > (revisions.get(key) ?? 0)) revisions.set(key, row.marksRevision);
                if (row.chatRevision > (chatRevisions.get(key) ?? 0)) chatRevisions.set(key, row.chatRevision);
                shareDocKnownRef.current.add(key);
                const caught = companionShareDocumentCatchUp(
                    { listed: shareDocListedRef.current.get(key) ?? 0, applied: shareDocAppliedRef.current.get(key) ?? 0 },
                    row.documentRevision,
                    syncing,
                    catalog,
                );
                shareDocListedRef.current.set(key, caught.listed);
                shareDocAppliedRef.current.set(key, caught.applied);
            }
            if (companionShouldPullShareMarks(row)) pullShareMarksRef.current(row.path, row.marksRevision);
            if (companionShouldPullShareChat(row)) pullShareChatRef.current(row.path, row.chatRevision);
        }
        for (const key of [...revisions.keys()]) {
            if (liveMarks.has(key)) continue;
            revisions.delete(key);
            chatRevisions.delete(key);
            shareDocListedRef.current.delete(key);
            shareDocAppliedRef.current.delete(key);
            shareDocKnownRef.current.delete(key);
            appliedShareChatRef.current.delete(key);
            wantedShareChatRef.current.delete(key);
        }
        const grouped = new Map<string, typeof rows>();
        for (const row of rows) {
            const key = companionSharePathKey(row.path);
            const group = grouped.get(key);
            if (group) group.push(row);
            else grouped.set(key, [row]);
        }
        const removed = new Set<string>();
        for (const key of shareByPathRef.current.keys()) {
            if (!grouped.has(key)) {
                shareByPathRef.current.delete(key);
                removed.add(key);
            }
        }
        for (const key of [...pendingShareNotesRef.current.keys()]) {
            if (grouped.has(key)) continue;
            const queued = pendingShareNotesRef.current.get(key) ?? [];
            const held = queued.filter((line) => line.held);
            if (held.length === 0) pendingShareNotesRef.current.delete(key);
            else pendingShareNotesRef.current.set(key, held);
        }
        const accepted = new Map<string, ShareBind>();
        for (const [key, group] of grouped) {
            const prev = shareByPathRef.current.get(key);
            const stored = shareBindFromParts(sharePartsFromRows(prev, group));
            if (prev && prev.mine === stored.mine && sameShareNotes(prev.notes, stored.notes) && prev.parts.length === stored.parts.length && prev.parts.every((part, index) => part === stored.parts[index])) {
                continue;
            }
            shareByPathRef.current.set(key, stored);
            accepted.set(key, stored);
        }
        if (accepted.size !== 0 || removed.size !== 0) {
            setTabs((current) => {
                let changed = false;
                const next = current.map((tab) => {
                    const key = companionSharePathKey(tab.path);
                    if (removed.has(key)) {
                        if (!tab.shareToken && !tab.shareMine && (!tab.notes || tab.notes.length === 0)) return tab;
                        changed = true;
                        return { ...tab, shareToken: "", shareMine: false, notes: [] };
                    }
                    const row = accepted.get(key);
                    if (!row) return tab;
                    const token = shareBindToken(row);
                    if (tab.shareToken === token && tab.shareMine === row.mine && tab.notes === row.notes) return tab;
                    changed = true;
                    return { ...tab, shareToken: token, shareMine: row.mine, notes: row.notes };
                });
                return changed ? next : current;
            });
        }
        flushPendingShareNotesRef.current();
        for (const waiting of sharePushWaitMarksRef.current.values()) flushSharePushWaiting(waiting);
    };
    const applyShareUpdateRef = useRef<(update: CompanionShareUpdate) => void>(() => undefined);
    applyShareUpdateRef.current = (update) => {
        if (!update.path || !update.project) return;
        // A newer marks blob is already on the page. The zip still carries
        // the transcript, and that is applied below.
        if (update.keepReaderMarks) {
            if (!update.replaceMessages) return;
            const keptKey = companionSharePathKey(update.path);
            const keptSession = tabsRef.current.find((tab) => companionSharePathKey(tab.path) === keptKey)?.sessionId ?? "";
            if (keptSession) {
                chatEpochRef.current.set(keptSession, (chatEpochRef.current.get(keptSession) ?? 0) + 1);
            }
            const keptMessages = messagesFromDoc({ messages: update.messages } as CompanionDoc);
            setTabs((current) => current.map((tab) => companionSharePathKey(tab.path) === keptKey ? { ...tab, messages: keptMessages, status: "", previewEpoch: update.preservePreview ? tab.previewEpoch : tab.previewEpoch + 1 } : tab));
            return;
        }
        try {
            savePdfMarks(update.path, update.highlights ? JSON.parse(update.highlights) : []);
        } catch {
            savePdfMarks(update.path, []);
        }
        // A legacy project has no answer highlights; leave this reader's own
        // marks alone in that case. An empty array is a real "host cleared
        // them" and must clear the page.
        if (update.chatMarksKnown) {
            let saved: ChatMark[] = [];
            try {
                saved = saveChatMarks(update.path, update.chatMarks ? JSON.parse(update.chatMarks) : []);
            } catch {
                saved = saveChatMarks(update.path, []);
            }
            if (companionSharePathKey(activeRef.current) === companionSharePathKey(update.path)) {
                // The library row can keep the on-disk spelling. The panel
                // shows these marks only when the state path is the open tab.
                setChatMarksState({ path: activeRef.current, marks: saved });
            }
        }
        // A legacy project omits answer notes. An empty array clears the host's
        // notes and leaves the notes this reader wrote on this machine.
        if (update.chatAnnotationsKnown) {
            let incoming: unknown = [];
            if (update.chatAnnotations) {
                try {
                    incoming = JSON.parse(update.chatAnnotations);
                } catch {
                    incoming = [];
                }
            }
            const savedNotes = saveChatAnnotations(update.path, mergeSharedChatAnnotations(loadChatAnnotations(update.path), incoming));
            if (companionSharePathKey(activeRef.current) === companionSharePathKey(update.path)) {
                setChatAnnotationsState({ path: activeRef.current, notes: savedNotes });
            }
        }
        // Placed notes and translation cards share one store. A share update
        // replaces the host's notes and leaves translations. A project import
        // also replaces translation cards when the zip carried them.
        if (update.annotationsKnown || update.translationsKnown) {
            let incoming: Record<string, unknown>[] = [];
            if (update.annotationsKnown) {
                try {
                    const raw = update.annotations ? JSON.parse(update.annotations) : [];
                    incoming = Array.isArray(raw)
                        ? raw
                            .filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === "object" && (item as { kind?: unknown }).kind === "annotation")
                            .map((item) => ({ ...item, shared: true }))
                        : [];
                } catch {
                    incoming = [];
                }
            }
            let incomingTranslations: Record<string, unknown>[] = [];
            if (update.translationsKnown) {
                try {
                    const raw = update.translations ? JSON.parse(update.translations) : [];
                    incomingTranslations = Array.isArray(raw)
                        ? raw.filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === "object" && (item as { kind?: unknown }).kind !== "annotation")
                        : [];
                } catch {
                    incomingTranslations = [];
                }
            }
            const current = loadPdfTranslations(update.path);
            const annotations = update.annotationsKnown
                ? [...current.filter((item) => item.kind === "annotation" && item.shared !== true), ...incoming]
                : current.filter((item) => item.kind === "annotation");
            const translations = update.translationsKnown
                ? incomingTranslations
                : current.filter((item) => item.kind !== "annotation");
            savePdfTranslations(update.path, [...translations, ...annotations]);
        }
        // The host's freehand strokes travel too. As with notes, only the
        // host's previous drawings are replaced; this reader's own stay.
        if (update.drawingsKnown) {
            let incoming: Record<string, unknown>[] = [];
            try {
                const raw = update.drawings ? JSON.parse(update.drawings) : [];
                incoming = Array.isArray(raw)
                    ? raw
                        .filter((item): item is Record<string, unknown> => Boolean(item) && typeof item === "object")
                        .map((item) => ({ ...item, shared: true }))
                    : [];
            } catch {
                incoming = [];
            }
            const kept = loadPdfDrawings(update.path).filter((item) => item.shared !== true);
            savePdfDrawings(update.path, [...kept, ...incoming]);
        }
        // Bookmarks replace the page list, the same way highlights do. A legacy
        // project omits the field and leaves this reader's bookmarks alone.
        if (update.bookmarksKnown) {
            try {
                savePdfBookmarks(update.path, update.bookmarks ? JSON.parse(update.bookmarks) : []);
            } catch {
                savePdfBookmarks(update.path, []);
            }
        }
        if (!update.replaceMessages) return;
        const updateKey = companionSharePathKey(update.path);
        const sessionId = tabsRef.current.find((tab) => companionSharePathKey(tab.path) === updateKey)?.sessionId ?? "";
        if (sessionId) {
            chatEpochRef.current.set(sessionId, (chatEpochRef.current.get(sessionId) ?? 0) + 1);
        }
        const messages = messagesFromDoc({ messages: update.messages } as CompanionDoc);
        setTabs((current) => current.map((tab) => companionSharePathKey(tab.path) === updateKey ? { ...tab, messages, status: "", previewEpoch: tab.previewEpoch + 1 } : tab));
    };
    const rememberWithdrawnShare = (path: string, host: string) => {
        const key = companionSharePathKey(path);
        if (!key) return;
        const prev = withdrawnSharesRef.current.get(key);
        const name = host.trim();
        withdrawnSharesRef.current.set(key, { host: name || prev?.host || "", told: prev?.told ?? false });
    };
    // The revocation list and the previous share badge can name the host under
    // different spellings of the same path. Either one is enough to tell the
    // reader whom to ask.
    const withdrawnHostLabel = (path: string, hosts: Record<string, string>) => {
        const direct = hosts[path];
        if (typeof direct === "string" && direct.trim()) return direct.trim();
        const key = companionSharePathKey(path);
        for (const [candidate, label] of Object.entries(hosts)) {
            if (typeof label === "string" && label.trim() && companionSharePathKey(candidate) === key) return label.trim();
        }
        return (shareHostsRef.current.get(key)?.owner || "").trim();
    };
    // Toast first, then drop the tab. A share cancelled before its tab was on
    // screen stays in the book; the open that follows takes the same path.
    closeWithdrawnOpenTabsRef.current = () => {
        const book = withdrawnSharesRef.current;
        if (book.size === 0) return;
        const before = tabsRef.current;
        const closing = before.filter((tab) => book.has(companionSharePathKey(tab.path)));
        if (closing.length === 0) return;
        const keys = [...new Set(closing.map((tab) => companionSharePathKey(tab.path)))];
        const pending = keys.filter((key) => book.get(key)?.told !== true);
        for (const key of pending) {
            const row = book.get(key);
            if (row) row.told = true;
        }
        if (pending.length > 0) {
            showToast(companionWithdrawnNotice(pending.length, pending.map((key) => book.get(key)?.host ?? "")), "info", 6000);
        }
        const gone = new Set(keys);
        for (const tab of closing) releaseTalk(tab.path);
        const rest = before.filter((tab) => !gone.has(companionSharePathKey(tab.path)));
        const closingAt = before.findIndex((tab) => companionSharePathKey(tab.path) === companionSharePathKey(activeRef.current));
        setTabs((current) => current.filter((tab) => !gone.has(companionSharePathKey(tab.path))));
        setActive((current) => {
            if (!gone.has(companionSharePathKey(current))) return current;
            if (rest.length === 0) return "";
            return rest[Math.max(0, Math.min(closingAt, rest.length - 1))]?.path ?? "";
        });
    };
    refuseWithdrawnShareRef.current = (path: string) => {
        const key = companionSharePathKey(path);
        const row = key ? withdrawnSharesRef.current.get(key) : undefined;
        if (!row) return false;
        closeWithdrawnOpenTabsRef.current();
        if (!row.told) {
            row.told = true;
            showToast(companionWithdrawnNotice(1, row.host ? [row.host] : []), "info", 6000);
        }
        return true;
    };
    // The window poll and 文档管理 both read the library. One apply keeps notes,
    // the sharer's transcript, and a removed copy on the same path key.
    applyLibraryListRef.current = (listed) => {
        if (!takeCompanionLibraryList(listed)) return false;
        lastLibraryListRef.current = listed;
        libraryReadyRef.current = true;
        // The same list carries the Hub capability and the share bindings, so
        // read the capability first: a participant's question must not be
        // rerouted to a host on a Hub that cannot send the answer back.
        const listedRecord = listed && typeof listed === "object" ? listed as Record<string, unknown> : null;
        const notesReply = listedRecord ? (listedRecord.notesReply ?? listedRecord.NotesReply) : undefined;
        if (typeof notesReply === "boolean") notesReplyRef.current = notesReply;
        const notesReviewFlag = listedRecord ? (listedRecord.notesReview ?? listedRecord.NotesReview) : undefined;
        // A note that already says pending/approved/ignored is in review, even
        // when this list left the capability flag off. The host still has to
        // pass it before the agent sees it.
        const notesImplyReview = companionShareNotes(listed).some((row) => row.notes.some((note) => (note.decision ?? "") !== ""));
        if (notesReviewFlag === true || notesImplyReview) setNotesReview(true);
        else if (notesReviewFlag === false) setNotesReview(false);
        // 文档管理 paints this same snapshot. The window poll lands here too,
        // so an expiry or a share made elsewhere reaches an open library list.
        // Identical polls keep the previous state: re-rendering the window also
        // walks the mounted reader, its document preview, and the whole chat.
        const snapshotKey = companionLibrarySnapshotKey(listed);
        const snapshotChanged = lastLibrarySnapshotKeyRef.current !== snapshotKey;
        lastLibrarySnapshotKeyRef.current = snapshotKey;
        if (libraryViewOpenRef.current && snapshotChanged) setLibraryListSnapshot(listed);
        const synced = companionLibrarySync(listed);
        // A line typed before this list returned was waiting to learn whether
        // the file is shared. The copy is already gone, so answering it locally
        // only toasts a send failure on top of the withdrawal notice.
        for (const path of synced.removed) {
            const key = companionSharePathKey(path);
            if (key) pendingShareNotesRef.current.delete(key);
        }
        const marksByPath = new Map<string, number>();
        for (const row of companionShareNotes(listed)) {
            const key = companionSharePathKey(row.path);
            if (!key || row.marksRevision <= (marksByPath.get(key) ?? 0)) continue;
            marksByPath.set(key, row.marksRevision);
        }
        for (const update of synced.updates) {
            const key = companionSharePathKey(update.path);
            const listedRevision = key ? (marksByPath.get(key) ?? 0) : 0;
            const applied = key ? (appliedShareMarksRef.current.get(key) ?? 0) : 0;
            if (companionZipKeepsAppliedMarks(applied, listedRevision, shareMarksBusy(update.path))) {
                applyShareUpdateRef.current({ ...update, keepReaderMarks: true });
                continue;
            }
            applyShareUpdateRef.current(update);
        }
        applyShareNotesRef.current(listed);
        releaseHeldShareNotesRef.current();
        if (synced.removed.length === 0) return true;
        // The host is read before the next render replaces shareHosts. The
        // notice waits until an open tab is about to close, so a document that
        // was only in the library does not interrupt the article on screen.
        for (const path of synced.removed) {
            if (!path) continue;
            rememberWithdrawnShare(path, withdrawnHostLabel(path, synced.removedHosts));
        }
        closeWithdrawnOpenTabsRef.current();
        // A revoked share is withdrawn like a local delete: its highlights,
        // translations, and answer marks must not outlive the copy. The host
        // side already removed the transcript and generated files. If storage
        // refuses a write, the tab close above still stands.
        for (const path of synced.removed) {
            if (!path) continue;
            try {
                savePdfMarks(path, []);
                savePdfTranslations(path, []);
                savePdfDrawings(path, []);
                savePdfBookmarks(path, []);
                saveChatMarks(path, []);
                saveChatAnnotations(path, []);
            } catch {
                // Nothing else can be done without storage; keep withdrawing.
            }
            const held = sharePushTimerRef.current.get(path);
            if (held !== undefined) {
                window.clearTimeout(held);
                sharePushTimerRef.current.delete(path);
            }
            sharePushPendingRef.current.delete(path);
            sharePushWarnedRef.current.delete(path);
            pendingShareMarksRef.current.delete(path);
            const heldMarks = shareMarksTimerRef.current.get(path);
            if (heldMarks !== undefined) {
                window.clearTimeout(heldMarks);
                shareMarksTimerRef.current.delete(path);
            }
            shareMarksPendingRef.current.delete(path);
            const withdrawnKey = companionSharePathKey(path);
            sharePushWaitMarksRef.current.delete(withdrawnKey);
            shareDocListedRef.current.delete(withdrawnKey);
            shareDocAppliedRef.current.delete(withdrawnKey);
            shareDocKnownRef.current.delete(withdrawnKey);
            appliedShareMarksRef.current.delete(withdrawnKey);
            wantedShareMarksRef.current.delete(withdrawnKey);
            shareMarksRevisionRef.current.delete(withdrawnKey);
            appliedShareChatRef.current.delete(withdrawnKey);
            wantedShareChatRef.current.delete(withdrawnKey);
            shareChatRevisionRef.current.delete(withdrawnKey);
            forgetIntro(path);
        }
        return true;
    };
    // Both pushes return the transcript sequence the Hub now holds. Recording
    // it keeps a host seat on a downloaded copy from fetching its own upload
    // back before the next turn, which would drop the question just typed.
    const rememberShareChatRevision = (path: string, raw: unknown) => {
        const record = (raw ?? {}) as { chatRevision?: number; ChatRevision?: number };
        const revision = typeof record.chatRevision === "number" ? record.chatRevision : typeof record.ChatRevision === "number" ? record.ChatRevision : 0;
        const key = companionSharePathKey(path);
        if (!key || revision <= 0) return;
        if (revision > (shareChatRevisionRef.current.get(key) ?? 0)) shareChatRevisionRef.current.set(key, revision);
        if (revision > (appliedShareChatRef.current.get(key) ?? 0)) appliedShareChatRef.current.set(key, revision);
        sharePushWaitMarksRef.current.delete(key);
    };
    // The host's own line and its answer reach the hub as they happen; the
    // 同步 button stays for an explicit re-upload. One upload per burst, and a
    // line that arrives mid-upload is sent again after it, so the newest
    // transcript always lands last.
    const runSharePush = (path: string) => {
        if (sharePushInFlightRef.current.has(path)) {
            // A full sync also uploads the transcript, so it covers a queued
            // chat line.
            sharePushPendingRef.current.set(path, "full");
            return;
        }
        sharePushInFlightRef.current.add(path);
        void SyncFileCompanionShare(path, companionProjectMarksJSON(path))
            .then((raw) => {
                rememberShareChatRevision(path, raw);
                sharePushWarnedRef.current.delete(path);
            })
            .catch(() => {
                // A silent failure would leave the host believing the readers
                // are up to date. Warn once per document; 同步 can retry.
                if (sharePushWarnedRef.current.has(path)) return;
                sharePushWarnedRef.current.add(path);
                showToast(cs("自动同步到分享失败，可在文档管理里用「同步」重试"), "error", 6000);
            })
            .finally(() => {
                sharePushInFlightRef.current.delete(path);
                const pending = sharePushPendingRef.current.get(path);
                if (!pending) return;
                sharePushPendingRef.current.delete(path);
                if (pending === "full") runSharePush(path);
                else runShareChatPush(path);
            });
    };
    const shareCatchUp = (path: string) => {
        const key = companionSharePathKey(path);
        const marksBehind = companionShareMarksBehind(path, key ? (shareMarksRevisionRef.current.get(key) ?? 0) : 0, key ? (appliedShareMarksRef.current.get(key) ?? 0) : 0, {
            listed: key ? (shareDocListedRef.current.get(key) ?? 0) : 0,
            applied: key ? (shareDocAppliedRef.current.get(key) ?? 0) : 0,
            known: Boolean(key && shareDocKnownRef.current.has(key)),
        });
        const chatBehind = companionShareChatBehind(path, key ? (shareChatRevisionRef.current.get(key) ?? 0) : 0, key ? (appliedShareChatRef.current.get(key) ?? 0) : 0);
        return marksBehind || chatBehind;
    };
    const runShareChatPush = (path: string) => {
        if (sharePushInFlightRef.current.has(path)) {
            // A full sync already queued covers this line; do not downgrade it.
            if (sharePushPendingRef.current.get(path) !== "full") sharePushPendingRef.current.set(path, "chat");
            return;
        }
        sharePushInFlightRef.current.add(path);
        void SyncFileCompanionShareChat(path, companionProjectMarksJSON(path))
            .then((raw) => {
                rememberShareChatRevision(path, raw);
                sharePushWarnedRef.current.delete(path);
            })
            .catch(() => {
                // A silent failure would leave the host believing the readers
                // are up to date. Warn once per document; 同步 can retry.
                if (sharePushWarnedRef.current.has(path)) return;
                sharePushWarnedRef.current.add(path);
                showToast(cs("自动同步到分享失败，可在文档管理里用「同步」重试"), "error", 6000);
            })
            .finally(() => {
                sharePushInFlightRef.current.delete(path);
                const pending = sharePushPendingRef.current.get(path);
                if (!pending) return;
                sharePushPendingRef.current.delete(path);
                if (pending === "full") runSharePush(path);
                else runShareChatPush(path);
            });
    };
    const pushShareTranscript = (path: string) => {
        if (!path || !hostSharesByPathRef.current.has(companionSharePathKey(path))) return;
        const timers = sharePushTimerRef.current;
        const held = timers.get(path);
        if (held !== undefined) window.clearTimeout(held);
        timers.set(path, window.setTimeout(() => {
            timers.delete(path);
            const key = companionSharePathKey(path);
            const listed = shareMarksRevisionRef.current.get(key) ?? 0;
            const chatListed = shareChatRevisionRef.current.get(key) ?? 0;
            if (shareCatchUp(path)) {
                sharePushWaitMarksRef.current.set(key, path);
                if (listed > 0) pullShareMarksRef.current(path, listed);
                if (chatListed > 0) pullShareChatRef.current(path, chatListed);
                return;
            }
            runShareChatPush(path);
        }, 1200));
    };
    pushShareTranscriptRef.current = pushShareTranscript;
    const runShareMarksPush = (path: string) => {
        if (shareMarksInFlightRef.current.has(path)) {
            shareMarksPendingRef.current.add(path);
            return;
        }
        shareMarksInFlightRef.current.add(path);
        void SyncFileCompanionShareMarks(path, companionProjectMarksJSON(path))
            .catch(() => {
                // An older Hub has no marks endpoint. The full transcript push
                // carries the marks too, so fall back to it; its own warning
                // covers a Hub that is actually unreachable.
                runSharePush(path);
            })
            .finally(() => {
                shareMarksInFlightRef.current.delete(path);
                if (shareMarksPendingRef.current.delete(path)) runShareMarksPush(path);
            });
    };
    const pushShareMarks = (path: string) => {
        if (!path || !hostSharesByPathRef.current.has(companionSharePathKey(path))) return;
        const timers = shareMarksTimerRef.current;
        const held = timers.get(path);
        if (held !== undefined) window.clearTimeout(held);
        timers.set(path, window.setTimeout(() => {
            timers.delete(path);
            runShareMarksPush(path);
        }, 1200));
    };
    pushShareMarksRef.current = pushShareMarks;
    // A highlight painted on this host seat is about to upload. Applying a
    // fetch on top of it would replace that paint and then upload the
    // replacement. The timer and the in-flight set are only filled for a host
    // push, so a participant's own paint does not block the host's marks.
    const shareMarksBusy = (path: string) => {
        const key = companionSharePathKey(path);
        if (!key) return false;
        const hit = (candidate: string) => companionSharePathKey(candidate) === key;
        for (const candidate of shareMarksTimerRef.current.keys()) if (hit(candidate)) return true;
        for (const candidate of shareMarksInFlightRef.current) if (hit(candidate)) return true;
        for (const candidate of shareMarksPendingRef.current) if (hit(candidate)) return true;
        return false;
    };
    const pullShareMarks = (path: string, revision: number) => {
        const key = companionSharePathKey(path);
        if (!key || revision <= 0) return;
        const wanted = wantedShareMarksRef.current;
        if (revision > (wanted.get(key) ?? 0)) wanted.set(key, revision);
        if (pullingShareMarksRef.current.has(key)) return;
        const target = wanted.get(key) ?? revision;
        if ((appliedShareMarksRef.current.get(key) ?? 0) >= target) {
            flushSharePushWaiting(path);
            return;
        }
        if (shareMarksBusy(path)) return;
        pullingShareMarksRef.current.add(key);
        void FetchFileCompanionShareMarks(path)
            .then((raw) => {
                // The paint won the race. Leave the applied revision behind
                // the list so the next refresh, after the upload, fetches
                // again instead of treating this skipped blob as current.
                if (shareMarksBusy(path)) return;
                const record = (raw ?? {}) as { marks?: string; Marks?: string; revision?: number; Revision?: number };
                const body = typeof record.marks === "string" ? record.marks : typeof record.Marks === "string" ? record.Marks : "";
                if (!body) return;
                let parsed: Record<string, unknown> = {};
                try {
                    const value = JSON.parse(body) as unknown;
                    if (value && typeof value === "object" && !Array.isArray(value)) parsed = value as Record<string, unknown>;
                } catch {
                    return;
                }
                const stringField = (value: unknown): string => (typeof value === "string" ? value : JSON.stringify(value ?? []));
                const chatAnnotationsKnown = Object.prototype.hasOwnProperty.call(parsed, "chatAnnotations");
                applyShareUpdateRef.current({
                    path,
                    highlights: stringField(parsed.highlights),
                    chatMarks: stringField(parsed.chatMarks),
                    chatMarksKnown: true,
                    chatAnnotations: chatAnnotationsKnown ? stringField(parsed.chatAnnotations) : "",
                    chatAnnotationsKnown,
                    annotations: stringField(parsed.annotations),
                    annotationsKnown: true,
                    drawings: stringField(parsed.drawings),
                    drawingsKnown: true,
                    bookmarks: stringField(parsed.bookmarks),
                    bookmarksKnown: true,
                    messages: [],
                    project: true,
                    replaceMessages: false,
                });
                const reported = typeof record.revision === "number" ? record.revision : typeof record.Revision === "number" ? record.Revision : 0;
                // A blob older than the list must not count as caught up, or
                // the next refresh would skip it. A missing header keeps the
                // revision the list asked for.
                appliedShareMarksRef.current.set(key, reported > 0 ? reported : target);
            })
            .catch(() => {
                // SHARE_MARKS_NOT_FOUND means the host has not pushed marks
                // yet; a later revision retries. Anything else (offline Hub)
                // retries on the next list too.
            })
            .finally(() => {
                pullingShareMarksRef.current.delete(key);
                const want = wantedShareMarksRef.current.get(key) ?? 0;
                const have = appliedShareMarksRef.current.get(key) ?? 0;
                // The list moved while this fetch was out. One more pass.
                // A failed fetch stays at the revision it asked for, so this
                // does not spin; the next library list retries that one.
                if (want > Math.max(have, target) && !shareMarksBusy(path)) pullShareMarksRef.current(path, want);
                else flushSharePushWaiting(path);
            });
    };
    // A local turn is still writing this file's chat. Replacing the transcript
    // now would hide the streaming answer and the question that started it,
    // and the turn's own save would race the fetched copy back. The next list,
    // or the turn's own push, retries once the turn is done. Note and paper
    // turns also append local messages, so they hold the transcript too.
    const shareChatLocalTurn = (path: string) => {
        const key = companionSharePathKey(path);
        if (!key) return false;
        const busy = (candidate: string) => companionSharePathKey(candidate) === key;
        for (const candidate of sendingPathsRef.current) if (busy(candidate)) return true;
        for (const candidate of noteBusyPathsRef.current) if (busy(candidate)) return true;
        for (const candidate of paperBusyPathsRef.current) if (busy(candidate)) return true;
        const tab = tabsRef.current.find((item) => companionSharePathKey(item.path) === key);
        return Boolean(tab?.status?.trim());
    };
    const pullShareChat = (path: string, revision: number, force = false) => {
        const key = companionSharePathKey(path);
        if (!key || revision <= 0 || shareChatLocalTurn(path)) return;
        const wanted = wantedShareChatRef.current;
        if (revision > (wanted.get(key) ?? 0)) wanted.set(key, revision);
        if (pullingShareChatRef.current.has(key)) {
            if (force) shareChatForceRef.current.add(key);
            return;
        }
        const target = wanted.get(key) ?? revision;
        if (!force && (appliedShareChatRef.current.get(key) ?? 0) >= target) {
            flushSharePushWaiting(path);
            return;
        }
        pullingShareChatRef.current.add(key);
        void FetchFileCompanionShareChat(path)
            .then((raw) => {
                // A turn started while the fetch was out. Leave applied behind
                // so the next list (or the turn's own push) fetches again.
                if (shareChatLocalTurn(path)) return;
                const record = (raw ?? {}) as { messages?: string; Messages?: string; revision?: number; Revision?: number };
                const body = typeof record.messages === "string" ? record.messages : typeof record.Messages === "string" ? record.Messages : "";
                if (!body) return;
                let parsed: unknown;
                try {
                    parsed = JSON.parse(body);
                } catch {
                    return;
                }
                if (!Array.isArray(parsed)) return;
                const reported = typeof record.revision === "number" ? record.revision : typeof record.Revision === "number" ? record.Revision : 0;
                const next = reported > 0 ? reported : target;
                // A push finished while this fetch was out and already put a
                // newer transcript on screen. Applying the older blob would
                // drop the line that upload carried.
                if (next < (appliedShareChatRef.current.get(key) ?? 0)) return;
                applyShareUpdateRef.current({
                    path,
                    highlights: "[]",
                    chatMarks: "",
                    chatMarksKnown: false,
                    chatAnnotations: "",
                    chatAnnotationsKnown: false,
                    annotations: "",
                    annotationsKnown: false,
                    drawings: "",
                    drawingsKnown: false,
                    bookmarks: "",
                    bookmarksKnown: false,
                    messages: parsed,
                    project: true,
                    replaceMessages: true,
                    keepReaderMarks: true,
                    preservePreview: true,
                });
                appliedShareChatRef.current.set(key, next);
            })
            .catch(() => {
                // SHARE_CHAT_NOT_FOUND means the host has not pushed a transcript
                // yet. A later revision retries. An offline Hub retries on the
                // next list too.
            })
            .finally(() => {
                pullingShareChatRef.current.delete(key);
                const want = wantedShareChatRef.current.get(key) ?? 0;
                const have = appliedShareChatRef.current.get(key) ?? 0;
                if (shareChatForceRef.current.delete(key)) {
                    pullShareChatRef.current(path, want > 0 ? want : revision, true);
                    return;
                }
                if (want > Math.max(have, target)) pullShareChatRef.current(path, want);
                else flushSharePushWaiting(path);
            });
    };
    const flushSharePushWaiting = (path: string) => {
        const key = companionSharePathKey(path);
        const waiting = sharePushWaitMarksRef.current.get(key);
        if (!waiting) return;
        if (shareCatchUp(waiting)) return;
        sharePushWaitMarksRef.current.delete(key);
        runShareChatPush(waiting);
    };
    pullShareMarksRef.current = pullShareMarks;
    pullShareChatRef.current = pullShareChat;
    useEffect(() => () => {
        for (const timer of sharePushTimerRef.current.values()) window.clearTimeout(timer);
        sharePushTimerRef.current.clear();
        for (const timer of shareMarksTimerRef.current.values()) window.clearTimeout(timer);
        shareMarksTimerRef.current.clear();
    }, []);
    // Highlights painted on the document are part of the share project too.
    // The reader has already saved them synchronously; reuse the same debounced
    // upload as a chat line, which also skips documents this person only reads.
    useEffect(() => {
        const onMarksChanged = (event: Event) => {
            const detail = (event as CustomEvent<{ path?: string }>).detail;
            const path = String(detail?.path || "").trim();
            if (!path) return;
            if (hostSharesByPathRef.current.has(companionSharePathKey(path))) {
                // Marks changed: the light marks push. The transcript push
                // stays for chat lines, which only the full project carries.
                pushShareMarksRef.current(path);
                return;
            }
            // The paint can land before the library list says this file is
            // hosted. Keep it until that list arrives.
            pendingShareMarksRef.current.add(path);
        };
        window.addEventListener(PDF_MARKS_CHANGED_EVENT, onMarksChanged);
        window.addEventListener(CHAT_MARKS_CHANGED_EVENT, onMarksChanged);
        window.addEventListener(CHAT_ANNOTATIONS_CHANGED_EVENT, onMarksChanged);
        window.addEventListener(PDF_ANNOTATIONS_CHANGED_EVENT, onMarksChanged);
        window.addEventListener(PDF_DRAWINGS_CHANGED_EVENT, onMarksChanged);
        window.addEventListener(PDF_BOOKMARKS_CHANGED_EVENT, onMarksChanged);
        return () => {
            window.removeEventListener(PDF_MARKS_CHANGED_EVENT, onMarksChanged);
            window.removeEventListener(CHAT_MARKS_CHANGED_EVENT, onMarksChanged);
            window.removeEventListener(CHAT_ANNOTATIONS_CHANGED_EVENT, onMarksChanged);
            window.removeEventListener(PDF_ANNOTATIONS_CHANGED_EVENT, onMarksChanged);
            window.removeEventListener(PDF_DRAWINGS_CHANGED_EVENT, onMarksChanged);
            window.removeEventListener(PDF_BOOKMARKS_CHANGED_EVENT, onMarksChanged);
        };
    }, []);
    useEffect(() => {
        if (pendingShareMarksRef.current.size === 0) return;
        for (const path of [...pendingShareMarksRef.current]) {
            if (!hostSharesByPathRef.current.has(companionSharePathKey(path))) continue;
            pendingShareMarksRef.current.delete(path);
            pushShareMarksRef.current(path);
        }
    }, [hostSharesByPath]);
    // The library panel is not the only reader. A removed member, or a newer
    // revision, has to land while the document is already open. A received
    // share polls on a short timer so the host's next line appears while the
    // discussion is still going; a window with no received share keeps the
    // slow poll, because nothing new can arrive there from the hub.
    useEffect(() => {
        let stopped = false;
        let timer = 0;
        let quietTicks = 0;
        // One list at a time. The call returns the stored library; the cloud
        // refresh finishes on file-companion:library and must not stack.
        let reading = false;
        const refresh = () => {
            if (stopped || reading) return;
            reading = true;
            const started = libraryDeleteGen.current;
            void ListFileCompanionLibrary().then((listed) => {
                if (stopped || libraryDeleteGen.current !== started) return;
                applyLibraryListRef.current(listed);
            }).catch(() => {
                libraryReadyRef.current = true;
                releaseHeldShareNotesRef.current();
            }).finally(() => {
                reading = false;
            });
        };
        // The tick is short so an open share picks up a new note, a host
        // decision, or the agent's reply while the discussion is still going.
        // A window with nothing shared only reads the hub on the slow cadence.
        const schedule = () => {
            if (stopped) return;
            timer = window.setTimeout(() => {
                const fast = companionLibraryPollFast(tabsRef.current);
                quietTicks += 1;
                if (document.visibilityState !== "hidden" && (fast || quietTicks >= COMPANION_POLL_SLOW_TICKS)) {
                    quietTicks = 0;
                    refresh();
                }
                schedule();
            }, COMPANION_POLL_TICK_MS);
        };
        const onLibrary = (listed: unknown) => {
            if (stopped) return;
            applyLibraryListRef.current(listed);
        };
        const offLibrary = EventsOn("file-companion:library", onLibrary);
        const offTalk = EventsOn("file-companion:talk", (payload: unknown) => {
            if (stopped) return;
            const rows = Array.isArray(payload) ? payload : [];
            noteTalkBroadcast(rows as { token?: string; hub_origin?: string; revision?: number }[]);
        });
        refresh();
        schedule();
        window.addEventListener("focus", refresh);
        return () => {
            stopped = true;
            window.clearTimeout(timer);
            offLibrary?.();
            offTalk?.();
            window.removeEventListener("focus", refresh);
        };
    }, []);
    const openTabPaths = tabs.map((tab) => tab.path).join("\n");
    // The library list can finish before the file becomes a tab. The binding
    // stays on the ref, and this copies it onto the tab once that path is open.
    useEffect(() => {
        setTabs((current) => {
            let changed = false;
            const next = current.map((tab) => {
                const row = shareByPathRef.current.get(companionSharePathKey(tab.path));
                if (!row) return tab;
                const token = shareBindToken(row);
                if (tab.shareToken === token && tab.shareMine === row.mine && tab.notes === row.notes) return tab;
                changed = true;
                return { ...tab, shareToken: token, shareMine: row.mine, notes: row.notes };
            });
            return changed ? next : current;
        });
    }, [openTabPaths]);
    // A cancelled share can be recorded before boot puts its file on screen.
    // The next path list is what closes that tab, after the notice.
    useEffect(() => {
        closeWithdrawnOpenTabsRef.current();
    }, [openTabPaths]);
    // Each open file is its own agent. This set is which of those turns are
    // still in flight. It is not a window-wide lock.
    const sendingPathsRef = useRef(new Set<string>());
    const noteBusyPathsRef = useRef(new Set<string>());
    const noteRequestPathRef = useRef(new Map<string, string>());
    // Set before WindowHide, and when the document itself is hidden (Alt+F4,
    // the title-bar control, minimize). A hide collapses the player slot and
    // can drop fullscreen. Neither one is the user leaving the video, so a
    // note keeps running. A positive slot while this is set does not clear
    // it: the click happens before the document is hidden, and placing that
    // box would let the collapse unload the page. windowRevealRef is the
    // show that arrived before the slot had a pixel. The visibility listener
    // arms it even when no web player is mounted; that layout effect is the
    // only other code that hears the show, and it is absent until a page
    // opens. The next real slot places the player. A focus event does not
    // clear this.
    // hostWindowShownRef is the Win32 fact from file-companion:window-shown.
    // null means that event has not arrived, and visibilityState still counts.
    // A reported show outranks a document that is still hidden, and a reported
    // hide outranks a document that is already visible.
    const windowHiddenRef = useRef(false);
    const windowRevealRef = useRef(false);
    const hostWindowShownRef = useRef<boolean | null>(null);
    const companionShownPlaceRef = useRef<() => void>(() => undefined);
    const requestSerialRef = useRef(0);
    const askOnOpenRef = useRef(askOnOpen);
    askOnOpenRef.current = askOnOpen;
    // Paths already given the opening question, or waiting for it. Cleared when
    // that tab closes, so a later empty open can ask again. /clear does not.
    const introArmedRef = useRef(new Set<string>());
    const introQueueRef = useRef<string[]>([]);
    const drainIntroRef = useRef<() => void>(() => undefined);
    // One counter for every companion turn. Date.now() alone collides when
    // two tabs send in the same millisecond, and the epoch map is keyed by
    // that id, so the later turn would steal the earlier one's events.
    const nextCompanionRequestID = (kind = "") => {
        requestSerialRef.current += 1;
        const prefix = kind ? `file-companion-${kind}` : "file-companion";
        return `${prefix}-${Date.now()}-${requestSerialRef.current}`;
    };
    const armIntro = (path: string) => {
        if (!askOnOpenRef.current || !path || introArmedRef.current.has(path)) return;
        introArmedRef.current.add(path);
        introQueueRef.current.push(path);
    };
    const forgetIntro = (path: string) => {
        introArmedRef.current.delete(path);
        if (!introQueueRef.current.includes(path)) return;
        introQueueRef.current = introQueueRef.current.filter((item) => item !== path);
    };
    const requestEpochRef = useRef(new Map<string, number>());
    // Requests whose running turn accepted a 插话. Only those turns' next-round
    // events supersede the streamed partial answer: an ordinary extra round —
    // a length continuation on a truncated reply — streams the REMAINDER, so
    // clearing on it would erase the first half of a long answer on screen.
    const steeredRequestsRef = useRef(new Set<string>());
    // The progress button names the turn it stops. Later tokens for that id
    // are dropped. A later turn has a new id.
    const cancelledRequestsRef = useRef(new Set<string>());
    const sendingOwnerRef = useRef(new Map<string, string>());
    const latestRequestRef = useRef(new Map<string, string>());
    const paperOwnerRef = useRef(new Map<string, string>());
    const paperRequestIds = useRef(new Set<string>());
    const resultLabelsRef = useRef(new Map<string, { done: string; pending: string }>());
    const videoNoteRequestIds = useRef(new Set<string>());
    const webFullscreenRef = useRef(false);
    const domFullRef = useRef(false);
    const winFullRef = useRef(false);
    const noteBusyRef = useRef("");
    const noteBusyRequestRef = useRef("");
    const webCaptureEpochRef = useRef(0);
    const noteEpochRef = useRef(0);
    // While a web note is recording, the preview stays on that player until
    // FileCompanionWebPlayerLeft fulfills. CapturePreview reads whatever is
    // already composited. The leave call is asynchronous, so changing the
    // iframe first lets the next page into the note. A rejection has not
    // retired the watch, so the picture stays. It drops when the note call
    // returns, because capture has finished. The failed call is not retried.
    const [pinnedPlayerPath, setPinnedPlayerPath] = useState("");
    const releasedPlayerRef = useRef("");
    const leaveSentRef = useRef("");
    const leaveTicketRef = useRef(0);
    const setNoteBusyRef = useRef<(requestID: string) => void>(() => undefined);
    const webFrameRef = useRef<HTMLElement | null>(null);
    // pending until the process says it can host a top-level page. An iframe
    // painted in that gap would load the video under wails.localhost.
    const [playerHost, setPlayerHost] = useState<"pending" | "native" | "iframe">("pending");
    const webCaptureFields = () => {
        const frame = webFrameRef.current;
        const ratio = window.devicePixelRatio > 0 ? window.devicePixelRatio : 1;
        if (!frame || typeof frame.getBoundingClientRect !== "function") {
            return { rectX: 0, rectY: 0, rectW: 0, rectH: 0 };
        }
        const box = frame.getBoundingClientRect();
        return {
            rectX: box.left * ratio,
            rectY: box.top * ratio,
            rectW: box.width * ratio,
            rectH: box.height * ratio,
        };
    };
    const acceptedHash = useRef(new Map<string, string>());
    const saveTail = useRef(new Map<string, Promise<void>>());
    const openEpoch = useRef(new Map<string, number>());
    const openSerial = useRef(0);
    const saveEpoch = useRef(new Map<string, number>());
    const bufferEpoch = useRef(new Map<string, number>());
    const saveTabRef = useRef<(tab: CompanionTab, hash: string) => Promise<"saved" | "conflict" | "error" | "skipped">>(async () => "skipped");
    const [chooseBusy, setChooseBusy] = useState(false);
    const choosingRef = useRef(false);
    const chooseFilesRef = useRef<() => Promise<void>>(async () => undefined);
    const bootSettledRef = useRef(false);
    const [bootSettled, setBootSettled] = useState(false);
    const opensInFlight = useRef(0);
    const tabCommittedRef = useRef(false);
    const bootPromiseRef = useRef<Promise<unknown> | null>(null);
    const activeTabEl = useRef<HTMLButtonElement | null>(null);
    const tabsScrollRef = useRef<HTMLDivElement | null>(null);
    const tabNudgedRef = useRef(false);
    // A render with no tab and no open still running is actually empty.
    // An open that already called setTabs keeps the flag until that render.
    if (tabs.length === 0 && opensInFlight.current === 0) {
        tabCommittedRef.current = false;
    }

    const currentPlaceWant = (key: string): PlaceWant | undefined => {
        const want = placeWantedRef.current.get(key);
        if (!want || want.gen !== placeGenRef.current.get(key)) return undefined;
        return want;
    };
    const trackPlaceOpen = (path: string, serial: number) => {
        const key = placeKey(path);
        if (!key) return;
        let open = placeInflightRef.current.get(key);
        if (!open) {
            open = new Set();
            placeInflightRef.current.set(key, open);
        }
        open.add(serial);
        const want = currentPlaceWant(key);
        if (want && want.serial === 0) placeWantedRef.current.set(key, { gen: want.gen, serial });
    };
    const untrackPlaceOpen = (path: string, serial: number) => {
        const key = placeKey(path);
        const open = key ? placeInflightRef.current.get(key) : undefined;
        if (!open) return;
        open.delete(serial);
        if (open.size === 0) placeInflightRef.current.delete(key);
    };
    // The open that continues owns the category request. A finished open
    // answers it now. An open that already failed does not leave the request
    // waiting for a later, unrelated open.
    const handOffPlace = (from: string, to: string, ownerSerial: number) => {
        const source = placeKey(from);
        const target = placeKey(to);
        if (!source || !target) return;
        const want = currentPlaceWant(source);
        if (!want) return;
        const inflight = placeInflightRef.current.get(target);
        const ownerLive = ownerSerial > 0 && !!inflight?.has(ownerSerial);
        if (!ownerLive && (inflight?.size ?? 0) === 0 && placeSettledRef.current.get(target) === "ok") {
            placeWantedRef.current.delete(source);
            const stored = placeResolvedRef.current.get(target) || to.trim();
            if (stored) enqueuePlaceRef.current([stored]);
            return;
        }
        if (!ownerLive && (inflight?.size ?? 0) === 0 && placeSettledRef.current.get(target) === "fail") {
            placeWantedRef.current.delete(source);
            return;
        }
        placeGenRef.current.set(target, want.gen);
        placeWantedRef.current.set(target, { gen: want.gen, serial: ownerLive ? ownerSerial : 0 });
        if (source !== target) placeWantedRef.current.delete(source);
    };
    // settlePlace runs when an open finishes. The category dialog is shown
    // only for a request paired with this open, and only when the file was
    // actually opened, which is when the library row exists.
    const settlePlace = (requested: string, resolved: string, ok: boolean, serial: number) => {
        const stored = (resolved || requested).trim();
        const keys = Array.from(new Set([placeKey(requested), placeKey(stored)].filter((key) => key !== "")));
        let show = false;
        for (const key of keys) {
            const done = placeDoneRef.current.get(key) ?? 0;
            const fresh = serial === 0 ? done === 0 : serial >= done;
            if (fresh && serial !== 0) placeDoneRef.current.set(key, serial);
            if (fresh && (ok || (placeInflightRef.current.get(key)?.size ?? 0) === 0)) {
                placeSettledRef.current.set(key, ok ? "ok" : "fail");
                if (ok && stored) placeResolvedRef.current.set(key, stored);
            }
            const want = currentPlaceWant(key);
            if (!want) continue;
            if (want.serial !== serial && !(ok && want.serial === 0)) continue;
            placeWantedRef.current.delete(key);
            if (ok) show = true;
        }
        if (show && stored) enqueuePlaceRef.current([stored]);
    };
    // A browser add asks only after its own open has landed. An open that
    // already succeeded can ask immediately, because the library row exists.
    // An open that already failed is dropped, so it cannot attach itself to
    // a later open from Explorer or a drop.
    const requestPlace = (paths: string[]) => {
        const ready: string[] = [];
        const seen = new Set<string>();
        for (const raw of paths) {
            const path = raw.trim();
            const key = placeKey(path);
            if (!key || seen.has(key)) continue;
            seen.add(key);
            const inflight = placeInflightRef.current.get(key)?.size ?? 0;
            const settled = placeSettledRef.current.get(key);
            if (settled === "ok" && inflight === 0) {
                ready.push(placeResolvedRef.current.get(key) || path);
                continue;
            }
            if (settled === "fail" && inflight === 0) continue;
            const gen = (placeGenRef.current.get(key) ?? 0) + 1;
            placeGenRef.current.set(key, gen);
            let serial = 0;
            const open = placeInflightRef.current.get(key);
            if (open) {
                for (const item of open) if (item > serial) serial = item;
            }
            placeWantedRef.current.set(key, { gen, serial });
        }
        if (ready.length > 0) enqueuePlaceRef.current(ready);
    };
    const openPath = async (path: string, fromDrop: boolean, keepDirty = false, refresh = 0, focus = false) => {
        const trimmed = path.trim();
        if (!trimmed || refuseWithdrawnShareRef.current(trimmed)) {
            if (trimmed) settlePlace(trimmed, trimmed, false, 0);
            return;
        }
        opensInFlight.current += 1;
        const serial = openSerial.current + 1;
        openSerial.current = serial;
        let placeOutcome: "ok" | "fail" | "skip" = "skip";
        let placeResolved = trimmed;
        trackPlaceOpen(trimmed, serial);
        try {
            openEpoch.current.set(trimmed, serial);
            const epochsAtStart = new Map(saveEpoch.current);
            let doc: CompanionDoc = {};
            try {
                doc = await FileCompanionOpen(trimmed) as CompanionDoc;
            } catch (err) {
                doc = { path: trimmed, error: bindingErrorText(err) || "打不开这个文件" };
            }
            if (openEpoch.current.get(trimmed) !== serial) {
                handOffPlace(trimmed, trimmed, openEpoch.current.get(trimmed) ?? 0);
                return;
            }
            const error = field(doc, "error", "Error", "");
            if (fromDrop && isDirectoryError(error)) {
                setDropMessage(cs("不支持打开文件夹"));
                placeOutcome = "fail";
                return;
            }
            const next = tabFromDoc(doc, trimmed);
            const bound = shareByPathRef.current.get(companionSharePathKey(next.path || trimmed));
            if (bound) {
                next.shareToken = shareBindToken(bound);
                next.shareMine = bound.mine;
                next.notes = bound.notes;
            }
            const imported = doc.imported === true || doc.Imported === true;
            if (imported && next.path && !next.error) {
                const hasField = (lower: string, upper: string) =>
                    Object.prototype.hasOwnProperty.call(doc, lower) || Object.prototype.hasOwnProperty.call(doc, upper);
                const hasChatMarks = hasField("chatMarks", "ChatMarks");
                const hasChatAnnotations = hasField("chatAnnotations", "ChatAnnotations");
                const hasAnnotations = hasField("annotations", "Annotations");
                const hasDrawings = hasField("drawings", "Drawings");
                const hasBookmarks = hasField("bookmarks", "Bookmarks");
                const hasHighlights = hasField("highlights", "Highlights");
                const hasTranslations = hasField("translations", "Translations");
                if (hasHighlights || hasChatMarks || hasChatAnnotations || hasAnnotations || hasDrawings || hasBookmarks || hasTranslations) {
                    applyShareUpdateRef.current({
                        path: next.path,
                        // A project without the highlights field must not erase
                        // marks the reader already had for the same document.
                        highlights: hasHighlights ? docFieldJSON(doc, "highlights", "Highlights") : JSON.stringify(loadPdfMarks(next.path)),
                        chatMarks: docFieldJSON(doc, "chatMarks", "ChatMarks"),
                        chatMarksKnown: hasChatMarks,
                        chatAnnotations: docFieldJSON(doc, "chatAnnotations", "ChatAnnotations"),
                        chatAnnotationsKnown: hasChatAnnotations,
                        annotations: docFieldJSON(doc, "annotations", "Annotations"),
                        annotationsKnown: hasAnnotations,
                        drawings: docFieldJSON(doc, "drawings", "Drawings"),
                        drawingsKnown: hasDrawings,
                        bookmarks: hasBookmarks ? docFieldJSON(doc, "bookmarks", "Bookmarks") : JSON.stringify(loadPdfBookmarks(next.path)),
                        bookmarksKnown: hasBookmarks,
                        translations: hasTranslations ? docFieldJSON(doc, "translations", "Translations") : "",
                        translationsKnown: hasTranslations,
                        messages: [],
                        project: true,
                        replaceMessages: false,
                    });
                }
            }
            const resolved = next.path || trimmed;
            if (refuseWithdrawnShareRef.current(resolved)) {
                placeOutcome = "fail";
                placeResolved = resolved;
                return;
            }
            // The library list may have fetched these marks before the file
            // was openable. Opening fetches again when that copy is still
            // behind, so the page does not wait for the next poll.
            const marksKey = companionSharePathKey(resolved);
            const marksRevision = marksKey ? (shareMarksRevisionRef.current.get(marksKey) ?? 0) : 0;
            if (companionShouldPullShareMarks({ mine: Boolean(next.shareMine), path: resolved, marksRevision })) {
                pullShareMarksRef.current(resolved, marksRevision);
            }
            if (refresh < 1 && (saveEpoch.current.get(resolved) ?? 0) !== (epochsAtStart.get(resolved) ?? 0)) {
                handOffPlace(trimmed, resolved, 0);
                void openPath(resolved, fromDrop, keepDirty, 1, focus);
                return;
            }
            if (next.path !== trimmed) {
                const current = openEpoch.current.get(next.path) ?? 0;
                if (current > serial) {
                    handOffPlace(trimmed, next.path, current);
                    return;
                }
                openEpoch.current.set(next.path, serial);
            }
            const existing = tabsRef.current.find((tab) => tab.path === next.path);
            if (!(keepDirty && existing?.dirty)) {
                acceptedHash.current.set(next.path, next.loadedHash);
            }
            setDropMessage("");
            tabCommittedRef.current = true;
            const openedKey = companionSharePathKey(next.path);
            setTabs((current) => {
                if (withdrawnSharesRef.current.has(openedKey)) return current;
                const previous = current.find((tab) => tab.path === next.path);
                // A brand-new tab with an empty transcript asks once. Reloads
                // take the branch below and keep the chat. StrictMode may run
                // this updater twice; armIntro records the path only once.
                if (!previous) {
                    if (!next.error && next.messages.length === 0) armIntro(next.path);
                    return [...current, next];
                }
                return current.map((tab) => {
                    if (tab.path !== next.path) return tab;
                    if (keepDirty && tab.dirty) {
                        return { ...tab, conflict: true, diskHash: next.loadedHash, confirmOverwrite: false };
                    }
                    if (imported) {
                        return {
                            ...next,
                            draft: tab.draft,
                            previewEpoch: tab.previewEpoch + 1,
                            preview: keepsPreviewAcrossReload(next, tab.preview),
                        };
                    }
                    const keepSelection = sameSelectionAnchor(next.content, tab.selection, tab.selectionStart);
                    return {
                        ...next,
                        shareToken: next.shareToken || tab.shareToken,
                        shareMine: next.shareToken ? next.shareMine : tab.shareMine,
                        notes: next.shareToken ? (next.notes ?? []) : (tab.notes ?? []),
                        messages: tab.messages,
                        draft: tab.draft,
                        selection: keepSelection ? tab.selection : "",
                        selectionStart: keepSelection ? tab.selectionStart : -1,
                        previewEpoch: companionPreviewEpochOnReopen(tab, next),
                        preview: keepsPreviewAcrossReload(next, tab.preview),
                    };
                });
            });
            setActive((current) => {
                if (withdrawnSharesRef.current.has(openedKey)) return current;
                return (fromDrop || focus || !current ? next.path : current);
            });
            const chatRevision = openedKey ? (shareChatRevisionRef.current.get(openedKey) ?? 0) : 0;
            if (companionShouldPullShareChat({ mine: Boolean(next.shareMine), path: next.path || resolved, chatRevision })) {
                // A new tab can be created after a fetch already applied to no
                // tab. Pull once more so the lines land on the chat that is open.
                pullShareChatRef.current(next.path || resolved, chatRevision, !existing);
            }
            queueMicrotask(() => {
                if (!refuseWithdrawnShareRef.current(next.path)) return;
                if (tabsRef.current.length === 0) tabCommittedRef.current = false;
            });
            placeOutcome = next.error ? "fail" : "ok";
            placeResolved = next.path || trimmed;
        } finally {
            untrackPlaceOpen(trimmed, serial);
            opensInFlight.current -= 1;
            if (placeOutcome !== "skip") settlePlace(trimmed, placeResolved, placeOutcome === "ok", serial);
        }
    };

    // Kept out of the boot effect on purpose: the title label is cosmetic and
    // must not take part in the boot-settled bookkeeping that decides whether
    // an empty window opens the file dialog.
    useEffect(() => {
        let live = true;
        void Promise.resolve(FileCompanionPlayerSupported()).then(
            (ok) => { if (live) setPlayerHost(ok ? "native" : "iframe"); },
            () => { if (live) setPlayerHost("iframe"); },
        );
        return () => { live = false; };
    }, []);

    useEffect(() => {
        let cancelled = false;
        void Promise.resolve(GetBrandInfo())
            .then((info) => {
                if (cancelled) return;
                const name = typeof info?.displayName === "string" ? info.displayName.trim() : "";
                if (name) setBrandName(name);
            })
            .catch(() => undefined);
        return () => { cancelled = true; };
    }, []);

    const enqueuePlace = (paths: string[]) => {
        let openNow = "";
        for (const raw of paths) {
            const path = raw.trim();
            if (!path || path === placePathRef.current || placeQueueRef.current.includes(path)) continue;
            if (!placePathRef.current && !openNow) {
                openNow = path;
                continue;
            }
            placeQueueRef.current.push(path);
        }
        if (openNow) {
            placePathRef.current = openNow;
            setPlacePath(openNow);
        }
    };
    enqueuePlaceRef.current = enqueuePlace;
    const finishPlace = () => {
        const next = placeQueueRef.current.shift() || "";
        placePathRef.current = next;
        setPlacePath(next);
    };

    useEffect(() => {
        let cancelled = false;
        const onOpen = (payload: unknown) => {
            const list = Array.isArray(payload) ? payload.filter((item): item is string => typeof item === "string") : [];
            list.forEach((path) => { void openPath(path, false, false, 0, true); });
        };
        const onPlace = (payload: unknown) => {
            const list = Array.isArray(payload) ? payload.filter((item): item is string => typeof item === "string") : [];
            requestPlace(list);
        };
        const onReload = (payload: unknown) => {
            const body = eventBody(payload);
            if (!body) return;
            const ext = eventString(body, "ext", "Ext").toLowerCase();
            if (ext !== ".xlsx" && ext !== ".pptx") return;
            const path = eventString(body, "path", "Path");
            if (!path) return;
            setTabs((current) => current.map((tab) => tab.path === path ? { ...tab, previewEpoch: tab.previewEpoch + 1 } : tab));
        };
        const parsedSession = (payload: unknown) => {
            const body = eventBody(payload);
            if (!body) return null;
            const sessionKey = eventString(body, "session_key", "SessionKey");
            if (!sessionKey.startsWith("file-companion:")) return null;
            const sessionId = sessionKey.slice("file-companion:".length);
            if (!sessionId) return null;
            return { body, sessionId, requestID: eventString(body, "request_id", "RequestID") || sessionId };
        };
        type PendingProgressItem = { requestID: string; text: string; receivedAt: number };
        const pendingProgress = new Map<string, PendingProgressItem>();
        const lastProgressApplyAt = new Map<string, number>();
        let progressFlushTimer: number | null = null;
        const applyProgressSnapshot = (snapshot: Map<string, PendingProgressItem>) => {
            if (snapshot.size === 0) return;
            const valid = new Map<string, PendingProgressItem>();
            for (const [sessionId, item] of snapshot) {
                if (cancelledRequestsRef.current.has(item.requestID)) continue;
                if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, sessionId, item.requestID)) continue;
                valid.set(sessionId, item);
                lastProgressApplyAt.set(sessionId, item.receivedAt);
            }
            if (valid.size === 0) return;
            setTabs((current) => {
                let changed = false;
                const next = current.map((tab) => {
                    const item = valid.get(tab.sessionId);
                    if (!item || item.text === tab.status) return tab;
                    changed = true;
                    const clock = noteClockFor(tab.status, tabNoteKind(tab), tab.noteStartedAt, tab.phaseStartedAt, item.text, item.receivedAt);
                    return { ...tab, status: item.text, noteStartedAt: clock.noteStartedAt, phaseStartedAt: clock.phaseStartedAt };
                });
                return changed ? next : current;
            });
        };
        const flushPendingProgress = () => {
            progressFlushTimer = null;
            if (pendingProgress.size === 0) return;
            const snapshot = new Map(pendingProgress);
            pendingProgress.clear();
            applyProgressSnapshot(snapshot);
        };
        const onProgress = (payload: unknown) => {
            const parsed = parsedSession(payload);
            if (!parsed) return;
            if (cancelledRequestsRef.current.has(parsed.requestID)) return;
            if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, parsed.sessionId, parsed.requestID)) return;
            const text = eventString(parsed.body, "text", "Text");
            if (!text || text === "__heartbeat__") return;
            const now = Date.now();
            const item: PendingProgressItem = { requestID: parsed.requestID, text, receivedAt: now };
            const lastAt = lastProgressApplyAt.get(parsed.sessionId) ?? 0;
            if (progressFlushTimer === null && (lastAt === 0 || now - lastAt >= 200)) {
                applyProgressSnapshot(new Map([[parsed.sessionId, item]]));
                return;
            }
            pendingProgress.set(parsed.sessionId, item);
            if (progressFlushTimer === null) {
                const waitMs = Math.max(16, 200 - (now - lastAt));
                progressFlushTimer = window.setTimeout(flushPendingProgress, waitMs);
            }
        };
        type CompanionTokenChunk = { sessionId: string; requestID: string; text: string; reasoning: string };
        const applyTokenChunks = (chunks: CompanionTokenChunk[]) => {
            if (chunks.length === 0) return;
            let textDelta = "";
            let reasoningDelta = "";
            const { sessionId, requestID } = chunks[0];
            for (const chunk of chunks) {
                if (chunk.text) textDelta += chunk.text;
                if (chunk.reasoning) reasoningDelta += chunk.reasoning;
            }
            if (!textDelta && !reasoningDelta) return;
            setTabs((current) => current.map((tab) => {
                if (tab.sessionId !== sessionId) return tab;
                const id = `${requestID}:assistant`;
                const messages = tab.messages.slice();
                const tail = messages.length - 1;
                const index = messages[tail]?.id === id ? tail : messages.findIndex((item) => item.id === id);
                if (index >= 0) {
                    const currentMessage = messages[index];
                    messages[index] = {
                        ...currentMessage,
                        text: textDelta ? currentMessage.text + textDelta : currentMessage.text,
                        reasoning: reasoningDelta ? `${currentMessage.reasoning || ""}${reasoningDelta}` : currentMessage.reasoning,
                    };
                } else {
                    messages.push({ id, role: "assistant", text: textDelta, reasoning: reasoningDelta });
                }
                return { ...tab, messages };
            }));
        };
        const tokenCoalescer = createStreamCoalescer<string, CompanionTokenChunk>({
            onFlush: (_key, items) => applyTokenChunks(items),
        });
        const onToken = (payload: unknown) => {
            const parsed = parsedSession(payload);
            if (!parsed) return;
            if (cancelledRequestsRef.current.has(parsed.requestID)) return;
            if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, parsed.sessionId, parsed.requestID)) return;
            const delta = eventString(parsed.body, "text", "Text");
            const part = splitCompanionStreamDelta(delta);
            if (!part.text && !part.reasoning) return;
            const chunk: CompanionTokenChunk = {
                sessionId: parsed.sessionId,
                requestID: parsed.requestID,
                text: part.text,
                reasoning: part.reasoning,
            };
            const coalesceKey = `${parsed.sessionId}\0${parsed.requestID}`;
            if (tokenCoalescer.push(coalesceKey, chunk)) {
                applyTokenChunks([chunk]);
            }
        };
        // 插话 replaces the in-flight model round: the next request starts a new
        // stream generation for the same request id. Drop the superseded partial
        // answer so the new tokens do not append to an abandoned draft — but
        // only for a turn that actually accepted a steer. Every LLM request
        // opens with a new-round event, and a length continuation on a
        // truncated reply is one too: its tokens are the REMAINDER, so wiping
        // there would erase the streamed first half of a long answer.
        const onNewRound = (payload: unknown) => {
            const parsed = parsedSession(payload);
            if (!parsed) return;
            if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, parsed.sessionId, parsed.requestID)) return;
            tokenCoalescer.flush(`${parsed.sessionId}\0${parsed.requestID}`);
            if (!steeredRequestsRef.current.has(parsed.requestID)) return;
            // A steered generation whose partial was already cleared (a second
            // steer, or a late replay) has nothing to wipe — skip the state
            // write instead of re-rendering the transcript for nothing.
            const live = tabsRef.current.find((tab) => tab.sessionId === parsed.sessionId);
            const assistantID = `${parsed.requestID}:assistant`;
            const streamed = live?.messages.find((item) => item.id === assistantID);
            if (!streamed || (!streamed.text && !streamed.reasoning)) return;
            setTabs((current) => current.map((tab) => {
                if (tab.sessionId !== parsed.sessionId) return tab;
                const index = tab.messages.findIndex((item) => item.id === assistantID);
                if (index < 0) return tab;
                const messages = tab.messages.slice();
                messages[index] = { ...messages[index], text: "", reasoning: "" };
                return { ...tab, messages };
            }));
        };
        const onResponse = (payload: unknown) => {
            const parsed = parsedSession(payload);
            if (!parsed) return;
            if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, parsed.sessionId, parsed.requestID)) return;
            // The turn is over; its steer record has said everything it needs to.
            requestEpochRef.current.delete(parsed.requestID);
            steeredRequestsRef.current.delete(parsed.requestID);
            pendingProgress.delete(parsed.sessionId);
            lastProgressApplyAt.delete(parsed.sessionId);
            tokenCoalescer.flush(`${parsed.sessionId}\0${parsed.requestID}`);
            const text = eventString(parsed.body, "text", "Text");
            const reasoning = eventString(parsed.body, "reasoning", "Reasoning");
            const errText = eventString(parsed.body, "error", "Error");
            const stopped = cancelledRequestsRef.current.has(parsed.requestID);
            // A cancel error, or an empty finish, must not replace the answer
            // already on screen. A real reply can still land: the host skipped
            // the file write, and a web note that was only recording still
            // publishes its card.
            if (stopped && (errText || !text.trim())) {
                paperRequestIds.current.delete(parsed.requestID);
                resultLabelsRef.current.delete(parsed.requestID);
                if (videoNoteRequestIds.current.delete(parsed.requestID)) {
                    if (noteBusyRequestRef.current === parsed.requestID) noteBusyRequestRef.current = "";
                    setNoteBusyRef.current(parsed.requestID);
                }
                setTabs((current) => current.map((tab) => tab.sessionId === parsed.sessionId ? { ...tab, status: "" } : tab));
                return;
            }
            const note = errText ? turnErrorText(errText) : "";
            const shown = text && note && !text.includes(note) ? `${text}\n\n${note}` : (text || note);
            const localPath = eventString(parsed.body, "local_file_path", "LocalFilePath");
            // Drawings from the open file travel with the reply, not inside its
            // text, so a cited chart is shown instead of only described.
            const figures = errText ? [] : figuresFromValue(parsed.body.file_companion_figures ?? parsed.body.FileCompanionFigures);
            // A file the model wrote this turn rides on the reply, so the
            // answer can offer it instead of leaving a bare path in the prose.
            const files = errText ? [] : filesFromValue(parsed.body.file_companion_files ?? parsed.body.FileCompanionFiles);
            const noteCardPath = eventString(parsed.body, "note_card_path", "NoteCardPath");
            const webNote = parsed.body.web_note === true || parsed.body.WebNote === true;
            const paper = paperRequestIds.current.has(parsed.requestID);
            const resultLabel = paper ? resultLabelsRef.current.get(parsed.requestID)?.done || "" : "";
            // The request-scoped label is the card text (已生成讲义 /
            // 已生成论文解读). When the send resolved before this event landed,
            // its entry may already be gone — the event text is the fallback
            // for that gap: the backend answers teaching turns with the bare
            // label, so a 讲义 card never degrades to the paper label.
            const shownLabel = (() => {
                const text = shown.trim();
                return text && !text.includes("\n") && text.length <= 40 ? text : "";
            })();
            const cardLabel = resultLabel || shownLabel || cs("已生成论文解读");
            const videoNote = videoNoteRequestIds.current.has(parsed.requestID) || Boolean(noteCardPath);
            if (paper) {
                paperRequestIds.current.delete(parsed.requestID);
                resultLabelsRef.current.delete(parsed.requestID);
            }
            if (videoNote) {
                videoNoteRequestIds.current.delete(parsed.requestID);
                // The card still belongs to this reply. Only this attempt's
                // path is cleared. Another tab's note keeps its own agent.
                if (noteBusyRequestRef.current === parsed.requestID) {
                    noteBusyRequestRef.current = "";
                }
                setNoteBusyRef.current(parsed.requestID);
            }
            const resultPath = !stopped && paper && !videoNote && !errText && localPath ? localPath : "";
            const matched = tabsRef.current.find((tab) => tab.sessionId === parsed.sessionId);
            const matchedName = matched?.name.toLowerCase() ?? "";
            const reloadPath = !stopped && !paper && !videoNote && !errText && localPath && matched && matched.kind !== "web" && !matchedName.endsWith(".xlsx") && !matchedName.endsWith(".pptx")
                ? matched.path
                : "";
            setTabs((current) => current.map((tab) => {
                if (tab.sessionId !== parsed.sessionId) return tab;
                const id = `${parsed.requestID}:assistant`;
                const messages = tab.messages.slice();
                if (shown || reasoning) {
                    const index = messages.findIndex((item) => item.id === id);
                    const streamed = index >= 0 ? messages[index] : undefined;
                    const finished = finishCompanionReply(
                        resultPath ? "" : (streamed?.text || ""),
                        streamed?.reasoning || "",
                        resultPath ? cardLabel : shown,
                        reasoning,
                    );
                    const ownedCard = noteCardPath || streamed?.noteCardPath || "";
                    // One note file per session. The turn that carries its path
                    // owns the card; an earlier bubble would open the PDF this
                    // turn just overwrote.
                    if (ownedCard) {
                        for (let i = 0; i < messages.length; i++) {
                            if (messages[i].id === id || !messages[i].noteCardPath) continue;
                            messages[i] = { ...messages[i], noteCardPath: undefined };
                        }
                    }
                    const next = {
                        id,
                        role: "assistant" as const,
                        text: resultPath ? cardLabel : (shown ? finished.text : (streamed?.text || "")),
                        reasoning: finished.reasoning,
                        resultPath: resultPath || streamed?.resultPath,
                        noteCardPath: ownedCard || undefined,
                        webNote: webNote || streamed?.webNote || matched?.kind === "web",
                        figures: figures.length > 0 ? figures : streamed?.figures,
                        files: files.length > 0 ? files : streamed?.files,
                    };
                    if (index >= 0) messages[index] = { ...messages[index], ...next };
                    else messages.push(next);
                }
                const name = tab.name.toLowerCase();
                if (!stopped && !paper && (name.endsWith(".xlsx") || name.endsWith(".pptx")) && !localPath && text && !errText) {
                    const payloadJSON = officePayloadJSON(text, tab.name);
                    if (payloadJSON) void FileCompanionReplaceOffice(tab.path, payloadJSON).catch(() => undefined);
                }
                return { ...tab, messages, status: "" };
            }));
            // The question was published when the turn started. This push sends
            // the finished answer. A turn the reader stopped does not publish
            // that partial.
            if (!stopped && !errText && matched) pushShareTranscriptRef.current(matched.path);
            if (reloadPath) void openPath(reloadPath, false, true);
        };
        const windowIsEmpty = () => opensInFlight.current === 0 && !tabCommittedRef.current && tabsRef.current.length === 0;
        const showOpenPanel = () => {
            // Empty history opens this panel. The system file dialog is the
            // 打开文档或导入项目 row inside it, not this click.
            setOpenMenu(true);
        };
        const onShow = () => {
            // Boot paths are applied after this listener exists. A show in that
            // gap must not treat "tabs not rendered yet" as an empty window.
            if (!bootSettledRef.current || !windowIsEmpty()) return;
            showOpenPanel();
        };
        const onNotice = (payload: unknown) => {
            const code = noticeCodeFromEvent(payload);
            if (!companionPaperNotice(getCompanionUiLang(), code)) return;
            setPaperNoticeCode(code);
            setOpenMenu(false);
        };
        // A group join digest's 确认 (and `open-file --library` on a running
        // window) asks for the 文档管理 screen instead of a document.
        const onView = (payload: unknown) => {
            const raw = Array.isArray(payload) ? payload[0] : payload;
            if (String(raw ?? "") !== "library") return;
            setView("library");
            setOpenMenu(false);
        };
        const offEvents = [
            EventsOn("file-companion:view", onView),
            EventsOn("file-companion:open", onOpen),
            EventsOn("file-companion:place", onPlace),
            EventsOn("file-companion:show", onShow),
            EventsOn("file-companion:notice", onNotice),
            EventsOn("file-companion:preview-reload", onReload),
            EventsOn("ai-assistant-progress", onProgress),
            EventsOn("ai-assistant-token", onToken),
            EventsOn("ai-assistant-new-round", onNewRound),
        ];
        const syncWebFull = (windowOnScreen = false, hideExit = false) => {
            const frame = webFrameRef.current;
            if (frame == null) {
                // The Windows flag belongs to the page that had the player.
                // A leftover true would mark the next note fullscreen after
                // that player is gone.
                domFullRef.current = false;
                winFullRef.current = false;
            }
            const on = frame != null && (domFullRef.current || winFullRef.current);
            const was = webFullscreenRef.current;
            webFullscreenRef.current = on;
            // A hidden window drops fullscreen on its own. That is not the
            // reader leaving the video. windowOnScreen is the fullscreen
            // event's own Win32 fact: the host has put the window back, so
            // this exit stops the note even when visibilityState is still
            // hidden and the latch is only waiting for a slot. A DOM
            // fullscreen change has no such fact. Host false is a hide the
            // page has already recorded.
            const hostHidden = hostWindowShownRef.current === false && !windowOnScreen;
            const latched = windowHiddenRef.current && !windowOnScreen;
            const visibilityBlocks = document.visibilityState === "hidden" && !windowOnScreen;
            // hideExit is a fullscreen drop caused by hiding the window.
            // The callback can arrive after the window is shown again.
            // windowVisible is still the real shown state, so this must not
            // be treated as the reader leaving the video.
            if (was && !on && noteBusyRef.current && !latched && !hostHidden && !visibilityBlocks && !hideExit) {
                // The recording tab is the one that started the note. Switching
                // files unmounts the iframe and exits fullscreen after active
                // already points at the other file.
                const busyPath = noteBusyRef.current;
                const tab = tabsRef.current.find((item) => item.kind === "web" && item.path === busyPath);
                if (tab) void CancelFileCompanionWebTurn(tab.sessionId, noteEpochRef.current);
            }
        };
        const onDomFull = () => {
            const frame = webFrameRef.current;
            // The iframe is gone after a tab switch. Both sides are then null,
            // and null === null would keep the note recording.
            const doc = document as Document & { webkitFullscreenElement?: Element | null };
            const active = document.fullscreenElement || doc.webkitFullscreenElement || null;
            domFullRef.current = frame != null && active === frame;
            syncWebFull();
        };
        const onWinFull = (payload: unknown) => {
            // Wails delivers Notify data as a one-element array. The test
            // runtime emits the object itself. Both have to set the flag.
            const raw = Array.isArray(payload) ? payload[0] : payload;
            const body = eventBody(raw);
            // The host sets windowVisible from the window procedure, before
            // ShowWindow or a minimize returns. visibilityState is still
            // "visible" at that moment. A missing field is a real exit only
            // while the document is visible. windowVisible true means this
            // exit is on screen now, so the latch must not swallow it.
            // Clearing the latch here is what made the next place send a
            // zero box, and that unloads the page once the window is shown.
            // The reveal stays armed until the slot covers a pixel.
            const hostShown = Boolean(body && (body.windowVisible === true || body.WindowVisible === true));
            // The exit belongs to a hide. It does not itself say the window
            // is hidden: windowVisible does. A late callback after the show
            // keeps the window visible, and latching it here would leave the
            // player off the slot.
            const hideExit = Boolean(body && (body.hideExit === true || body.HideExit === true));
            const wasLatched = windowHiddenRef.current;
            if (body && (body.windowVisible === false || body.WindowVisible === false)) {
                windowHiddenRef.current = true;
                windowRevealRef.current = false;
            } else if (hostShown) {
                hostWindowShownRef.current = true;
                if (wasLatched) windowRevealRef.current = true;
            }
            winFullRef.current = Boolean(body && (body.fullscreen === true || body.Fullscreen === true));
            syncWebFull(hostShown, hideExit);
            if (hostShown && wasLatched) companionShownPlaceRef.current();
        };
        const onCompanionVisibility = () => {
            if (document.visibilityState === "hidden") {
                // The host already said this window is on screen. A late
                // hidden visibility is the hide catching up, not a new one.
                if (hostWindowShownRef.current === true) return;
                windowHiddenRef.current = true;
                windowRevealRef.current = false;
                return;
            }
            if (hostWindowShownRef.current === false) return;
            // The player effect is mounted only while a web page is open.
            // A show while it is absent must still arm the next place.
            // Clearing the hidden flag here has no slot to measure, so a
            // later empty box would unload the page.
            if (!windowHiddenRef.current) return;
            windowRevealRef.current = true;
            companionShownPlaceRef.current();
        };
        const onHostWindow = (payload: unknown) => {
            const raw = Array.isArray(payload) ? payload[0] : payload;
            const body = eventBody(raw);
            if (!body) return;
            const shown = body.shown === true || body.Shown === true;
            const hidden = body.shown === false || body.Shown === false;
            if (!shown && !hidden) return;
            hostWindowShownRef.current = shown;
            if (!shown) {
                windowHiddenRef.current = true;
                windowRevealRef.current = false;
                return;
            }
            if (!windowHiddenRef.current) return;
            windowRevealRef.current = true;
            companionShownPlaceRef.current();
        };
        document.addEventListener("fullscreenchange", onDomFull);
        document.addEventListener("webkitfullscreenchange", onDomFull);
        document.addEventListener("visibilitychange", onCompanionVisibility);
        offEvents.push(
            EventsOn("file-companion:webview-fullscreen", onWinFull),
            EventsOn("file-companion:window-shown", onHostWindow),
            EventsOn("ai-assistant-response", onResponse),
            EventsOn("file-companion:drop", (payload: unknown) => {
                const paths = Array.isArray(payload) ? payload.filter((item): item is string => typeof item === "string") : [];
                if (paths.length === 0) return;
                paths.forEach((path) => { void openPath(path, true); });
                setView("read");
                if (!arxivBusyRef.current && !sharePasswordRef.current && !arxivSearchRef.current) setOpenMenu(false);
            }),
        );
        // One read per window. A development remount shares it, so the first
        // call cannot drain the list and leave the second call empty.
        if (!bootPromiseRef.current) {
            bootPromiseRef.current = Promise.resolve(GetFileCompanionBoot());
        }
        const bootPromise = bootPromiseRef.current;
        const readyPaths = (value: unknown): string[] => companionDocumentPaths(value);
        void (async () => {
            const askIfEmpty = () => {
                if (cancelled || !windowIsEmpty()) return;
                showOpenPanel();
            };
            // Ready returns paths queued after the boot read. Applying them
            // here, before the empty check, keeps the open panel from covering
            // a file the event would only deliver later.
            const finishBoot = async (suppressOpen: boolean, libraryBoot = false) => {
                const delivered = readyPaths(await Promise.resolve(FileCompanionUIReady()).catch(() => undefined));
                for (const path of delivered) {
                    if (cancelled) return;
                    await openPath(path, false, false, 0, true);
                }
                if (cancelled) return;
                requestPlace(readyPaths(await Promise.resolve(FileCompanionTakePlaces()).catch(() => undefined)));
                // A --library that landed after the boot read but before this
                // point rides neither the boot payload nor the view event.
                const pendingLibrary = await Promise.resolve(FileCompanionTakeLibraryView()).catch(() => false);
                if (cancelled) return;
                const showLibrary = libraryBoot || pendingLibrary === true;
                if (showLibrary) {
                    setView("library");
                    setOpenMenu(false);
                }
                bootSettledRef.current = true;
                setBootSettled(true);
                if (!suppressOpen && !showLibrary) askIfEmpty();
            };
            try {
                const boot = await bootPromise;
                if (cancelled) return;
                // A notice is a failed browser add. It does not open the 打开
                // panel and it does not resume the previous session.
                const notice = bootNotice(boot as { notice?: unknown; Notice?: unknown });
                const libraryBoot = Boolean((boot as { library?: unknown; Library?: unknown }).library ?? (boot as { Library?: unknown }).Library);
                const suppressOpen = companionPaperNotice(getCompanionUiLang(), notice) !== "";
                if (suppressOpen) {
                    setPaperNoticeCode(notice);
                    setOpenMenu(false);
                } else {
                    requestPlace(bootPlaces(boot as { place?: unknown; Place?: unknown }));
                }
                // A launch with no documents is "show the companion". The files
                // it had open last time are the session. The 打开 panel, not
                // the system file dialog, runs only when that session is empty.
                let paths = suppressOpen ? [] : bootPaths(boot as { paths?: unknown; Paths?: unknown });
                if (!suppressOpen && paths.length === 0) {
                    paths = readyPaths(await Promise.resolve(FileCompanionResumePaths()).catch(() => undefined));
                }
                for (const path of paths) {
                    if (cancelled) return;
                    await openPath(path, false);
                }
                if (cancelled) return;
                await finishBoot(suppressOpen, libraryBoot);
            } catch {
                if (cancelled) return;
                await finishBoot(false);
            }
        })();
        return () => {
            cancelled = true;
            if (progressFlushTimer !== null) {
                window.clearTimeout(progressFlushTimer);
                progressFlushTimer = null;
            }
            pendingProgress.clear();
            lastProgressApplyAt.clear();
            tokenCoalescer.dispose();
            for (const off of offEvents) off?.();
            document.removeEventListener("fullscreenchange", onDomFull);
            document.removeEventListener("webkitfullscreenchange", onDomFull);
            document.removeEventListener("visibilitychange", onCompanionVisibility);
        };
    }, []);

    // The open set is the session the next icon click restores. The payload is
    // the path list only, so a streaming token or a draft edit does not rewrite
    // it. An empty list is written after the window has shown a document, which
    // is the user closing the last tab. The empty render at boot is not that:
    // writing it would erase the files this boot is about to open.
    const openSetPayload = useMemo(() => JSON.stringify(companionOpenSetPaths(tabs, active)), [tabs, active]);
    const openSetSawDocument = useRef(false);
    const openSetSeq = useRef(0);
    const openSetChain = useRef(Promise.resolve());
    useEffect(() => {
        if (!bootSettled) return;
        const paths = JSON.parse(openSetPayload) as string[];
        if (paths.length === 0 && !openSetSawDocument.current) return;
        if (paths.length > 0) openSetSawDocument.current = true;
        // Writes overlap when the user closes a tab while the previous save
        // is still on disk. A later list must land last, or the closed tab
        // comes back.
        const seq = ++openSetSeq.current;
        openSetChain.current = openSetChain.current.then(() => {
            if (seq !== openSetSeq.current) return undefined;
            return SetFileCompanionOpenSet(paths);
        }).catch(() => undefined);
    }, [bootSettled, openSetPayload]);

    const tabStripKey = tabs.map((tab) => `${tab.path}\0${tab.name}\0${tab.dirty ? "*" : ""}`).join("\n");
    useLayoutEffect(() => {
        const node = tabsScrollRef.current;
        if (!node) return;
        tabNudgedRef.current = false;
        const activeNode = activeTabEl.current;
        if (activeNode && node.contains(activeNode)) revealCompanionTab(node, activeNode);
        setTabEnds((current) => assignTabEnds(current, readCompanionTabEnds(node)));
    }, [active]);
    useLayoutEffect(() => {
        const node = tabsScrollRef.current;
        if (!node) return;
        // Scroll must not reveal: << and >> would snap back to the active file.
        // A dirty mark remeasures, and reveals only before the user has moved
        // the row. A resize does the same, so the buttons can shrink the row
        // without hiding the active file, and a nudged row stays where it is.
        const revealUnlessNudged = () => {
            if (tabNudgedRef.current) return;
            const activeNode = activeTabEl.current;
            if (activeNode && node.contains(activeNode)) revealCompanionTab(node, activeNode);
        };
        const publish = () => {
            setTabEnds((current) => assignTabEnds(current, readCompanionTabEnds(node)));
        };
        let rafId = 0;
        const scheduleResize = () => {
            if (rafId) return;
            rafId = requestAnimationFrame(() => {
                rafId = 0;
                revealUnlessNudged();
                publish();
            });
        };
        revealUnlessNudged();
        publish();
        node.addEventListener("scroll", publish, { passive: true });
        const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(scheduleResize);
        observer?.observe(node);
        return () => {
            node.removeEventListener("scroll", publish);
            observer?.disconnect();
            if (rafId) cancelAnimationFrame(rafId);
        };
    }, [tabStripKey]);

    const nudgeTabs = (direction: -1 | 1) => {
        const node = tabsScrollRef.current;
        if (!node) return;
        const before = node.scrollLeft;
        const port = node.getBoundingClientRect();
        const delta = companionTabNudgeDelta(port, companionTabBoxes(node), direction);
        const maxScroll = Math.max(0, node.scrollWidth - node.clientWidth);
        const next = delta > 0 ? clampCompanionTabScroll(before + direction * delta, maxScroll) : before;
        if (next !== before) {
            tabNudgedRef.current = true;
            node.scrollLeft = next;
        }
        setTabEnds((current) => assignTabEnds(current, readCompanionTabEnds(node)));
    };

    const activeForSave = tabs.find((item) => item.path === active);
    const toggleReadingFrame = useCallback(async () => {
        if (readingToggleRef.current) return;
        readingToggleRef.current = true;
        const session = readingFrameRef.current;
        const op = session.beginMaximize();
        try {
            if (readingFullRef.current) {
                if (typeof WindowUnfullscreen === "function") await Promise.resolve(WindowUnfullscreen());
                if (!session.isCurrent(op)) return;
                session.restoreNormal();
                readingFullRef.current = false;
                setReadingFull(false);
                return;
            }
            await session.rememberNormal(op);
            if (!session.isCurrent(op)) return;
            if (typeof WindowFullscreen === "function") await Promise.resolve(WindowFullscreen());
            if (!session.isCurrent(op)) return;
            readingFullRef.current = true;
            setReadingFull(true);
        } catch {
            // The runtime can be gone while the window is closing.
        } finally {
            readingToggleRef.current = false;
        }
    }, []);

    useEffect(() => {
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "F11") {
                event.preventDefault();
                void toggleReadingFrame();
                return;
            }
            // 打开, the full screens, and the popups each own Escape
            // while they are up. A fullscreen exit would otherwise run in the same keypress.
            if (event.key === "Escape" && readingFullRef.current && !openMenuRef.current && !toolMenuOpenRef.current && !overlayRef.current && !sharePasswordRef.current && !arxivSearchRef.current) {
                event.preventDefault();
                void toggleReadingFrame();
                return;
            }
            if (!(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "s") return;
            event.preventDefault();
            const tab = tabsRef.current.find((item) => item.path === activeRef.current);
            if (!tab || tab.conflict) return;
            void saveTabRef.current(tab, tab.loadedHash);
        };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [toggleReadingFrame]);

    useEffect(() => {
        const tab = tabsRef.current.find((item) => item.path === activeRef.current);
        if (!tab || !tab.editable || tab.readOnly || tab.conflict || !tab.dirty || tab.saveError) return;
        const path = tab.path;
        const handle = window.setTimeout(() => { void saveTabRef.current(tab, tab.loadedHash); }, 600);
        return () => {
            window.clearTimeout(handle);
            if (activeRef.current === path) return;
            const latest = tabsRef.current.find((item) => item.path === path) ?? tab;
            if (!latest.editable || latest.readOnly || latest.conflict || !latest.dirty || latest.saveError) return;
            void saveTabRef.current(latest, latest.loadedHash);
        };
    }, [active, activeForSave?.path, activeForSave?.content, activeForSave?.dirty, activeForSave?.conflict, activeForSave?.saveError, activeForSave?.editable, activeForSave?.readOnly]);

    const saveTab = async (requested: CompanionTab, hash: string): Promise<"saved" | "conflict" | "error" | "skipped"> => {
        const overwrite = Boolean(requested.conflict && hash !== "" && hash === requested.diskHash);
        let outcome: "saved" | "conflict" | "error" | "skipped" = "skipped";
        const previous = saveTail.current.get(requested.path) ?? Promise.resolve();
        const run = previous.then(async () => {
            const latest = tabsRef.current.find((item) => item.path === requested.path) ?? requested;
            if (!latest.editable || latest.readOnly) {
                outcome = "skipped";
                return;
            }
            if (latest.conflict && !overwrite) {
                outcome = "skipped";
                return;
            }
            const sent = latest.content;
            const bufferAtSend = bufferEpoch.current.get(latest.path) ?? 0;
            const useHash = overwrite ? hash : (acceptedHash.current.get(latest.path) || latest.loadedHash);
            let result: SaveResult = {};
            try {
                result = await FileCompanionSaveText(latest.path, sent, useHash) as SaveResult;
            } catch (err) {
                const message = bindingErrorText(err) || "保存失败";
                setTabs((current) => current.map((item) => item.path === latest.path ? { ...item, saveError: message } : item));
                outcome = "error";
                return;
            }
            const conflict = Boolean(result.conflict ?? result.Conflict);
            const saved = Boolean(result.saved ?? result.Saved);
            const diskHash = String(result.diskHash ?? result.DiskHash ?? "");
            if (saved && diskHash) acceptedHash.current.set(latest.path, diskHash);
            if (saved) saveEpoch.current.set(latest.path, (saveEpoch.current.get(latest.path) ?? 0) + 1);
            const userEditedSince = (bufferEpoch.current.get(latest.path) ?? 0) !== bufferAtSend;
            setTabs((current) => current.map((item) => {
                if (item.path !== latest.path) return item;
                if (conflict) return { ...item, conflict: true, diskHash, confirmOverwrite: false, saveError: "" };
                if (!saved) {
                    const raw = result.error ?? result.Error;
                    const message = typeof raw === "string" && raw.trim() ? raw.trim() : "保存失败";
                    return { ...item, saveError: message };
                }
                if (userEditedSince) {
                    return { ...item, dirty: true, conflict: false, confirmOverwrite: false, loadedHash: diskHash || item.loadedHash, saveError: "" };
                }
                return { ...item, content: sent, dirty: false, conflict: false, confirmOverwrite: false, loadedHash: diskHash || item.loadedHash, saveError: "" };
            }));
            if (conflict) outcome = "conflict";
            else if (!saved) outcome = "error";
            else outcome = "saved";
        });
        saveTail.current.set(requested.path, run.then(() => undefined, () => undefined));
        await run;
        return outcome;
    };
    saveTabRef.current = saveTab;

    const updateActive = (patch: Partial<CompanionTab>) => {
        if (patch.content !== undefined) {
            const path = activeRef.current;
            bufferEpoch.current.set(path, (bufferEpoch.current.get(path) ?? 0) + 1);
        }
        setTabs((current) => current.map((tab) => tab.path === active ? { ...tab, ...patch } : tab));
    };

    const rememberSelection = (selection: string, selectionStart: number) => {
        const tab = tabsRef.current.find((item) => item.path === activeRef.current);
        if (!tab || (tab.selection === selection && tab.selectionStart === selectionStart)) return;
        updateActive({ selection, selectionStart });
    };

    const activeTab = tabs.find((tab) => tab.path === active) ?? null;
    const annotationKey = activeTab ? companionSharePathKey(activeTab.path) : "";
    const annotationsCollapsed = annotationKey !== "" && collapsedAnnotationKeys.has(annotationKey);
    const toggleAnnotationsCollapsed = () => {
        if (!annotationKey) return;
        // Read the offset before the list is hidden. Hiding can clamp it to zero.
        if (!collapsedAnnotationKeys.has(annotationKey) && annotationBodyRef.current) {
            annotationScrollsRef.current.set(annotationKey, annotationBodyRef.current.scrollTop);
        }
        setCollapsedAnnotationKeys((current) => {
            const next = new Set(current);
            if (next.has(annotationKey)) next.delete(annotationKey);
            else next.add(annotationKey);
            return next;
        });
    };
    const talkParts: TalkPart[] = talkRooms(activeTab
        ? (shareByPathRef.current.get(annotationKey)?.parts ?? []).map((part) => ({
            token: part.token,
            mine: part.mine,
            visibility: part.visibility,
            target: part.target,
            groupId: part.groupId,
            hubOrigin: part.hubOrigin,
        }))
        : []);
    const talkReady = talkParts.length > 0;
    const talkToken = activeTab ? selectedTalkRoom(activeTab.path, talkParts) : "";
    const annotationsOpen = Boolean(
        activeTab && (
            (activeTab.notes && activeTab.notes.length > 0) ||
            (activeTab.shareToken && !activeTab.shareMine) ||
            (talkParts.length > 0 && talkReady)
        ),
    );
    const annotationMode = activeTab && talkMode(activeTab.path) === "talk" && talkReady ? "talk" : "discussion";
    const rememberAnnotationScroll = (scrollTop: number) => {
        const body = annotationBodyRef.current;
        // Hiding the list clamps the offset and emits scroll. So does swapping
        // in another document, and that event still carries the previous place.
        if (!body || body.hidden || !annotationKey || annotationsCollapsed) return;
        if (appliedAnnotationKeyRef.current !== annotationKey) return;
        annotationScrollsRef.current.set(annotationKey, scrollTop);
    };
    useLayoutEffect(() => {
        const body = annotationBodyRef.current;
        if (body && annotationKey && !body.hidden) {
            const saved = annotationScrollsRef.current.get(annotationKey) ?? 0;
            if (body.scrollTop !== saved) body.scrollTop = saved;
        }
        appliedAnnotationKeyRef.current = annotationKey;
    }, [annotationKey, annotationsCollapsed, annotationsOpen]);
    useEffect(() => {
        if (!active || !talkReady || !talkToken) {
            if (active) registerTalkOffer(active, null);
            return undefined;
        }
        registerTalkOffer(active, (quote, page) => {
            setTalkQuote(active, { quote, page });
            setTalkMode(active, "talk");
        });
        return () => registerTalkOffer(active, null);
    }, [active, talkReady, talkToken]);
    // The share this document already has, if this person created it.
    const sharedRow = active ? mineSharesByPath.get(companionSharePathKey(active)) ?? null : null;
    const hostSeat = active ? hostSharesByPath.get(companionSharePathKey(active)) ?? null : null;
    const readHost = active ? shareHosts.get(companionSharePathKey(active)) ?? null : null;
    // A received share is a discussion. The host agent's answers arrive as
    // notes; show the ones that answer a reader note in the chat itself, where
    // the reader asked. The host's own window keeps them in 讨论 only.
    const discussionReplies = useMemo<ChatMessage[]>(() => {
        if (!activeTab?.notes || activeTab.notes.length === 0 || activeTab.shareMine) return NO_COMPANION_MESSAGES;
        if (!activeTab.shareToken && !activeTab.notes.some((note) => note.host && note.replyTo)) return NO_COMPANION_MESSAGES;
        const byID = new Map(activeTab.notes.map((note) => [note.id, note]));
        return activeTab.notes
            .filter((note) => note.host && note.replyTo)
            .map((note) => {
                const target = note.replyTo ? byID.get(note.replyTo) : undefined;
                const question = (target?.text || "").trim();
                return {
                    id: `share-note-${note.id}`,
                    role: "assistant" as const,
                    text: companionAnnotationMarkdown(note.text),
                    discussion: {
                        askedBy: (target?.author || cs("读者")).trim(),
                        question: question.length > 120 ? `${question.slice(0, 120)}…` : question,
                    },
                };
            });
    }, [activeTab?.shareToken, activeTab?.shareMine, activeTab?.notes]);
    const hostReviewer = Boolean(activeTab?.shareMine) || Boolean(readHost?.mine);
    // The list flag can be missing. A decision already stored on the note is
    // the same fact: this share waits for the host before the agent runs.
    // An imported snapshot has no share token, so a stored decision stays a
    // record and does not look like a review still in progress.
    const reviewOn = Boolean(activeTab?.shareToken) && (notesReview || (activeTab?.notes ?? []).some((note) => (note.decision ?? "") !== ""));
    const discussionNotes = activeTab?.notes;
    const discussionCounts = useMemo(() => companionDiscussionCounts(discussionNotes), [discussionNotes]);
    const discussionKicker = companionDiscussionKicker(uiLang, discussionCounts.total, discussionCounts.pending, annotationsCollapsed, reviewOn, hostReviewer);
    // Marks only apply to the document they were painted on.
    const chatMarks = chatMarksState.path === active ? chatMarksState.marks : NO_CHAT_MARKS;
    const chatMarksRef = useRef(chatMarks);
    chatMarksRef.current = chatMarks;
    const chatAnnotations = chatAnnotationsState.path === active ? chatAnnotationsState.notes : NO_CHAT_ANNOTATIONS;
    const chatAnnotationsRef = useRef(chatAnnotations);
    chatAnnotationsRef.current = chatAnnotations;
    // A chip and an open card both leave the bubble. The row has to paint above
    // a plain neighbor; two noted rows stack by message order so the upper card
    // stays clickable where it overlaps the next answer.
    const annotatedMessages = useMemo(() => {
        const indexes = new Set<number>();
        for (const note of chatAnnotations) indexes.add(note.message);
        return indexes;
    }, [chatAnnotations]);
    const chatMenuRef = useRef(chatMenu);
    chatMenuRef.current = chatMenu;
    const activePathRef = useRef(active);
    activePathRef.current = active;
    const chatHighlightsReady = useMemo(() => chatHighlightsSupported(), []);
    // A document switch shows that document's marks, never the previous file's.
    useEffect(() => {
        setChatMarksState((current) => current.path === active
            ? current
            : { path: active, marks: active ? loadChatMarks(active) : NO_CHAT_MARKS });
        setChatAnnotationsState((current) => current.path === active
            ? current
            : { path: active, notes: active ? loadChatAnnotations(active) : NO_CHAT_ANNOTATIONS });
        setChatMenu(null);
    }, [active]);
    // A host read slower than startup can land after this panel mounted.
    useEffect(() => subscribeCompanionReaderState(() => {
        const path = activePathRef.current;
        setChatMarksState({ path, marks: path ? loadChatMarks(path) : NO_CHAT_MARKS });
        setChatAnnotationsState({ path, notes: path ? loadChatAnnotations(path) : NO_CHAT_ANNOTATIONS });
    }), []);
    useEffect(() => () => clearChatHighlights(), []);
    // Repaint when the DOM a mark anchors to changes. Only messages that carry
    // a mark are part of the key, so a streaming answer without marks costs
    // nothing per token; a marked message re-parses when its text grows or the
    // turn stops streaming.
    const markedMessageIndexes = new Set(chatMarks.map((mark) => mark.message));
    const chatHighlightKey = chatMarks.map((mark) => `${mark.message}:${mark.start}:${mark.end}:${mark.color}`).join("|");
    const chatMessageKey = chatMarks.length === 0 ? "" : (activeTab?.messages ?? [])
        .map((message, index) => (markedMessageIndexes.has(index) ? `${index}:${message.id}:${message.text.length}` : ""))
        .join("|");
    const chatStatusKey = activeTab?.status ?? "";
    // A share update replaces the transcript in place under the same restored
    // ids, so the length key cannot see it; previewEpoch is that event.
    const chatPreviewKey = activeTab?.previewEpoch ?? 0;
    const annotatedMessageIndexes = new Set(chatAnnotations.map((note) => note.message));
    const chatAnnotationAnchorKey = [
        chatAnnotations.map((note) => `${note.id}:${note.message}:${note.start}:${note.end}`).join("|"),
        (activeTab?.messages ?? []).map((message, index) => (annotatedMessageIndexes.has(index) ? `${index}:${message.id}:${message.text.length}` : "")).join("|"),
        String(chatPreviewKey),
        active,
    ].join("||");
    useEffect(() => {
        const root = outputContainerRef.current;
        if (!root) {
            // No open document: the log is not mounted, so any range would only
            // hold detached text nodes.
            clearChatHighlights();
            return;
        }
        applyChatHighlights(root, chatMarksRef.current);
    }, [chatHighlightKey, chatMessageKey, chatStatusKey, chatPreviewKey, active]);

    const commitChatMarks = (next: ChatMark[]) => {
        if (!active) return;
        // A reader's own answer highlight is part of the shared project when
        // this document is hosted; the window uploads it after a debounce.
        setChatMarksState({ path: active, marks: saveChatMarks(active, next, true) });
        setChatMenu(null);
    };

    const writeChatAnnotations = (next: ChatAnnotation[], announce: boolean) => {
        if (!active) return next;
        const saved = saveChatAnnotations(active, next, announce);
        setChatAnnotationsState({ path: active, notes: saved });
        return saved;
    };

    const createChatAnnotations = (body: string) => {
        const menu = chatMenuRef.current;
        const clipped = clipPdfAnnotationBody(body);
        if (!menu || menu.slices.length === 0 || !clipped) return;
        const created = menu.slices.map((slice) => {
            const text = slice.text.slice(0, CHAT_MARK_TEXT_MAX);
            const name = clipPdfAnnotationName(text);
            return {
                id: newChatAnnotationId(),
                message: slice.message,
                start: slice.start,
                end: slice.start + text.length,
                text,
                body: clipped,
                ...(name ? { name } : {}),
            };
        });
        writeChatAnnotations([...chatAnnotationsRef.current, ...created], true);
        setClosedChatAnnotationIds((current) => {
            if (created.every((note) => !current.has(note.id))) return current;
            const next = new Set(current);
            for (const note of created) next.delete(note.id);
            return next;
        });
        setChatMenu(null);
        window.getSelection()?.removeAllRanges();
    };

    const writeChatAnnotationsRef = useRef(writeChatAnnotations);
    writeChatAnnotationsRef.current = writeChatAnnotations;

    const editChatAnnotationBody = useCallback((id: string, body: string) => {
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        const clipped = clipPdfAnnotationBody(body);
        if (!note || note.shared || !clipped || clipped === note.body) return;
        writeChatAnnotationsRef.current(chatAnnotationsRef.current.map((item) => item.id === id ? { ...item, body: clipped } : item), true);
    }, []);

    const renameChatAnnotation = (name: string) => {
        const id = chatMenuRef.current?.annotationId || "";
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        const clipped = clipPdfAnnotationName(name);
        if (!note || note.shared || !clipped || clipped === note.name) {
            setChatMenu(null);
            return;
        }
        writeChatAnnotationsRef.current(chatAnnotationsRef.current.map((item) => item.id === id ? { ...item, name: clipped } : item), true);
        setChatMenu(null);
    };

    const deleteChatAnnotation = () => {
        const id = chatMenuRef.current?.annotationId || "";
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        if (!note || note.shared) {
            setChatMenu(null);
            return;
        }
        writeChatAnnotationsRef.current(chatAnnotationsRef.current.filter((item) => item.id !== id), true);
        setChatMenu(null);
    };

    const placeChatAnnotation = useCallback((id: string, place: ChatAnnotationPlace | null) => {
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        if (!note) return;
        writeChatAnnotationsRef.current(chatAnnotationsRef.current.map((item) => {
            if (item.id !== id) return item;
            if (!place) {
                const { place: _place, ...rest } = item;
                return rest;
            }
            return { ...item, place };
        }), note.shared !== true);
    }, []);

    const sizeChatAnnotation = useCallback((id: string, size: ChatAnnotationSize | null) => {
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        if (!note) return;
        writeChatAnnotationsRef.current(chatAnnotationsRef.current.map((item) => {
            if (item.id !== id) return item;
            if (!size) {
                const { size: _size, ...rest } = item;
                return rest;
            }
            return { ...item, size };
        }), note.shared !== true);
    }, []);

    const toggleChatAnnotation = useCallback((id: string) => {
        setClosedChatAnnotationIds((current) => {
            const next = new Set(current);
            if (next.has(id)) next.delete(id);
            else next.add(id);
            return next;
        });
    }, []);

    const openChatAnnotationMenu = useCallback((event: React.MouseEvent, id: string) => {
        event.preventDefault();
        event.stopPropagation();
        const note = chatAnnotationsRef.current.find((item) => item.id === id);
        if (!note || note.shared) {
            setChatMenu(null);
            return;
        }
        setChatMenu({ x: event.clientX, y: event.clientY, slices: [], hit: -1, selected: note.text, annotationId: id });
    }, []);

    const paintChatMarks = (color: ChatMarkColor, style?: ChatMarkStyle) => {
        const menu = chatMenuRef.current;
        if (!menu || menu.slices.length === 0) return;
        // A new colour replaces whatever covered the same range, so repeated
        // painting never stacks two colours on one phrase.
        const painted: ChatMark[] = menu.slices.map((slice) => {
            // One mark is one quote: a longer range is cut to the text the
            // store keeps, so the painted range and the re-anchor agree.
            const text = slice.text.slice(0, CHAT_MARK_TEXT_MAX);
            return style
                ? { message: slice.message, color, start: slice.start, end: slice.start + text.length, text, style }
                : { message: slice.message, color, start: slice.start, end: slice.start + text.length, text };
        });
        const overlaps = (mark: ChatMark, slice: ChatMark) => mark.message === slice.message && mark.start < slice.end && mark.end > slice.start;
        const kept = chatMarksRef.current.filter((mark) => !painted.some((slice) => overlaps(mark, slice)));
        commitChatMarks([...kept, ...painted]);
        window.getSelection()?.removeAllRanges();
    };

    const clearChatMarkHit = () => {
        const menu = chatMenuRef.current;
        if (!menu || menu.hit < 0) return;
        commitChatMarks(chatMarksRef.current.filter((_mark, index) => index !== menu.hit));
    };

    const copyChatSelection = () => {
        const menu = chatMenuRef.current;
        const text = (menu?.selected || menu?.slices.map((slice) => slice.text).join("\n") || "").trim();
        setChatMenu(null);
        if (text) void copyTextToClipboard(text);
    };

    // The answer is rendered Markdown, so a right-click is ours only when there
    // is a selection inside a message or an existing highlight under the
    // pointer. Anything else keeps the browser's own menu.
    const onChatContextMenu = (event: React.MouseEvent) => {
        const root = outputContainerRef.current;
        if (!root) return;
        const card = (event.target as HTMLElement | null)?.closest?.("[data-chat-annotation-id]");
        if (card && root.contains(card)) {
            // A right-click in the open editor belongs to the browser, so a
            // reader can paste. The card menu stays on the rest of the card.
            const target = event.target as HTMLElement | null;
            if (target?.closest?.("textarea")) return;
            event.preventDefault();
            const id = card.getAttribute("data-chat-annotation-id") || "";
            const note = chatAnnotationsRef.current.find((item) => item.id === id);
            if (!note || note.shared) {
                setChatMenu(null);
                return;
            }
            setChatMenu({ x: event.clientX, y: event.clientY, slices: [], hit: -1, selected: note.text, annotationId: id });
            return;
        }
        let slices: ChatSelectionSlice[] = [];
        let selected = "";
        const selection = window.getSelection();
        if (selection && !selection.isCollapsed && selection.rangeCount > 0) {
            const range = selection.getRangeAt(0);
            if (root.contains(range.commonAncestorContainer)) {
                slices = chatSelectionSlices(root, range);
                selected = selection.toString();
            }
        }
        let hit = -1;
        if (slices.length === 0 && typeof document.caretRangeFromPoint === "function") {
            const caret = document.caretRangeFromPoint(event.clientX, event.clientY);
            const messageRoot = chatMessageRoot(event.target as HTMLElement | null);
            const message = chatMessageIndexAt(event.target as HTMLElement | null);
            if (caret && messageRoot && message >= 0 && root.contains(caret.startContainer)) {
                const spans = chatTextSpans(messageRoot);
                const offset = chatOffsetForPoint(spans, caret.startContainer, caret.startOffset, "start");
                hit = chatMarkAtOffset(spans, chatMarksRef.current, message, offset);
            }
        }
        if (slices.length === 0 && hit < 0) {
            setChatMenu(null);
            return;
        }
        event.preventDefault();
        setChatMenu({ x: event.clientX, y: event.clientY, slices, hit, selected, annotationId: "" });
    };
    const seenEditor = useRef(activeTab?.content ?? "");
    const editorValueChanged = seenEditor.current !== (activeTab?.content ?? "");
    seenEditor.current = activeTab?.content ?? "";
    // Follow reuses the assistant transcript's hardened scroller: the old
    // version latched off permanently on long answers, because it read the
    // distance to the bottom inside the async scroll event, where a delay
    // between content growth and the pin looks like "the reader left".
    const companionMessages = useMemo(() => {
        const base = activeTab?.messages ?? NO_COMPANION_MESSAGES;
        if (discussionReplies.length === 0) return base;
        const known = new Set(base.map((message) => message.id));
        const extra = discussionReplies.filter((message) => !known.has(message.id));
        return extra.length === 0 ? base : [...base, ...extra];
    }, [activeTab?.messages, discussionReplies]);
    const { handleScroll, handleUserScrollIntent, outputContainerRef, outputEndRef, scrollToBottom } = useAssistantOutputScroll({
        activityKey: active,
        conversationKey: active,
        hasConversation: companionMessages.length > 0,
        messages: companionMessages,
        ready: true,
    });
    // One scroller serves every file, so its scrollTop survives a tab switch.
    // A selected file always opens on its newest message, even when the follow
    // latch was left off in the previous file's transcript.
    const prevActivePathRef = useRef(active);
    useEffect(() => {
        if (prevActivePathRef.current === active) return;
        prevActivePathRef.current = active;
        scrollToBottom("auto", true, 1);
    }, [active, scrollToBottom]);
    const isWebTab = activeTab?.kind === "web";
    // The note records the player on screen. This commit is the moment that
    // player changes, before the replacement is painted. Closing the tab
    // removes it first, and that path discards the note instead.
    const webPlayerPath = isWebTab && activeTab?.frameUrl ? activeTab.path : "";
    const pinnedPlayer = tabs.find((item) => item.kind === "web" && item.frameUrl && item.path === pinnedPlayerPath) ?? null;
    const mountedPlayerPath = pinnedPlayer ? pinnedPlayer.path : webPlayerPath;
    const playerTab = tabs.find((item) => item.kind === "web" && item.frameUrl && item.path === mountedPlayerPath) ?? null;
    const holdPlayer = Boolean(playerTab && playerTab.path !== active);
    useLayoutEffect(() => {
        const shown = mountedPlayerPath;
        if (!shown) return;
        // The Windows flag stays true until an event says otherwise, including
        // after this player is gone. It belongs to the page that entered
        // fullscreen. DOM fullscreen is the element now on screen. A later
        // event can mark this page. This follows the mounted player, so a
        // held recording does not drop the flag before the picture changes.
        const frame = webFrameRef.current;
        const doc = document as Document & { webkitFullscreenElement?: Element | null };
        const fullscreenEl = document.fullscreenElement || doc.webkitFullscreenElement || null;
        domFullRef.current = frame != null && fullscreenEl === frame;
        winFullRef.current = false;
        webFullscreenRef.current = domFullRef.current;
        return () => {
            domFullRef.current = false;
            winFullRef.current = false;
            webFullscreenRef.current = false;
        };
    }, [mountedPlayerPath]);
    const playerURL = playerTab?.frameUrl ?? "";
    useLayoutEffect(() => {
        if (playerHost !== "native") return;
        const slot = webFrameRef.current;
        if (!playerURL || !slot) {
            void FileCompanionPlayerHide();
            return;
        }
        let dead = false;
        const place = () => {
            if (dead) return;
            // A hidden document, or a hide that has not reached the document
            // yet, must not be placed. An empty box unloads the page and
            // stops a YouTube note. The slot is often still full in the
            // moment after the click, so a positive box does not mean the
            // window is shown. Only a show that is waiting for a real slot
            // may place, and only once that slot covers a pixel.
            // The host's shown notice outranks a document that is still
            // hidden. Folding that notice back into the latch here would
            // drop the player until a visibility event that never arrives.
            if (windowHiddenRef.current) {
                if (!windowRevealRef.current) return;
                const waiting = slot.getBoundingClientRect();
                if (waiting.width < 1 || waiting.height < 1) return;
                windowHiddenRef.current = false;
                windowRevealRef.current = false;
            } else if (document.visibilityState === "hidden" && hostWindowShownRef.current !== true) {
                windowHiddenRef.current = true;
                windowRevealRef.current = false;
                return;
            }
            const ratio = window.devicePixelRatio > 0 ? window.devicePixelRatio : 1;
            const box = slot.getBoundingClientRect();
            void FileCompanionPlayerPlace(playerURL, box.left * ratio, box.top * ratio, box.width * ratio, box.height * ratio);
        };
        const onVisibility = () => {
            if (document.visibilityState === "hidden") {
                if (hostWindowShownRef.current === true) return;
                windowHiddenRef.current = true;
                windowRevealRef.current = false;
                return;
            }
            if (hostWindowShownRef.current === false) return;
            if (windowHiddenRef.current) windowRevealRef.current = true;
            place();
        };
        companionShownPlaceRef.current = place;
        place();
        document.addEventListener("visibilitychange", onVisibility);
        const observed = typeof ResizeObserver === "function" ? new ResizeObserver(place) : null;
        observed?.observe(slot);
        window.addEventListener("resize", place);
        return () => {
            dead = true;
            companionShownPlaceRef.current = () => undefined;
            observed?.disconnect();
            window.removeEventListener("resize", place);
            document.removeEventListener("visibilitychange", onVisibility);
        };
    }, [playerHost, playerURL]);
    useLayoutEffect(() => {
        const pinned = pinnedPlayerPath;
        if (!pinned || leaveSentRef.current === pinned) return;
        const tab = tabsRef.current.find((item) => item.kind === "web" && item.frameUrl && item.path === pinned);
        if (!tab) return;
        leaveSentRef.current = pinned;
        const ticket = leaveTicketRef.current + 1;
        leaveTicketRef.current = ticket;
        const epoch = noteEpochRef.current;
        // Fulfillment is the moment Go has retired this player. A rejection
        // leaves the watch live, so the next page must stay unpainted.
        // Retrying spins when the binding is missing. A note that has already
        // returned invalidates this ticket, because capture has finished.
        void FileCompanionWebPlayerLeft(tab.sessionId, epoch).then(() => {
            if (leaveTicketRef.current !== ticket) return;
            leaveSentRef.current = "";
            releasedPlayerRef.current = pinned;
            setPinnedPlayerPath((current) => (current === pinned ? "" : current));
        }, () => undefined);
    }, [pinnedPlayerPath]);
    const kind: FilePreviewKind = activeTab && !isWebTab ? filePreviewKindFromName(activeTab.name) : "text";
    const [convertBusyPaths, setConvertBusyPaths] = useState<ReadonlySet<string>>(() => new Set());
    const convertFlight = useRef(new Set<string>());
    const convertBusyRef = useRef(new Set<string>());
    const settleConvertRef = useRef<(body: ConvertDoneBody) => void>(() => undefined);
    const [scanPaths, setScanPaths] = useState<ReadonlySet<string>>(() => new Set());
    const [scanProbedPaths, setScanProbedPaths] = useState<ReadonlySet<string>>(() => new Set());
    const [convertResults, setConvertResults] = useState<Readonly<Record<string, { pdf: string; message: string }>>>({});
    const [convertProgress, setConvertProgress] = useState<Readonly<Record<string, { done: number; total: number }>>>({});
    // A probe that started before a newer result must not put the old card back.
    const scanEpoch = useRef(0);
    const applyScanProbeRef = useRef<(path: string, result: { scan?: boolean; Scan?: boolean; path?: string; Path?: string }, epoch: number) => void>(() => undefined);
    applyScanProbeRef.current = (path, result, epoch) => {
        if (!path || epoch !== scanEpoch.current) return;
        setScanProbedPaths((current) => {
            if (current.has(path)) return current;
            const next = new Set(current);
            next.add(path);
            return next;
        });
        const scan = Boolean(result.scan ?? result.Scan);
        if (!scan) {
            // This file is not a scan. A card or button remembered from an
            // earlier probe would still offer the previous conversion.
            setScanPaths((current) => {
                if (!current.has(path)) return current;
                const next = new Set(current);
                next.delete(path);
                return next;
            });
            setConvertResults((current) => {
                if (!current[path]) return current;
                const next = { ...current };
                delete next[path];
                return next;
            });
            return;
        }
        setScanPaths((current) => {
            if (current.has(path)) return current;
            const next = new Set(current);
            next.add(path);
            return next;
        });
        const ready = String(result.path ?? result.Path ?? "").trim();
        setConvertResults((current) => {
            const known = current[path];
            if (!ready) {
                if (!known) return current;
                // The cache no longer has a PDF for this source. A remembered
                // path would open a file the scan already dropped.
                const next = { ...current };
                delete next[path];
                return next;
            }
            if (known?.pdf === ready) return current;
            return { ...current, [path]: { pdf: ready, message: "" } };
        });
    };
    useEffect(() => {
        const path = activeTab?.path ?? "";
        if (!path || isWebTab || activeTab?.error || kind !== "pdf") return;
        let cancelled = false;
        const epoch = scanEpoch.current;
        void Promise.resolve(FileCompanionPDFScan(path)).then((result) => {
            if (cancelled || !result) return;
            applyScanProbeRef.current(path, result, epoch);
        }, () => undefined);
        return () => { cancelled = true; };
    }, [activeTab?.path, activeTab?.error, isWebTab, kind]);
    useEffect(() => {
        const onConvert = (payload: unknown) => {
            const body = payload && typeof payload === "object" ? payload as { path?: string; Path?: string; done?: number; Done?: number; total?: number; Total?: number } : null;
            if (!body) return;
            const path = String(body.path ?? body.Path ?? "");
            const done = Number(body.done ?? body.Done ?? 0);
            const total = Number(body.total ?? body.Total ?? 0);
            if (!path || !Number.isFinite(done) || !Number.isFinite(total) || total < 1) return;
            setConvertProgress((current) => ({ ...current, [path]: { done, total } }));
        };
        const offProgress = EventsOn("file-companion:convert-progress", onConvert);
        return () => { offProgress?.(); };
    }, []);
    useEffect(() => {
        const onDone = (payload: unknown) => {
            const body = readConvertDone(payload);
            if (!body) return;
            settleConvertRef.current(body);
        };
        const offDone = EventsOn("file-companion:convert-done", onDone);
        return () => { offDone?.(); };
    }, []);
    // Markdown reads rendered-only in the companion — it is a preview kind, not
    // an editable kind. The content check keeps a file that failed the text
    // sniff on the unsupported notice instead of a blank pane.
    const textEditorKind = kind === "code" || kind === "html";
    const showEditor = Boolean(activeTab && !isWebTab && !activeTab.error && textEditorKind && (activeTab.editable || activeTab.content || activeTab.readOnlyReason));
    const previewToggleKind = kind === "html";
    const showPreview = Boolean(activeTab && !isWebTab && !activeTab.error && (kind === "pptx" || kind === "docx" || kind === "pdf" || kind === "xlsx" || kind === "office" || kind === "image" || kind === "video" || kind === "audio" || kind === "latex" || kind === "text" || (kind === "markdown" && Boolean(activeTab.content)) || (previewToggleKind && showEditor)));
    const emptyFile = Boolean(activeTab && !isWebTab && !activeTab.error && !showEditor && activeTab.size <= 0 && !activeTab.content);
    const renderedPreviewing = Boolean(activeTab && previewToggleKind && activeTab.preview);
    const showSource = showEditor && !renderedPreviewing;
    const showPreviewPane = showPreview && !emptyFile && (!previewToggleKind || renderedPreviewing);
    const unsupported = Boolean(activeTab && !isWebTab && !activeTab.error && !showEditor && !showPreview && !emptyFile);
    // The read-only .txt view replaced the textarea, so its text selection is
    // captured from the document selection while it is inside the annotated
    // page — the 选中的原文 chat excerpt keeps working without an editor.
    useEffect(() => {
        if (kind !== "text") return;
        const onSelect = () => {
            const view = document.querySelector('[data-testid="doc-text-view"]');
            const selection = window.getSelection();
            if (!view || !selection || !selection.anchorNode || !view.contains(selection.anchorNode)) return;
            if (selection.isCollapsed || selection.rangeCount === 0) {
                rememberSelection("", -1);
                return;
            }
            const range = selection.getRangeAt(0);
            if (!view.contains(range.commonAncestorContainer)) return;
            const probe = document.createRange();
            probe.selectNodeContents(view);
            probe.setEnd(range.startContainer, range.startOffset);
            const text = selection.toString();
            if (text) rememberSelection(text, probe.toString().length);
        };
        document.addEventListener("selectionchange", onSelect);
        return () => document.removeEventListener("selectionchange", onSelect);
    }, [kind, activeTab?.path]);
    const cloudDisabled = !activeTab || !activeTab.canExport || activeTab.size > CLOUD_DISABLE_BYTES;
    const [importBusyPath, setImportBusyPath] = useState("");
    const [uploadBusyPath, setUploadBusyPath] = useState("");
    const [uploadedPaths, setUploadedPaths] = useState<ReadonlySet<string>>(() => new Set());
    const [sendingPaths, setSendingPaths] = useState<ReadonlySet<string>>(() => new Set());
    // The lines a reader typed while a turn was running. Each file keeps its
    // own waiting lines, and they go out one per turn.
    const {
        entries: queuedInputs,
        enqueue: enqueueQueuedInput,
        remove: removeQueuedInput,
        updateText: updateQueuedInputText,
        takeHead: takeQueuedHead,
        restoreHead: restoreQueuedHead,
    } = useCompanionInputQueue();
    // Files with a waiting line the reader is rewording. The line stays put:
    // the running turn ending must not send the old words under the keystrokes.
    const [queueEditingPaths, setQueueEditingPaths] = useState<ReadonlySet<string>>(() => new Set());
    const setQueueEditingPath = useCallback((path: string, editing: boolean) => {
        setQueueEditingPaths((prev) => {
            if (prev.has(path) === editing) return prev;
            const next = new Set(prev);
            if (editing) next.add(path);
            else next.delete(path);
            return next;
        });
    }, []);
    // A file whose queued line was refused stops draining until the world
    // changes again, so a refused line cannot spin the drain loop.
    const drainPausedRef = useRef(new Set<string>());
    // The file whose queued line is on its way out. One turn at a time.
    const drainBusyRef = useRef(new Set<string>());
    // Files with a 插话 RPC in flight. The drain must not race the verdict:
    // a turn ending between the click and the reply would otherwise take the
    // head (the injecting line) and re-send it as a new turn beside the steer
    // the backend already accepted. Bumped when a verdict lands so a rejected
    // injection resumes the drain instead of stranding the queue.
    const injectingPathsRef = useRef(new Set<string>());
    const [queueInjectEpoch, setQueueInjectEpoch] = useState(0);
    // The latest send, so the drain never calls a stale one.
    const sendRef = useRef<((options?: { text?: string; path?: string; fromQueue?: boolean; selection?: string; selectionStart?: number }) => Promise<boolean>) | null>(null);
    const [paperBusyPaths, setPaperBusyPaths] = useState<ReadonlySet<string>>(() => new Set());
    const paperBusyPathsRef = useRef<ReadonlySet<string>>(paperBusyPaths);
    const [noteBusyPaths, setNoteBusyPaths] = useState<ReadonlySet<string>>(() => new Set());
    // 打开 and the three tool menus each hang a panel under the bar. One open panel is enough.
    useEffect(() => {
        if (openMenu) setToolMenu("");
    }, [openMenu]);
    // Switching tabs closes any open tool menu; it belonged to the old tab.
    useEffect(() => {
        setToolMenu("");
    }, [active]);
    const publishNoteBusy = (next: Set<string>) => {
        noteBusyPathsRef.current = next;
        setNoteBusyPaths(next);
        const web = tabsRef.current.find((tab) => tab.kind === "web" && next.has(tab.path));
        noteBusyRef.current = web?.path ?? "";
    };
    const markNoteBusy = (path: string, requestID: string, on: boolean) => {
        const next = new Set(noteBusyPathsRef.current);
        if (on) {
            next.add(path);
            if (requestID) noteRequestPathRef.current.set(requestID, path);
            publishNoteBusy(next);
            return;
        }
        // This attempt is done. A newer attempt on the same file keeps the
        // button on 停止 / 取消. Releasing by path alone would clear that one.
        if (requestID) noteRequestPathRef.current.delete(requestID);
        if (requestID) {
            for (const owner of noteRequestPathRef.current.values()) {
                if (owner === path) return;
            }
        }
        if (!next.delete(path)) return;
        publishNoteBusy(next);
    };
    setNoteBusyRef.current = (requestID: string) => {
        const path = noteRequestPathRef.current.get(requestID);
        if (!path) return;
        markNoteBusy(path, requestID, false);
    };
    const markPaperBusy = (path: string, on: boolean) => {
        if (paperBusyPathsRef.current.has(path) === on) return;
        const next = new Set(paperBusyPathsRef.current);
        if (on) next.add(path);
        else next.delete(path);
        paperBusyPathsRef.current = next;
        setPaperBusyPaths(next);
    };
    const markSending = (path: string, on: boolean) => {
        if (sendingPathsRef.current.has(path) === on) return;
        const next = new Set(sendingPathsRef.current);
        if (on) next.add(path);
        else next.delete(path);
        sendingPathsRef.current = next;
        setSendingPaths(next);
    };
    const beginSending = (path: string, requestID: string) => {
        sendingOwnerRef.current.set(path, requestID);
        latestRequestRef.current.set(path, requestID);
        markSending(path, true);
        // A new turn is a new intent. The file may drain its waiting lines.
        drainPausedRef.current.delete(path);
    };
    // An older turn must not clear a question the reader already sent.
    const endSending = (path: string, requestID: string) => {
        const owner = sendingOwnerRef.current.get(path);
        if (requestID && owner && owner !== requestID) return;
        if (!requestID || owner === requestID) sendingOwnerRef.current.delete(path);
        markSending(path, false);
    };
    const beginPaper = (path: string, requestID: string) => {
        paperOwnerRef.current.set(path, requestID);
        markPaperBusy(path, true);
    };
    const endPaper = (path: string, requestID: string) => {
        const owner = paperOwnerRef.current.get(path);
        if (requestID && owner && owner !== requestID) return;
        if (!requestID || owner === requestID) paperOwnerRef.current.delete(path);
        markPaperBusy(path, false);
    };
    const tabIsSending = (path: string) => sendingPathsRef.current.has(path);
    const otherWebNoteRunning = (path: string) => {
        for (const busy of noteBusyPathsRef.current) {
            if (busy === path) continue;
            const tab = tabsRef.current.find((item) => item.path === busy);
            if (tab?.kind === "web") return true;
        }
        return false;
    };
    const [chatExportBusyPaths, setChatExportBusyPaths] = useState<ReadonlySet<string>>(() => new Set());
    const [projectExportBusyPath, setProjectExportBusyPath] = useState("");
    const [chatWidth, setChatWidth] = useState(360);
    const chatWidthRef = useRef(chatWidth);
    chatWidthRef.current = chatWidth;
    const splitRef = useRef<HTMLDivElement>(null);
    const chatSectionRef = useRef<HTMLElement>(null);
    const splitDrag = useRef<{ x: number; width: number; splitWidth: number; pendingWidth: number } | null>(null);
    const { showToast } = useToast();
    const showChatError = useCallback((sentence: string) => showToast(sentence, "error", 6000), [showToast]);
    const exportFlight = useRef(new Set<string>());
    const importBusy = Boolean(activeTab && importBusyPath === activeTab.path);
    const uploadBusy = Boolean(activeTab && uploadBusyPath === activeTab.path);
    const uploaded = Boolean(activeTab && uploadedPaths.has(activeTab.path));
    // The button follows the file on screen. Another file's agent does not
    // mark this one 处理中, and a click here starts this file's own turn.
    const sendBusy = Boolean(activeTab && (sendingPaths.has(activeTab.path) || activeTab.status.trim()));
    // The same button stays 「处理中」 and stops this file's turn. The draft
    // stays. The note button is left on 停止 until that turn's finally, so a
    // second note cannot start while this one is still writing.
    const cancelGeneration = () => {
        const tab = tabsRef.current.find((item) => item.path === activeRef.current);
        if (!tab) return;
        const path = tab.path;
        const requestID = sendingOwnerRef.current.get(path) || latestRequestRef.current.get(path) || "";
        const busy = sendingPathsRef.current.has(path) || tab.status.trim() !== "";
        if (!busy && !requestID) return;
        if (requestID) rememberCompanionRequestId(cancelledRequestsRef.current, requestID);
        // 停止 stops the pipeline. A waiting line waits for the next turn the
        // reader starts instead of starting one behind their back.
        drainPausedRef.current.add(path);
        endSending(path, requestID);
        endPaper(path, requestID);
        setTabs((current) => current.map((item) => item.path === path ? { ...item, status: "" } : item));
        const call = tab.kind === "web"
            ? CancelFileCompanionWebGeneration(tab.sessionId, requestID)
            : CancelFileCompanionGeneration(path, requestID);
        void Promise.resolve(call).catch(() => undefined);
    };
    const paperBusy = Boolean(activeTab && paperBusyPaths.has(activeTab.path));
    const convertBusy = Boolean(activeTab && convertBusyPaths.has(activeTab.path));
    const showConvert = Boolean(activeTab && !isWebTab && kind === "pdf" && !activeTab.error && scanPaths.has(activeTab.path));
    const convertCard = activeTab ? convertResults[activeTab.path] : undefined;
    const convertTitle = convertBusy && activeTab && convertProgress[activeTab.path]
        ? companionFill(uiLang, "已处理 ${done}/${total} 页", { done: convertProgress[activeTab.path].done, total: convertProgress[activeTab.path].total })
        : cs("保留扫描版式，生成可以选中和搜索的 PDF");
    const showDocMenus = Boolean(activeTab && !isWebTab && kind !== "video" && kind !== "audio");
    const pdfDocument = Boolean(activeTab && !isWebTab && kind === "pdf" && !activeTab.error);
    const pdfScanProbed = Boolean(activeTab && scanProbedPaths.has(activeTab.path));
    const snippetSelection = !activeTab || isWebTab || kind === "video" || kind === "audio"
        ? ""
        : kind === "pdf"
            ? (pdfSelection && pdfSelection.path === activeTab.path ? pdfSelection.text.trim() : "")
            : (activeTab.selection ?? "").trim();
    const latestPaperPath = useMemo(() => {
        if (!activeTab) return "";
        for (let i = activeTab.messages.length - 1; i >= 0; i -= 1) {
            const item = activeTab.messages[i];
            if (item.role === "assistant" && item.resultPath) return item.resultPath;
        }
        return "";
    }, [activeTab]);
    const openSnippetDialog = (text: string, page?: number) => {
        if (!text.trim()) return;
        if (page && page > 0) setPdfSelection({ path: activeRef.current, text, page });
        setSnippetDraft({ text, page });
    };
    const runToolMenuAction = (action: () => void) => {
        setToolMenu("");
        action();
    };
    const noteBusy = Boolean(activeTab && noteBusyPaths.has(activeTab.path));
    const chatExportBusy = Boolean(activeTab && chatExportBusyPaths.has(activeTab.path));
    const projectExportBusy = Boolean(activeTab && projectExportBusyPath === activeTab.path);
    // Computed on demand, not at render time: whether a turn is still arriving
    // depends on which files are still sending. Reading it later
    // than the buttons would let a reply that finished streaming into the
    // transcript be judged still-writing, or the reverse.
    const buildChatTurns = useCallback(async (): Promise<CompanionChatExport> => {
        if (!activeTab) return EMPTY_CHAT_EXPORT;
        return companionChatExportTurns(
            companionMessages,
            Boolean(activeTab.status) || sendingPaths.has(activeTab.path),
            lightTheme,
        );
    }, [activeTab, companionMessages, sendingPaths]);
    const activeTabBusyForExport = Boolean(activeTab && (Boolean(activeTab.status) || sendingPaths.has(activeTab.path)));
    const hasChatHistory = useMemo(
        () => Boolean(activeTab && companionMessages.some((message) => message.text.trim() !== "")),
        [activeTab, companionMessages],
    );
    const chatExportable = useMemo(
        () => Boolean(activeTab && companionChatHasExportableTurn(companionMessages, activeTabBusyForExport)),
        [activeTab, companionMessages, activeTabBusyForExport],
    );
    const canExportChat = chatExportable && !chatExportBusy;
    const resizeChat = (next: number) => {
        setChatWidth(clampCompanionChatWidth(next, splitRef.current?.clientWidth ?? 0));
    };
    const onSplitPointerDown = (event: React.PointerEvent<HTMLDivElement>) => {
        if (event.button !== 0) return;
        event.preventDefault();
        const splitWidth = splitRef.current?.clientWidth ?? 0;
        splitDrag.current = { x: event.clientX, width: chatWidthRef.current, splitWidth, pendingWidth: chatWidthRef.current };
        event.currentTarget.setAttribute("aria-valuemax", String(clampCompanionChatWidth(Number.MAX_SAFE_INTEGER, splitWidth)));
        event.currentTarget.setPointerCapture?.(event.pointerId);
    };
    const onSplitPointerMove = (event: React.PointerEvent<HTMLDivElement>) => {
        const drag = splitDrag.current;
        if (!drag) return;
        const next = clampCompanionChatWidth(drag.width - (event.clientX - drag.x), drag.splitWidth);
        if (next === drag.pendingWidth) return;
        drag.pendingWidth = next;
        chatWidthRef.current = next;
        if (chatSectionRef.current) {
            chatSectionRef.current.style.width = `${next}px`;
        }
        event.currentTarget.setAttribute("aria-valuenow", String(next));
    };
    const onSplitPointerEnd = (event: React.PointerEvent<HTMLDivElement>) => {
        const drag = splitDrag.current;
        splitDrag.current = null;
        if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture(event.pointerId);
        if (drag) {
            setChatWidth((prev) => (prev === drag.pendingWidth ? prev : drag.pendingWidth));
        }
    };

    const runExport = async (kind: "import" | "upload") => {
        if (!activeTab) return;
        const path = activeTab.path;
        const flight = `${kind}:${path}`;
        if (exportFlight.current.has(flight)) return;
        exportFlight.current.add(flight);
        if (kind === "import") setImportBusyPath(path);
        else setUploadBusyPath(path);
        try {
            if (kind === "import") {
                const result = await FileCompanionImportKnowledge(path);
                const notice = knowledgeResultText(result);
                showToast(notice.text, notice.ok ? "success" : "error", 6000);
            } else {
                const uploaded = await FileCompanionUploadCloud(path);
                const held = uploaded?.duplicate_of_title || uploaded?.title || "";
                setUploadedPaths((current) => {
                    if (current.has(path)) return current;
                    const next = new Set(current);
                    next.add(path);
                    return next;
                });
                showToast(
                    uploaded?.duplicate
                        ? companionCloudDuplicate(held)
                        : cs("已上传到云盘，手机端「文档」可打开"),
                    "success",
                    6000,
                );
            }
        } catch (err) {
            showToast(exportErrorText(err), "error", 6000);
        } finally {
            exportFlight.current.delete(flight);
            if (kind === "import") setImportBusyPath((current) => current === path ? "" : current);
            else setUploadBusyPath((current) => current === path ? "" : current);
        }
    };

    // File, cloud, and LaTeX share one flight per document. The button is
    // marked busy before figures and diagrams are inlined, so a second choice
    // cannot start while the first is still preparing the transcript. The
    // tab is the one that was clicked: a switch during the await keeps this
    // export on that document.
    const beginChatExport = (path: string) => {
        const flight = `chat:${path}`;
        if (exportFlight.current.has(flight)) return false;
        exportFlight.current.add(flight);
        setChatExportBusyPaths((current) => {
            if (current.has(path)) return current;
            const next = new Set(current);
            next.add(path);
            return next;
        });
        return true;
    };
    const endChatExport = (path: string) => {
        exportFlight.current.delete(`chat:${path}`);
        setChatExportBusyPaths((current) => {
            if (!current.has(path)) return current;
            const next = new Set(current);
            next.delete(path);
            return next;
        });
    };
    const runChatExport = async (work: (tab: CompanionTab, prepared: CompanionChatExport) => Promise<void>) => {
        const tab = activeTab;
        if (!tab) return;
        // Same rule as the button. A paper card or a reply still arriving
        // must not flash 正在导出 before the toast.
        if (!companionChatHasExportableTurn(tab.messages, Boolean(tab.status) || sendingPaths.has(tab.path))) {
            showToast(cs("没有可导出的内容"), "error", 6000);
            return;
        }
        if (!beginChatExport(tab.path)) return;
        try {
            const prepared = await buildChatTurns();
            if (prepared.turns.length === 0) {
                showToast(cs("没有可导出的内容"), "error", 6000);
                return;
            }
            await work(tab, prepared);
        } catch (err) {
            showToast(exportErrorText(err), "error", 6000);
        } finally {
            endChatExport(tab.path);
        }
    };

    const exportChat = () => runChatExport(async (tab, prepared) => {
        const dest = tab.kind === "web"
            ? await FileCompanionExportWebChatPDF(tab.sessionId, prepared.turns)
            : await FileCompanionExportChatPDF(tab.path, prepared.turns);
        // An empty path is the reader cancelling the dialog, not a failure.
        // A saved file is selected in Explorer so the reader can see where it went.
        if (dest) {
            showToast(companionExportNotice(prepared.missingFigures, prepared.missingDiagrams), companionExportNoticeKind(prepared.missingFigures, prepared.missingDiagrams), 6000);
            void ShowItemInFolder(dest).catch(() => undefined);
        }
    });

    const exportChatCloud = () => runChatExport(async (tab, prepared) => {
        const uploaded = tab.kind === "web"
            ? await FileCompanionExportWebChatCloud(tab.sessionId, prepared.turns)
            : await FileCompanionExportChatCloud(tab.path, prepared.turns);
        showToast(
            companionCloudExportNotice(uploaded, prepared.missingFigures, prepared.missingDiagrams),
            companionExportNoticeKind(prepared.missingFigures, prepared.missingDiagrams),
            6000,
        );
    });

    const exportChatTeX = () => runChatExport(async (tab, prepared) => {
        const dest = tab.kind === "web"
            ? await FileCompanionExportWebChatTeX(tab.sessionId, prepared.turns)
            : await FileCompanionExportChatTeX(tab.path, prepared.turns);
        if (dest) {
            showToast(
                companionTeXNotice(prepared.missingFigures, prepared.missingDiagrams),
                companionExportNoticeKind(prepared.missingFigures, prepared.missingDiagrams),
                6000,
            );
        }
    });

    // The zip holds the open file and the reading around it: highlights, notes
    // on the paper, the discussion, and the chat. An empty dialog result is a cancel.
    const exportProject = async () => {
        if (!activeTab || activeTab.kind === "web" || projectExportBusy) return;
        const path = activeTab.path;
        const flight = `project:${path}`;
        if (exportFlight.current.has(flight)) return;
        exportFlight.current.add(flight);
        setProjectExportBusyPath(path);
        try {
            const dest = await FileCompanionExportProject(path, companionProjectExportJSON(path, activeTab.notes));
            if (dest) {
                showToast(cs("已导出项目"), "success", 6000);
                void ShowItemInFolder(dest).catch(() => undefined);
            }
        } catch (err) {
            showToast(exportErrorText(err), "error", 6000);
        } finally {
            exportFlight.current.delete(flight);
            setProjectExportBusyPath((current) => (current === path ? "" : current));
        }
    };

    const bindCompanionRequest = (sessionId: string, requestID: string) => {
        rememberCompanionRequestEpoch(requestEpochRef.current, requestID, chatEpochRef.current.get(sessionId) ?? 0);
    };

    // /clear, /new, and /reset empty this file's chat. They are not questions.
    // A reply that is already on the way is dropped when its events arrive.
    const clearCompanionChat = async (tab: CompanionTab, text: string): Promise<boolean> => {
        setToolMenu("");
        const sessionId = tab.sessionId;
        chatEpochRef.current.set(sessionId, (chatEpochRef.current.get(sessionId) ?? 0) + 1);
        // The answers these highlights belong to are gone, so the marks go too.
        // Keeping them would let one reappear over a future answer that happens
        // to repeat the same wording.
        const clearedMarks = saveChatMarks(tab.path, []);
        const clearedNotes = saveChatAnnotations(tab.path, []);
        if (activeRef.current === tab.path) {
            setChatMarksState({ path: tab.path, marks: clearedMarks });
            setChatAnnotationsState({ path: tab.path, notes: clearedNotes });
        }
        const curDraft = draftsByPathRef.current.get(tab.path) ?? tab.draft;
        if (curDraft.trim() === text) {
            draftsByPathRef.current.set(tab.path, "");
            setDraftEpoch((n) => n + 1);
        }
        setTabs((current) => current.map((item) => {
            if (item.path !== tab.path) return item;
            const draft = item.draft.trim() === text ? "" : item.draft;
            return { ...item, draft, messages: [], status: "" };
        }));
        try {
            if (tab.kind === "web") await ClearFileCompanionWebChat(tab.sessionId);
            else await ClearFileCompanionChat(tab.path);
            // A cleared host transcript is the new state participants should
            // read, so it goes out like a turn does.
            if (tab.kind !== "web") pushShareTranscriptRef.current(tab.path);
        } catch (err) {
            showToast(shownHostError(err, "没能清空聊天"), "error", 6000);
        }
        return true;
    };

    publishShareNoteRef.current = (tabPath, text) => {
        const key = companionSharePathKey(tabPath);
        return AddFileCompanionShareNote(tabPath, text).then((raw) => {
            const posted = companionNotePost(raw);
            const prev = shareByPathRef.current.get(key);
            if (!prev) return true;
            const part = prev.parts.length === 1 ? prev.parts[0] : prev.parts.find((item) => !item.mine);
            if (!part || !companionNotesRevisionWins(part.revision, posted.revision)) return true;
            const revision = Math.max(part.revision, posted.revision);
            if (part.revision === revision && sameShareNotes(part.notes, posted.notes)) return true;
            const stored = shareBindFromParts(prev.parts.map((item) => item.token === part.token ? { ...item, notes: posted.notes, revision } : item));
            shareByPathRef.current.set(key, stored);
            const token = shareBindToken(stored);
            setTabs((current) => current.map((tab) => companionSharePathKey(tab.path) === key ? { ...tab, shareToken: token, shareMine: stored.mine, notes: stored.notes } : tab));
            return true;
        }).catch((err) => {
            showToast(shownHostError(err, "讨论没有同步出去"), "error", 6000);
            return false;
        });
    };
    const reviewShareNote = async (noteID: string, decision: "approve" | "ignore") => {
        if (reviewingNoteRef.current) return;
        const key = companionSharePathKey(activeRef.current);
        const bind = shareByPathRef.current.get(key);
        const part = bind?.parts.find((item) => item.notes.some((note) => note.id === noteID));
        if (!part) return;
        reviewingNoteRef.current = noteID;
        setReviewingNoteID(noteID);
        try {
            const raw = await ReviewFileCompanionShareNote(part.token, noteID, decision);
            const posted = companionNotePost(raw);
            const current = shareByPathRef.current.get(key);
            const target = current?.parts.find((item) => item.token === part.token);
            if (!current || !target || !companionNotesRevisionWins(target.revision, posted.revision)) return;
            const revision = Math.max(target.revision, posted.revision);
            const stored = shareBindFromParts(current.parts.map((item) => item.token === part.token ? { ...item, notes: posted.notes, revision } : item));
            shareByPathRef.current.set(key, stored);
            const token = shareBindToken(stored);
            setTabs((tabsNow) => tabsNow.map((tab) => companionSharePathKey(tab.path) === key ? { ...tab, shareToken: token, shareMine: stored.mine, notes: stored.notes } : tab));
            showToast(decision === "approve" ? cs("已通过，主持人 Agent 会处理这条讨论") : cs("已忽略这条讨论，参与者会看到忽略标记"), "success", 5000);
        } catch (err) {
            showToast(shownHostError(err, "审核没有保存"), "error", 6000);
        } finally {
            reviewingNoteRef.current = "";
            setReviewingNoteID("");
        }
    };
    releaseHeldShareNotesRef.current = () => {
        for (const [key, queued] of [...pendingShareNotesRef.current.entries()]) {
            const held = queued.filter((line) => line.held);
            if (held.length === 0) continue;
            const bind = shareByPathRef.current.get(key);
            // A received share posts these lines as notes. The host seat, and a
            // file the list did not bind, still need the local turn that was held.
            if (bind && !bind.mine) continue;
            const rest = queued.filter((line) => !line.held);
            if (rest.length === 0) pendingShareNotesRef.current.delete(key);
            else pendingShareNotesRef.current.set(key, rest);
            for (const line of held) {
                void SendFileCompanionMessage({
                    path: line.path,
                    text: line.text,
                    request_id: line.requestId || nextCompanionRequestID(),
                }).catch((err) => {
                    showToast(shownHostError(err, "发送失败"), "error", 6000);
                });
            }
        }
    };
    flushPendingShareNotesRef.current = () => {
        for (const [key, queued] of pendingShareNotesRef.current) {
            const bind = shareByPathRef.current.get(key);
            if (!bind) continue;
            pendingShareNotesRef.current.delete(key);
            if (bind.mine || queued.length === 0) {
                const held = queued.filter((line) => line.held);
                if (bind.mine && held.length > 0) pendingShareNotesRef.current.set(key, held);
                continue;
            }
            const lines = queued.slice();
            void (async () => {
                for (const line of lines) {
                    await publishShareNoteRef.current(line.path, line.text);
                }
            })();
            // An older Hub records the note and does not send it back as the
            // host's answer. A line held for the library list still has to
            // answer on this machine, which is what an already-bound share does.
            if (!notesReplyRef.current) {
                for (const line of lines) {
                    if (!line.held) continue;
                    void SendFileCompanionMessage({
                        path: line.path,
                        text: line.text,
                        request_id: line.requestId || nextCompanionRequestID(),
                    }).catch((err) => {
                        showToast(shownHostError(err, "发送失败"), "error", 6000);
                    });
                }
            }
        }
    };

    // A queued line goes out for its own file, even when the reader has
    // moved on to another tab. The text is the line that was queued; the
    // draft in the box belongs to whatever was typed after that.
    const send = async (options?: { text?: string; path?: string; fromQueue?: boolean; selection?: string; selectionStart?: number }): Promise<boolean> => {
        const target = options?.path ? tabsRef.current.find((item) => item.path === options.path) : activeTab;
        if (!target) return false;
        const text = (options?.text ?? draftsByPathRef.current.get(target.path) ?? target.draft).trim();
        if (!text) return false;
        if (isHistoryResetCommandText(text)) return clearCompanionChat(target, text);
        const tabPath = target.path;
        if (tabIsSending(tabPath) || target.status.trim()) return false;
        const sessionId = target.sessionId;
        // A queued line asks about the passage that was selected when it was
        // written. A selection made since then belongs to another question.
        const selection = options?.fromQueue ? (options.selection ?? "") : target.selection;
        const selectionStart = options?.fromQueue ? (options.selectionStart ?? -1) : target.selectionStart;
        const tabIsWeb = target.kind === "web";
        const mediaKind = filePreviewKindFromName(target.name);
        const notePhrase = !tabIsWeb && (mediaKind === "video" || mediaKind === "audio") && (companionVideoNotePhrase(text) || companionNoteAlias(text));
        const webNotePhrase = tabIsWeb && (text === "记笔记" || companionVideoNotePhrase(text) || companionNoteAlias(text));
        // The button and a typed alias share one paper turn. The request id is
        // what hides the model draft and attaches the result card.
        const paperTurn = !tabIsWeb && companionPaperAlias(text);
        // One player. A second web note would record over the one already running.
        if (webNotePhrase && otherWebNoteRunning(tabPath)) return false;
        // The progress button is already 「发送」, and a normal question can go
        // out. This tab's note is still writing, so another note waits.
        if ((notePhrase || webNotePhrase) && noteBusyPathsRef.current.has(tabPath)) return false;
        // A new question always re-arms the follow, even if the reader had
        // scrolled away during the previous answer. A queued line for another
        // file must not yank the tab the reader is looking at.
        if (!options?.path || options.path === activeRef.current) scrollToBottom("auto", true);
        const requestID = nextCompanionRequestID();
        beginSending(tabPath, requestID);
        bindCompanionRequest(sessionId, requestID);
        let accepted = false;
        try {
            if (target.dirty && target.editable && !target.readOnly) {
                const outcome = await saveTab(target, target.loadedHash);
                if (outcome !== "saved") return false;
            }
            const message: ChatMessage = { id: `${requestID}:user`, role: "user", text };
            if (!options?.fromQueue) {
                const curDraft = draftsByPathRef.current.get(tabPath) ?? target.draft;
                if (curDraft.trim() === text) {
                    draftsByPathRef.current.set(tabPath, "");
                    setDraftEpoch((n) => n + 1);
                }
            }
            setTabs((current) => current.map((tab) => {
                if (tab.path !== tabPath) return tab;
                // The captured text is what was sent. A draft typed while the
                // dirty save was in flight is a different line and stays. A
                // queued line never came from the draft, so it stays too.
                const draft = options?.fromQueue ? tab.draft : (tab.draft.trim() === text ? "" : tab.draft);
                return { ...tab, draft, messages: [...tab.messages, message] };
            }));
            accepted = true;
        } finally {
            if (!accepted) {
                endSending(tabPath, requestID);
                drainIntroRef.current();
            }
        }
        // On a received share a question is the discussion. The host's agent
        // answers it and the reply comes back through the shared note list, so
        // this machine does not run a second, private turn. A note command and a
        // paper command are local operations on this reader's copy: each keeps
        // its own turn and is not published as an annotation for the host to
        // answer. A selection travels in the note so the host answers the
        // passage the reader actually asked about.
        const targeted = notePhrase || webNotePhrase || paperTurn;
        const composedNote = selection.trim()
            ? `${text}\n\n选中的原文：\n${selection.trim().slice(0, 800)}${selection.trim().length > 800 ? "…" : ""}`
            : text;
        // The Hub accepts 2000 characters. A long selection must not turn the
        // question into a failed note the host never sees.
        const shareNoteText = composedNote.length > 1900 ? `${composedNote.slice(0, 1900)}…` : composedNote;
        let hostThread = false;
        if (accepted && !tabIsWeb) {
            const key = companionSharePathKey(tabPath);
            const shared = shareByPathRef.current.get(key);
            if (shared) {
                if (!shared.mine) {
                    if (!targeted && notesReplyRef.current) hostThread = true;
                    if (!notePhrase && !paperTurn) {
                        void publishShareNoteRef.current(tabPath, shareNoteText).then((posted) => {
                            if (!posted || !hostThread) return;
                            // The list flag can still be missing. The note just
                            // saved already says pending when the host has to
                            // pass it, which is the fact the toast should use.
                            const saved = shareByPathRef.current.get(key)?.notes ?? [];
                            const waitsForReview = saved.some((note) => !note.host && (note.decision ?? "") !== "");
                            showToast(waitsForReview || notesReview ? cs("已发给主持人审核，通过后由主持人 Agent 回复") : cs("已发给主持人 Agent，回复会作为讨论同步给参与者"), "success", 6000);
                        });
                    }
                }
            } else if (!notePhrase && !paperTurn) {
                const queued = pendingShareNotesRef.current.get(key) ?? [];
                const held = !libraryReadyRef.current && companionInstalledSharePath(tabPath);
                queued.push({ path: tabPath, text: shareNoteText, requestId: requestID, held });
                if (queued.length > pendingShareNoteCap) queued.splice(0, queued.length - pendingShareNoteCap);
                pendingShareNotesRef.current.set(key, queued);
                if (held) hostThread = true;
            }
        }
        // The question is sent once the user bubble is committed. The reply
        // keeps the busy lock, but ↑ must already see this line.
        let captureEpoch = 0;
        if (accepted && (notePhrase || webNotePhrase)) {
            videoNoteRequestIds.current.add(requestID);
            if (webNotePhrase) noteBusyRequestRef.current = requestID;
            markNoteBusy(tabPath, requestID, true);
            if (webNotePhrase) {
                captureEpoch = webCaptureEpochRef.current + 1;
                webCaptureEpochRef.current = captureEpoch;
                noteEpochRef.current = captureEpoch;
            }
        }
        void (async () => {
            try {
                if (hostThread) {
                    // The note is the turn. The host agent answers it and the
                    // reply arrives through the shared note list, for every
                    // reader, not only this one.
                } else if (tabIsWeb) {
                    await SendFileCompanionWebMessage({
                        sessionId,
                        text,
                        requestId: requestID,
                        purpose: webNotePhrase ? "video-note" : "",
                        fullscreen: webFullscreenRef.current,
                        ...(captureEpoch > 0 ? { captureEpoch } : {}),
                        ...webCaptureFields(),
                    });
                } else {
                    if (paperTurn) {
                        paperRequestIds.current.add(requestID);
                        resultLabelsRef.current.set(requestID, { done: cs("已生成论文解读"), pending: cs("正在生成论文解读…") });
                        beginPaper(tabPath, requestID);
                    }
                    await SendFileCompanionMessage({
                        path: tabPath,
                        text,
                        request_id: requestID,
                        ...(paperTurn
                            ? { purpose: "paper" }
                            : {
                                selection,
                                ...(notePhrase ? { purpose: "video-note" } : {}),
                                ...(selection && selectionStart >= 0 ? { selection_start: selectionStart } : {}),
                            }),
                    });
                    // The question already went out at the start of the turn. This
                    // push is the finished answer.
                    pushShareTranscriptRef.current(tabPath);
                }
            } catch (err) {
                if (paperTurn) {
                    paperRequestIds.current.delete(requestID);
                    resultLabelsRef.current.delete(requestID);
                }
                if (cancelledRequestsRef.current.has(requestID)) return;
                if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, sessionId, requestID)) return;
                const note = shownHostError(err, "发送失败");
                const assistantID = `${requestID}:assistant`;
                setTabs((current) => current.map((tab) => {
                    if (tab.path !== tabPath) return tab;
                    if (tab.messages.some((item) => item.id === assistantID && item.text.trim() !== "")) return { ...tab, status: "" };
                    return { ...tab, status: "", messages: [...tab.messages, { id: assistantID, role: "assistant", text: note }] };
                }));
            } finally {
                if (paperTurn) resultLabelsRef.current.delete(requestID);
                endSending(tabPath, requestID);
                if (paperTurn) endPaper(tabPath, requestID);
                if (notePhrase || webNotePhrase) {
                    if (noteBusyRequestRef.current === requestID) noteBusyRequestRef.current = "";
                    markNoteBusy(tabPath, requestID, false);
                }
                drainIntroRef.current();
            }
        })();
        return true;
    };

    sendRef.current = send;

    // A line typed while a turn was running waits here and goes out as the
    // next turn of the same file.
    const queueCompanionText = (text: string): boolean => {
        const path = activeRef.current;
        const trimmed = text.trim();
        if (!path || !trimmed) return false;
        const tab = tabsRef.current.find((item) => item.path === path);
        // The passage the reader had selected travels with the line.
        const selection = tab?.selection ?? "";
        const selectionStart = tab?.selectionStart ?? -1;
        const entry = enqueueQueuedInput(path, trimmed, selection ? { selection, selectionStart } : undefined);
        if (!entry) return false;
        // A new line is a new intent. The file may drain again.
        drainPausedRef.current.delete(path);
        return true;
    };
    const dropQueuedInput = (id: string) => {
        const entry = queuedInputs.find((item) => item.id === id);
        if (!entry) return;
        removeQueuedInput(id);
        drainPausedRef.current.delete(entry.path);
    };
    // A reworded waiting line is a new intent: the words changed but the
    // line keeps its place and its passage, and the file may drain again.
    const editQueuedInput = (id: string, text: string): boolean => {
        const entry = queuedInputs.find((item) => item.id === id);
        if (!entry) return false;
        if (!updateQueuedInputText(id, text)) return false;
        drainPausedRef.current.delete(entry.path);
        return true;
    };
    // 插话: attach a waiting line to the turn that is running now, the way the
    // workbench input queue fires a line into the active round. The line stays
    // queued when the running turn already ended, so the normal drain sends it
    // as the next turn instead.
    const injectQueuedInput = (id: string) => {
        const entry = queuedInputs.find((item) => item.id === id);
        if (!entry) return;
        const tab = tabsRef.current.find((item) => item.path === entry.path);
        if (!tab) return;
        if (!sendingPathsRef.current.has(entry.path) && !tab.status.trim()) return;
        // A note turn (生成笔记) runs on the direct note-model pipeline and
        // publishes no agent loop — there is no turn to steer. The line keeps
        // waiting and drains after the note finishes.
        if (noteBusyPathsRef.current.has(entry.path)) return;
        const requestID = sendingOwnerRef.current.get(entry.path) || latestRequestRef.current.get(entry.path) || "";
        if (!requestID) return;
        // Park the whole file until the verdict lands: the drain takes the
        // head, and the head IS this line while the RPC is unresolved.
        injectingPathsRef.current.add(entry.path);
        const selection = (entry.selection ?? "").trim();
        const injection = selection
            ? `${entry.text}\n\n选中的原文：\n${selection.slice(0, 800)}${selection.length > 800 ? "…" : ""}`
            : entry.text;
        void Promise.resolve(InjectFileCompanionGuideReference(tab.sessionId, injection, entry.id, requestID))
            .then((accepted) => {
                if (!accepted) return;
                // /clear bumped the epoch while the RPC was in flight: the
                // steered turn is gone and the wiped transcript must not grow
                // this bubble. Leave the line queued — the drain sends it as
                // the next turn of the fresh conversation instead.
                if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, tab.sessionId, requestID)) return;
                if (!removeQueuedInput(id)) return;
                rememberCompanionRequestId(steeredRequestsRef.current, requestID);
                const message: ChatMessage = { id: `injected-${entry.id}`, role: "user", text: entry.text, injected: true };
                const assistantID = `${requestID}:assistant`;
                setTabs((current) => current.map((item) => {
                    if (item.path !== entry.path) return item;
                    const messages = item.messages.slice();
                    const assistantIndex = messages.findIndex((candidate) => candidate.id === assistantID);
                    if (assistantIndex >= 0) messages.splice(assistantIndex, 0, message);
                    else messages.push(message);
                    return { ...item, messages };
                }));
            })
            .catch(() => undefined)
            .finally(() => {
                injectingPathsRef.current.delete(entry.path);
                // A rejected injection leaves the line queued with the turn
                // already over. The epoch bump re-runs the drain effect, so
                // the queue resumes instead of waiting for the next event.
                setQueueInjectEpoch((n) => n + 1);
            });
    };

    // The queue drains into the next free turn of the same file. This effect
    // runs again whenever a turn ends, so a waiting line goes out on its own.
    useEffect(() => {
        if (queuedInputs.length === 0) return;
        for (const entry of queuedInputs) {
            const path = entry.path;
            const tab = tabsRef.current.find((item) => item.path === path);
            if (!tab) {
                // The file is gone. A waiting line has nowhere to go. This
                // check comes before the pause: a held line that outlived
                // its file must not wait for a turn that never comes.
                removeQueuedInput(entry.id);
                drainPausedRef.current.delete(path);
                continue;
            }
            if (drainBusyRef.current.has(path)) continue;
            if (drainPausedRef.current.has(path)) continue;
            // A 插话 RPC is unresolved for this file. The head may be the
            // injecting line; taking it now would re-send it beside the steer.
            if (injectingPathsRef.current.has(path)) continue;
            // A line this file's reader is rewording holds the whole file:
            // sending the head now would go out as the old text, and a later
            // line must not jump the edited one.
            if (queueEditingPaths.has(path)) continue;
            // The file is still answering. The line waits for that turn.
            if (sendingPathsRef.current.has(path) || tab.status.trim() !== "") continue;
            const taken = takeQueuedHead(path);
            if (!taken) continue;
            drainBusyRef.current.add(path);
            void (async () => {
                try {
                    const ok = await sendRef.current?.({
                        path,
                        text: taken.text,
                        fromQueue: true,
                        selection: taken.selection,
                        selectionStart: taken.selectionStart,
                    });
                    if (ok === false) {
                        // The turn was refused. The line waits again, and the
                        // file stops draining until something changes.
                        restoreQueuedHead(taken);
                        drainPausedRef.current.add(path);
                    }
                } finally {
                    drainBusyRef.current.delete(path);
                }
            })();
        }
    }, [queuedInputs, tabs, sendingPaths, queueEditingPaths, queueInjectEpoch, enqueueQueuedInput, removeQueuedInput, takeQueuedHead, restoreQueuedHead]);

    // Shared paper/teaching pipeline: one request channel, one busy guard,
    // one error bubble. Only the message text, purpose and labels differ.
    const sendCompanionTask = async (task: { text: string; purpose: string; labels: { done: string; pending: string } }) => {
        if (!activeTab || activeTab.error || tabIsSending(activeTab.path) || activeTab.status.trim()) return;
        const { text, purpose, labels } = task;
        const tabPath = activeTab.path;
        const sessionId = activeTab.sessionId;
        scrollToBottom("auto", true);
        const requestID = nextCompanionRequestID();
        beginSending(tabPath, requestID);
        beginPaper(tabPath, requestID);
        bindCompanionRequest(sessionId, requestID);
        try {
            if (activeTab.dirty && activeTab.editable && !activeTab.readOnly) {
                const outcome = await saveTab(activeTab, activeTab.loadedHash);
                if (outcome !== "saved") return;
            }
            const message: ChatMessage = { id: `${requestID}:user`, role: "user", text };
            setTabs((current) => current.map((tab) => tab.path === tabPath ? { ...tab, messages: [...tab.messages, message] } : tab));
            paperRequestIds.current.add(requestID);
            resultLabelsRef.current.set(requestID, labels);
            try {
                await SendFileCompanionMessage({
                    path: tabPath,
                    text,
                    request_id: requestID,
                    purpose,
                });
            } catch (err) {
                paperRequestIds.current.delete(requestID);
                resultLabelsRef.current.delete(requestID);
                if (cancelledRequestsRef.current.has(requestID)) return;
                if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, sessionId, requestID)) return;
                const note = shownHostError(err, "发送失败");
                const assistantID = `${requestID}:assistant`;
                setTabs((current) => current.map((tab) => {
                    if (tab.path !== tabPath) return tab;
                    if (tab.messages.some((item) => item.id === assistantID && item.text.trim() !== "")) return { ...tab, status: "" };
                    return { ...tab, status: "", messages: [...tab.messages, { id: assistantID, role: "assistant", text: note }] };
                }));
            }
        } finally {
            // The done label stays until the turn event consumes it (the
            // handler deletes it) or the send fails (the catch deletes it).
            // This send can resolve before that event lands — deleting here
            // made the card fall back to the paper label 已生成论文解读 on a
            // 讲义 card.
            endSending(tabPath, requestID);
            endPaper(tabPath, requestID);
            drainIntroRef.current();
        }
    };

    const sendPaper = () => sendCompanionTask({
        text: "论文解读",
        purpose: "paper",
        labels: { done: cs("已生成论文解读"), pending: cs("正在生成论文解读…") },
    });

    const sendTeachingTask = (kind: CompanionTeachingKind, text: string) => sendCompanionTask({
        text,
        purpose: kind,
        labels: kind === "handout"
            ? { done: cs("已生成讲义"), pending: cs("正在生成讲义…") }
            : kind === "quiz-section"
                ? { done: cs("已生成章节测试题"), pending: cs("正在生成章节测试题…") }
                : kind === "quiz-midterm"
                    ? { done: cs("已生成期中测试题"), pending: cs("正在生成期中测试题…") }
                    : { done: cs("已生成期末测试题"), pending: cs("正在生成期末测试题…") },
    });

    const markConvertBusy = (path: string, on: boolean) => {
        if (convertBusyRef.current.has(path) === on) return;
        const next = new Set(convertBusyRef.current);
        if (on) next.add(path);
        else next.delete(path);
        convertBusyRef.current = next;
        setConvertBusyPaths(next);
    };
    const endConvert = (path: string) => {
        markConvertBusy(path, false);
        setConvertProgress((current) => {
            if (!current[path]) return current;
            const next = { ...current };
            delete next[path];
            return next;
        });
    };
    // The click returns as soon as the job starts. This runs when that job
    // emits file-companion:convert-done, including after the reader has
    // switched to another file.
    settleConvertRef.current = (body) => {
        const tell = (text: string, type: "success" | "error") => {
            showToast(withConvertFile(body.path, text), type, 6000);
        };
        if (body.saveFailed) {
            // The selectable PDF exists. The path the reader picked was not written.
            scanEpoch.current += 1;
            tell(body.message || cs("无法保存到该位置"), "error");
            if (body.pdf) {
                setConvertResults((current) => ({
                    ...current,
                    [body.path]: { pdf: body.pdf, message: body.message },
                }));
                void ShowItemInFolder(body.pdf).catch(() => undefined);
            }
            endConvert(body.path);
            return;
        }
        if (!body.scan) {
            // Text layer, or a file that cannot be converted. Either way the
            // remembered card is for a PDF this file no longer owns.
            scanEpoch.current += 1;
            applyScanProbeRef.current(body.path, { scan: false }, scanEpoch.current);
            tell(body.message || (body.ok ? cs("这份 PDF 已有文字层，可以直接选择和搜索。") : cs("没有生成可选中的 PDF")), body.ok ? "success" : "error");
            endConvert(body.path);
            return;
        }
        if (!body.ok || !body.pdf) {
            tell(body.message || cs("没有生成可选中的 PDF"), "error");
            endConvert(body.path);
            // The click may already have dropped a PDF that belonged to other
            // bytes. Ask the probe, which is what the card follows.
            const epoch = scanEpoch.current;
            void Promise.resolve(FileCompanionPDFScan(body.path)).then((result) => {
                if (!result) return;
                applyScanProbeRef.current(body.path, result, epoch);
            }, () => undefined);
            return;
        }
        scanEpoch.current += 1;
        setConvertResults((current) => ({
            ...current,
            [body.path]: { pdf: body.pdf, message: body.message },
        }));
        const toastText = !body.complete || body.pending
            ? (body.message || cs("请再点「转换」继续。"))
            : cs("已按原版式生成新的 PDF，原文件没有改动。");
        tell(toastText, "success");
        // The toast names the source file. Explorer selects the PDF this
        // result names: the path the reader picked when that copy was written.
        void ShowItemInFolder(body.pdf).catch(() => undefined);
        endConvert(body.path);
    };

    const convertScan = async () => {
        if (!activeTab || activeTab.error || isWebTab || kind !== "pdf") return;
        const path = activeTab.path;
        if (convertFlight.current.has(path) || convertBusyRef.current.has(path) || paperBusyPathsRef.current.has(path) || tabIsSending(path)) return;
        convertFlight.current.add(path);
        try {
            const picked = String(await FileCompanionChooseConvertDestination(path) ?? "").trim();
            if (!picked) return;
            markConvertBusy(path, true);
            const result = await FileCompanionConvertScan(path, picked);
            const started = result?.started === true || result?.Started === true;
            if (started) return;
            const busy = result?.busy === true || result?.Busy === true;
            if (busy) {
                showToast(withConvertFile(path, String(result?.message ?? result?.Message ?? "").trim() || cs("正在转换，请稍候。")), "info", 4000);
                return;
            }
            const scan = (result?.scan ?? result?.Scan) !== false;
            settleConvertRef.current({
                path,
                ok: (result?.ok ?? result?.OK) === true,
                scan,
                complete: result?.complete === true || result?.Complete === true,
                pending: result?.pending === true || result?.Pending === true,
                pdf: String(result?.path ?? result?.Path ?? "").trim(),
                message: String(result?.message ?? result?.Message ?? "").trim(),
                saveFailed: result?.save_failed === true || result?.SaveFailed === true,
            });
        } catch (err) {
            showToast(withConvertFile(path, exportErrorText(err)), "error", 6000);
            endConvert(path);
        } finally {
            convertFlight.current.delete(path);
        }
    };

    const sendNote = async () => {
        if (!activeTab || activeTab.error) return;
        if (noteBusy) {
            // The turn that started the note clears noteBusy when it returns.
            // Clearing it here labels the button 生成笔记 while that turn is still writing.
            if (activeTab.kind === "web") await StopFileCompanionWebNote(activeTab.sessionId, noteEpochRef.current);
            else await CancelFileCompanionTurn(activeTab.path);
            return;
        }
        if (tabIsSending(activeTab.path) || activeTab.status.trim()) return;
        const tabPath = activeTab.path;
        const sessionId = activeTab.sessionId;
        const web = activeTab.kind === "web";
        if (web && otherWebNoteRunning(tabPath)) return;
        const label = web ? "记笔记" : "生成笔记";
        const captureEpoch = web ? (webCaptureEpochRef.current + 1) : 0;
        if (web) {
            webCaptureEpochRef.current = captureEpoch;
            noteEpochRef.current = captureEpoch;
        }
        scrollToBottom("auto", true);
        const requestID = nextCompanionRequestID();
        beginSending(tabPath, requestID);
        if (web) noteBusyRequestRef.current = requestID;
        markNoteBusy(tabPath, requestID, true);
        bindCompanionRequest(sessionId, requestID);
        videoNoteRequestIds.current.add(requestID);
        const message: ChatMessage = { id: `${requestID}:user`, role: "user", text: label };
        setTabs((current) => current.map((tab) => tab.path === tabPath ? { ...tab, messages: [...tab.messages, message] } : tab));
        try {
            if (web) {
                await SendFileCompanionWebMessage({
                    sessionId,
                    text: label,
                    requestId: requestID,
                    purpose: "video-note",
                    fullscreen: webFullscreenRef.current,
                    captureEpoch,
                    ...webCaptureFields(),
                });
            } else {
                await SendFileCompanionMessage({
                    path: tabPath,
                    text: label,
                    request_id: requestID,
                    purpose: "video-note",
                });
            }
        } catch (err) {
            videoNoteRequestIds.current.delete(requestID);
            if (cancelledRequestsRef.current.has(requestID)) return;
            if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, sessionId, requestID)) return;
            const note = shownHostError(err, "发送失败");
            const assistantID = `${requestID}:assistant`;
            setTabs((current) => current.map((tab) => {
                if (tab.path !== tabPath) return tab;
                if (tab.messages.some((item) => item.id === assistantID && item.text.trim() !== "")) return { ...tab, status: "" };
                return { ...tab, status: "", messages: [...tab.messages, { id: assistantID, role: "assistant", text: note }] };
            }));
        } finally {
            endSending(tabPath, requestID);
            if (noteBusyRequestRef.current === requestID) noteBusyRequestRef.current = "";
            markNoteBusy(tabPath, requestID, false);
            drainIntroRef.current();
        }
    };

    // Each new empty file asks what it is on its own agent. The question is
    // not typed, so it is not stored in the composer's input history, and it
    // carries no selection. Another file's turn does not hold this one back.
    const startIntro = (tab: CompanionTab): Promise<void> => {
        const tabPath = tab.path;
        const sessionId = tab.sessionId;
        const mediaKind = tab.kind === "web" ? "" : filePreviewKindFromName(tab.name);
        if (mediaKind === "video" || mediaKind === "audio") {
            const sentence = mediaKind === "audio"
                ? "这个音频还没有笔记。点「生成笔记」，或发送「生成笔记」。"
                : "这个视频还没有笔记。点「生成笔记」，或发送「生成笔记」。";
            const requestID = nextCompanionRequestID("intro-local");
            const message: ChatMessage = { id: `${requestID}:assistant`, role: "assistant", text: sentence };
            setTabs((current) => current.map((item) => {
                if (item.path !== tabPath || item.messages.length > 0) return item;
                return { ...item, messages: [message] };
            }));
            return Promise.resolve();
        }
        const text = FILE_COMPANION_INTRO;
        const requestID = nextCompanionRequestID("intro");
        beginSending(tabPath, requestID);
        bindCompanionRequest(sessionId, requestID);
        if (activeRef.current === tabPath) scrollToBottom("auto", true);
        const message: ChatMessage = { id: `${requestID}:user`, role: "user", text };
        setTabs((current) => current.map((item) => {
            if (item.path !== tabPath || item.messages.length > 0) return item;
            return { ...item, messages: [message] };
        }));
        return (async () => {
            try {
                await SendFileCompanionMessage({ path: tabPath, text, request_id: requestID });
            } catch (err) {
                if (cancelledRequestsRef.current.has(requestID)) return;
                if (!companionEventCurrent(chatEpochRef.current, requestEpochRef.current, sessionId, requestID)) return;
                const note = shownHostError(err, "发送失败");
                const assistantID = `${requestID}:assistant`;
                setTabs((current) => current.map((item) => {
                    if (item.path !== tabPath) return item;
                    if (item.messages.some((entry) => entry.id === assistantID && entry.text.trim() !== "")) return { ...item, status: "" };
                    return { ...item, status: "", messages: [...item.messages, { id: assistantID, role: "assistant", text: note }] };
                }));
            } finally {
                endSending(tabPath, requestID);
            }
        })();
    };

    const drainIntro = () => {
        const queued = introQueueRef.current;
        if (queued.length === 0) return;
        const stay: string[] = [];
        const start: CompanionTab[] = [];
        for (const path of queued) {
            const tab = tabsRef.current.find((item) => item.path === path);
            if (!tab || tab.error || tab.messages.length > 0) continue;
            if (tabIsSending(path) || tab.status.trim()) {
                stay.push(path);
                continue;
            }
            start.push(tab);
        }
        introQueueRef.current = stay;
        for (const tab of start) {
            void startIntro(tab).finally(() => {
                drainIntroRef.current();
            });
        }
    };
    drainIntroRef.current = drainIntro;

    useEffect(() => {
        drainIntroRef.current();
    }, [tabs, sendingPaths]);

    const chooseFiles = async () => {
        if (choosingRef.current) return;
        choosingRef.current = true;
        setChooseBusy(true);
        try {
            const paths = await ChooseFileCompanionFiles();
            for (const path of paths ?? []) {
                await openPath(path, false, false, 0, true);
            }
        } catch {
            // The empty window and the 打开文件 tab stay usable.
        } finally {
            choosingRef.current = false;
            setChooseBusy(false);
        }
    };
    chooseFilesRef.current = chooseFiles;

    // Closing the panel while focus sits inside it would drop focus to <body>
    // and restart the tab order at the top of the document (WCAG 2.4.3).
    // Keyboard closes hand focus back to the trigger. Pointer closes must
    // not: the browser moves focus as mousedown's default action, i.e. after
    // this handler runs, so "focus is still inside" cannot distinguish an
    // outside click from a keyboard close — guessing would steal focus from
    // wherever the user just clicked.
    const closeOpenMenu = useCallback((restoreFocus: boolean) => {
        setOpenMenu(false);
        if (restoreFocus) {
            chooseButtonRef.current?.focus();
        }
    }, []);

    // Only the success path asks where focus actually is: a download can take
    // long enough for the user to click into the document, and focus must not
    // be yanked back from there.
    const focusInsideOpenMenu = useCallback(() => {
        const node = openWrapRef.current;
        return !!node && document.activeElement instanceof Node && node.contains(document.activeElement);
    }, []);

    // The menu closes on any click or focus move outside it, and on Escape, so
    // it never floats over the document it belongs to. A download in flight
    // pins it open: closing it would drop the failure message into an
    // unmounted panel and leave the user with no reason for the silence.
    useEffect(() => {
        if (!openMenu) return;
        if (!arxivSearchRef.current) arxivInputRef.current?.focus();
        const onPointerDown = (event: MouseEvent) => {
            if (arxivBusyRef.current || sharePasswordRef.current || arxivSearchRef.current) return;
            const node = openWrapRef.current;
            if (node && event.target instanceof Node && node.contains(event.target)) return;
            closeOpenMenu(false);
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== "Escape" || arxivBusyRef.current || sharePasswordRef.current || arxivSearchRef.current) return;
            closeOpenMenu(true);
        };
        document.addEventListener("mousedown", onPointerDown);
        document.addEventListener("keydown", onKeyDown);
        return () => {
            document.removeEventListener("mousedown", onPointerDown);
            document.removeEventListener("keydown", onKeyDown);
        };
    }, [openMenu, closeOpenMenu]);

    // The tool menus close on Escape or a pointer outside the cluster. The
    // PDF iframe never delivers a click to the document, so the scrim under
    // the bar is the close for that page.
    useEffect(() => {
        if (!toolMenu) return;
        const onPointerDown = (event: MouseEvent) => {
            const node = toolMenuRef.current;
            if (node && event.target instanceof Node && node.contains(event.target)) return;
            setToolMenu("");
        };
        const onKeyDown = (event: KeyboardEvent) => {
            if (event.key !== "Escape") return;
            event.preventDefault();
            event.stopPropagation();
            setToolMenu("");
        };
        document.addEventListener("mousedown", onPointerDown);
        document.addEventListener("keydown", onKeyDown);
        return () => {
            document.removeEventListener("mousedown", onPointerDown);
            document.removeEventListener("keydown", onKeyDown);
        };
    }, [toolMenu]);

    const clearSharePassword = () => {
        setSharePasswordLink("");
        setSharePasswordValue("");
        setSharePasswordError("");
        setSharePasswordVisible(false);
    };
    // Assigned during render so the Escape capture listener, which is bound
    // once per open, still calls the latest closer and can return focus to
    // the URL box. The menu stays up; only this box goes away.
    closeSharePasswordRef.current = () => {
        if (arxivBusyRef.current) return;
        clearSharePassword();
        arxivInputRef.current?.focus();
    };
    const closeSharePassword = () => closeSharePasswordRef.current();

    const importCompanionShare = async (link: string, password: string) => {
        if (arxivBusyRef.current) return;
        arxivBusyRef.current = true;
        setArxivBusy(true);
        setArxivMessage("");
        try {
            const raw = await ImportFileCompanionShare(link, password) as Record<string, unknown>;
            const path = String(raw?.path || raw?.Path || "").trim();
            const highlights = String(raw?.highlights || raw?.Highlights || "");
            const chatMarks = String(raw?.chatMarks || raw?.ChatMarks || "");
            const chatAnnotationsRaw = raw?.chatAnnotations ?? raw?.ChatAnnotations;
            const chatAnnotations = typeof chatAnnotationsRaw === "string" ? chatAnnotationsRaw : "";
            const annotations = String(raw?.annotations || raw?.Annotations || "");
            const drawings = String(raw?.drawings || raw?.Drawings || "");
            const bookmarks = String(raw?.bookmarks || raw?.Bookmarks || "");
            const has = (name: string) => Object.prototype.hasOwnProperty.call(raw, name) || Object.prototype.hasOwnProperty.call(raw, name[0].toUpperCase() + name.slice(1));
            if (!path) {
                const failure = cs("导入失败：没有拿到文件");
                if (sharePasswordRef.current) setSharePasswordError(failure);
                else setArxivMessage(failure);
                return;
            }
            if (highlights || has("chatMarks") || has("chatAnnotations") || has("annotations") || has("drawings") || has("bookmarks")) {
                applyShareUpdateRef.current({
                    path,
                    highlights,
                    chatMarks,
                    chatMarksKnown: has("chatMarks"),
                    chatAnnotations,
                    chatAnnotationsKnown: has("chatAnnotations"),
                    annotations,
                    annotationsKnown: has("annotations"),
                    drawings,
                    drawingsKnown: has("drawings"),
                    bookmarks,
                    bookmarksKnown: has("bookmarks"),
                    messages: [],
                    project: true,
                    replaceMessages: false,
                });
            }
            try {
                await openPath(path, false, false, 0, true);
            } catch {
                // The share is already in the library. A later open failure
                // must not be read as 需要分享密码 or as a failed import.
                clearSharePassword();
                setArxivMessage(cs("文件已导入，但没有打开"));
                showToast(cs("已导入文档库"), "success", 6000);
                return;
            }
            showToast(cs("已导入文档库"), "success", 6000);
            setArxivInput("");
            clearSharePassword();
            closeOpenMenu(focusInsideOpenMenu());
        } catch (err) {
            const sentence = bindingErrorText(err);
            if (sentence.includes("需要分享密码")) {
                setSharePasswordLink(link);
                setSharePasswordError(password ? cs(sentence) : "");
                if (!password) setSharePasswordValue("");
                return;
            }
            const shown = cs(sentence) || cs("导入失败");
            if (sharePasswordRef.current) {
                setSharePasswordError(shown);
                return;
            }
            setArxivMessage(shown);
        } finally {
            arxivBusyRef.current = false;
            setArxivBusy(false);
        }
    };

    const submitSharePassword = () => {
        const link = sharePasswordRef.current;
        const secret = sharePasswordValue.trim();
        if (!link || arxivBusyRef.current) return;
        if (!secret) {
            setSharePasswordError(cs("请输入分享密码"));
            sharePasswordInputRef.current?.focus();
            return;
        }
        void importCompanionShare(link, secret);
    };

    const openReference = async () => {
        const value = arxivInput.trim();
        // The password box is modal. Enter on the URL field behind it must
        // not start a second import with an empty password.
        if (arxivBusyRef.current || sharePasswordRef.current) return;
        // Enter reaches here even when 确定 is disabled, so an empty box must
        // say so instead of doing nothing at all.
        if (!value) {
            setArxivMessage(cs("请填写论文、文件、页面或分享链接"));
            return;
        }
        if (looksLikeCompanionShare(value)) {
            await importCompanionShare(value, "");
            return;
        }
        const arxiv = looksLikeArxivReference(value);
        const remoteFile = !arxiv && looksLikeDirectFileURL(value);
        arxivBusyRef.current = true;
        setArxivBusy(true);
        setArxivMessage("");
        try {
            if (arxiv || remoteFile) {
                const path = arxiv ? await FileCompanionOpenArxiv(value) : await FileCompanionOpenRemoteFile(value);
                if (!path) {
                    setArxivMessage(cs("下载失败：没有拿到文件路径"));
                    return;
                }
                await openPath(path, false, false, 0, true);
            } else {
                const opened = await FileCompanionOpenWebPage(value) as { kind?: string; url?: string; frameUrl?: string; sessionId?: string; error?: string; Error?: string };
                const frame = String(opened?.frameUrl || opened?.url || "").trim();
                const sessionId = String(opened?.sessionId || "").trim();
                const failure = String(opened?.error || opened?.Error || "").trim();
                if (failure || !frame || !sessionId) {
                    setArxivMessage(cs(failure) || cs("打不开这个页面"));
                    return;
                }
                const host = (() => {
                    try { return new URL(frame).hostname; } catch { return frame; }
                })();
                const next: CompanionTab = {
                    path: frame,
                    name: host || cs("网页"),
                    editable: false,
                    readOnly: true,
                    canExport: false,
                    content: "",
                    loadedHash: "",
                    sessionId,
                    size: 0,
                    modified: 0,
                    error: "",
                    draft: "",
                    selection: "",
                    selectionStart: -1,
                    messages: [],
                    readOnlyReason: "",
                    status: "",
                    dirty: false,
                    conflict: false,
                    diskHash: "",
                    confirmOverwrite: false,
                    previewEpoch: 0,
                    saveError: "",
                    preview: false,
                    kind: "web",
                    frameUrl: frame,
                };
                const existing = tabsRef.current.find((tab) => tab.kind === "web" && (tab.frameUrl === frame || tab.sessionId === sessionId));
                if (!existing) {
                    tabCommittedRef.current = true;
                    setTabs((current) => [...current, next]);
                }
                setActive(existing?.path || frame);
            }
            setArxivInput("");
            closeOpenMenu(focusInsideOpenMenu());
        } catch (err) {
            setArxivMessage(cs(bindingErrorText(err)) || (arxiv || remoteFile ? cs("下载失败") : cs("打开失败")));
        } finally {
            arxivBusyRef.current = false;
            setArxivBusy(false);
        }
    };

    const dismissArxivSearch = () => {
        arxivSearchGenRef.current += 1;
        arxivSearchBusyRef.current = false;
        setArxivSearchOpen(false);
        setArxivSearchBusy(false);
        setArxivOpeningId("");
    };
    const focusInsideArxivSearch = () => {
        const node = arxivSearchDialogRef.current;
        return !!node && document.activeElement instanceof Node && node.contains(document.activeElement);
    };
    // Assigned during render so the Escape capture listener calls the latest
    // closer. A download in flight keeps the list up: closing it would hide
    // the failure the same way closing the open menu would.
    closeArxivSearchRef.current = () => {
        if (arxivBusyRef.current) return;
        dismissArxivSearch();
        arxivSearchButtonRef.current?.focus();
    };
    const closeArxivSearch = () => closeArxivSearchRef.current();

    const openArxivSearch = () => {
        if (arxivBusyRef.current || sharePasswordRef.current) return;
        setArxivSearchQuery(arxivInput.trim());
        setArxivSearchError("");
        setArxivSearchHits([]);
        setArxivSearched(false);
        setArxivSearchFor("");
        setArxivSearchPage(1);
        setArxivSearchTotal(0);
        setArxivSearchGroups([]);
        setArxivSearchInterpreted("");
        setArxivSearchFallback(false);
        setArxivSearchPaging(false);
        setArxivSearchBusy(false);
        arxivSearchBusyRef.current = false;
        setArxivOpeningId("");
        setArxivSearchOpen(true);
    };

    const runArxivSearch = async (page?: number) => {
        if (arxivBusyRef.current || arxivSearchBusyRef.current) return;
        const turning = typeof page === "number" && page >= 1;
        const requested = turning ? page : 1;
        const q = (turning ? arxivSearchFor : arxivSearchQuery).trim();
        if (!q) {
            setArxivSearchError(cs("请描述研究目标或输入关键字"));
            setArxivSearched(false);
            setArxivSearchHits([]);
            setArxivSearchGroups([]);
            setArxivSearchInterpreted("");
            setArxivSearchFallback(false);
            setArxivSearchPage(1);
            setArxivSearchTotal(0);
            return;
        }
        // A page turn belongs to the goal that produced the list. Editing the
        // box must not fetch the next slice of a different sentence.
        if (turning && q !== arxivSearchQuery.trim()) return;
        const gen = ++arxivSearchGenRef.current;
        arxivSearchBusyRef.current = true;
        setArxivSearchBusy(true);
        setArxivSearchPaging(turning);
        setArxivSearchError("");
        if (!turning) {
            setArxivSearchHits([]);
            setArxivSearched(false);
            setArxivSearchGroups([]);
            setArxivSearchInterpreted("");
            setArxivSearchFallback(false);
            setArxivSearchPage(1);
            setArxivSearchTotal(0);
        }
        try {
            // A page turn, including 上一页 back to page 1, must not retry a
            // failed expansion. Only the search button starts a new attempt.
            const raw = await FileCompanionSearchArxiv(q, requested, !turning);
            if (gen !== arxivSearchGenRef.current) return;
            const result = companionArxivPage(raw);
            setArxivSearchHits(result.hits);
            setArxivSearchFor(q);
            setArxivSearched(true);
            setArxivSearchPage(result.page || requested);
            setArxivSearchPageSize(result.pageSize);
            setArxivSearchTotal(result.total);
            setArxivSearchGroups(result.groups);
            setArxivSearchInterpreted(result.interpreted);
            setArxivSearchFallback(result.fallback);
        } catch (err) {
            if (gen !== arxivSearchGenRef.current) return;
            setArxivSearchError(cs(bindingErrorText(err)) || cs("搜索失败"));
            if (!turning) {
                setArxivSearched(false);
                setArxivSearchHits([]);
            }
        } finally {
            if (gen === arxivSearchGenRef.current) {
                arxivSearchBusyRef.current = false;
                setArxivSearchBusy(false);
                setArxivSearchPaging(false);
            }
        }
    };

    const openArxivHit = async (id: string) => {
        const paper = id.trim();
        // A page turn keeps the previous rows on screen. Opening one would
        // download a paper the list is about to replace.
        if (!paper || arxivBusyRef.current || arxivSearchBusyRef.current) return;
        arxivBusyRef.current = true;
        setArxivBusy(true);
        setArxivSearchError("");
        setArxivOpeningId(paper);
        try {
            const path = await FileCompanionOpenArxiv(paper);
            if (!path) {
                setArxivSearchError(cs("下载失败：没有拿到文件路径"));
                return;
            }
            await openPath(path, false, false, 0, true);
            const restore = focusInsideArxivSearch();
            dismissArxivSearch();
            closeOpenMenu(restore);
        } catch (err) {
            setArxivSearchError(cs(bindingErrorText(err)) || cs("下载失败"));
        } finally {
            arxivBusyRef.current = false;
            setArxivBusy(false);
            setArxivOpeningId("");
        }
    };

    // Search owns Escape and Tab while it is open, including during a
    // download. Capture runs before the open menu and before fullscreen, so
    // one keypress cannot also close the menu or leave fullscreen. Tab stays
    // inside the dialog: the URL field behind it would otherwise open whatever
    // was typed there.
    useEffect(() => {
        if (!arxivSearchOpen) return;
        const input = arxivSearchInputRef.current;
        input?.focus();
        input?.select();
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopImmediatePropagation();
                if (!arxivBusyRef.current) closeArxivSearchRef.current();
                return;
            }
            if (event.key !== "Tab") return;
            const root = arxivSearchDialogRef.current;
            if (!root) return;
            const items = Array.from(root.querySelectorAll<HTMLElement>("input, button, textarea, select, a[href]")).filter((el) => !el.hasAttribute("disabled") && el.tabIndex !== -1);
            if (items.length === 0) {
                event.preventDefault();
                return;
            }
            const first = items[0];
            const last = items[items.length - 1];
            const active = document.activeElement;
            if (event.shiftKey && (active === first || !root.contains(active))) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && (active === last || !root.contains(active))) {
                event.preventDefault();
                first.focus();
            }
        };
        window.addEventListener("keydown", onKey, true);
        return () => window.removeEventListener("keydown", onKey, true);
    }, [arxivSearchOpen]);

    // The password box owns Escape and Tab, including while the import is in
    // flight. A capture listener runs before the open menu and before
    // fullscreen. Tab stays inside the box: the URL field is earlier in the
    // document and would otherwise import again. When the request ends and
    // the box is still open, focus returns to the field — disabling that
    // field for the request would have dropped the caret onto the document.
    useEffect(() => {
        if (!sharePasswordLink) return;
        if (!arxivBusy) sharePasswordInputRef.current?.focus();
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                event.stopImmediatePropagation();
                if (!arxivBusyRef.current) closeSharePasswordRef.current();
                return;
            }
            if (event.key !== "Tab") return;
            const root = sharePasswordDialogRef.current;
            if (!root) return;
            const items = Array.from(root.querySelectorAll<HTMLElement>("input, button, textarea, select, a[href]")).filter((el) => !el.hasAttribute("disabled") && el.tabIndex !== -1);
            if (items.length === 0) {
                event.preventDefault();
                return;
            }
            const first = items[0];
            const last = items[items.length - 1];
            const active = document.activeElement;
            if (event.shiftKey && (active === first || !root.contains(active))) {
                event.preventDefault();
                last.focus();
            } else if (!event.shiftKey && (active === last || !root.contains(active))) {
                event.preventDefault();
                first.focus();
            }
        };
        window.addEventListener("keydown", onKey, true);
        return () => window.removeEventListener("keydown", onKey, true);
    }, [sharePasswordLink, arxivBusy]);

    // Pin during render so the committed tree never shows the next page
    // before Go has retired this player. Closing the tab removes it; that
    // path discards the note and does not hold the picture. Once the note
    // call has returned, capture is finished, so a leave that never settled
    // must not keep the old player on screen or release a later note.
    // Coming back does not undo that retirement. Capture has stopped, so
    // the next switch shows the page that was selected.
    const webNotePath = tabs.find((item) => item.kind === "web" && item.frameUrl && noteBusyPaths.has(item.path))?.path ?? "";
    if (!webNotePath) releasedPlayerRef.current = "";
    const recordingWeb = webNotePath !== "";
    const shouldPin = recordingWeb && webPlayerPath !== webNotePath && releasedPlayerRef.current !== webNotePath;
    let nextPin = shouldPin ? webNotePath : pinnedPlayerPath;
    if (!webNotePath) {
        nextPin = "";
        if (leaveSentRef.current) {
            leaveSentRef.current = "";
            leaveTicketRef.current += 1;
        }
    }
    if (nextPin && !tabs.some((item) => item.kind === "web" && item.frameUrl && item.path === nextPin)) nextPin = "";
    if (nextPin !== pinnedPlayerPath) setPinnedPlayerPath(nextPin);

    // A page turn replaces the rows inside the same scroller. Leaving the old
    // scroll offset parks the reader on the bottom of the new page. Only the
    // rows or the page number retrigger this. A failed page turn clears the
    // paging flag and leaves both alone, so it must not jump to the top.
    useLayoutEffect(() => {
        const node = arxivSearchListRef.current;
        if (node) node.scrollTop = 0;
    }, [arxivSearchHits, arxivSearchPage]);

    const arxivGoalCurrent = arxivSearched && arxivSearchQuery.trim() === arxivSearchFor;
    // Page 2 of an unknown total can return no rows. The pager still has to
    // be there, or 上一页 disappears with the list.
    const arxivShowPager = arxivSearched && (arxivSearchPage > 1 || arxivSearchTotal > arxivSearchPageSize);
    const arxivPagerLocked = !arxivGoalCurrent || arxivSearchBusy || arxivBusy;
    const arxivPrevDisabled = arxivPagerLocked || arxivSearchPage <= 1;
    const arxivNextDisabled = arxivPagerLocked || arxivSearchPage * arxivSearchPageSize >= arxivSearchTotal;
    const previewFile = useMemo(() => activeTab ? {
        fileName: activeTab.name,
        filePath: activeTab.path,
        absPath: activeTab.path,
        content: activeTab.content,
        updatedAt: activeTab.previewEpoch,
        previewRevision: companionDiskPreviewRevision(activeTab.name, activeTab.size, activeTab.modified),
    } : null, [activeTab?.name, activeTab?.path, activeTab?.content, activeTab?.previewEpoch, activeTab?.size, activeTab?.modified]);
    const paperNoticeText = companionPaperNotice(uiLang, paperNoticeCode);

    return (
        <div data-testid="file-companion-window" data-file-drop-target className="file-companion-window" data-view={view} data-reader-player={playerTab ? "true" : undefined} data-ai-theme={appearance.themeMode} data-ai-dark-scheme={appearance.themeMode === "dark" ? appearance.darkSchemeId : undefined} data-ai-light-scheme={appearance.themeMode === "light" ? appearance.lightSchemeId : undefined} style={{ display: "flex", flexDirection: "column", height: "100%" }}>
            {placePath ? <CompanionPlaceDialog path={placePath} name={(tabs.find((item) => item.path === placePath) ?? tabs.find((item) => companionSharePathKey(item.path) === companionSharePathKey(placePath)))?.name ?? ""} onClose={finishPlace} /> : null}
            {paperNoticeText ? (
                <div data-testid="file-companion-paper-notice" role="status" style={{ margin: "8px 12px 0", padding: "8px 12px", borderRadius: 8, background: "var(--theme-warning-bg, #fff7ed)", color: "var(--theme-text, #1f2937)", fontSize: 13, lineHeight: 1.45 }}>
                    {paperNoticeText}
                </div>
            ) : null}
            {snippetDraft && activeTab ? <CompanionSnippetDialog path={activeTab.path} text={snippetDraft.text} page={snippetDraft.page} onClose={() => setSnippetDraft(null)} /> : null}
            {paperExportPath ? <CompanionPaperExportDialog path={paperExportPath} onClose={() => setPaperExportPath("")} /> : null}
            {teachingDialog ? <CompanionTeachingDialog kind={teachingDialog} hasSelection={Boolean(snippetSelection)} selectionText={snippetSelection} onClose={() => setTeachingDialog("")} onSend={(text) => { if (teachingDialog) void sendTeachingTask(teachingDialog, text); }} /> : null}
            <div className={openMenu || toolMenu ? "file-companion-titlebar file-companion-titlebar--menu-open" : "file-companion-titlebar"} data-testid="file-companion-titlebar" {...windowDragHandleProps(true, { display: "flex", gap: 8, padding: "var(--file-companion-titlebar-pad, 8px)", alignItems: "center", flexWrap: "nowrap" })} onDoubleClick={(event) => {
                // Windows caption behavior: a double-click on a drag part of
                // the bar (brand, gap) toggles maximize/restore — the reading
                // frame here. Controls (tabs, tools, the caption pair) opt out
                // through the same check that excludes them from dragging.
                if (!isWindowDragArmTarget(event.target)) return;
                event.preventDefault();
                void toggleReadingFrame();
            }}>
                {toolMenu ? (
                    <div
                        className="file-companion-open-scrim"
                        data-testid="file-companion-tool-menu-scrim"
                        onMouseDown={() => setToolMenu("")}
                    />
                ) : null}
                <span className="mc-header-brand" data-testid="file-companion-brand" aria-label={companionFill(uiLang, "${brand}伴读", { brand: brandName })}>
                    <span className="mc-header-brand-mark" aria-hidden="true">
                        <svg viewBox="0 0 80 80" focusable="false">
                            <path d="M14 58V22l26 25 26-25v36" fill="none" stroke="currentColor" strokeWidth="10.5" strokeLinecap="round" strokeLinejoin="round" />
                        </svg>
                    </span>
                    <span>{companionFill(uiLang, "${brand}伴读", { brand: brandName })}</span>
                </span>
                <div className="file-companion-titlebar-files" data-testid="file-companion-titlebar-files">
                {tabEnds.overflow ? (
                    <button
                        type="button"
                        className="file-companion-tab-nudge"
                        data-testid="file-companion-tabs-left"
                        aria-label={cs("向左移动文件标签")}
                        title={cs("向左移动文件标签")}
                        disabled={!tabEnds.canLeft}
                        onClick={() => nudgeTabs(-1)}
                    >
                        <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
                            <path d="m9 3.5-3.5 4.5L9 12.5" />
                            <path d="m12.5 3.5L9 8l3.5 4.5" />
                        </svg>
                    </button>
                ) : null}
                <div className="file-companion-titlebar-tabs" data-testid="file-companion-titlebar-tabs" role="tablist" aria-label={cs("打开的文档")} ref={tabsScrollRef}>
                {tabs.map((tab) => {
                    const host = shareHosts.get(companionSharePathKey(tab.path)) ?? null;
                    return (
                    <button
                        key={tab.path}
                        type="button"
                        role="tab"
                        className="file-companion-tool file-companion-tab"
                        data-testid={`file-companion-tab-${tab.name}`}
                        title={tab.path}
                        aria-selected={tab.path === active}
                        ref={tab.path === active ? activeTabEl : undefined}
                        onClick={() => setActive(tab.path)}
                    >
                        <span className="file-companion-tab-name">{tab.name}{tab.dirty ? "*" : ""}</span>
                        {host?.mine ? (
                            <span
                                className="file-companion-tab-host"
                                data-testid={`file-companion-tab-host-${tab.name}`}
                                data-state="mine"
                                title={cs("你是主持人")}
                                aria-label={cs("你是主持人")}
                            >
                                {cs("主持")}
                            </span>
                        ) : null}
                        {tab.shareToken ? (
                            <span
                                className="file-companion-tab-share"
                                data-testid={`file-companion-tab-share-${tab.name}`}
                                data-state={mineSharesByPathRef.current.has(companionSharePathKey(tab.path))
                                    ? "mine"
                                    : hostSharesByPathRef.current.has(companionSharePathKey(tab.path)) ? "host" : "received"}
                                title={mineSharesByPathRef.current.has(companionSharePathKey(tab.path))
                                    ? cs("已分享 — 链接可以修改分享范围、有效期、主持人")
                                    : hostSharesByPathRef.current.has(companionSharePathKey(tab.path))
                                        ? cs("你是这份文档的主持人")
                                        : cs("收到的分享")}
                                aria-label={mineSharesByPathRef.current.has(companionSharePathKey(tab.path))
                                    ? cs("已分享")
                                    : hostSharesByPathRef.current.has(companionSharePathKey(tab.path)) ? cs("主持人") : cs("收到的分享")}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                                    <circle cx="18" cy="5.4" r="2.7" />
                                    <circle cx="6" cy="12" r="2.7" />
                                    <circle cx="18" cy="18.6" r="2.7" />
                                    <path d="m8.4 10.8 7-4" />
                                    <path d="m8.4 13.2 7 4" />
                                </svg>
                            </span>
                        ) : null}
                        <span
                            className="file-companion-tab-close"
                            role="button"
                            aria-label={companionFill(uiLang, "关闭 ${name}", { name: tab.name })}
                            onClick={(event) => {
                                event.stopPropagation();
                                const closing = tab.path;
                                if (tab.kind === "web") {
                                    void FileCompanionDiscardWebNote(tab.sessionId).catch(() => undefined);
                                } else {
                                    void CancelFileCompanionTurn(closing).catch(() => undefined);
                                }
                                forgetIntro(closing);
                                releaseTalk(closing);
                                const currentTabs = tabsRef.current;
                                const index = currentTabs.findIndex((item) => item.path === closing);
                                const rest = currentTabs.filter((item) => item.path !== closing);
                                setTabs((current) => current.filter((item) => item.path !== closing));
                                setActive((current) => {
                                    if (current !== closing) return current;
                                    return rest[Math.max(0, Math.min(index, rest.length - 1))]?.path ?? "";
                                });
                            }}
                        >
                            ×
                        </span>
                    </button>
                    );
                })}
                </div>
                {tabEnds.overflow ? (
                    <button
                        type="button"
                        className="file-companion-tab-nudge"
                        data-testid="file-companion-tabs-right"
                        aria-label={cs("向右移动文件标签")}
                        title={cs("向右移动文件标签")}
                        disabled={!tabEnds.canRight}
                        onClick={() => nudgeTabs(1)}
                    >
                        <svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round">
                            <path d="m3.5 3.5 3.5 4.5-3.5 4.5" />
                            <path d="m7 3.5 3.5 4.5L7 12.5" />
                        </svg>
                    </button>
                ) : null}
                </div>
                <div className="file-companion-open" data-testid="file-companion-open" data-window-no-drag="" ref={openWrapRef}>
                    <button
                        type="button"
                        ref={chooseButtonRef}
                        className="file-companion-tool file-companion-tab file-companion-tab--open"
                        data-testid="file-companion-choose"
                        aria-haspopup="true"
                        aria-expanded={openMenu}
                        aria-controls="file-companion-open-menu"
                        onClick={() => {
                            // A download in flight owns the panel; the toggle
                            // must not hide the progress it reports.
                            if (arxivBusyRef.current || arxivSearchRef.current) return;
                            setToolMenu("");
                            setOpenMenu((current) => !current);
                        }}
                    >
                        {cs("打开")}
                        <span className="file-companion-open-caret" aria-hidden="true">
                            <svg viewBox="0 0 10 6" focusable="false">
                                <path d="M1 1l4 4 4-4" fill="none" stroke="currentColor" strokeWidth="1.4" strokeLinecap="round" strokeLinejoin="round" />
                            </svg>
                        </span>
                    </button>
                    {openMenu ? (
                        <>
                        {/* The PDF preview is an iframe, so a click on the page never
                            reaches the document listener that closes this panel. The
                            scrim sits in the title bar's stacking context, over that
                            frame, and takes the click instead. */}
                        <div
                            className="file-companion-open-scrim"
                            data-testid="file-companion-open-scrim"
                            onMouseDown={() => {
                                if (arxivBusyRef.current || sharePasswordRef.current || arxivSearchRef.current) return;
                                closeOpenMenu(false);
                            }}
                        />
                        <div className={playerHost === "native" && playerTab ? "file-companion-open-menu file-companion-open-menu--beside-player" : "file-companion-open-menu"} id="file-companion-open-menu" data-testid="file-companion-open-menu" role="group" aria-label={cs("打开方式")}>
                            <button
                                type="button"
                                className="file-companion-open-hero"
                                data-testid="file-companion-open-local"
                                disabled={arxivBusy || chooseBusy}
                                onClick={() => {
                                    if (sharePasswordRef.current || arxivSearchRef.current) return;
                                    closeOpenMenu(false);
                                    void chooseFiles();
                                }}
                            >
                                <span className="file-companion-open-hero-icon" aria-hidden="true">
                                    <CompanionActionIcon name="open" size={20} />
                                </span>
                                <span className="file-companion-open-hero-text">
                                    <span className="file-companion-open-hero-title">{cs("打开文档或导入项目")}</span>
                                    <span className="file-companion-open-hero-sub">{cs("支持一次选择多个文件")}</span>
                                </span>
                            </button>
                            <button
                                type="button"
                                className="file-companion-open-hero"
                                data-testid="file-companion-open-library"
                                disabled={arxivBusy || chooseBusy}
                                onClick={() => {
                                    if (sharePasswordRef.current || arxivSearchRef.current) return;
                                    closeOpenMenu(false);
                                    setToolMenu("");
                                    setView("library");
                                }}
                            >
                                <span className="file-companion-open-hero-icon" aria-hidden="true">
                                    <CompanionActionIcon name="library" size={20} />
                                </span>
                                <span className="file-companion-open-hero-text">
                                    <span className="file-companion-open-hero-title">{cs("文档管理")}</span>
                                    <span className="file-companion-open-hero-sub">{cs("本机文档与云端项目")}</span>
                                </span>
                            </button>
                            <div className="file-companion-open-sep" />
                            <div className="file-companion-open-row">
                                <input
                                    ref={arxivInputRef}
                                    className="file-companion-open-input"
                                    data-testid="file-companion-arxiv-input"
                                    aria-label={cs(FILE_COMPANION_OPEN_HINT)}
                                    value={arxivInput}
                                    disabled={arxivBusy}
                                    placeholder={cs(FILE_COMPANION_OPEN_HINT)}
                                    spellCheck={false}
                                    onChange={(event) => {
                                        setArxivInput(event.target.value);
                                        setArxivMessage("");
                                    }}
                                    onKeyDown={(event) => {
                                        if (event.key !== "Enter") return;
                                        event.preventDefault();
                                        void openReference();
                                    }}
                                />
                                <button
                                    type="button"
                                    className="file-companion-open-go"
                                    data-testid="file-companion-arxiv-go"
                                    disabled={arxivBusy || arxivInput.trim() === ""}
                                    aria-busy={arxivBusy}
                                    onClick={() => { void openReference(); }}
                                >
                                    {arxivBusy ? (looksLikeCompanionShare(arxivInput) ? cs("正在导入…") : (looksLikeArxivReference(arxivInput) || looksLikeDirectFileURL(arxivInput)) ? cs("下载中…") : cs("打开中…")) : cs("确定")}
                                </button>
                                <button
                                    type="button"
                                    ref={arxivSearchButtonRef}
                                    className="file-companion-open-go file-companion-open-search"
                                    data-testid="file-companion-arxiv-search"
                                    disabled={arxivBusy || sharePasswordLink !== ""}
                                    aria-haspopup="dialog"
                                    aria-expanded={arxivSearchOpen}
                                    aria-controls="file-companion-arxiv-search-title"
                                    onClick={openArxivSearch}
                                >
                                    {cs("搜索")}
                                </button>
                            </div>
                            <p
                                className="file-companion-open-hint"
                                data-testid="file-companion-arxiv-hint"
                                data-state={arxivMessage ? "error" : "hint"}
                                role="status"
                            >
                                {arxivMessage || cs(FILE_COMPANION_OPEN_HINT)}
                            </p>
                        </div>
                        </>
                    ) : null}
                </div>
                <div className="file-companion-library-anchor" data-testid="file-companion-library-anchor" data-window-no-drag="">
                    <button
                        type="button"
                        className="file-companion-tool file-companion-tool--icon"
                        data-testid="file-companion-library"
                        aria-label={cs("文档管理")}
                        aria-pressed={view === "library"}
                        title={cs("文档管理 — 本机文档与云端项目")}
                        onClick={() => {
                            if (arxivBusyRef.current) return;
                            setToolMenu("");
                            setOpenMenu(false);
                            setView((current) => current === "library" ? "read" : "library");
                        }}
                    >
                        <CompanionActionIcon name="library" />
                        <span className="file-companion-sr">{cs("文档管理")}</span>
                    </button>
                    <button
                        type="button"
                        className="file-companion-tool file-companion-tool--icon"
                        data-testid="file-companion-groups-open"
                        aria-label={cs("阅读群组")}
                        aria-pressed={view === "groups"}
                        title={cs("阅读群组 — 创建群组、邀请成员、分享给群组")}
                        onClick={() => {
                            if (arxivBusyRef.current) return;
                            setToolMenu("");
                            setOpenMenu(false);
                            setView((current) => current === "groups" ? "read" : "groups");
                        }}
                    >
                        <CompanionActionIcon name="groups" />
                        <span className="file-companion-sr">{cs("阅读群组")}</span>
                    </button>
                </div>
                <div className="file-companion-titlebar-gap" data-testid="file-companion-titlebar-gap" />
                {/* Same bell as the main window, in the slot before the host badge:
                    host transfer, a newly shared document, and the other notices. */}
                <div className="file-companion-titlebar-notifications" data-testid="file-companion-notifications" {...windowNoDragRegionProps()}>
                    <AssistantTitleBarNotifications active inline={false} lang={uiLang} theme={appearance.assistantTheme} />
                </div>
                {activeTab ? (
                    <div className="file-companion-titlebar-actions" data-testid="file-companion-export">
                        {readHost ? (
                            <span
                                className="file-companion-host-badge"
                                data-testid="file-companion-host-badge"
                                data-state={readHost.mine ? "mine" : "guest"}
                                title={readHost.mine ? cs("你是这份文档的主持人") : cs("这份文档由对方分享，对方是主持人")}
                            >
                                {readHost.mine ? cs("你是主持人") : companionFill(uiLang, "主持人：${owner}", { owner: readHost.owner || cs("其他人") })}
                            </span>
                        ) : null}
                        {hostSeat && !sharedRow ? (
                            <button
                                type="button"
                                className="file-companion-tool file-companion-tool--icon"
                                data-testid="file-companion-host-sync"
                                disabled={Boolean(activeTab.error) || isWebTab || !activeTab.path}
                                aria-label={cs("同步")}
                                title={cs("同步 — 把最新标注和聊天推到这份分享")}
                                onClick={() => { runSharePush(activeTab.path); }}
                            >
                                <CompanionActionIcon name="sync" />
                                <span className="file-companion-sr">{cs("同步")}</span>
                            </button>
                        ) : (
                        <button
                            type="button"
                            className="file-companion-tool file-companion-tool--icon"
                            data-testid="file-companion-share-open"
                            data-shared={sharedRow ? "true" : undefined}
                            disabled={Boolean(activeTab.error) || isWebTab || !activeTab.path}
                            aria-label={sharedRow ? cs("修改分享") : cs("分享")}
                            title={sharedRow ? cs("修改分享 — 调整分享范围、有效期，链接不变") : cs("分享 — 上传文档、高亮和聊天，生成云端链接")}
                            onClick={() => {
                                setShareDialogRow(sharedRow);
                                setShareDialogPath(activeTab.path);
                            }}
                        >
                            <CompanionActionIcon name="share" />
                            <span className="file-companion-sr">{sharedRow ? cs("修改分享") : cs("分享")}</span>
                        </button>
                        )}
                        {isWebTab || kind === "video" || kind === "audio" ? (
                        <button
                            type="button"
                            className="file-companion-tool file-companion-tool--icon"
                            data-testid="file-companion-video-note"
                            disabled={noteBusy ? false : Boolean(activeTab.error) || sendBusy}
                            aria-label={noteBusy ? (isWebTab ? cs("停止") : cs("取消")) : (isWebTab ? cs("记笔记") : cs("生成笔记"))}
                            title={noteBusy ? (isWebTab ? cs("停止 — 结束网页笔记") : cs("取消 — 结束笔记生成")) : (isWebTab ? cs("记笔记 — 把网页内容整理成笔记") : cs("生成笔记 — 把视频、音频内容整理成笔记"))}
                            onClick={() => { void sendNote(); }}
                        >
                            <CompanionActionIcon name={noteBusy ? "stop" : "note"} />
                            <span className="file-companion-sr">{noteBusy ? (isWebTab ? cs("停止") : cs("取消")) : (isWebTab ? cs("记笔记") : cs("生成笔记"))}</span>
                        </button>
                        ) : null}
                        <div className="file-companion-tool-menus" data-testid="file-companion-tool-menus" ref={toolMenuRef}>
                            <CompanionToolbarMenu
                                menu="tools"
                                open={toolMenu === "tools"}
                                onToggle={() => { setOpenMenu(false); setToolMenu((current) => current === "tools" ? "" : "tools"); }}
                                label={cs("工具")}
                                title={cs("工具 — 格式转换、导出与存放")}
                            >
                                {pdfDocument ? (
                                    <>
                                        <div className="file-companion-tool-menu-heading">{cs("格式转换")}</div>
                                        <CompanionToolMenuItem
                                            icon="convert"
                                            testId="file-companion-convert"
                                            label={convertBusy ? cs("正在转换…") : cs("转换扫描版 PDF")}
                                            hint={convertBusy ? convertTitle : showConvert ? cs("保留扫描版式，生成可搜索的 PDF") : pdfScanProbed ? cs("已有文字层，无需转换") : cs("正在检查这份 PDF…")}
                                            disabled={Boolean(activeTab.error) || sendBusy || paperBusy || convertBusy || !showConvert}
                                            busy={convertBusy}
                                            title={convertBusy ? convertTitle : showConvert ? cs("转换 — 保留扫描版式，生成可选中、可搜索的 PDF") : pdfScanProbed ? cs("这份 PDF 已有文字层，无需转换") : cs("正在检查这份 PDF…")}
                                            onClick={() => runToolMenuAction(() => { void convertScan(); })}
                                        />
                                    </>
                                ) : null}
                                {activeTab ? (
                                    <>
                                        {pdfDocument ? <div className="file-companion-tool-menu-divider" /> : null}
                                        <div className="file-companion-tool-menu-heading">{cs("导出与存放")}</div>
                                        <CompanionToolMenuItem icon="pdf" testId="file-companion-export-chat" label={chatExportBusy ? cs("正在导出…") : cs("导出对话为 PDF")} hint={chatExportBusy || canExportChat ? "" : hasChatHistory ? cs("没有可导出的正文") : cs("对话为空，没有可导出的内容")} disabled={!canExportChat} busy={chatExportBusy} title={canExportChat || chatExportBusy ? cs("导出 PDF — 按聊天区原来的格式，把全部对话导出") : hasChatHistory ? cs("没有可导出的正文") : cs("对话为空，没有可导出的内容")} onClick={() => runToolMenuAction(() => { void exportChat(); })} />
                                        <CompanionToolMenuItem icon="latex" testId="file-companion-export-chat-tex" label={cs("导出对话为 LaTeX")} hint={canExportChat ? "" : hasChatHistory ? cs("没有可导出的正文") : cs("对话为空，没有可导出的内容")} disabled={!canExportChat} title={cs("导出对话为 LaTeX")} onClick={() => runToolMenuAction(() => { void exportChatTeX(); })} />
                                        <CompanionToolMenuItem icon="cloud" testId="file-companion-export-chat-cloud" label={cs("导出对话到云盘")} hint={canExportChat ? "" : hasChatHistory ? cs("没有可导出的正文") : cs("对话为空，没有可导出的内容")} disabled={!canExportChat} title={cs("导出对话到云盘")} onClick={() => runToolMenuAction(() => { void exportChatCloud(); })} />
                                        <div className="file-companion-tool-menu-divider" />
                                        <CompanionToolMenuItem icon="knowledge" testId="file-companion-import" label={importBusy ? cs("正在导入…") : cs("导入知识库")} hint={importBusy || activeTab.canExport ? "" : cs("当前文件不能导入知识库")} disabled={!activeTab.canExport || importBusy} busy={importBusy} title={importBusy ? cs("正在导入…") : cs("导入知识库 — 存入知识库，以后可以检索")} onClick={() => runToolMenuAction(() => { void runExport("import"); })} />
                                        <CompanionToolMenuItem icon={uploaded ? "check" : "cloud"} testId="file-companion-upload" label={uploaded ? cs("已上传到云盘") : uploadBusy ? cs("正在上传…") : cs("上传到云盘")} hint={uploadBusy || uploaded || activeTab.size <= CLOUD_DISABLE_BYTES ? "" : cs("文件太大，无法上传到云盘")} disabled={cloudDisabled || uploadBusy || uploaded} busy={uploadBusy} title={activeTab.size > CLOUD_DISABLE_BYTES ? cs("文件太大，无法上传到云盘") : uploaded ? cs("已上传到云盘 — 手机端「文档」可打开") : uploadBusy ? cs("正在上传…") : cs("上传到云盘 — 手机端「文档」可打开")} onClick={() => runToolMenuAction(() => { void runExport("upload"); })} />
                                    </>
                                ) : null}
                            </CompanionToolbarMenu>
                            {showDocMenus ? (
                                <>
                                    <CompanionToolbarMenu
                                        menu="science"
                                        open={toolMenu === "science"}
                                        onToggle={() => { setOpenMenu(false); setToolMenu((current) => current === "science" ? "" : "science"); }}
                                        label={cs("科研")}
                                        title={cs("科研 — 导出片段与论文解读")}
                                    >
                                        <div className="file-companion-tool-menu-heading">{cs("片段与解读")}</div>
                                        <CompanionToolMenuItem icon="markdown" testId="file-companion-snippet-export" label={cs("导出选中片段…")} hint={snippetSelection ? companionFill(uiLang, "已选 ${n} 字，可复制或保存", { n: snippetSelection.length }) : cs("先在文中选中文字或公式")} disabled={!snippetSelection} title={snippetSelection ? cs("导出选中片段 — Markdown 或 LaTeX") : cs("先在文中选中文字或公式")} onClick={() => runToolMenuAction(() => openSnippetDialog(snippetSelection, kind === "pdf" && pdfSelection ? pdfSelection.page : undefined))} />
                                        <CompanionToolMenuItem icon="paper" testId="file-companion-paper" label={paperBusy ? cs("正在解读…") : cs("论文解读")} disabled={Boolean(activeTab.error) || sendBusy || convertBusy} busy={paperBusy} title={paperBusy ? cs("正在解读…") : cs("论文解读 — 生成本文的结构化解读报告")} onClick={() => runToolMenuAction(() => { void sendPaper(); })} />
                                        <CompanionToolMenuItem icon="pdf" testId="file-companion-export-paper" label={cs("导出解读…")} hint={latestPaperPath ? cs("另存为 PDF、Markdown 或 LaTeX") : cs("先生成论文解读")} disabled={!latestPaperPath || paperBusy} title={latestPaperPath ? cs("导出解读 — 另存已有解读报告") : cs("先生成论文解读")} onClick={() => runToolMenuAction(() => setPaperExportPath(latestPaperPath))} />
                                    </CompanionToolbarMenu>
                                    <CompanionToolbarMenu
                                        menu="teaching"
                                        open={toolMenu === "teaching"}
                                        onToggle={() => { setOpenMenu(false); setToolMenu((current) => current === "teaching" ? "" : "teaching"); }}
                                        label={cs("教学")}
                                        title={cs("教学 — 讲义与测试题")}
                                    >
                                        <div className="file-companion-tool-menu-heading">{cs("教学产出")}</div>
                                        <CompanionToolMenuItem icon="teaching" testId="file-companion-handout" label={cs("生成讲义（自学版）…")} hint={cs("逐节精讲、概念解释与自测")} disabled={Boolean(activeTab.error) || sendBusy || convertBusy} title={cs("生成讲义 — 方便读者自学的详细讲解")} onClick={() => runToolMenuAction(() => setTeachingDialog("handout"))} />
                                        <CompanionToolMenuItem icon="teaching" testId="file-companion-quiz-section" label={cs("生成章节测试题…")} hint={cs("按章节出题，学生卷 + 完整版")} disabled={Boolean(activeTab.error) || sendBusy || convertBusy} title={cs("生成章节测试题 — 默认同时生成学生卷和完整版")} onClick={() => runToolMenuAction(() => setTeachingDialog("quiz-section"))} />
                                        <CompanionToolMenuItem icon="teaching" testId="file-companion-quiz-midterm" label={cs("生成期中测试题…")} hint={cs("覆盖前半本内容，学生卷 + 完整版")} disabled={Boolean(activeTab.error) || sendBusy || convertBusy} title={cs("生成期中测试题 — 覆盖前半本内容，默认同时生成学生卷和完整版")} onClick={() => runToolMenuAction(() => setTeachingDialog("quiz-midterm"))} />
                                        <CompanionToolMenuItem icon="teaching" testId="file-companion-quiz-final" label={cs("生成期末 / 全文测试题…")} hint={cs("覆盖全文，学生卷 + 完整版")} disabled={Boolean(activeTab.error) || sendBusy || convertBusy} title={cs("生成期末 / 全文测试题 — 答案放在最后")} onClick={() => runToolMenuAction(() => setTeachingDialog("quiz-final"))} />
                                    </CompanionToolbarMenu>
                                </>
                            ) : null}
                        </div>
                        {isWebTab ? null : (
                        <button
                            type="button"
                            className="file-companion-tool file-companion-tool--icon"
                            data-testid="file-companion-export-project"
                            disabled={!activeTab.canExport || projectExportBusy}
                            aria-busy={projectExportBusy}
                            aria-label={cs("导出项目")}
                            title={projectExportBusy ? cs("正在导出…") : cs("导出项目 — 文档、高亮、批注和讨论打包成项目")}
                            onClick={() => { void exportProject(); }}
                        >
                            <CompanionActionIcon name="project" />
                            <span className="file-companion-sr">{projectExportBusy ? cs("正在导出…") : cs("导出项目")}</span>
                        </button>
                        )}
                    </div>
                ) : null}
                <BugReportButton lang={uiLang} />
                <button type="button" className="file-companion-tool file-companion-tool--icon file-companion-tool--fullscreen" data-testid="file-companion-fullscreen" aria-pressed={readingFull} aria-label={readingFull ? cs("恢复原始大小") : cs("全屏")} title={readingFull ? cs("恢复进入全屏前的窗口大小") : cs("全屏阅读")} onClick={() => { void toggleReadingFrame(); }}><CompanionActionIcon size={16} name={readingFull ? "restore" : "maximize"} /><span className="file-companion-sr">{readingFull ? cs("恢复原始大小") : cs("全屏")}</span></button>
                {/* runtime WindowHide. App.WindowHide also shows the tray pet. */}
                <button type="button" className="file-companion-tool file-companion-tool--icon file-companion-tool--close" data-testid="file-companion-close" aria-label={cs("隐藏")} title={cs("隐藏窗口，已打开的文件会保留")} onClick={() => { windowHiddenRef.current = true; windowRevealRef.current = false; WindowHide(); }}><CompanionActionIcon size={16} name="close" /><span className="file-companion-sr">{cs("隐藏")}</span></button>
            </div>
            {dropMessage ? <div data-testid="file-companion-drop-error" style={{ padding: "8px 12px", color: "var(--theme-danger, #9a3412)" }}>{dropMessage}</div> : null}
            {/* The reading view stays mounted under the management screens. A
                native web player is placed from this subtree's slot; unmounting
                it would empty the box and unload the page, which stops a note
                that is still recording. The screens paint over it instead. */}
            {!activeTab ? (
                <div data-testid="file-companion-empty" style={{ flex: 1, display: "flex", alignItems: "center", justifyContent: "center" }}>
                    {cs("把文件拖到这里，或点击「打开」")}
                </div>
            ) : (
                <div className="file-companion-split" data-testid="file-companion-split" ref={splitRef}>
                    <section className="file-companion-split-preview">
                        {holdPlayer || !activeTab.error ? null : <div data-testid="file-companion-file-error">{fileErrorText(activeTab.error)}</div>}
                        {/* The selection lives in the source textarea, which is gone
                            in either mode after the flip — drop it so a stale quote
                            cannot ride along on the next question. The toggle only
                            matters when a source editor exists to flip to. */}
                        {!holdPlayer && previewToggleKind && !activeTab.error && showEditor ? (
                            <button
                                type="button"
                                className="file-companion-tool"
                                data-testid="file-companion-preview-toggle"
                                onClick={() => updateActive({ preview: !activeTab.preview, selection: "", selectionStart: -1 })}
                            >
                                {activeTab.preview ? cs("源码") : cs("预览")}
                            </button>
                        ) : null}
                        {!holdPlayer && showSource ? (
                            <textarea
                                data-testid="file-companion-editor"
                                value={activeTab.content}
                                readOnly={!activeTab.editable}
                                spellCheck={false}
                                onChange={(event) => {
                                    if (!activeTab.editable) return;
                                    const el = event.target;
                                    const picked = selectionFromEditor(el.value, el.selectionStart, el.selectionEnd);
                                    updateActive({ content: el.value, dirty: true, conflict: false, saveError: "", selection: picked.selection, selectionStart: picked.selectionStart });
                                }}
                                onSelect={(event) => {
                                    const el = event.currentTarget;
                                    if (editorValueChanged && el.selectionStart === el.selectionEnd) return;
                                    const picked = selectionFromEditor(el.value, el.selectionStart, el.selectionEnd);
                                    rememberSelection(picked.selection, picked.selectionStart);
                                }}
                                style={{ flex: 1, minHeight: 180, border: "1px solid var(--theme-border, #e2e8f0)", borderRadius: 8, padding: 12, background: "var(--theme-surface, #ffffff)", color: "var(--theme-text-primary, #1e293b)" }}
                            />
                        ) : null}
                        {/* Write-permission only matters where an editor could
                            appear; preview-only kinds like markdown are always
                            read-only regardless. */}
                        {!holdPlayer && textEditorKind && activeTab.readOnlyReason === "permission" ? <p data-testid="file-companion-readonly-note">{cs("没有写入权限")}</p> : null}
                        {!holdPlayer && activeTab.readOnlyReason === "too-large" ? <p data-testid="file-companion-readonly-note">{cs("文件过大，为避免截断写回，已禁止保存")}</p> : null}
                        {!holdPlayer && emptyFile ? <div data-testid="file-companion-empty-file">{cs("文件是空的")}</div> : null}
                        {!holdPlayer && unsupported ? (
                            <div data-testid="file-companion-unsupported">
                                <p>{cs("此文件类型暂不支持预览")}</p>
                                <p>{activeTab.name}</p>
                                <p>{companionFill(uiLang, "${size} 字节", { size: activeTab.size })}</p>
                            </div>
                        ) : null}
                        {playerTab && playerHost !== "pending" ? (
                            <div data-testid="file-companion-web" style={{ flex: 1, minHeight: 160 }}>
                                {playerHost === "native" ? (
                                    // The native WebView paints the page here. The page is the
                                    // top-level document of the companion profile, not a frame
                                    // inside wails.localhost, so its sign-in cookies stay with it.
                                    <div
                                        ref={(node) => { webFrameRef.current = node; }}
                                        data-testid="file-companion-web-frame"
                                        data-url={playerTab.frameUrl}
                                        role="region"
                                        aria-label={playerTab.name}
                                        style={{ width: "100%", height: "100%", background: "#000" }}
                                    />
                                ) : (
                                    <iframe
                                        ref={(node) => { webFrameRef.current = node; }}
                                        data-testid="file-companion-web-frame"
                                        src={playerTab.frameUrl}
                                        title={playerTab.name}
                                        referrerPolicy="strict-origin-when-cross-origin"
                                        allow="accelerometer; autoplay; clipboard-write; encrypted-media; gyroscope; picture-in-picture; web-share; fullscreen"
                                        allowFullScreen
                                        style={{ width: "100%", height: "100%", border: 0 }}
                                    />
                                )}
                            </div>
                        ) : null}
                        {!holdPlayer && showPreviewPane ? (
                            <div data-testid="file-companion-preview" data-doc-scroller="" style={{ flex: 1, minHeight: 160, overflow: kind === "markdown" || kind === "office" || kind === "xlsx" || kind === "text" ? "auto" : undefined }}>
                                <FilePreviewView
                                    key={`${activeTab.path}:${activeTab.previewEpoch}`}
                                    file={previewFile}
                                    theme={appearance.previewTheme}
                                    lang={uiLang}
                                    pdfAnnotate={kind === "pdf"}
                                    onPdfSelection={(text, page) => { if (activeTab) setPdfSelection({ path: activeTab.path, text, page }); }}
                                    onExportPdfSelection={(text, page) => { openSnippetDialog(text, page); }}
                                    docAnnotate={kind === "markdown" || kind === "office" || kind === "xlsx" || kind === "docx" || kind === "pptx" || kind === "text" ? activeTab.path : undefined}
                                />
                            </div>
                        ) : null}
                        {!holdPlayer && activeTab.saveError ? <p data-testid="file-companion-save-error">{turnErrorText(activeTab.saveError)}</p> : null}
                        {!holdPlayer && activeTab.conflict ? (
                            <div data-testid="file-companion-conflict">
                                {cs("文件在磁盘上已被修改")}
                                <button type="button" className="file-companion-tool" onClick={() => { void openPath(activeTab.path, false); }}>{cs("重新加载")}</button>
                                <button type="button" className="file-companion-tool" onClick={() => {
                                    if (!activeTab.confirmOverwrite) {
                                        updateActive({ confirmOverwrite: true });
                                        return;
                                    }
                                    void saveTab(activeTab, activeTab.diskHash);
                                }}>{activeTab.confirmOverwrite ? cs("再次确认覆盖") : cs("覆盖保存")}</button>
                            </div>
                        ) : null}
                    </section>
                    <div
                        className="file-companion-split-handle"
                        data-testid="file-companion-split-handle"
                        role="separator"
                        aria-orientation="vertical"
                        aria-valuemin={COMPANION_CHAT_MIN}
                        aria-valuemax={clampCompanionChatWidth(Number.MAX_SAFE_INTEGER, splitRef.current?.clientWidth ?? 0)}
                        aria-valuenow={chatWidth}
                        aria-label={cs("拖动调整左右宽度")}
                        tabIndex={0}
                        title={cs("拖动调整左右宽度")}
                        onPointerDown={onSplitPointerDown}
                        onPointerMove={onSplitPointerMove}
                        onPointerUp={onSplitPointerEnd}
                        onPointerCancel={onSplitPointerEnd}
                        onKeyDown={(event) => {
                            const delta = event.key === "ArrowLeft" ? 16 : event.key === "ArrowRight" ? -16 : 0;
                            if (delta !== 0) {
                                event.preventDefault();
                                resizeChat(chatWidthRef.current + delta);
                            } else if (event.key === "Home" || event.key === "End") {
                                event.preventDefault();
                                resizeChat(event.key === "Home" ? COMPANION_CHAT_MIN : Number.MAX_SAFE_INTEGER);
                            }
                        }}
                    />
                    <section ref={chatSectionRef} className="file-companion-chat" data-testid="file-companion-chat" style={{ width: chatWidth }}>
                        {activeTab.status ? <CompanionStatus text={activeTab.status} kind={tabNoteKind(activeTab)} noteStartedAt={activeTab.noteStartedAt} phaseStartedAt={activeTab.phaseStartedAt} lang={uiLang} /> : null}
                        {convertCard ? (
                            <div data-testid="file-companion-convert-result">
                                <p style={{ margin: "12px 16px 0", fontSize: 13 }}>{convertCard.message || cs("已按原版式生成新的 PDF，原文件没有改动。")}</p>
                                <PaperResultCard filePath={convertCard.pdf} messageId="convert" lang={uiLang} />
                            </div>
                        ) : null}
                        <div
                            ref={outputContainerRef}
                            data-testid="file-companion-chat-log"
                            onScroll={handleScroll}
                            onWheel={handleUserScrollIntent}
                            onTouchMove={handleUserScrollIntent}
                            onPointerDown={handleUserScrollIntent}
                            onContextMenu={onChatContextMenu}
                            // 160px is the share this thread keeps before it shrinks. A zero basis lets the annotation list take the whole column and hide the conversation.
                            style={{ flex: "1 1 160px", minHeight: 0, overflow: "auto", padding: 16, display: "flex", flexDirection: "column", gap: 10 }}
                        >
                            {activeTab.messages.length === 0 && discussionReplies.length === 0 ? <p data-testid="file-companion-chat-empty" style={{ margin: 0, color: "var(--theme-text-muted, #94a3b8)", fontSize: 13 }}>{cs("针对当前文件提问")}</p> : null}
                            <CompanionChatMessages
                                messages={activeTab.messages}
                                discussionReplies={discussionReplies}
                                path={activeTab.path}
                                sessionId={activeTab.sessionId}
                                web={activeTab.kind === "web"}
                                shareMine={Boolean(activeTab.shareMine)}
                                notes={activeTab.notes}
                                reviewOn={reviewOn}
                                turnLive={Boolean(activeTab.status) || sendingPaths.has(activeTab.path)}
                                uiLang={uiLang}
                                theme={appearance.assistantTheme}
                                previewOpen={showPreview}
                                onBlocked={showChatError}
                                paperRequestIds={paperRequestIds}
                                resultLabels={resultLabelsRef}
                                annotatedMessages={annotatedMessages}
                            />
                            <CompanionChatAnnotationLayer
                                logRef={outputContainerRef}
                                notes={chatAnnotations}
                                lang={uiLang}
                                anchorKey={chatAnnotationAnchorKey}
                                closed={closedChatAnnotationIds}
                                onToggle={toggleChatAnnotation}
                                onBody={editChatAnnotationBody}
                                onPlace={placeChatAnnotation}
                                onSize={sizeChatAnnotation}
                                onContextMenu={openChatAnnotationMenu}
                            />
                            <div ref={outputEndRef} />
                        </div>
                        {chatMenu ? (
                            <CompanionChatMarkMenu
                                lang={uiLang}
                                state={chatMenu}
                                quote={chatMenu.selected || chatMenu.slices.map((slice) => slice.text).join(" ")}
                                hasSelection={chatMenu.slices.length > 0}
                                canPaint={chatHighlightsReady && chatMenu.slices.length > 0}
                                canClear={chatMenu.hit >= 0}
                                canAnnotate={chatMenu.slices.length > 0}
                                canRenameAnnotation={chatAnnotations.some((note) => note.id === chatMenu.annotationId && note.shared !== true)}
                                canDeleteAnnotation={chatAnnotations.some((note) => note.id === chatMenu.annotationId && note.shared !== true)}
                                annotationName={chatAnnotations.find((note) => note.id === chatMenu.annotationId)?.name || ""}
                                onCopy={copyChatSelection}
                                onPaint={paintChatMarks}
                                onClear={clearChatMarkHit}
                                onAnnotate={createChatAnnotations}
                                onRenameAnnotation={renameChatAnnotation}
                                onDeleteAnnotation={deleteChatAnnotation}
                                onClose={() => setChatMenu(null)}
                            />
                        ) : null}
                        {annotationsOpen ? (
                            <div className="file-companion-annotations" data-testid="file-companion-annotations" data-collapsed={annotationsCollapsed ? "true" : "false"}>
                                <div className="file-companion-annotations-head" onClick={toggleAnnotationsCollapsed}>
                                    <p className="file-companion-annotations-kicker" data-testid="file-companion-annotations-kicker">{discussionKicker.title}</p>
                                    {talkReady ? (
                                        <span className="file-companion-talk-switch" data-testid="file-companion-talk-switch" onClick={(event) => event.stopPropagation()}>
                                            <button type="button" aria-pressed={annotationMode === "discussion"} onClick={() => activeTab && setTalkMode(activeTab.path, "discussion")}>{cs("讨论")}</button>
                                            <button type="button" aria-pressed={annotationMode === "talk"} data-testid="file-companion-talk-open" onClick={() => activeTab && setTalkMode(activeTab.path, "talk")}>
                                                {cs("交流")}{talkParts.some((part) => talkUnread(part.token)) ? <span className="file-companion-talk-unread" aria-label={cs("有新交流")} /> : null}
                                            </button>
                                        </span>
                                    ) : null}
                                    {discussionKicker.pendingLabel ? (
                                        <span className="file-companion-badge" data-tone={discussionCounts.pending > 0 ? "pending" : undefined} data-testid="file-companion-annotations-pending">{discussionKicker.pendingLabel}</span>
                                    ) : null}
                                    <button
                                        type="button"
                                        className="file-companion-annotations-toggle"
                                        data-testid="file-companion-annotations-toggle"
                                        aria-expanded={!annotationsCollapsed}
                                        aria-controls="file-companion-annotations-body"
                                        aria-label={annotationsCollapsed ? cs("展开讨论") : cs("折叠讨论")}
                                        title={annotationsCollapsed ? cs("展开讨论") : cs("折叠讨论")}
                                        onClick={(event) => {
                                            event.stopPropagation();
                                            toggleAnnotationsCollapsed();
                                        }}
                                    >
                                        <CompanionAnnotationsFoldIcon collapsed={annotationsCollapsed} />
                                    </button>
                                </div>
                                {annotationMode === "talk" && !annotationsCollapsed && activeTab && talkToken ? (
                                    <FileCompanionTalkPane
                                        path={activeTab.path}
                                        token={talkToken}
                                        parts={talkParts}
                                        onJump={(quote, page) => {
                                            const preview = document.querySelector("[data-testid='file-companion-preview']");
                                            if (preview && revealTalkQuote(preview, quote, page)) return;
                                            const editor = document.querySelector("[data-testid='file-companion-editor']");
                                            if (editor) revealTalkQuote(editor, quote);
                                        }}
                                    />
                                ) : null}
                                {annotationMode === "discussion" ? (
                                <div id="file-companion-annotations-body" className="file-companion-annotations-body" data-testid="file-companion-annotations-body" hidden={annotationsCollapsed} ref={annotationBodyRef} onScroll={(event) => rememberAnnotationScroll(event.currentTarget.scrollTop)}>
                                {activeTab.notes && activeTab.notes.length > 0 ? activeTab.notes.map((note) => {
                                    const answered = discussionCounts.answered.has(companionNoteKey(note.id));
                                    const decision = note.host ? "" : companionNoteDecision(note);
                                    const waitingForReview = !note.host && !answered && (decision === "pending" || decision === "");
                                    // The title-bar badge and this list can disagree when one file
                                    // belongs to more than one share. Either one means this
                                    // person holds the host seat for the open document.
                                    const canReview = hostReviewer && reviewOn && waitingForReview;
                                    // A mistaken ignore can be taken back while no answer exists;
                                    // the Hub refuses once a reply was posted.
                                    const canReopen = hostReviewer && reviewOn && !note.host && decision === "ignored" && !answered;
                                    // An accidental pass can be taken back until the agent has
                                    // posted. After that the Hub rejects another review.
                                    const canWithdraw = hostReviewer && reviewOn && !note.host && decision === "approved" && !answered;
                                    return (
                                        <div key={note.id} className="file-companion-annotation-row" data-testid={`file-companion-annotation-${note.id}`}>
                                            <p className="file-companion-annotations-author">
                                                {note.host ? (note.author ? companionFill(uiLang, "主持人 · ${author}", { author: note.author }) : cs("主持人")) : note.author || cs("读者")}
                                            </p>
                                            <CompanionAnnotationBody noteId={note.id} text={note.text} theme={appearance.assistantTheme} host={note.host} />
                                            {!note.host && decision === "ignored" ? (
                                                <span className="file-companion-annotation-status" data-tone="ignored" data-testid={`file-companion-annotation-ignored-${note.id}`}>{cs("主持人已忽略这条讨论")}</span>
                                            ) : null}
                                            {!note.host && decision === "approved" && !answered && reviewOn ? (
                                                <span className="file-companion-annotation-status" data-tone="approved" data-testid={`file-companion-annotation-approved-${note.id}`}>{cs("已通过，等待主持人 Agent 回复")}</span>
                                            ) : null}
                                            {!note.host && waitingForReview && !hostReviewer && reviewOn ? (
                                                <span className="file-companion-annotation-status" data-tone="pending" data-testid={`file-companion-annotation-pending-${note.id}`}>{cs("等待主持人审核")}</span>
                                            ) : null}
                                            {canReview ? (
                                                <span className="file-companion-annotation-actions">
                                                    <span className="file-companion-annotation-status" data-tone="pending">{cs("待审核")}</span>
                                                    <button
                                                        type="button"
                                                        className="file-companion-annotation-action"
                                                        data-tone="approve"
                                                        data-testid={`file-companion-annotation-approve-${note.id}`}
                                                        disabled={Boolean(reviewingNoteID)}
                                                        onClick={() => { void reviewShareNote(note.id, "approve"); }}
                                                    >{cs("通过")}</button>
                                                    <button
                                                        type="button"
                                                        className="file-companion-annotation-action"
                                                        data-tone="ignore"
                                                        data-testid={`file-companion-annotation-ignore-${note.id}`}
                                                        disabled={Boolean(reviewingNoteID)}
                                                        onClick={() => { void reviewShareNote(note.id, "ignore"); }}
                                                    >{cs("忽略")}</button>
                                                </span>
                                            ) : null}
                                            {canReopen ? (
                                                <span className="file-companion-annotation-actions">
                                                    <button
                                                        type="button"
                                                        className="file-companion-annotation-action"
                                                        data-tone="approve"
                                                        data-testid={`file-companion-annotation-reopen-${note.id}`}
                                                        disabled={Boolean(reviewingNoteID)}
                                                        onClick={() => { void reviewShareNote(note.id, "approve"); }}
                                                    >{cs("改为通过")}</button>
                                                </span>
                                            ) : null}
                                            {canWithdraw ? (
                                                <span className="file-companion-annotation-actions">
                                                    <button
                                                        type="button"
                                                        className="file-companion-annotation-action"
                                                        data-tone="ignore"
                                                        data-testid={`file-companion-annotation-withdraw-${note.id}`}
                                                        disabled={Boolean(reviewingNoteID)}
                                                        onClick={() => { void reviewShareNote(note.id, "ignore"); }}
                                                    >{cs("改为忽略")}</button>
                                                </span>
                                            ) : null}
                                        </div>
                                    );
                                }) : (
                                    <p className="file-companion-annotations-empty">{cs("你的发言会进入讨论，同步给能看到这份分享的人。")}</p>
                                )}
                                </div>
                                ) : null}
                            </div>
                        ) : null}
                        <CompanionInputQueueTray
                            entries={queuedInputs.filter((entry) => entry.path === activeTab.path)}
                            lang={uiLang}
                            onRemove={dropQueuedInput}
                            onUpdateText={editQueuedInput}
                            onEditingChange={setQueueEditingPath}
                            onInject={injectQueuedInput}
                            busy={sendBusy}
                        />
                        <FileCompanionComposer
                            path={activeTab.path}
                            value={draftsByPathRef.current.get(activeTab.path) ?? activeTab.draft}
                            draftVersion={draftEpoch}
                            busy={sendBusy}
                            lang={uiLang}
                            onChange={handleDraftChange}
                            onSubmit={() => send()}
                            onQueue={queueCompanionText}
                            onCancel={() => { cancelGeneration(); }}
                        />
                    </section>
                </div>
            )}
            {view === "library" ? (
                <CompanionLibraryView
                    lang={uiLang}
                    activePath={active}
                    showToast={showToast}
                    onOpen={(path) => { void openPath(path, false, false, 0, true); setView("read"); }}
                    // The 打开文档 button adds to the list without leaving
                    // 文档管理. The document opens in a background tab the
                    // same way the title bar's picker opens it.
                    onAddLocal={(path) => openPath(path, false, false, 0, true)}
                    onExit={() => setView("read")}
                    onShareUpdated={(update) => { applyShareUpdateRef.current(update); }}
                    onListed={(listed) => applyLibraryListRef.current(listed)}
                    onShareProject={(path) => { setImportDialogLink(""); setShareDialogRow(null); setShareDialogPath(path); }}
                    onEditShare={(row) => { setImportDialogLink(""); setShareDialogRow(row); setShareDialogPath(row.path ?? ""); }}
                    onImportLink={(link) => { setImportDialogLink(link); setImportDialogOpen(true); }}
                    libraryDeleteGen={libraryDeleteGen}
                    // The list last accepted, including one that arrived while
                    // this screen was closed. The state snapshot is pushed only
                    // while the screen is mounted, so preferring it reopened on
                    // the pre-delete list and the removal tombstone hid a share
                    // the reader had imported again.
                    listedSnapshot={lastLibraryListRef.current ?? libraryListSnapshot}
                    onProjectDeleted={(path) => {
                        const key = companionSharePathKey(path);
                        if (!key) return;
                        const currentTabs = tabsRef.current;
                        const index = currentTabs.findIndex((item) => companionSharePathKey(item.path) === key);
                        if (index < 0) return;
                        const tab = currentTabs[index];
                        if (tab.kind === "web") {
                            void FileCompanionDiscardWebNote(tab.sessionId).catch(() => undefined);
                        } else {
                            void CancelFileCompanionTurn(tab.path).catch(() => undefined);
                        }
                        forgetIntro(tab.path);
                        releaseTalk(tab.path);
                        const rest = currentTabs.filter((item) => companionSharePathKey(item.path) !== key);
                        setTabs((current) => current.filter((item) => companionSharePathKey(item.path) !== key));
                        setActive((current) => {
                            if (companionSharePathKey(current) !== key) return current;
                            return rest[Math.max(0, Math.min(index, rest.length - 1))]?.path ?? "";
                        });
                    }}
                    dialogOpen={shareDialogOpen || importDialogOpen}
                />
            ) : null}
            {view === "groups" ? (
                <CompanionGroupsDialog
                    lang={uiLang}
                    showToast={showToast}
                    onClose={() => setView("read")}
                />
            ) : null}
            {shareDialogOpen ? (
                <CompanionShareDialog
                    key={shareDialogRow?.token || "create"}
                    lang={uiLang}
                    path={shareDialogPath}
                    name={shareDialogName}
                    share={shareDialogRow
                        ? (() => {
                            const latest = mineSharesByPath.get(companionSharePathKey(shareDialogPath));
                            // The title bar edits the first live share. 修改 on a
                            // card edits that card, even when the file has others.
                            return latest && latest.token === shareDialogRow.token ? latest : shareDialogRow;
                        })()
                        : null}
                    showToast={showToast}
                    onListed={(listed) => { applyLibraryListRef.current(listed); }}
                    libraryDeleteGen={libraryDeleteGen}
                    onAddShare={shareDialogPath ? () => { setShareDialogRow(null); } : undefined}
                    existingShares={mineShareLists.get(companionSharePathKey(shareDialogPath)) ?? []}
                    onClose={() => { setShareDialogPath(""); setShareDialogRow(null); }}
                />
            ) : null}
            {importDialogOpen ? (
                <CompanionImportDialog
                    lang={uiLang}
                    initialLink={importDialogLink}
                    showToast={showToast}
                    onOpen={(path) => { void openPath(path, false, false, 0, true); setView("read"); }}
                    onShareUpdated={(update) => { applyShareUpdateRef.current(update); }}
                    onListed={(listed) => { applyLibraryListRef.current(listed); }}
                    libraryDeleteGen={libraryDeleteGen}
                    onClose={() => { setImportDialogOpen(false); setImportDialogLink(""); }}
                />
            ) : null}
            {sharePasswordLink ? (
                <div ref={sharePasswordDialogRef} className={playerHost === "native" && playerTab ? "file-companion-share-password file-companion-share-password--beside-player" : "file-companion-share-password"} data-testid="file-companion-share-password" role="dialog" aria-modal="true" aria-labelledby="file-companion-share-password-title" aria-describedby="file-companion-share-password-hint">
                    <div
                        className="file-companion-dialog-scrim"
                        data-testid="file-companion-share-password-scrim"
                        onMouseDown={() => closeSharePassword()}
                    />
                    <form
                        className="file-companion-dialog-card file-companion-share-password-card"
                        autoComplete="off"
                        onSubmit={(event) => {
                            event.preventDefault();
                            submitSharePassword();
                        }}
                    >
                        <header className="file-companion-dialog-head">
                            <span className="file-companion-share-password-mark" aria-hidden="true">
                                <SharePasswordGlyph name="lock" />
                            </span>
                            <div className="file-companion-dialog-heading">
                                <h2 id="file-companion-share-password-title">{cs("输入分享密码")}</h2>
                            </div>
                            <p id="file-companion-share-password-hint" className="file-companion-dialog-sub">{cs("该文档为私密分享，需要密码才能导入。")}</p>
                        </header>
                        <div className="file-companion-dialog-body">
                            <section className="file-companion-dialog-section">
                                <div className="file-companion-share-password-field">
                                    <input
                                        ref={sharePasswordInputRef}
                                        className="file-companion-dialog-input"
                                        data-testid="file-companion-share-password-input"
                                        type={sharePasswordVisible ? "text" : "password"}
                                        aria-label={cs("分享密码")}
                                        aria-invalid={sharePasswordError ? true : undefined}
                                        aria-describedby={sharePasswordError ? "file-companion-share-password-error" : undefined}
                                        autoComplete="new-password"
                                        spellCheck={false}
                                        placeholder={cs("分享密码")}
                                        value={sharePasswordValue}
                                        readOnly={arxivBusy}
                                        onChange={(event) => {
                                            setSharePasswordValue(event.target.value);
                                            setSharePasswordError("");
                                        }}
                                    />
                                    <button
                                        type="button"
                                        className="file-companion-share-password-reveal"
                                        aria-label={sharePasswordVisible ? cs("隐藏密码") : cs("显示密码")}
                                        aria-pressed={sharePasswordVisible}
                                        disabled={arxivBusy}
                                        onMouseDown={(event) => {
                                            // Chromium focuses a button on mousedown. That blur
                                            // drops the caret, and the next characters never
                                            // reach the password field.
                                            event.preventDefault();
                                        }}
                                        onClick={() => {
                                            setSharePasswordVisible((shown) => !shown);
                                            sharePasswordInputRef.current?.focus();
                                        }}
                                    >
                                        <SharePasswordGlyph name={sharePasswordVisible ? "eye-off" : "eye"} />
                                    </button>
                                </div>
                                {sharePasswordError ? (
                                    <p className="file-companion-dialog-error" id="file-companion-share-password-error" data-testid="file-companion-share-password-error" data-state="error" role="status">{sharePasswordError}</p>
                                ) : null}
                            </section>
                        </div>
                        <footer className="file-companion-dialog-foot">
                            <div className="file-companion-dialog-actions">
                                <button type="button" className="file-companion-dialog-secondary" data-testid="file-companion-share-password-cancel" disabled={arxivBusy} onClick={closeSharePassword}>{cs("取消")}</button>
                                <button type="submit" className="file-companion-dialog-primary" data-testid="file-companion-share-password-confirm" disabled={arxivBusy} aria-busy={arxivBusy}>{arxivBusy ? cs("正在导入…") : cs("导入")}</button>
                            </div>
                        </footer>
                    </form>
                </div>
            ) : null}
            {arxivSearchOpen ? (
                <div
                    ref={arxivSearchDialogRef}
                    className={playerHost === "native" && playerTab ? "file-companion-arxiv-search file-companion-arxiv-search--beside-player" : "file-companion-arxiv-search"}
                    data-testid="file-companion-arxiv-search-dialog"
                    role="dialog"
                    aria-modal="true"
                    aria-labelledby="file-companion-arxiv-search-title"
                    aria-describedby="file-companion-arxiv-search-status"
                    aria-busy={arxivSearchBusy || arxivBusy}
                >
                    <div
                        className="file-companion-dialog-scrim"
                        data-testid="file-companion-arxiv-search-scrim"
                        onMouseDown={() => closeArxivSearch()}
                    />
                    <form
                        className="file-companion-dialog-card file-companion-arxiv-search-card"
                        onSubmit={(event) => {
                            event.preventDefault();
                            void runArxivSearch();
                        }}
                    >
                        <header className="file-companion-dialog-head">
                            <div className="file-companion-dialog-heading">
                                <h2 id="file-companion-arxiv-search-title">{cs("arXiv 文献检索")}</h2>
                                <p className="file-companion-dialog-sub">{cs("描述研究目标，检索公开预印本")}</p>
                            </div>
                            <button
                                type="button"
                                className="file-companion-dialog-x"
                                data-testid="file-companion-arxiv-search-close"
                                aria-label={cs("关闭")}
                                disabled={arxivBusy}
                                onClick={closeArxivSearch}
                            >
                                ×
                            </button>
                        </header>
                        <div className="file-companion-arxiv-search-bar">
                            <div className="file-companion-arxiv-search-row">
                                <span className="file-companion-arxiv-search-glyph" aria-hidden="true">
                                    <CompanionActionIcon name="paper" size={16} />
                                </span>
                                <textarea
                                    ref={arxivSearchInputRef}
                                    className="file-companion-dialog-input file-companion-arxiv-search-input"
                                    data-testid="file-companion-arxiv-search-input"
                                    aria-label={cs("研究目标、关键字或论文编号")}
                                    placeholder={cs("研究目标、关键字，或论文编号")}
                                    rows={3}
                                    value={arxivSearchQuery}
                                    readOnly={arxivSearchBusy || arxivBusy}
                                    spellCheck={false}
                                    onChange={(event) => {
                                        setArxivSearchQuery(event.target.value);
                                        setArxivSearchError("");
                                    }}
                                    onKeyDown={(event) => {
                                        if (event.key === "Enter" && (event.ctrlKey || event.metaKey)) {
                                            event.preventDefault();
                                            void runArxivSearch();
                                        }
                                    }}
                                />
                                <button
                                    type="submit"
                                    className="file-companion-dialog-primary"
                                    data-testid="file-companion-arxiv-search-go"
                                    disabled={arxivSearchBusy || arxivBusy}
                                    aria-busy={arxivSearchBusy}
                                >
                                    {arxivSearchBusy ? cs("检索中…") : cs("检索")}
                                </button>
                            </div>
                            <p
                                id="file-companion-arxiv-search-status"
                                className={arxivSearchError ? "file-companion-arxiv-search-status file-companion-arxiv-search-status--error" : "file-companion-arxiv-search-status"}
                                data-testid="file-companion-arxiv-search-status"
                                data-state={arxivSearchError ? "error" : "hint"}
                                role="status"
                            >
                                {companionArxivSearchStatus(arxivSearchError, arxivSearchQuery, arxivSearchFor, arxivSearched, arxivSearchHits.length, arxivSearchBusy, arxivSearchPaging, arxivSearchPage, arxivSearchTotal, arxivSearchPageSize, arxivSearchFallback)}
                            </p>
                            {arxivGoalCurrent && arxivSearchGroups.length > 0 && !(arxivSearchBusy && !arxivSearchPaging) ? (
                                <div className="file-companion-arxiv-search-plan" data-testid="file-companion-arxiv-search-groups">
                                    {arxivSearchInterpreted ? <p className="file-companion-arxiv-search-interpreted">{arxivSearchInterpreted}</p> : null}
                                    <ul className="file-companion-arxiv-search-groups">
                                        {arxivSearchGroups.map((group) => (
                                            <li key={`${group.category}:${group.terms.join("\u0000")}`} className="file-companion-arxiv-search-group">
                                                <span>{group.terms.join(" · ")}</span>
                                                {group.category ? <span className="file-companion-arxiv-hit-tag">{group.category}</span> : null}
                                            </li>
                                        ))}
                                    </ul>
                                </div>
                            ) : null}
                        </div>
                        {arxivSearchBusy && !arxivSearchPaging ? (
                            // The first search has nothing to show yet. Placeholder
                            // rows hold the list's shape so the card does not jump
                            // from an empty box to ten results.
                            <div className="file-companion-dialog-body" data-testid="file-companion-arxiv-search-skeleton" aria-hidden="true">
                                <ul className="file-companion-arxiv-hits">
                                    {[0, 1, 2, 3].map((row) => (
                                        <li key={row} className="file-companion-arxiv-skeleton">
                                            <span className="file-companion-arxiv-skeleton-line file-companion-arxiv-skeleton-line--title" />
                                            <span className="file-companion-arxiv-skeleton-line file-companion-arxiv-skeleton-line--meta" />
                                            <span className="file-companion-arxiv-skeleton-line file-companion-arxiv-skeleton-line--abstract" />
                                            <span className="file-companion-arxiv-skeleton-line file-companion-arxiv-skeleton-line--abstract-short" />
                                        </li>
                                    ))}
                                </ul>
                            </div>
                        ) : null}
                        {(arxivSearchPaging || !arxivSearchBusy) && arxivSearchHits.length > 0 ? (
                            <div className="file-companion-dialog-body" ref={arxivSearchListRef}>
                                <ul className="file-companion-arxiv-hits" aria-label={cs("搜索结果")}>
                                    {arxivSearchHits.map((hit, index) => {
                                        const opening = arxivOpeningId === hit.id;
                                        return (
                                            <li key={hit.id}>
                                                <button
                                                    type="button"
                                                    className="file-companion-arxiv-hit"
                                                    data-testid={`file-companion-arxiv-hit-${hit.id.replace(/[\\/]/g, "_")}`}
                                                    // aria-disabled rather than disabled: the global
                                                    // button:disabled rule dims the whole row and the
                                                    // generic button[aria-busy] rule draws its own
                                                    // spinner beside the citation. The click handler
                                                    // refuses while a download or a search is in flight.
                                                    aria-disabled={arxivSearchBusy || arxivBusy}
                                                    aria-busy={opening}
                                                    onClick={() => { void openArxivHit(hit.id); }}
                                                >
                                                    <span className="file-companion-arxiv-hit-index" aria-hidden="true">{(arxivSearchPage - 1) * arxivSearchPageSize + index + 1}</span>
                                                    <span className="file-companion-arxiv-hit-body">
                                                        <span className="file-companion-arxiv-hit-title">{hit.title}</span>
                                                        <span className="file-companion-arxiv-hit-meta">
                                                            <span className="file-companion-arxiv-hit-id">{hit.id}</span>
                                                            {hit.categories.map((category) => (
                                                                <span key={category} className="file-companion-arxiv-hit-tag">{category}</span>
                                                            ))}
                                                            {hit.published ? <span className="file-companion-arxiv-hit-date">{hit.published}</span> : null}
                                                        </span>
                                                        {hit.authors ? <span className="file-companion-arxiv-hit-authors">{hit.authors}</span> : null}
                                                        {hit.abstract ? <span className="file-companion-arxiv-hit-abstract">{hit.abstract}</span> : null}
                                                    </span>
                                                    <span className="file-companion-arxiv-hit-action">
                                                        {opening ? <span className="file-companion-arxiv-hit-status">{cs("正在下载…")}</span> : <span className="file-companion-arxiv-hit-open">{cs("打开")}</span>}
                                                    </span>
                                                </button>
                                            </li>
                                        );
                                    })}
                                </ul>
                            </div>
                        ) : null}
                        {!arxivSearchBusy && arxivSearched && arxivSearchHits.length === 0 && !arxivSearchError && arxivGoalCurrent ? (
                            // An empty list is a result, not a dead end. Naming the
                            // goal that came back empty is what makes it useful: the
                            // reader can see the box and the answer disagree, instead
                            // of reading a second copy of "no results". It belongs to
                            // the goal that produced it, so a keystroke drops it —
                            // the status line above is already back to its idle
                            // sentence, and the two must not disagree. A later page
                            // with no rows is a different fact: the earlier pages had
                            // papers, and 上一页 is how to get back to them.
                            <div className="file-companion-dialog-body" data-testid="file-companion-arxiv-search-empty">
                                <div className="file-companion-arxiv-empty">
                                    {arxivSearchPage <= 1 ? (
                                        <>
                                            <p className="file-companion-arxiv-empty-title">{companionFill(uiLang, "没有与「${query}」匹配的论文", { query: arxivSearchFor })}</p>
                                            <p className="file-companion-arxiv-empty-hint">{cs("换一种说法描述研究目标，或在上方输入 arXiv 编号（如 2510.16079）后检索。")}</p>
                                        </>
                                    ) : (
                                        <>
                                            <p className="file-companion-arxiv-empty-title">{cs("这一页没有论文")}</p>
                                            <p className="file-companion-arxiv-empty-hint">{cs("回到上一页继续查看。")}</p>
                                        </>
                                    )}
                                </div>
                            </div>
                        ) : null}
                        {arxivShowPager ? (
                            <div className="file-companion-arxiv-search-pager" data-testid="file-companion-arxiv-search-pager">
                                <button
                                    type="button"
                                    className="file-companion-dialog-secondary"
                                    data-testid="file-companion-arxiv-search-prev"
                                    disabled={arxivPrevDisabled}
                                    onClick={() => { void runArxivSearch(arxivSearchPage - 1); }}
                                >
                                    {cs("上一页")}
                                </button>
                                <button
                                    type="button"
                                    className="file-companion-dialog-secondary"
                                    data-testid="file-companion-arxiv-search-next"
                                    disabled={arxivNextDisabled}
                                    onClick={() => { void runArxivSearch(arxivSearchPage + 1); }}
                                >
                                    {cs("下一页")}
                                </button>
                            </div>
                        ) : null}
                    </form>
                </div>
            ) : null}
            <BotCollabChatHost lang={uiLang} />
        </div>
    );
}

export default function FileCompanionWindow({ askOnOpen = true }: { askOnOpen?: boolean } = {}) {
    return (
        <CompanionAppearanceProvider>
            <FileCompanionWindowBody askOnOpen={askOnOpen} />
        </CompanionAppearanceProvider>
    );
}
