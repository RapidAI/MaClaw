import { localizeText } from "../../i18n";
import { codingThoughtTextIsBlank } from "./assistantLiveActivity";
import { parseAssistantToolStatus, sessionToolIconKind } from "./assistantToolCall";
import {
    codingAgentProcessKind,
    codingAgentToolDetailText,
    codingAgentToolNameText,
    parseCodingAgentProgress,
    type CodingAgentProgress,
} from "./CodingAgentProgressStatus";
import type { CodingAgentProcessKind } from "./CodingAgentProcessIcon";
import type { CodingAgentTimelineItem } from "./useAIAssistant";

/**
 * One model round of a coding turn.
 *
 * A round is what the model said it was doing (the narration), the tools it
 * called, and the thinking it did. The trail paints one aggregate line per
 * round and keeps the rows behind it, so a long turn reads as a handful of
 * lines instead of one line per tool call.
 */
export interface CodingProcessRoundRow {
    /** Position in the turn's trail. */
    index: number;
    item: CodingAgentTimelineItem;
    /** Parsed progress cached during round grouping so downstream passes skip redundant JSON.parse. */
    progress?: CodingAgentProgress | null;
}

export interface CodingProcessRound {
    /**
     * Stable React key: the first row of the round. A round keeps its key
     * while the trail grows, so the rows inside it do not remount.
     */
    key: string;
    /**
     * The task the round belongs to. Two tasks of one turn keep separate
     * rounds even when they share a model round number.
     */
    scope: string;
    /**
     * The model round the rows belong to. Zero means the round has no stamped
     * events: a session turn, or a trail from before the rounds were sent.
     */
    roundNumber: number;
    /** The round's own sentence: what the model said it was about to do. */
    narration?: string;
    /** Thinking rows of the round. */
    thinking: CodingProcessRoundRow[];
    /** Tool rows of the round. */
    tools: CodingProcessRoundRow[];
    /**
     * Notes that belong to the round: a failed diff self-check, or a phase
     * note the host emitted (a writer wait, an acceptance check).
     */
    notes: Array<{ index: number; text: string; kind: "diff_check" | "phase" }>;
    /** The advisor model the round consulted, when a consultation finished. */
    advisor?: string;
    /**
     * A consultation that is still waiting for the advisor model. It is NOT
     * the finished marker: while this is set the row reads 正在咨询顾问 and
     * its elapsed timer runs; the model’s name is unknown until tool_finished
     * decides whether a marker may be drawn.
     */
    advisorWait?: CodingProcessRoundAdvisorWait;
}

export interface CodingProcessRoundAdvisorWait {
    /** Advisor model the pending call runs on. */
    model: string;
    /** Event timestamp (RFC3339) used as the timer start when present. */
    timestamp?: string;
    /** Local receive time, the timer fallback when no event ts exists. */
    startedAtMs?: number;
    /** Trail index of the tool_started row. */
    index: number;
}

/** The counts an aggregate line names. */
export interface CodingProcessRoundCounts {
    /** Thinking blocks of the round. */
    thoughts: number;
    /** Distinct files the round looked at. */
    viewed: number;
    /** Distinct files the round changed. */
    modified: number;
    /** Commands the round ran. */
    commands: number;
    /** Searches the round ran. */
    searches: number;
    /** Everything else the round called. */
    tools: number;
}

/**
 * One painted 思考过程 block: consecutive thinking rows of a round merged
 * into a single thought.
 */
export interface CodingProcessThoughtBlock {
    /** Stable React key and trail-clean cache id: the first row's id. */
    id: string;
    /** The block's item: the first row's item carrying the merged text. */
    item: CodingAgentTimelineItem;
    /** Trail index of the first row of the block. */
    firstIndex: number;
    /** Trail index of the last row of the block. */
    lastIndex: number;
    /** True when one of the block's rows is the live thought. */
    live: boolean;
}

