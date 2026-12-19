import { parseCodingAgentProgress } from './CodingAgentProgressStatus';
import { isProgressOnlyToolAction, parseAssistantToolStatus } from './assistantToolCall';
import { liveStatusProgress } from './aiAssistantProgressUtils';
import { sanitizeVisibleChatText } from './visibleChatText';

export interface ViewerThinking {
    text: string;
    done: boolean;
}

export interface ViewerTimelineRow {
    phase: string;
    taskId: string;
    title: string;
    runId: string;
    text: string;
    /** Live-status slot ([LiveStatus:<slot>]). A later sentence for the same
     * slot updates this row instead of stacking a new one. */
    slot?: string;
}

export interface ViewerCard {
    requestId: string;
    kind: string;
    expired: boolean;
    confirmationId: string;
    text: string;
    asError: boolean;
    actions?: Array<{ label: string; command: string }>;
}

export interface ViewerNotice {
    text: string;
    asError: boolean;
}

export interface ViewerReduceState {
    last: number;
    requestId: string;
    body: string;
    thinking: ViewerThinking[];
    timeline: ViewerTimelineRow[];
    cards: ViewerCard[];
    notices: ViewerNotice[];
    visible: string;
    trialStatus: string;
    trialFailures: number;
    gap: boolean;
    responded: boolean;
    displayText: string;
    /** Files the turn produced on the remote machine — fetch paths, not local. */
    artifacts: string[];
}

/** Progress rows kept in the reduced state — the remote mirror caps rendered
 * progress parts at 80, so this leaves comfortable headroom. */
const VIEWER_TIMELINE_KEPT = 160;

export function emptyViewerState(): ViewerReduceState {
    return {
        last: 0,
        requestId: '',
        body: '',
        thinking: [],
        timeline: [],
        cards: [],
        notices: [],
        visible: '',
        trialStatus: '',
        trialFailures: 0,
        gap: false,
        responded: false,
        displayText: '',
        artifacts: [],
    };
}

type ViewerEvent = Record<string, unknown>;

function num(value: unknown): number {
    return typeof value === 'number' && Number.isFinite(value) ? value : 0;
}

function text(value: unknown): string {
    return typeof value === 'string' ? value : '';
}

function piecesOf(event: ViewerEvent): string[] {
    if (Array.isArray(event.pieces) && event.pieces.length > 0) {
        return event.pieces.map(piece => String(piece ?? ''));
    }
    const joined = text(event.text);
    return joined ? [joined] : [];
}

function visibleTokenPiece(piece: string): string {
    if (piece.startsWith('\x02')) return `\x02${sanitizeVisibleChatText(piece.slice(1))}`;
    return sanitizeVisibleChatText(piece);
}

function applyPieces(body: string, pieces: string[]): string {
    let next = body;
    for (const piece of pieces) {
        if (!piece) continue;
        if (piece.startsWith('\x02')) {
            next = sanitizeVisibleChatText(piece.slice(1));
            continue;
        }
        const visible = sanitizeVisibleChatText(piece);
        if (visible) next += visible;
    }
    return next;
}

function sealThinking(state: ViewerReduceState): void {
    for (const block of state.thinking) block.done = true;
}

function appendThinking(state: ViewerReduceState, delta: string): void {
    const body = sanitizeVisibleChatText(delta);
    if (!body) return;
    const open = [...state.thinking].reverse().find(block => !block.done);
    if (open) open.text += body;
    else state.thinking.push({ text: body, done: false });
}

function rowFromCoding(coding: Record<string, unknown>, fallback: string): ViewerTimelineRow {
    return {
        phase: text(coding.phase),
        taskId: text(coding.task_id || coding.taskId),
        title: text(coding.title),
        runId: text(coding.run_id || coding.runId),
        text: fallback,
    };
}

