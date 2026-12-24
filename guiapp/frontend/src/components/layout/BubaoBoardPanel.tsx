import { memo, useEffect, useMemo, useRef, useState, useSyncExternalStore, type HTMLAttributes, type ReactNode } from "react";
import { AssistantInputIcon } from "../ai/aiAssistantPanelTheme";
import { useDialog } from "../CustomDialog";
import { EventsOn } from "../../../wailsjs/runtime";
import { BubaoFileIcon } from "./bubaoFileIcon";
import { localizeText } from "../../i18n";
import { cutAtRune } from "../../utils/textClip";
import { getPetSkinOption } from "../petSkins";
import { openNewTaskWizard } from "../ai/task-config/openNewTaskWizard";
import {
    bubaoStatusLabel,
    bubaoStatusTone,
    bubaoTaskClock,
    stewardBoardSection,
    stewardBoardTimeLabel,
    stewardFilesForFilter,
    stewardRowIsSettled,
    type BubaoBoardSection,
    type BubaoCatalogTask,
    type BubaoFileFilter,
    type BubaoSavedPet,
} from "./bubaoBoard";
import {
    bubaoScheduleNext,
    bubaoScheduleStatus,
    bubaoScheduleWhen,
    deleteBubaoSchedule,
    getBubaoSchedules,
    pauseBubaoSchedule,
    refreshBubaoSchedules,
    resumeBubaoSchedule,
    subscribeBubaoSchedules,
    type BubaoScheduleRow,
} from "./bubaoSchedules";
import { applyStewardTaskStatus, getStewardTasks, sameStewardPath, stewardPermissionLabel, type StewardFile, type StewardTask } from "./bubaoSteward";
import { windowNoDragRegionProps } from "../../utils/windowDrag";
import { stopWindowControlEvent } from "../ai/aiAssistantControls";
import { bubaoTaskRecords, type BubaoTaskRecord } from "./bubaoTaskCensus";
import { bubaoDeleteScope, deleteBubaoTask, pauseBubaoTask, renameBubaoTask, type BubaoDeleteScope } from "./bubaoTaskActions";
import { BubaoTaskEditDialog } from "./BubaoTaskEditDialog";
import {
    assignBubaoLineTask,
    bubaoLineActive,
    bubaoLineForTask,
    bubaoLineMaterialState,
    bubaoLineProjectsText,
    bubaoLineSplitProjects,
    bubaoLineTaskKey,
    BUBAO_LINES_CHANGED_EVENT,
    createBubaoLine,
    loadBubaoLines,
    notifyBubaoLinesChanged,
    updateBubaoLine,
    type BubaoLineView,
} from "./bubaoLine";

/** 工作线编辑表单的草稿：项目一行一个目录。 */
type LineDraft = { name: string; goal: string; projects: string; brief: string };
const EMPTY_LINE_DRAFT: LineDraft = { name: "", goal: "", projects: "", brief: "" };

/** One card: the task Bubao arranged, plus every row recorded against it.
 * A project path groups its rows (arrange, resume, cancel...); a path-less
 * row (a waiting schedule, a create that needs attention) is its own card. */
interface BoardCard {
    key: string;
    title: string;
    projectPath: string;
    children: StewardTask[];
    /** The row that speaks for the card: a running row IS the task. */
    primary: StewardTask;
    runningCount: number;
    /** The catalog knows this group's real task name. */
    named: boolean;
    /** The assignment this card's pieces belong to. Empty = the card is one
     * task; a broken-down assignment is one card with a row per piece. */
    group?: string;
    latestRecency: number;
    files: StewardFile[];
}

interface Props {
    lang?: string;
    /** Steward rows only — the board is what Bubao arranged, not the whole
     * task list. */
    rows: StewardTask[];
    /** Task catalog, used for a group's real task name. */
    catalog?: BubaoCatalogTask[];
    /** Paths that are executing right now: a task on this list is running. */
    livePaths?: readonly string[];
    savedPet?: BubaoSavedPet;
    /** Open the task behind a row. */
    onActivate: (task: StewardTask) => void;
    /** Drop a path-less row from the board. */
    onRemove: (task: StewardTask) => void;
    /** Hand a running task another requirement. Only running rows offer it:
     * a task that is not running takes a normal command instead. */
    onSupplement?: (task: StewardTask) => void;
    /** Show only this task's line of talk. Clicking the row itself opens
     * the task (and closes the workbench) — this is the way to come back
     * to the conversation without leaving. */
    onFocusThread?: (task: StewardTask) => void;
    /** Window controls (maximize / hide) rendered at the far right end of the
     * board header: that header is promoted into the workbench top strip
     * (grid row 1), so this corner IS the window's top-right corner. macOS
     * hides them by class via 125-host-macos-chrome.css. */
    headerExtra?: ReactNode;
    /** Spread onto the board header element: the top strip is a window drag
     * region (BubaoWorkbench passes windowDragHandleProps + double-click
     * maximize). Absent when the panel renders standalone in tests. */
    headerBarProps?: HTMLAttributes<HTMLElement>;
}

function pathKey(path: string): string {
    return path.trim().replace(/\\/g, "/").replace(/\/+$/, "").toLowerCase();
}

function mergeFiles(children: StewardTask[]): StewardFile[] {
    const out: StewardFile[] = [];
    const seen = new Set<string>();
    for (const child of children) {
        for (const file of child.referenceFiles) {
            const key = (file.path || file.name).trim().toLowerCase();
            if (!key || seen.has(key)) continue;
            seen.add(key);
            out.push(file);
        }
    }
    return out;
}

/** Group rows into cards. A card is a task; its children are the rows
 * recorded against it, newest first. */
function buildCards(rows: readonly StewardTask[], catalog: readonly BubaoCatalogTask[]): BoardCard[] {
    const cards = new Map<string, BoardCard>();
    // The catalog is scanned once: a board row finds its task by path, and a
    // catalog entry without a path can never match one.
    const catalogByPath = new Map<string, BubaoCatalogTask>();
    for (const item of catalog) {
        const path = pathKey(item.project_path || "");
        if (!path || catalogByPath.has(path)) continue;
        catalogByPath.set(path, item);
    }
    const ordered = [...rows].sort((a, b) => b.recency - a.recency);
    for (const row of ordered) {
        const path = row.projectPath.trim();
        // 拆出来的几件归到同一张卡下面：交待是卡名，每件是卡里的一行。
        const group = (row.groupName || "").trim();
        const key = group ? `group:${group.toLowerCase()}` : (path ? pathKey(path) : `row:${row.id}`);
        let card = cards.get(key);
        if (!card) {
            const named = group ? undefined : catalogByPath.get(key);
            const catalogName = (named?.name || "").trim();
            card = {
                key: `row:${row.id}`,
                title: group || catalogName || row.name || row.goal || "",
                named: !!catalogName,
                group: group || undefined,
                projectPath: path,
                children: [],
                primary: row,
                runningCount: 0,
                latestRecency: row.recency,
                files: [],
            };
            cards.set(key, card);
        }
        card.children.push(row);
        if (row.status === "进行中") card.runningCount += 1;
        card.latestRecency = Math.max(card.latestRecency, row.recency);
    }
    for (const card of cards.values()) {
        card.files = mergeFiles(card.children);
        // The oldest row anchors the card, so the group keeps one identity.
        const anchor = card.children.reduce((oldest, child) => (child.recency < oldest.recency ? child : oldest));
        card.key = `row:${anchor.id}`;
        // Without a catalog entry the card borrows the name of the row that
        // stands for the task: a running row IS the task, a waiting row is the
        // next step on it, and a card that only holds finished rows falls back
        // to its newest row.
        card.primary = primaryRow(card);
        if (!card.named && !card.group) {
            card.title = (card.primary.name || card.primary.goal || card.title).trim();
        }
    }
    return [...cards.values()].sort((a, b) => b.latestRecency - a.latestRecency);
}

/** The row that stands for the card. A running row IS the task; a waiting
 * row is the next step on it; a card that only holds finished rows falls back
 * to its newest row. Children arrive newest first. */
function primaryRow(card: BoardCard): StewardTask {
    return card.children.find((child) => child.status === "进行中")
        || card.children.find((child) => !stewardRowIsSettled(child.status))
        || card.children[0];
}

/** A card belongs to the section its loudest child belongs to: a running
 * child first, then something waiting on the operator, then settled. The row
 * rule is the shared one, so the card and its rows can never disagree. */
function cardSection(card: BoardCard): BubaoBoardSection {
    let section: BubaoBoardSection = "settled";
    for (const child of card.children) {
        const childSection = stewardBoardSection(child.status);
        if (childSection === "running") return "running";
        if (childSection === "waiting") section = "waiting";
    }
    return section;
}

/** One tooltip line. A goal can be a path dump of megabytes, and a title
 * attribute that big lands on every row render; 300 runes is the same
 * tooltip budget the coding round-goal line uses. */
const TOOLTIP_LINE_MAX = 300;

function tooltipLine(text: string): string {
    const clean = text.trim();
    if (clean.length <= TOOLTIP_LINE_MAX) return clean;
    return cutAtRune(clean, TOOLTIP_LINE_MAX - 1) + "…";
}

/** The whole task on one row tooltip: the row truncates the name and shows
 * the files only as a count, so hovering tells what was cut off — the full
 * name, the goal the task carries, the file names, and the elsewhere hint
 * for rows that run on another machine/MBot. Native titles render \n. */
