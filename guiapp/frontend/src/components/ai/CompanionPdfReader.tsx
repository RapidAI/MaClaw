import React, { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from "react";
import { PreviewTaskResultFile, TranslateFileCompanionSelection } from "../../../wailsjs/go/main/App";
import { copyTextToClipboard } from "./AssistantReplyCopyButton";
import type { CodePreviewTheme } from "./FileTabBar";
import {
    isPdfInlineDataURL,
    isTaskResultPdfPreviewURL,
    localizeTaskResultPreviewError,
    objectURLFromPdfDataURL,
    taskResultPreviewURLRevision,
    type TaskResultPreviewPayload,
} from "./taskResultPreview";
import { useTalkQuoteOffer } from "../filecompanion/FileCompanionTalk";
import {
    loadPdfDrawings,
    newPdfDrawingId,
    savePdfDrawings,
    subscribePdfDrawings,
    type PdfDrawing,
    type PdfDrawingTool,
} from "../filecompanion/pdfDrawings";
import {
    COMPANION_DRAWING_INK,
    CompanionDrawingLayer,
    type CompanionDrawTool,
} from "../filecompanion/CompanionDrawingLayer";
import {
    PDF_MARK_COLORS,
    loadPdfMarks,
    newPdfMarkId,
    pdfMarkFill,
    pdfMarkPathKey,
    savePdfMarks,
    subscribePdfMarks,
    type PdfMark,
    type PdfMarkColor,
    type PdfMarkRect,
} from "../filecompanion/pdfMarks";
import {
    PDF_BOOKMARK_COLORS,
    PDF_BOOKMARK_LIMIT,
    PDF_BOOKMARK_TICK_LANE_PX,
    PDF_BOOKMARK_TICK_PX,
    PDF_BOOKMARK_TICK_WIDTH_PX,
    loadPdfBookmarks,
    newPdfBookmarkId,
    pdfBookmarkFill,
    pdfBookmarkInk,
    pdfBookmarkLayoutMoved,
    pdfBookmarkScrollIsReader,
    pdfBookmarkScrollTop,
    pdfBookmarkTickLanes,
    pdfBookmarkTickTop,
    savePdfBookmarks,
    subscribePdfBookmarks,
    type PdfBookmark,
    type PdfBookmarkColor,
} from "../filecompanion/pdfBookmarks";
import {
    countPdfOutlineItems,
    defaultExpandedOutlineIds,
    extractPdfOutline,
    findActiveOutlineId,
    findOutlineAncestorIds,
    flattenPdfOutline,
    resolveVisibleOutlineId,
    type PdfOutlineItem,
    type PdfRawOutlineNode,
} from "../filecompanion/pdfOutline";
import {
    beginPdfTranslation,
    failPdfTranslation,
    finishPdfTranslation,
    clampPdfTranslationPlace,
    loadPdfTranslationDrafts,
    capPdfAnnotationDraft,
    clipPdfAnnotationBody,
    clipPdfAnnotationName,
    loadPdfTranslations,
    newPdfTranslationId,
    notifyPdfAnnotationsChanged,
    PDF_ANNOTATION_NAME_LIMIT,
    pdfAnnotationName,
    pdfTranslationError,
    pdfTranslationPlace,
    rememberPdfTranslationPlace,
    savePdfTranslations,
    subscribePdfTranslations,
    type PdfTranslation,
    type PdfTranslationDraft,
    type PdfTranslationPlace,
    type PdfTranslationSize,
} from "../filecompanion/pdfTranslations";
import { subscribeCompanionReaderState } from "../filecompanion/companionReaderState";
import { useCompanionTouchZoom, COMPANION_MIN_ZOOM, COMPANION_MAX_ZOOM, formatCompanionZoomPercent } from "../filecompanion/useCompanionTouchZoom";
import { normalizeLang } from "../../i18n/langSelect";
import { tailText } from "../../i18n/mnTail";
import { DocumentFindBar } from "./DocumentFindBar";
import { findInFolded, findSlice, foldFindSources, pdfFindSources, scrollMatchIntoScroller, type FindPart, type FoldedText } from "./documentFind";

export interface CompanionPdfReaderProps {
    absPath: string;
    dataUrl?: string;
    previewUrl?: string;
    /** Size and mtime of a file rewritten at the same path. */
    revision?: string;
    theme: CodePreviewTheme;
    lang: string;
    /** Latest text selection inside the PDF, for 科研 → 导出选中片段. */
    onPdfSelection?: (text: string, page: number) => void;
    /** The selection menu asks the companion to open its snippet export dialog. */
    onExportSelection?: (text: string, page: number) => void;
}

type PdfTextItem = { str?: string; transform?: number[]; width?: number; height?: number; hasEOL?: boolean };

type PdfFindHit = { page: number; parts: FindPart[] };

type PdfFindPart = FindPart & { hit: number };

type PdfViewport = { width: number; height: number; scale: number; transform: number[] };

type PdfPage = {
    getViewport: (params: { scale: number }) => PdfViewport;
    getTextContent: () => Promise<{ items: PdfTextItem[] }>;
    render: (params: { canvasContext: CanvasRenderingContext2D; viewport: PdfViewport }) => { promise: Promise<void>; cancel: () => void };
};

type PdfDocument = {
    numPages: number;
    getPage: (page: number) => Promise<PdfPage>;
    getOutline?: () => Promise<PdfRawOutlineNode[] | null>;
    getDestination?: (dest: string) => Promise<unknown[] | null>;
    getPageIndex?: (ref: unknown) => Promise<number>;
    destroy?: () => Promise<void> | void;
};

type PdfLoadingTask = { promise: Promise<PdfDocument>; destroy: () => void };

type SelectionPart = { page: number; rects: PdfMarkRect[]; text: string; clipped?: boolean };

type MenuState = {
    x: number;
    y: number;
    hitId: string;
    hitNoteId: string;
    hitNoteKind: "" | "annotation" | "translation";
    hitMark: PdfMark | null;
    hitBookmarkId: string;
    anchor: { page: number; x: number; y: number } | null;
    parts: SelectionPart[];
};

type ShownTranslation = PdfTranslation & { pending?: boolean };

const NO_PDF_PAGE_ROWS: never[] = [];

function samePdfPageData(left: unknown, right: unknown): boolean {
    if (Object.is(left, right)) return true;
    if (Array.isArray(left) || Array.isArray(right)) {
        if (!Array.isArray(left) || !Array.isArray(right) || left.length !== right.length) return false;
        return left.every((item, index) => samePdfPageData(item, right[index]));
    }
    if (!left || !right || typeof left !== "object" || typeof right !== "object") return false;
    const leftRecord = left as Record<string, unknown>;
    const rightRecord = right as Record<string, unknown>;
    const leftKeys = Object.keys(leftRecord);
    const rightKeys = Object.keys(rightRecord);
    return leftKeys.length === rightKeys.length && leftKeys.every((key) => (
        Object.prototype.hasOwnProperty.call(rightRecord, key) && samePdfPageData(leftRecord[key], rightRecord[key])
    ));
}

function samePdfPageRows<T>(left: T[], right: T[]): boolean {
    return left === right || (left.length === right.length && left.every((row, index) => samePdfPageData(row, right[index])));
}

function pdfPageOpenNote(pageNumber: number, notes: ShownTranslation[], openNoteId: string): string {
    return notes.some((note) => note.id === openNoteId && note.parts[0]?.page === pageNumber) ? openNoteId : "";
}

function groupPdfPageRows<T extends { page: number }>(rows: T[]): Map<number, T[]> {
    const grouped = new Map<number, T[]>();
    for (const row of rows) {
        const pageRows = grouped.get(row.page);
        if (pageRows) pageRows.push(row);
        else grouped.set(row.page, [row]);
    }
    return grouped;
}

function groupPdfNotesByPage(rows: ShownTranslation[]): Map<number, ShownTranslation[]> {
    const grouped = new Map<number, ShownTranslation[]>();
    for (const row of rows) {
        const pages = new Set(row.parts.map((part) => part.page));
        for (const page of pages) {
            const pageRows = grouped.get(page);
            if (pageRows) pageRows.push(row);
            else grouped.set(page, [row]);
        }
    }
    return grouped;
}

const PDF_TRANSLATE_CHARS = 4000;

function clipTranslateText(text: string): string {
    const chars = Array.from(text);
    if (chars.length <= PDF_TRANSLATE_CHARS) return text;
    return chars.slice(0, PDF_TRANSLATE_CHARS).join("");
}

const PDF_COLOR_NAME: Record<PdfMarkColor, { en: string; zh: string; mn: string }> = {
    yellow: { en: "Yellow", zh: "黄色", mn: "Шар" },
    green: { en: "Green", zh: "绿色", mn: "Ногоон" },
    blue: { en: "Blue", zh: "蓝色", mn: "Цэнхэр" },
    pink: { en: "Pink", zh: "粉色", mn: "Ягаан" },
};

const PDF_BOOKMARK_COLOR_NAME: Record<PdfBookmarkColor, { en: string; zh: string; mn: string }> = {
    yellow: { en: "Yellow", zh: "黄色", mn: "Шар" },
    orange: { en: "Orange", zh: "橙色", mn: "Улбар шар" },
    red: { en: "Red", zh: "红色", mn: "Улаан" },
    pink: { en: "Pink", zh: "粉色", mn: "Ягаан" },
    purple: { en: "Purple", zh: "紫色", mn: "Нил ягаан" },
    blue: { en: "Blue", zh: "蓝色", mn: "Цэнхэр" },
    teal: { en: "Teal", zh: "青色", mn: "Номин" },
    green: { en: "Green", zh: "绿色", mn: "Ногоон" },
};

function pdfReaderText(lang: string, en: string, zh: string, mn: string): string {
    if (normalizeLang(lang) === "mn") return mn;
    return tailText(lang, en, zh);
}

function pdfBookmarkSwatchLabel(id: PdfBookmarkColor, lang: string): string {
    const color = PDF_BOOKMARK_COLOR_NAME[id];
    return pdfReaderText(lang, `${color.en} bookmark`, `${color.zh}书签`, `${color.mn} хавчуурга`);
}

function pdfBookmarkChipLabel(lang: string, bookmark: PdfBookmark): string {
    return pdfReaderText(
        lang,
        `Page ${bookmark.page}, ${bookmark.name}`,
        `第 ${bookmark.page} 页，${bookmark.name}`,
        `${bookmark.page}-р хуудас, ${bookmark.name}`,
    );
}

function pdfAnnotationChipLabel(lang: string, note: PdfTranslation): string {
    const page = note.parts[0]?.page ?? 1;
    const name = pdfAnnotationName(note);
    return pdfReaderText(
        lang,
        `Page ${page}, ${name}`,
        `第 ${page} 页，${name}`,
        `${page}-р хуудас, ${name}`,
    );
}

/** A paper ribbon with a swallowtail, hung from the marked line. */
function PdfBookmarkRibbon({ color }: { color: PdfBookmarkColor }) {
    const fill = pdfBookmarkFill(color);
    const ink = pdfBookmarkInk(color);
    return (
        <svg viewBox="0 0 16 40" aria-hidden="true" focusable="false">
            <path
                d="M.8.8h14.4V28L8 38.5.8 28Z"
                fill={fill}
                stroke={ink}
                strokeWidth="1.2"
                strokeLinejoin="round"
            />
            <path d="M2.15 1.8h3.15V26.6H2.15Z" fill="#fff" opacity=".5" />
            <path d="M8 2.2v26" stroke={ink} strokeWidth=".7" opacity=".4" />
        </svg>
    );
}

function pdfSwatchLabel(id: PdfMarkColor, lang: string, kind: "highlight" | "pen"): string {
    const color = PDF_COLOR_NAME[id];
    if (normalizeLang(lang) === "mn") {
        return kind === "pen" ? `${color.mn} үзэг` : `${color.mn} тодотгол`;
    }
    return kind === "pen"
        ? tailText(lang, `${color.en} pen`, `${color.zh}笔`)
        : tailText(lang, `${color.en} highlight`, `${color.zh}高亮`);
}

function translateErrorText(err: unknown, lang: string): string {
    const raw = err instanceof Error ? err.message : String(err ?? "");
    const text = raw.trim();
    const say = (en: string, zh: string) => tailText(lang, en, zh);
    if (!text || text === "翻译失败，请稍后重试") {
        return say("Translation failed. Please try again later.", "翻译失败，请稍后重试");
    }
    if (text.includes("path is outside the open file") || text === "这个文件没有打开") {
        return say("This file is not open", "这个文件没有打开");
    }
    if (text.includes("file companion is not running") || text === "伴读还没有打开") {
        return say("File companion is not open", "伴读还没有打开");
    }
    if (text.includes("MaClaw Hub login is required") || text === "需要先在主窗口登录") {
        return say("Sign in from the main window first", "需要先在主窗口登录");
    }
    if (
        text.includes("LLM_SERVICE_CREDITS_INSUFFICIENT_FOR_REQUEST")
        || /insufficient credits/i.test(text)
        || text === "本次请求额度不足"
    ) {
        return say("Insufficient credits for this request", "本次请求额度不足");
    }
    if (text === "没有得到译文") {
        return say("No translation was returned", "没有得到译文");
    }
    return text;
}

function pendingTranslation(draft: PdfTranslationDraft | undefined): ShownTranslation | null {
    if (!draft) return null;
    const place = pdfTranslationPlace(draft.id);
    return { id: draft.id, text: draft.text, translation: "", parts: draft.parts, pending: true, ...(place ? { place } : {}) };
}

function pdfjsPublicUrl(path: string): string {
    const base = import.meta.env.BASE_URL || "./";
    const root = base.endsWith("/") ? base : `${base}/`;
    return new URL(`${root}pdfjs/${path}`, window.location.href).href;
}

function multiplyTransform(m1: number[], m2: number[]): number[] {
    const [a1, b1, c1, d1, e1, f1] = m1;
    const [a2, b2, c2, d2, e2, f2] = m2;
    return [
        a1 * a2 + c1 * b2,
        b1 * a2 + d1 * b2,
        a1 * c2 + c1 * d2,
        b1 * c2 + d1 * d2,
        a1 * e2 + c1 * f2 + e1,
        b1 * e2 + d1 * f2 + f1,
    ];
}

function textBox(item: PdfTextItem, viewport: PdfViewport): React.CSSProperties | null {
    const source = item.transform;
    if (!source || source.length < 6) return null;
    const tx = multiplyTransform(viewport.transform, source);
    const fontHeight = Math.hypot(tx[2], tx[3]) || Math.hypot(tx[0], tx[1]) || 12;
    const style: React.CSSProperties = {
        position: "absolute",
        left: tx[4],
        top: tx[5] - fontHeight,
        fontSize: fontHeight,
        lineHeight: 1,
        color: "transparent",
        whiteSpace: "pre",
        transformOrigin: "0 0",
        cursor: "text",
    };
    const base = Math.hypot(source[0], source[1]) || fontHeight;
    if (item.width && base > 0) {
        const width = (item.width / base) * Math.hypot(tx[0], tx[1]);
        if (width > 0) style.width = width;
    }
    return style;
}

function findHitStyle(item: PdfTextItem, viewport: PdfViewport, start: number, end: number): React.CSSProperties | null {
    const text = String(item.str || "");
    const source = item.transform;
    if (!text || !source || source.length < 6 || end <= start || start < 0 || end > text.length) return null;
    const tx = multiplyTransform(viewport.transform, source);
    const advance = Math.hypot(tx[0], tx[1]);
    const perpendicular = Math.hypot(tx[2], tx[3]);
    const fontHeight = perpendicular || advance || 12;
    const base = Math.hypot(source[0], source[1]) || fontHeight;
    const runWidth = item.width && base > 0 ? (item.width / base) * (advance || fontHeight) : 0;
    const { lead, slice } = findSlice(text, start, end);
    const sliceWidth = Math.max(1, runWidth > 0 ? runWidth * slice : fontHeight * (end - start) * 0.5);
    const ux = advance > 0 ? tx[0] / advance : 1;
    const uy = advance > 0 ? tx[1] / advance : 0;
    const px = perpendicular > 0 ? tx[2] / perpendicular : 0;
    const py = perpendicular > 0 ? tx[3] / perpendicular : -1;
    const x1 = tx[4] + ux * (runWidth > 0 ? runWidth * lead : 0);
    const y1 = tx[5] + uy * (runWidth > 0 ? runWidth * lead : 0);
    const x2 = x1 + ux * sliceWidth;
    const y2 = y1 + uy * sliceWidth;
    const x3 = x1 + px * fontHeight;
    const y3 = y1 + py * fontHeight;
    const x4 = x2 + px * fontHeight;
    const y4 = y2 + py * fontHeight;
    const left = Math.min(x1, x2, x3, x4);
    const top = Math.min(y1, y2, y3, y4);
    return {
        position: "absolute",
        left,
        top,
        width: Math.max(1, Math.max(x1, x2, x3, x4) - left),
        height: Math.max(1, Math.max(y1, y2, y3, y4) - top),
    };
}

function clampRect(rect: PdfMarkRect): PdfMarkRect | null {
    const x = Math.min(1, Math.max(0, rect.x));
    const y = Math.min(1, Math.max(0, rect.y));
    const right = Math.min(1, Math.max(x, rect.x + rect.w));
    const bottom = Math.min(1, Math.max(y, rect.y + rect.h));
    if (right - x < 0.001 || bottom - y < 0.001) return null;
    return { x, y, w: right - x, h: bottom - y };
}

type SelectionBox = { left: number; top: number; right: number; bottom: number; space?: boolean };

function selectionBox(rect: { left: number; top: number; right: number; bottom: number }): SelectionBox | null {
    if (rect.right - rect.left < 0.5 || rect.bottom - rect.top < 0.5) return null;
    return { left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom };
}

function boxMid(box: SelectionBox): number {
    return (box.top + box.bottom) / 2;
}

function horizontalGap(a: SelectionBox, b: SelectionBox): number {
    if (a.right < b.left) return b.left - a.right;
    if (b.right < a.left) return a.left - b.right;
    return 0;
}

// A parent quad from Range.getClientRects covers several line boxes. A tall
// formula line covers none, so height alone must not drop it.
function dropContainerBoxes(boxes: SelectionBox[]): SelectionBox[] {
    if (boxes.length < 2) return boxes;
    const heights = boxes.map((box) => box.bottom - box.top).sort((a, b) => a - b);
    const median = heights[Math.floor((heights.length - 1) / 2)];
    const kept = boxes.filter((box) => {
        if (box.bottom - box.top <= median * 2) return true;
        let covered = 0;
        for (const other of boxes) {
            if (other === box) continue;
            const encloses = box.top <= other.top + 1
                && box.bottom >= other.bottom - 1
                && box.left <= other.left + 1
                && box.right >= other.right - 1
                && box.bottom - box.top > other.bottom - other.top + 1;
            if (encloses && ++covered >= 2) return false;
        }
        return true;
    });
    return kept.length > 0 ? kept : boxes;
}

function unionBoxes(boxes: SelectionBox[]): SelectionBox {
    let left = boxes[0].left;
    let right = boxes[0].right;
    let top = boxes[0].top;
    let bottom = boxes[0].bottom;
    for (let i = 1; i < boxes.length; i += 1) {
        const box = boxes[i];
        left = Math.min(left, box.left);
        right = Math.max(right, box.right);
        top = Math.min(top, box.top);
        bottom = Math.max(bottom, box.bottom);
    }
    return { left, top, right, bottom };
}

// pdf.js keeps a gap inside a run only up to 0.6em (SPACE_IN_FLOW_MAX_FACTOR).
// Anything wider is its own whitespace run, and that run fills the gutter so
// the boxes on either side look adjacent. A gap counts as a gutter when it is
// wider than a word space and wider than the other gaps on that baseline.
// Equal stretched gaps are justification and stay one line.
function isColumnBreak(ordered: SelectionBox[], gaps: number[], index: number): boolean {
    const gap = gaps[index];
    const prev = ordered[index];
    const box = ordered[index + 1];
    const limit = 0.75 * Math.min(prev.bottom - prev.top, box.bottom - box.top);
    if (gap <= limit) return false;
    if (gaps.length < 3) return true;
    const others: number[] = [];
    for (let i = 0; i < gaps.length; i += 1) {
        if (i !== index) others.push(gaps[i]);
    }
    others.sort((a, b) => a - b);
    const median = others[Math.floor((others.length - 1) / 2)];
    return gap > median + 1;
}

function splitBaseline(boxes: SelectionBox[]): SelectionBox[] {
    const ordered = [...boxes].sort((a, b) => a.left - b.left || a.top - b.top);
    const content = ordered.filter((box) => !box.space);
    if (content.length < 2) return content;
    const gaps: number[] = [];
    for (let i = 1; i < content.length; i += 1) gaps.push(horizontalGap(content[i - 1], content[i]));
    const parts: SelectionBox[][] = [[content[0]]];
    for (let i = 0; i < gaps.length; i += 1) {
        if (isColumnBreak(content, gaps, i)) parts.push([content[i + 1]]);
        else parts[parts.length - 1].push(content[i + 1]);
    }
    return parts.map(unionBoxes);
}

// One PDF line is many runs, and the two columns of a page share a baseline.
// The shorter band is the match. A tall formula must not swallow the next line,
// and the stored midline stays put so tight lines cannot chain.
function mergeTextLineBoxes(boxes: SelectionBox[]): SelectionBox[] {
    const sorted = [...boxes].sort((a, b) => boxMid(a) - boxMid(b) || a.left - b.left);
    const groups: Array<{ mid: number; band: number; boxes: SelectionBox[] }> = [];
    for (const box of sorted) {
        const mid = boxMid(box);
        const band = (box.bottom - box.top) * 0.45;
        let group: (typeof groups)[number] | undefined;
        for (let i = groups.length - 1; i >= 0; i -= 1) {
            const item = groups[i];
            // No earlier line can match once the gap exceeds this box's own band.
            if (mid - item.mid > band) break;
            if (mid - item.mid <= Math.min(item.band, band)) {
                group = item;
                break;
            }
        }
        if (!group) {
            groups.push({ mid, band, boxes: [box] });
            continue;
        }
        group.boxes.push(box);
    }
    const lines: SelectionBox[] = [];
    for (const group of groups) lines.push(...splitBaseline(group.boxes));
    return lines;
}

// The span's border box is the PDF run. A character offset clips that width.
// Calling getClientRects on the sub-range is what drops later lines.
function spanSelectionBox(range: Range, span: HTMLElement): SelectionBox | null {
    const whole = selectionBox(span.getBoundingClientRect());
    if (!whole) return null;
    const text = span.firstChild;
    if (!text || text.nodeType !== Node.TEXT_NODE) return whole;
    const length = (text as Text).length;
    if (length <= 0) return whole;
    let start = 0;
    let end = length;
    if (range.startContainer === text) start = Math.min(Math.max(range.startOffset, 0), length);
    if (range.endContainer === text) end = Math.min(Math.max(range.endOffset, 0), length);
    if (end <= start) return null;
    if (start === 0 && end === length) return whole;
    const width = whole.right - whole.left;
    const left = whole.left + width * (start / length);
    const right = whole.left + width * (end / length);
    if (right - left < 0.5) return null;
    return { left, top: whole.top, right, bottom: whole.bottom };
}

// A whitespace run wider than an in-flow space is the gap itself, not a word.
function wideSpaceRun(span: HTMLElement, box: SelectionBox): boolean {
    const text = span.textContent ?? "";
    if (!text || !/^[\s\u00a0]+$/.test(text)) return false;
    return box.right - box.left > (box.bottom - box.top) * 0.6;
}

// contains() first. A range mock that only names the span would reject the page.
function rangeHitsPage(range: Range, page: HTMLElement): boolean {
    const start = range.startContainer;
    const end = range.endContainer;
    if (start && page.contains(start)) return true;
    if (end && end !== start && page.contains(end)) return true;
    if (typeof range.intersectsNode !== "function") return true;
    try {
        return range.intersectsNode(page);
    } catch {
        return true;
    }
}

function selectionLineBoxes(range: Range, page: HTMLElement): SelectionBox[] {
    const spans = page.querySelectorAll<HTMLElement>(".companion-pdf-text span");
    const boxes: SelectionBox[] = [];
    if (typeof range.intersectsNode === "function" && spans.length > 0) {
        let seen = false;
        for (const span of spans) {
            let hit = false;
            let threw = false;
            try {
                hit = range.intersectsNode(span);
            } catch {
                threw = true;
            }
            // Spans follow the range. After the first hit, the next miss is the end.
            if (!hit) {
                if (seen && !threw) break;
                continue;
            }
            seen = true;
            const box = spanSelectionBox(range, span);
            if (!box) continue;
            if (wideSpaceRun(span, box)) box.space = true;
            boxes.push(box);
        }
    }
    if (boxes.length > 0) return mergeTextLineBoxes(boxes);
    // A parent quad only shows up in Range.getClientRects. A span box is one run.
    const raw: SelectionBox[] = [];
    for (const rect of range.getClientRects()) {
        const box = selectionBox(rect);
        if (box) raw.push(box);
    }
    return mergeTextLineBoxes(dropContainerBoxes(raw));
}

function selectionParts(root: HTMLElement): SelectionPart[] {
    const selection = window.getSelection();
    if (!selection || selection.isCollapsed || selection.rangeCount < 1) return [];
    // Highlight storage still trims this to 500 characters. Translation uses
    // the same string once, so a longer selection is not cut off first.
    const raw = selection.toString().replace(/\s+/g, " ").trim();
    const text = clipTranslateText(raw);
    const clipped = Array.from(raw).length > PDF_TRANSLATE_CHARS;
    const range = selection.getRangeAt(0);
    const parts: SelectionPart[] = [];
    root.querySelectorAll<HTMLElement>("[data-pdf-page]").forEach((page) => {
        const pageNumber = Number(page.dataset.pdfPage);
        if (!pageNumber || !rangeHitsPage(range, page)) return;
        const box = page.getBoundingClientRect();
        if (box.width < 1 || box.height < 1) return;
        const rects: PdfMarkRect[] = [];
        for (const item of selectionLineBoxes(range, page)) {
            const left = Math.max(item.left, box.left);
            const right = Math.min(item.right, box.right);
            const top = Math.max(item.top, box.top);
            const bottom = Math.min(item.bottom, box.bottom);
            if (right - left < 0.5 || bottom - top < 0.5) continue;
            const rect = clampRect({
                x: (left - box.left) / box.width,
                y: (top - box.top) / box.height,
                w: (right - left) / box.width,
                h: (bottom - top) / box.height,
            });
            if (rect) rects.push(rect);
        }
        if (rects.length > 0) parts.push(clipped ? { page: pageNumber, rects, text, clipped: true } : { page: pageNumber, rects, text });
    });
    return parts;
}

function markAt(marks: PdfMark[], page: number, x: number, y: number): PdfMark | null {
    for (let i = marks.length - 1; i >= 0; i -= 1) {
        const mark = marks[i];
        if (mark.page !== page) continue;
        if (mark.rects.some((rect) => x >= rect.x && y >= rect.y && x <= rect.x + rect.w && y <= rect.y + rect.h)) return mark;
    }
    return null;
}

type PdfMenuGlyphKind = "highlight" | "translate" | "copy" | "check" | "close" | "erase" | "note" | "pen" | "trash" | "bookmark" | "discard";

function PdfMenuGlyph({ kind }: { kind: PdfMenuGlyphKind }) {
    if (kind === "highlight") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <rect x="3" y="14" width="11" height="3.6" rx="1" fill="#ffe08a" stroke="none" />
                <path d="M14.2 12.8 18.8 8.2 21 10.4 16.4 15H14.2z" />
            </svg>
        );
    }
    if (kind === "translate") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M2 5h12" />
                <path d="M7 2v3" />
                <path d="m5 8 6 6" />
                <path d="m4 14 6-6 2-3" />
                <path d="m22 22-5-10-5 10" />
                <path d="M14 18h6" />
            </svg>
        );
    }
    if (kind === "copy") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <rect x="9" y="9" width="11" height="11" rx="2" />
                <path d="M15 5.5A1.5 1.5 0 0 0 13.5 4H6a2 2 0 0 0-2 2v7.5A1.5 1.5 0 0 0 5.5 15" />
            </svg>
        );
    }
    if (kind === "check") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="m5 12.5 4.5 4.5L19 7.5" />
            </svg>
        );
    }
    if (kind === "close") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" aria-hidden="true">
                <path d="m6 6 12 12" />
                <path d="m18 6-12 12" />
            </svg>
        );
    }
    if (kind === "bookmark") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M7 4h10a1 1 0 0 1 1 1v15l-6-3.2L6 20V5a1 1 0 0 1 1-1z" />
            </svg>
        );
    }
    if (kind === "erase") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="m7 21-4.3-4.3c-1-1-1-2.5 0-3.4l9.6-9.6c1-1 2.5-1 3.4 0l5.6 5.6c1 1 1 2.5 0 3.4L13 21" />
                <path d="M22 21H7" />
                <path d="m5 11 9 9" />
            </svg>
        );
    }
    if (kind === "trash") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M5.5 6h13" />
                <path d="M9.5 6V4.3h5V6" />
                <path d="m7.2 6 .8 13a1.8 1.8 0 0 0 1.8 1.7h4.4a1.8 1.8 0 0 0 1.8-1.7l.8-13" />
                <path d="M10.2 9.5v8" />
                <path d="M13.8 9.5v8" />
            </svg>
        );
    }
    if (kind === "pen") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="m14 5 5 5-8.5 8.5a2 2 0 0 1-2.8 0l-2.2-2.2a2 2 0 0 1 0-2.8z" />
                <path d="m8.5 10.5 5 5" />
            </svg>
        );
    }
    if (kind === "discard") {
        return (
            <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                <path d="M9 7 4 12l5 5" />
                <path d="M4 12h8.5a5 5 0 0 1 5 5" />
            </svg>
        );
    }
    return (
        <svg className="companion-pdf-menu-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
            <path d="M4.5 4.5h15v11h-8.5L7 19.5v-4H4.5z" />
            <path d="M7.5 8.5h9" />
            <path d="M7.5 11.5h6" />
        </svg>
    );
}

