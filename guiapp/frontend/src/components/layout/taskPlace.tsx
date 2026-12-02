import { useSyncExternalStore, type FocusEvent, type KeyboardEvent, type MouseEvent } from 'react';
import { localizeText } from '../../i18n';

/** Where a task lives. Cloud workspace rows stay local; only cloud agents are cloud. */
export type TaskPlace = 'local' | 'cloud';

export type CloudAgentListItem = {
    id: string;
    name: string;
    kind: string;
    status: string;
    updatedAt: string;
    /** Newest Hub turn: finished, cancelled, interrupted, or running. Absent means never run. */
    lastTurnStatus?: string;
    /** Request id of that turn. Absent when the hub did not name one. */
    lastTurnRequestId?: string;
    /** 实例实际部署的私有 maclawsrv 节点 id；空 = 官方云端服务。 */
    srvNodeId?: string;
};

const ANCIENT = Date.parse('2000-01-01T00:00:00Z');

/** Epoch milliseconds, or 0 when the value is missing or a zero time. */
export function taskPlaceStamp(value: unknown): number {
    const parsed = typeof value === 'number' ? value : Date.parse(String(value || ''));
    if (!Number.isFinite(parsed) || parsed < ANCIENT) return 0;
    return parsed;
}

export type CloudTaskPlaceSnapshot = {
    /** Hub 已为这个账号开通云端任务。没开通时新建任务的位置里不出现云端。 */
    enabled: boolean;
    /** 任务栏当前停在云端页签。新建任务的位置默认跟着它。 */
    selected: boolean;
};

let cloudTaskPlace: CloudTaskPlaceSnapshot = { enabled: false, selected: false };
const cloudTaskPlaceListeners = new Set<() => void>();

function sameCloudTaskPlace(a: CloudTaskPlaceSnapshot, b: CloudTaskPlaceSnapshot): boolean {
    return a.enabled === b.enabled && a.selected === b.selected;
}

function notifyCloudTaskPlace() {
    cloudTaskPlaceListeners.forEach(listener => listener());
}

/** Sidebar publishes this after the Hub list and when the 云端 tab changes. */
export function publishCloudTaskPlace(next: CloudTaskPlaceSnapshot) {
    if (sameCloudTaskPlace(cloudTaskPlace, next)) return;
    cloudTaskPlace = { enabled: next.enabled === true, selected: next.selected === true };
    notifyCloudTaskPlace();
}

export function cloudTaskPlaceSnapshot(): CloudTaskPlaceSnapshot {
    return cloudTaskPlace;
}

export function useCloudTaskPlace(): CloudTaskPlaceSnapshot {
    return useSyncExternalStore(
        (listener: () => void) => {
            cloudTaskPlaceListeners.add(listener);
            return () => cloudTaskPlaceListeners.delete(listener);
        },
        () => cloudTaskPlace,
        () => cloudTaskPlace,
    );
}

/** Test isolation. Production starts disabled until the sidebar publishes the Hub list. */
export function resetCloudTaskPlaceForTests() {
    if (!cloudTaskPlace.enabled && !cloudTaskPlace.selected) return;
    cloudTaskPlace = { enabled: false, selected: false };
    notifyCloudTaskPlace();
}

/** Last observed turn. Absent means the list status is still the authority. */
const turnListeners = new Set<() => void>();
type CloudTurnNote = {
    running: boolean;
    requestId: string;
    /** List request id already on screen when this running episode began.
     * undefined: this desktop had not read a list row yet.
     * '': the list row had no request id. A non-empty id is a turn the
     * list has since left only when a later row names a different one. */
    seenListRequestId?: string;
};
let turnNotes = new Map<string, CloudTurnNote>();
/** Newest list request id cloudTurnRunning has already applied, per instance. */
let listHeads = new Map<string, string>();
/** Request ids the list has already resolved. A late token for that id must
 * not start the spinner again. Random ids are not ordered, so a new note
 * cannot tell an old turn from a send that is still ahead of the list. */
let retiredTurnIds = new Map<string, Set<string>>();
let turnVersion = 0;

function retireTurnRequest(key: string, requestId: string) {
    const id = requestId.trim();
    if (!key || !id) return;
    const existing = retiredTurnIds.get(key);
    if (existing) {
        existing.add(id);
        return;
    }
    retiredTurnIds.set(key, new Set([id]));
}