function bubaoTaskTitle(task: StewardTask, lang?: string): string {
    const name = tooltipLine(task.name);
    const goal = tooltipLine(task.goal);
    const lines: string[] = [];
    if (name) lines.push(name);
    if (goal && goal !== name) lines.push(goal);
    const files = tooltipLine(task.referenceFiles.map((file) => file.name.trim()).filter(Boolean).join(', '));
    if (files) lines.push(files);
    if (task.place === 'remote' || task.place === 'mbot') {
        lines.push(localizeText(
            lang,
            'This task runs elsewhere; open it from its own machine or MBot.',
            '这个任务在别处执行 —— 请到对应的机器或 MBot 里查看。',
            '這個任務在別處執行 —— 請到對應的機器或 MBot 裡查看。',
        ));
    }
    return lines.join('\n');
}

const Chevron = ({ open }: { open: boolean }) => (
    <svg className="bubao-card__chevron" width="12" height="12" viewBox="0 0 24 24" fill="none"
        stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round"
        aria-hidden="true" focusable="false">
        {open ? <path d="m6 9 6 6 6-6" /> : <path d="m9 6 6 6-6 6" />}
    </svg>
);

/** The live ring the reference puts in front of a running row. */
const RunRing = () => (
    <svg className="bubao-task__run" width="12" height="12" viewBox="0 0 24 24" fill="none"
        stroke="currentColor" strokeWidth="2.4" strokeLinecap="round" aria-hidden="true" focusable="false">
        <path d="M21 12a9 9 0 1 1-6.2-8.55" />
    </svg>
);

/** Board glyphs sit on the same 24-grid / 2px-stroke vocabulary as
 * AssistantInputIcon, so the panel reads as one icon family. */
const boardGlyph = {
    fill: "none",
    stroke: "currentColor",
    strokeWidth: 2,
    strokeLinecap: "round" as const,
    strokeLinejoin: "round" as const,
};

type BoardGlyphProps = { size?: number; className?: string };

const ActivityGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <path {...boardGlyph} d="M22 12h-4l-3 9L9 3l-3 9H2" />
    </svg>
);
const ClockGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle {...boardGlyph} cx="12" cy="12" r="9" />
        <path {...boardGlyph} d="M12 7v5l3.5 2" />
    </svg>
);
const CheckCircleGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle {...boardGlyph} cx="12" cy="12" r="9" />
        <path {...boardGlyph} d="m8.4 12.2 2.4 2.4 4.8-4.8" />
    </svg>
);
const XCircleGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle {...boardGlyph} cx="12" cy="12" r="9" />
        <path {...boardGlyph} d="m9.6 9.6 4.8 4.8M14.4 9.6l-4.8 4.8" />
    </svg>
);
const PauseCircleGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle {...boardGlyph} cx="12" cy="12" r="9" />
        <path {...boardGlyph} d="M10.2 9.5v5M13.8 9.5v5" />
    </svg>
);
const AlertTriangleGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <path {...boardGlyph} d="M10.29 3.86 1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0Z" />
        <path {...boardGlyph} d="M12 9v4" />
        <path {...boardGlyph} d="M12 17h.01" />
    </svg>
);
const ListGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <path {...boardGlyph} d="M9 6h12M9 12h12M9 18h12" />
        <path {...boardGlyph} d="M4 6h.01M4 12h.01M4 18h.01" />
    </svg>
);
const AlarmClockGlyph = ({ size = 13, className }: BoardGlyphProps) => (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
        <circle {...boardGlyph} cx="12" cy="13" r="7.5" />
        <path {...boardGlyph} d="M12 9.5V13l2.5 1.5" />
        <path {...boardGlyph} d="M5 3.5 3 5.5M19 3.5l2 2" />
    </svg>
);

/** The lead glyph in front of a row: the status reads by shape as well as
 * tone, before the pill at the row's right edge gets scanned. A running row
 * keeps its spinning ring; every other tone gets a quiet status icon. */
function StatusLead({ tone }: { tone: string }) {
    if (tone === "running") return <RunRing />;
    return (
        <span className="bubao-task__lead" data-tone={tone} aria-hidden="true">
            {tone === "attention" ? <AlertTriangleGlyph size={12} />
                : tone === "cancelled" ? <XCircleGlyph size={12} />
                : tone === "paused" ? <PauseCircleGlyph size={12} />
                : tone === "done" || tone === "settle" ? <CheckCircleGlyph size={12} />
                : <ClockGlyph size={12} />}
        </span>
    );
}

/** The section a card belongs to decides its head glyph, so a folded card
 * still announces its state (live pulse / waiting clock / finished check). */
function cardGlyph(section: BubaoBoardSection) {
    if (section === "running") return <ActivityGlyph />;
    if (section === "waiting") return <ClockGlyph />;
    return <CheckCircleGlyph />;
}

/** 分区标题前的那枚小图标：形状先于文字说出这一段装的是什么。 */
function sectionGlyph(key: BubaoBoardSection | "records" | "scheduled") {
    if (key === "running") return <ActivityGlyph />;
    if (key === "waiting") return <ClockGlyph />;
    if (key === "settled") return <CheckCircleGlyph />;
    if (key === "records") return <ListGlyph />;
    return <AlarmClockGlyph />;
}

const NO_CATALOG: BubaoCatalogTask[] = [];

/** 记录里的一件就是一个任务：点它就打开那个任务。
 *
 * 记录不是一张纸 —— 每一行背后都有一个真实的任务目录。 */
function recordTask(record: BubaoTaskRecord): StewardTask {
    return {
        id: `catalog:${record.projectPath || record.name}`,
        name: record.name,
        goal: '',
        status: record.status,
        recency: record.recency,
        hostAuthored: false,
        referenceFiles: [],
        projectPath: record.projectPath,
    };
}