/** One row of the expanded detail list. */
export interface CodingProcessDetailRow {
    kind: CodingAgentProcessKind;
    /** What the round did, in the past tense: 已读取文件. */
    label: string;
    /** The file the action happened in, when it names one: 已在 AGENTS.md 中搜索. */
    subject?: string;
    /** The subject names a file, so it gets the file mark. */
    subjectIsFile?: boolean;
    /** The tail of the label: 中搜索. */
    suffix?: string;
    /** The operand: the file, the command, the pattern. */
    object?: string;
    /** The operand names a file, so it gets the file mark. */
    isFile?: boolean;
    /** The line window a read looked at, "100~219". */
    range?: string;
    /** The call is still running. */
    running?: boolean;
    /** The call failed. */
    failed?: boolean;
    /** The row this detail came from. */
    index: number;
    item: CodingAgentTimelineItem;
    /** Cached parsed progress from the round row to avoid re-parsing JSON per detail row. */
    progress?: CodingAgentProgress | null;
}

/** The scope an event belongs to: one task of one turn. */
function codingProcessRoundScope(progress: CodingAgentProgress): string {
    return (progress.taskID || progress.runID || progress.turnID || "").trim();
}

/**
 * The model round the event belongs to. Zero means the event does not name
 * one: a session turn reports its tools as plain rows, and an old trail has
 * no rounds at all.
 */
function codingProcessRoundNumber(progress: CodingAgentProgress): number {
    return typeof progress.round === "number" && progress.round > 0 ? progress.round : 0;
}

/** True when the row is the review-slot advisor consultation. */
function codingProcessAdvisorIsTool(progress: CodingAgentProgress): boolean {
    return codingAgentToolNameText(progress) === "Advisor";
}

function codingProcessAdvisorIsRunning(progress: CodingAgentProgress): boolean {
    if (!codingProcessAdvisorIsTool(progress)) return false;
    return (progress.event || "").trim().toLowerCase() === "tool_started" && !!(progress.model || "").trim();
}

/**
 * Group a turn's trail into model rounds.
 *
 * The backend stamps every event with the round that produced it, so the
 * grouping is exact. Two fallbacks keep an unstamped trail readable: the
 * narration line opens a round of its own, and everything that follows joins
 * it until the next narration.
 */