function turnRequestRetired(key: string, requestId: string): boolean {
    const id = requestId.trim();
    return id !== '' && (retiredTurnIds.get(key)?.has(id) ?? false);
}

function notifyTurns() {
    turnVersion += 1;
    turnListeners.forEach(listener => listener());
}

/** The settled outcome this desktop WITNESSED for an instance's newest turn
 * (response frame → completed, stop → cancelled), persisted to localStorage
 * so a finished task keeps the ✓ the local rows show even against a hub that
 * does not yet send last_turn_status — across restarts. Pure fallback: the
 * hub word wins whenever its row can name the turn itself. */
type CloudTurnOutcome = { kind: 'completed' | 'cancelled'; requestId: string; at: number };
const TURN_OUTCOMES_KEY = 'maclaw.cloud-turn-outcomes.v1';
const TURN_OUTCOMES_CAP = 300;
let turnOutcomes = loadTurnOutcomes();

function loadTurnOutcomes(): Map<string, CloudTurnOutcome> {
    const map = new Map<string, CloudTurnOutcome>();
    if (typeof localStorage === 'undefined') return map;
    try {
        const raw = localStorage.getItem(TURN_OUTCOMES_KEY);
        if (!raw) return map;
        const rows = JSON.parse(raw) as Record<string, unknown>;
        if (!rows || typeof rows !== 'object') return map;
        for (const [id, row] of Object.entries(rows)) {
            if (!row || typeof row !== 'object') continue;
            const entry = row as Record<string, unknown>;
            const kind = entry.kind === 'cancelled' ? 'cancelled' : entry.kind === 'completed' ? 'completed' : '';
            const at = typeof entry.at === 'number' && entry.at > 0 ? entry.at : 0;
            if (!kind || !at) continue;
            map.set(id, { kind, requestId: typeof entry.requestId === 'string' ? entry.requestId : '', at });
        }
    } catch {
        // Corrupt state stays empty; the hub word (or a fresh witness) refills it.
    }
    return map;
}

/** Test hook: re-read the persisted outcomes the way an app restart would. */
export function reloadCloudTurnOutcomesForTests(): void {
    turnOutcomes = loadTurnOutcomes();
}

function persistTurnOutcomes(): void {
    if (typeof localStorage === 'undefined') return;
    try {
        while (turnOutcomes.size > TURN_OUTCOMES_CAP) {
            let oldest = '';
            let oldestAt = Number.POSITIVE_INFINITY;
            for (const [id, row] of turnOutcomes) {
                if (row.at < oldestAt) {
                    oldestAt = row.at;
                    oldest = id;
                }
            }
            if (!oldest) break;
            turnOutcomes.delete(oldest);
        }
        const rows: Record<string, CloudTurnOutcome> = {};
        for (const [id, row] of turnOutcomes) rows[id] = row;
        localStorage.setItem(TURN_OUTCOMES_KEY, JSON.stringify(rows));
    } catch {
        // Quota or privacy mode: the in-memory map still carries this session.
    }
}

function rememberTurnOutcome(key: string, kind: 'completed' | 'cancelled', requestId: string): void {
    turnOutcomes.set(key, { kind, requestId, at: Date.now() });
    persistTurnOutcomes();
}

/**
 * Record whether this instance's turn is in flight.
 * requestId names the turn. The same running flag and the same id do not notify.
 * Omit requestId to keep the id already stored, including when a note closes
 * that turn. Pass '' when this observation is a new turn that has no id yet,
 * so it does not inherit the previous turn. A later call that names the turn
 * replaces that empty id.
 * A running episode remembers the list request id already applied. Repeating
 * the same running id does not refresh that memory: a poll in between would
 * otherwise hide the move. A request id the list has already resolved is
 * not started again.
 * outcome names how a watched turn ENDED (completed / cancelled); it is
 * persisted at the running→settled edge of a turn this note had running, so
 * the rows can keep the finished glyph without a hub that reports turn
 * status. Reopening an already-settled task records nothing.
 */