function BubaoBoardPanelImpl({
    lang,
    rows,
    catalog = NO_CATALOG,
    livePaths,
    savedPet,
    onActivate,
    onRemove,
    onSupplement,
    onFocusThread,
    headerExtra,
    headerBarProps,
}: Props) {
    const [searchOpen, setSearchOpen] = useState(false);
    const [query, setQuery] = useState("");
    /** Explicit expand/collapse choices. A card without an entry follows the
     * default: a running card is open, a settled one is closed. */
    const [expanded, setExpanded] = useState<Record<string, boolean>>({});
    const [endedOpen, setEndedOpen] = useState<Record<string, boolean>>({});
    const [fileFilter, setFileFilter] = useState<Record<string, BubaoFileFilter>>({});
    const [recordFilter, setRecordFilter] = useState<"all" | "attention" | "running" | "done">("all");
    const [scheduleBusyId, setScheduleBusyId] = useState("");
    /** 任务记录行：正在改名的行（行内输入框）、正在做动作的行。 */
    const [recordRenamePath, setRecordRenamePath] = useState("");
    const [recordRenameValue, setRecordRenameValue] = useState("");
    /** 正在做动作的行：一行一把锁，别让两个动作挤同一行。 */
    const [recordBusyPaths, setRecordBusyPaths] = useState<string[]>([]);
    /** 连点保护（真锁）：同一行的一个动作没做完，第二个点击不排队。 */
    const recordBusyRef = useRef<Set<string>>(new Set());
    /** 这一轮改名已经提交过：Enter 之后输入框再失焦一次也不能存第二遍。 */
    const recordRenameSavedRef = useRef("");
    /** 取消标记：Esc 取消改名之后，输入框失焦不能再当成一次保存。 */
    const recordRenameCancelRef = useRef(false);
    /** 正在编辑信息的那一行：路径 + 名字。空＝没在编辑。 */
    const [recordEditPath, setRecordEditPath] = useState("");
    const [recordEditName, setRecordEditName] = useState("");
    /** 工作线（P1-2）：板面按工作线分层；资料与简报只在宿主侧持久。 */
    const [lines, setLines] = useState<BubaoLineView[]>([]);
    const [lineEditingId, setLineEditingId] = useState("");
    const [lineDraft, setLineDraft] = useState<LineDraft>(EMPTY_LINE_DRAFT);
    const [lineSaving, setLineSaving] = useState(false);
    const [lineError, setLineError] = useState("");
    const [materialsOpen, setMaterialsOpen] = useState<Record<string, boolean>>({});
    const [collapsedLines, setCollapsedLines] = useState<Record<string, boolean>>({});
    const [expandedBriefs, setExpandedBriefs] = useState<Record<string, boolean>>({});
    const dialog = useDialog();

    // 工作线从宿主读取：挂载时取一次，任务板有变化或宿主通知时再取。
    useEffect(() => {
        let alive = true;
        const refresh = () => {
            void loadBubaoLines().then((next) => {
                if (alive) setLines(next);
            });
        };
        refresh();
        if (typeof window !== "undefined") {
            window.addEventListener(BUBAO_LINES_CHANGED_EVENT, refresh);
        }
        return () => {
            alive = false;
            if (typeof window !== "undefined") {
                window.removeEventListener(BUBAO_LINES_CHANGED_EVENT, refresh);
            }
        };
    }, [rows]);

    // 定时任务是调度器的只读视图：打开面板先取一次快照，之后靠
    // scheduled-tasks-changed 跟住别处（工作台创建、设置面板、agent 工具）
    // 的变化。退订用 EventsOn 自己的返回值 —— EventsOff(事件名) 会把
    // App 角标等别的订阅者一起摘掉。
    const schedules = useSyncExternalStore(subscribeBubaoSchedules, getBubaoSchedules, getBubaoSchedules);
    const searchInputRef = useRef<HTMLInputElement>(null);

    useEffect(() => {
        void refreshBubaoSchedules();
        return EventsOn("scheduled-tasks-changed", () => {
            void refreshBubaoSchedules();
        });
    }, []);

    const cards = useMemo(() => buildCards(rows, catalog), [rows, catalog]);
    // The whole task record: every task in the catalog, not only the ones
    // Bubao arranged herself. The cards above are her own view; this is the
    // list the operator asks for when they ask "what tasks do I have".
    const records = useMemo(() => bubaoTaskRecords(catalog, livePaths), [catalog, livePaths]);
    const needle = query.trim().toLowerCase();
    const visibleSchedules = useMemo(() => {
        if (!needle) return schedules;
        return schedules.filter((row) => (
            row.name.toLowerCase().includes(needle)
            || row.action.toLowerCase().includes(needle)
        ));
    }, [schedules, needle]);
    const visible = useMemo(() => {
        if (!needle) return cards;
        return cards.filter((card) => (
            card.title.toLowerCase().includes(needle)
            || card.children.some((child) => (
                child.name.toLowerCase().includes(needle)
                || child.goal.toLowerCase().includes(needle)
                || child.referenceFiles.some((file) => file.name.toLowerCase().includes(needle))
            ))
        ));
    }, [cards, needle]);

    const activeLines = useMemo(() => bubaoLineActive(lines), [lines]);

    /** 一张卡属于哪条工作线：卡里任一行落在该工作线的已挂任务里。 */
    const cardLine = (card: BoardCard): BubaoLineView | undefined => {
        for (const child of card.children) {
            const line = bubaoLineForTask(activeLines, child.projectPath);
            if (line) return line;
        }
        return undefined;
    };

    const visibleLineCards = useMemo(() => {
        const byLine = new Map<string, BoardCard[]>();
        const unassigned: BoardCard[] = [];
        for (const card of visible) {
            const line = cardLine(card);
            if (line?.id) {
                const list = byLine.get(line.id) || [];
                list.push(card);
                byLine.set(line.id, list);
            } else {
                unassigned.push(card);
            }
        }
        const layers = activeLines
            .filter((line) => {
                if (byLine.has(line.id || "")) return true;
                if (!needle) return true;
                return (line.name || "").toLowerCase().includes(needle)
                    || (line.goal || "").toLowerCase().includes(needle)
                    || (line.brief || "").toLowerCase().includes(needle);
            })
            .map((line) => ({ line, cards: byLine.get(line.id || "") || [] }));
        return { layers, unassigned };
    }, [visible, activeLines, needle]);

    const visibleRecords = useMemo(() => {
        if (!needle) return records;
        return records.filter((record) => (
            record.name.toLowerCase().includes(needle)
            || record.projectPath.toLowerCase().includes(needle)
        ));
    }, [records, needle]);

    const recordFilterMeta = useMemo(() => {
        let attention = 0;
        let running = 0;
        let done = 0;
        for (const record of visibleRecords) {
            const tone = bubaoStatusTone(record.status);
            if (tone === "attention") attention += 1;
            else if (tone === "running") running += 1;
            else if (tone === "done") done += 1;
        }
        const nonEmptyBuckets = (attention > 0 ? 1 : 0) + (running > 0 ? 1 : 0) + (done > 0 ? 1 : 0);
        const showFilters = visibleRecords.length >= 4 && nonEmptyBuckets >= 2;
        const effectiveFilter = recordFilter === "all"
            || (recordFilter === "attention" && attention > 0)
            || (recordFilter === "running" && running > 0)
            || (recordFilter === "done" && done > 0)
            ? recordFilter
            : "all";
        const shown = effectiveFilter === "all"
            ? visibleRecords
            : visibleRecords.filter((record) => bubaoStatusTone(record.status) === effectiveFilter);
        return { attention, running, done, showFilters, effectiveFilter, shown };
    }, [visibleRecords, recordFilter]);

    const sections = useMemo(() => {
        const groups: Record<BubaoBoardSection, BoardCard[]> = { running: [], waiting: [], settled: [] };
        for (const card of visibleLineCards.unassigned) groups[cardSection(card)].push(card);
        return groups;
    }, [visibleLineCards]);

    /** 可挂到工作线下的任务（按目录去重）：手动改挂时能选不该线的任务。 */
    const attachableRows = useMemo(() => {
        const seen = new Set<string>();
        const out: Array<{ path: string; name: string; lineId: string; lineName: string }> = [];
        for (const row of rows) {
            const path = (row.projectPath || "").trim();
            const key = bubaoLineTaskKey(path);
            if (!key || seen.has(key)) continue;
            seen.add(key);
            const line = bubaoLineForTask(activeLines, path);
            out.push({
                path,
                name: (row.name || row.goal || path).trim(),
                lineId: line?.id || "",
                lineName: line?.name || "",
            });
        }
        return out;
    }, [rows, activeLines]);

    const isOpen = (card: BoardCard): boolean => {
        const choice = expanded[card.key];
        if (typeof choice === "boolean") return choice;
        return cardSection(card) === "running";
    };

    const toggleCard = (card: BoardCard) => {
        const next = !isOpen(card);
        setExpanded((prev) => ({ ...prev, [card.key]: next }));
    };

    const runningWord = bubaoStatusLabel("进行中", lang);
    const filesWord = localizeText(lang, "Materials", "资料", "資料");
    const allWord = localizeText(lang, "All", "全部", "全部");
    const imageWord = localizeText(lang, "Images", "图片", "圖片");
    const docWord = localizeText(lang, "Documents", "文档", "文檔");

    /** 任务记录行的三个动作都落在真实的任务目录上。
     *
     * 没有落点的记录（只有名字，没有目录）动不了：三个动作都要一个目录。 */
    async function runRecordAction(record: BubaoTaskRecord, action: "pause" | "delete") {
        const path = record.projectPath;
        if (!path) return;
        try {
            if (action === "pause") {
                const outcome = await pauseBubaoTask(path);
                if (!outcome.stopped) {
                    // 停不掉就不写「已暂停」：行上的状态词得是真的。
                    await dialog.showAlert(
                        localizeText(
                            lang,
                            `Could not pause "${record.name}": ${outcome.reason}`,
                            `没能暂停「${record.name}」：${outcome.reason}`,
                            `沒能暫停「${record.name}」：${outcome.reason}`,
                        ),
                        localizeText(lang, "Could not pause", "没能暂停", "沒能暫停"),
                    );
                    return;
                }
                syncStewardRows(path, "已暂停", "running");
                return;
            }
            await deleteBubaoTask(path);
            syncStewardRows(path, "已取消", "open");
        } catch {
            // 后端是权威：没做成时，行上的状态词还是它说的那句。
        }
    }

    /** 打开这一行的信息编辑。改的是这件活本身：名字、说明、目录、模型。 */
    function openRecordEdit(record: BubaoTaskRecord) {
        if (!record.projectPath) return;
        setRecordEditPath(record.projectPath);
        setRecordEditName(record.name);
    }

    /** 拿住一行的锁，跑完再放：确认框开着的时候这一行不许再点。 */
    async function withRecordLock(path: string, run: () => Promise<void>) {
        if (!path || recordBusyRef.current.has(path)) return;
        markRecordBusy(path);
        try {
            await run();
        } finally {
            clearRecordBusy(path);
        }
    }

    function markRecordBusy(path: string) {
        recordBusyRef.current.add(path);
        setRecordBusyPaths([...recordBusyRef.current]);
    }

    function clearRecordBusy(path: string) {
        recordBusyRef.current.delete(path);
        setRecordBusyPaths([...recordBusyRef.current]);
    }

    /** 板面自己的那一行也得跟着翻：用户自己停掉或删掉的那件事，watcher 已经
     * 不再盯着它，不会替布宝汇报 —— 板面不能还写着「进行中」。
     *
     * 只翻「这一件」：暂停只动正在跑的那一行；删除把这一路上还没落地的行
     * 一起作废（那一件事的目录都没了）。已经落地的行是历史 —— 翻它等于
     * 改写过去发生的事。 */
    function syncStewardRows(path: string, status: string, scope: "running" | "open") {
        for (const row of getStewardTasks()) {
            if (!sameStewardPath(row.projectPath, path)) continue;
            if (stewardRowIsSettled(row.status)) continue;
            if (scope === "running" && row.status !== "进行中") continue;
            applyStewardTaskStatus(row.id, status);
        }
    }

    /** 删除确认框的文案：按这一行真的会删到什么说话。
     *
     * 托管任务目录是整目录删的，里面的产出物一起没；别的目录只摘清单上的
     * 这一条记录和本地会话 —— 说成「产出物一起没」就是把没发生的事说给
     * 用户听。标题也跟着变：只从清单里摘掉的那一件不叫「删除」。 */
    function deleteConfirmCopy(record: BubaoTaskRecord, scope: BubaoDeleteScope): { title: string; message: string } {
        if (scope === "remote") {
            return {
                title: localizeText(lang, "Delete task", "删除任务", "刪除任務"),
                message: localizeText(
                    lang,
                    `Delete the task "${record.name}"? The local task folder and everything in it go; what is on the remote machine stays.`,
                    `删除任务「${record.name}」？本地这一份任务目录和里面的东西一起删掉；远端机器上的产出物不动。`,
                    `刪除任務「${record.name}」？本地這一份任務目錄和裡面的東西一起刪掉；遠端機器上的產出物不動。`,
                ),
            };
        }
        if (scope === "external") {
            return {
                title: localizeText(lang, "Remove from the task list", "从任务清单移除", "從任務清單移除"),
                message: localizeText(
                    lang,
                    `Remove "${record.name}" from the task list? The local chat history for it goes with it. The task folder itself stays.`,
                    `把「${record.name}」从任务清单里移除？本地会话记录也一起清掉；任务目录不动。`,
                    `把「${record.name}」從任務清單裡移除？本地會話記錄也一起清掉；任務目錄不動。`,
                ),
            };
        }
        return {
            title: localizeText(lang, "Delete task", "删除任务", "刪除任務"),
            message: localizeText(
                lang,
                `Delete the task "${record.name}"? Its task folder and everything in it are deleted for good — the output files go with it.`,
                `删除任务「${record.name}」？任务目录和里面的产出物一起没了，撤不回来。`,
                `刪除任務「${record.name}」？任務目錄和裡面的產出物一起沒了，撤不回來。`,
            ),
        };
    }

    /** 删除任务：先问一句。问之前先把这一行锁上 —— 确认框开着的时候再点
     * 别的删除按钮，后一个框会把前一个顶掉，用户点确认删掉的却是另一件。 */
    async function removeRecord(record: BubaoTaskRecord) {
        const path = record.projectPath;
        if (!path) return;
        await withRecordLock(path, async () => {
            const scope = await bubaoDeleteScope(path, record.tags);
            const copy = deleteConfirmCopy(record, scope);
            const confirmed = await dialog.showConfirm(
                copy.message,
                copy.title,
                { confirmVariant: "danger" },
            );
            if (!confirmed) return;
            await runRecordAction(record, "delete");
        });
    }

    /** 行内改名：Enter / 失焦保存，Esc 取消。空名＝恢复自动名。
     *
     * 这一步不占动作锁：改名走的是行内输入框，用户点「删除」时失焦会先存
     * 一次名 —— 那时行上的按钮必须还能点。 */
    async function saveRecordRename(record: BubaoTaskRecord) {
        if (recordRenameCancelRef.current) {
            recordRenameCancelRef.current = false;
            return;
        }
        const path = record.projectPath;
        if (!path) return;
        // 这一轮已经存过（Enter 之后输入框又失焦一次）：不再存第二遍。
        if (recordRenameSavedRef.current === path) return;
        recordRenameSavedRef.current = path;
        setRecordRenamePath("");
        setRecordRenameValue("");
        const next = recordRenameValue.trim();
        try {
            await renameBubaoTask(path, next);
        } catch {
            // 没改成：行上还写着原来的名字（后端说了算）。
        }
    }

    function cancelRecordRename() {
        recordRenameCancelRef.current = true;
        setRecordRenamePath("");
        setRecordRenameValue("");
    }

    /** 记录段的一行：任务名、状态、最后一次动静，外加三个动作。 */
    const renderRecord = (record: BubaoTaskRecord) => {
        const tone = bubaoStatusTone(record.status);
        const timeLabel = stewardBoardTimeLabel(record.recency, lang);
        const path = record.projectPath;
        // 三个动作都要一个真实的任务目录：只有名字的记录动不了。
        const actionable = !!path;
        const renaming = actionable && recordRenamePath === path;
        const busy = actionable && recordBusyPaths.includes(path);
        return (
            <li key={record.projectPath || record.name + '#' + record.recency} className="bubao-task-row" data-status={record.status}>
                {renaming ? (
                    <input
                        className="bubao-record__rename"
                        data-testid="bubao-record-rename-input"
                        autoFocus
                        value={recordRenameValue}
                        aria-label={localizeText(lang, "Task name", "任务名字", "任務名稱")}
                        onChange={(event) => setRecordRenameValue(event.target.value)}
                        onBlur={() => { void saveRecordRename(record); }}
                        onKeyDown={(event) => {
                            if (event.nativeEvent.isComposing) return;
                            if (event.key === "Enter") {
                                event.preventDefault();
                                void saveRecordRename(record);
                                return;
                            }
                            if (event.key === "Escape") {
                                event.preventDefault();
                                event.stopPropagation();
                                cancelRecordRename();
                            }
                        }}
                    />
                ) : (
                    <button
                        type="button"
                        className="bubao-task bubao-task--record"
                        data-testid="bubao-record"
                        data-status={record.status}
                        data-project-path={record.projectPath}
                        title={record.name}
                        onClick={() => onActivate(recordTask(record))}
                    >
                        <span className="bubao-record__top">
                            <StatusLead tone={tone} />
                            <span className="bubao-task__name">{record.name}</span>
                        </span>
                        <span className="bubao-record__meta">
                            <span className="bubao-task__status" data-tone={tone}>{bubaoStatusLabel(record.status, lang)}</span>
                            {timeLabel && <span className="bubao-task__ago">{timeLabel}</span>}
                        </span>
                    </button>
                )}
                {actionable && !renaming && (
                    <span className="bubao-record__actions">
                        <button
                            type="button"
                            className="bubao-record__btn"
                            data-testid="bubao-record-edit"
                            aria-label={localizeText(lang, `Edit information about "${record.name}"`, `编辑「${record.name}」的信息`, `編輯「${record.name}」的資訊`)}
                            title={localizeText(
                                lang,
                                "Edit name, description, directory and model",
                                "改名字、说明、目录和模型",
                                "改名字、說明、目錄和模型",
                            )}
                            disabled={busy}
                            onClick={() => { void withRecordLock(record.projectPath, async () => { openRecordEdit(record); }); }}
                        >
                            <AssistantInputIcon name="layers" size={12} />
                        </button>
                        <button
                            type="button"
                            className="bubao-record__btn"
                            data-testid="bubao-record-rename"
                            aria-label={localizeText(lang, `Rename "${record.name}"`, `重命名「${record.name}」`, `重新命名「${record.name}」`)}
                            title={localizeText(lang, "Rename", "重命名", "重新命名")}
                            disabled={busy}
                            onClick={() => {
                                recordRenameCancelRef.current = false;
                                recordRenameSavedRef.current = "";
                                setRecordRenamePath(path);
                                setRecordRenameValue(record.name);
                            }}
                        >
                            <AssistantInputIcon name="edit" size={12} />
                        </button>
                        {record.status === "进行中" && (
                            <button
                                type="button"
                                className="bubao-record__btn"
                                data-testid="bubao-record-pause"
                                aria-label={localizeText(lang, `Pause "${record.name}"`, `暂停「${record.name}」`, `暫停「${record.name}」`)}
                                title={localizeText(
                                    lang,
                                    "Pause this round. The task and its files stay.",
                                    "暂停这一轮：任务和产出物都留着",
                                    "暫停這一輪：任務和產出物都留著",
                                )}
                                disabled={busy}
                                onClick={() => { void withRecordLock(record.projectPath, () => runRecordAction(record, "pause")); }}
                            >
                                <AssistantInputIcon name="pause" size={12} />
                            </button>
                        )}
                        <button
                            type="button"
                            className="bubao-record__btn bubao-record__btn--danger"
                            data-testid="bubao-record-delete"
                            aria-label={localizeText(lang, `Delete "${record.name}"`, `删除「${record.name}」`, `刪除「${record.name}」`)}
                            title={localizeText(lang, "Delete", "删除", "刪除")}
                            disabled={busy}
                            onClick={() => { void removeRecord(record); }}
                        >
                            <AssistantInputIcon name="trash" size={12} />
                        </button>
                    </span>
                )}
            </li>
        );
    };

    const renderRow = (task: StewardTask) => {
        const tone = bubaoStatusTone(task.status);
        const timeLabel = stewardBoardTimeLabel(task.recency, lang);
        // 云端行点击就能开（activateCloudTask），不算是「别处」；tooltip 的
        // 「在别处执行」提示由 bubaoTaskTitle 只给 remote/mbot 的行加。
        const title = bubaoTaskTitle(task, lang);
        const permissionLabel = stewardPermissionLabel(task.permission, lang);
        return (
            <li key={task.id} className="bubao-task-row" data-status={task.status}>
                <button
                    type="button"
                    className="bubao-task"
                    title={title}
                    data-testid="bubao-task"
                    data-id={task.id}
                    data-goal={task.goal}
                    data-status={task.status}
                    data-place={task.place || "local"}
                    data-recency={String(task.recency)}
                    data-files={task.referenceFiles.map((file) => file.name).join(",")}
                    data-project-path={task.projectPath}
                    data-host-authored={String(task.hostAuthored)}
                    data-hour={task.hour == null ? undefined : String(task.hour)}
                    data-minute={task.minute == null ? undefined : String(task.minute)}
                    onClick={() => onActivate(task)}
                >
                    <StatusLead tone={tone} />
                    <span className="bubao-task__name">{task.name}</span>
                    {task.referenceFiles.length > 0 && (
                        <span
                            className="bubao-task__files"
                            title={task.referenceFiles.map((file) => file.name).join(", ")}
                        >
                            <AssistantInputIcon name="paperclip" size={11} />
                            {task.referenceFiles.length}
                        </span>
                    )}
                    {task.hour != null && (
                        <span className="bubao-task__time">{bubaoTaskClock(task.hour, task.minute)}</span>
                    )}
                    {task.deliverable && (
                        <span className="bubao-task__product" data-testid="bubao-task-product">
                            {task.deliverable}
                        </span>
                    )}
                    {(task.model || task.modelFellBack) && (
                        <span
                            className="bubao-task__model"
                            data-testid="bubao-task-model"
                            data-fell-back={task.modelFellBack === true ? "true" : undefined}
                            title={localizeText(
                                lang,
                                task.modelFellBack === true
                                    ? `Fell back to ${task.model || "the default"} (${task.providerRequested || "your pick"} was unavailable${task.modelFellBackReason ? `: ${task.modelFellBackReason}` : ""})`
                                    : `Ran on ${task.model}`,
                                task.modelFellBack === true
                                    ? `已回落到 ${task.model || "默认模型"}（${task.providerRequested || "你挑的那个"} 当时不可用${task.modelFellBackReason ? `：${task.modelFellBackReason}` : ""}）`
                                    : `跑在 ${task.model} 上`,
                                task.modelFellBack === true
                                    ? `已回落到 ${task.model || "預設模型"}（${task.providerRequested || "你挑的那個"} 當時不可用${task.modelFellBackReason ? `：${task.modelFellBackReason}` : ""}）`
                                    : `跑在 ${task.model} 上`,
                            )}
                        >
                            <span className="bubao-task__model-name">{task.model}</span>
                            {task.modelFellBack === true && (
                                <span className="bubao-task__model-flag" data-testid="bubao-task-model-fallback">
                                    {localizeText(lang, "fell back", "已回落", "已回落")}
                                </span>
                            )}
                        </span>
                    )}
                    {permissionLabel && (
                        <span
                            className="bubao-task__permission"
                            data-testid="bubao-task-permission"
                            data-mode={task.permission?.enforced === false ? "remote" : (task.permission?.mode || "")}
                            title={localizeText(
                                lang,
                                "The authorization tier this task runs with",
                                "这件任务实际生效的授权档位",
                                "這件任務實際生效的授權檔位",
                            )}
                        >
                            {permissionLabel}
                        </span>
                    )}
                    <span className="bubao-task__status" data-tone={tone}>{bubaoStatusLabel(task.status, lang)}</span>
                    {timeLabel && <span className="bubao-task__ago">{timeLabel}</span>}
                </button>
                {onFocusThread && task.projectPath && (
                    <button
                        type="button"
                        className="bubao-task__delete"
                        data-testid="bubao-task-thread"
                        aria-label={localizeText(lang, `Show only "${task.name}"`, `只看「${task.name}」这一条线`, `只看「${task.name}」這一條線`)}
                        title={localizeText(
                            lang,
                            "Show only this task's line of talk",
                            "只看这件活的那条线",
                            "只看這件活的那條線",
                        )}
                        onClick={() => onFocusThread(task)}
                    >
                        <AssistantInputIcon name="messagePlus" size={12} />
                    </button>
                )}
                {task.status === "进行中" && onSupplement && (
                    <button
                        type="button"
                        className="bubao-task__delete"
                        data-testid="bubao-task-supplement"
                        aria-label={localizeText(lang, `Add a requirement to "${task.name}"`, `给「${task.name}」补充要求`, `給「${task.name}」補充要求`)}
                        title={localizeText(
                            lang,
                            "Add a requirement while it keeps running",
                            "它还在跑，先给它补充一句",
                            "它還在跑，先給它補充一句",
                        )}
                        onClick={() => onSupplement(task)}
                    >
                        <AssistantInputIcon name="plus" size={12} />
                    </button>
                )}
                {!task.projectPath && (
                    <button
                        type="button"
                        className="bubao-task__delete"
                        data-testid="bubao-task-delete"
                        aria-label={localizeText(lang, `Remove "${task.name}"`, `删除「${task.name}」`, `刪除「${task.name}」`)}
                        title={localizeText(lang, "Remove from the board", "从板移除", "從板移除")}
                        onClick={() => onRemove(task)}
                    >
                        <svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M6 6l12 12M18 6L6 18" /></svg>
                    </button>
                )}
            </li>
        );
    };

    /** 定时任务行的动作。互斥锁只拦连点：一次点击要么整行走完要么报错，
     * 行的真实状态以 refresh 回来的快照为准。 */
    async function toggleSchedule(row: BubaoScheduleRow) {
        if (scheduleBusyId) return;
        setScheduleBusyId(row.id);
        try {
            if (row.status === "paused") await resumeBubaoSchedule(row.id);
            else await pauseBubaoSchedule(row.id);
        } catch {
            // refreshBubaoSchedules shows the scheduler's own truth.
        } finally {
            setScheduleBusyId("");
        }
    }

    async function removeSchedule(row: BubaoScheduleRow) {
        if (scheduleBusyId) return;
        // 删除结束的是一条还会再执行的排期，问一句再动手。
        const confirmed = await dialog.showConfirm(
            localizeText(
                lang,
                `Delete the scheduled task "${row.name || row.action}"? It stops firing.`,
                `删除定时任务「${row.name || row.action}」？之后它不再执行。`,
                `刪除定時任務「${row.name || row.action}」？之後它不再執行。`,
            ),
            localizeText(lang, "Delete scheduled task", "删除定时任务", "刪除定時任務"),
            { confirmVariant: "danger" },
        );
        if (!confirmed) return;
        setScheduleBusyId(row.id);
        try {
            await deleteBubaoSchedule(row.id);
        } catch {
            // refreshBubaoSchedules shows the scheduler's own truth.
        } finally {
            setScheduleBusyId("");
        }
    }

    const renderSchedule = (row: BubaoScheduleRow) => {
        const status = bubaoScheduleStatus(row);
        const tone = bubaoStatusTone(status);
        const paused = row.status === "paused";
        const busy = scheduleBusyId === row.id;
        const next = bubaoScheduleNext(row, lang);
        const when = bubaoScheduleWhen(row, lang);
        const name = row.name || row.action;
        // 整条排期放在行级 tooltip：名字和频率在窄板上都会省略，动作平时
        // 根本不显示 —— 悬停就给全。三个 span 不再各带 title，免得局部
        // tooltip 盖住这份完整信息；暂停/删除按钮的 title 是子元素的，
        // 仍然各自优先。
        const info: string[] = [];
        if (name) info.push(tooltipLine(name));
        if (row.action && row.action !== name) info.push(tooltipLine(row.action));
        info.push(tooltipLine(when));
        if (next) info.push(tooltipLine(next));
        return (
            <li
                key={row.id}
                className="bubao-sched"
                data-testid="bubao-schedule"
                title={info.join('\n')}
                data-id={row.id}
                data-status={status}
                data-raw-status={row.status}
                data-when={when}
                data-next={next || undefined}
                data-busy={busy ? "true" : undefined}
            >
                <StatusLead tone={tone} />
                <span className="bubao-sched__name">{name}</span>
                <span className="bubao-sched__when">{when}</span>
                {next ? <span className="bubao-sched__next">{next}</span> : null}
                <span className="bubao-task__status" data-tone={tone}>{bubaoStatusLabel(status, lang)}</span>
                <span className="bubao-sched__actions">
                    <button
                        type="button"
                        className="bubao-sched__btn"
                        data-testid="bubao-schedule-pause"
                        aria-label={localizeText(lang, paused ? `Resume "${name}"` : `Pause "${name}"`, paused ? `恢复「${name}」` : `暂停「${name}」`, paused ? `恢復「${name}」` : `暫停「${name}」`)}
                        title={localizeText(lang, paused ? "Resume" : "Pause", paused ? "恢复" : "暂停", paused ? "恢復" : "暫停")}
                        disabled={busy}
                        onClick={() => void toggleSchedule(row)}
                    >
                        <AssistantInputIcon name={paused ? "play" : "pause"} size={12} />
                    </button>
                    <button
                        type="button"
                        className="bubao-sched__btn bubao-sched__btn--danger"
                        data-testid="bubao-schedule-delete"
                        aria-label={localizeText(lang, `Delete "${name}"`, `删除「${name}」`, `刪除「${name}」`)}
                        title={localizeText(lang, "Delete", "删除", "刪除")}
                        disabled={busy}
                        onClick={() => void removeSchedule(row)}
                    >
                        <AssistantInputIcon name="trash" size={12} />
                    </button>
                </span>
            </li>
        );
    };

    const renderCard = (card: BoardCard) => {
        const open = isOpen(card);
        const section = cardSection(card);
        const timeLabel = stewardBoardTimeLabel(card.latestRecency, lang);
        const settled = card.children.filter((child) => stewardRowIsSettled(child.status));
        const active = card.children.filter((child) => !stewardRowIsSettled(child.status));
        // A card whose every row finished has no live list of its own — its rows
        // ARE the card. The 已结束 group would only repeat the section the card
        // already sits in, so that card lists its rows directly.
        const settledCard = active.length === 0;
        const listed = settledCard ? card.children : active;
        const newest = card.children[0];
        // The card stands for the task, so it describes itself with the goal
        // that row carried; a follow-up row does not rename the task.
        const summary = (card.primary?.goal || newest?.goal || "").trim();
        const endedOpenForCard = endedOpen[card.key] === true;
        const filter = fileFilter[card.key] ?? "all";
        const shownFiles = stewardFilesForFilter(card.files, filter);
        return (
            <article
                key={card.key}
                className="bubao-card"
                data-testid="bubao-card"
                data-open={open ? "true" : "false"}
                data-running={String(card.runningCount)}
                data-section={section}
            >
                <button
                    type="button"
                    className="bubao-card__head"
                    data-testid="bubao-card-head"
                    aria-expanded={open}
                    title={[
                        tooltipLine(card.title),
                        summary && summary !== card.title ? tooltipLine(summary) : "",
                    ].filter(Boolean).join("\n")}
                    onClick={() => toggleCard(card)}
                >
                    <span className="bubao-card__glyph" data-section={section} aria-hidden="true">
                        {cardGlyph(section)}
                    </span>
                    <span className="bubao-card__title">
                        <span className="bubao-card__name">{card.title}</span>
                        <span className="bubao-card__count">· {card.children.length}</span>
                    </span>
                    <Chevron open={open} />
                    <span className="bubao-card__meta">
                        {card.runningCount > 0 && (
                            <span className="bubao-card__running">
                                <span className="bubao-card__dot" aria-hidden="true" />
                                {card.runningCount} {runningWord}
                            </span>
                        )}
                        {timeLabel && <span className="bubao-card__time">{timeLabel}</span>}
                    </span>
                </button>
                <div className="bubao-card__body" data-open={open ? "true" : "false"}>
                    {summary && <p className="bubao-card__summary">{summary}</p>}
                    {listed.length > 0 && (
                        <ul className="bubao-card__rows">
                            {listed.map((child) => renderRow(child))}
                        </ul>
                    )}
                    {card.files.length > 0 && (
                        <div className="bubao-card__files">
                            <div className="bubao-card__files-head">
                                <span className="bubao-card__files-title">{filesWord}</span>
                                <span className="bubao-card__files-filter" role="group">
                                    {(["all", "image", "document"] as BubaoFileFilter[]).map((kind) => (
                                        <button
                                            key={kind}
                                            type="button"
                                            className="bubao-card__filter"
                                            data-testid="bubao-file-filter"
                                            data-kind={kind}
                                            aria-pressed={filter === kind}
                                            onClick={() => setFileFilter((prev) => ({ ...prev, [card.key]: kind }))}
                                        >
                                            {kind === "all" ? allWord : kind === "image" ? imageWord : docWord}
                                        </button>
                                    ))}
                                </span>
                            </div>
                            {shownFiles.length > 0 ? (
                                <ul className="bubao-card__file-list">
                                    {shownFiles.map((file) => (
                                        <li key={(file.path || file.name) + file.name} className="bubao-card__file" data-testid="bubao-card-file">
                                            <BubaoFileIcon file={file} />
                                            <span className="bubao-card__file-name">{file.name}</span>
                                            <span className="bubao-card__file-kind">
                                                {file.kind === "image" ? imageWord : docWord}
                                            </span>
                                        </li>
                                    ))}
                                </ul>
                            ) : (
                                <p className="bubao-card__files-empty">
                                    {localizeText(lang, "No file in this filter", "这个筛选下没有文件", "這個篩選下沒有檔案")}
                                </p>
                            )}
                        </div>
                    )}
                    {!settledCard && settled.length > 0 && (
                        <div className="bubao-card__ended">
                            <button
                                type="button"
                                className="bubao-card__ended-head"
                                data-testid="bubao-card-ended"
                                aria-expanded={endedOpenForCard}
                                onClick={() => setEndedOpen((prev) => ({ ...prev, [card.key]: !endedOpenForCard }))}
                            >
                                <span>
                                    {localizeText(lang, "Finished", "已结束", "已結束")} · {settled.length}
                                </span>
                                <Chevron open={endedOpenForCard} />
                            </button>
                            <ul className="bubao-card__rows" data-open={endedOpenForCard ? "true" : "false"}>
                                {settled.map((child) => renderRow(child))}
                            </ul>
                        </div>
                    )}
                </div>
            </article>
        );
    };

    function openNewLine() {
        setLineEditingId("new");
        setLineDraft(EMPTY_LINE_DRAFT);
        setLineError("");
    }

    function openEditLine(line: BubaoLineView) {
        if (!line.id) return;
        setLineEditingId(line.id);
        setLineDraft({
            name: line.name || "",
            goal: line.goal || "",
            projects: bubaoLineProjectsText(line),
            brief: line.brief || "",
        });
        setLineError("");
    }

    async function saveLine() {
        if (lineSaving) return;
        const name = lineDraft.name.trim();
        if (!name) {
            setLineError(localizeText(lang, "A work line needs a name", "工作线需要一个名字", "工作線需要一個名字"));
            return;
        }
        setLineSaving(true);
        setLineError("");
        try {
            const projects = bubaoLineSplitProjects(lineDraft.projects);
            const goal = lineDraft.goal.trim();
            const brief = lineDraft.brief.trim();
            if (lineEditingId === "new") {
                const created = await createBubaoLine({ name, goal, projects, brief });
                if (created?.id) {
                    setLines((prev) => [created, ...prev.filter((line) => line.id !== created.id)]);
                }
            } else {
                const current = activeLines.find((line) => line.id === lineEditingId);
                const result = await updateBubaoLine({
                    id: lineEditingId,
                    name,
                    goal,
                    projects,
                    brief,
                    expected_brief_rev: current?.brief_rev ?? 0,
                });
                if (result.conflict) {
                    // 简报已被别处更新：载入最新内容让用户确认后再保存，不强行覆盖。
                    const latest = result.latest;
                    if (latest?.id) {
                        setLines((prev) => prev.map((line) => (line.id === latest.id ? latest : line)));
                        setLineDraft({
                            name: latest.name || "",
                            goal: latest.goal || "",
                            projects: bubaoLineProjectsText(latest),
                            brief: latest.brief || "",
                        });
                    }
                    setLineError(localizeText(
                        lang,
                        "The brief was changed elsewhere; the latest content is loaded. Review it and save again.",
                        "简报已被别处修改，已载入最新内容，请确认后再保存",
                        "簡報已被別處修改，已載入最新內容，請確認後再儲存",
                    ));
                    return;
                }
                if (result.line?.id) {
                    const next = result.line;
                    setLines((prev) => prev.map((line) => (line.id === next.id ? next : line)));
                }
            }
            setLineEditingId("");
            notifyBubaoLinesChanged();
        } catch (err) {
            setLineError(String((err as Error)?.message || err || ""));
        } finally {
            setLineSaving(false);
        }
    }

    async function attachTaskToLine(line: BubaoLineView, taskPath: string) {
        if (!line.id || !taskPath) return;
        try {
            await assignBubaoLineTask({ line_id: line.id, task_path: taskPath });
            notifyBubaoLinesChanged();
        } catch (err) {
            void dialog.showAlert(
                String((err as Error)?.message || err || ""),
                localizeText(lang, "Could not attach task", "没能挂上任务", "沒能掛上任務"),
            );
        }
    }

    const renderLineEditor = () => {
        if (!lineEditingId) return null;
        const editing = lineEditingId !== "new";
        return (
            <div
                className="bubao-line__editor"
                data-testid="bubao-line-editor"
                data-editing={lineEditingId}
                onKeyDown={(event) => {
                    if (event.key === "Escape" && !lineSaving) {
                        event.preventDefault();
                        event.stopPropagation();
                        setLineEditingId("");
                        setLineError("");
                        return;
                    }
                    if ((event.ctrlKey || event.metaKey) && event.key === "Enter" && !lineSaving && !event.nativeEvent.isComposing) {
                        event.preventDefault();
                        void saveLine();
                    }
                }}
            >
                <input
                    className="bubao-line__input"
                    data-testid="bubao-line-input-name"
                    aria-label={localizeText(lang, "Work line name", "工作线名字", "工作線名稱")}
                    placeholder={localizeText(lang, "Work line name", "工作线名字", "工作線名稱")}
                    value={lineDraft.name}
                    disabled={lineSaving}
                    onChange={(event) => setLineDraft((prev) => ({ ...prev, name: event.target.value }))}
                />
                <input
                    className="bubao-line__input"
                    data-testid="bubao-line-input-goal"
                    aria-label={localizeText(lang, "Goal", "目标", "目標")}
                    placeholder={localizeText(lang, "Goal (one sentence)", "这件事要达成什么", "這件事要達成什麼")}
                    value={lineDraft.goal}
                    disabled={lineSaving}
                    onChange={(event) => setLineDraft((prev) => ({ ...prev, goal: event.target.value }))}
                />
                <textarea
                    className="bubao-line__input"
                    data-testid="bubao-line-input-projects"
                    aria-label={localizeText(lang, "Projects (one directory per line)", "关联项目（每行一个目录）", "關聯專案（每行一個目錄）")}
                    placeholder={localizeText(lang, "Projects, one directory per line", "关联项目目录，每行一个", "關聯專案目錄，每行一個")}
                    rows={2}
                    value={lineDraft.projects}
                    disabled={lineSaving}
                    onChange={(event) => setLineDraft((prev) => ({ ...prev, projects: event.target.value }))}
                />
                <textarea
                    className="bubao-line__input"
                    data-testid="bubao-line-input-brief"
                    aria-label={localizeText(lang, "Brief (up to 800 characters)", "简报（最多 800 字）", "簡報（最多 800 字）")}
                    placeholder={localizeText(lang, "Brief for new tasks (up to 800 characters)", "给新任务的简报口径（最多 800 字）", "給新任務的簡報口徑（最多 800 字）")}
                    rows={3}
                    maxLength={800}
                    value={lineDraft.brief}
                    disabled={lineSaving}
                    onChange={(event) => setLineDraft((prev) => ({ ...prev, brief: event.target.value }))}
                />
                {lineError && (
                    <p className="bubao-line__error" role="alert" data-testid="bubao-line-error">{lineError}</p>
                )}
                <div className="bubao-line__actions">
                    <button
                        type="button"
                        className="bubao-line__cancel"
                        data-testid="bubao-line-cancel"
                        disabled={lineSaving}
                        onClick={() => {
                            setLineEditingId("");
                            setLineError("");
                        }}
                    >
                        {localizeText(lang, "Cancel", "取消", "取消")}
                    </button>
                    <button
                        type="button"
                        className="bubao-line__save"
                        data-testid="bubao-line-save"
                        disabled={lineSaving}
                        onClick={() => { void saveLine(); }}
                    >
                        {lineSaving
                            ? localizeText(lang, "Saving...", "保存中…", "儲存中…")
                            : editing
                                ? localizeText(lang, "Save work line", "保存工作线", "儲存工作線")
                                : localizeText(lang, "Create work line", "新建工作线", "新建工作線")}
                    </button>
                </div>
            </div>
        );
    };

    const renderLineLayers = () => {
        if (!lineEditingId && activeLines.length === 0) return null;
        return (
            <section className="bubao-board__section bubao-lines" data-testid="bubao-lines">
                <h3 className="bubao-board__section-title">
                    <span className="bubao-board__section-icon" data-section="lines" aria-hidden="true">
                        <AssistantInputIcon name="layers" size={13} />
                    </span>
                    {localizeText(lang, "Work lines", "工作线", "工作線")}
                    <span className="bubao-board__section-count">{' · '}{activeLines.length}</span>
                    <button
                        type="button"
                        className="bubao-line__new"
                        data-testid="bubao-line-new"
                        title={localizeText(lang, "New work line", "新建工作线", "新建工作線")}
                        aria-label={localizeText(lang, "New work line", "新建工作线", "新建工作線")}
                        onClick={openNewLine}
                    >
                        <AssistantInputIcon name="plus" size={12} />
                    </button>
                </h3>
                {renderLineEditor()}
                {visibleLineCards.layers.map(({ line, cards: lineCards }) => {
                    const lineId = line.id || "";
                    const materials = line.materials || [];
                    const open = materialsOpen[lineId] === true;
                    const collapsed = collapsedLines[lineId] === true;
                    const briefExpanded = expandedBriefs[lineId] === true;
                    const attached = attachableRows.filter((item) => item.lineId !== lineId);
                    return (
                        <article
                            key={lineId}
                            className="bubao-line"
                            data-testid="bubao-line"
                            data-line-id={lineId}
                            data-task-count={String(line.task_count || 0)}
                            data-collapsed={collapsed ? "true" : undefined}
                            data-section={lineCards.length > 0 ? cardSection(lineCards[0]) : "empty"}
                        >
                            <div className="bubao-line__head">
                                <button
                                    type="button"
                                    className="bubao-line__toggle"
                                    data-testid="bubao-line-toggle"
                                    aria-expanded={!collapsed}
                                    aria-label={collapsed
                                        ? localizeText(lang, `Expand ${line.name}`, `展开${line.name}`, `展開${line.name}`)
                                        : localizeText(lang, `Collapse ${line.name}`, `收起${line.name}`, `收起${line.name}`)}
                                    onClick={() => setCollapsedLines((prev) => ({ ...prev, [lineId]: !collapsed }))}
                                >
                                    <Chevron open={!collapsed} />
                                </button>
                                <span className="bubao-line__title">
                                    <span className="bubao-line__name" data-testid="bubao-line-name">{line.name}</span>
                                    {(line.goal || "").trim() && (
                                        <span className="bubao-line__goal" data-testid="bubao-line-goal">{line.goal}</span>
                                    )}
                                </span>
                                <button
                                    type="button"
                                    className="bubao-line__btn"
                                    data-testid="bubao-line-edit"
                                    aria-label={localizeText(lang, "Edit work line", "编辑工作线", "編輯工作線")}
                                    title={localizeText(lang, "Edit name, goal, projects and brief", "改名字、目标、关联项目和简报", "改名字、目標、關聯專案和簡報")}
                                    onClick={() => openEditLine(line)}
                                >
                                    <AssistantInputIcon name="edit" size={12} />
                                </button>
                                <button
                                    type="button"
                                    className="bubao-line__btn bubao-line__materials-btn"
                                    data-testid="bubao-line-materials-toggle"
                                    aria-expanded={open}
                                    title={localizeText(lang, "Materials", "资料", "資料")}
                                    onClick={() => setMaterialsOpen((prev) => ({ ...prev, [lineId]: !open }))}
                                >
                                    <AssistantInputIcon name="paperclip" size={11} />
                                    <span>{localizeText(lang, "Materials", "资料", "資料")} · {materials.length}</span>
                                </button>
                            </div>
                            {!collapsed && (
                                <>
                                    {(line.brief || "").trim() && (
                                        <button
                                            type="button"
                                            className={`bubao-line__brief${briefExpanded ? " bubao-line__brief--expanded" : ""}`}
                                            data-testid="bubao-line-brief"
                                            aria-expanded={briefExpanded}
                                            title={briefExpanded
                                                ? localizeText(lang, "Click to collapse brief", "点击收起简报", "點擊收起簡報")
                                                : localizeText(lang, "Click to expand brief", "点击展开完整简报", "點擊展開完整簡報")}
                                            onClick={() => setExpandedBriefs((prev) => ({ ...prev, [lineId]: !briefExpanded }))}
                                        >
                                            {line.brief}
                                        </button>
                                    )}
                                    {open && (
                                        <div className="bubao-line__materials" data-testid="bubao-line-materials">
                                            {materials.length === 0 ? (
                                                <p className="bubao-line__empty" data-testid="bubao-line-materials-empty">
                                                    {localizeText(lang, "No materials indexed yet", "还没有登记资料", "還沒有登記資料")}
                                                </p>
                                            ) : (
                                                <ul className="bubao-line__material-list">
                                                    {materials.map((material) => {
                                                        const state = bubaoLineMaterialState(material, lang);
                                                        const missing = material.exists === false;
                                                        return (
                                                            <li
                                                                key={(material.path || material.file_name || "") + (material.task_path || "")}
                                                                className="bubao-line__material"
                                                                data-testid="bubao-line-material"
                                                                data-exists={missing ? "false" : "true"}
                                                                title={material.path || material.file_name}
                                                            >
                                                                <span className="bubao-line__material-name">{material.file_name || material.path}</span>
                                                                {state && (
                                                                    <span
                                                                        className="bubao-line__material-state"
                                                                        data-testid="bubao-line-material-state"
                                                                        data-invalid={missing ? "true" : undefined}
                                                                    >
                                                                        {state}
                                                                    </span>
                                                                )}
                                                            </li>
                                                        );
                                                    })}
                                                </ul>
                                            )}
                                        </div>
                                    )}
                                    {attached.length > 0 && (
                                        <select
                                            className="bubao-line__attach"
                                            data-testid="bubao-line-attach-select"
                                            aria-label={localizeText(lang, "Attach a task to this work line", "把任务挂到这条工作线", "把任務掛到這條工作線")}
                                            value=""
                                            onChange={(event) => {
                                                const path = event.target.value;
                                                if (path) void attachTaskToLine(line, path);
                                            }}
                                        >
                                            <option value="">
                                                {localizeText(lang, "Attach a task…", "挂上任务…", "掛上任務…")}
                                            </option>
                                            {attached.map((item) => (
                                                <option key={item.path} value={item.path}>
                                                    {item.name}
                                                    {item.lineName
                                                        ? localizeText(lang, ` (currently: ${item.lineName})`, `（当前：${item.lineName}）`, `（目前：${item.lineName}）`)
                                                        : ""}
                                                </option>
                                            ))}
                                        </select>
                                    )}
                                    <div className="bubao-line__cards">
                                        {lineCards.map((card) => renderCard(card))}
                                    </div>
                                    {lineCards.length === 0 && (
                                        <p className="bubao-line__empty" data-testid="bubao-line-empty">
                                            {localizeText(lang, "No tasks on this work line yet", "这条工作线下还没有任务", "這條工作線下還沒有任務")}
                                        </p>
                                    )}
                                </>
                            )}
                        </article>
                    );
                })}
            </section>
        );
    };

    const renderSection = (key: BubaoBoardSection, label: string) => {
        const list = sections[key];
        if (list.length === 0) return null;
        return (
            <section className="bubao-board__section" data-section={key}>
                <h3 className="bubao-board__section-title">
                    <span className="bubao-board__section-icon" data-section={key} aria-hidden="true">
                        {sectionGlyph(key)}
                    </span>
                    {label}
                    <span className="bubao-board__section-count">{' · '}{list.length}</span>
                </h3>
                {list.map((card) => renderCard(card))}
            </section>
        );
    };

    const runningTitle = localizeText(lang, "Running", "进行中", "進行中");
    const waitingTitle = localizeText(lang, "Waiting", "待处理", "待處理");
    const settledTitle = localizeText(lang, "Finished", "已结束", "已結束");
    const scheduleTitle = localizeText(lang, "Scheduled", "定时任务", "定時任務");
    const boardTitle = localizeText(lang, "Tasks", "任务", "任務");
    const recordTitle = localizeText(lang, "Task record", "任务记录", "任務記錄");
    const searchLabel = localizeText(lang, "Search tasks", "搜索任务", "搜尋任務");

    return (
        <>
        <aside className="bubao-board" data-testid="bubao-board">
            {/* 头部提升进工作台顶部条（grid row 1）：条本身就是窗口拖动区，
                工具按钮与窗口控制都要退出拖动、拦下双击。 */}
            <header className="bubao-board__bar" {...headerBarProps}>
                <h2>{boardTitle}</h2>
                <div className="bubao-board__tools">
                    <button
                        type="button"
                        className="bubao-board__tool"
                        data-testid="bubao-board-line-new"
                        aria-label={localizeText(lang, "New work line", "新建工作线", "新建工作線")}
                        title={localizeText(lang, "New work line", "新建工作线", "新建工作線")}
                        {...windowNoDragRegionProps()}
                        onDoubleClick={stopWindowControlEvent}
                        onClick={openNewLine}
                    >
                        <AssistantInputIcon name="layers" size={14} />
                    </button>
                    <button
                        type="button"
                        className="bubao-board__tool"
                        data-testid="bubao-board-search"
                        aria-pressed={searchOpen}
                        aria-label={searchLabel}
                        title={searchLabel}
                        {...windowNoDragRegionProps()}
                        onDoubleClick={stopWindowControlEvent}
                        onClick={() => {
                            setSearchOpen((prev) => {
                                if (prev) setQuery("");
                                return !prev;
                            });
                        }}
                    >
                        <AssistantInputIcon name="search" size={14} />
                    </button>
                    <button
                        type="button"
                        className="bubao-board__tool"
                        data-testid="bubao-board-new"
                        aria-label={localizeText(lang, "New task", "新建任务", "新建任務")}
                        title={localizeText(lang, "New task", "新建任务", "新建任務")}
                        {...windowNoDragRegionProps()}
                        onDoubleClick={stopWindowControlEvent}
                        onClick={() => openNewTaskWizard()}
                    >
                        <AssistantInputIcon name="plus" size={14} />
                    </button>
                </div>
                {headerExtra}
            </header>
            <div className="bubao-board__body">
            {searchOpen && (
                <div className="bubao-board__search-wrap">
                    <input
                        ref={searchInputRef}
                        className="bubao-board__search"
                        data-testid="bubao-board-search-input"
                        aria-label={searchLabel}
                        placeholder={searchLabel}
                        autoFocus
                        value={query}
                        onChange={(event) => setQuery(event.target.value)}
                        onKeyDown={(event) => {
                            if (event.key !== "Escape") return;
                            event.preventDefault();
                            event.stopPropagation();
                            if (query) {
                                setQuery("");
                            } else {
                                setSearchOpen(false);
                            }
                        }}
                    />
                    {query && (
                        <button
                            type="button"
                            className="bubao-board__search-clear"
                            data-testid="bubao-board-search-clear"
                            aria-label={localizeText(lang, "Clear search", "清空搜索", "清空搜尋")}
                            title={localizeText(lang, "Clear search", "清空搜索", "清空搜尋")}
                            onClick={() => {
                                setQuery("");
                                searchInputRef.current?.focus();
                            }}
                        >
                            &times;
                        </button>
                    )}
                </div>
            )}
            {renderLineLayers()}
            {rows.length === 0 ? (
                query.trim() ? (
                    visibleRecords.length === 0 && visibleSchedules.length === 0 ? (
                        <p className="bubao-board__empty" data-testid="bubao-board-no-match">
                            {localizeText(lang, "No task matches", "没有匹配的任务", "沒有符合的任務")}
                        </p>
                    ) : null
                ) : (
                    <div className={`bubao-board__idle${visibleRecords.length > 0 || visibleSchedules.length > 0 ? " bubao-board__idle--compact" : ""}`}>
                        <img className="bubao-board__pet" src={getPetSkinOption(savedPet?.skin).image} alt="" />
                        <div className="bubao-board__idle-text">
                            <p className="bubao-board__empty">{localizeText(lang, "Tasks I am stewarding show up here", "交给我的任务会出现在这里", "交給我的任務會出現在這裡")}</p>
                            <button type="button" className="bubao-board__new" data-testid="bubao-new-task" onClick={() => openNewTaskWizard()}>
                                <svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true" focusable="false"><path d="M12 5v14M5 12h14" /></svg>
                                <span>{localizeText(lang, "New task", "新建任务", "新建任務")}</span>
                            </button>
                        </div>
                    </div>
                )
            ) : visible.length === 0 && visibleRecords.length === 0 && visibleSchedules.length === 0 ? (
                <p className="bubao-board__empty" data-testid="bubao-board-no-match">
                    {localizeText(lang, "No task matches", "没有匹配的任务", "沒有符合的任務")}
                </p>
            ) : (
                <>
                    {renderSection("running", runningTitle)}
                    {renderSection("waiting", waitingTitle)}
                    {renderSection("settled", settledTitle)}
                </>
            )}
            {visibleRecords.length > 0 && (
                <section className="bubao-board__section" data-section="records" data-testid="bubao-records-section">
                    <div className="bubao-board__records-head">
                        <h3 className="bubao-board__section-title">
                            <span className="bubao-board__section-icon" data-section="records" aria-hidden="true">
                                {sectionGlyph("records")}
                            </span>
                            {recordTitle}
                            <span className="bubao-board__section-count">{' · '}{visibleRecords.length}</span>
                        </h3>
                        {recordFilterMeta.showFilters && (
                            <div className="bubao-record-filters" data-testid="bubao-record-filters" role="group" aria-label={localizeText(lang, "Filter task records", "筛选任务记录", "篩選任務記錄")}>
                                <button
                                    type="button"
                                    className="bubao-record-filter"
                                    data-testid="bubao-record-filter-all"
                                    aria-pressed={recordFilterMeta.effectiveFilter === "all"}
                                    onClick={() => setRecordFilter("all")}
                                >
                                    {localizeText(lang, "All", "全部", "全部")}
                                </button>
                                {recordFilterMeta.attention > 0 && (
                                    <button
                                        type="button"
                                        className="bubao-record-filter"
                                        data-tone="attention"
                                        data-testid="bubao-record-filter-attention"
                                        aria-pressed={recordFilterMeta.effectiveFilter === "attention"}
                                        onClick={() => setRecordFilter("attention")}
                                    >
                                        {localizeText(lang, "Attention", "需处理", "需處理")}
                                        <span className="bubao-record-filter__count">{recordFilterMeta.attention}</span>
                                    </button>
                                )}
                                {recordFilterMeta.running > 0 && (
                                    <button
                                        type="button"
                                        className="bubao-record-filter"
                                        data-tone="running"
                                        data-testid="bubao-record-filter-running"
                                        aria-pressed={recordFilterMeta.effectiveFilter === "running"}
                                        onClick={() => setRecordFilter("running")}
                                    >
                                        {localizeText(lang, "Running", "进行中", "進行中")}
                                        <span className="bubao-record-filter__count">{recordFilterMeta.running}</span>
                                    </button>
                                )}
                                {recordFilterMeta.done > 0 && (
                                    <button
                                        type="button"
                                        className="bubao-record-filter"
                                        data-tone="done"
                                        data-testid="bubao-record-filter-done"
                                        aria-pressed={recordFilterMeta.effectiveFilter === "done"}
                                        onClick={() => setRecordFilter("done")}
                                    >
                                        {localizeText(lang, "Done", "已完成", "已完成")}
                                        <span className="bubao-record-filter__count">{recordFilterMeta.done}</span>
                                    </button>
                                )}
                            </div>
                        )}
                    </div>
                    <ul className="bubao-board__record-list">
                        {recordFilterMeta.shown.map((record) => renderRecord(record))}
                    </ul>
                </section>
            )}
            {visibleSchedules.length > 0 && (
                <section className="bubao-board__section" data-section="scheduled" data-testid="bubao-schedule-section">
                    <h3 className="bubao-board__section-title">
                        <span className="bubao-board__section-icon" data-section="scheduled" aria-hidden="true">
                            {sectionGlyph("scheduled")}
                        </span>
                        {scheduleTitle}
                        <span className="bubao-board__section-count">{' · '}{visibleSchedules.length}</span>
                    </h3>
                    <ul className="bubao-board__sched-list">
                        {visibleSchedules.map((row) => renderSchedule(row))}
                    </ul>
                </section>
            )}
            </div>
        </aside>
        {recordEditPath && (
            <BubaoTaskEditDialog
                projectPath={recordEditPath}
                taskName={recordEditName}
                lang={lang}
                onClose={() => {
                    setRecordEditPath("");
                    setRecordEditName("");
                }}
                onFailed={(reason) => {
                    // 没做成就把后端的原话给用户看：布宝不能把「没改成」
                    // 说成「改好了」。
                    if (!reason) return;
                    void dialog.showAlert(
                        reason,
                        localizeText(lang, "Could not save", "没能改", "沒能改"),
                    );
                }}
            />
        )}
        </>
    );
}

export const BubaoBoardPanel = memo(BubaoBoardPanelImpl);