/** The desktop chat keeps ONE row per identical progress publish (the sticky
 * tail row in appendProgressText / appendCodingProgressToRound); the viewer
 * feed replays every publish, so the same guard lives here — a repeated
 * delivery of the same running step must not stack rows. Coding rows
 * identify by phase+task+title (the compat text key, run_id excluded the
 * same way the chat's content equality is); unparseable plain rows by their
 * exact text. Live-status rows go further: every sentence for one slot
 * updates that slot's row in place, so a long model-retry countdown is one
 * row, not a stack of 44. */
function pushTimelineRow(state: ViewerReduceState, row: ViewerTimelineRow): void {
    if (row.slot) {
        for (let index = state.timeline.length - 1; index >= 0; index--) {
            if (state.timeline[index].slot === row.slot) {
                if (state.timeline[index].text === row.text) return;
                state.timeline[index] = { ...row };
                return;
            }
        }
        state.timeline.push(row);
        return;
    }
    const tail = state.timeline[state.timeline.length - 1];
    if (tail) {
        const same = tail.taskId || row.taskId
            ? tail.phase === row.phase && tail.taskId === row.taskId && tail.title === row.title
            : tail.text === row.text;
        if (same) return;
    }
    state.timeline.push(row);
}

function rowFromProgressText(raw: string): ViewerTimelineRow | null {
    const parsed = parseCodingAgentProgress(raw);
    if (parsed) {
        return {
            phase: parsed.phase === 'unknown' ? '' : parsed.phase,
            taskId: parsed.taskID || '',
            title: parsed.title || '',
            runId: parsed.runID || '',
            text: raw,
        };
    }
    // Styled tool-status lines (工具 · action (name)) are the wire shape the
    // local tray and the cloud turns share — keep them so the mirrored tool
    // timeline renders instead of dropping the call entirely.
    const tool = parseAssistantToolStatus(raw);
    if (tool && !isProgressOnlyToolAction(tool.action)) {
        return { phase: '', taskId: '', title: '', runId: '', text: raw };
    }
    // Agent-loop live status ([LiveStatus:llm-retry] 正在重新请求模型（第 N 次）)
    // is plain text the cloud mirror used to drop entirely — a round stuck on
    // an unreachable model then showed nothing at all. Keep it as a slotted
    // row; the marker is the row's identity, not display text.
    const live = liveStatusProgress(raw);
    if (live.slot) {
        return { phase: '', taskId: '', title: '', runId: '', text: live.text, slot: live.slot };
    }
    return null;
}

function eventActions(raw: unknown): Array<{ label: string; command: string }> | undefined {
    if (!Array.isArray(raw)) return undefined;
    const actions = raw.map(item => {
        const row = item && typeof item === 'object' ? item as Record<string, unknown> : {};
        return { label: text(row.label), command: text(row.command) };
    }).filter(item => item.command);
    return actions.length > 0 ? actions : undefined;
}

function shortCodingLine(row: ViewerTimelineRow): string {
    const phase = row.phase || 'running';
    const task = row.taskId ? ` ${row.taskId}` : '';
    const title = row.title ? ` - ${row.title}` : '';
    return `Coding Agent:${phase ? ` ${phase}` : ''}${task}${title}`.trim();
}

