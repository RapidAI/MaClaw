import React, { Fragment, memo } from "react";
import { localizeText } from "../../i18n";
import { cutAtRune } from "../../utils/textClip";
import { renderInlineMarkdown } from "./aiAssistantMarkdown";
import type { Theme } from "./aiAssistantPanelTheme";
import { codingThoughtTextIsBlank } from "./assistantLiveActivity";
import { CodingAgentAdvisorWait } from "./CodingAgentAdvisorWait";
import { CodingAgentThinkingTimelineItem } from "./CodingAgentThinkingTimelineItem";
import { CodingAgentProcessChevron, CodingAgentProcessIcon, type CodingAgentProcessKind } from "./CodingAgentProcessIcon";
import { isTranscriptToolCallText } from "./assistantToolCall";
import {
    CodingAgentFileChangeTable,
    CodingAgentPreviewFocusContext,
    codingAgentFileChangeRows,
    codingAgentLineIsRunning,
    codingAgentProcessKind,
    codingAgentProcessLivePrefix,
    codingAgentPreviewTargetPaths,
    codingProcessDiffCheckDisplay,
    codingProcessTimelineVisibility,
    codingTrailPathLooksLikeFile,
    parseCodingAgentProgress,
    type CodingProcessTimelineVisibility,
} from "./CodingAgentProgressStatus";
import {
    buildCodingProcessRounds,
    codingAgentRoundCounts,
    codingAgentRoundDetailRows,
    codingAgentRoundSummaryParts,
    codingProcessRoundSummaryPartsText,
    codingProcessThoughtBlocks,
    type CodingProcessDetailRow,
    type CodingProcessRound,
    type CodingProcessRoundSummaryPart,
    type CodingProcessThoughtBlock,
} from "./codingProcessRounds";
import { sessionThoughtGoalPick } from "./assistantProcessBlock";
import type { CodingAgentTimelineItem } from "./useAIAssistant";

function rowStartMs(item: CodingAgentTimelineItem | undefined): number {
    const started = item?.startedAt || 0;
    if (started > 0) return started;
    return item?.timestamp || 0;
}

/**
 * Rounds a trail paints by default.
 *
 * Each round paints a narration block, its thinking block and a summary
 * line, and a live turn re-renders the whole painted tree on every token
 * flush. The painted window bounds that tree no matter how many model
 * rounds the turn runs; older rounds stay in state behind one elision row.
 * 24 keeps roughly a screenful of recent context above the fold.
 */
export const CODING_TRAIL_PAINTED_ROUNDS = 24;

/**
 * How long a thought block lasted: from its first row to the next visible row
 * after its last row (the call or the close that ended the thinking).
 */
function thoughtBlockDurationMs(
    items: CodingAgentTimelineItem[],
    block: CodingProcessThoughtBlock,
    hidden: ReadonlySet<number>,
): number | undefined {
    const start = rowStartMs(items[block.firstIndex]);
    if (start <= 0) return undefined;
    for (let next = block.lastIndex + 1; next < items.length; next++) {
        if (hidden.has(next)) continue;
        const item = items[next];
        if (item?.kind === "thinking" && codingThoughtTextIsBlank(item.content)) continue;
        const stamp = rowStartMs(item);
        if (stamp > start) return stamp - start;
    }
    return undefined;
}

const EMPTY_TIMELINE_VISIBILITY: CodingProcessTimelineVisibility = {
    hidden: new Set<number>(),
    notes: new Map<number, string>(),
};

const EMPTY_TRAIL_GOAL_SCAN = { title: "", narration: false };

/**
 * The goal of the round. A coding turn states it in its task status, so the
 * trail can name what it works on before the process starts.
 *
 * Only a coding event names the round — a styled tool row does not — so the
 * scan skips those rows instead of spending its budget on them. The row
 * budget keeps a long trail from paying a JSON parse per row on every
 * render.
 */
const GOAL_SCAN_ROWS = 12;

function codingProcessTimelineGoalScan(items: CodingAgentTimelineItem[]): { title: string; narration: boolean } {
    let fallback = "";
    let scanned = 0;
    let narration = false;
    for (const item of items) {
        if (item.kind !== "progress" || !item.content) continue;
        // A styled tool row does not name the round, so it does not spend
        // the budget: the goal event behind a head of tool rows is still
        // found. Only a coding event costs a JSON parse.
        if (!item.content.startsWith("Coding Agent")) continue;
        if (scanned >= GOAL_SCAN_ROWS) break;
        scanned += 1;
        const progress = parseCodingAgentProgress(item.content);
        if (!progress) continue;
        const event = (progress.event || "").trim().toLowerCase();
        // The model's own sentence already paints as the round's purpose
        // line. A goal then sits in front of the reader, and a thought must
        // not be promoted to a second one.
        if (event === "assistant_note") {
            if (typeof progress.round === "number" && progress.round > 0 && (progress.detail || progress.summary || "").trim()) {
                narration = true;
            }
            continue;
        }
        const title = (progress.title || "").trim();
        if (!title) continue;
        if (event === "task_status" || !event) return { title, narration };
        if (!fallback) fallback = title;
    }
    return { title: fallback, narration };
}