export function buildCodingProcessRounds(
    items: CodingAgentTimelineItem[],
    hidden: ReadonlySet<number>,
    notes: ReadonlyMap<number, string>,
): CodingProcessRound[] {
    const rounds: CodingProcessRound[] = [];
    // Thinking arrives before the events of its round, so it waits here until
    // the round that owns it shows up.
    let pendingThinking: CodingProcessRoundRow[] = [];
    // A phase note (a writer wait, an acceptance check) says something about
    // the turn, not about a model round. It waits for the round that follows
    // it, so it cannot split a round in two.
    let pendingNotes: Array<{ index: number; text: string }> = [];

    // The round in flight is the last one opened. Reading it through a
    // function keeps the narrowing honest: the list is the only state.
    const currentRound = (): CodingProcessRound | null => (rounds.length > 0 ? rounds[rounds.length - 1] : null);
    const takePending = (round: CodingProcessRound): void => {
        if (pendingThinking.length > 0) {
            round.thinking.push(...pendingThinking);
            pendingThinking = [];
        }
        if (pendingNotes.length > 0) {
            for (const note of pendingNotes) round.notes.push({ ...note, kind: "phase" });
            pendingNotes = [];
        }
    };
    const openRound = (scope: string, roundNumber: number, anchorIndex: number, anchorID: string): CodingProcessRound => {
        const round: CodingProcessRound = { key: "", scope, roundNumber, thinking: [], tools: [], notes: [] };
        rounds.push(round);
        takePending(round);
        // The anchor is the first row of the round. Its id never changes, so
        // the round keeps its React key while the trail grows.
        const first = round.thinking[0]?.item.id || round.tools[0]?.item.id || anchorID || "a" + anchorIndex;
        round.key = "r" + first;
        return round;
    };

    /**
     * Does this event belong to the round in flight?
     *
     * The model round is the boundary. An event that names another round
     * starts that round; an event without a round number joins the round in
     * flight (a session turn reports its tools as plain rows). The task id
     * only separates two tasks that happen to share a round number, so a
     * missing task id never splits one round in two.
     */
    const roundContinues = (round: CodingProcessRound | null, progress: CodingAgentProgress): boolean => {
        if (!round) return false;
        const incoming = codingProcessRoundNumber(progress);
        if (incoming === 0) return true;
        if (round.roundNumber === 0) return false;
        if (incoming !== round.roundNumber) return false;
        const scope = codingProcessRoundScope(progress);
        if (scope && round.scope && scope !== round.scope) return false;
        return true;
    };
    const roundFor = (progress: CodingAgentProgress, index: number, item: CodingAgentTimelineItem): CodingProcessRound => {
        const existing = currentRound();
        if (roundContinues(existing, progress)) return existing as CodingProcessRound;
        return openRound(
            codingProcessRoundScope(progress),
            codingProcessRoundNumber(progress),
            index,
            item.id,
        );
    };

    for (let index = 0; index < items.length; index++) {
        if (hidden.has(index)) continue;
        const item = items[index];
        if (item.kind === "thinking") {
            pendingThinking.push({ index, item });
            continue;
        }
        const note = notes.get(index);
        if (note) {
            const round = currentRound() ?? openRound("", 0, index, item.id);
            round.notes.push({ index, text: note, kind: "diff_check" });
            continue;
        }
        const progress = parseCodingAgentProgress(item.content || "");
        if (!progress) {
            // A session turn reports its tools as styled rows without a
            // coding event. They still belong to the round in flight.
            const round = currentRound() ?? openRound("", 0, index, item.id);
            round.tools.push({ index, item, progress: null });
            takePending(round);
            continue;
        }
        const event = (progress.event || "").trim().toLowerCase();
        if (event === "assistant_note") {
            const narration = (progress.detail || progress.summary || "").trim();
            const roundNumber = codingProcessRoundNumber(progress);
            if (roundNumber === 0) {
                // A note WITHOUT a round number is NOT the model's purpose
                // line: the host emits phase notes the same way (a writer
                // wait, an acceptance check). Such a note must not open a
                // round, must not split the model round in two, and must not
                // wear the purpose line's style.
                if (!narration) continue;
                pendingNotes.push({ index, text: narration });
                continue;
            }
            // The model's own sentence: it opens its round, and the rows
            // behind it are that round's work.
            if (!narration) continue;
            const existing = currentRound();
            const round = existing && roundContinues(existing, progress)
                ? existing
                : openRound(
                    codingProcessRoundScope(progress),
                    roundNumber,
                    index,
                    item.id,
                );
            round.narration = narration;
            continue;
        }
        if (event === "diff_check") {
            // A diff self-check is a note, not a row: the failed one arrives
            // through the note map, and a passed one has nothing to paint.
            continue;
        }
        if (codingProcessAdvisorIsTool(progress)) {
            // The advisor is a tool of its round: it opens that round when the
            // round has not started yet, and it takes the thinking that was
            // waiting for it. A started call with a resolved model is a
            // WAITING state (timer + model), never the finished marker; a
            // finished call with a model folds into “已咨询顾问 · model”;
            // a finished call without a model (failure / cancel / same-model
            // self-check) stays an ordinary tool row so its diagnostic shows.
            const round = roundFor(progress, index, item);
            const event = (progress.event || "").trim().toLowerCase();
            const model = (progress.model || "").trim();
            if (codingProcessAdvisorIsRunning(progress)) {
                round.advisorWait = {
                    model,
                    timestamp: (progress.timestamp || "").trim() || undefined,
                    startedAtMs: item.startedAt || item.timestamp || undefined,
                    index,
                };
            } else if (event === "tool_finished" && model) {
                round.advisor = model;
                round.advisorWait = undefined;
            } else {
                round.tools.push({ index, item, progress });
                if (event === "tool_finished") round.advisorWait = undefined;
            }
            takePending(round);
            continue;
        }
        const round = roundFor(progress, index, item);
        round.tools.push({ index, item, progress });
        takePending(round);
    }
    if (pendingThinking.length > 0 || pendingNotes.length > 0) {
        const round = currentRound() ?? openRound("", 0, items.length, "");
        takePending(round);
    }
    return rounds;
}