function applyPayload(state: ViewerReduceState, event: ViewerEvent): void {
    const name = text(event.event);
    const requestId = text(event.request_id);
    if (requestId && name === 'round_started' && requestId !== state.requestId) {
        state.requestId = requestId;
        state.body = '';
        state.thinking = [];
        state.responded = false;
        state.gap = false;
        state.displayText = text(event.display_text);
        // Progress rows belong to the round that produced them. The tray
        // renders plain rows now (live-status slots), so a stale row would
        // otherwise carry the previous round's retry countdown into the
        // next one — the trail builder resets on the same boundary.
        state.timeline = [];
        // The terminal sentence and its trial echo belong to the request that
        // produced them. Leaving them set makes the next round render the
        // previous answer (visible wins over the new draft) and carry the
        // previous trial onto a turn that has not finished.
        state.visible = '';
        state.trialStatus = '';
        state.trialFailures = 0;
        // Produced files belong to the turn: a new request must not inherit
        // the previous round's artifact list onto its live row.
        state.artifacts = [];
    } else if (requestId && !state.requestId) {
        state.requestId = requestId;
    }
    switch (name) {
        case 'round_started':
            state.displayText = text(event.display_text) || state.displayText;
            return;
        case 'token': {
            sealThinking(state);
            const pieces = piecesOf(event);
            if (event.replace === true) state.body = '';
            state.body = applyPieces(event.replace === true ? '' : state.body, pieces);
            return;
        }
        case 'thinking': {
            const mode = text(event.state) || 'delta';
            if (mode === 'started') {
                const tail = state.thinking[state.thinking.length - 1];
                if (!(tail && !tail.done)) state.thinking.push({ text: '', done: false });
                return;
            }
            if (mode === 'done') {
                const tail = [...state.thinking].reverse().find(block => !block.done);
                const doneText = sanitizeVisibleChatText(text(event.text));
                if (tail) {
                    if (doneText) tail.text = doneText;
                    tail.done = true;
                } else {
                    state.thinking.push({ text: doneText, done: true });
                }
                return;
            }
            const deltas = Array.isArray(event.pieces) && event.pieces.length > 0
                ? event.pieces.map(piece => String(piece ?? ''))
                : (text(event.text) ? [text(event.text)] : []);
            for (const delta of deltas) if (delta) appendThinking(state, delta);
            return;
        }
        case 'progress': {
            const coding = event.coding && typeof event.coding === 'object' ? event.coding as Record<string, unknown> : null;
            const raw = text(event.text);
            if (coding) {
                pushTimelineRow(state, rowFromCoding(coding, shortCodingLine(rowFromCoding(coding, raw))));
            } else {
                const row = raw ? rowFromProgressText(raw) : null;
                if (row) pushTimelineRow(state, row);
            }
            // The trail is a tail view — bound it like the backend snapshot
            // cap so a long tool run cannot grow parts (or the per-event
            // parts rebuild in the remote mirror) without limit.
            if (state.timeline.length > VIEWER_TIMELINE_KEPT) {
                state.timeline.splice(0, state.timeline.length - VIEWER_TIMELINE_KEPT);
            }
            return;
        }
        case 'heartbeat':
        case 'new_round':
        case 'stream_done':
            if (name !== 'heartbeat') sealThinking(state);
            if (name === 'stream_done') state.responded = false;
            return;
        case 'workbench_steps':
            return;
        case 'card': {
            const kind = text(event.kind) || 'notice';
            const cardRequest = requestId;
            if (kind === 'notice' && /^credential-card-.+/.test(cardRequest)) {
                for (const card of state.cards) {
                    if (card.requestId === cardRequest) card.expired = true;
                }
                const note = sanitizeVisibleChatText(text(event.text));
                if (note) state.notices.push({ text: note, asError: event.as_error === true });
                return;
            }
            if (kind === 'confirmation') {
                const confirmation = event.confirmation && typeof event.confirmation === 'object'
                    ? event.confirmation as Record<string, unknown>
                    : {};
                state.cards.push({
                    requestId: cardRequest,
                    kind,
                    expired: false,
                    confirmationId: text(confirmation.id),
                    text: sanitizeVisibleChatText(text(event.text)),
                    asError: false,
                    actions: eventActions(event.actions),
                });
                return;
            }
            const note = sanitizeVisibleChatText(text(event.text));
            if (note) state.notices.push({ text: note, asError: event.as_error === true });
            return;
        }
        case 'response': {
            if (requestId && state.requestId && requestId !== state.requestId && !state.responded) return;
            sealThinking(state);
            state.responded = true;
            const terminal = event.terminal && typeof event.terminal === 'object'
                ? event.terminal as Record<string, unknown>
                : (event.response && typeof event.response === 'object' ? event.response as Record<string, unknown> : {});
            const body = sanitizeVisibleChatText(text(terminal.text));
            const summary = sanitizeVisibleChatText(text(terminal.trial_reflect_summary) || text(terminal.trace_summary));
            state.visible = body || summary;
            state.trialStatus = text(terminal.trial_reflect_status);
            state.trialFailures = num(terminal.trial_reflect_failures);
            if (!state.body && body) state.body = body;
            const produced = Array.isArray(terminal.local_file_paths) ? terminal.local_file_paths : [];
            for (const item of produced) {
                const path = text(item).trim();
                if (path && !state.artifacts.includes(path)) state.artifacts.push(path);
            }
            const confirmation = terminal.confirmation && typeof terminal.confirmation === 'object'
                ? terminal.confirmation as Record<string, unknown>
                : null;
            if (confirmation && text(confirmation.id)) {
                state.cards.push({
                    requestId,
                    kind: 'confirmation',
                    expired: false,
                    confirmationId: text(confirmation.id),
                    actions: eventActions(terminal.actions),
                    text: '',
                    asError: false,
                });
            }
            return;
        }
        case 'snapshot':
            return;
        default:
            return;
    }
}