function noteAt(notes: PdfTranslation[], page: number, x: number, y: number): PdfTranslation | null {
    for (let i = notes.length - 1; i >= 0; i -= 1) {
        const note = notes[i];
        const part = note.parts.find((item) => item.page === page);
        if (!part) continue;
        if (part.rects.some((rect) => x >= rect.x && y >= rect.y && x <= rect.x + rect.w && y <= rect.y + rect.h)) return note;
    }
    return null;
}

/** Selection text shown as a quote in the menu head. One line of context is
 *  enough to confirm the right phrase; the rest stays in the selection. */
function menuQuote(text: string): string {
    const line = text.replace(/\s+/g, " ").trim();
    const chars = Array.from(line);
    return chars.length > 96 ? `${chars.slice(0, 96).join("")}…` : line;
}

type PdfSelectionMenuProps = {
    lang: string;
    state: MenuState;
    selectionText: string;
    bookmarkName: string;
    bookmarkColorId: PdfBookmarkColor;
    noteName: string;
    noteEditable: boolean;
    onTranslate: () => void;
    onCopy: () => void;
    onExportSelection?: () => void;
    onPaint: (color: PdfMarkColor) => void;
    onAnnotate: (text: string) => void;
    onAddBookmark: (name: string, color: PdfBookmarkColor) => void;
    onRenameBookmark: (name: string, color: PdfBookmarkColor) => void;
    onDeleteBookmark: () => void;
    onRenameNote: (name: string) => void;
    onClearNote: () => void;
    onClearMark: () => void;
    onClose: () => void;
};

const MENU_VIEWPORT_GAP = 8;

/**
 * Right-click menu for the reader. It is a real menu: focus lands on the first
 * item, arrows move between items, and it never renders past the window edge.
 */
function PdfSelectionMenu({
    lang,
    state,
    selectionText,
    bookmarkName,
    bookmarkColorId,
    noteName,
    noteEditable,
    onTranslate,
    onCopy,
    onExportSelection,
    onPaint,
    onAnnotate,
    onAddBookmark,
    onRenameBookmark,
    onDeleteBookmark,
    onRenameNote,
    onClearNote,
    onClearMark,
    onClose,
}: PdfSelectionMenuProps) {
    const rootRef = useRef<HTMLDivElement>(null);
    const [place, setPlace] = useState({ left: state.x, top: state.y });
    const [annotationOpen, setAnnotationOpen] = useState(false);
    const [annotationText, setAnnotationText] = useState("");
    const [bookmarkEditor, setBookmarkEditor] = useState<"" | "add" | "rename">("");
    const [bookmarkDraft, setBookmarkDraft] = useState("");
    const [bookmarkColor, setBookmarkColor] = useState<PdfBookmarkColor>("yellow");
    const [noteEditor, setNoteEditor] = useState(false);
    const [noteDraft, setNoteDraft] = useState("");

    useLayoutEffect(() => {
        const root = rootRef.current;
        if (!root) return;
        const measure = () => {
            const box = root.getBoundingClientRect();
            const width = box.width || root.offsetWidth;
            const height = box.height || root.offsetHeight;
            const maxLeft = Math.max(MENU_VIEWPORT_GAP, window.innerWidth - width - MENU_VIEWPORT_GAP);
            const maxTop = Math.max(MENU_VIEWPORT_GAP, window.innerHeight - height - MENU_VIEWPORT_GAP);
            const left = Math.min(Math.max(MENU_VIEWPORT_GAP, state.x), maxLeft);
            const top = Math.min(Math.max(MENU_VIEWPORT_GAP, state.y), maxTop);
            setPlace((current) => (current.left === left && current.top === top ? current : { left, top }));
        };
        measure();
        window.addEventListener("resize", measure);
        return () => window.removeEventListener("resize", measure);
    }, [state.x, state.y, selectionText, state.hitId, state.hitNoteId, state.hitBookmarkId, annotationOpen, bookmarkEditor, noteEditor]);

    useEffect(() => {
        rootRef.current?.querySelector<HTMLElement>('[role="menuitem"]')?.focus({ preventScroll: true });
    }, []);

    // The page moves under a fixed menu, so the menu would point at nothing.
    // Scrolling inside the menu itself must not close it.
    useEffect(() => {
        const onScroll = (event: Event) => {
            const target = event.target as Node | null;
            if (target && rootRef.current?.contains(target)) return;
            onClose();
        };
        window.addEventListener("scroll", onScroll, true);
        return () => window.removeEventListener("scroll", onScroll, true);
    }, [onClose]);

    // A mouse press runs the action and closes the menu, so the click that
    // follows must not run it a second time. A press that already acted is
    // recorded here; the click handler consumes it and returns.
    const pressHandledRef = useRef<EventTarget | null>(null);
    const sendTalk = useTalkQuoteOffer();
    const talkPage = state.parts[0]?.page ?? state.anchor?.page ?? 0;

    const activate = (action: () => void) => ({
        onMouseDown: (event: React.MouseEvent) => {
            if (event.button !== 0) return;
            // Run on press, like a native menu, before the outside-click
            // listener in the reader sees the same event.
            event.preventDefault();
            event.stopPropagation();
            pressHandledRef.current = event.currentTarget;
            action();
        },
        onClick: (event: React.MouseEvent) => {
            if (pressHandledRef.current === event.currentTarget) {
                pressHandledRef.current = null;
                return;
            }
            // Keyboard activation (Enter/Space) arrives as a detail-0 click.
            event.preventDefault();
            action();
        },
    });

    const onKeyDown = (event: React.KeyboardEvent) => {
        const root = rootRef.current;
        if (!root) return;
        if (event.key === "Tab") {
            onClose();
            return;
        }
        const keyTarget = event.target as HTMLElement | null;
        if (keyTarget?.closest?.("input, textarea")) return;
        if (event.key !== "ArrowDown" && event.key !== "ArrowUp" && event.key !== "Home" && event.key !== "End") return;
        const items = Array.from(root.querySelectorAll<HTMLElement>('[role="menuitem"]:not([disabled])'));
        if (items.length === 0) return;
        event.preventDefault();
        const active = document.activeElement as HTMLElement | null;
        const index = active ? items.indexOf(active) : -1;
        if (event.key === "Home") {
            items[0]?.focus();
            return;
        }
        if (event.key === "End") {
            items[items.length - 1]?.focus();
            return;
        }
        const step = event.key === "ArrowDown" ? 1 : -1;
        const next = index < 0
            ? (step > 0 ? 0 : items.length - 1)
            : (index + step + items.length) % items.length;
        items[next]?.focus();
    };

    const hasSelection = selectionText.trim().length > 0;
    const quoteText = hasSelection ? selectionText : (state.hitMark?.text ?? "");
    const quote = quoteText ? menuQuote(quoteText) : "";
    const canAnnotate = quoteText.trim().length > 0;
    const submitAnnotation = () => {
        const text = annotationText.trim();
        if (!text) return;
        onAnnotate(text);
        setAnnotationOpen(false);
        setAnnotationText("");
    };
    const submitBookmark = () => {
        const name = bookmarkDraft.trim();
        if (!name) return;
        if (bookmarkEditor === "rename") onRenameBookmark(name, bookmarkColor);
        else onAddBookmark(name, bookmarkColor);
    };
    const submitNoteRename = () => {
        const name = noteDraft.trim();
        if (!name) return;
        onRenameNote(name);
    };
    const openBookmarkAdd = () => {
        setBookmarkEditor("add");
        // A selection already names the place. A bare click still asks for one.
        const seed = Array.from(selectionText.replace(/\s+/g, " ").trim()).slice(0, 40).join("");
        setBookmarkDraft(seed);
        setBookmarkColor("yellow");
    };
    const openBookmarkRename = () => {
        setBookmarkEditor("rename");
        setBookmarkDraft(bookmarkName);
        setBookmarkColor(bookmarkColorId);
    };
    const bookmarkForm = (
        <div data-testid="pdf-bookmark-editor" className="companion-pdf-bookmark-editor">
            <input
                data-testid="pdf-bookmark-name"
                value={bookmarkDraft}
                autoFocus
                maxLength={40}
                placeholder={pdfReaderText(lang, "Bookmark name", "书签名", "Хавчуургын нэр")}
                aria-label={pdfReaderText(lang, "Bookmark name", "书签名", "Хавчуургын нэр")}
                onChange={(event) => setBookmarkDraft(event.target.value)}
                onKeyDown={(event) => {
                    if (event.key === "Escape") {
                        event.preventDefault();
                        event.stopPropagation();
                        setBookmarkEditor("");
                        return;
                    }
                    if (event.key === "Enter") {
                        // Enter confirms an IME candidate. The name is not done.
                        if (event.nativeEvent.isComposing) return;
                        event.preventDefault();
                        submitBookmark();
                    }
                }}
            />
            <div className="companion-pdf-menu-colors companion-pdf-menu-colors--bookmarks" role="group" aria-label={pdfReaderText(lang, "Bookmark colour", "书签颜色", "Хавчуургын өнгө")}>
                {PDF_BOOKMARK_COLORS.map((color) => (
                    <button
                        key={color.id}
                        type="button"
                        data-testid={`pdf-bookmark-color-${color.id}`}
                        className="companion-pdf-menu-color"
                        aria-label={pdfBookmarkSwatchLabel(color.id, lang)}
                        aria-pressed={bookmarkColor === color.id}
                        title={pdfBookmarkSwatchLabel(color.id, lang)}
                        onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }}
                        onClick={() => setBookmarkColor(color.id)}
                    >
                        <span style={{ background: color.fill }} />
                    </button>
                ))}
            </div>
            <div className="companion-pdf-bookmark-editor-actions">
                <button type="button" className="companion-pdf-menu-btn" data-testid="pdf-bookmark-cancel" onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }} onClick={() => setBookmarkEditor("")}>{pdfReaderText(lang, "Cancel", "取消", "Болих")}</button>
                <button type="button" className="companion-pdf-menu-btn companion-pdf-menu-btn--accent" data-testid="pdf-bookmark-save" disabled={!bookmarkDraft.trim()} onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }} onClick={submitBookmark}>{pdfReaderText(lang, "Save", "确认", "Баталгаажуулах")}</button>
            </div>
        </div>
    );
    // The visible quote is trimmed to one line; the tooltip carries the whole
    // selection so a truncated head can still be read in full.
    const quoteTitle = quoteText.replace(/\s+/g, " ").trim();

    // A note's name is renamed like a bookmark's, but a note has no colour.
    const noteForm = (
        <div data-testid="pdf-note-name-editor" className="companion-pdf-bookmark-editor">
            <input
                data-testid="pdf-note-name"
                value={noteDraft}
                autoFocus
                maxLength={PDF_ANNOTATION_NAME_LIMIT}
                placeholder={pdfReaderText(lang, "Note name", "批注名", "Тэмдэглэлийн нэр")}
                aria-label={pdfReaderText(lang, "Note name", "批注名", "Тэмдэглэлийн нэр")}
                onChange={(event) => setNoteDraft(event.target.value)}
                onKeyDown={(event) => {
                    if (event.key === "Escape") {
                        event.preventDefault();
                        event.stopPropagation();
                        setNoteEditor(false);
                        return;
                    }
                    if (event.key === "Enter") {
                        // Enter confirms an IME candidate. The name is not done.
                        if (pdfImeKey(event)) return;
                        event.preventDefault();
                        submitNoteRename();
                    }
                }}
            />
            <div className="companion-pdf-bookmark-editor-actions">
                <button type="button" className="companion-pdf-menu-btn" data-testid="pdf-note-name-cancel" onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }} onClick={() => setNoteEditor(false)}>{pdfReaderText(lang, "Cancel", "取消", "Болих")}</button>
                <button type="button" className="companion-pdf-menu-btn companion-pdf-menu-btn--accent" data-testid="pdf-note-name-save" disabled={!noteDraft.trim()} onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }} onClick={submitNoteRename}>{pdfReaderText(lang, "Save", "确认", "Баталгаажуулах")}</button>
            </div>
        </div>
    );

    return (
        <div
            ref={rootRef}
            className={annotationOpen ? "companion-pdf-menu companion-pdf-menu--editing" : "companion-pdf-menu"}
            data-testid="pdf-highlight-menu"
            role="menu"
            aria-label={state.hitBookmarkId
                ? pdfReaderText(lang, "Bookmark actions", "书签操作", "Хавчуургын үйлдэл")
                : state.hitNoteKind === "annotation"
                    ? pdfReaderText(lang, "Note actions", "批注操作", "Тэмдэглэлийн үйлдэл")
                    : tailText(lang, "Selection actions", "选中文本操作")}
            style={{ left: place.left, top: place.top, "--pdf-menu-x": `${place.left}px`, "--pdf-menu-y": `${place.top}px` } as React.CSSProperties}
            onMouseDown={(event) => event.stopPropagation()}
            onContextMenu={(event) => {
                event.preventDefault();
                event.stopPropagation();
            }}
            onKeyDown={onKeyDown}
        >
            {quote ? (
                <p className="companion-pdf-menu-quote" data-testid="pdf-menu-quote" title={quoteTitle}>{quote}</p>
            ) : null}
            {hasSelection ? (
                <div className="companion-pdf-menu-group">
                    <button
                        type="button"
                        role="menuitem"
                        data-testid="pdf-translate"
                        className="companion-pdf-menu-item companion-pdf-menu-item--accent"
                        {...activate(onTranslate)}
                    >
                        <PdfMenuGlyph kind="translate" />
                        <span className="companion-pdf-menu-item-label">{tailText(lang, "Translate", "翻译")}</span>
                        <span className="companion-pdf-menu-item-hint">{tailText(lang, "Chinese", "中文")}</span>
                    </button>
                    <button
                        type="button"
                        role="menuitem"
                        data-testid="pdf-copy"
                        className="companion-pdf-menu-item"
                        {...activate(onCopy)}
                    >
                        <PdfMenuGlyph kind="copy" />
                        <span className="companion-pdf-menu-item-label">{tailText(lang, "Copy source", "复制原文")}</span>
                    </button>
                    {onExportSelection ? (
                        <button
                            type="button"
                            role="menuitem"
                            data-testid="pdf-export-snippet"
                            className="companion-pdf-menu-item"
                            {...activate(onExportSelection)}
                        >
                            <PdfMenuGlyph kind="copy" />
                            <span className="companion-pdf-menu-item-label">{tailText(lang, "Export snippet", "导出片段")}</span>
                        </button>
                    ) : null}
                </div>
            ) : null}
            {canAnnotate ? (
                <div className="companion-pdf-menu-group">
                    {annotationOpen ? (
                        <div data-testid="pdf-annotation-editor" className="companion-pdf-menu-editor">
                            <textarea
                                className="companion-pdf-menu-field"
                                data-testid="pdf-annotation-input"
                                value={annotationText}
                                autoFocus
                                rows={3}
                                placeholder={tailText(lang, "Write a note…", "写批注…")}
                                aria-label={tailText(lang, "Write a note…", "写批注…")}
                                onChange={(event) => {
                                    const next = capPdfAnnotationDraft(event.target.value);
                                    // At the budget, another character clips back to the same
                                    // string. React then skips the update and the extra
                                    // character stays on screen.
                                    if (next !== event.target.value) event.target.value = next;
                                    setAnnotationText(next);
                                }}
                                onKeyDown={(event) => {
                                    if (event.key === "Escape") {
                                        // Escape dismisses an IME candidate. The draft stays.
                                        // Stop the key so a fullscreen reader does not also exit.
                                        if (pdfImeKey(event)) {
                                            event.stopPropagation();
                                            return;
                                        }
                                        event.preventDefault();
                                        event.stopPropagation();
                                        setAnnotationOpen(false);
                                        setAnnotationText("");
                                        return;
                                    }
                                    if (event.key === "Enter" && !event.shiftKey) {
                                        // Enter confirms an IME candidate. The note is not done.
                                        if (pdfImeKey(event)) return;
                                        event.preventDefault();
                                        submitAnnotation();
                                    }
                                }}
                            />
                            <div className="companion-pdf-menu-editor-actions">
                                <button
                                    type="button"
                                    className="companion-pdf-menu-btn"
                                    data-testid="pdf-annotation-cancel"
                                    onClick={() => { setAnnotationOpen(false); setAnnotationText(""); }}
                                    onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }}
                                >{tailText(lang, "Cancel", "取消")}</button>
                                <button
                                    type="button"
                                    className="companion-pdf-menu-btn companion-pdf-menu-btn--accent"
                                    data-testid="pdf-annotation-save"
                                    disabled={!annotationText.trim()}
                                    onClick={submitAnnotation}
                                    onMouseDown={(event) => { event.preventDefault(); event.stopPropagation(); }}
                                >{tailText(lang, "Save note", "保存批注")}</button>
                            </div>
                        </div>
                    ) : (
                        <button
                            type="button"
                            role="menuitem"
                            data-testid="pdf-annotate"
                            className="companion-pdf-menu-item"
                            {...activate(() => setAnnotationOpen(true))}
                        >
                            <PdfMenuGlyph kind="note" />
                            <span className="companion-pdf-menu-item-label">{tailText(lang, "Note", "批注")}</span>
                        </button>
                    )}
                    {sendTalk && selectionText.trim() ? (
                        <button
                            type="button"
                            role="menuitem"
                            data-testid="pdf-send-talk"
                            className="companion-pdf-menu-item"
                            {...activate(() => { sendTalk(selectionText, talkPage); onClose(); })}
                        >
                            <PdfMenuGlyph kind="note" />
                            <span className="companion-pdf-menu-item-label">{tailText(lang, "Send to talk", "发到交流")}</span>
                        </button>
                    ) : null}
                </div>
            ) : null}
            {state.hitBookmarkId ? (
                <div className="companion-pdf-menu-group">
                    {bookmarkEditor === "rename" ? bookmarkForm : (
                        <>
                            <button type="button" role="menuitem" data-testid="pdf-bookmark-rename" className="companion-pdf-menu-item" {...activate(openBookmarkRename)}>
                                <PdfMenuGlyph kind="pen" />
                                <span className="companion-pdf-menu-item-label">{pdfReaderText(lang, "Rename", "改名", "Нэр солих")}</span>
                            </button>
                            <button type="button" role="menuitem" data-testid="pdf-bookmark-delete" className="companion-pdf-menu-item companion-pdf-menu-item--danger" {...activate(onDeleteBookmark)}>
                                <PdfMenuGlyph kind="trash" />
                                <span className="companion-pdf-menu-item-label">{pdfReaderText(lang, "Delete bookmark", "删除书签", "Хавчуурга устгах")}</span>
                            </button>
                        </>
                    )}
                </div>
            ) : null}
            {state.anchor && !state.hitBookmarkId ? (
                <div className="companion-pdf-menu-group">
                    {bookmarkEditor === "add" ? bookmarkForm : (
                        <button type="button" role="menuitem" data-testid="pdf-bookmark-add" className="companion-pdf-menu-item" {...activate(openBookmarkAdd)}>
                            <PdfMenuGlyph kind="bookmark" />
                            <span className="companion-pdf-menu-item-label">{pdfReaderText(lang, "Add bookmark", "添加书签", "Хавчуурга нэмэх")}</span>
                        </button>
                    )}
                </div>
            ) : null}
            {state.parts.length > 0 ? (
                <div className="companion-pdf-menu-group">
                    <p className="companion-pdf-menu-title"><PdfMenuGlyph kind="highlight" />{tailText(lang, "Highlight", "高亮")}</p>
                    <div className="companion-pdf-menu-colors" role="group" aria-label={tailText(lang, "Highlight colour", "高亮颜色")}>
                        {PDF_MARK_COLORS.map((color) => (
                            <button
                                key={color.id}
                                type="button"
                                role="menuitem"
                                data-testid={`pdf-highlight-${color.id}`}
                                className="companion-pdf-menu-color"
                                aria-label={pdfSwatchLabel(color.id, lang, "highlight")}
                                title={pdfSwatchLabel(color.id, lang, "highlight")}
                                {...activate(() => onPaint(color.id))}
                            >
                                <span style={{ background: color.fill }} />
                            </button>
                        ))}
                    </div>
                </div>
            ) : null}
            {state.hitNoteId || state.hitId ? (
                <div className="companion-pdf-menu-group">
                    {state.hitNoteId ? (
                        <>
                            {state.hitNoteKind === "annotation" && noteEditable ? (
                                noteEditor ? noteForm : (
                                    <button
                                        type="button"
                                        role="menuitem"
                                        data-testid="pdf-note-rename"
                                        className="companion-pdf-menu-item"
                                        {...activate(() => {
                                            setNoteEditor(true);
                                            setNoteDraft(noteName);
                                        })}
                                    >
                                        <PdfMenuGlyph kind="pen" />
                                        <span className="companion-pdf-menu-item-label">{pdfReaderText(lang, "Rename note", "批注改名", "Тэмдэглэлийн нэр солих")}</span>
                                    </button>
                                )
                            ) : null}
                            <button
                                type="button"
                                role="menuitem"
                                data-testid="pdf-translate-clear"
                                className="companion-pdf-menu-item companion-pdf-menu-item--danger"
                                {...activate(onClearNote)}
                            >
                                <PdfMenuGlyph kind={state.hitNoteKind === "annotation" ? "trash" : "erase"} />
                                <span className="companion-pdf-menu-item-label">{state.hitNoteKind === "annotation" ? tailText(lang, "Delete note", "删除批注") : tailText(lang, "Remove translation", "取消翻译")}</span>
                            </button>
                        </>
                    ) : null}
                    {state.hitId ? (
                        <button
                            type="button"
                            role="menuitem"
                            data-testid="pdf-highlight-clear"
                            className="companion-pdf-menu-item companion-pdf-menu-item--danger"
                            {...activate(onClearMark)}
                        >
                            <PdfMenuGlyph kind="erase" />
                            <span className="companion-pdf-menu-item-label">{tailText(lang, "Remove highlight", "取消高亮")}</span>
                        </button>
                    ) : null}
                </div>
            ) : null}
        </div>
    );
}


