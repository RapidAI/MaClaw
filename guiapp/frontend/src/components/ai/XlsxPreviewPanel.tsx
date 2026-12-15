import { memo, useEffect, useMemo, useRef, useState, type CSSProperties } from "react";
import { PreviewTaskResultFile } from "../../../wailsjs/go/main/App";
import type { CodePreviewTheme } from "./FileTabBar";
import { MarkdownPreview } from "./CodePreviewMarkdown";
import { isTaskResultPdfPreviewURL, localizeTaskResultPreviewError, type TaskResultPreviewPayload } from "./taskResultPreview";
import { columnWrapsText, previewWorkbookGrids, readPreviewWorkbook, releasePreviewWorkbook, type ParsedWorkbook } from "./xlsxPreviewParse";
import { isPreviewAbortError, readPreviewBody } from "./previewBytes";
import { PREVIEW_BAR_DELAY_MS, PREVIEW_HEAVY_PARSE_BYTES, PreviewLoadingStatus, yieldPreviewPaint, type PreviewProgress } from "./PreviewProgressBar";
import { tailText } from "../../i18n/mnTail"

export { buildSheetGrid, previewWorkbookGrids, readPreviewWorkbook, releasePreviewWorkbook } from "./xlsxPreviewParse";


const XLSX_FILE_EXTS = new Set(["xlsx", "xlsm", "xlsb", "xls", "et", "ett", "ods"]);
const NUMERIC_PLAIN_RE = /^-?\d+(\.\d+)?%?$/;
const NUMERIC_GROUPED_RE = /^-?\d{1,3}(,\d{3})+(\.\d+)?%?$/;
const XLSX_VIRTUAL_THRESHOLD = 120;
const XLSX_VIRTUAL_ROW_HEIGHT = 27;
const XLSX_VIRTUAL_OVERSCAN = 25;

/** .xlsx and the spreadsheet family the in-app grid renderer can lay out. */
export function isXlsxFileName(name: string): boolean {
    return XLSX_FILE_EXTS.has(name.toLowerCase().split(".").pop() || "");
}

export interface XlsxPreviewPanelProps {
    /** Local absolute path of the workbook. */
    absPath: string;
    theme: CodePreviewTheme;
    lang: string;
    /** Text extract from the host; shown when the workbook cannot be parsed. */
    fallbackContent?: string;
}

function isNumericCell(cell: string): boolean {
    const trimmed = cell.trim();
    if (trimmed === "") return false;
    const ch = trimmed.charCodeAt(0);
    // Fast reject: numbers always start with '0'-'9' or '-'.
    if ((ch < 48 || ch > 57) && ch !== 45) return false;
    if (NUMERIC_PLAIN_RE.test(trimmed)) return true;
    // Thousands-grouped numbers: 1,234 / 12,345,678 / -1,234.56. "3,4,5" and
    // "1,2" are not valid groupings and stay text (left-aligned).
    return NUMERIC_GROUPED_RE.test(trimmed);
}

function isXlsxPreviewURL(value: string): boolean {
    // Same short-lived file lease as PDF/Word, served with a spreadsheet type.
    return isTaskResultPdfPreviewURL(value);
}

/**
 * In-app spreadsheet preview. The bytes are the original workbook; SheetJS
 * lays each sheet out as a real grid with sheet tabs, merged-cell spans, and
 * a sticky header row. The text extract used to flatten every cell onto its
 * own line.
 */