function applyLiveParts(state: ViewerReduceState, parts: unknown[]): void {
    let body = '';
    for (const item of parts) {
        const part = item && typeof item === 'object' ? item as Record<string, unknown> : null;
        if (!part) continue;
        const kind = text(part.kind);
        if (kind === 'text') {
            body += sanitizeVisibleChatText(text(part.text));
            continue;
        }
        if (kind === 'thinking') {
            state.thinking.push({ text: sanitizeVisibleChatText(text(part.text)), done: part.done === true });
            continue;
        }
        if (kind === 'progress') {
            const coding = part.coding && typeof part.coding === 'object' ? part.coding as Record<string, unknown> : null;
            if (coding) {
                const row = rowFromCoding(coding, text(part.text));
                if (!row.text) row.text = shortCodingLine(row);
                pushTimelineRow(state, row);
                continue;
            }
            const raw = text(part.text);
            const row = raw ? rowFromProgressText(raw) : null;
            if (row) pushTimelineRow(state, row);
        }
    }
    if (state.timeline.length > VIEWER_TIMELINE_KEPT) {
        state.timeline.splice(0, state.timeline.length - VIEWER_TIMELINE_KEPT);
    }
    state.body = body;
}

function replaceFromLive(state: ViewerReduceState, event: ViewerEvent, cursor: number): ViewerReduceState {
    const live = event.live && typeof event.live === 'object' ? event.live as Record<string, unknown> : null;
    const next = emptyViewerState();
    next.last = cursor;
    if (!live) {
        next.gap = false;
        return next;
    }
    next.requestId = text(live.request_id);
    next.displayText = text(live.display_text);
    next.responded = live.responded === true;
    // Snapshots cannot carry event-only state (cards, notices, trial echo).
    // For a resync of the same round it stays valid; a different requestId
    // means a new round owns the key and nothing is preserved.
    if (next.requestId && next.requestId === state.requestId) {
        next.visible = state.visible;
        next.cards = state.cards;
        next.notices = state.notices;
        next.trialStatus = state.trialStatus;
        next.trialFailures = state.trialFailures;
        next.artifacts = state.artifacts;
    }
    if (Array.isArray(live.local_file_paths)) {
        for (const item of live.local_file_paths) {
            const path = text(item).trim();
            if (path && !next.artifacts.includes(path)) next.artifacts.push(path);
        }
    }
    // Wire snapshots carry remoteLiveSnapshot.parts. live.text is the older
    // golden shape and applies only when parts is absent.
    if (Array.isArray(live.parts)) {
        applyLiveParts(next, live.parts);
        return next;
    }
    next.body = sanitizeVisibleChatText(text(live.text));
    if (Array.isArray(live.thinking)) {
        next.thinking = live.thinking.map(item => {
            const block = item && typeof item === 'object' ? item as Record<string, unknown> : {};
            return { text: sanitizeVisibleChatText(text(block.text)), done: block.done === true };
        });
    }
    return next;
}