/** The file a tool row names, when it names one. */
function codingProcessRowFile(progress: CodingAgentProgress): string {
    const files = progress.files || [];
    const first = (files[0] || "").trim();
    if (first) return first;
    return "";
}

/**
 * A consultation that answered nothing bought no advice.
 *
 * The backend takes the model name back when the advisor call fails, so the
 * row carries no model. It is then an ordinary tool row: the failed call
 * shows its own diagnostic ("顾问未复核：…"), not the advisor marker a
 * resolved consultation gets.
 */
function codingProcessAdvisorCallFailed(progress: CodingAgentProgress | null): boolean {
    if (!progress) return false;
    if (codingAgentToolNameText(progress) !== "Advisor") return false;
    // Only a FINISHED consultation without a model is the failed/blocked
    // row. A running row is waiting, never failed.
    if ((progress.event || "").trim().toLowerCase() !== "tool_finished") return false;
    return !(progress.model || "").trim();
}

/**
 * True when only thinking rows (and hidden rows) sit between the two trail
 * indexes: the thoughts touch and are one thought.
 */
function codingThoughtRowsTouch(
    items: CodingAgentTimelineItem[],
    hidden: ReadonlySet<number>,
    fromIndex: number,
    toIndex: number,
): boolean {
    for (let index = fromIndex + 1; index < toIndex; index++) {
        if (hidden.has(index)) continue;
        const item = items[index];
        if (!item || item.kind === "thinking") continue;
        return false;
    }
    return true;
}

/**
 * Merge a round's consecutive thinking rows into the blocks the timeline paints.
 *
 * A model round can deliver one thought as several timeline rows: the reasoning
 * stream splits around status events, or a resumed thought lands after a
 * preamble. Painting one 思考过程 box per row turns that single thought into a
 * wall of look-alike rows. Rows that touch in the trail (only hidden or blank
 * rows between them) are one thought and paint as one block; a tool call
 * between two rows keeps them apart. Blank rows (rules and step banners)
 * carry nothing and are skipped.
 */
export function codingProcessThoughtBlocks(
    items: CodingAgentTimelineItem[],
    hidden: ReadonlySet<number>,
    round: CodingProcessRound,
    lastThinkingIndex = -1,
): CodingProcessThoughtBlock[] {
    const blocks: CodingProcessThoughtBlock[] = [];
    let previousIndex = -1;
    for (const row of round.thinking) {
        const content = row.item.content || "";
        if (codingThoughtTextIsBlank(content)) continue;
        const live = row.index === lastThinkingIndex;
        const previous = blocks[blocks.length - 1];
        if (previous && codingThoughtRowsTouch(items, hidden, previousIndex, row.index)) {
            const head = previous.item.content || "";
            const merged = !head || !content || head.endsWith("\n") || content.startsWith("\n")
                ? head + content
                : head + "\n" + content;
            previous.item = { ...previous.item, content: merged };
            previous.lastIndex = row.index;
            previous.live = previous.live || live;
        } else {
            blocks.push({
                id: row.item.id,
                item: { ...row.item, content },
                firstIndex: row.index,
                lastIndex: row.index,
                live,
            });
        }
        previousIndex = row.index;
    }
    return blocks;
}

/** The tool kind of a row: a coding event, or a session tool row. */
function codingProcessRowKind(progress: CodingAgentProgress | null, content: string): CodingAgentProcessKind {
    if (progress) {
        if (codingProcessAdvisorCallFailed(progress)) return "other";
        return codingAgentProcessKind(progress);
    }
    const call = parseAssistantToolStatus(content);
    if (!call) return "other";
    return sessionToolIconKind(call) || "other";
}