/** The hover tooltip of the goal row. A long request is cut so the tooltip stays readable. */
const GOAL_TOOLTIP_MAX = 300;
/**
 * The goal row shows one line, but the request behind it can be huge — a
 * path dump runs to megabytes — and the row re-renders on every token flush.
 * The text that reaches the DOM is cut, so one long request cannot cost a
 * megabyte-sized text node per frame.
 */
const GOAL_TEXT_MAX = 600;

/** The hover tooltip of the goal row, cut so it stays readable. */
function codingProcessGoalTooltip(text: string): string {
    if (text.length <= GOAL_TOOLTIP_MAX) return text;
    return cutAtRune(text, GOAL_TOOLTIP_MAX) + "\u2026";
}

/**
 * A styled tool row starts with the marker; a coding event never does. The
 * cheap head check keeps a long trail from parsing every row on every
 * render — the exact predicate still decides what the row paints.
 */
function isStyledToolRowText(content: string): boolean {
    const head = content.slice(0, 8).trimStart();
    return head.startsWith("工具") || head.toLowerCase().startsWith("tool");
}

/**
 * The newest styled tool row of a session turn. A session turn publishes the
 * line when the tool starts, so while the round is still in flight that row
 * is the call that runs now.
 */
function codingProcessRunningToolIndex(items: CodingAgentTimelineItem[], hidden: ReadonlySet<number>): number {
    for (let index = items.length - 1; index >= 0; index--) {
        if (hidden.has(index)) continue;
        const item = items[index];
        if (item.kind !== "progress" || !item.content) continue;
        if (!isStyledToolRowText(item.content)) continue;
        if (!isTranscriptToolCallText(item.content)) continue;
        return index;
    }
    return -1;
}

/**
 * A thought token must not reparse tool payloads. Visibility only changes
 * when a progress row's identity or content changes.
 */
function useCodingProcessTimelineVisibility(items: CodingAgentTimelineItem[]): CodingProcessTimelineVisibility {
    const cache = React.useRef<{ items: CodingAgentTimelineItem[]; visibility: CodingProcessTimelineVisibility } | null>(null);
    const cached = cache.current;
    if (items.length === 0) return EMPTY_TIMELINE_VISIBILITY;
    if (cached && sameSummaryInputs(cached.items, items)) return cached.visibility;
    const visibility = codingProcessTimelineVisibility(items);
    cache.current = { items, visibility };
    return visibility;
}

/**
 * True when a thought token does not change the summary. Progress rows are
 * compared by identity, so their payloads are not copied or parsed again.
 */
function sameSummaryInputs(prev: CodingAgentTimelineItem[], next: CodingAgentTimelineItem[]): boolean {
    if (prev.length !== next.length) return false;
    for (let index = 0; index < next.length; index++) {
        const before = prev[index];
        const after = next[index];
        if (before === after) continue;
        if (!before || before.kind !== after.kind || before.id !== after.id) return false;
        if (after.kind === "thinking") {
            if (codingThoughtTextIsBlank(before.content) !== codingThoughtTextIsBlank(after.content)) return false;
            continue;
        }
        if (before.content !== after.content || before.timestamp !== after.timestamp || before.startedAt !== after.startedAt) return false;
    }
    return true;
}

/**
 * The fragments of the aggregate line, each with its own operation icon:
 * "[brain]思考 1 次，[doc]查看 3 个文件". The joined texts are the line the
 * reader got before; the icons only name the operation each fragment counts.
 * A fragment without a kind (a host prefix no activity matched) renders as
 * text only.
 */
function CodingProcessRoundSummaryParts({ parts }: { parts: CodingProcessRoundSummaryPart[] }): React.ReactElement {
    return (
        <span className="caps-process-round-summary-text">
            {parts.map((part, index) => (
                <Fragment key={`${index}-${part.text}`}>
                    {index > 0 ? ", " : null}
                    <span className="caps-process-summary-part">
                        {part.kind ? (
                            <span className="caps-process-summary-part-icon" aria-hidden="true">
                                <CodingAgentProcessIcon kind={part.kind} />
                            </span>
                        ) : null}
                        {part.text}
                    </span>
                </Fragment>
            ))}
        </span>
    );
}