/** Pure fold of one viewer-contract event. Same rules on the desktop and in the golden vectors. */
export function reduceViewerEvent(state: ViewerReduceState, event: ViewerEvent): ViewerReduceState {
    const name = text(event.event);
    if (!name || name === 'mystery' || (name !== 'snapshot' && name !== 'round_started' && name !== 'token' && name !== 'thinking' && name !== 'progress' && name !== 'heartbeat' && name !== 'workbench_steps' && name !== 'new_round' && name !== 'stream_done' && name !== 'card' && name !== 'response' && !known(name))) {
        if (!known(name)) return state;
    }
    const cursor = num(event.cursor);
    const hasFrom = Object.prototype.hasOwnProperty.call(event, 'cursor_from');
    const from = hasFrom ? num(event.cursor_from) : cursor;
    if (cursor <= 0 && !hasFrom) {
        const next = cloneState(state);
        applyPayload(next, event);
        return next;
    }
    if (name === 'snapshot' && event.resync === true && cursor > state.last) {
        const live = event.live && typeof event.live === 'object' ? event.live : null;
        if (!live) {
            const next = cloneState(state);
            next.gap = true;
            return next;
        }
        return replaceFromLive(state, event, cursor);
    }
    if (cursor <= state.last) return state;
    if (from === state.last + 1) {
        const next = cloneState(state);
        applyPayload(next, event);
        next.last = cursor;
        next.gap = false;
        return next;
    }
    if (from > state.last + 1 && name === 'round_started' && text(event.request_id) && text(event.request_id) !== state.requestId) {
        const next = cloneState(state);
        applyPayload(next, event);
        next.last = cursor;
        next.gap = false;
        return next;
    }
    const next = cloneState(state);
    next.gap = true;
    return next;
}

function known(name: string): boolean {
    return name === 'snapshot' || name === 'round_started' || name === 'token' || name === 'thinking' || name === 'progress' || name === 'heartbeat' || name === 'workbench_steps' || name === 'new_round' || name === 'stream_done' || name === 'card' || name === 'response';
}

function cloneState(state: ViewerReduceState): ViewerReduceState {
    return {
        ...state,
        thinking: state.thinking.map(block => ({ ...block })),
        timeline: state.timeline.map(row => ({ ...row })),
        cards: state.cards.map(card => ({ ...card })),
        notices: state.notices.map(note => ({ ...note })),
        artifacts: [...state.artifacts],
    };
}