/** True while a tool row is still running. */
function codingProcessRowIsRunning(progress: CodingAgentProgress | null): boolean {
    if (!progress) return false;
    const event = (progress.event || "").trim().toLowerCase();
    return event === "tool_started";
}

/** True when a tool row failed. */
function codingProcessRowFailed(progress: CodingAgentProgress | null): boolean {
    if (!progress) return false;
    const outcome = (progress.outcome || "").trim().toLowerCase();
    return outcome === "failed" || outcome === "blocked" || outcome === "missing" || outcome === "timeout";
}

/** The operand of a detail row: the file, the command, or the pattern. */
function codingProcessRowObject(
    progress: CodingAgentProgress | null,
    content: string,
    kind: CodingAgentProcessKind,
    lang: string,
): { text: string; isFile: boolean } | undefined {
    if (progress) {
        const file = codingProcessRowFile(progress);
        if (kind === "read" || kind === "edit" || kind === "write") {
            if (file) return { text: file, isFile: true };
        }
        const command = (progress.command || "").trim();
        if (command) return { text: command, isFile: false };
        const target = (progress.target || "").trim();
        if (target) {
            // A pattern or a path reads as a quoted operand: 已查找文件 "…".
            return { text: kind === "find" || kind === "search" ? `"${target}"` : target, isFile: false };
        }
        const detail = codingAgentToolDetailText(progress, lang);
        if (detail) return { text: detail, isFile: false };
        return undefined;
    }
    const call = parseAssistantToolStatus(content);
    if (!call) return undefined;
    const detail = (call.detail || "").trim();
    if (detail) return { text: detail, isFile: false };
    const name = (call.name || "").trim();
    if (name) return { text: name, isFile: false };
    return undefined;
}

/** The line window a read row looked at: "100~219". */
function codingProcessRowRange(progress: CodingAgentProgress | null): string | undefined {
    if (!progress) return undefined;
    const start = typeof progress.startLine === "number" ? progress.startLine : 0;
    const end = typeof progress.endLine === "number" ? progress.endLine : 0;
    if (start <= 0) return undefined;
    if (end <= 0 || end < start) return `${start}~`;
    return `${start}~${end}`;
}

/**
 * The expanded detail rows of a round: one row per tool call.
 *
 * The rows name what happened in the past tense and, for a read, the window
 * the read looked at — the detail a reader needs without opening the log.
 */
export function codingAgentRoundDetailRows(round: CodingProcessRound, lang: string): CodingProcessDetailRow[] {
    const rows: CodingProcessDetailRow[] = [];
    for (const row of round.tools) {
        const item = row.item;
        const progress = row.progress !== undefined ? row.progress : parseCodingAgentProgress(item.content || "");
        const kind = codingProcessRowKind(progress, item.content || "");
        const object = codingProcessRowObject(progress, item.content || "", kind, lang);
        // A git_diff looks at the changes; it did not make them.
        const label = progress && codingAgentToolNameText(progress) === "Diff"
            ? localizeText(lang, "Diffed", "已查看差异", "已查看差異")
            : codingAgentRoundDetailLabel(kind, lang);
        // A search names the file it happened in: 已在 AGENTS.md 中搜索"…".
        const subject = kind === "search" && progress ? codingProcessRowFile(progress) : "";
        rows.push({
            kind,
            label: subject ? codingAgentRoundDetailSearchPrefix(lang) : label,
            subject: subject || undefined,
            subjectIsFile: !!subject,
            suffix: subject ? codingAgentRoundDetailSearchSuffix(lang) : undefined,
            object: object?.text,
            isFile: object?.isFile,
            range: codingProcessRowRange(progress),
            running: codingProcessRowIsRunning(progress),
            failed: codingProcessRowFailed(progress),
            index: row.index,
            item,
            progress,
        });
    }
    return rows;
}