/**
 * The aggregate line of one model round.
 *
 * The round's work is one line — "思考 1 次, 查看 3 个文件" — and the rows
 * behind it stay folded until the reader opens them.
 */
function CodingAgentProcessRoundSummaryImpl({
    summary,
    parts,
    open,
    onToggle,
    roundKey,
    onToggleRound,
    expandable = true,
    testId = "coding-agent-round-summary",
}: {
    /** The aggregate line of the round, already counted. Callers that pass `parts` may omit it. */
    summary?: string;
    /**
     * The line as fragments, each carrying its operation's icon kind. When
     * given, the fragments ARE the line: their joined texts replace `summary`,
     * so a caller cannot hand the marks and the words different lines.
     */
    parts?: CodingProcessRoundSummaryPart[];
    open: boolean;
    onToggle?: () => void;
    roundKey?: string;
    onToggleRound?: (key: string) => void;
    /**
     * False when the round has no rows to fold: the line is then a status,
     * not a switch. A button with nothing behind it promises an open that
     * does nothing, and the chevron is the promise.
     */
    expandable?: boolean;
    /** The anchor a test looks for. The session block has its own. */
    testId?: string;
}): React.ReactElement | null {
    const text = parts && parts.length > 0
        ? codingProcessRoundSummaryPartsText(parts)
        : summary || "";
    if (!text) return null;
    // Without fragments the line keeps the single brain mark it always wore.
    const mark = parts && parts.length > 0 ? null : (
        <span aria-hidden="true" className="assistant-reasoning-mark">
            <CodingAgentProcessIcon kind="brain" className="assistant-reasoning-mark-icon" />
        </span>
    );
    const body = parts && parts.length > 0
        ? <CodingProcessRoundSummaryParts parts={parts} />
        : (
            <span className="caps-process-round-summary-text">{text}</span>
        );
    if (!expandable) {
        return (
            <div
                className="caps-process-round-summary caps-process-round-summary--static"
                data-testid={testId}
            >
                {mark}
                {body}
            </div>
        );
    }
    const handleClick = () => {
        if (onToggleRound && roundKey !== undefined) onToggleRound(roundKey);
        else onToggle?.();
    };
    return (
        <button
            type="button"
            className="caps-process-round-summary"
            data-testid={testId}
            aria-expanded={open}
            onClick={handleClick}
        >
            {mark}
            {body}
            {/* The chevron is the affordance: the closing line is also the
                switch that opens the rows, so it shows one either way. */}
            <span className="caps-process-summary-chevron" aria-hidden="true">
                <CodingAgentProcessChevron />
            </span>
        </button>
    );
}

export const CodingAgentProcessRoundSummary = memo(CodingAgentProcessRoundSummaryImpl);

/**
 * One row of the expanded detail list.
 *
 * The row names what the round did and, for a read, the window it looked at:
 * "已读取文件 node.go (100~219)". A file stays clickable, so the reader can
 * open the preview without leaving the trail.
 */