// Enter while an IME candidate is open must not save the note. keyCode 229 is
// the signal some Windows editors send when isComposing is still false.
function pdfImeKey(event: React.KeyboardEvent): boolean {
    const native = event.nativeEvent;
    return native.isComposing || native.keyCode === 229;
}

/**
 * The open translation or note card. Edit and copy state live here so a
 * keystroke does not reconcile the page's text layer.
 */
function PdfTranslationCard({
    lang,
    note,
    above,
    popStyle,
    sized,
    onToggle,
    onUpdate,
    onDragMouseDown,
    onResizeMouseDown,
    onEditingChange,
}: {
    lang: string;
    note: ShownTranslation;
    above: boolean;
    popStyle: React.CSSProperties | undefined;
    sized: boolean;
    onToggle: () => void;
    onUpdate: (id: string, text: string) => void;
    onDragMouseDown: (event: React.MouseEvent) => void;
    onResizeMouseDown: (event: React.MouseEvent) => void;
    onEditingChange: (editing: boolean) => void;
}) {
    const annotation = note.kind === "annotation";
    const canEdit = annotation && !note.pending && !note.shared;
    const [editing, setEditing] = useState(false);
    const [draft, setDraft] = useState("");
    const [copied, setCopied] = useState(false);
    const [copyFailed, setCopyFailed] = useState(false);
    const copiedTimer = useRef<ReturnType<typeof setTimeout> | null>(null);
    const alive = useRef(true);
    useEffect(() => {
        alive.current = true;
        return () => {
            alive.current = false;
            if (copiedTimer.current) clearTimeout(copiedTimer.current);
        };
    }, []);
    const stop = (event: React.MouseEvent) => {
        event.preventDefault();
        event.stopPropagation();
    };
    const finishEdit = (next: boolean) => {
        setEditing(next);
        if (!next) setDraft("");
        onEditingChange(next);
    };
    const commit = () => {
        const body = clipPdfAnnotationBody(draft);
        if (!body) return;
        finishEdit(false);
        // An unchanged body must not announce a share sync.
        if (body !== note.translation) onUpdate(note.id, body);
    };
    const copyLabel = copyFailed
        ? tailText(lang, "Copy failed", "复制失败")
        : copied
            ? tailText(lang, "Copied", "已复制")
            : (annotation ? tailText(lang, "Copy note", "复制批注") : tailText(lang, "Copy translation", "复制译文"));
    return (
        <span
            className={above ? "companion-pdf-translation-pop companion-pdf-translation-pop--above" : "companion-pdf-translation-pop"}
            role="dialog"
            aria-label={annotation ? tailText(lang, "Note", "批注") : tailText(lang, "Translation", "译文")}
            data-testid={`pdf-translate-pop-${note.id}`}
            data-pdf-translation-pop=""
            data-annotation-editing={editing ? "true" : undefined}
            style={popStyle}
            onMouseDown={(event) => event.stopPropagation()}
            onKeyDown={(event) => {
                if (!editing || event.key !== "Escape") return;
                event.stopPropagation();
                if (pdfImeKey(event)) return;
                event.preventDefault();
                finishEdit(false);
            }}
        >
            <span className="companion-pdf-translation-chrome" onMouseDown={onDragMouseDown}>
                <span
                    className="companion-pdf-translation-grip"
                    data-pdf-translation-grip=""
                    title={tailText(lang, "Drag", "拖动")}
                    aria-hidden="true"
                />
                <span className="companion-pdf-translation-head">
                    <span className="companion-pdf-translation-kicker">
                        {annotation ? tailText(lang, "Note", "批注") : note.pending ? tailText(lang, "Translating…", "正在翻译") : tailText(lang, "Chinese translation", "中文译文")}
                    </span>
                    <span className="companion-pdf-translation-actions">
                        {editing ? (
                            <>
                                <button
                                    type="button"
                                    className="companion-pdf-translation-action"
                                    data-testid={`pdf-annotation-edit-confirm-${note.id}`}
                                    title={tailText(lang, "Confirm edit", "确定")}
                                    aria-label={tailText(lang, "Confirm edit", "确定")}
                                    disabled={!draft.trim()}
                                    onMouseDown={stop}
                                    onClick={commit}
                                >
                                    <PdfMenuGlyph kind="check" />
                                </button>
                                <button
                                    type="button"
                                    className="companion-pdf-translation-action"
                                    data-testid={`pdf-annotation-edit-discard-${note.id}`}
                                    title={tailText(lang, "Discard edit", "放弃")}
                                    aria-label={tailText(lang, "Discard edit", "放弃")}
                                    onMouseDown={stop}
                                    onClick={() => finishEdit(false)}
                                >
                                    <PdfMenuGlyph kind="discard" />
                                </button>
                            </>
                        ) : (
                            <>
                                {canEdit ? (
                                    <button
                                        type="button"
                                        className="companion-pdf-translation-action"
                                        data-testid={`pdf-annotation-edit-${note.id}`}
                                        title={tailText(lang, "Edit note", "编辑批注")}
                                        aria-label={tailText(lang, "Edit note", "编辑批注")}
                                        onMouseDown={stop}
                                        onClick={() => {
                                            setDraft(note.translation);
                                            finishEdit(true);
                                        }}
                                    >
                                        <PdfMenuGlyph kind="pen" />
                                    </button>
                                ) : null}
                                <button
                                    type="button"
                                    className="companion-pdf-translation-action"
                                    data-testid={`pdf-translate-copy-${note.id}`}
                                    data-copy-state={copyFailed ? "failed" : copied ? "copied" : undefined}
                                    title={copyLabel}
                                    aria-label={copyLabel}
                                    disabled={note.pending || !note.translation}
                                    onMouseDown={stop}
                                    onClick={() => {
                                        void copyTextToClipboard(note.translation).then((ok) => {
                                            if (!alive.current) return;
                                            if (copiedTimer.current) clearTimeout(copiedTimer.current);
                                            if (!ok) {
                                                setCopied(false);
                                                setCopyFailed(true);
                                                copiedTimer.current = setTimeout(() => {
                                                    if (alive.current) setCopyFailed(false);
                                                }, 1600);
                                                return;
                                            }
                                            setCopyFailed(false);
                                            setCopied(true);
                                            copiedTimer.current = setTimeout(() => {
                                                if (alive.current) setCopied(false);
                                            }, 1400);
                                        });
                                    }}
                                >
                                    <PdfMenuGlyph kind={copied ? "check" : "copy"} />
                                </button>
                                <button
                                    type="button"
                                    className="companion-pdf-translation-action"
                                    data-testid={`pdf-translate-close-${note.id}`}
                                    title={tailText(lang, "Close", "关闭")}
                                    aria-label={annotation ? tailText(lang, "Close note", "关闭批注") : tailText(lang, "Close translation", "关闭译文")}
                                    onMouseDown={stop}
                                    onClick={onToggle}
                                >
                                    <PdfMenuGlyph kind="close" />
                                </button>
                            </>
                        )}
                    </span>
                </span>
            </span>
            <span className="companion-pdf-translation-body" data-sized={sized ? "true" : undefined} style={sized ? { flex: "1 1 auto", minHeight: 0, overflow: "auto" } : undefined}>
                {editing ? (
                    <textarea
                        className="companion-pdf-translation-edit"
                        data-testid={`pdf-annotation-edit-input-${note.id}`}
                        data-pdf-annotation-edit=""
                        value={draft}
                        autoFocus
                        rows={3}
                        aria-label={tailText(lang, "Edit note", "编辑批注")}
                        onChange={(event) => {
                            const next = capPdfAnnotationDraft(event.target.value);
                            if (next !== event.target.value) event.target.value = next;
                            setDraft(next);
                        }}
                        onMouseDown={(event) => event.stopPropagation()}
                        onKeyDown={(event) => {
                            if (event.key === "Escape") {
                                event.stopPropagation();
                                if (pdfImeKey(event)) return;
                                event.preventDefault();
                                finishEdit(false);
                                return;
                            }
                            if (event.key === "Enter" && !event.shiftKey) {
                                if (pdfImeKey(event)) return;
                                event.preventDefault();
                                event.stopPropagation();
                                commit();
                            }
                        }}
                    />
                ) : (
                    <>
                        {!note.pending && note.clipped ? <span className="companion-pdf-translation-clip">{tailText(lang, "Only the first 4,000 characters were translated", "仅翻译了前 4000 字")}</span> : null}
                        {note.pending ? (
                            <span className="companion-pdf-translation-skeleton" aria-hidden="true">
                                <span />
                                <span />
                                <span />
                            </span>
                        ) : note.translation}
                    </>
                )}
            </span>
            {!note.pending && note.text ? (
                <span className="companion-pdf-translation-source" style={sized ? { flex: "0 0 auto" } : undefined} title={note.text}>
                    <span className="companion-pdf-translation-source-label">{tailText(lang, "Source", "原文")}</span>
                    {note.text}
                </span>
            ) : null}
            <span
                data-pdf-translation-resize=""
                title={tailText(lang, "Resize", "调整大小")}
                aria-hidden="true"
                onMouseDown={onResizeMouseDown}
                style={{
                    position: "absolute",
                    right: 2,
                    bottom: 2,
                    width: 14,
                    height: 14,
                    cursor: "nwse-resize",
                    zIndex: 4,
                    borderRight: "2px solid currentColor",
                    borderBottom: "2px solid currentColor",
                    opacity: 0.45,
                    pointerEvents: "auto",
                }}
            />
        </span>
    );
}