/** Legacy payloads the task panel already paints, marked so raw listeners do not drop them. */
export function legacyFromViewerEvent(event: ViewerEvent): { kind: 'token' | 'round' | 'new_round' | 'stream_done' | 'progress' | 'response' | 'card' | 'workbench'; payload: Record<string, unknown> } | null {
    const name = text(event.event);
    const base = {
        __viewerAdapted: true,
        request_id: event.request_id,
        session_key: event.session_key,
        sequence: num(event.cursor) || num(event.seq),
    };
    if (name === 'token') {
        const pieces = piecesOf(event).map(visibleTokenPiece).filter(piece => piece !== '');
        return { kind: 'token', payload: { ...base, text: pieces.join(''), deltas: pieces } };
    }
    if (name === 'thinking') {
        const mode = text(event.state) || 'delta';
        if (mode === 'done') return null;
        const delta = sanitizeVisibleChatText(text(event.text));
        if (!delta) return null;
        return { kind: 'token', payload: { ...base, text: `\x01${delta}`, deltas: [`\x01${delta}`] } };
    }
    if (name === 'round_started') {
        return { kind: 'round', payload: { ...base, display_text: event.display_text } };
    }
    if (name === 'new_round') return { kind: 'new_round', payload: base };
    if (name === 'stream_done') return { kind: 'stream_done', payload: base };
    if (name === 'heartbeat') {
        // Liveness only: the legacy progress handler resets the response
        // timeout on the __heartbeat__ marker and then hides the line.
        return { kind: 'progress', payload: { ...base, text: '__heartbeat__' } };
    }
    if (name === 'progress') {
        const coding = event.coding && typeof event.coding === 'object' ? event.coding as Record<string, unknown> : null;
        let shown = text(event.text);
        if (coding && !parseCodingAgentProgress(shown)) shown = shortCodingLine(rowFromCoding(coding, shown));
        return { kind: 'progress', payload: { ...base, text: shown } };
    }
    if (name === 'response') {
        const terminal = event.terminal && typeof event.terminal === 'object' ? event.terminal as Record<string, unknown> : {};
        const body = text(terminal.text);
        const summary = text(terminal.trial_reflect_summary) || text(terminal.trace_summary);
        const fields = Array.isArray(terminal.fields) ? terminal.fields.slice() : [];
        const status = text(terminal.trial_reflect_status);
        const failures = num(terminal.trial_reflect_failures);
        if (status) fields.push({ label: 'Recovery', value: status });
        if (failures > 0) fields.push({ label: 'Failures', value: String(failures) });
        return { kind: 'response', payload: { ...base, ...terminal, text: body || summary, ...(fields.length ? { fields } : {}) } };
    }
    if (name === 'card') {
        return {
            kind: 'card',
            payload: {
                ...base,
                kind: event.kind,
                text: event.text,
                as_error: event.as_error,
                confirmation: event.confirmation,
                actions: event.actions,
            },
        };
    }
    if (name === 'workbench_steps') {
        const workbench = event.workbench && typeof event.workbench === 'object' ? event.workbench as Record<string, unknown> : {};
        return { kind: 'workbench', payload: { ...base, ...workbench, project_path: event.project_path } };
    }
    return null;
}

const panelStates = new Map<string, ViewerReduceState>();

/** Test isolation. Production starts empty and seeds last on the first frame. */
export function resetViewerPanelStates(): void {
    panelStates.clear();
}

export function parseViewerEvent(payload: unknown): ViewerEvent | null {
    let event = payload;
    if (typeof payload === 'string') {
        const trimmed = payload.trim();
        if (!trimmed) return null;
        try {
            event = JSON.parse(trimmed);
        } catch {
            return null;
        }
    }
    if (!event || typeof event !== 'object') return null;
    return event as ViewerEvent;
}

/**
 * Local in-process frames are contiguous per session, but the panel may
 * subscribe after the cursor has already moved. The first frame seeds last
 * so that one cursor is not treated as a gap. A later hole still does not append.
 */
export function acceptViewerEventForPanel(event: ViewerEvent): boolean {
    const key = text(event.session_key) || 'desktop-user';
    let prev = panelStates.get(key) || emptyViewerState();
    const cursor = num(event.cursor);
    const hasFrom = Object.prototype.hasOwnProperty.call(event, 'cursor_from');
    if (prev.last === 0 && cursor > 1 && (!hasFrom || num(event.cursor_from) === cursor)) {
        prev = { ...prev, last: cursor - 1 };
    }
    if (text(event.event) === 'heartbeat' && cursor > prev.last) {
        // Liveness watermark: a heartbeat carries no body data, so it may
        // advance the watermark directly. Without this, one dropped frame
        // leaves the cursor chain gapped and every later trail row is
        // rejected until reload; contiguous heartbeats fold to the same state.
        const healed = { ...prev, last: cursor, gap: false };
        panelStates.set(key, healed);
        return true;
    }
    const next = reduceViewerEvent(prev, event);
    if (next === prev) return false;
    panelStates.set(key, next);
    if (next.gap && next.last === prev.last && next.body === prev.body && next.visible === prev.visible && next.timeline.length === prev.timeline.length && next.cards.length === prev.cards.length) {
        return false;
    }
    return true;
}