const CodingAgentProcessDetailRow = memo(function CodingAgentProcessDetailRow({
    row,
    lang,
}: {
    row: CodingProcessDetailRow;
    lang: string;
}): React.ReactElement {
    const onOpenPreviewFile = React.useContext(CodingAgentPreviewFocusContext);
    const progress = row.progress !== undefined ? row.progress : parseCodingAgentProgress(row.item.content || "");
    const previewPath = progress ? codingAgentPreviewTargetPaths(progress)[0] : undefined;
    const openPreview = onOpenPreviewFile && previewPath && codingTrailPathLooksLikeFile(previewPath)
        ? () => onOpenPreviewFile(previewPath)
        : undefined;
    const failureNote = row.failed && progress
        ? (progress.summary || "").replace(/\s+/g, " ").trim()
        : "";
    return (
        <div className="caps-process-item">
            <div
                className="caps-process-detail"
                data-testid="coding-agent-process-detail"
                data-process-kind={row.kind}
                data-running={row.running ? "true" : undefined}
                data-failed={row.failed ? "true" : undefined}
            >
                <span className="caps-process-icon" aria-hidden="true">
                    <CodingAgentProcessIcon kind={row.kind} />
                </span>
                <span className="caps-process-detail-label">{row.label}</span>
                {row.subject ? (
                    <span className="caps-process-detail-subject">
                        {row.subjectIsFile ? (
                            <span className="caps-process-detail-file" aria-hidden="true">
                                <CodingAgentProcessIcon kind="read" />
                            </span>
                        ) : null}
                        {row.subject}
                    </span>
                ) : null}
                {row.suffix ? <span className="caps-process-detail-label">{row.suffix}</span> : null}
                {row.object ? (
                    <span
                        className="caps-process-detail-object"
                        data-testid={openPreview ? "coding-agent-preview-link" : undefined}
                        role={openPreview ? "button" : undefined}
                        tabIndex={openPreview ? 0 : undefined}
                        data-preview-path={openPreview ? previewPath : undefined}
                        title={row.object}
                        onClick={openPreview}
                        onKeyDown={openPreview ? (event) => {
                            if (event.key === "Enter" || event.key === " ") {
                                event.preventDefault();
                                openPreview();
                            }
                        } : undefined}
                    >
                        {row.isFile ? (
                            <span className="caps-process-detail-file" aria-hidden="true">
                                <CodingAgentProcessIcon kind="read" />
                            </span>
                        ) : null}
                        {row.object}
                    </span>
                ) : null}
                {row.range ? <span className="caps-process-detail-range">{"(" + row.range + ")"}</span> : null}
                {row.running ? (
                    <span className="caps-process-trail">
                        <span className="caps-process-live-dot" data-testid="coding-agent-process-live-dot" />
                    </span>
                ) : null}
            </div>
            {failureNote ? (
                <div className="caps-process-note-line caps-process-note-line--failed" data-testid="coding-agent-tool-error" data-tool-note="">
                    {failureNote}
                </div>
            ) : null}
        </div>
    );
});

/**
 * The live step of a round: what the model is doing right now.
 *
 * The round in flight names its running call; a round that is only thinking
 * names the thought too, but that prefix is for the window before the
 * thought's first token paints — from then on the thought block's own header
 * carries 正在思考, and the caller skips this prefix (the same words again in
 * front of the counts read as one run-on line). The prefix carries the
 * running call's own kind so the fragment gets that operation's icon, not
 * the thinking mark.
 */
function codingProcessRoundLivePrefix(
    round: CodingProcessRound,
    lang: string,
    thoughtLive: boolean,
): { text: string; kind: CodingAgentProcessKind } {
    if (thoughtLive) {
        return { text: localizeText(lang, "Thinking", "正在思考", "正在思考"), kind: "brain" };
    }
    if (round.advisorWait) {
        return { text: localizeText(lang, "Consulting advisor", "正在咨询顾问", "正在諮詢顧問"), kind: "advisor" };
    }
    for (let index = round.tools.length - 1; index >= 0; index--) {
        const toolRow = round.tools[index];
        const progress = toolRow.progress !== undefined ? toolRow.progress : parseCodingAgentProgress(toolRow.item.content || "");
        if (!progress || !codingAgentLineIsRunning(progress)) continue;
        const kind = codingAgentProcessKind(progress);
        return { text: codingAgentProcessLivePrefix(kind, lang), kind };
    }
    return { text: "", kind: "other" };
}

/**
 * The advisor marker of a round: "已咨询顾问 · M4".
 *
 * The advisor is not a tool row: the reader wants to know which second
 * opinion the turn bought, not the call that bought it.
 */
const CodingAgentProcessAdvisorMarker = memo(function CodingAgentProcessAdvisorMarker({ model, lang }: { model: string; lang: string }): React.ReactElement {
    return (
        <div className="caps-process-detail" data-testid="coding-agent-advisor-marker">
            <span className="caps-process-icon" aria-hidden="true">
                <CodingAgentProcessIcon kind="advisor" />
            </span>
            <span className="caps-process-detail-label">
                {localizeText(lang, "Consulted advisor · " + model, "已咨询顾问 · " + model, "已諮詢顧問 · " + model)}
            </span>
        </div>
    );
});

/**
 * The narration is the model's own sentence, so its code spans have to read
 * as code. The line goes through the inline markdown renderer, one line at a
 * time like a chat line: a stray backtick must not open a code span across
 * the line break.
 */
function renderNarrationMarkdown(narration: string, theme: Theme): React.ReactNode[] {
    // Each line is its own fragment: the per-line node keys restart at zero,
    // and a fragment gives every line its own sibling scope.
    return narration.split("\n").map((line, index) => (
        <Fragment key={index}>
            {index > 0 ? "\n" : null}
            {renderInlineMarkdown(line, theme, true)}
        </Fragment>
    ));
}