export const XlsxPreviewPanel = memo(function XlsxPreviewPanel({ absPath, theme, lang, fallbackContent = "" }: XlsxPreviewPanelProps) {
    const isZh = lang.startsWith("zh");
    // Language and the tab extract only change the failure text. They must not
    // download and parse the workbook again.
    const langRef = useRef(lang);
    const fallbackRef = useRef(fallbackContent);
    useEffect(() => {
        langRef.current = lang;
        fallbackRef.current = fallbackContent;
    }, [lang, fallbackContent]);
    const [parsed, setParsed] = useState<ParsedWorkbook | null>(null);
    const [activeSheet, setActiveSheet] = useState(0);
    const [error, setError] = useState("");
    const [fallback, setFallback] = useState("");
    const [loading, setLoading] = useState(true);
    const [progress, setProgress] = useState<PreviewProgress>({ phase: "wait", ratio: null });
    const [barOn, setBarOn] = useState(false);
    const gridScrollRef = useRef<HTMLDivElement | null>(null);
    const [gridViewport, setGridViewport] = useState<{ scrollTop: number; height: number }>({ scrollTop: 0, height: 0 });

    // A new sheet renders into the same scroll container, so the previous
    // sheet's scroll offset would land the user mid-table otherwise. Effects
    // run after the new rows commit, so resetting here lands at the top-left.
    useEffect(() => {
        const el = gridScrollRef.current;
        if (el) {
            el.scrollTop = 0;
            el.scrollLeft = 0;
        }
        setGridViewport((prev) => (prev.scrollTop === 0 ? prev : { ...prev, scrollTop: 0 }));
    }, [activeSheet]);

    useEffect(() => {
        let cancelled = false;
        const controller = new AbortController();
        let parser: { parse: (bytes: Uint8Array) => Promise<ParsedWorkbook>; stop: () => void } | null = null;
        const zh = () => langRef.current.startsWith("zh");
        const barTimer = window.setTimeout(() => {
            if (!cancelled) setBarOn(true);
        }, PREVIEW_BAR_DELAY_MS);
        const fail = (message: string, extract: string) => {
            if (cancelled) return;
            window.clearTimeout(barTimer);
            if (String(extract || "").trim()) {
                setFallback(extract);
                setError("");
            } else {
                setError(localizeTaskResultPreviewError(message, langRef.current) || message);
            }
            setLoading(false);
        };
        const note = (phase: PreviewProgress["phase"], ratio: number | null) => {
            if (!cancelled) setProgress({ phase, ratio });
        };
        setLoading(true);
        setParsed(null);
        setActiveSheet(0);
        setError("");
        setFallback("");
        setProgress({ phase: "wait", ratio: null });
        setBarOn(false);
        void (async () => {
            // The companion tab does not carry an office extract. The preview
            // call does, for workbooks under the extract ceiling. A parser
            // throw happens after that call returns, so the catch has to keep
            // the server text instead of the empty tab content.
            let extract = fallbackRef.current;
            try {
                const result = await PreviewTaskResultFile(absPath) as TaskResultPreviewPayload;
                if (cancelled) return;
                const previewURL = String(result?.preview_url || "").trim();
                const serverExtract = String(result?.content || "");
                if (serverExtract.trim()) extract = serverExtract;
                if (!isXlsxPreviewURL(previewURL)) {
                    fail(zh() ? "无法预览该表格文件" : "This spreadsheet cannot be previewed", extract);
                    return;
                }
                const response = await fetch(previewURL, { signal: controller.signal });
                if (!response.ok) {
                    fail(zh() ? "无法读取该表格文件" : "This spreadsheet could not be read", extract);
                    return;
                }
                note("read", null);
                const bytes = await readPreviewBody(response, {
                    signal: controller.signal,
                    onProgress: (ratio) => note("read", ratio),
                });
                if (cancelled) return;
                const size = bytes.byteLength;
                const heavy = size >= PREVIEW_HEAVY_PARSE_BYTES;
                const env = import.meta.env as { VITEST?: boolean; MODE?: string };
                const skipWorker = env.VITEST === true || env.MODE === "test";
                if (heavy && !skipWorker) {
                    // SheetJS parses on the thread that calls it. A worker keeps
                    // this pane's progress bar moving and the window responsive.
                    note("parse", null);
                    try {
                        const mod = await import("./xlsxPreviewWorker");
                        if (!cancelled) parser = mod.startXlsxPreviewParser();
                    } catch {
                        parser = null;
                    }
                }
                if (cancelled) return;
                if (parser) {
                    try {
                        const preview = await parser.parse(bytes);
                        if (cancelled) return;
                        if (preview.names.length === 0) {
                            fail(zh() ? "该表格文件没有可预览的工作表" : "This spreadsheet has no sheets to preview", extract);
                            return;
                        }
                        window.clearTimeout(barTimer);
                        setParsed(preview);
                        setLoading(false);
                        return;
                    } catch (err) {
                        if (cancelled || isPreviewAbortError(err)) return;
                        // Bytes move only after the worker is ready. A later
                        // failure has already detached them.
                        if (heavy && bytes.byteLength === 0) throw err;
                    } finally {
                        parser.stop();
                        parser = null;
                    }
                }
                note("parse", null);
                if (heavy) {
                    if (!cancelled) setBarOn(true);
                    await yieldPreviewPaint();
                    if (cancelled) return;
                }
                const XLSX = await import("xlsx");
                if (cancelled) return;
                const wb = readPreviewWorkbook(XLSX, bytes);
                try {
                    if (cancelled) return;
                    const preview = previewWorkbookGrids(XLSX, wb);
                    if (cancelled) return;
                    if (preview.names.length === 0) {
                        fail(zh() ? "该表格文件没有可预览的工作表" : "This spreadsheet has no sheets to preview", extract);
                        return;
                    }
                    window.clearTimeout(barTimer);
                    setParsed(preview);
                    setLoading(false);
                } finally {
                    releasePreviewWorkbook(wb);
                }
            } catch (err) {
                if (cancelled || isPreviewAbortError(err)) return;
                const detail = err instanceof Error ? err.message : String(err || "");
                // Raw parser errors are English ("Unsupported ZIP encryption");
                // keep the detail but lead with a sentence the user can read.
                const technical = /^[A-Za-z]/.test(detail.trim());
                fail(zh() && technical ? `无法解析该表格文件（${detail.trim()}）` : detail, extract);
            }
        })();
        return () => {
            cancelled = true;
            controller.abort();
            window.clearTimeout(barTimer);
            parser?.stop();
        };
    }, [absPath]);

    const activeIndex = parsed ? Math.min(activeSheet, parsed.names.length - 1) : 0;
    const sheetName = parsed?.names[activeIndex] || "";
    const grid = parsed?.grids[activeIndex] ?? null;

    // Precompute column wrap flags, span presence, and fixed-height eligibility
    // once per sheet instead of allocating `${r}:${c}` strings and scanning
    // column widths for up to 32,000 cells on every render.
    const gridMeta = useMemo(() => {
        if (!grid) {
            return {
                colWraps: [] as boolean[],
                tableCh: 0,
                hasSpans: false,
                canVirtualize: false,
            };
        }
        const colWraps = grid.colWidths.map(columnWrapsText);
        let hasWrappingCols = false;
        let tableCh = 0;
        for (let i = 0; i < grid.colWidths.length; i += 1) {
            tableCh += grid.colWidths[i];
            if (colWraps[i]) hasWrappingCols = true;
        }
        const hasSpans = grid.covered.size > 0 || grid.spans.size > 0;
        let hasMultiRowSpans = false;
        if (grid.spans.size > 0) {
            for (const span of grid.spans.values()) {
                if (span.rowSpan > 1) {
                    hasMultiRowSpans = true;
                    break;
                }
            }
        }
        let hasNewlineCells = false;
        if (!hasWrappingCols && !hasMultiRowSpans && grid.rows.length > XLSX_VIRTUAL_THRESHOLD) {
            outer: for (let r = 1; r < grid.rows.length; r += 1) {
                const row = grid.rows[r];
                for (let c = 0; c < row.length; c += 1) {
                    if (row[c].includes("\n")) {
                        hasNewlineCells = true;
                        break outer;
                    }
                }
            }
        }
        return {
            colWraps,
            tableCh,
            hasSpans,
            canVirtualize: !hasWrappingCols && !hasMultiRowSpans && !hasNewlineCells && grid.rows.length > XLSX_VIRTUAL_THRESHOLD,
        };
    }, [grid]);

    const cellStyles = useMemo(() => {
        // One style object per role. A 500×64 sheet must not allocate a style per cell.
        const textCell: CSSProperties = {
            borderRight: `1px solid ${theme.border}`,
            borderBottom: `1px solid ${theme.border}`,
            padding: "4px 1ch",
            boxSizing: "border-box",
            // Fits on one line. `pre` keeps a real newline without offering a
            // wrap point, so a squeezed column cannot stack the glyphs.
            whiteSpace: "pre",
            verticalAlign: "top",
            textAlign: "left",
            fontVariantNumeric: "tabular-nums",
            wordBreak: "normal",
            overflowWrap: "normal",
        };
        const wrapCell: CSSProperties = {
            ...textCell,
            whiteSpace: "pre-wrap",
            // Only past the column cap. `anywhere` would make the min-content
            // width one glyph and hand column sizing back to the pane.
            overflowWrap: "break-word",
        };
        const numberCell: CSSProperties = { ...textCell, textAlign: "right" };
        const wrapNumberCell: CSSProperties = { ...wrapCell, textAlign: "right" };
        const headerCell: CSSProperties = { ...textCell, position: "sticky", top: 0, background: theme.lineNumBg, zIndex: 1 };
        const headerWrapCell: CSSProperties = { ...wrapCell, position: "sticky", top: 0, background: theme.lineNumBg, zIndex: 1 };
        const headerNumberCell: CSSProperties = { ...headerCell, textAlign: "right" };
        const headerWrapNumberCell: CSSProperties = { ...headerWrapCell, textAlign: "right" };
        return {
            textCell,
            wrapCell,
            numberCell,
            wrapNumberCell,
            headerCell,
            headerWrapCell,
            headerNumberCell,
            headerWrapNumberCell,
        };
    }, [theme.border, theme.lineNumBg]);

    useEffect(() => {
        if (!gridMeta.canVirtualize) return undefined;
        const el = gridScrollRef.current;
        if (!el) return undefined;
        let rafId = 0;
        const sync = () => {
            rafId = 0;
            const nextTop = el.scrollTop;
            const nextHeight = el.clientHeight;
            setGridViewport((prev) =>
                prev.scrollTop === nextTop && prev.height === nextHeight
                    ? prev
                    : { scrollTop: nextTop, height: nextHeight },
            );
        };
        sync();
        const onScroll = () => {
            if (rafId) return;
            rafId = window.requestAnimationFrame(sync);
        };
        el.addEventListener("scroll", onScroll, { passive: true });
        const ro = typeof ResizeObserver !== "undefined" ? new ResizeObserver(onScroll) : null;
        ro?.observe(el);
        return () => {
            el.removeEventListener("scroll", onScroll);
            ro?.disconnect();
            if (rafId) window.cancelAnimationFrame(rafId);
        };
    }, [gridMeta.canVirtualize, activeIndex, loading]);

    const fill: CSSProperties = {
        display: "flex",
        flexDirection: "column",
        height: "100%",
        width: "100%",
        minHeight: 0,
        // The sheet is wider than the pane. Without this the column flex item
        // grows to the table and the ancestor clips it instead of scrolling.
        minWidth: 0,
        background: theme.bg,
        color: theme.text,
        boxSizing: "border-box",
    };
    if (error) {
        return (
            <div data-testid="xlsx-preview-error" style={{ ...fill, padding: 20, color: theme.diffDeleteText, fontSize: 13, lineHeight: 1.6 }}>
                {error}
            </div>
        );
    }
    if (fallback) {
        return (
            <div data-testid="xlsx-preview-fallback" style={fill} className="ai-chat-scrollbar">
                <MarkdownPreview content={fallback} theme={theme} />
            </div>
        );
    }
    if (loading || !grid) {
        return (
            <PreviewLoadingStatus
                testId="xlsx-preview-loading"
                style={{ ...fill, padding: 20, color: theme.textMuted, fontSize: 13 }}
                phase={progress.phase}
                ratio={progress.ratio}
                showBar={barOn}
                phrases={{
                    wait: tailText(lang, "Loading spreadsheet preview…", "正在加载表格预览…"),
                    read: tailText(lang, "Reading spreadsheet…", "正在读取表格…"),
                    parse: tailText(lang, "Parsing spreadsheet…", "正在解析表格…"),
                }}
            />
        );
    }
    const noticeBits: string[] = [];
    if (grid.truncatedRows > 0) noticeBits.push(tailText(lang, `first ${grid.shownRows} rows`, `仅显示前 ${grid.shownRows} 行`));
    if (grid.truncatedCols > 0) noticeBits.push(tailText(lang, `first ${grid.shownCols} columns`, `仅显示前 ${grid.shownCols} 列`));
    const { colWraps, tableCh, hasSpans, canVirtualize } = gridMeta;
    const {
        textCell,
        wrapCell,
        numberCell,
        wrapNumberCell,
        headerCell,
        headerWrapCell,
        headerNumberCell,
        headerWrapNumberCell,
    } = cellStyles;
    const virtualized = canVirtualize && gridViewport.height > 0;
    const dataRowCount = Math.max(0, grid.rows.length - 1);
    const startDataIdx = virtualized
        ? Math.max(0, Math.floor(gridViewport.scrollTop / XLSX_VIRTUAL_ROW_HEIGHT) - XLSX_VIRTUAL_OVERSCAN)
        : 0;
    const endDataIdx = virtualized
        ? Math.min(dataRowCount, Math.ceil((gridViewport.scrollTop + gridViewport.height) / XLSX_VIRTUAL_ROW_HEIGHT) + XLSX_VIRTUAL_OVERSCAN)
        : dataRowCount;
    const topSpacerHeight = startDataIdx * XLSX_VIRTUAL_ROW_HEIGHT;
    const bottomSpacerHeight = Math.max(0, dataRowCount - endDataIdx) * XLSX_VIRTUAL_ROW_HEIGHT;
    const renderSheetRow = (row: string[], r: number) => (
        <tr key={r} style={virtualized ? { height: XLSX_VIRTUAL_ROW_HEIGHT } : undefined}>
            {row.map((cell, c) => {
                let span: { rowSpan: number; colSpan: number } | undefined;
                if (hasSpans) {
                    const key = `${r}:${c}`;
                    if (grid.covered.has(key)) return null;
                    span = grid.spans.get(key);
                }
                const spanCols = span && span.colSpan > 1 ? span.colSpan : 1;
                let wrap = colWraps[c] === true;
                if (!wrap && spanCols > 1) {
                    const spanEnd = Math.min(colWraps.length, c + spanCols);
                    for (let i = c + 1; i < spanEnd; i += 1) {
                        if (colWraps[i]) {
                            wrap = true;
                            break;
                        }
                    }
                }
                const numeric = isNumericCell(cell);
                const style = r === 0
                    ? (numeric ? (wrap ? headerWrapNumberCell : headerNumberCell) : (wrap ? headerWrapCell : headerCell))
                    : (numeric ? (wrap ? wrapNumberCell : numberCell) : (wrap ? wrapCell : textCell));
                return (
                    <td
                        key={c}
                        rowSpan={span && span.rowSpan > 1 ? span.rowSpan : undefined}
                        colSpan={span && span.colSpan > 1 ? span.colSpan : undefined}
                        style={style}
                    >
                        {cell}
                    </td>
                );
            })}
        </tr>
    );
    const renderedDataRows: React.ReactNode[] = [];
    for (let idx = startDataIdx; idx < endDataIdx; idx += 1) {
        const r = idx + 1;
        renderedDataRows.push(renderSheetRow(grid.rows[r], r));
    }
    return (
        <div data-testid="xlsx-preview-panel" style={fill}>
            {parsed!.names.length > 1 ? (
                <div
                    data-testid="xlsx-preview-sheet-tabs"
                    role="tablist"
                    aria-label={tailText(lang, "Sheets", "工作表")}
                    style={{
                        display: "flex",
                        gap: 4,
                        padding: "6px 8px",
                        borderBottom: `1px solid ${theme.border}`,
                        background: theme.tabBg,
                        overflowX: "auto",
                        flexShrink: 0,
                    }}
                >
                    {parsed!.names.map((name, index) => {
                        const active = index === activeIndex;
                        return (
                            <button
                                key={`${index}:${name}`}
                                type="button"
                                role="tab"
                                aria-selected={active}
                                data-testid="xlsx-preview-sheet-tab"
                                data-active={active ? "true" : "false"}
                                onClick={() => setActiveSheet(index)}
                                style={{
                                    border: `1px solid ${active ? theme.tabActiveText : theme.border}`,
                                    borderRadius: 6,
                                    background: active ? theme.tabActiveBg : theme.bg,
                                    color: active ? theme.tabActiveText : theme.text,
                                    padding: "3px 10px",
                                    fontSize: 12,
                                    whiteSpace: "nowrap",
                                    cursor: "pointer",
                                    flexShrink: 0,
                                }}
                            >
                                {name}
                            </button>
                        );
                    })}
                </div>
            ) : null}
            {grid.rows.length === 0 ? (
                <div data-testid="xlsx-preview-empty" style={{ padding: 20, color: theme.textMuted, fontSize: 13 }}>
                    {tailText(lang, `Sheet "${sheetName}" has no content`, `「${sheetName}」没有可显示的内容`)}
                </div>
            ) : (
                <div ref={gridScrollRef} data-testid="xlsx-preview-grid" className="ai-chat-scrollbar" style={{ flex: 1, minHeight: 0, minWidth: 0, overflow: "auto" }}>
                    <table
                        data-testid="xlsx-preview-table"
                        style={{
                            borderCollapse: "separate",
                            borderSpacing: 0,
                            fontSize: 12.5,
                            // Widths are in `ch`. A proportional font makes "m"
                            // wider than "0", and the longest line wraps.
                            fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace",
                            // Fixed to the content widths below. `auto` would size
                            // the table to this scrollport and crush the columns.
                            // min-width keeps a max-width:100% ancestor from
                            // scaling those columns back down to the pane.
                            tableLayout: "fixed",
                            width: tableCh > 0 ? `${tableCh}ch` : "max-content",
                            minWidth: tableCh > 0 ? `${tableCh}ch` : "max-content",
                            maxWidth: "none",
                        }}
                    >
                        <colgroup>
                            {grid.colWidths.map((width, index) => (
                                <col key={index} data-testid="xlsx-preview-col" style={{ width: `${width}ch` }} />
                            ))}
                        </colgroup>
                        <tbody>
                            {renderSheetRow(grid.rows[0], 0)}
                            {topSpacerHeight > 0 ? (
                                <tr aria-hidden="true" data-virtual-spacer="top">
                                    <td colSpan={Math.max(1, grid.colWidths.length)} style={{ height: topSpacerHeight, padding: 0, border: 0 }} />
                                </tr>
                            ) : null}
                            {renderedDataRows}
                            {bottomSpacerHeight > 0 ? (
                                <tr aria-hidden="true" data-virtual-spacer="bottom">
                                    <td colSpan={Math.max(1, grid.colWidths.length)} style={{ height: bottomSpacerHeight, padding: 0, border: 0 }} />
                                </tr>
                            ) : null}
                        </tbody>
                    </table>
                </div>
            )}
            {noticeBits.length > 0 ? (
                <div
                    data-testid="xlsx-preview-truncated"
                    style={{
                        padding: "4px 10px",
                        borderTop: `1px solid ${theme.border}`,
                        color: theme.textMuted,
                        fontSize: 11.5,
                        flexShrink: 0,
                    }}
                >
                    {tailText(lang, `Showing ${noticeBits.join(", ")} — open in Excel for the full content`, `${noticeBits.join("、")}，完整内容请用 Excel 打开`)}
                </div>
            ) : null}
        </div>
    );
});