export function noteCloudTurn(id: string, running: boolean, requestId?: string, outcome?: 'completed' | 'cancelled'): void {
    const key = id.trim();
    if (!key) return;
    const prev = turnNotes.get(key);
    let request = '';
    if (requestId === undefined) {
        if (prev && (prev.running === running || !running)) request = prev.requestId;
    } else {
        request = requestId.trim();
    }
    if (running && turnRequestRetired(key, request)) return;
    if (prev && prev.running === running && prev.requestId === request) return;
    if (!running && outcome && prev?.running) rememberTurnOutcome(key, outcome, request);
    const next = new Map(turnNotes);
    const noted: CloudTurnNote = { running, requestId: request };
    if (running) noted.seenListRequestId = listHeads.has(key) ? listHeads.get(key) : undefined;
    next.set(key, noted);
    turnNotes = next;
    notifyTurns();
}

/** The list itself says a turn is in flight, ignoring any local note.
 * Stopped, provisioning, and a failed start outrank the turn row: Stop
 * cancels turns after it marks the instance, and a lost cancel leaves the
 * newest turn as "running". A settled newest turn also outranks the instance
 * row, so a status that is still "running" after finish does not spin.
 * An idle row whose newest turn is "running" is in flight — the instance
 * status write can fail while the turn row is real. */
export function cloudListTurnRunning(listStatus: string, lastTurn = ''): boolean {
    if (listStatus === 'stopped' || listStatus === 'provisioning' || listStatus === 'provision_failed') return false;
    if (lastTurn === 'finished' || lastTurn === 'cancelled' || lastTurn === 'interrupted') return false;
    return listStatus === 'running' || lastTurn === 'running';
}

function cloudTurnSettled(lastTurn: string): boolean {
    return lastTurn === 'finished' || lastTurn === 'cancelled' || lastTurn === 'interrupted';
}

/** In-flight when this desktop has seen the turn. With no local note, use
 * cloudListTurnRunning. A note names its turn by request id when it has one.
 * The same id plus a settled hub turn drops a "running" note: the desktop
 * missed the end event, and the hub has this turn's outcome. That id, a
 * settled list id, and the id the list head moves off of are resolved:
 * a later note does not start them. A running note
 * also remembers which list request id was already on screen. When the
 * newest turn is settled and is neither that id nor the note's id, the list
 * has moved past the turn this desktop was watching, so the note is dropped.
 * An empty remembered id is not a turn the list has left: the row had no
 * request id yet, and the next id may still be the previous turn. A note
 * that does not have an id yet stays in flight the same way. A "not running"
 * note suppresses only its own turn, and is dropped once that snapshot
 * settles or the list names a later turn. A note with no request id on
 * either side keeps the older rule: false suppresses while the snapshot
 * still says a turn is running. The delete does not notify; the boolean
 * this call returns is what the next call returns. */
export function cloudTurnRunning(id: string, listStatus: string, lastTurn = '', listRequestId = ''): boolean {
    const key = id.trim();
    const listId = listRequestId.trim();
    if (key) {
        const previousHead = listHeads.get(key);
        // A different request id on the list means the previous one is no
        // longer the newest turn. An empty id is not a newer turn.
        if (previousHead && listId && previousHead !== listId) retireTurnRequest(key, previousHead);
        listHeads.set(key, listId);
        if (listId && cloudTurnSettled(lastTurn)) retireTurnRequest(key, listId);
    }
    const noted = key ? turnNotes.get(key) : undefined;
    if (!noted) return cloudListTurnRunning(listStatus, lastTurn);
    const noteId = noted.requestId;
    const sameTurn = noteId !== '' && listId !== '' && noteId === listId;
    if (noted.running) {
        if (sameTurn && cloudTurnSettled(lastTurn)) {
            turnNotes.delete(key);
            retireTurnRequest(key, noteId);
            return false;
        }
        const seen = noted.seenListRequestId;
        if (noteId !== '' && seen && listId !== '' && listId !== noteId && listId !== seen && cloudTurnSettled(lastTurn)) {
            turnNotes.delete(key);
            retireTurnRequest(key, noteId);
            return false;
        }
        return true;
    }
    if (sameTurn) {
        if (!cloudListTurnRunning(listStatus, lastTurn)) turnNotes.delete(key);
        return false;
    }
    if (noteId !== '' && listId !== '' && noteId !== listId) {
        turnNotes.delete(key);
        return cloudListTurnRunning(listStatus, lastTurn);
    }
    if (!cloudListTurnRunning(listStatus, lastTurn)) turnNotes.delete(key);
    return false;
}