/** The past-tense label of a detail row. */
export function codingAgentRoundDetailLabel(kind: CodingAgentProcessKind, lang: string): string {
    switch (kind) {
        case "read": return localizeText(lang, "Read file", "已读取文件", "已讀取檔案");
        case "find": return localizeText(lang, "Found files", "已查找文件", "已尋找檔案");
        case "search": return localizeText(lang, "Searched", "已搜索", "已搜尋");
        case "explore": return localizeText(lang, "Explored", "已探索", "已探索");
        case "run": return localizeText(lang, "Executed", "已执行", "已執行");
        case "edit": return localizeText(lang, "Edited file", "已修改文件", "已修改檔案");
        case "write": return localizeText(lang, "Wrote file", "已写入文件", "已寫入檔案");
        case "todo": return localizeText(lang, "Updated todos", "已更新待办", "已更新待辦");
        case "agent": return localizeText(lang, "Delegated task", "已委派任务", "已委派任務");
        case "advisor": return localizeText(lang, "Consulted advisor", "已咨询顾问", "已諮詢顧問");
        default: return localizeText(lang, "Called tool", "已调用工具", "已呼叫工具");
    }
}

/** The head of a search row: 已在 … 中搜索"…". */
export function codingAgentRoundDetailSearchPrefix(lang: string): string {
    return localizeText(lang, "Searched in", "已在", "已在");
}

/** The tail of a search row: 已在 … 中搜索"…". */
export function codingAgentRoundDetailSearchSuffix(lang: string): string {
    return localizeText(lang, "searched", "中搜索", "中搜尋");
}

/**
 * The counts of a round.
 *
 * Files are counted once: three reads of the same file are one file the
 * round looked at. A read without a file name still counts as a call.
 *
 * `thoughtBlocks` is the number of thinking blocks the round actually
 * paints (consecutive rows merge, rows split by a tool call do not). The
 * closing line counts the rows above it, so the caller that knows the
 * boundaries passes the block count; without it the thinking counts as
 * one block — the usual one-phase round.
 */
export function codingAgentRoundCounts(
    round: CodingProcessRound,
    thoughtBlocks?: number,
): CodingProcessRoundCounts {
    const viewed = new Set<string>();
    const modified = new Set<string>();
    let commands = 0;
    let searches = 0;
    let tools = 0;
    for (const row of round.tools) {
        const item = row.item;
        const progress = row.progress !== undefined ? row.progress : parseCodingAgentProgress(item.content || "");
        const kind = codingProcessRowKind(progress, item.content || "");
        const file = progress ? codingProcessRowFile(progress) : "";
        const event = progress ? (progress.event || "").trim().toLowerCase() : "";
        // A git_diff INSPECTS the tree: it keeps the pencil but it changes
        // nothing. The aggregate must not claim the turn modified a file it
        // only looked at.
        if (progress && codingAgentToolNameText(progress) === "Diff") {
            continue;
        }
        // The advisor is a consultation, not a workspace tool: it never adds
        // to “使用 N 个工具”, including its failed row.
        if (progress && codingAgentToolNameText(progress) === "Advisor") {
            continue;
        }
        if (event === "diff_updated") {
            // A diff echo repeats an edit the trail already counted. It
            // names no file of its own when it only carries the running
            // total, so it counts nothing then.
            if (file) modified.add(file);
            continue;
        }
        switch (kind) {
            case "read":
                viewed.add(file || `view-${item.id}`);
                break;
            case "edit":
            case "write":
                modified.add(file || `edit-${item.id}`);
                break;
            case "run":
                commands += 1;
                break;
            case "search":
            case "find":
                searches += 1;
                break;
            default:
                tools += 1;
                break;
        }
    }
    // The closing line counts the 思考过程 blocks above it: one per merged
    // thought, more when a tool call split them. A blank thought is a rule
    // or a banner, not a thought.
    const thoughts = typeof thoughtBlocks === "number"
        ? Math.max(0, thoughtBlocks)
        : (round.thinking.some((row) => !codingThoughtTextIsBlank(row.item.content)) ? 1 : 0);
    return {
        thoughts,
        viewed: viewed.size,
        modified: modified.size,
        commands,
        searches,
        tools,
    };
}