const CodingAgentProcessNarration = memo(function CodingAgentProcessNarration({
    narration,
    theme,
}: {
    narration: string;
    theme: Theme;
}): React.ReactElement {
    return (
        <div className="caps-process-narration" data-testid="coding-agent-process-narration">
            {renderNarrationMarkdown(narration, theme)}
        </div>
    );
});

/**
 * The trail of one coding turn, grouped by model round.
 *
 * Each round paints its own purpose line (what the model said it was doing),
 * one aggregate line ("思考 1 次, 查看 3 个文件") and the rows behind it.
 * The rows stay folded until the reader opens them; while the turn runs, the
 * round in flight is open so the running call is visible.
 */
function CodingAgentProcessTimelineImpl({
    items,
    theme,
    lang,
    lastThinkingIndex,
    liveLabel,
    liveObject,
    live = false,
    goalText,
    thoughtGoalAllowed = true,
    liveStatusPrefix,
    liveStatusPrefixKind,
    liveStatusShownElsewhere = false,
}: {
    items: CodingAgentTimelineItem[];
    theme: Theme;
    lang: string;
    lastThinkingIndex: number;
    liveLabel?: string;
    liveObject?: string;
    /** True while this assistant turn is still in flight. */
    live?: boolean;
    /**
     * The request the person typed for this round. It names the goal
     * better than the trail's task title (a plan step, a rewritten
     * prompt), so it wins when it is there. An empty value falls back to
     * the title the trail itself carries.
     */
    goalText?: string;
    /**
     * False when the round a host opened on its own: it shows no goal of
     * its own, so the first thought must not be promoted to manufacture
     * one. Defaults to true.
     */
    thoughtGoalAllowed?: boolean;
    /**
     * The panel's own live status (label plus object, e.g. "正在调用工具
     * unknown_mcp"). When present it becomes the in-flight round's summary
     * prefix, carrying the specific tool name the round's own rows cannot
     * spell (an unknown tool reads as the generic 正在调用工具 otherwise).
     * A thinking status yields to the live thought block's header — the
     * block above the closing line wears the same words — and a status the
     * panel's own trailing live bar already shows is skipped too (see
     * liveStatusShownElsewhere).
     */
    liveStatusPrefix?: string;
    /**
     * The icon kind of that live status: the panel resolves the running
     * activity (正在访问模型 / 正在搜索网络 / …), so the prefix fragment
     * wears that operation's mark instead of the generic tool one.
     */
    liveStatusPrefixKind?: CodingAgentProcessKind | null;
    /**
     * True when the panel already paints the live status on its own trailing
     * live bar under the transcript. The closing line then keeps the counts
     * only: the same status in front of them reads as a duplicate on two
     * consecutive lines (2026-12-18 operator report).
     */
    liveStatusShownElsewhere?: boolean;
}): React.ReactElement {
    const visibility = useCodingProcessTimelineVisibility(items);
    // The goal names the round and stays put while the rows fold: a folded
    // trail still says what it was for. The user's own request wins over the
    // task title the trail carries; the title is the fallback for a round
    // that has no user row. A turn that stated its purpose in its first
    // thinking paragraph promotes that sentence last: a goal buried in a
    // body is a goal the reader has to find.
    const trimmedGoalText = (goalText || "").trim();
    const trailGoalScan = React.useMemo(
        () => (trimmedGoalText ? EMPTY_TRAIL_GOAL_SCAN : codingProcessTimelineGoalScan(items)),
        [items, trimmedGoalText],
    );
    const trailGoal = trailGoalScan.title;
    const needThoughtGoal = thoughtGoalAllowed && !trimmedGoalText && !trailGoal && !trailGoalScan.narration;
    const thoughtGoal = React.useMemo(
        () => (needThoughtGoal ? sessionThoughtGoalPick(items) : null),
        [items, needThoughtGoal],
    );
    const goal = trimmedGoalText || trailGoal || (thoughtGoal ? thoughtGoal.goal : "");
    // The promoted paragraph is not painted twice: the thinking row it came
    // from keeps its remainder (the code and the paragraphs after it), and
    // a row that is all goal drops out of the blocks. The other goal
    // sources change no row, and so does a trail that already paints the
    // model's own purpose line (the narration).
    const promotedItems = React.useMemo(() => {
        if (!needThoughtGoal || !thoughtGoal) return items;
        const source = items[thoughtGoal.index];
        if (!source || (source.content || "").trim() === thoughtGoal.remaining.trim()) return items;
        const next = items.slice();
        next[thoughtGoal.index] = { ...source, content: thoughtGoal.remaining };
        return next;
    }, [items, needThoughtGoal, thoughtGoal]);
    const rounds = React.useMemo(
        () => buildCodingProcessRounds(promotedItems, visibility.hidden, visibility.notes),
        [promotedItems, visibility],
    );
    // A trail paints its newest rounds only. A long turn produces one round
    // per model call — a two-hour coding run reached 1,681 of them — and
    // every round paints its own narration, thinking block and summary line.
    // Painting all of them put ~70k DOM nodes under one bubble, pushed the
    // main-thread long tasks past a minute and starved the event bridge that
    // feeds this trail (the 2026-12-21 report). The window keeps the painted
    // tree bounded no matter how long the turn runs; the full trail stays in
    // the message state and one click paints it back.
    const [trailExpanded, setTrailExpanded] = React.useState(false);
    const foldedRoundCount = Math.max(0, rounds.length - CODING_TRAIL_PAINTED_ROUNDS);
    const paintedRounds = React.useMemo(
        () => (trailExpanded || foldedRoundCount === 0 ? rounds : rounds.slice(foldedRoundCount)),
        [rounds, trailExpanded, foldedRoundCount],
    );
    // The reader's own choices: a round they opened stays open, a round
    // they closed stays closed. Their choice outranks the auto-open.
    const [userOpen, setUserOpen] = React.useState<Record<string, boolean>>({});
    const lastRoundKey = rounds.length > 0 ? rounds[rounds.length - 1].key : "";
    // The round in flight opens itself, so the running call is visible. Only
    // ONE round is auto-opened: the next round takes over and the old one
    // folds again (unless the reader opened it themselves). A long turn must
    // not end as a wall of detail rows.
    const [autoOpenKey, setAutoOpenKey] = React.useState("");
    // The auto-opened round stays open when the turn settles: the reader
    // already saw that round's work.
    React.useEffect(() => {
        if (!live || !lastRoundKey) return;
        if (autoOpenKey === lastRoundKey) return;
        setAutoOpenKey(lastRoundKey);
    }, [live, lastRoundKey, autoOpenKey]);
    // Which rounds are open, in one map: the reader's choice wins, the
    // auto-opened round is the fallback. Fold state only exists for rounds
    // this render paints.
    const openByKey = React.useMemo(() => {
        const map = new Map<string, boolean>();
        for (const round of paintedRounds) {
            const explicit = userOpen[round.key];
            map.set(round.key, explicit !== undefined ? explicit : round.key === autoOpenKey);
        }
        return map;
    }, [paintedRounds, userOpen, autoOpenKey]);
    const toggleRound = React.useCallback((key: string) => {
        setUserOpen((prev) => {
            const wasOpen = prev[key] ?? (key === autoOpenKey);
            return { ...prev, [key]: !wasOpen };
        });
    }, [autoOpenKey]);
    // While the round is in flight, the newest styled tool row is the call
    // that runs now.
    const runningToolIndex = live ? codingProcessRunningToolIndex(items, visibility.hidden) : -1;
    // The sheen string is the thinking label only while this thought is the
    // current activity. "正在调用工具" and a dropped label are not thinking.
    const thoughtLive = lastThinkingIndex >= 0
        && liveLabel === localizeText(lang, "Thinking", "正在思考", "正在思考");
    // The row shows one line; the text behind it can be far longer.
    const goalLine = React.useMemo(() => {
        const cut = cutAtRune(goal, GOAL_TEXT_MAX);
        return cut.length < goal.length ? cut + "\u2026" : cut;
    }, [goal]);
    // The thought blocks of every painted round, built once per change of
    // the trail: the summary counts them and the render paints them, and
    // both must name the same rows.
    const thoughtBlocksByRound = React.useMemo(() => {
        const map = new Map<string, CodingProcessThoughtBlock[]>();
        for (const round of paintedRounds) {
            map.set(round.key, codingProcessThoughtBlocks(promotedItems, visibility.hidden, round, lastThinkingIndex));
        }
        return map;
    }, [paintedRounds, promotedItems, visibility.hidden, lastThinkingIndex]);
    // The aggregate line of every round as fragments, counted once per change
    // of the trail instead of once per render: a live turn re-renders on every
    // token flush, and counting the rounds again each time walks the whole
    // trail. Each fragment carries its operation's icon kind, so the closing
    // line reads as the sequence of operations it counts.
    const summaryParts = React.useMemo(() => {
        const partsMap = new Map<string, CodingProcessRoundSummaryPart[]>();
        // The panel's live status is the more specific prefix: it carries the
        // tool object ("正在调用工具 unknown_mcp"), which the round's own rows
        // cannot spell for an unknown tool.
        const statusPrefix = (liveStatusPrefix || "").trim() || undefined;
        for (const round of paintedRounds) {
            const isOpen = openByKey.get(round.key) === true;
            let livePrefix: string | undefined;
            let livePrefixKind: CodingAgentProcessKind | null = null;
            // The live status describes the in-flight round — the last one,
            // which auto-open opens. A round the reader opened from history
            // must not claim it: its closing line would read 正在思考 over
            // finished work.
            if (live && isOpen && round.key === lastRoundKey && !liveStatusShownElsewhere) {
                // While the model thinks, the live thought block above the
                // closing line already carries 正在思考 with its live dot —
                // the same words again in front of the counts read the
                // thinking and its result as one run-on line (2026-12-18
                // operator report). Both prefix sources are that live status
                // (the panel's own label plus object, or the round's own
                // scan), so both yield to the header. The prefix keeps only
                // the window before the first token lands: thought blocks
                // skip blank rows, so with no block painted the closing line
                // is the trail's only live mark.
                const liveThoughtPainted = thoughtLive
                    && (thoughtBlocksByRound.get(round.key) || []).some((block) => block.live);
                if (!liveThoughtPainted) {
                    if (statusPrefix) {
                        livePrefix = statusPrefix;
                        livePrefixKind = liveStatusPrefixKind ?? "other";
                    } else {
                        const ownPrefix = codingProcessRoundLivePrefix(round, lang, thoughtLive);
                        if (ownPrefix.text) {
                            livePrefix = ownPrefix.text;
                            livePrefixKind = ownPrefix.kind;
                        }
                    }
                }
            }
            const blocks = thoughtBlocksByRound.get(round.key) || [];
            partsMap.set(round.key, codingAgentRoundSummaryParts(
                codingAgentRoundCounts(round, blocks.length),
                lang,
                { livePrefix, livePrefixKind },
            ));
        }
        return partsMap;
    }, [paintedRounds, thoughtBlocksByRound, openByKey, lang, live, thoughtLive, liveStatusPrefix, liveStatusPrefixKind, liveStatusShownElsewhere, lastRoundKey]);
    const anyOpen = paintedRounds.some((round) => openByKey.get(round.key) === true);
    return (
        <div data-testid="coding-agent-interleaved-timeline" data-process-open={anyOpen ? "true" : "false"}>
            {goal ? (
                <div className="caps-process-goal" data-testid="coding-agent-process-goal">
                    <span className="caps-process-goal-text" title={codingProcessGoalTooltip(goal)}>{goalLine}</span>
                </div>
            ) : null}
            {foldedRoundCount > 0 && !trailExpanded ? (
                <button
                    type="button"
                    className="caps-process-earlier"
                    data-testid="coding-agent-trail-expand"
                    onClick={() => setTrailExpanded(true)}
                >
                    {localizeText(
                        lang,
                        `Show ${foldedRoundCount} earlier rounds`,
                        `已折叠较早的 ${foldedRoundCount} 轮 · 点击展开`,
                        `已摺疊較早的 ${foldedRoundCount} 輪 · 點擊展開`,
                    )}
                </button>
            ) : null}
            {paintedRounds.map((round) => {
                const open = openByKey.get(round.key) === true;
                const roundSummaryParts = summaryParts.get(round.key) || [];
                const thoughtBlocks = thoughtBlocksByRound.get(round.key) || [];
                // A folded round paints no rows: the detail list is built
                // only for the round that is open.
                const details = open
                    ? codingAgentRoundDetailRows(round, lang).map((row) => (
                        row.index === runningToolIndex ? { ...row, running: true } : row
                    ))
                    : [];
                // Chronological painting: a thought block and the tool rows
                // around it paint in trail order, so the model's thinking
                // interleaves with the calls it led to instead of collecting
                // into two piles (thoughts first, tools after). A folded round
                // paints its thinking without the call rows.
                const processNodes: React.ReactNode[] = [];
                const renderThoughtBlock = (block: CodingProcessThoughtBlock) => (
                    <CodingAgentThinkingTimelineItem
                        key={block.id}
                        item={block.item}
                        theme={theme}
                        lang={lang}
                        // The live title rides the live block only while
                        // the model is actually thinking. During a call
                        // the block keeps the static 思考过程 title — a
                        // tool label on a thinking body reads as the
                        // thought calling a tool — and stays open
                        // (stayOpen); the running status lives on the
                        // round's aggregate line.
                        liveLabel={block.live && thoughtLive ? liveLabel : undefined}
                        liveObject={block.live && thoughtLive ? liveObject : undefined}
                        stayOpen={block.live && live && !thoughtLive}
                        durationMs={thoughtBlockDurationMs(promotedItems, block, visibility.hidden)}
                    />
                );
                if (!open || details.length === 0) {
                    // Fast path for folded rounds (almost all painted rounds): thoughtBlocks
                    // are already in chronological order and no tool rows are painted.
                    for (const block of thoughtBlocks) {
                        if (!block.live && codingThoughtTextIsBlank(block.item.content)) continue;
                        processNodes.push(renderThoughtBlock(block));
                    }
                } else {
                    const blockByIndex = new Map<number, CodingProcessThoughtBlock>();
                    for (const block of thoughtBlocks) {
                        for (let i = block.firstIndex; i <= block.lastIndex; i++) blockByIndex.set(i, block);
                    }
                    const paintedBlocks = new Set<string>();
                    const detailByIndex = new Map<number, CodingProcessDetailRow>();
                    for (const row of details) detailByIndex.set(row.index, row);
                    const mergedRows = [
                        ...round.thinking.map((entry) => ({ index: entry.index, thinking: true, entry })),
                        ...round.tools.map((entry) => ({ index: entry.index, thinking: false, entry })),
                    ].sort((a, b) => a.index - b.index);
                    for (const merged of mergedRows) {
                        if (merged.thinking) {
                            const block = blockByIndex.get(merged.index);
                            if (!block || paintedBlocks.has(block.id)) continue;
                            // A settled thought whose content is blank paints a
                            // bare 思考过程 header with no body — stranded noise
                            // after a compression wiped its text. The item
                            // component drops it too; skipping here keeps the
                            // chronological sequence from reserving its slot.
                            if (!block.live && codingThoughtTextIsBlank(block.item.content)) continue;
                            paintedBlocks.add(block.id);
                            processNodes.push(renderThoughtBlock(block));
                            continue;
                        }
                        const row = detailByIndex.get(merged.index);
                        if (!row) continue;
                        const progress = row.progress !== undefined ? row.progress : parseCodingAgentProgress(row.item.content || "");
                        const changes = progress && (progress.event || "").trim().toLowerCase() === "diff_summary"
                            ? codingAgentFileChangeRows(progress)
                            : [];
                        processNodes.push(
                            <div className="caps-process-round-details" data-testid="coding-agent-round-details" key={row.item.id}>
                                {progress && changes.length > 0 ? (
                                    <CodingAgentFileChangeTable
                                        progress={progress}
                                        rows={changes}
                                        t={theme}
                                        lang={lang}
                                        flat
                                    />
                                ) : (
                                    <CodingAgentProcessDetailRow
                                        row={row}
                                        lang={lang}
                                    />
                                )}
                            </div>,
                        );
                    }
                }
                return (
                    <div
                        className="caps-process-round"
                        key={round.key}
                        data-testid="coding-agent-process-round"
                        data-round-open={open ? "true" : "false"}
                    >
                        {round.narration ? (
                            <CodingAgentProcessNarration narration={round.narration} theme={theme} />
                        ) : null}
                        {processNodes}
                        {live && round.key === lastRoundKey && round.advisorWait
                            ? <CodingAgentAdvisorWait wait={round.advisorWait} lang={lang} />
                            : null}
                        {round.advisor ? <CodingAgentProcessAdvisorMarker model={round.advisor} lang={lang} /> : null}
                        {round.notes.map((note) => (
                            <div
                                key={"note-" + note.index}
                                className={note.kind === "diff_check"
                                    ? "caps-process-note-line caps-process-note-line--failed"
                                    : "caps-process-note-line caps-process-note-line--phase"}
                                data-testid={note.kind === "diff_check" ? "coding-agent-diff-check" : "coding-agent-phase-note"}
                            >
                                {note.kind === "diff_check" ? codingProcessDiffCheckDisplay(note.text, lang) : note.text}
                            </div>
                        ))}
                        {/* The round closes with what it did. The line is also
                            the switch that folds the rows above it. */}
                        <CodingAgentProcessRoundSummary
                            parts={roundSummaryParts}
                            open={open}
                            roundKey={round.key}
                            onToggleRound={toggleRound}
                            expandable={round.tools.length > 0}
                        />
                    </div>
                );
            })}
        </div>
    );
}

export const CodingAgentProcessTimeline = memo(CodingAgentProcessTimelineImpl);