export function useCloudTurnRunning(id: string, listStatus: string, lastTurn = '', listRequestId = ''): boolean {
    useSyncExternalStore(
        (listener: () => void) => {
            turnListeners.add(listener);
            return () => turnListeners.delete(listener);
        },
        () => turnVersion,
        () => 0,
    );
    return cloudTurnRunning(id, listStatus, lastTurn, listRequestId);
}

export function resetCloudTurnNotes(): void {
    const hadOutcomes = turnOutcomes.size > 0;
    turnOutcomes = new Map();
    if (hadOutcomes && typeof localStorage !== 'undefined') {
        try {
            localStorage.removeItem(TURN_OUTCOMES_KEY);
        } catch {
            // Nothing to recover; the next witness rewrites the key.
        }
    }
    if (turnNotes.size === 0 && listHeads.size === 0 && retiredTurnIds.size === 0 && !hadOutcomes) return;
    turnNotes = new Map();
    listHeads = new Map();
    retiredTurnIds = new Map();
    notifyTurns();
}

/** The settled word this desktop witnessed for the instance's newest turn,
 * when the hub row cannot already name it (an older hub, or a row that still
 * says running for the turn this desktop watched settle). '' when the hub
 * governs: its turn carries a settled word, or it has moved to a newer turn
 * than the witnessed one. */
export function cloudTurnOutcomeKind(id: string, listRequestId = ''): TaskListStatusKind | '' {
    const key = id.trim();
    const witnessed = key ? turnOutcomes.get(key) : undefined;
    if (!witnessed) return '';
    const head = listRequestId.trim();
    if (head && head !== witnessed.requestId) {
        const seen = turnNotes.get(key)?.seenListRequestId;
        // The witnessed turn wins only while the hub row is the SAME stale
        // row this episode started under (it predates the witnessed turn).
        // A row that moved on, one that gained an id it did not have, or an
        // unread row, names a turn the hub knows better than this memory.
        if (seen === undefined || seen === '' || seen !== head) return '';
        if (turnNotes.get(key)?.running) return '';
    }
    return witnessed.kind;
}

function textOf(row: Record<string, unknown>, ...keys: string[]): string {
    for (const key of keys) {
        const value = row[key];
        if (typeof value === 'string' && value.trim()) return value.trim();
    }
    return '';
}

/** One cloud instance from ListCloudAgents. A deleted row is not a task. */
export function asCloudAgentListItem(value: unknown): CloudAgentListItem | null {
    if (!value || typeof value !== 'object') return null;
    const row = value as Record<string, unknown>;
    const id = textOf(row, 'id', 'ID');
    if (!id) return null;
    const status = textOf(row, 'status', 'Status');
    if (status === 'deleted') return null;
    const srvNodeId = textOf(row, 'srv_node_id', 'SrvNodeID');
    const lastTurnStatus = textOf(row, 'last_turn_status', 'LastTurnStatus');
    const lastTurnRequestId = textOf(row, 'last_turn_request_id', 'LastTurnRequestID');
    return {
        id,
        name: textOf(row, 'name', 'Name'),
        kind: textOf(row, 'kind', 'Kind'),
        status,
        updatedAt: textOf(row, 'updated_at', 'UpdatedAt', 'created_at', 'CreatedAt'),
        ...(lastTurnStatus ? { lastTurnStatus } : {}),
        ...(lastTurnRequestId ? { lastTurnRequestId } : {}),
        ...(srvNodeId ? { srvNodeId } : {}),
    };
}

/** Recency for the mixed band: the server's own update time only. Opening a
 * row must not reorder the list — the hub advances updated_at when a turn
 * actually runs (start/finish/stop), so the band moves only on real runs,
 * matching the local side's creation-anchored ordering. */
export function cloudAgentRecency(item: CloudAgentListItem): number {
    return taskPlaceStamp(item.updatedAt);
}

export type RecentMix = {
    /** Local entry keys and cloud ids that fit in the band, newest first. */
    order: Record<string, number>;
};