const PdfPageView = React.memo(function PdfPageView({
    lang,
    pdf,
    pageNumber,
    width,
    zoom = 1,
    renderZoom = 1,
    marks,
    drawings,
    drawActive,
    drawColor,
    drawTool,
    onAddDrawing,
    onEraseDrawing,
    notes,
    openNoteId,
    onToggleNote,
    onPlaceNote,
    onResizeNote,
    onUpdateAnnotation,
    bookmarks,
    onJumpBookmark,
    active,
    findParts,
    findActiveHit = -1,
}: {
    lang: string;
    pdf: PdfDocument;
    pageNumber: number;
    width: number;
    zoom?: number;
    renderZoom?: number;
    marks: PdfMark[];
    drawings: PdfDrawing[];
    drawActive: boolean;
    drawColor: PdfMarkColor;
    drawTool: CompanionDrawTool;
    onAddDrawing: (drawing: PdfDrawing) => void;
    onEraseDrawing: (ids: string[]) => void;
    notes: ShownTranslation[];
    openNoteId: string;
    onToggleNote: (id: string) => void;
    onPlaceNote: (id: string, place: PdfTranslationPlace | null) => void;
    onResizeNote: (id: string, size: PdfTranslationSize | null) => void;
    onUpdateAnnotation: (id: string, text: string) => void;
    bookmarks: PdfBookmark[];
    onJumpBookmark: (bookmark: PdfBookmark) => void;
    active: boolean;
    findParts?: readonly PdfFindPart[];
    findActiveHit?: number;
}) {
    const canvasRef = useRef<HTMLCanvasElement>(null);
    const pageRef = useRef<HTMLDivElement>(null);
    const popScrollKey = useRef("");
    const dragStopRef = useRef<(() => void) | null>(null);
    // The live offset is imperative. A re-render commits the last saved place
    // and would pull the card back before the pointer is released.
    const dragVisualRef = useRef<{ span: HTMLElement; x: number; y: number } | null>(null);
    const [page, setPage] = useState<PdfPage | null>(null);
    const [popAbove, setPopAbove] = useState(false);
    // Flips only when edit mode starts or ends, so the card can be scrolled
    // into view without re-rendering the page on each keystroke.
    const [noteEditing, setNoteEditing] = useState(false);
    const [items, setItems] = useState<PdfTextItem[]>([]);
    const [natural, setNatural] = useState({ width: 612, height: 792 });

    useEffect(() => {
        if (!active) return undefined;
        let cancel = false;
        void pdf.getPage(pageNumber).then((next) => {
            if (cancel) return;
            setPage(next);
            const base = next.getViewport({ scale: 1 });
            setNatural({ width: base.width || 612, height: base.height || 792 });
            void next.getTextContent().then((content) => {
                if (!cancel) setItems(content.items || []);
            }).catch(() => {
                if (!cancel) setItems([]);
            });
        }).catch(() => {
            if (!cancel) setPage(null);
        });
        return () => { cancel = true; };
    }, [pdf, pageNumber, active]);

    const baseScale = natural.width > 0 && width > 48 ? Math.min(2.5, Math.max(0.4, (width - 24) / natural.width)) : 1;
    const scale = baseScale * zoom;
    const renderScale = Math.min(5, baseScale * renderZoom);
    const viewport = page ? page.getViewport({ scale }) : { width: natural.width * scale, height: natural.height * scale, scale, transform: [scale, 0, 0, -scale, 0, natural.height * scale] };

    useEffect(() => {
        const canvas = canvasRef.current;
        if (!page || !canvas) return undefined;
        const context = canvas.getContext("2d");
        if (!context) return undefined;
        const view = page.getViewport({ scale: renderScale });
        canvas.width = Math.max(1, Math.floor(view.width));
        canvas.height = Math.max(1, Math.floor(view.height));
        const task = page.render({ canvasContext: context, viewport: view });
        return () => { task.cancel(); };
    }, [page, renderScale]);

    const pageMarks = marks;
    const noteOpen = notes.some((note) => note.id === openNoteId && note.parts[0]?.page === pageNumber);
    const openHere = notes.find((note) => note.id === openNoteId && note.parts[0]?.page === pageNumber);

    useLayoutEffect(() => {
        const visual = dragVisualRef.current;
        if (!visual) return;
        const pageEl = visual.span.closest(".companion-pdf-page") as HTMLElement | null;
        const box = pageEl?.getBoundingClientRect();
        if (!box || box.width < 1 || box.height < 1) return;
        visual.span.style.setProperty("--pop-x", `${visual.x * box.width}px`);
        visual.span.style.setProperty("--pop-y", `${visual.y * box.height}px`);
    });

    useLayoutEffect(() => {
        const pageEl = pageRef.current;
        const pop = pageEl?.querySelector<HTMLElement>("[data-pdf-translation-pop]");
        const scroller = pageEl?.closest<HTMLElement>("[data-testid='companion-pdf-scroll']");
        const span = pop?.parentElement;
        if (!pageEl || !pop || !scroller || !span) {
            popScrollKey.current = "";
            setPopAbove((current) => (current ? false : current));
            return;
        }
        // The gesture owns the card until the pointer is released.
        if (dragVisualRef.current) return;
        if (openHere?.place) {
            // A saved drag keeps its anchor. Bring the card into the reader only
            // as far as the selection itself stays on screen. The visible bottom
            // is the client box, so the scrollbar is not treated as room.
            setPopAbove((current) => (current ? false : current));
            const popBox = pop.getBoundingClientRect();
            const spanBox = span.getBoundingClientRect();
            const scrollBox = scroller.getBoundingClientRect();
            const visibleHeight = scroller.clientHeight;
            if (popBox.height < 1 || visibleHeight < 1 || spanBox.height < 1) return;
            const visibleTop = scrollBox.top;
            const visibleBottom = scrollBox.top + visibleHeight;
            let delta = 0;
            if (popBox.top < visibleTop) delta = popBox.top - visibleTop;
            else if (popBox.bottom > visibleBottom) delta = popBox.bottom - visibleBottom;
            if (delta > 0) delta = Math.min(delta, Math.max(0, spanBox.top - visibleTop));
            else if (delta < 0) delta = Math.max(delta, Math.min(0, spanBox.bottom - visibleBottom));
            const key = `place|${openNoteId}|${Math.round(popBox.top)}|${Math.round(spanBox.top)}|${Math.round(visibleHeight)}|${Math.round(delta)}`;
            if (Math.abs(delta) < 1 || popScrollKey.current === key) return;
            popScrollKey.current = key;
            scroller.scrollTop += delta;
            return;
        }
        const spanBox = span.getBoundingClientRect();
        const scrollBox = scroller.getBoundingClientRect();
        const popHeight = pop.getBoundingClientRect().height;
        if (popHeight < 1 || scrollBox.height < 1) return;
        // Gaps match .companion-pdf-translation-pop top and --above bottom.
        const belowGap = 6;
        const aboveGap = 12;
        const fitsBelow = spanBox.bottom + belowGap + popHeight <= scrollBox.bottom + 1;
        const fitsAbove = spanBox.top - aboveGap - popHeight >= scrollBox.top - 1;
        const wantAbove = !fitsBelow && fitsAbove;
        setPopAbove((current) => (current === wantAbove ? current : wantAbove));
        if (wantAbove || fitsBelow) return;
        const hidden = spanBox.bottom + belowGap + popHeight - scrollBox.bottom;
        const key = `${openNoteId}|${Math.round(popHeight)}|${Math.round(scrollBox.height)}|${Math.round(spanBox.bottom)}`;
        if (hidden <= 1 || popScrollKey.current === key) return;
        popScrollKey.current = key;
        scroller.scrollTop += hidden;
    }, [openNoteId, noteEditing, openHere?.translation, openHere?.pending, openHere?.clipped, openHere?.place?.x, openHere?.place?.y, openHere?.place?.above, width, viewport.width, viewport.height]);

    useEffect(() => {
        setNoteEditing(false);
    }, [openNoteId]);

    useEffect(() => () => {
        dragStopRef.current?.();
    }, []);

    const startPopDrag = (event: React.MouseEvent, note: ShownTranslation) => {
        if (event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        const span = (event.currentTarget as HTMLElement).closest(".companion-pdf-translation") as HTMLElement | null;
        const pageEl = span?.closest(".companion-pdf-page") as HTMLElement | null;
        if (!span || !pageEl) return;
        const pageBox = pageEl.getBoundingClientRect();
        if (pageBox.width < 1 || pageBox.height < 1) return;
        dragStopRef.current?.();
        const originX = note.place?.x ?? 0;
        const originY = note.place?.y ?? 0;
        const above = note.place ? note.place.above === true : popAbove;
        const startX = event.clientX;
        const startY = event.clientY;
        const startLeft = pageBox.left;
        const startTop = pageBox.top;
        let last = clampPdfTranslationPlace(originX, originY, above);
        let stopped = false;
        const apply = (place: PdfTranslationPlace | null, box: DOMRect) => {
            span.style.setProperty("--pop-x", `${(place?.x ?? 0) * box.width}px`);
            span.style.setProperty("--pop-y", `${(place?.y ?? 0) * box.height}px`);
        };
        // The card follows the pointer, then shifts back so its border box stays
        // inside the reader. A drop cannot park it off-screen or widen the page.
        const fitInside = (place: PdfTranslationPlace | null, box: DOMRect): PdfTranslationPlace | null => {
            apply(place, box);
            const pop = span.querySelector<HTMLElement>("[data-pdf-translation-pop]");
            const scroller = pageEl.closest<HTMLElement>("[data-testid='companion-pdf-scroll']");
            if (!pop || !scroller || box.width < 1 || box.height < 1) return place;
            const popBox = pop.getBoundingClientRect();
            const view = scroller.getBoundingClientRect();
            const innerW = scroller.clientWidth;
            const innerH = scroller.clientHeight;
            if (popBox.width < 1 || popBox.height < 1 || innerW < 1 || innerH < 1) return place;
            const right = view.left + innerW;
            const bottom = view.top + innerH;
            let fixX = 0;
            let fixY = 0;
            if (popBox.width >= innerW - 1) fixX = view.left - popBox.left;
            else if (popBox.left < view.left) fixX = view.left - popBox.left;
            else if (popBox.right > right) fixX = right - popBox.right;
            if (popBox.height >= innerH - 1) fixY = view.top - popBox.top;
            else if (popBox.top < view.top) fixY = view.top - popBox.top;
            else if (popBox.bottom > bottom) fixY = bottom - popBox.bottom;
            if (Math.abs(fixX) < 0.5 && Math.abs(fixY) < 0.5) return place;
            return clampPdfTranslationPlace((place?.x ?? 0) + fixX / box.width, (place?.y ?? 0) + fixY / box.height, above);
        };
        const stop = () => {
            if (stopped) return;
            stopped = true;
            dragVisualRef.current = null;
            window.removeEventListener("mousemove", move, true);
            window.removeEventListener("mouseup", up, true);
            window.removeEventListener("blur", up);
            document.body.classList.remove("companion-pdf-translation-dragging");
            if (dragStopRef.current === stop) dragStopRef.current = null;
            const startedAbove = note.place ? note.place.above === true : above;
            const unchanged = originX === (last?.x ?? 0)
                && originY === (last?.y ?? 0)
                && startedAbove === (last?.above === true);
            if (unchanged) return;
            onPlaceNote(note.id, last);
        };
        const move = (ev: MouseEvent) => {
            ev.preventDefault();
            const pageNow = pageEl.getBoundingClientRect();
            if (pageNow.width < 1 || pageNow.height < 1) return;
            const dx = (ev.clientX - startX) - (pageNow.left - startLeft);
            const dy = (ev.clientY - startY) - (pageNow.top - startTop);
            const raw = clampPdfTranslationPlace(originX + dx / pageNow.width, originY + dy / pageNow.height, above);
            last = fitInside(raw, pageNow);
            apply(last, pageNow);
            dragVisualRef.current = { span, x: last?.x ?? 0, y: last?.y ?? 0 };
            rememberPdfTranslationPlace(note.id, last);
        };
        const up = () => stop();
        document.body.classList.add("companion-pdf-translation-dragging");
        window.addEventListener("mousemove", move, true);
        window.addEventListener("mouseup", up, true);
        window.addEventListener("blur", up);
        dragStopRef.current = stop;
    };

    // Resize the card from its bottom-right corner. Both translations and
    // annotations use it; the size is stored relative to the rendered page so
    // it survives a zoom change.
    const startPopResize = (event: React.MouseEvent, note: ShownTranslation) => {
        if (event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        const pop = (event.currentTarget as HTMLElement).closest("[data-pdf-translation-pop]") as HTMLElement | null;
        const span = pop?.closest(".companion-pdf-translation") as HTMLElement | null;
        const pageEl = span?.closest(".companion-pdf-page") as HTMLElement | null;
        if (!pop || !span || !pageEl) return;
        const pageBox = pageEl.getBoundingClientRect();
        if (pageBox.width < 1 || pageBox.height < 1) return;
        dragStopRef.current?.();
        const startX = event.clientX;
        const startY = event.clientY;
        const startW = pop.offsetWidth;
        const startH = pop.offsetHeight;
        const minW = Math.min(200, pageBox.width);
        const minH = Math.min(100, pageBox.height);
        let lastW = startW;
        let lastH = startH;
        let stopped = false;
        const previousCursor = document.body.style.cursor;
        const apply = (width: number, height: number) => {
            pop.style.width = `${width}px`;
            pop.style.height = `${height}px`;
            pop.style.maxWidth = "none";
            pop.style.maxHeight = "none";
        };
        const move = (ev: MouseEvent) => {
            ev.preventDefault();
            const pageNow = pageEl.getBoundingClientRect();
            if (pageNow.width < 1 || pageNow.height < 1) return;
            lastW = Math.min(pageNow.width, Math.max(minW, startW + (ev.clientX - startX)));
            lastH = Math.min(pageNow.height, Math.max(minH, startH + (ev.clientY - startY)));
            apply(lastW, lastH);
        };
        const stop = () => {
            if (stopped) return;
            stopped = true;
            window.removeEventListener("mousemove", move, true);
            window.removeEventListener("mouseup", stop, true);
            window.removeEventListener("blur", stop);
            document.body.style.cursor = previousCursor;
            if (dragStopRef.current === stop) dragStopRef.current = null;
            if (lastW === startW && lastH === startH) return;
            const pageNow = pageEl.getBoundingClientRect();
            if (pageNow.width < 1 || pageNow.height < 1) return;
            onResizeNote(note.id, { w: lastW / pageNow.width, h: lastH / pageNow.height });
        };
        document.body.style.cursor = "nwse-resize";
        window.addEventListener("mousemove", move, true);
        window.addEventListener("mouseup", stop, true);
        window.addEventListener("blur", stop);
        dragStopRef.current = stop;
    };

    const pageBookmarks = active ? bookmarks : NO_PDF_PAGE_ROWS;
    const tickLanes = pdfBookmarkTickLanes(pageBookmarks, viewport.height);

    return (
        <div
            ref={pageRef}
            className={noteOpen ? "companion-pdf-page companion-pdf-page--note" : "companion-pdf-page"}
            data-testid={`companion-pdf-page-${pageNumber}`}
            data-pdf-page={pageNumber}
            {...(page ? { "data-pdf-ready": "" } : {})}
            style={{ width: viewport.width, height: viewport.height, "--page-w": `${viewport.width}px` } as React.CSSProperties}
        >
            {active ? <canvas ref={canvasRef} className="companion-pdf-canvas" /> : null}
            {active ? pageMarks.map((mark) => mark.rects.map((rect, index) => (
                <div
                    key={`${mark.id}-${index}`}
                    className="companion-pdf-mark"
                    data-mark-id={mark.id}
                    data-color={mark.color}
                    style={{
                        left: `${rect.x * 100}%`,
                        top: `${rect.y * 100}%`,
                        width: `${rect.w * 100}%`,
                        height: `${rect.h * 100}%`,
                        background: pdfMarkFill(mark.color),
                    }}
                />
            ))) : null}
            {active ? (
                <div className="companion-pdf-text" data-testid={pageNumber === 1 ? "companion-pdf-text" : undefined}>
                    {items.map((item, index) => {
                        const text = String(item.str || "");
                        if (!text) return null;
                        const style = textBox(item, viewport);
                        if (!style) return null;
                        return <span key={index} data-pdf-item={index} style={style}>{text}</span>;
                    })}
                </div>
            ) : null}
            {active ? (findParts ?? []).map((part) => {
                const item = items[part.run];
                if (!item) return null;
                const style = findHitStyle(item, viewport, part.start, part.end);
                if (!style) return null;
                return (
                    <div
                        key={`${part.hit}-${part.run}-${part.start}-${part.end}`}
                        className="companion-pdf-find-hit"
                        data-find-hit="true"
                        data-find-active={part.hit === findActiveHit ? "true" : "false"}
                        style={style}
                    />
                );
            }) : null}
            {active ? pageBookmarks.map((bookmark, index) => {
                const lane = tickLanes[index] ?? 0;
                return (
                    <button
                        key={bookmark.id}
                        type="button"
                        className="companion-pdf-bookmark-tick"
                        data-pdf-bookmark={bookmark.id}
                        data-testid={`pdf-bookmark-tick-${bookmark.id}`}
                        title={pdfBookmarkChipLabel(lang, bookmark)}
                        aria-label={pdfBookmarkChipLabel(lang, bookmark)}
                        tabIndex={-1}
                        style={{
                            top: `${pdfBookmarkTickTop(bookmark.y, viewport.height)}px`,
                            left: `${lane * PDF_BOOKMARK_TICK_LANE_PX}px`,
                            width: PDF_BOOKMARK_TICK_WIDTH_PX,
                            height: PDF_BOOKMARK_TICK_PX,
                        }}
                        onMouseDown={(event) => {
                            if (event.button !== 0) return;
                            event.preventDefault();
                            event.stopPropagation();
                        }}
                        onClick={(event) => {
                            event.preventDefault();
                            event.stopPropagation();
                            onJumpBookmark(bookmark);
                        }}
                    >
                        <PdfBookmarkRibbon color={bookmark.color} />
                    </button>
                );
            }) : null}
            {active ? (
                <CompanionDrawingLayer
                    page={pageNumber}
                    drawings={drawings}
                    active={drawActive}
                    color={drawColor}
                    tool={drawTool}
                    onAdd={onAddDrawing}
                    onErase={onEraseDrawing}
                />
            ) : null}
            {active ? notes.map((note) => {
                const part = note.parts.find((item) => item.page === pageNumber);
                if (!part) return null;
                const iconHere = note.parts[0]?.page === pageNumber;
                const annotation = note.kind === "annotation";
                // A resized card keeps its own width/height; an untouched one
                // stays sized to its content by the stylesheet.
                const sized = Boolean(note.size) && viewport.width > 0 && viewport.height > 0;
                const popStyle: React.CSSProperties | undefined = sized && note.size ? {
                    width: `${Math.max(Math.min(200, viewport.width), Math.min(viewport.width, note.size.w * viewport.width))}px`,
                    height: `${Math.max(Math.min(100, viewport.height), Math.min(viewport.height, note.size.h * viewport.height))}px`,
                    maxWidth: "none",
                    maxHeight: "none",
                    display: "flex",
                    flexDirection: "column",
                    overflow: "hidden",
                } : undefined;
                return part.rects.map((rect, index) => (
                    <span
                        key={`${note.id}-${index}`}
                        className="companion-pdf-translation"
                        data-testid={index === 0 ? `pdf-translate-box-${note.id}` : undefined}
                        style={{
                            left: `${rect.x * 100}%`,
                            top: `${rect.y * 100}%`,
                            width: `${rect.w * 100}%`,
                            height: `${rect.h * 100}%`,
                            "--sel-x": `${rect.x * viewport.width}px`,
                            "--pop-x": `${(note.place?.x ?? 0) * viewport.width}px`,
                            "--pop-y": `${(note.place?.y ?? 0) * viewport.height}px`,
                        } as React.CSSProperties}
                    >
                        {iconHere && index === 0 ? (
                            <button
                                type="button"
                                className="companion-pdf-translation-icon"
                                data-testid={`pdf-translate-icon-${note.id}`}
                                data-pdf-translation-icon=""
                                {...(note.pending ? {} : { "data-pdf-translation-id": note.id })}
                                aria-label={annotation ? tailText(lang, "Note", "批注") : note.pending ? tailText(lang, "Translating…", "正在翻译") : tailText(lang, "Translation", "译文")}
                                aria-busy={note.pending ? true : undefined}
                                onMouseDown={(event) => {
                                    if (event.button !== 0) return;
                                    event.preventDefault();
                                    event.stopPropagation();
                                    onToggleNote(note.id);
                                }}
                            >
                                {annotation ? (
                                    <svg className="companion-pdf-translation-icon-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                        <path d="M4.5 4.5h15v11h-8.5L7 19.5v-4H4.5z" />
                                        <path d="M7.5 8.5h9" />
                                        <path d="M7.5 11.5h6" />
                                    </svg>
                                ) : (
                                    <svg className="companion-pdf-translation-icon-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                        <path d="M3 5h9" />
                                        <path d="M7.5 3v2" />
                                        <path d="m5.5 8 5 5" />
                                        <path d="m4.5 13 5-5 1.5-2" />
                                        <path d="m20 20-3.6-7.4L12.8 20" />
                                        <path d="M14.4 17.2h4.4" />
                                    </svg>
                                )}
                                {annotation ? tailText(lang, "Note", "批注") : tailText(lang, "Translation", "译文")}
                            </button>
                        ) : null}
                        {iconHere && index === 0 && openNoteId === note.id ? (
                            <PdfTranslationCard
                                lang={lang}
                                note={note}
                                above={note.place ? note.place.above === true : popAbove}
                                popStyle={popStyle}
                                sized={sized}
                                onToggle={() => onToggleNote(note.id)}
                                onUpdate={onUpdateAnnotation}
                                onDragMouseDown={(event) => startPopDrag(event, note)}
                                onResizeMouseDown={(event) => startPopResize(event, note)}
                                onEditingChange={setNoteEditing}
                            />
                        ) : null}
                    </span>
                ));
            }) : null}
        </div>
    );
}, (previous, next) => (
    previous.lang === next.lang
    && previous.pdf === next.pdf
    && previous.pageNumber === next.pageNumber
    && previous.width === next.width
    && previous.zoom === next.zoom
    && previous.renderZoom === next.renderZoom
    && samePdfPageRows(previous.marks, next.marks)
    && samePdfPageRows(previous.drawings, next.drawings)
    && previous.drawActive === next.drawActive
    && previous.drawColor === next.drawColor
    && previous.drawTool === next.drawTool
    && samePdfPageRows(previous.notes, next.notes)
    && pdfPageOpenNote(previous.pageNumber, previous.notes, previous.openNoteId) === pdfPageOpenNote(next.pageNumber, next.notes, next.openNoteId)
    && samePdfPageRows(previous.bookmarks, next.bookmarks)
    && previous.active === next.active
    && previous.findParts === next.findParts
    && previous.findActiveHit === next.findActiveHit
));

/** Digits only. A blank or zero does not jump; a page past the end lands on the last page. */
function parsePdfGoto(raw: string, total: number): number | null {
    const text = raw.trim();
    if (!/^\d+$/.test(text)) return null;
    const page = Number(text);
    if (!Number.isFinite(page) || page < 1 || total < 1) return null;
    return Math.min(total, page);
}

/**
 * The page that owns the top of the scroller. A few pixels of the previous
 * page still peeking under the bar do not count. Binary search: pages stack
 * in order, so a long file does not measure every page on each scroll.
 * Returns 0 when the scroller has not been laid out yet.
 */
function pdfPageAtScrollerTop(scroller: HTMLElement, pages: ArrayLike<HTMLElement>): number {
    if (scroller.clientHeight < 1) return 0;
    const count = pages.length;
    if (count === 0) return 0;
    const edge = scroller.getBoundingClientRect().top + 8;
    let lo = 0;
    let hi = count - 1;
    while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (pages[mid].getBoundingClientRect().bottom <= edge) lo = mid + 1;
        else hi = mid;
    }
    const chosen = pages[lo];
    const page = Number(chosen.dataset.pdfPage);
    if (!(page > 0)) return 0;
    // Shells that have not been laid out share a zero box. Reporting the last
    // one would flash the final page before the first layout.
    const box = chosen.getBoundingClientRect();
    if (box.width < 1 && box.height < 1) return 0;
    return page;
}

/** Move only this scroller. scrollIntoView also scrolls the companion window. */
function scrollPdfPageToTop(scroller: HTMLElement, el: HTMLElement) {
    const delta = el.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    if (Math.abs(delta) < 1) return;
    scroller.scrollTop += delta;
}

function PdfPager({
    lang,
    total,
    scrollerRef,
    pagesBoxRef,
    onReveal,
}: {
    lang: string;
    total: number;
    scrollerRef: React.RefObject<HTMLDivElement | null>;
    pagesBoxRef: React.RefObject<HTMLDivElement | null>;
    onReveal: (page: number) => void;
}) {
    const inputRef = useRef<HTMLInputElement>(null);
    const [current, setCurrent] = useState(1);
    const [draft, setDraft] = useState("1");
    const currentRef = useRef(1);
    const pinPage = useRef(0);
    const pagesRef = useRef<NodeListOf<HTMLElement> | null>(null);
    const scrollLock = useRef(false);
    const editing = useRef(false);
    const draftAtFocus = useRef("1");
    const draftRef = useRef("1");
    draftRef.current = draft;

    const jumpToPage = (page: number) => {
        const next = parsePdfGoto(String(page), total);
        if (!next) return;
        currentRef.current = next;
        pinPage.current = next;
        editing.current = false;
        const shown = String(next);
        draftAtFocus.current = shown;
        draftRef.current = shown;
        setCurrent(next);
        setDraft(shown);
        onReveal(next);
        const scroller = scrollerRef.current;
        const el = scroller?.querySelector<HTMLElement>(`[data-pdf-page="${next}"]`);
        if (scroller && el) {
            scrollLock.current = true;
            scrollPdfPageToTop(scroller, el);
            scrollLock.current = false;
        }
        // Drop focus after the draft matches the destination, so blur does not
        // commit whatever was typed before this turn.
        inputRef.current?.blur();
    };

    const commitGoto = (raw: string) => {
        const next = parsePdfGoto(raw, total);
        if (!next) {
            const shown = String(currentRef.current);
            draftAtFocus.current = shown;
            draftRef.current = shown;
            // The field keeps focus after a rejected Enter or 前往. Leave the
            // edit open so a scroll does not rewrite the box under the caret.
            editing.current = inputRef.current === document.activeElement;
            setDraft(shown);
            return;
        }
        jumpToPage(next);
    };

    const stepPage = (delta: number) => {
        // The label trails a fling by a frame. Step from the page on screen, or
        // the click lands behind the scroll. A jump that is still settling uses
        // its own page: the shells above it may not have their real height yet.
        let base = currentRef.current;
        if (!pinPage.current) {
            const scroller = scrollerRef.current;
            const pages = pagesRef.current;
            if (scroller && pages) base = pdfPageAtScrollerTop(scroller, pages) || base;
        }
        const next = parsePdfGoto(String(base + delta), total);
        if (next) jumpToPage(next);
    };

    // A real click is press then, later, click. Acting on both turns two pages
    // once the mouse is held past the next task. Mouse acts on press. A keyboard
    // click has detail 0 and no press, so it still turns once.
    const press = (event: React.MouseEvent, act: () => void) => {
        if (event.button !== 0) return;
        event.preventDefault();
        act();
    };
    const activate = (event: React.MouseEvent, act: () => void) => {
        if (event.detail !== 0) return;
        act();
    };

    useEffect(() => {
        const scroller = scrollerRef.current;
        const pagesBox = pagesBoxRef.current;
        if (!scroller) return undefined;
        // Page shells are already mounted. Reuse the list so a scroll frame does
        // not walk the document again.
        const pages = scroller.querySelectorAll<HTMLElement>("[data-pdf-page]");
        pagesRef.current = pages;
        let frame = 0;
        let pointerDown = false;
        let aligning = false;
        const readPage = () => {
            frame = 0;
            const next = pdfPageAtScrollerTop(scroller, pages);
            if (!next || next === currentRef.current) return;
            currentRef.current = next;
            setCurrent(next);
            if (!editing.current) {
                draftRef.current = String(next);
                setDraft(String(next));
            }
        };
        // Only a size change pulls a jump back to the top of its page. A scroll
        // must not, or a short wheel flick is undone on the next frame.
        const realign = () => {
            const pinned = pinPage.current;
            const el = pinned ? pages[pinned - 1] : undefined;
            if (!el || aligning) return;
            aligning = true;
            scrollLock.current = true;
            scrollPdfPageToTop(scroller, el);
            scrollLock.current = false;
            aligning = false;
        };
        const scheduleRead = () => {
            if (frame) return;
            frame = requestAnimationFrame(readPage);
        };
        const onScroll = () => {
            if (scrollLock.current) return;
            // A click does not scroll. A drag is the pointer still being down.
            if (pointerDown) pinPage.current = 0;
            else if (pinPage.current) {
                const el = pages[pinPage.current - 1];
                // Measure now, not on the next frame. A translation card scrolls
                // during layout, and the resize observer runs before that frame.
                // Waiting would let the observer pull the jumped page back on top
                // of the card. Normal reading has no pin, so this does not run
                // on every scroll.
                if (el && Math.abs(el.getBoundingClientRect().top - scroller.getBoundingClientRect().top) >= 1) {
                    pinPage.current = 0;
                }
            }
            scheduleRead();
        };
        const onPointerDown = () => { pointerDown = true; };
        const onPointerUp = () => { pointerDown = false; };
        scroller.addEventListener("scroll", onScroll, { passive: true });
        scroller.addEventListener("pointerdown", onPointerDown);
        window.addEventListener("pointerup", onPointerUp);
        window.addEventListener("pointercancel", onPointerUp);
        const resize = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(() => {
            // scrollTop can change the scrollbar and re-enter this callback.
            if (aligning) return;
            realign();
            if (!pinPage.current || pinPage.current !== currentRef.current) scheduleRead();
        });
        resize?.observe(pagesBox ?? scroller);
        return () => {
            pagesRef.current = null;
            scroller.removeEventListener("scroll", onScroll);
            scroller.removeEventListener("pointerdown", onPointerDown);
            window.removeEventListener("pointerup", onPointerUp);
            window.removeEventListener("pointercancel", onPointerUp);
            resize?.disconnect();
            if (frame) cancelAnimationFrame(frame);
        };
    }, [pagesBoxRef, scrollerRef, total]);

    return (
        <form
            className="companion-pdf-pager"
            data-testid="companion-pdf-pager"
            aria-label={tailText(lang, `PDF pages, page ${current} of ${total}`, `PDF 页码，第 ${current} 页，共 ${total} 页`)}
            onSubmit={(event) => {
                event.preventDefault();
                commitGoto(draftRef.current);
            }}
            onContextMenu={(event) => event.stopPropagation()}
        >
            <button
                type="button"
                data-testid="companion-pdf-page-prev"
                aria-label={tailText(lang, "Previous page", "前一页")}
                title={tailText(lang, "Previous page", "前一页")}
                disabled={current <= 1}
                onMouseDown={(event) => press(event, () => stepPage(-1))}
                onClick={(event) => activate(event, () => stepPage(-1))}
            >
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="M14 6 8 12l6 6" />
                    <path d="M8 6v12" />
                </svg>
            </button>
            <label className="companion-pdf-pager-field">
                {lang.startsWith("zh") ? <span>第</span> : null}
                <input
                    ref={inputRef}
                    className="companion-pdf-pager-input"
                    data-testid="companion-pdf-goto"
                    inputMode="numeric"
                    autoComplete="off"
                    spellCheck={false}
                    aria-label={tailText(lang, "Go to page", "跳转到页码")}
                    title={tailText(lang, "Type a page, then press Enter or Go", "输入页码，回车或点前往")}
                    value={draft}
                    onChange={(event) => {
                        const value = event.target.value.replace(/\D/g, "").slice(0, 6);
                        editing.current = true;
                        draftRef.current = value;
                        setDraft(value);
                    }}
                    onFocus={(event) => {
                        editing.current = true;
                        draftAtFocus.current = event.currentTarget.value;
                        event.currentTarget.select();
                    }}
                    onBlur={() => {
                        editing.current = false;
                        if (draftRef.current.trim() === draftAtFocus.current.trim()) {
                            setDraft(String(currentRef.current));
                            return;
                        }
                        commitGoto(draftRef.current);
                    }}
                />
                <span data-testid="companion-pdf-page-total">/ {total}{tailText(lang, "", " 页")}</span>
            </label>
            <button
                type="button"
                className="companion-pdf-pager-go"
                data-testid="companion-pdf-goto-go"
                aria-label={tailText(lang, "Go", "前往")}
                title={tailText(lang, "Go to this page", "前往该页")}
                onMouseDown={(event) => press(event, () => commitGoto(draftRef.current))}
                onClick={(event) => activate(event, () => commitGoto(draftRef.current))}
            >
                {tailText(lang, "Go", "前往")}
            </button>
            <button
                type="button"
                data-testid="companion-pdf-page-next"
                aria-label={tailText(lang, "Next page", "后一页")}
                title={tailText(lang, "Next page", "后一页")}
                disabled={current >= total}
                onMouseDown={(event) => press(event, () => stepPage(1))}
                onClick={(event) => activate(event, () => stepPage(1))}
            >
                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                    <path d="m10 6 6 6-6 6" />
                    <path d="M16 6v12" />
                </svg>
            </button>
        </form>
    );
}

function revealRailItem(rail: HTMLElement, chip: HTMLElement): boolean {
    const railBox = rail.getBoundingClientRect();
    const chipBox = chip.getBoundingClientRect();
    if (railBox.height < 1 || chipBox.height < 1) return false;
    if (chipBox.top < railBox.top) rail.scrollTop += chipBox.top - railBox.top;
    else if (chipBox.bottom > railBox.bottom) rail.scrollTop += chipBox.bottom - railBox.bottom;
    return true;
}

type RailFocus = {
    id: string;
    page: number;
    gen: number;
    listeners: Set<() => void>;
};

function publishRailFocus(focus: RailFocus, id: string, page: number): number {
    focus.gen += 1;
    focus.id = id;
    focus.page = page;
    focus.listeners.forEach((listener) => listener());
    return focus.gen;
}

function releaseRailFocus(focus: RailFocus, gen: number): void {
    if (focus.gen !== gen || !focus.id) return;
    focus.id = "";
    focus.page = 0;
    focus.listeners.forEach((listener) => listener());
}

function pdfBookmarkPageSample(root: HTMLElement, page: number) {
    const el = root.querySelector<HTMLElement>(`[data-pdf-page="${page}"]`);
    if (!el) return null;
    const pageBox = el.getBoundingClientRect();
    if (pageBox.height < 1) return null;
    const scrollerBox = root.getBoundingClientRect();
    return {
        pageTop: pageBox.top - scrollerBox.top + root.scrollTop,
        pageHeight: pageBox.height,
        scrollTop: root.scrollTop,
    };
}

/** A page that has its canvas but not its pdf.js page is still a letter-size
 *  shell. The jump has to keep the mark until those shells grow. A page that
 *  was never revealed has no canvas and stays a shell, so it does not count. */
function pdfBookmarkPageLoading(root: HTMLElement, page: number): boolean {
    const pages = root.querySelectorAll<HTMLElement>("[data-pdf-page]");
    for (const el of pages) {
        if (el.querySelector(".companion-pdf-canvas") && !el.hasAttribute("data-pdf-ready")) return true;
    }
    const target = root.querySelector<HTMLElement>(`[data-pdf-page="${page}"]`);
    return !target?.hasAttribute("data-pdf-ready");
}

/** Left side list: bookmarks above, notes below. The paper keeps at least PDF_BOOKMARK_RAIL_PDF_MIN. */
export const PDF_BOOKMARK_RAIL_DEFAULT = 156;
export const PDF_BOOKMARK_RAIL_MIN = 96;
export const PDF_BOOKMARK_RAIL_MAX = 480;
/** Collapsed rail. Matches the fold button width in 110-mc-app-shell.css. */
export const PDF_BOOKMARK_RAIL_FOLDED = 24;
const PDF_BOOKMARK_RAIL_PDF_MIN = 240;
const PDF_BOOKMARK_RAIL_STEP = 16;
export const PDF_BOOKMARK_RAIL_STORAGE_KEY = "maclaw.companionPdf.bookmarkRailPx";

/** stageWidth 0 means the stage is not measured yet, so only the hard cap applies. */
export function clampPdfBookmarkRailWidth(width: number, stageWidth: number): number {
    if (!Number.isFinite(width)) return PDF_BOOKMARK_RAIL_DEFAULT;
    const room = Number.isFinite(stageWidth) && stageWidth > 0
        ? stageWidth - PDF_BOOKMARK_RAIL_PDF_MIN
        : PDF_BOOKMARK_RAIL_MAX;
    const max = Math.max(PDF_BOOKMARK_RAIL_MIN, Math.min(PDF_BOOKMARK_RAIL_MAX, room));
    return Math.round(Math.min(max, Math.max(PDF_BOOKMARK_RAIL_MIN, width)));
}

/**
 * A request that still lands on the paper reserve keeps a wider saved width.
 * Pulling inward, past that edge, adopts the narrower width.
 */
export function nextPdfBookmarkRailPreferred(preferred: number, requested: number, stageWidth: number): number {
    if (!Number.isFinite(requested)) return clampPdfBookmarkRailWidth(preferred, 0);
    const cap = clampPdfBookmarkRailWidth(PDF_BOOKMARK_RAIL_MAX, stageWidth);
    const shown = clampPdfBookmarkRailWidth(requested, stageWidth);
    if (shown >= cap) return clampPdfBookmarkRailWidth(Math.max(preferred, cap), 0);
    return shown;
}

function readPdfBookmarkRailWidth(): number {
    try {
        const raw = localStorage.getItem(PDF_BOOKMARK_RAIL_STORAGE_KEY);
        if (raw == null || raw.trim() === "") return PDF_BOOKMARK_RAIL_DEFAULT;
        return clampPdfBookmarkRailWidth(Number(raw), 0);
    } catch {
        return PDF_BOOKMARK_RAIL_DEFAULT;
    }
}

function writePdfBookmarkRailWidth(width: number): void {
    try {
        localStorage.setItem(PDF_BOOKMARK_RAIL_STORAGE_KEY, String(width));
    } catch {
        // Private mode can reject the write. The width still applies this visit.
    }
}

/** The side rail: outline on top, bookmarks in the middle, notes below.
 *  The list owns its page highlight. A scroll must not re-render every page. */
function PdfReaderRail({
    lang,
    path,
    outline,
    bookmarks,
    annotations,
    scrollerRef,
    outlineFocusRef,
    focusRef,
    annotationFocusRef,
    collapsed,
    onCollapsedChange,
    onJumpOutline,
    onJump,
    onJumpAnnotation,
}: {
    lang: string;
    path: string;
    outline: PdfOutlineItem[];
    bookmarks: PdfBookmark[];
    annotations: PdfTranslation[];
    scrollerRef: React.RefObject<HTMLDivElement | null>;
    outlineFocusRef: React.MutableRefObject<RailFocus>;
    focusRef: React.MutableRefObject<RailFocus>;
    annotationFocusRef: React.MutableRefObject<RailFocus>;
    collapsed?: boolean;
    onCollapsedChange?: (next: boolean) => void;
    onJumpOutline: (item: PdfOutlineItem) => void;
    onJump: (bookmark: PdfBookmark) => void;
    onJumpAnnotation: (note: PdfTranslation) => void;
}) {
    const outlineRailRef = useRef<HTMLDivElement>(null);
    const railRef = useRef<HTMLDivElement>(null);
    const notesRailRef = useRef<HTMLDivElement>(null);
    // A store write (a translation starting, a card drag) rebuilds the lists
    // even when the rail did not change. Re-revealing on those writes would
    // yank a list the reader scrolled by hand back to the current page.
    const outlineRevealKey = useRef("");
    const bookmarkRevealKey = useRef("");
    const noteRevealKey = useRef("");
    const columnRef = useRef<HTMLDivElement>(null);
    const [readingPage, setReadingPage] = useState(1);
    const [focusEpoch, setFocusEpoch] = useState(0);
    const [preferredWidth, setPreferredWidth] = useState(readPdfBookmarkRailWidth);
    const [stageWidth, setStageWidth] = useState(0);
    const [railDragging, setRailDragging] = useState(false);
    // The divider starts open. Folding only hides this visit's list; the saved
    // width comes back on the next expand.
    const [localCollapsed, setLocalCollapsed] = useState(false);
    const railCollapsed = collapsed ?? localCollapsed;
    const railCollapsedRef = useRef(railCollapsed);
    railCollapsedRef.current = railCollapsed;
    const setRailCollapsed = useCallback((next: boolean | ((prev: boolean) => boolean)) => {
        const value = typeof next === "function" ? next(railCollapsedRef.current) : next;
        railCollapsedRef.current = value;
        if (onCollapsedChange) onCollapsedChange(value);
        else setLocalCollapsed(value);
    }, [onCollapsedChange]);
    const [expandedOutlineIds, setExpandedOutlineIds] = useState<Set<string>>(() => defaultExpandedOutlineIds(outline));
    const outlineCount = useMemo(() => countPdfOutlineItems(outline), [outline]);
    const outlineRows = useMemo(() => flattenPdfOutline(outline, expandedOutlineIds), [outline, expandedOutlineIds]);
    const columnId = useId();
    const preferredRef = useRef(preferredWidth);
    preferredRef.current = preferredWidth;
    const dragStopRef = useRef<(() => void) | null>(null);
    const railMountedRef = useRef(true);
    const railWidth = clampPdfBookmarkRailWidth(preferredWidth, stageWidth);

    const outlineInitRef = useRef<{ path: string; outline: PdfOutlineItem[] }>({ path, outline });
    useEffect(() => {
        if (outlineInitRef.current.path === path && outlineInitRef.current.outline === outline) return;
        outlineInitRef.current = { path, outline };
        setExpandedOutlineIds(defaultExpandedOutlineIds(outline));
        outlineRevealKey.current = "";
    }, [outline, path]);

    const rememberRailWidth = (next: number) => {
        const width = clampPdfBookmarkRailWidth(next, 0);
        preferredRef.current = width;
        setPreferredWidth(width);
        writePdfBookmarkRailWidth(width);
    };

    useEffect(() => {
        // StrictMode runs this cleanup once on mount. The flag has to be true
        // again, or the first drag never clears its highlight.
        railMountedRef.current = true;
        return () => {
            railMountedRef.current = false;
            dragStopRef.current?.();
        };
    }, []);

    useEffect(() => {
        const stage = columnRef.current?.parentElement;
        if (!stage || typeof ResizeObserver === "undefined") return undefined;
        const apply = () => setStageWidth(stage.clientWidth);
        apply();
        const observer = new ResizeObserver(apply);
        observer.observe(stage);
        return () => observer.disconnect();
    }, []);

    useEffect(() => {
        for (const focus of [outlineFocusRef.current, focusRef.current, annotationFocusRef.current]) {
            focus.gen += 1;
            focus.id = "";
            focus.page = 0;
        }
        // A share import can keep the host's ids. The new document still has
        // to reveal its own first row, so forget the previous reveal.
        outlineRevealKey.current = "";
        bookmarkRevealKey.current = "";
        noteRevealKey.current = "";
        setReadingPage(1);
    }, [path, outlineFocusRef, focusRef, annotationFocusRef]);

    useEffect(() => {
        const outlineFocus = outlineFocusRef.current;
        const bookmarkFocus = focusRef.current;
        const noteFocus = annotationFocusRef.current;
        const onFocus = (focus: RailFocus) => () => {
            if (focus.page > 0) {
                setReadingPage(focus.page);
            } else {
                // The jump let go, or the bookmark/note was removed. The
                // highlight belongs to the page under the bar again.
                const scroller = scrollerRef.current;
                const pages = scroller?.querySelectorAll<HTMLElement>("[data-pdf-page]");
                const next = scroller && pages ? pdfPageAtScrollerTop(scroller, pages) : 0;
                if (next > 0) setReadingPage(next);
            }
            setFocusEpoch((epoch) => epoch + 1);
        };
        const onOutlineFocus = onFocus(outlineFocus);
        const onBookmarkFocus = onFocus(bookmarkFocus);
        const onNoteFocus = onFocus(noteFocus);
        outlineFocus.listeners.add(onOutlineFocus);
        bookmarkFocus.listeners.add(onBookmarkFocus);
        noteFocus.listeners.add(onNoteFocus);
        return () => {
            outlineFocus.listeners.delete(onOutlineFocus);
            bookmarkFocus.listeners.delete(onBookmarkFocus);
            noteFocus.listeners.delete(onNoteFocus);
        };
    }, [outlineFocusRef, focusRef, annotationFocusRef, scrollerRef]);

    useEffect(() => {
        const scroller = scrollerRef.current;
        if (!scroller) return undefined;
        let frame = 0;
        const read = () => {
            frame = 0;
            // A jump parks the mark 72px down, so the previous page can still
            // own the top edge. Keep the jumped page until the reader scrolls.
            // Any list's jump pins its page the same way.
            const outlinePin = outlineFocusRef.current;
            const bookmarkPin = focusRef.current;
            const notePin = annotationFocusRef.current;
            const focus = outlinePin.id && outlinePin.page > 0
                ? outlinePin
                : bookmarkPin.id && bookmarkPin.page > 0
                    ? bookmarkPin
                    : notePin.id && notePin.page > 0
                        ? notePin
                        : null;
            if (focus) {
                setReadingPage((current) => (current === focus.page ? current : focus.page));
                return;
            }
            const pages = scroller.querySelectorAll<HTMLElement>("[data-pdf-page]");
            const next = pdfPageAtScrollerTop(scroller, pages);
            if (next > 0) setReadingPage((current) => (current === next ? current : next));
        };
        const onScroll = () => {
            if (!frame) frame = requestAnimationFrame(read);
        };
        scroller.addEventListener("scroll", onScroll, { passive: true });
        read();
        return () => {
            scroller.removeEventListener("scroll", onScroll);
            if (frame) cancelAnimationFrame(frame);
        };
    }, [scrollerRef, outlineFocusRef, focusRef, annotationFocusRef]);

    const activeOutlineId = useMemo(() => {
        const focusedId = outlineFocusRef.current.id;
        const target = focusedId || findActiveOutlineId(outline, readingPage);
        return resolveVisibleOutlineId(outline, target, outlineRows);
        // focusEpoch ensures we re-read outlineFocusRef.current.id after a jump or release
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [outline, outlineRows, readingPage, focusEpoch, outlineFocusRef]);

    useEffect(() => {
        if (railCollapsed || outline.length === 0) return;
        const rail = outlineRailRef.current;
        if (!rail || !activeOutlineId) return;
        const key = `${readingPage}|${activeOutlineId}|${outlineCount}`;
        if (outlineRevealKey.current === key) return;
        const chip = /^[a-z0-9_]+$/i.test(activeOutlineId)
            ? rail.querySelector<HTMLElement>(`[data-pdf-outline="${activeOutlineId}"]`)
            : Array.from(rail.querySelectorAll<HTMLElement>("[data-pdf-outline]"))
                .find((el) => el.getAttribute("data-pdf-outline") === activeOutlineId) ?? null;
        if (chip && revealRailItem(rail, chip)) {
            outlineRevealKey.current = key;
        }
    }, [readingPage, activeOutlineId, outline.length, outlineCount, railCollapsed]);

    useEffect(() => {
        // A folded list has no box. Leave the reveal key so opening it again
        // does not pull a hand-scrolled list back to the current page.
        if (railCollapsed) return;
        const rail = railRef.current;
        if (!rail) return;
        const focus = focusRef.current;
        // A store write can rebuild the list without changing what the rail
        // shows. Skip the DOM work when page, target, and row order all match.
        const key = `${readingPage}|${focus.id}|${bookmarks.map((bookmark) => bookmark.id).join(",")}`;
        if (bookmarkRevealKey.current === key) return;
        // Match the attribute. An id is not a CSS identifier, and a selector
        // built from it breaks on quotes.
        const focused = focus.id
            ? Array.from(rail.querySelectorAll<HTMLElement>("[data-pdf-bookmark]")).find((el) => el.getAttribute("data-pdf-bookmark") === focus.id) ?? null
            : null;
        const onThisPage = focused?.getAttribute("data-pdf-bookmark-page") === String(readingPage);
        const chip = onThisPage
            ? focused
            : rail.querySelector<HTMLElement>(`[data-pdf-bookmark-page="${readingPage}"]`);
        if (focus.id && !bookmarks.some((bookmark) => bookmark.id === focus.id)) {
            focus.gen += 1;
            focus.id = "";
            focus.page = 0;
            focus.listeners.forEach((listener) => listener());
            return;
        }
        if (chip && revealRailItem(rail, chip)) bookmarkRevealKey.current = key;
    }, [readingPage, bookmarks, focusEpoch, focusRef, railCollapsed]);

    // The note list keeps its own current row for the same reasons: a note
    // that spans pages is current on each of them, and a jump names one note.
    useEffect(() => {
        if (railCollapsed) return;
        const rail = notesRailRef.current;
        if (!rail) return;
        const focus = annotationFocusRef.current;
        const key = `${readingPage}|${focus.id}|${annotations.map((note) => note.id).join(",")}`;
        if (noteRevealKey.current === key) return;
        const focused = focus.id
            ? Array.from(rail.querySelectorAll<HTMLElement>("[data-pdf-note]")).find((el) => el.getAttribute("data-pdf-note") === focus.id) ?? null
            : null;
        const onThisPage = focused
            ? (focused.getAttribute("data-pdf-note-pages") ?? "").split(/\s+/).includes(String(readingPage))
            : false;
        const chip = onThisPage
            ? focused
            : rail.querySelector<HTMLElement>(`[data-pdf-note-pages~="${readingPage}"]`);
        if (focus.id && !annotations.some((note) => note.id === focus.id)) {
            focus.gen += 1;
            focus.id = "";
            focus.page = 0;
            focus.listeners.forEach((listener) => listener());
            return;
        }
        if (chip && revealRailItem(rail, chip)) noteRevealKey.current = key;
    }, [readingPage, annotations, focusEpoch, annotationFocusRef, railCollapsed]);

    const resizeLabel = pdfReaderText(lang, "Drag to resize the side list", "拖动调整侧栏宽度", "Хажуугийн жагсаалтын өргөнийг өөрчлөх");
    const foldLabel = railCollapsed
        ? (outline.length > 0
            ? pdfReaderText(lang, "Expand contents, bookmarks, and notes", "展开目录、书签和批注", "Гарчиг, хавчуурга, тэмдэглэлийг дэлгэх")
            : pdfReaderText(lang, "Expand bookmarks and notes", "展开书签和批注", "Хавчуурга ба тэмдэглэлийг дэлгэх"))
        : (outline.length > 0
            ? pdfReaderText(lang, "Collapse contents, bookmarks, and notes", "折叠目录、书签和批注", "Гарчиг, хавчуурга, тэмдэглэлийг хураах")
            : pdfReaderText(lang, "Collapse bookmarks and notes", "折叠书签和批注", "Хавчуурга ба тэмдэглэлийг хураах"));
    const toggleOutlineNode = (id: string) => {
        setExpandedOutlineIds((current) => {
            const next = new Set(current);
            if (next.has(id)) next.delete(id);
            else next.add(id);
            return next;
        });
    };
    const handleJumpOutline = (item: PdfOutlineItem) => {
        const ancestors = findOutlineAncestorIds(outline, item.id);
        if (ancestors.length > 0) {
            setExpandedOutlineIds((current) => {
                if (ancestors.every((id) => current.has(id))) return current;
                const next = new Set(current);
                for (const id of ancestors) next.add(id);
                return next;
            });
        }
        onJumpOutline(item);
    };
    const railMax = clampPdfBookmarkRailWidth(PDF_BOOKMARK_RAIL_MAX, stageWidth);

    const startRailResize = (event: React.PointerEvent<HTMLDivElement>) => {
        if (event.button !== 0) return;
        event.preventDefault();
        event.stopPropagation();
        dragStopRef.current?.();
        const handle = event.currentTarget;
        try { handle.setPointerCapture(event.pointerId); } catch { /* jsdom */ }
        const pointerId = event.pointerId;
        const startX = event.clientX;
        const startShown = railWidth;
        const startPreferred = preferredRef.current;
        const previousCursor = document.body.style.cursor;
        const previousSelect = document.body.style.userSelect;
        document.body.style.cursor = "col-resize";
        document.body.style.userSelect = "none";
        setRailDragging(true);
        const end = (ev?: PointerEvent) => {
            if (ev && ev.pointerId !== pointerId) return;
            window.removeEventListener("pointermove", move, true);
            window.removeEventListener("pointerup", end, true);
            window.removeEventListener("pointercancel", end, true);
            document.body.style.cursor = previousCursor;
            document.body.style.userSelect = previousSelect;
            if (dragStopRef.current === end) dragStopRef.current = null;
            if (railMountedRef.current) setRailDragging(false);
            writePdfBookmarkRailWidth(preferredRef.current);
        };
        const move = (ev: PointerEvent) => {
            if (ev.pointerId !== pointerId) return;
            ev.preventDefault();
            const measured = columnRef.current?.parentElement?.clientWidth ?? 0;
            const stageW = measured > 0 ? measured : stageWidth;
            const next = nextPdfBookmarkRailPreferred(startPreferred, startShown + ev.clientX - startX, stageW);
            if (next === preferredRef.current) return;
            preferredRef.current = next;
            setPreferredWidth(next);
        };
        dragStopRef.current = end;
        window.addEventListener("pointermove", move, true);
        window.addEventListener("pointerup", end, true);
        window.addEventListener("pointercancel", end, true);
    };

    return (
        <div
            ref={columnRef}
            className="companion-pdf-bookmark-column"
            data-testid="pdf-bookmark-column"
            data-collapsed={railCollapsed ? "true" : "false"}
            style={railCollapsed
                ? { width: PDF_BOOKMARK_RAIL_FOLDED, flexBasis: PDF_BOOKMARK_RAIL_FOLDED }
                : { width: railWidth, flexBasis: railWidth }}
            onClick={(event) => {
                // The folded strip is empty except for the button. A click on
                // the strip opens the list; the button handles its own click.
                if (!railCollapsed || event.target !== event.currentTarget) return;
                setRailCollapsed(false);
            }}
        >
            <button
                type="button"
                className="companion-pdf-bookmark-fold"
                data-testid="pdf-bookmark-fold"
                aria-expanded={!railCollapsed}
                aria-controls={columnId}
                aria-label={foldLabel}
                title={foldLabel}
                onPointerDown={(event) => event.stopPropagation()}
                onClick={(event) => {
                    event.stopPropagation();
                    // The first click of a double-click already folds or opens.
                    // The second click would undo it. The line beside the button
                    // still resets the width.
                    if (event.detail > 1) return;
                    setRailCollapsed((collapsed) => !collapsed);
                }}
            >
                <svg data-icon={railCollapsed ? "expand" : "collapse"} viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false">
                    <path
                        d={railCollapsed ? "M6 3.5 10.5 8 6 12.5" : "M10 3.5 5.5 8 10 12.5"}
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="1.6"
                        strokeLinecap="round"
                        strokeLinejoin="round"
                    />
                </svg>
            </button>
            <div id={columnId} className="companion-pdf-bookmark-body" hidden={railCollapsed}>
            {outline.length > 0 ? (
                <section
                    className={[
                        "companion-pdf-rail-section",
                        "companion-pdf-rail-section--outline",
                        (bookmarks.length > 0 && annotations.length > 0)
                            ? "companion-pdf-rail-section--triple"
                            : (bookmarks.length > 0 || annotations.length > 0)
                                ? "companion-pdf-rail-section--capped"
                                : "",
                    ].filter(Boolean).join(" ")}
                >
                    <p className="companion-pdf-rail-title" data-testid="pdf-outline-title">
                        {pdfReaderText(lang, "Contents", "目录", "Гарчиг")}
                        <span className="companion-pdf-rail-count">{outlineCount}</span>
                    </p>
                    <div
                        ref={outlineRailRef}
                        className="companion-pdf-outline"
                        data-testid="pdf-outline-rail"
                        role="navigation"
                        aria-label={pdfReaderText(lang, "Contents", "目录", "Гарчиг")}
                    >
                        {outlineRows.map(({ item, depth, hasChildren, expanded }) => {
                            const here = item.id === activeOutlineId;
                            const indent = Math.min(depth, 5) * 12;
                            return (
                                <div
                                    key={item.id}
                                    className="companion-pdf-outline-row"
                                    style={{ paddingLeft: indent }}
                                >
                                    {hasChildren ? (
                                        <button
                                            type="button"
                                            className="companion-pdf-outline-toggle"
                                            data-testid={`pdf-outline-toggle-${item.id}`}
                                            aria-expanded={expanded}
                                            aria-label={expanded
                                                ? pdfReaderText(lang, `Collapse ${item.title}`, `折叠 ${item.title}`, `${item.title} хураах`)
                                                : pdfReaderText(lang, `Expand ${item.title}`, `展开 ${item.title}`, `${item.title} дэлгэх`)}
                                            onClick={(event) => {
                                                event.stopPropagation();
                                                toggleOutlineNode(item.id);
                                            }}
                                        >
                                            <svg viewBox="0 0 12 12" width="10" height="10" aria-hidden="true" focusable="false">
                                                <path
                                                    d={expanded ? "M2.5 4.25 6 7.75 9.5 4.25" : "M4.25 2.5 7.75 6 4.25 9.5"}
                                                    fill="none"
                                                    stroke="currentColor"
                                                    strokeWidth="1.5"
                                                    strokeLinecap="round"
                                                    strokeLinejoin="round"
                                                />
                                            </svg>
                                        </button>
                                    ) : (
                                        <span className="companion-pdf-outline-spacer" aria-hidden="true" />
                                    )}
                                    <button
                                        type="button"
                                        className={here ? "companion-pdf-outline-item companion-pdf-outline-item--here" : "companion-pdf-outline-item"}
                                        data-pdf-outline={item.id}
                                        data-pdf-outline-page={item.page ?? undefined}
                                        data-testid={`pdf-outline-${item.id}`}
                                        disabled={item.page === null && !hasChildren}
                                        title={item.page !== null
                                            ? pdfReaderText(lang, `Page ${item.page}, ${item.title}`, `第 ${item.page} 页，${item.title}`, `${item.page}-р хуудас, ${item.title}`)
                                            : item.title}
                                        aria-current={here ? "true" : undefined}
                                        onClick={() => {
                                            if (item.page !== null) handleJumpOutline(item);
                                            else if (hasChildren) toggleOutlineNode(item.id);
                                        }}
                                    >
                                        <span className="companion-pdf-outline-name">{item.title}</span>
                                        {item.page !== null ? (
                                            <span className="companion-pdf-outline-page">{item.page}</span>
                                        ) : null}
                                    </button>
                                </div>
                            );
                        })}
                    </div>
                </section>
            ) : null}
            {bookmarks.length > 0 ? (
                <section
                    className={[
                        "companion-pdf-rail-section",
                        "companion-pdf-rail-section--bookmarks",
                        outline.length > 0 ? "companion-pdf-rail-section--divided" : "",
                        (outline.length > 0 && annotations.length > 0)
                            ? "companion-pdf-rail-section--triple"
                            : annotations.length > 0
                                ? "companion-pdf-rail-section--capped"
                                : "",
                    ].filter(Boolean).join(" ")}
                >
                    <p className="companion-pdf-rail-title" data-testid="pdf-bookmark-title">
                        {pdfReaderText(lang, "Bookmarks", "书签", "Хавчуурга")}
                        <span className="companion-pdf-rail-count">{bookmarks.length}</span>
                    </p>
                    <div
                        ref={railRef}
                        className="companion-pdf-bookmarks"
                        data-testid="pdf-bookmark-rail"
                        role="navigation"
                        aria-label={pdfReaderText(lang, "Bookmarks", "书签", "Хавчуурга")}
                    >
                        {bookmarks.map((bookmark) => {
                            // A jump names one bookmark. Otherwise every bookmark on
                            // the page under the bar is the current one.
                            const focusedId = focusRef.current.id;
                            const here = focusedId ? bookmark.id === focusedId : bookmark.page === readingPage;
                            return (
                            <button
                                key={bookmark.id}
                                type="button"
                                className={here ? "companion-pdf-bookmark companion-pdf-bookmark--here" : "companion-pdf-bookmark"}
                                data-pdf-bookmark={bookmark.id}
                                data-pdf-bookmark-page={bookmark.page}
                                data-testid={`pdf-bookmark-${bookmark.id}`}
                                title={pdfBookmarkChipLabel(lang, bookmark)}
                                aria-label={pdfBookmarkChipLabel(lang, bookmark)}
                                aria-current={here ? "true" : undefined}
                                onClick={() => onJump(bookmark)}
                            >
                                <span className="companion-pdf-bookmark-page">{bookmark.page}</span>
                                <span className="companion-pdf-bookmark-swatch" aria-hidden="true">
                                    <PdfBookmarkRibbon color={bookmark.color} />
                                </span>
                                <span className="companion-pdf-bookmark-name">{bookmark.name}</span>
                            </button>
                            );
                        })}
                        {bookmarks.length >= PDF_BOOKMARK_LIMIT ? (
                            <p className="companion-pdf-bookmark-cap" data-testid="pdf-bookmark-cap">
                                {pdfReaderText(lang, "Showing the latest 200 bookmarks", "只保留最近 200 条书签", "Сүүлийн 200 хавчуурга")}
                            </p>
                        ) : null}
                    </div>
                </section>
            ) : null}
            {annotations.length > 0 ? (
                <section
                    className={[
                        "companion-pdf-rail-section",
                        "companion-pdf-rail-section--annotations",
                        (outline.length > 0 || bookmarks.length > 0) ? "companion-pdf-rail-section--divided" : "",
                        (outline.length > 0 && bookmarks.length > 0) ? "companion-pdf-rail-section--triple" : "",
                    ].filter(Boolean).join(" ")}
                >
                    <p className="companion-pdf-rail-title" data-testid="pdf-note-title">
                        {pdfReaderText(lang, "Notes", "批注", "Тэмдэглэл")}
                        <span className="companion-pdf-rail-count">{annotations.length}</span>
                    </p>
                    <div
                        ref={notesRailRef}
                        className="companion-pdf-annotations"
                        data-testid="pdf-note-rail"
                        role="navigation"
                        aria-label={pdfReaderText(lang, "Notes", "批注", "Тэмдэглэл")}
                    >
                        {annotations.map((note) => {
                            // A jump names one note. Otherwise every note whose
                            // anchor is on the page under the bar is current.
                            const focusedId = annotationFocusRef.current.id;
                            const here = focusedId
                                ? note.id === focusedId
                                : note.parts.some((part) => part.page === readingPage);
                            const page = note.parts[0]?.page ?? 1;
                            const pages = Array.from(new Set(note.parts.map((part) => part.page))).join(" ");
                            return (
                                <button
                                    key={note.id}
                                    type="button"
                                    className={here ? "companion-pdf-note-item companion-pdf-note-item--here" : "companion-pdf-note-item"}
                                    data-pdf-note={note.id}
                                    data-pdf-note-pages={pages}
                                    data-testid={`pdf-note-${note.id}`}
                                    title={pdfAnnotationChipLabel(lang, note)}
                                    aria-label={pdfAnnotationChipLabel(lang, note)}
                                    aria-current={here ? "true" : undefined}
                                    onClick={() => onJumpAnnotation(note)}
                                >
                                    <span className="companion-pdf-bookmark-page">{page}</span>
                                    <span className="companion-pdf-note-swatch" aria-hidden="true">
                                        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" focusable="false">
                                            <path d="M4.5 4.5h15v11h-8.5L7 19.5v-4H4.5z" />
                                            <path d="M7.5 8.5h9" />
                                            <path d="M7.5 11.5h6" />
                                        </svg>
                                    </span>
                                    <span className="companion-pdf-note-name">{pdfAnnotationName(note)}</span>
                                </button>
                            );
                        })}
                    </div>
                </section>
            ) : null}
            </div>
            {railCollapsed ? null : (
            <div
                role="separator"
                aria-orientation="vertical"
                aria-valuemin={PDF_BOOKMARK_RAIL_MIN}
                aria-valuemax={railMax}
                aria-valuenow={railWidth}
                aria-label={resizeLabel}
                title={resizeLabel}
                tabIndex={0}
                data-testid="pdf-bookmark-resize"
                data-dragging={railDragging ? "true" : "false"}
                className="companion-pdf-bookmark-resize"
                onPointerDown={startRailResize}
                onDoubleClick={() => rememberRailWidth(PDF_BOOKMARK_RAIL_DEFAULT)}
                onKeyDown={(event) => {
                    if (event.key !== "ArrowLeft" && event.key !== "ArrowRight" && event.key !== "Home" && event.key !== "End") return;
                    event.preventDefault();
                    // The window is already holding the list on this edge.
                    // Stepping further would replace a wider saved width with that temporary edge.
                    if (event.key === "ArrowRight" && railWidth < preferredWidth) return;
                    if (event.key === "ArrowLeft" && railWidth <= PDF_BOOKMARK_RAIL_MIN && preferredWidth > railWidth) return;
                    const next = event.key === "Home"
                        ? PDF_BOOKMARK_RAIL_MIN
                        : event.key === "End"
                            ? PDF_BOOKMARK_RAIL_MAX
                            : event.key === "ArrowRight"
                                ? preferredWidth + PDF_BOOKMARK_RAIL_STEP
                                : Math.min(preferredWidth, railWidth) - PDF_BOOKMARK_RAIL_STEP;
                    rememberRailWidth(next);
                }}
            />
            )}
        </div>
    );
}

/**
 * Companion-only PDF reader. Marks are stored beside the file, never inside it.
 * Other previews keep the iframe viewer.
 */
export function CompanionPdfReader({ absPath, dataUrl, previewUrl, revision = "", theme, lang, onPdfSelection, onExportSelection }: CompanionPdfReaderProps) {
    const isZh = lang.startsWith("zh");
    const readerRef = useRef<HTMLDivElement>(null);
    const scrollerRef = useRef<HTMLDivElement>(null);
    const onPdfSelectionRef = useRef(onPdfSelection);
    onPdfSelectionRef.current = onPdfSelection;
    useEffect(() => {
        const onSelect = () => {
            const root = scrollerRef.current;
            const selection = window.getSelection();
            if (!root || !selection || selection.isCollapsed || selection.rangeCount === 0) return;
            const anchor = selection.anchorNode;
            const focus = selection.focusNode;
            if (!anchor || !focus || (!root.contains(anchor) && !root.contains(focus))) return;
            const parts = selectionParts(root);
            const text = parts.map((part) => part.text.trim()).filter(Boolean).join("\n").trim();
            if (text) onPdfSelectionRef.current?.(text, parts[0]?.page ?? 0);
        };
        document.addEventListener("selectionchange", onSelect);
        return () => document.removeEventListener("selectionchange", onSelect);
    }, []);
    const [src, setSrc] = useState("");
    const [error, setError] = useState("");
    const [loading, setLoading] = useState(true);
    const [pdf, setPdf] = useState<PdfDocument | null>(null);
    const [width, setWidth] = useState(0);
    const [seen, setSeen] = useState<Record<number, boolean>>({ 1: true });
    const pagesBoxRef = useRef<HTMLDivElement>(null);
    const {
        zoom,
        renderZoom,
        zoomIn,
        zoomOut,
        resetZoom,
    } = useCompanionTouchZoom({
        scrollerRef,
        keyTargetRef: readerRef,
        enabled: !loading && Boolean(pdf),
    });
    const [marks, setMarks] = useState<PdfMark[]>(() => loadPdfMarks(absPath));
    const [outline, setOutline] = useState<PdfOutlineItem[]>([]);
    const [railCollapsed, setRailCollapsed] = useState(false);
    const [bookmarks, setBookmarks] = useState<PdfBookmark[]>(() => loadPdfBookmarks(absPath));
    const [translations, setTranslations] = useState<PdfTranslation[]>(() => loadPdfTranslations(absPath));
    // The note rail only lists annotations. Keep the array stable across
    // renders that did not touch the store; the rail's reveal effect uses it.
    const annotations = useMemo(() => translations.filter((item) => item.kind === "annotation"), [translations]);
    const [drawings, setDrawings] = useState<PdfDrawing[]>(() => loadPdfDrawings(absPath));
    const [drawMode, setDrawMode] = useState(false);
    const [drawColor, setDrawColor] = useState<PdfMarkColor>("yellow");
    const [drawTool, setDrawTool] = useState<CompanionDrawTool>("line");
    const lastShapeToolRef = useRef<PdfDrawingTool>("line");
    const [pendingNote, setPendingNote] = useState<ShownTranslation | null>(() => {
        const drafts = loadPdfTranslationDrafts(absPath);
        return pendingTranslation(drafts[drafts.length - 1]);
    });
    const [openNoteId, setOpenNoteId] = useState("");
    const [translateError, setTranslateError] = useState(() => pdfTranslationError(absPath));
    const [menu, setMenu] = useState<MenuState | null>(null);
    // Find is local to this reader. It is not stored with marks or sent to a share.
    const [findQuery, setFindQuery] = useState("");
    const [findHits, setFindHits] = useState<PdfFindHit[]>([]);
    const [findActive, setFindActive] = useState(-1);
    const [findBusy, setFindBusy] = useState(false);
    const findCacheRef = useRef<{ pdf: PdfDocument; pages: FoldedText[] } | null>(null);
    const marksRef = useRef(marks);
    marksRef.current = marks;
    const bookmarksRef = useRef(bookmarks);
    bookmarksRef.current = bookmarks;
    const placeJumpToken = useRef(0);
    const placeJumpStop = useRef<(() => void) | null>(null);
    const outlineFocusRef = useRef<RailFocus>({ id: "", page: 0, gen: 0, listeners: new Set() });
    const bookmarkFocusRef = useRef<RailFocus>({ id: "", page: 0, gen: 0, listeners: new Set() });
    const annotationFocusRef = useRef<RailFocus>({ id: "", page: 0, gen: 0, listeners: new Set() });
    const translationsRef = useRef(translations);
    translationsRef.current = translations;
    const translateBusyRef = useRef(loadPdfTranslationDrafts(absPath).length > 0);
    const pathRef = useRef(absPath);
    pathRef.current = absPath;

    const revealPage = useCallback((page: number) => {
        setSeen((current) => (current[page] ? current : { ...current, [page]: true }));
    }, []);

    const applyBookmarks = useCallback((next: PdfBookmark[]) => {
        const focus = bookmarkFocusRef.current;
        if (focus.id && !next.some((item) => item.id === focus.id)) {
            // The jump closure still holds the old place. Stop it before the
            // list forgets the bookmark, or a late page resize scrolls back.
            placeJumpToken.current += 1;
            placeJumpStop.current?.();
            releaseRailFocus(focus, focus.gen);
        }
        setBookmarks(next);
    }, []);

    const applyStoredTranslations = useCallback((path: string) => {
        const drafts = loadPdfTranslationDrafts(path);
        translateBusyRef.current = drafts.length > 0;
        const next = loadPdfTranslations(path);
        translationsRef.current = next;
        setTranslations(next);
        setPendingNote(pendingTranslation(drafts[drafts.length - 1]));
        setTranslateError(pdfTranslationError(path));
        // A note that was just deleted must not keep the jump alive; a late
        // page resize would scroll back to where it used to be.
        const focus = annotationFocusRef.current;
        if (focus.id && !next.some((item) => item.id === focus.id && item.kind === "annotation")) {
            placeJumpToken.current += 1;
            placeJumpStop.current?.();
            releaseRailFocus(focus, focus.gen);
        }
    }, []);

    useEffect(() => {
        placeJumpToken.current += 1;
        placeJumpStop.current?.();
        for (const focus of [outlineFocusRef.current, bookmarkFocusRef.current, annotationFocusRef.current]) {
            focus.gen += 1;
            focus.id = "";
            focus.page = 0;
        }
        applyStoredTranslations(absPath);
        setMarks(loadPdfMarks(absPath));
        setOutline([]);
        setBookmarks(loadPdfBookmarks(absPath));
        setDrawings(loadPdfDrawings(absPath));
        setDrawMode(false);
        setOpenNoteId("");
        setMenu(null);
        setSeen({ 1: true });
        setFindQuery("");
        setFindHits([]);
        setFindActive(-1);
        setFindBusy(false);
        findCacheRef.current = null;
        resetZoom();
    }, [absPath, applyStoredTranslations, resetZoom]);

    useEffect(() => subscribePdfTranslations((key) => {
        if (key !== pdfMarkPathKey(pathRef.current)) return;
        applyStoredTranslations(pathRef.current);
    }), [applyStoredTranslations]);

    useEffect(() => subscribePdfMarks((key) => {
        if (key !== pdfMarkPathKey(pathRef.current)) return;
        setMarks(loadPdfMarks(pathRef.current));
    }), []);

    useEffect(() => subscribePdfDrawings((key) => {
        if (key !== pdfMarkPathKey(pathRef.current)) return;
        setDrawings(loadPdfDrawings(pathRef.current));
    }), []);

    useEffect(() => subscribePdfBookmarks((key) => {
        if (key !== pdfMarkPathKey(pathRef.current)) return;
        applyBookmarks(loadPdfBookmarks(pathRef.current));
    }), [applyBookmarks]);

    // A host read slower than the startup wait can land after this reader is
    // already mounted. Re-read the mirrors instead of painting stale state.
    useEffect(() => subscribeCompanionReaderState(() => {
        setMarks(loadPdfMarks(pathRef.current));
        applyBookmarks(loadPdfBookmarks(pathRef.current));
        setDrawings(loadPdfDrawings(pathRef.current));
        applyStoredTranslations(pathRef.current);
    }), [applyBookmarks, applyStoredTranslations]);

    useEffect(() => {
        let cancelled = false;
        let objectUrl = "";
        const fail = (message: string) => {
            if (cancelled) return;
            setError(localizeTaskResultPreviewError(message, lang));
            setLoading(false);
        };
        const useSrc = (next: string) => {
            if (cancelled) return;
            setSrc(next);
            setError("");
            setLoading(false);
        };
        const tokenURL = String(previewUrl || "").trim();
        if (tokenURL && isTaskResultPdfPreviewURL(tokenURL)) {
            useSrc(taskResultPreviewURLRevision(tokenURL, revision));
            return () => { cancelled = true; };
        }
        if (dataUrl && isPdfInlineDataURL(dataUrl)) {
            const next = objectURLFromPdfDataURL(dataUrl) || dataUrl;
            if (next.startsWith("blob:")) objectUrl = next;
            useSrc(next);
            return () => {
                cancelled = true;
                if (objectUrl) URL.revokeObjectURL(objectUrl);
            };
        }
        setLoading(true);
        setError("");
        setSrc("");
        void (async () => {
            try {
                const result = await PreviewTaskResultFile(absPath) as TaskResultPreviewPayload;
                if (cancelled) return;
                const preview = String(result?.preview_url || "").trim();
                if (isTaskResultPdfPreviewURL(preview)) {
                    useSrc(taskResultPreviewURLRevision(preview, revision));
                    return;
                }
                const inline = String(result?.data_url || "");
                if (isPdfInlineDataURL(inline)) {
                    const next = objectURLFromPdfDataURL(inline) || inline;
                    if (next.startsWith("blob:")) objectUrl = next;
                    useSrc(next);
                    return;
                }
                fail(tailText(lang, "This PDF has no content to preview", "该 PDF 没有可预览的内容"));
            } catch (err) {
                fail(err instanceof Error ? err.message : String(err || ""));
            }
        })();
        return () => {
            cancelled = true;
            if (objectUrl) URL.revokeObjectURL(objectUrl);
        };
    }, [absPath, dataUrl, previewUrl, revision, isZh, lang]);

    useEffect(() => {
        if (!src) return undefined;
        let cancelled = false;
        let task: PdfLoadingTask | null = null;
        let doc: PdfDocument | null = null;
        setPdf(null);
        setOutline([]);
        void (async () => {
            try {
                const pdfjs = await import("pdfjs-dist");
                pdfjs.GlobalWorkerOptions.workerSrc = pdfjsPublicUrl("pdf.worker.min.mjs");
                const params: Record<string, unknown> = {
                    cMapUrl: pdfjsPublicUrl("cmaps/"),
                    cMapPacked: true,
                    standardFontDataUrl: pdfjsPublicUrl("standard_fonts/"),
                    isEvalSupported: false,
                    useSystemFonts: true,
                };
                if (src.startsWith("data:") || src.startsWith("blob:")) {
                    const response = await fetch(src);
                    params.data = new Uint8Array(await response.arrayBuffer());
                    params.disableRange = true;
                } else {
                    // The preview URL answers Range. The reader does not copy the file.
                    params.url = src;
                }
                task = pdfjs.getDocument(params) as unknown as PdfLoadingTask;
                const opened = await task.promise;
                if (cancelled) {
                    void opened.destroy?.();
                    return;
                }
                doc = opened;
                setPdf(opened);
                void extractPdfOutline(opened).then((items) => {
                    if (!cancelled) setOutline(items);
                });
            } catch (err) {
                if (!cancelled) setError(localizeTaskResultPreviewError(err instanceof Error ? err.message : String(err || ""), lang));
            }
        })();
        return () => {
            cancelled = true;
            task?.destroy();
            void doc?.destroy?.();
        };
    }, [src, lang]);

    useEffect(() => () => {
        placeJumpToken.current += 1;
        placeJumpStop.current?.();
    }, []);

    useEffect(() => {
        if (!pdf) return undefined;
        const needle = findQuery.trim();
        if (!needle) {
            setFindHits((current) => (current.length === 0 ? current : []));
            setFindActive((current) => (current < 0 ? current : -1));
            setFindBusy(false);
            return undefined;
        }
        // Drop the previous query's marks immediately. A long scan must not
        // keep highlighting words the box no longer contains.
        setFindHits((current) => (current.length === 0 ? current : []));
        setFindActive(-1);
        setFindBusy(true);
        let cancel = false;
        const timer = window.setTimeout(() => {
            if (cancel) return;
            void (async () => {
                const doc = pdf;
                if (findCacheRef.current?.pdf !== doc) findCacheRef.current = { pdf: doc, pages: [] };
                const cache = findCacheRef.current;
                const next: PdfFindHit[] = [];
                let seeded = false;
                const publish = (done: boolean) => {
                    if (cancel) return;
                    if (!done && next.length === 0) return;
                    const snapshot = next.slice();
                    const first = !seeded;
                    seeded = true;
                    setFindHits(snapshot);
                    setFindActive((current) => {
                        if (!snapshot.length) return -1;
                        if (!first && current >= 0 && current < snapshot.length) return current;
                        return 0;
                    });
                };
                for (let page = 1; page <= doc.numPages; page += 1) {
                    if (cancel) return;
                    let folded = cache.pages[page - 1];
                    if (!folded) {
                        let failed = false;
                        try {
                            const pdfPage = await doc.getPage(page);
                            const content = await pdfPage.getTextContent();
                            if (cancel || findCacheRef.current?.pdf !== doc) return;
                            folded = foldFindSources(pdfFindSources(content.items || []));
                        } catch {
                            if (cancel || findCacheRef.current?.pdf !== doc) return;
                            folded = foldFindSources([]);
                            failed = true;
                        }
                        if (!failed) cache.pages[page - 1] = folded;
                    }
                    for (const hit of findInFolded(folded, needle)) next.push({ page, parts: hit.parts });
                    // A warm cache would otherwise scan every page on the UI thread.
                    if (page < doc.numPages && page % 8 === 0) {
                        publish(false);
                        await new Promise<void>((resolve) => { window.setTimeout(resolve, 0); });
                        if (cancel) return;
                    }
                }
                if (cancel) return;
                publish(true);
                setFindBusy(false);
            })();
        }, 120);
        return () => {
            cancel = true;
            window.clearTimeout(timer);
        };
    }, [pdf, findQuery]);

    const findHit = findActive >= 0 ? findHits[findActive] : undefined;
    const findHitKey = findHit
        ? `${findActive}:${findHit.page}:${findHit.parts[0]?.run ?? ""}:${findHit.parts[0]?.start ?? ""}`
        : "";
    const findHitsRef = useRef(findHits);
    findHitsRef.current = findHits;
    const findActiveRef = useRef(findActive);
    findActiveRef.current = findActive;
    useEffect(() => {
        const current = findActiveRef.current;
        const hit = current >= 0 ? findHitsRef.current[current] : undefined;
        if (!hit) return undefined;
        revealPage(hit.page);
        const scroller = scrollerRef.current;
        if (!scroller) return undefined;
        let raf = 0;
        const started = performance.now();
        const tick = () => {
            const pageEl = scroller.querySelector<HTMLElement>(`[data-pdf-page="${hit.page}"]`);
            const run = hit.parts[0]?.run;
            const span = run == null ? null : pageEl?.querySelector<HTMLElement>(`[data-pdf-item="${run}"]`);
            const box = span?.getBoundingClientRect();
            if (span && box && (box.height >= 1 || box.width >= 1)) {
                scrollMatchIntoScroller(scroller, span);
                return;
            }
            // The page shell exists before its text. Scrolling it now lands on the
            // top of a blank page and never comes back for the match.
            if (performance.now() - started < 1200) {
                raf = requestAnimationFrame(tick);
                return;
            }
            if (pageEl) scrollMatchIntoScroller(scroller, pageEl);
        };
        raf = requestAnimationFrame(tick);
        return () => cancelAnimationFrame(raf);
    }, [findHitKey, revealPage]);

    useEffect(() => {
        const scroller = scrollerRef.current;
        if (!scroller) return undefined;
        let lastCommitted = scroller.clientWidth;
        let timer = 0;
        setWidth(lastCommitted);
        if (typeof ResizeObserver === "undefined") return undefined;
        const apply = () => {
            timer = 0;
            const next = scroller.clientWidth;
            if (next === lastCommitted) return;
            lastCommitted = next;
            setWidth(next);
        };
        const observer = new ResizeObserver(() => {
            const next = scroller.clientWidth;
            // Apply initial layout measurement immediately so first render
            // does not stall; debounce subsequent drag/window resizes to avoid
            // 60Hz multi-page pdf.js canvas re-rasterization.
            if (lastCommitted === 0 && next > 0) {
                if (timer) {
                    window.clearTimeout(timer);
                    timer = 0;
                }
                lastCommitted = next;
                setWidth(next);
                return;
            }
            if (Math.abs(next - lastCommitted) < 2) return;
            if (timer) window.clearTimeout(timer);
            timer = window.setTimeout(apply, 120);
        });
        observer.observe(scroller);
        return () => {
            if (timer) window.clearTimeout(timer);
            observer.disconnect();
        };
    }, [pdf, loading]);

    useEffect(() => {
        const scroller = scrollerRef.current;
        if (!scroller || !pdf || typeof IntersectionObserver === "undefined") return undefined;
        const observer = new IntersectionObserver((entries) => {
            setSeen((current) => {
                const next: Record<number, boolean> = { ...current, 1: true };
                let changed = false;
                for (const entry of entries) {
                    const page = Number((entry.target as HTMLElement).dataset.pdfPage);
                    if (!page) continue;
                    if (entry.isIntersecting && !next[page]) {
                        next[page] = true;
                        changed = true;
                    }
                }
                return changed ? next : current;
            });
        }, { root: scroller, rootMargin: "600px 0px" });
        scroller.querySelectorAll<HTMLElement>("[data-pdf-page]").forEach((page) => observer.observe(page));
        return () => observer.disconnect();
    }, [pdf]);

    useEffect(() => {
        if (!menu) return undefined;
        const onKey = (event: KeyboardEvent) => {
            if (event.key !== "Escape") return;
            // Escape inside the annotation editor closes only the editor; the
            // menu stays open so the note can be written or the action chosen.
            const target = event.target as HTMLElement | null;
            if (target?.closest?.("[data-testid='pdf-annotation-input'], [data-testid='pdf-bookmark-name'], [data-testid='pdf-note-name']")) return;
            event.preventDefault();
            event.stopPropagation();
            setMenu(null);
        };
        const onPointer = (event: Event) => {
            const target = event.target as Node | null;
            if (target && (target as HTMLElement).closest?.("[data-testid='pdf-highlight-menu']")) return;
            setMenu(null);
        };
        window.addEventListener("keydown", onKey, true);
        window.addEventListener("mousedown", onPointer);
        window.addEventListener("touchstart", onPointer, { passive: true });
        return () => {
            window.removeEventListener("keydown", onKey, true);
            window.removeEventListener("mousedown", onPointer);
            window.removeEventListener("touchstart", onPointer);
        };
    }, [menu]);

    useEffect(() => {
        if (!openNoteId) return undefined;
        const onKey = (event: KeyboardEvent) => {
            if (event.key !== "Escape") return;
            // Escape anywhere in an open edit drops the draft and leaves the
            // card up. The card handles that; this listener must not close it.
            const target = event.target as HTMLElement | null;
            if (target?.closest?.("[data-annotation-editing='true']")) return;
            event.preventDefault();
            event.stopPropagation();
            setOpenNoteId("");
        };
        const onPointer = (event: Event) => {
            const target = event.target as HTMLElement | null;
            if (target?.closest?.("[data-pdf-translation-pop],[data-pdf-translation-icon]")) return;
            setOpenNoteId("");
        };
        window.addEventListener("keydown", onKey, true);
        window.addEventListener("mousedown", onPointer);
        window.addEventListener("touchstart", onPointer, { passive: true });
        return () => {
            window.removeEventListener("keydown", onKey, true);
            window.removeEventListener("mousedown", onPointer);
            window.removeEventListener("touchstart", onPointer);
        };
    }, [openNoteId]);

    useEffect(() => {
        if (!drawMode) return undefined;
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") setDrawMode(false);
        };
        window.addEventListener("keydown", onKey);
        return () => window.removeEventListener("keydown", onKey);
    }, [drawMode]);

    const commit = (next: PdfMark[]) => {
        // A reader's own paint or clear is part of the shared project when this
        // document is hosted; the companion window uploads it after a debounce.
        const saved = savePdfMarks(absPath, next, true);
        setMarks(saved);
        setMenu(null);
    };

    const paint = (color: PdfMarkColor) => {
        if (!menu || menu.parts.length === 0) return;
        const next = marksRef.current.slice();
        for (const part of menu.parts) {
            next.push({ id: newPdfMarkId(), page: part.page, color, rects: part.rects, text: part.text });
        }
        commit(next);
        window.getSelection()?.removeAllRanges();
    };

    const clearHit = () => {
        if (!menu?.hitId) return;
        commit(marksRef.current.filter((mark) => mark.id !== menu.hitId));
    };

    const commitBookmarks = (next: PdfBookmark[]) => {
        savePdfBookmarks(absPath, next, true);
        setMenu(null);
    };

    const addBookmark = (name: string, color: PdfBookmarkColor) => {
        const anchor = menu?.anchor;
        const trimmed = name.replace(/\s+/g, " ").trim();
        if (!anchor || !trimmed) return;
        commitBookmarks([...bookmarksRef.current, {
            id: newPdfBookmarkId(),
            page: anchor.page,
            x: anchor.x,
            y: anchor.y,
            color,
            name: trimmed,
        }]);
    };

    const renameBookmark = (name: string, color: PdfBookmarkColor) => {
        const id = menu?.hitBookmarkId;
        const trimmed = name.replace(/\s+/g, " ").trim();
        if (!id || !trimmed) return;
        commitBookmarks(bookmarksRef.current.map((item) => (item.id === id ? { ...item, name: trimmed, color } : item)));
    };

    const deleteBookmark = () => {
        const id = menu?.hitBookmarkId;
        if (!id) return;
        commitBookmarks(bookmarksRef.current.filter((item) => item.id !== id));
    };

    // A bookmark and a note jump to the same kind of place: a page plus a
    // fraction of its height. focus names whichever rail row stays current
    // until the reader scrolls.
    const jumpToPlace = (page: number, y: number, focus: RailFocus, focusId: string) => {
        revealPage(page);
        placeJumpToken.current += 1;
        const token = placeJumpToken.current;
        placeJumpStop.current?.();
        placeJumpStop.current = null;
        const focusGen = publishRailFocus(focus, focusId, page);
        // An unseen page is a letter-size shell until pdf.js returns, and a
        // shell above it can still grow after this page has its real size.
        // Follow the pages box until the reader scrolls. The jump's own write
        // is ignored; a wheel, a drag, or the pager leaves pageTop put and ends
        // the watch, so a later shell does not pull the mark back.
        let prev: { pageTop: number; pageHeight: number; scrollTop: number } | null = null;
        let placed = -1;
        let writing = false;
        let stopped = false;
        let layoutEnded = false;
        let observer: ResizeObserver | null = null;
        let timer = 0;
        let quiet = 0;
        let onScroll = () => {};
        const scrollListen: AddEventListenerOptions = { capture: true, passive: true };
        const stop = () => {
            if (stopped) return;
            stopped = true;
            observer?.disconnect();
            observer = null;
            scrollerRef.current?.removeEventListener("scroll", onScroll, scrollListen);
            if (timer) window.clearTimeout(timer);
            if (quiet) window.clearTimeout(quiet);
            timer = 0;
            quiet = 0;
            if (placeJumpStop.current === stop) placeJumpStop.current = null;
        };
        const align = () => {
            if (stopped || placeJumpToken.current !== token) return;
            const root = scrollerRef.current;
            if (!root) return;
            const sample = pdfBookmarkPageSample(root, page);
            if (!sample) return;
            if (!pdfBookmarkLayoutMoved(prev, sample)) return;
            const nextTop = pdfBookmarkScrollTop(sample.pageTop, sample.pageHeight, y);
            writing = true;
            root.scrollTop = nextTop;
            placed = root.scrollTop;
            writing = false;
            const after = pdfBookmarkPageSample(root, page);
            prev = after ? { ...after, scrollTop: placed } : { ...sample, scrollTop: placed };
        };
        onScroll = () => {
            if (writing || stopped || placeJumpToken.current !== token) return;
            if (placed < 0 || !prev) return;
            const root = scrollerRef.current;
            if (!root) return;
            if (Math.abs(root.scrollTop - placed) <= 1) return;
            const sample = pdfBookmarkPageSample(root, page);
            if (!sample) return;
            if (pdfBookmarkScrollIsReader(prev, sample)) {
                releaseRailFocus(focus, focusGen);
                stop();
                return;
            }
            // A shell above the mark moves pageTop. Anchoring keeps that shift
            // equal to the scroll delta, and the mark stays where it was put.
            // Any other layout change is put back on the 72px line.
            if (pdfBookmarkLayoutMoved(prev, sample)) {
                align();
                return;
            }
            prev = sample;
            placed = sample.scrollTop;
        };
        // The pages are done moving. Drop the resize watch, and keep the scroll
        // listener: the list stays on this mark until the reader scrolls.
        // layoutEnded stays set so a callback already queued cannot start the
        // watch again after the shells have their real size, or the 8s cap.
        const endLayoutWatch = () => {
            if (layoutEnded) return;
            layoutEnded = true;
            observer?.disconnect();
            observer = null;
            if (timer) window.clearTimeout(timer);
            if (quiet) window.clearTimeout(quiet);
            timer = 0;
            quiet = 0;
        };
        const armQuiet = () => {
            if (stopped || layoutEnded || placeJumpToken.current !== token) return;
            if (quiet) window.clearTimeout(quiet);
            quiet = window.setTimeout(() => {
                quiet = 0;
                if (stopped || layoutEnded || placeJumpToken.current !== token) return;
                const root = scrollerRef.current;
                // The target page can be ready while a page above it, revealed
                // by this jump, is still the letter-size shell. Ending here
                // would let that shell's real height slide the mark away.
                if (root && pdfBookmarkPageLoading(root, page)) {
                    armQuiet();
                    return;
                }
                endLayoutWatch();
            }, 400);
        };
        scrollerRef.current?.addEventListener("scroll", onScroll, scrollListen);
        placeJumpStop.current = stop;
        requestAnimationFrame(() => requestAnimationFrame(() => {
            if (placeJumpToken.current !== token) return;
            align();
            const box = pagesBoxRef.current;
            if (!box || typeof ResizeObserver === "undefined") return;
            observer = new ResizeObserver(() => {
                if (stopped || layoutEnded) return;
                align();
                armQuiet();
            });
            observer.observe(box);
            armQuiet();
            timer = window.setTimeout(endLayoutWatch, 8000);
        }));
    };

    const jumpToPlaceRef = useRef(jumpToPlace);
    jumpToPlaceRef.current = jumpToPlace;

    const jumpOutline = useCallback((item: PdfOutlineItem) => {
        if (item.page === null) return;
        releaseRailFocus(bookmarkFocusRef.current, bookmarkFocusRef.current.gen);
        releaseRailFocus(annotationFocusRef.current, annotationFocusRef.current.gen);
        jumpToPlaceRef.current(item.page, 0, outlineFocusRef.current, item.id);
    }, []);

    const jumpBookmark = useCallback((bookmark: PdfBookmark) => {
        // A note jump names a note, so the bookmark row it replaces must let go.
        // Otherwise its highlight would outlive the jump that set it.
        releaseRailFocus(outlineFocusRef.current, outlineFocusRef.current.gen);
        releaseRailFocus(annotationFocusRef.current, annotationFocusRef.current.gen);
        jumpToPlaceRef.current(bookmark.page, bookmark.y, bookmarkFocusRef.current, bookmark.id);
    }, []);

    // A note's anchor is its first selection box. The card may hang above or
    // beside the selection later, but the passage is the place to return to.
    const jumpAnnotation = (note: PdfTranslation) => {
        const part = note.parts[0];
        const rect = part?.rects[0];
        if (!part || !rect) return;
        releaseRailFocus(outlineFocusRef.current, outlineFocusRef.current.gen);
        releaseRailFocus(bookmarkFocusRef.current, bookmarkFocusRef.current.gen);
        jumpToPlace(part.page, rect.y, annotationFocusRef.current, note.id);
    };

    const closeMenu = useCallback(() => setMenu(null), []);

    const copySelection = () => {
        const text = menu?.parts[0]?.text.trim() ?? "";
        setMenu(null);
        if (!text) return;
        void copyTextToClipboard(text).then((ok) => {
            if (ok) {
                window.getSelection()?.removeAllRanges();
                return;
            }
            // A silent no-op looks like a broken menu, so say it plainly.
            setTranslateError(tailText(lang, "Copy failed. Select the text and copy it manually.", "复制失败，请手动选中后复制"));
        });
    };

    const clearNote = () => {
        const id = menu?.hitNoteId ?? "";
        if (!id) return;
        if (loadPdfTranslationDrafts(absPath).some((item) => item.id === id)) return;
        const stored = loadPdfTranslations(absPath);
        const removed = stored.find((item) => item.id === id);
        rememberPdfTranslationPlace(id, null);
        savePdfTranslations(absPath, stored.filter((item) => item.id !== id));
        if (removed?.kind === "annotation") notifyPdfAnnotationsChanged(absPath);
        setOpenNoteId((current) => (current === id ? "" : current));
        setMenu(null);
    };

    // A reader's own note on a selected passage (or an existing highlight).
    // It is displayed by the same card as a translation and shares with the
    // project, unlike the local LLM translations.
    const createAnnotation = (noteText: string) => {
        if (!menu) return;
        const body = noteText.trim();
        const parts = menu.parts.length > 0
            ? menu.parts.map((part) => ({ page: part.page, rects: part.rects }))
            : menu.hitMark ? [{ page: menu.hitMark.page, rects: menu.hitMark.rects }] : [];
        const source = (menu.parts[0]?.text || menu.hitMark?.text || "").trim();
        if (!body || parts.length === 0 || !source) return;
        const id = newPdfTranslationId();
        // A new note starts with the passage as its name, the way a bookmark
        // starts with the selection. Right-click the row to rename it.
        const name = clipPdfAnnotationName(source);
        const notes: PdfTranslation = { id, kind: "annotation", text: source, translation: body, parts, ...(name ? { name } : {}) };
        const stored = loadPdfTranslations(absPath).filter((item) => item.id !== id);
        savePdfTranslations(absPath, [...stored, notes]);
        setOpenNoteId(id);
        setMenu(null);
        window.getSelection()?.removeAllRanges();
        notifyPdfAnnotationsChanged(absPath);
    };

    // Rewrites the note body and announces it the same way a new note does, so
    // a hosted share pushes the text to participants. A received note is the
    // host's copy; the next project sync would replace a local edit, so it is
    // left unchanged and is not announced.
    const updateAnnotation = useCallback((id: string, noteText: string) => {
        const body = clipPdfAnnotationBody(noteText);
        if (!id || !body) return;
        const stored = loadPdfTranslations(pathRef.current);
        const target = stored.find((item) => item.id === id);
        if (!target || target.kind !== "annotation" || target.shared) return;
        if (target.translation === body) return;
        const next = stored.map((item) => (item.id === id ? { ...item, translation: body } : item));
        savePdfTranslations(pathRef.current, next);
        notifyPdfAnnotationsChanged(pathRef.current);
    }, []);

    // Renames a note the reader wrote. A received note is the host's copy,
    // so the next project sync would replace the name; it is not editable.
    const renameAnnotation = (name: string) => {
        const id = menu?.hitNoteId ?? "";
        const nextName = clipPdfAnnotationName(name);
        if (!id || !nextName) return;
        const stored = loadPdfTranslations(pathRef.current);
        const target = stored.find((item) => item.id === id);
        if (!target || target.kind !== "annotation" || target.shared) return;
        if (target.name !== nextName) {
            const next = stored.map((item) => (item.id === id ? { ...item, name: nextName } : item));
            savePdfTranslations(pathRef.current, next);
            notifyPdfAnnotationsChanged(pathRef.current);
        }
        setMenu(null);
    };

    const resizeNote = useCallback((id: string, size: PdfTranslationSize | null) => {
        const stored = loadPdfTranslations(pathRef.current);
        const target = stored.find((item) => item.id === id);
        if (!target) return;
        const next = stored.map((item) => {
            if (item.id !== id) return item;
            if (!size) {
                const { size: _dropped, ...rest } = item;
                return rest;
            }
            return { ...item, size };
        });
        savePdfTranslations(pathRef.current, next);
        if (target.kind === "annotation") notifyPdfAnnotationsChanged(pathRef.current);
    }, []);

    // A finished stroke or box is local to this reader until the companion
    // window hosts this document; that window uploads the project.
    const addDrawing = useCallback((drawing: PdfDrawing) => {
        const saved = savePdfDrawings(pathRef.current, [...loadPdfDrawings(pathRef.current), drawing], true);
        setDrawings(saved);
    }, []);

    const undoDrawing = useCallback(() => {
        const stored = loadPdfDrawings(pathRef.current);
        // A participant must not erase the host's stroke with 撤销; only the
        // newest drawing made on this machine is removable.
        let index = -1;
        for (let i = stored.length - 1; i >= 0; i -= 1) {
            if (!stored[i].shared) {
                index = i;
                break;
            }
        }
        if (index < 0) return;
        const saved = savePdfDrawings(pathRef.current, stored.filter((_, i) => i !== index), true);
        setDrawings(saved);
    }, []);

    const eraseDrawings = useCallback((ids: string[]) => {
        if (ids.length === 0) return;
        const doomed = new Set(ids);
        const stored = loadPdfDrawings(pathRef.current);
        // The layer already filters 主持人's drawings; keep the guard here so
        // a future caller cannot remove a received stroke by accident.
        const next = stored.filter((item) => item.shared || !doomed.has(item.id));
        if (next.length === stored.length) return;
        const saved = savePdfDrawings(pathRef.current, next, true);
        setDrawings(saved);
    }, []);

    const selectDrawTool = (next: CompanionDrawTool) => {
        if (next !== "eraser") lastShapeToolRef.current = next;
        setDrawTool(next);
    };

    const toggleDrawMode = () => {
        if (!drawMode) {
            // Drawing and text selection compete for the same drag.
            setMenu(null);
            setOpenNoteId("");
            window.getSelection()?.removeAllRanges();
        }
        setDrawMode(!drawMode);
    };

    const translateSelection = () => {
        if (translateBusyRef.current || !menu || menu.parts.length === 0) return;
        const text = menu.parts[0]?.text.trim() ?? "";
        if (!text) return;
        const requestPath = pathRef.current;
        if (loadPdfTranslationDrafts(requestPath).length > 0) {
            translateBusyRef.current = true;
            return;
        }
        translateBusyRef.current = true;
        const id = newPdfTranslationId();
        const clipped = menu.parts.some((part) => part.clipped === true);
        const parts = menu.parts.map((part) => ({ page: part.page, rects: part.rects }));
        const draft: PdfTranslationDraft = { id, text, parts };
        setMenu(null);
        setTranslateError("");
        setPendingNote(pendingTranslation(draft));
        beginPdfTranslation(requestPath, draft);
        window.getSelection()?.removeAllRanges();
        void (async () => {
            try {
                const chinese = await TranslateFileCompanionSelection(requestPath, text);
                const translation = String(chinese || "").trim();
                if (!translation) throw new Error("没有得到译文");
                const stored = loadPdfTranslations(requestPath).filter((item) => item.id !== id);
                const place = pdfTranslationPlace(id);
                const row = { id, text, translation, parts, ...(clipped ? { clipped: true as const } : {}), ...(place ? { place } : {}) };
                savePdfTranslations(requestPath, [...stored, row]);
                finishPdfTranslation(requestPath, id);
            } catch (err) {
                failPdfTranslation(requestPath, id, translateErrorText(err, lang));
            }
        })();
    };

    const toggleNote = useCallback((id: string) => {
        setOpenNoteId((current) => (current === id ? "" : id));
    }, []);

    const placeNote = useCallback((id: string, place: PdfTranslationPlace | null) => {
        if (loadPdfTranslationDrafts(pathRef.current).some((item) => item.id === id)) {
            rememberPdfTranslationPlace(id, place);
            const drafts = loadPdfTranslationDrafts(pathRef.current);
            setPendingNote(pendingTranslation(drafts[drafts.length - 1]));
            return;
        }
        const stored = loadPdfTranslations(pathRef.current);
        const target = stored.find((item) => item.id === id);
        if (!target) {
            rememberPdfTranslationPlace(id, null);
            return;
        }
        rememberPdfTranslationPlace(id, place);
        const next = stored.map((item) => {
            if (item.id !== id) return item;
            if (!place) {
                const { place: _dropped, ...rest } = item;
                return rest;
            }
            return { ...item, place };
        });
        savePdfTranslations(pathRef.current, next);
        if (target.kind === "annotation") notifyPdfAnnotationsChanged(pathRef.current);
    }, []);

    const openMenuAt = (clientX: number, clientY: number, target: HTMLElement | null) => {
        const root = scrollerRef.current;
        if (!root) return false;
        const pageEl = target?.closest?.("[data-pdf-page]") as HTMLElement | null;
        let hitId = "";
        let hitMark: PdfMark | null = null;
        let hitNoteId = target?.closest?.("[data-pdf-translation-id]")?.getAttribute("data-pdf-translation-id")?.trim() ?? "";
        let hitNoteKind: "" | "annotation" | "translation" = "";
        let anchor: { page: number; x: number; y: number } | null = null;
        if (hitNoteId) {
            // A click on the card's icon carries the id, not the kind; read the
            // kind back so the menu offers 删除批注 and not 取消翻译.
            const direct = translationsRef.current.find((item) => item.id === hitNoteId);
            hitNoteKind = direct?.kind === "annotation" ? "annotation" : "translation";
        }
        if (pageEl) {
            const box = pageEl.getBoundingClientRect();
            const page = Number(pageEl.dataset.pdfPage);
            if (box.width > 0 && box.height > 0 && page >= 1) {
                const x = Math.min(1, Math.max(0, (clientX - box.left) / box.width));
                const y = Math.min(1, Math.max(0, (clientY - box.top) / box.height));
                anchor = { page, x, y };
                const hit = markAt(marksRef.current, page, x, y);
                if (hit) {
                    hitId = hit.id;
                    hitMark = hit;
                }
                if (!hitNoteId) {
                    const note = noteAt(translationsRef.current, page, x, y);
                    if (note) {
                        hitNoteId = note.id;
                        hitNoteKind = note.kind === "annotation" ? "annotation" : "translation";
                    }
                }
            }
        }
        const parts = selectionParts(root);
        if (!anchor && parts.length === 0 && !hitId && !hitNoteId) {
            setMenu(null);
            return false;
        }
        setMenu({ x: clientX, y: clientY, hitId, hitMark, hitNoteId, hitNoteKind, hitBookmarkId: "", anchor, parts });
        return true;
    };

    const longPressTimerRef = useRef<number>(0);
    const longPressOriginRef = useRef<{ x: number; y: number } | null>(null);
    const clearLongPress = useCallback(() => {
        if (longPressTimerRef.current) {
            window.clearTimeout(longPressTimerRef.current);
            longPressTimerRef.current = 0;
        }
        longPressOriginRef.current = null;
    }, []);
    useEffect(() => clearLongPress, [clearLongPress]);

    const onScrollTouchStart = (event: React.TouchEvent<HTMLDivElement>) => {
        clearLongPress();
        if (drawMode || event.touches.length !== 1) return;
        const touch = event.touches[0];
        const target = event.target as HTMLElement | null;
        if (target?.closest?.("input, textarea, button, [data-testid='pdf-highlight-menu'], [data-pdf-translation-pop]")) return;
        const startX = touch.clientX;
        const startY = touch.clientY;
        longPressOriginRef.current = { x: startX, y: startY };
        longPressTimerRef.current = window.setTimeout(() => {
            longPressTimerRef.current = 0;
            longPressOriginRef.current = null;
            openMenuAt(startX, startY, target);
        }, 500);
    };

    const onScrollTouchMove = (event: React.TouchEvent<HTMLDivElement>) => {
        if (!longPressOriginRef.current) return;
        if (event.touches.length !== 1) {
            clearLongPress();
            return;
        }
        const touch = event.touches[0];
        if (Math.hypot(touch.clientX - longPressOriginRef.current.x, touch.clientY - longPressOriginRef.current.y) > 10) {
            clearLongPress();
        }
    };

    const onContextMenu = (event: React.MouseEvent) => {
        const target = event.target as HTMLElement | null;
        // The Chinese popover is ordinary text. The page menu must not take
        // its right-click, or the browser copy menu never opens.
        if (target?.closest?.("[data-pdf-translation-pop]")) return;
        const bookmarkId = target?.closest?.("[data-pdf-bookmark]")?.getAttribute("data-pdf-bookmark")?.trim() ?? "";
        if (bookmarkId && bookmarksRef.current.some((item) => item.id === bookmarkId)) {
            event.preventDefault();
            setMenu({
                x: event.clientX,
                y: event.clientY,
                hitId: "",
                hitMark: null,
                hitNoteId: "",
                hitNoteKind: "",
                hitBookmarkId: bookmarkId,
                anchor: null,
                parts: [],
            });
            return;
        }
        // A note row in the left list has no page underneath it, but rename
        // and delete work the same way as on the card.
        const noteId = target?.closest?.("[data-pdf-note]")?.getAttribute("data-pdf-note")?.trim() ?? "";
        if (noteId && translationsRef.current.some((item) => item.id === noteId && item.kind === "annotation")) {
            event.preventDefault();
            setMenu({
                x: event.clientX,
                y: event.clientY,
                hitId: "",
                hitMark: null,
                hitNoteId: noteId,
                hitNoteKind: "annotation",
                hitBookmarkId: "",
                anchor: null,
                parts: [],
            });
            return;
        }
        event.preventDefault();
        openMenuAt(event.clientX, event.clientY, target);
    };

    const findByPage = useMemo(() => {
        const map = new Map<number, PdfFindPart[]>();
        findHits.forEach((hit, index) => {
            const bucket = map.get(hit.page) ?? [];
            for (const part of hit.parts) bucket.push({ run: part.run, start: part.start, end: part.end, hit: index });
            map.set(hit.page, bucket);
        });
        return map;
    }, [findHits]);
    const pendingVisible = pendingNote && !translations.some((item) => item.id === pendingNote.id) ? pendingNote : null;
    const shownNotes = useMemo<ShownTranslation[]>(
        () => pendingVisible ? [...translations, pendingVisible] : translations,
        [translations, pendingVisible],
    );
    const marksByPage = useMemo(() => groupPdfPageRows(marks), [marks]);
    const drawingsByPage = useMemo(() => groupPdfPageRows(drawings), [drawings]);
    const bookmarksByPage = useMemo(() => groupPdfPageRows(bookmarks), [bookmarks]);
    const notesByPage = useMemo(() => groupPdfNotesByPage(shownNotes), [shownNotes]);

    const fill: React.CSSProperties = { background: theme.bg, color: theme.text };
    if (error) {
        return <div data-testid="companion-pdf-error" className="companion-pdf-status" style={fill}>{error}</div>;
    }
    if (loading || !pdf) {
        return <div data-testid="companion-pdf-loading" role="status" className="companion-pdf-status" style={fill}>{tailText(lang, "Loading PDF…", "正在加载 PDF…")}</div>;
    }

    const pages = [];
    for (let page = 1; page <= pdf.numPages; page += 1) pages.push(page);
    const showRail = outline.length > 0 || bookmarks.length > 0 || annotations.length > 0;
    const menuNote = menu ? translations.find((item) => item.id === menu.hitNoteId && item.kind === "annotation") : undefined;
    const selectionText = menu?.parts[0]?.text.trim() ?? "";
    const selectionFullText = menu?.parts.map((part) => part.text.trim()).filter(Boolean).join("\n") ?? "";
    const selectionPage = menu?.parts[0]?.page ?? 0;
    const stepFind = (delta: number) => {
        setFindActive((current) => {
            const total = findHits.length;
            if (total <= 0) return -1;
            if (current < 0) return delta < 0 ? total - 1 : 0;
            return (current + delta + total) % total;
        });
    };

    return (
        <div ref={readerRef} className="companion-pdf-reader" data-testid="companion-pdf-reader" style={fill} onContextMenu={onContextMenu}>
            <div className="companion-doc-toolbar">
            {outline.length > 0 ? (
                <button
                    type="button"
                    className={railCollapsed ? "companion-pdf-outline-btn" : "companion-pdf-outline-btn companion-pdf-outline-btn--active"}
                    data-testid="pdf-outline-toggle"
                    aria-pressed={!railCollapsed}
                    aria-label={pdfReaderText(lang, "Toggle contents", "切换目录", "Гарчиг нээх/хаах")}
                    title={pdfReaderText(lang, "Toggle contents", "切换目录", "Гарчиг нээх/хаах")}
                    onClick={() => setRailCollapsed((collapsed) => !collapsed)}
                >
                    <svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" aria-hidden="true" focusable="false">
                        <path d="M2.5 4h11" />
                        <path d="M2.5 8h8" />
                        <path d="M2.5 12h11" />
                    </svg>
                    <span>{pdfReaderText(lang, "Contents", "目录", "Гарчиг")}</span>
                </button>
            ) : null}
            <PdfPager
                lang={lang}
                total={pdf.numPages}
                scrollerRef={scrollerRef}
                pagesBoxRef={pagesBoxRef}
                onReveal={revealPage}
            />
            <div
                className="companion-pdf-zoom"
                data-testid="companion-pdf-zoom"
                role="group"
                aria-label={pdfReaderText(lang, "Zoom", "缩放", "Томруулах")}
            >
                <button
                    type="button"
                    data-testid="companion-pdf-zoom-out"
                    aria-label={pdfReaderText(lang, "Zoom out", "缩小", "Жижигрүүлэх")}
                    title={pdfReaderText(lang, "Zoom out", "缩小", "Жижигрүүлэх")}
                    disabled={zoom <= COMPANION_MIN_ZOOM + 0.001}
                    onClick={zoomOut}
                >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" aria-hidden="true">
                        <path d="M5 12h14" />
                    </svg>
                </button>
                <button
                    type="button"
                    className="companion-pdf-zoom-value"
                    data-testid="companion-pdf-zoom-reset"
                    aria-label={pdfReaderText(lang, `Reset zoom (${formatCompanionZoomPercent(zoom)})`, `重置缩放（${formatCompanionZoomPercent(zoom)}）`, `Хэмжээг сэргээх (${formatCompanionZoomPercent(zoom)})`)}
                    title={pdfReaderText(lang, "Reset zoom (fit width)", "重置缩放（适合宽度）", "Хэмжээг сэргээх")}
                    onClick={resetZoom}
                >
                    {formatCompanionZoomPercent(zoom)}
                </button>
                <button
                    type="button"
                    data-testid="companion-pdf-zoom-in"
                    aria-label={pdfReaderText(lang, "Zoom in", "放大", "Томруулах")}
                    title={pdfReaderText(lang, "Zoom in", "放大", "Томруулах")}
                    disabled={zoom >= COMPANION_MAX_ZOOM - 0.001}
                    onClick={zoomIn}
                >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" aria-hidden="true">
                        <path d="M12 5v14M5 12h14" />
                    </svg>
                </button>
            </div>
            <DocumentFindBar
                lang={lang}
                query={findQuery}
                onQueryChange={(value) => {
                    setFindQuery(value);
                    if (!value.trim()) {
                        setFindHits([]);
                        setFindActive(-1);
                        setFindBusy(false);
                    }
                }}
                count={findHits.length}
                active={findActive}
                busy={findBusy}
                onPrev={() => stepFind(-1)}
                onNext={() => stepFind(1)}
            />
            </div>
            {translateError ? (
                <p className="companion-pdf-translate-error" role="status" data-testid="pdf-translate-error">{translateError}</p>
            ) : null}
            <div className={showRail ? "companion-pdf-stage companion-pdf-stage--bookmarks" : "companion-pdf-stage"}>
            {showRail ? (
                <PdfReaderRail
                    lang={lang}
                    path={absPath}
                    outline={outline}
                    bookmarks={bookmarks}
                    annotations={annotations}
                    scrollerRef={scrollerRef}
                    outlineFocusRef={outlineFocusRef}
                    focusRef={bookmarkFocusRef}
                    annotationFocusRef={annotationFocusRef}
                    collapsed={railCollapsed}
                    onCollapsedChange={setRailCollapsed}
                    onJumpOutline={jumpOutline}
                    onJump={jumpBookmark}
                    onJumpAnnotation={jumpAnnotation}
                />
            ) : null}
            <div
                className="companion-pdf-draw"
                data-testid="pdf-draw"
                onContextMenu={(event) => {
                    event.preventDefault();
                    event.stopPropagation();
                }}
            >
                <button
                    type="button"
                    className="companion-pdf-draw-toggle"
                    data-testid="pdf-draw-toggle"
                    aria-label={tailText(lang, "Draw", "手绘")}
                    aria-pressed={drawMode}
                    title={drawMode ? tailText(lang, "Exit drawing", "退出手绘") : tailText(lang, "Draw on the PDF", "手绘 — 在 PDF 上画线或框")}
                    onClick={toggleDrawMode}
                >
                    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                        <path d="M4 20h4L18.5 9.5a2.5 2.5 0 0 0-3.5-3.5L4 16.5V20Z" />
                        <path d="m13.5 7.5 3 3" />
                    </svg>
                </button>
                {drawMode ? (
                    <div className="companion-pdf-draw-panel" data-testid="pdf-draw-panel">
                        <div className="companion-pdf-draw-colors" role="group" aria-label={tailText(lang, "Drawing colour", "手绘颜色")}>
                            {PDF_MARK_COLORS.map((option) => (
                                <button
                                    key={option.id}
                                    type="button"
                                    className="companion-pdf-menu-color"
                                    data-testid={`pdf-draw-color-${option.id}`}
                                    aria-label={pdfSwatchLabel(option.id, lang, "pen")}
                                    aria-pressed={drawColor === option.id}
                                    disabled={drawTool === "eraser"}
                                    title={pdfSwatchLabel(option.id, lang, "pen")}
                                    onClick={() => setDrawColor(option.id)}
                                >
                                    <span style={{ background: COMPANION_DRAWING_INK[option.id] }} />
                                </button>
                            ))}
                        </div>
                        <span className="companion-pdf-draw-sep" aria-hidden="true" />
                        <div className="companion-pdf-draw-tools" role="group" aria-label={tailText(lang, "Drawing tools", "手绘工具")}>
                            <button
                                type="button"
                                data-testid="pdf-draw-line"
                                aria-label={tailText(lang, "Draw a line", "画线")}
                                aria-pressed={drawTool === "line"}
                                title={tailText(lang, "Draw a line", "画线")}
                                onClick={() => selectDrawTool("line")}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M5 19 19 5" />
                                    <circle cx="5" cy="19" r="1.5" fill="currentColor" stroke="none" />
                                    <circle cx="19" cy="5" r="1.5" fill="currentColor" stroke="none" />
                                </svg>
                            </button>
                            <button
                                type="button"
                                data-testid="pdf-draw-box"
                                aria-label={tailText(lang, "Draw a box", "画框")}
                                aria-pressed={drawTool === "box"}
                                title={tailText(lang, "Draw a box", "画框")}
                                onClick={() => selectDrawTool("box")}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <rect x="4" y="6" width="16" height="12" rx="1.5" />
                                </svg>
                            </button>
                            <button
                                type="button"
                                data-testid="pdf-draw-eraser"
                                aria-label={tailText(lang, "Erase", "擦除")}
                                aria-pressed={drawTool === "eraser"}
                                title={tailText(lang, "Erase — drag a box over strokes or frames", "擦除 — 圈选要清除的线或框")}
                                onClick={() => selectDrawTool(drawTool === "eraser" ? lastShapeToolRef.current : "eraser")}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="m7 21-4.3-4.3a2.4 2.4 0 0 1 0-3.4l9.6-9.6a2.4 2.4 0 0 1 3.4 0l5.6 5.6a2.4 2.4 0 0 1 0 3.4L13 21" />
                                    <path d="M22 21H7" />
                                    <path d="m5 11 9 9" />
                                </svg>
                            </button>
                        </div>
                        <span className="companion-pdf-draw-sep" aria-hidden="true" />
                        <div className="companion-pdf-draw-tools">
                            <button
                                type="button"
                                data-testid="pdf-draw-undo"
                                aria-label={tailText(lang, "Undo the last stroke", "撤销上一笔")}
                                disabled={!drawings.some((item) => !item.shared)}
                                title={tailText(lang, "Undo the last stroke", "撤销上一笔")}
                                onClick={undoDrawing}
                            >
                                <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
                                    <path d="M9 7 4 12l5 5" />
                                    <path d="M4 12h9a5 5 0 0 1 5 5v1" />
                                </svg>
                            </button>
                        </div>
                    </div>
                ) : null}
            </div>
            <div
                className="companion-pdf-scroll"
                ref={scrollerRef}
                data-testid="companion-pdf-scroll"
                tabIndex={-1}
                onScroll={clearLongPress}
                onTouchStart={onScrollTouchStart}
                onTouchMove={onScrollTouchMove}
                onTouchEnd={clearLongPress}
                onTouchCancel={clearLongPress}
            >
                <div ref={pagesBoxRef}>
                {pages.map((page) => {
                    const pageNotes = notesByPage.get(page) ?? NO_PDF_PAGE_ROWS;
                    const pageOpenNoteId = openNoteId && pageNotes.some((item) => item.id === openNoteId) ? openNoteId : "";
                    return (
                    <PdfPageView
                        key={page}
                        lang={lang}
                        pdf={pdf}
                        pageNumber={page}
                        width={width}
                        zoom={zoom}
                        renderZoom={renderZoom}
                        marks={marksByPage.get(page) ?? NO_PDF_PAGE_ROWS}
                        drawings={drawingsByPage.get(page) ?? NO_PDF_PAGE_ROWS}
                        drawActive={drawMode}
                        drawColor={drawColor}
                        drawTool={drawTool}
                        onAddDrawing={addDrawing}
                        onEraseDrawing={eraseDrawings}
                        notes={pageNotes}
                        openNoteId={pageOpenNoteId}
                        onToggleNote={toggleNote}
                        onPlaceNote={placeNote}
                        onResizeNote={resizeNote}
                        onUpdateAnnotation={updateAnnotation}
                        bookmarks={bookmarksByPage.get(page) ?? NO_PDF_PAGE_ROWS}
                        onJumpBookmark={jumpBookmark}
                        active={page === 1 || seen[page] === true}
                        findParts={findByPage.get(page)}
                        findActiveHit={findHits[findActive]?.page === page ? findActive : -1}
                    />
                    );
                })}
                </div>
            </div>
            </div>
            {menu ? (
                <PdfSelectionMenu
                    // A different target is a different menu; a half-typed
                    // name or bookmark form must not carry over to it.
                    key={menu.hitNoteId || menu.hitBookmarkId || "selection"}
                    lang={lang}
                    state={menu}
                    selectionText={selectionText}
                    bookmarkName={bookmarks.find((item) => item.id === menu.hitBookmarkId)?.name ?? ""}
                    bookmarkColorId={bookmarks.find((item) => item.id === menu.hitBookmarkId)?.color ?? "yellow"}
                    noteName={menuNote ? pdfAnnotationName(menuNote) : ""}
                    noteEditable={Boolean(menuNote) && menuNote?.shared !== true}
                    onTranslate={translateSelection}
                    onCopy={copySelection}
                    onExportSelection={onExportSelection ? () => {
                        const text = selectionFullText;
                        const page = selectionPage;
                        setMenu(null);
                        window.getSelection()?.removeAllRanges();
                        if (text) onExportSelection(text, page);
                    } : undefined}
                    onPaint={paint}
                    onAnnotate={createAnnotation}
                    onAddBookmark={addBookmark}
                    onRenameBookmark={renameBookmark}
                    onDeleteBookmark={deleteBookmark}
                    onRenameNote={renameAnnotation}
                    onClearNote={clearNote}
                    onClearMark={clearHit}
                    onClose={closeMenu}
                />
            ) : null}
        </div>
    );
}