/** "1 time" / "3 times". */
function codingProcessPlural(count: number, one: string, many: string): string {
    return `${count} ${count === 1 ? one : many}`;
}

/**
 * One fragment of the aggregate line, with the icon that names its operation.
 *
 * Each fragment carries the kind of the work it counts (思考→brain,
 * 查看→read, 搜索→search…), so the collapsed line reads as the sequence of
 * operations it did instead of one look-alike mark per line. `kind` is null
 * only when the caller has no signal for the fragment (a host-authored live
 * prefix that matched no activity kind).
 */
export interface CodingProcessRoundSummaryPart {
    kind: CodingAgentProcessKind | null;
    text: string;
}

/**
 * The aggregate line of a round as fragments: what the round did, one part
 * per operation.
 *
 * The wording and the order follow the reference style: "思考 1 次,
 * 查看 3 个文件". The joined texts are exactly what
 * `codingAgentRoundSummaryText` returns.
 */
export function codingAgentRoundSummaryParts(
    counts: CodingProcessRoundCounts,
    lang: string,
    options?: { livePrefix?: string; livePrefixKind?: CodingAgentProcessKind | null },
): CodingProcessRoundSummaryPart[] {
    const parts: CodingProcessRoundSummaryPart[] = [];
    const livePrefix = (options?.livePrefix || "").trim();
    if (livePrefix) parts.push({ kind: options?.livePrefixKind ?? "other", text: livePrefix });
    if (counts.thoughts > 0) {
        parts.push({ kind: "brain", text: localizeText(
            lang,
            `Thought ${codingProcessPlural(counts.thoughts, "time", "times")}`,
            `思考 ${counts.thoughts} 次`,
            `思考 ${counts.thoughts} 次`,
        ) });
    }
    if (counts.viewed > 0) {
        parts.push({ kind: "read", text: localizeText(
            lang,
            `viewed ${codingProcessPlural(counts.viewed, "file", "files")}`,
            `查看 ${counts.viewed} 个文件`,
            `查看 ${counts.viewed} 個檔案`,
        ) });
    }
    if (counts.modified > 0) {
        parts.push({ kind: "edit", text: localizeText(
            lang,
            `modified ${codingProcessPlural(counts.modified, "file", "files")}`,
            `修改 ${counts.modified} 个文件`,
            `修改 ${counts.modified} 個檔案`,
        ) });
    }
    if (counts.commands > 0) {
        parts.push({ kind: "run", text: localizeText(
            lang,
            `ran ${codingProcessPlural(counts.commands, "command", "commands")}`,
            `执行 ${counts.commands} 条命令`,
            `執行 ${counts.commands} 條命令`,
        ) });
    }
    if (counts.searches > 0) {
        parts.push({ kind: "search", text: localizeText(
            lang,
            `searched ${codingProcessPlural(counts.searches, "time", "times")}`,
            `搜索 ${counts.searches} 次`,
            `搜尋 ${counts.searches} 次`,
        ) });
    }
    if (counts.tools > 0) {
        parts.push({ kind: "other", text: localizeText(
            lang,
            `used ${codingProcessPlural(counts.tools, "tool", "tools")}`,
            `使用 ${counts.tools} 个工具`,
            `使用 ${counts.tools} 個工具`,
        ) });
    }
    return parts;
}

/** The one-line text of fragments: what the collapsed line shows. */
export function codingProcessRoundSummaryPartsText(parts: CodingProcessRoundSummaryPart[]): string {
    return parts.map((part) => part.text).join(", ");
}

/**
 * The aggregate line of a round: what the round did, in one line.
 *
 * The wording follows the reference style: "思考 1 次, 查看 3 个文件".
 */
export function codingAgentRoundSummaryText(
    counts: CodingProcessRoundCounts,
    lang: string,
    options?: { livePrefix?: string },
): string {
    return codingProcessRoundSummaryPartsText(codingAgentRoundSummaryParts(counts, lang, options));
}