/** Interleave local entries and cloud instances by time. The cap counts both. */
export function mixRecentEntries(
    local: ReadonlyArray<{ key: string; at: number }>,
    cloud: ReadonlyArray<{ id: string; at: number }>,
    cap: number,
): RecentMix {
    if (cap <= 0) return { order: {} };
    const ranked: Array<{ key: string; at: number }> = [];
    for (const item of local) {
        if (item.at > 0 && item.key) ranked.push({ key: item.key, at: item.at });
    }
    for (const item of cloud) {
        if (item.at > 0 && item.id) ranked.push({ key: `cloud:${item.id}`, at: item.at });
    }
    ranked.sort((a, b) => b.at - a.at);
    const order: Record<string, number> = {};
    ranked.slice(0, cap).forEach((item, index) => {
        order[item.key] = index;
    });
    return { order };
}

const ICON_PROPS = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.7,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
};

/**
 * Place mark for 最近任务: WHERE the task runs.
 * Local is a laptop — a cloud-workspace task is still local, only its storage
 * is remote (the 云端 badge under the title names that). Cloud is a cloud
 * outline, used only by cloud-agent rows (CloudAgentListRow showPlace).
 */
export function TaskPlaceIcon({ place, lang }: { place: TaskPlace; lang: string }) {
    const label = place === 'cloud'
        ? localizeText(lang, 'Cloud task', '云端任务', '雲端任務')
        : localizeText(lang, 'Local task', '本地任务', '本機任務');
    const color = place === 'cloud'
        ? 'color-mix(in srgb, var(--theme-primary) 72%, var(--theme-text-primary))'
        : 'var(--theme-text-muted)';
    return (
        <span
            role="img"
            aria-label={label}
            title={label}
            data-testid={`task-place-icon-${place}`}
            data-place={place}
            style={{ flexShrink: 0, width: 16, height: 16, display: 'inline-flex', alignItems: 'center', justifyContent: 'center', color }}
        >
            <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
                {place === 'local' ? (
                    <>
                        <rect {...ICON_PROPS} x="5" y="3.5" width="14" height="10" rx="1.4" />
                        <path {...ICON_PROPS} d="M3 18.5h18l-2-4H5l-2 4z" />
                    </>
                ) : (
                    <path {...ICON_PROPS} d="M7.2 17.5h9.4a3.5 3.5 0 0 0 .35-7 5.2 5.2 0 0 0-10-.35 3.1 3.1 0 0 0 .25 7.35z" />
                )}
            </svg>
        </span>
    );
}

export function cloudAgentKindLabel(kind: string, lang: string): string {
    return kind === 'coding'
        ? localizeText(lang, 'Coding', '编程', '編程')
        : localizeText(lang, 'Session', '会话', '會話');
}

/** Row status glyph vocabulary shared by local and cloud task rows. */
export type TaskListStatusKind = 'running' | 'completed' | 'pending' | 'failed' | 'paused' | 'cancelled' | 'idle';

/** The words on the mark. Local and cloud rows share this list so a check
 * means 已完成 on both, and a hollow dot means 未开始 on both. */
export function taskListStatusLabel(kind: TaskListStatusKind, lang: string): string {
    switch (kind) {
        case 'running': return localizeText(lang, 'In progress', '进行中', '進行中');
        case 'completed': return localizeText(lang, 'Completed', '已完成', '已完成');
        case 'pending': return localizeText(lang, 'Needs action', '待处理', '待處理');
        case 'failed': return localizeText(lang, 'Needs attention', '需要处理', '需要處理');
        case 'paused': return localizeText(lang, 'Paused', '已暂停', '已暫停');
        case 'cancelled': return localizeText(lang, 'Cancelled', '已取消', '已取消');
        default: return localizeText(lang, 'Not started', '未开始', '未開始');
    }
}

const STATUS_MARK_STROKE = {
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.8,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
};

/** Row status glyph. In progress is a spinning ring; the other states keep
 * the same outer size but a different mark, so they stay distinct from the
 * task-type icon beside them. The svg is 16px on a 16-unit viewBox so one
 * user unit equals one CSS pixel — the previous 14px viewport scaled every
 * stroke to ~1.5 physical px at 100% DPI and the ring read as a smear.
 * No title here: the row tooltip already carries the status plus the path. */
export const TaskStatusMark = ({ kind, label }: { kind: TaskListStatusKind; label: string }) => (
    <span
        className="mc-task-status"
        data-status={kind}
        data-testid="task-status-mark"
        role="img"
        aria-label={label}
    >
        {kind === 'running' ? <span className="mc-task-status__spin" /> : kind === 'idle' ? <span className="mc-task-status__idle" /> : (
            <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
                {kind === 'completed' && (
                    <>
                        <circle {...STATUS_MARK_STROKE} cx="8" cy="8" r="6.3" />
                        <path {...STATUS_MARK_STROKE} strokeWidth={2.05} d="M4.85 8.2 7.05 10.35 11.2 5.75" />
                    </>
                )}
                {kind === 'pending' && (
                    <>
                        <circle {...STATUS_MARK_STROKE} cx="8" cy="8" r="6.3" />
                        <path {...STATUS_MARK_STROKE} strokeWidth={2.05} d="M8 4.35V8.15l2.45 1.5" />
                    </>
                )}
                {kind === 'failed' && (
                    <>
                        <circle {...STATUS_MARK_STROKE} cx="8" cy="8" r="6.3" />
                        <path {...STATUS_MARK_STROKE} strokeWidth={2.05} d="M8 4.55v3.85" />
                        <circle cx="8" cy="11.15" r="0.9" fill="currentColor" stroke="none" />
                    </>
                )}
                {kind === 'paused' && (
                    <>
                        <circle {...STATUS_MARK_STROKE} cx="8" cy="8" r="6.3" />
                        <path {...STATUS_MARK_STROKE} strokeWidth={2.05} d="M6.45 5.35v5.3M9.55 5.35v5.3" />
                    </>
                )}
                {kind === 'cancelled' && (
                    <>
                        <circle {...STATUS_MARK_STROKE} cx="8" cy="8" r="6.3" />
                        <path {...STATUS_MARK_STROKE} strokeWidth={2.05} d="m4.15 11.85 7.7-7.7" />
                    </>
                )}
            </svg>
        )}
    </span>
);

/** Cloud instance status → the same row glyph local tasks use.
 * liveRunning is cloudTurnRunning: a local note, the instance row, or an
 * unnoted newest turn of "running". Stopped reuses the paused mark; a failed
 * provision shows the attention mark. A settled turn uses the local
 * completed / cancelled / needs-action marks instead of the not-started dot.
 * A last turn that is still "running" is not read here — cloudTurnRunning
 * already folded it in, and a local note of false must keep it from spinning.
 * witnessed is the persisted outcome this desktop saw for the newest turn
 * (cloudTurnOutcomeKind); it stands in for the finished / cancelled marks
 * only while the hub row cannot name a settled turn itself. */
export function cloudAgentStatusKind(status: string, liveRunning: boolean, lastTurn = '', witnessed: TaskListStatusKind | '' = ''): TaskListStatusKind {
    if (liveRunning) return 'running';
    switch (status) {
        case 'stopped': return 'paused';
        case 'provisioning': return 'pending';
        case 'provision_failed': return 'failed';
    }
    switch (lastTurn) {
        case 'finished': return 'completed';
        case 'cancelled': return 'cancelled';
        case 'interrupted': return 'pending';
    }
    return witnessed || 'idle';
}

/** Quiet "…" control. It opens the row menu and does not paint a pressed state. */
export function TaskRowMoreButton({
    label,
    onOpen,
}: {
    label: string;
    onOpen: (point: { x: number; y: number }) => void;
}) {
    return (
        <button
            type="button"
            className="mc-task-row-more"
            data-testid="task-row-more"
            aria-label={label}
            aria-haspopup="menu"
            onMouseDown={event => {
                event.preventDefault();
                event.stopPropagation();
            }}
            onClick={event => {
                event.preventDefault();
                event.stopPropagation();
                const rect = event.currentTarget.getBoundingClientRect();
                onOpen({ x: rect.left, y: rect.bottom + 2 });
            }}
            onDoubleClick={event => {
                event.preventDefault();
                event.stopPropagation();
            }}
            onKeyDown={event => event.stopPropagation()}
        >
            <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true" focusable="false">
                <circle cx="3.2" cy="8" r="1.15" fill="currentColor" />
                <circle cx="8" cy="8" r="1.15" fill="currentColor" />
                <circle cx="12.8" cy="8" r="1.15" fill="currentColor" />
            </svg>
        </button>
    );
}

const ROW_STYLE = {
    display: 'flex',
    flexDirection: 'row' as const,
    alignItems: 'flex-start' as const,
    gap: '6px',
    padding: '2px 8px',
    borderRadius: '8px',
    cursor: 'pointer',
};

/** A cloud instance drawn like a task row. The status mark matches local rows,
 * and the run state rides the EXISTING time line (刚刚 · 进行中) instead of a
 * second line of its own — the kind word (会话/编程) lives in the 云端 folder
 * grouping, never under each row. */
export function CloudAgentListRow({
    item,
    lang,
    active,
    order,
    timeLabel,
    onOpen,
    onContextMenu,
    onOpenMenu,
    renaming,
    renameValue,
    onRenameChange,
    onRenameBlur,
    onRenameKeyDown,
    showPlace = false,
}: {
    item: CloudAgentListItem;
    lang: string;
    active: boolean;
    order?: number;
    timeLabel?: string;
    onOpen: () => void;
    onContextMenu?: (event: MouseEvent) => void;
    onOpenMenu?: (point: { x: number; y: number }) => void;
    renaming?: boolean;
    renameValue?: string;
    onRenameChange?: (value: string) => void;
    onRenameBlur?: (event: FocusEvent<HTMLInputElement>) => void;
    onRenameKeyDown?: (event: KeyboardEvent<HTMLInputElement>) => void;
    /** Cloud outline. The 云端 tab hides it; the mixed 最近任务 band keeps it. */
    showPlace?: boolean;
}) {
    const title = item.name || item.id;
    const lastTurn = item.lastTurnStatus || '';
    const running = useCloudTurnRunning(item.id, item.status, lastTurn, item.lastTurnRequestId || '');
    const witnessed = cloudTurnOutcomeKind(item.id, item.lastTurnRequestId || '');
    const statusKind = cloudAgentStatusKind(item.status, running, lastTurn, witnessed);
    const statusText = taskListStatusLabel(statusKind, lang);
    // Idle adds no word: the bare time (刚刚) is the not-started look the
    // hollow dot already paints.
    const timeLine = [timeLabel, statusKind === 'idle' ? '' : statusText].filter(Boolean).join(' · ');
    const moreLabel = localizeText(lang, 'Task actions', '任务操作', '任務操作');
    return (
        <div data-testid="cloud-agent-task-row" data-cloud-agent={item.id} style={order == null ? undefined : { order }}>
            <div
                className={`sidebar-task-row${active ? ' is-active' : ''}`}
                role="button"
                tabIndex={0}
                aria-current={active ? 'true' : undefined}
                title={[statusText, localizeText(lang, 'Click to open.', '单击打开', '單擊開啟')].join('\n')}
                style={{
                    ...ROW_STYLE,
                    ...(active ? { background: 'var(--theme-surface)', boxShadow: 'inset 3px 0 0 var(--theme-primary)' } : {}),
                }}
                onClick={onOpen}
                onContextMenu={onContextMenu}
                onKeyDown={(event) => {
                    if (event.key !== 'Enter' && event.key !== ' ') return;
                    // A nested control (the "…" button, the rename field) owns
                    // the key. Opening the row as well would fire both.
                    if ((event.target as HTMLElement | null)?.closest('input, textarea, select, button')) return;
                    event.preventDefault();
                    onOpen();
                }}
            >
                <TaskStatusMark kind={statusKind} label={statusText} />
                {showPlace ? <TaskPlaceIcon place="cloud" lang={lang} /> : null}
                <span className="stsm-row-body">
                    <span className="mc-sidebar-task-title-row">
                        {renaming ? (
                            <input
                                data-testid="cloud-agent-rename-input"
                                autoFocus
                                value={renameValue}
                                onChange={e => onRenameChange?.(e.target.value)}
                                onBlur={onRenameBlur}
                                onKeyDown={onRenameKeyDown}
                                onClick={e => e.stopPropagation()}
                                style={{ flex: '1 1 auto', width: 'auto', minWidth: 0, fontSize: '0.74rem', fontWeight: 700, color: 'var(--theme-text-primary)', background: 'var(--theme-surface)', border: '1px solid var(--theme-primary)', borderRadius: '4px', padding: '2px 4px', outline: 'none' }}
                            />
                        ) : (
                            <span className="stsm-row-title">{title}</span>
                        )}
                        {onOpenMenu ? <TaskRowMoreButton label={moreLabel} onOpen={onOpenMenu} /> : null}
                    </span>
                    {timeLine ? <time className="mc-sidebar-task-time" dateTime={item.updatedAt || undefined}>{timeLine}</time> : null}
                </span>
            </div>
        </div>
    );
}
