import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { cs, companionFill, getCompanionUiLang } from "../../i18n/mnCompanion";
import { FetchFileCompanionShareTalk, ListFileCompanionGroups, PostFileCompanionShareTalk } from "../../../wailsjs/go/main/App";

export type TalkPart = {
    token: string;
    mine: boolean;
    visibility?: string;
    target?: string;
    groupId?: string;
    hubOrigin?: string;
};

export type TalkAnchor = { quote?: string; page?: number };

export type TalkLine = {
    id: string;
    seq: number;
    author: string;
    text: string;
    at: string;
    anchor?: TalkAnchor;
    failed?: boolean;
    reason?: string;
};

export type TalkTail = {
    revision: number;
    oldest: number;
    messages: TalkLine[];
    gap: boolean;
    scroll: number;
    pinned: boolean;
    pending: number;
    origin: string;
};

type TalkComposer = { draft: string; retryID: string; sending: boolean; notice: string };

type TalkOffer = (quote: string, page: number) => void;

const tails = new Map<string, TalkTail>();
const seenRevision = new Map<string, number>();
const unread = new Set<string>();
const selectedRoom = new Map<string, string>();
const pathRooms = new Map<string, string[]>();
const modes = new Map<string, "discussion" | "talk">();
const unsupported = new Set<string>();
const quotes = new Map<string, TalkAnchor>();
const offers = new Map<string, TalkOffer>();
const openPane = new Set<string>();
const composers = new Map<string, TalkComposer>();
const groupNames = new Map<string, string>();
const opaqueGroupID = /^cg_[0-9a-f]{32}$/;
const talkCatchUp = new Map<string, number>();
const listeners = new Set<() => void>();
let fetchGen = new Map<string, number>();

function emitTalk() {
    for (const listener of listeners) listener();
}

export function resetTalkStore() {
    tails.clear();
    seenRevision.clear();
    unread.clear();
    selectedRoom.clear();
    pathRooms.clear();
    modes.clear();
    unsupported.clear();
    quotes.clear();
    offers.clear();
    openPane.clear();
    composers.clear();
    groupNames.clear();
    talkCatchUp.clear();
    fetchGen = new Map();
    emitTalk();
}

export function useTalkStore(): number {
    const [version, setVersion] = useState(0);
    useEffect(() => {
        const listener = () => setVersion((current) => current + 1);
        listeners.add(listener);
        return () => { listeners.delete(listener); };
    }, []);
    return version;
}

export function talkRoomLabel(part: TalkPart): string {
    const visibility = (part.visibility ?? "").trim();
    if (visibility === "person") {
        const target = (part.target ?? "").trim();
        if (target) return target;
    }
    if (visibility === "group") {
        const group = (part.groupId ?? "").trim();
        const named = groupNames.get(group);
        if (named) return named;
        if (group && !opaqueGroupID.test(group)) return group;
        return cs("群组");
    }
    if (part.mine) return cs("我的分享");
    return cs("分享");
}

// pickTalkRoom keeps the room this file already selected. Exactly one received
// share is the default, even when this machine also hosts a share of the same
// file. Several received shares stay on the first part, and the switcher stays.
export function pickTalkRoom(parts: TalkPart[], selected: string): string {
    if (selected && parts.some((part) => part.token === selected)) return selected;
    const received = parts.filter((part) => !part.mine);
    if (received.length === 1) return received[0].token;
    return parts[0]?.token ?? "";
}

export function talkOriginUnsupported(origin: string | undefined): boolean {
    const key = (origin ?? "").trim();
    // Home shares have no hub origin. An empty key must not match every one of them.
    if (!key) return false;
    return unsupported.has(key);
}

export function talkRooms(parts: TalkPart[]): TalkPart[] {
    return parts.filter((part) => !talkOriginUnsupported(part.hubOrigin));
}

export function noteTalkGroups(raw: unknown) {
    const record = raw && typeof raw === "object" ? raw as Record<string, unknown> : {};
    const list = Array.isArray(raw) ? raw : Array.isArray(record.groups) ? record.groups : Array.isArray(record.Groups) ? record.Groups : [];
    let changed = false;
    for (const item of list) {
        if (!item || typeof item !== "object") continue;
        const group = item as Record<string, unknown>;
        const id = String(group.id ?? group.ID ?? "").trim();
        const name = String(group.name ?? group.Name ?? "").trim();
        if (!id || !name) continue;
        if (groupNames.get(id) === name) continue;
        groupNames.set(id, name);
        changed = true;
    }
    if (changed) emitTalk();
}

export function talkUnread(token: string): boolean {
    return unread.has(token);
}

export function talkMode(path: string): "discussion" | "talk" {
    return modes.get(path) ?? "discussion";
}

export function setTalkMode(path: string, mode: "discussion" | "talk") {
    if (!path) return;
    modes.set(path, mode);
    emitTalk();
}

export function talkQuote(path: string): TalkAnchor | undefined {
    return quotes.get(path);
}

export function setTalkQuote(path: string, anchor: TalkAnchor | null) {
    if (!anchor || !(anchor.quote ?? "").trim()) quotes.delete(path);
    else quotes.set(path, { quote: clipQuote(anchor.quote ?? ""), page: anchor.page && anchor.page >= 1 ? anchor.page : undefined });
    emitTalk();
}

export function registerTalkOffer(path: string, offer: TalkOffer | null) {
    if (!path) return;
    if (offer) offers.set(path, offer);
    else offers.delete(path);
    emitTalk();
}

export function useTalkQuoteOffer(): TalkOffer | null {
    useTalkStore();
    const path = [...offers.keys()].at(-1) ?? "";
    return path ? offers.get(path) ?? null : null;
}

function invalidateTalkFetch(token: string) {
    fetchGen.set(token, (fetchGen.get(token) ?? 0) + 1);
}

export function dropTalkForTokens(tokens: string[]) {
    // The tail goes away with the tab. The revision already seen, and an
    // unread mark, stay: a line that arrives while the file is closed is a
    // later revision, and closing the file is not the same as reading it.
    // A reply already on the way must not put the tail back.
    for (const token of tokens) {
        tails.delete(token);
        openPane.delete(token);
        composers.delete(token);
        talkCatchUp.delete(token);
        invalidateTalkFetch(token);
    }
    emitTalk();
}

export function forgetTalkPath(path: string) {
    selectedRoom.delete(path);
    modes.delete(path);
    pathRooms.delete(path);
    quotes.delete(path);
    offers.delete(path);
    emitTalk();
}

// noteTalkRevision remembers the first revision it sees. A later larger
// number is the only one that counts as new.
export function noteTalkRevision(token: string, revision: number): "seed" | "move" | "same" {
    if (!token) return "same";
    const seen = seenRevision.get(token);
    if (seen === undefined) {
        seenRevision.set(token, revision);
        return "seed";
    }
    if (revision > seen) {
        seenRevision.set(token, revision);
        return "move";
    }
    return "same";
}

export function noteTalkBroadcast(rows: { token?: string; hub_origin?: string; hubOrigin?: string; revision?: number }[]) {
    let changed = false;
    for (const row of rows) {
        const token = (row.token ?? "").trim();
        const origin = (row.hub_origin ?? row.hubOrigin ?? "").trim();
        const revision = Number(row.revision ?? 0);
        if (!token || !Number.isFinite(revision)) continue;
        if (talkOriginUnsupported(origin)) continue;
        const action = noteTalkRevision(token, revision);
        // The first number a room is seen at does not count as unread: a
        // process that just started would otherwise dot every room. An open
        // pane that already loaded an older tail still has to pick up that
        // line, or the first message stays invisible until the next one.
        if (action === "seed") {
            if (openPane.has(token)) pullTalkIfBehind(token, origin, revision, true);
            continue;
        }
        if (action !== "move") continue;
        changed = true;
        if (openPane.has(token)) pullTalkIfBehind(token, origin, revision, false);
        else unread.add(token);
    }
    if (changed) emitTalk();
}

function pullTalkIfBehind(token: string, origin: string, revision: number, requireTail: boolean) {
    const tail = tails.get(token);
    if (!tail) {
        if (!requireTail) void fetchTalk(token, 0, origin);
        return;
    }
    const local = Math.max(0, ...tail.messages.map((line) => line.seq));
    if (revision > Math.max(tail.revision, local)) void fetchTalk(token, local, origin);
}

function clipQuote(quote: string): string {
    const cleaned = stripTalkControls(quote).trim();
    const runes = [...cleaned];
    return runes.length > 60 ? runes.slice(0, 60).join("") : cleaned;
}

export function stripTalkControls(text: string): string {
    return text.replace(/[\u202A-\u202E\u2066-\u2069]/g, "");
}

// cleanTalkBody matches the hub: drop control characters other than newline
// and tab, then trim. talkBodyProblem is the local form of the hub's 400.
export function cleanTalkBody(text: string): string {
    let out = "";
    for (const ch of text) {
        const code = ch.codePointAt(0) ?? 0;
        if (ch === "\n" || ch === "\t") {
            out += ch;
            continue;
        }
        if (code < 32 || (code >= 0x202a && code <= 0x202e) || (code >= 0x2066 && code <= 0x2069)) continue;
        out += ch;
    }
    return out.trim();
}

export function talkBodyProblem(text: string): string {
    const body = cleanTalkBody(text);
    if (!body) return "";
    let newlines = 0;
    for (let i = 0; i < body.length; i++) if (body.charCodeAt(i) === 10) newlines += 1;
    if ([...body].length > 400 || newlines > 4 || new TextEncoder().encode(body).length > 2048) return "内容过长";
    return "";
}

function talkErrorReason(err: unknown): string {
    const message = err instanceof Error ? err.message : typeof err === "string" ? err : "";
    const known = ["内容过长", "说得太快了", "请填写内容", "分享链接已过期", "分享链接不存在", "看不到这份分享", "请重新导入分享链接"];
    return known.find((reason) => message.includes(reason)) ?? "";
}

export function talkArrivalCount(prev: TalkLine[], next: TalkLine[]): number {
    const have = new Set(prev.filter((line) => !line.failed).map((line) => line.id));
    let count = 0;
    for (const line of next) {
        if (line.failed || have.has(line.id)) continue;
        count += 1;
    }
    return count;
}

function blankTail(origin = ""): TalkTail {
    return { revision: 0, oldest: 1, messages: [], gap: false, scroll: 0, pinned: true, pending: 0, origin };
}

function composerFor(token: string): TalkComposer {
    let row = composers.get(token);
    if (!row) {
        row = { draft: "", retryID: "", sending: false, notice: "" };
        composers.set(token, row);
    }
    return row;
}

export function mergeTalkTail(local: TalkLine[], oldest: number, incoming: TalkLine[], reset: boolean): { messages: TalkLine[]; gap: boolean } {
    const published = new Set(incoming.filter((line) => !line.failed).map((line) => line.id));
    if (reset) {
        const failed = local.filter((line) => line.failed && !published.has(line.id));
        return { messages: [...incoming.filter((line) => !line.failed), ...failed], gap: oldest > 1 };
    }
    const gap = oldest > 1 && local.some((line) => !line.failed && line.seq > 0 && line.seq < oldest);
    // A failed line with the same id as a published one is the send that
    // actually landed. Keep the published copy.
    const kept = local.filter((line) => {
        if ((line.failed || line.seq === 0) && published.has(line.id)) return false;
        return line.failed || line.seq === 0 || line.seq >= oldest;
    });
    const have = new Set(kept.map((line) => line.id));
    const next = kept.slice();
    for (const line of incoming) {
        if (have.has(line.id)) continue;
        next.push(line);
        have.add(line.id);
    }
    next.sort((a, b) => (a.seq || Number.MAX_SAFE_INTEGER) - (b.seq || Number.MAX_SAFE_INTEGER));
    return { messages: next, gap: gap || oldest > 1 };
}

function readMessages(raw: unknown): TalkLine[] {
    if (!raw || typeof raw !== "object") return [];
    const record = raw as Record<string, unknown>;
    const rows = record.messages ?? record.Messages;
    if (!Array.isArray(rows)) return [];
    const out: TalkLine[] = [];
    for (const row of rows) {
        if (!row || typeof row !== "object") continue;
        const item = row as Record<string, unknown>;
        const id = String(item.id ?? item.ID ?? "");
        const text = stripTalkControls(String(item.text ?? item.Text ?? ""));
        if (!id || !text) continue;
        const anchorRaw = (item.anchor ?? item.Anchor) as Record<string, unknown> | undefined;
        let anchor: TalkAnchor | undefined;
        if (anchorRaw && typeof anchorRaw === "object") {
            const quote = clipQuote(String(anchorRaw.quote ?? anchorRaw.Quote ?? ""));
            const page = Number(anchorRaw.page ?? anchorRaw.Page ?? 0);
            if (quote) anchor = { quote, page: page >= 1 ? page : undefined };
        }
        out.push({
            id,
            seq: Number(item.seq ?? item.Seq ?? 0),
            author: stripTalkControls(String(item.author ?? item.Author ?? "")).trim(),
            text,
            at: String(item.at ?? item.At ?? ""),
            anchor,
        });
    }
    return out;
}

function unsupportedResult(raw: unknown): boolean {
    if (!raw || typeof raw !== "object") return false;
    const record = raw as Record<string, unknown>;
    return record.unsupported === true || record.Unsupported === true;
}

async function fetchTalk(token: string, after: number, origin = "") {
    const gen = (fetchGen.get(token) ?? 0) + 1;
    fetchGen.set(token, gen);
    let raw: unknown;
    try {
        raw = await FetchFileCompanionShareTalk(token, after);
    } catch {
        return;
    }
    if (fetchGen.get(token) !== gen) return;
    if (unsupportedResult(raw)) {
        const key = origin.trim();
        if (key) unsupported.add(key);
        emitTalk();
        return;
    }
    const record = (raw ?? {}) as Record<string, unknown>;
    const revision = Number(record.talk_revision ?? record.TalkRevision ?? 0);
    const oldest = Number(record.oldest_seq ?? record.OldestSeq ?? 1);
    const reset = record.reset === true || record.Reset === true;
    const incoming = readMessages(raw);
    const prev = tails.get(token) ?? blankTail(origin);
    const merged = mergeTalkTail(prev.messages, oldest, incoming, reset);
    const added = talkArrivalCount(prev.messages, merged.messages);
    tails.set(token, {
        ...prev,
        revision: Math.max(prev.revision, revision),
        oldest,
        messages: merged.messages,
        gap: merged.gap,
        pending: prev.pinned ? 0 : prev.pending + added,
        origin: origin || prev.origin,
    });
    if (revision > (seenRevision.get(token) ?? 0)) seenRevision.set(token, revision);
    // The reader left this room while the fetch was in flight. New lines
    // still count as unread. Clearing the dot here would hide them.
    if (openPane.has(token)) unread.delete(token);
    else if (added > 0) unread.add(token);
    const have = Math.max(revision, Math.max(0, ...merged.messages.map((line) => line.seq)));
    const seenNow = seenRevision.get(token) ?? 0;
    // A list that left before this reply came back can name a newer revision
    // than the body we just stored. Chase it once; a second empty reply must
    // not start another round.
    if (openPane.has(token) && seenNow > have && (talkCatchUp.get(token) ?? 0) < seenNow) {
        talkCatchUp.set(token, seenNow);
        void fetchTalk(token, have, origin || prev.origin);
    }
    emitTalk();
}

export function talkTail(token: string): TalkTail | undefined {
    return tails.get(token);
}

export function selectedTalkRoom(path: string, parts: TalkPart[]): string {
    const current = selectedRoom.get(path) ?? "";
    const next = pickTalkRoom(parts, current);
    if (next !== current) selectedRoom.set(path, next);
    const live = new Set(parts.map((part) => part.token));
    // A room that left this file drops its tail and unread. The revision
    // already seen stays, so a later line on a returning share still counts.
    for (const token of pathRooms.get(path) ?? []) {
        if (live.has(token)) continue;
        tails.delete(token);
        unread.delete(token);
        openPane.delete(token);
        composers.delete(token);
        talkCatchUp.delete(token);
        invalidateTalkFetch(token);
    }
    pathRooms.set(path, parts.map((part) => part.token));
    return next;
}

export function selectTalkRoom(path: string, token: string) {
    selectedRoom.set(path, token);
    emitTalk();
}

export function rememberTalkScroll(token: string, scroll: number, pinned: boolean) {
    const tail = tails.get(token);
    if (!tail) return;
    const hideNew = pinned && tail.pending > 0;
    tail.scroll = scroll;
    tail.pinned = pinned;
    if (pinned) tail.pending = 0;
    // Scrolling itself must not redraw the window. The chip only needs a
    // redraw when the reader has reached the lines it was counting.
    if (hideNew) emitTalk();
}

export function pinTalkToBottom(token: string) {
    const tail = tails.get(token);
    if (!tail) return;
    tail.pinned = true;
    tail.pending = 0;
    emitTalk();
}

export function markTalkPane(token: string, open: boolean) {
    if (!token) return;
    if (open) openPane.add(token);
    else openPane.delete(token);
}

export function newTalkID(): string {
    const bytes = new Uint8Array(8);
    if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes);
    else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    return "ct_" + [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("");
}

function hangFailedLine(token: string, started: TalkTail, id: string, body: string, quote: string, page: number, reason: string) {
    const current = tails.get(token) ?? started;
    // This id is already in the log. A failed retry must not hang a second copy.
    if (current.messages.some((line) => !line.failed && line.id === id)) return true;
    const kept = current.messages.filter((line) => !(line.failed && line.id === id));
    kept.push({
        id,
        seq: 0,
        author: "",
        text: body,
        at: "",
        anchor: quote ? { quote, page: page || undefined } : undefined,
        failed: true,
        reason,
    });
    tails.set(token, { ...current, messages: kept, origin: current.origin || started.origin });
    emitTalk();
    return false;
}

export async function sendTalkLine(token: string, text: string, anchor?: TalkAnchor, id = newTalkID(), origin = ""): Promise<boolean> {
    const body = cleanTalkBody(text);
    if (!token || !body || talkBodyProblem(body)) return false;
    const started = tails.get(token) ?? blankTail(origin);
    const after = Math.max(0, ...started.messages.map((line) => line.seq));
    const quote = clipQuote(anchor?.quote ?? "");
    const page = anchor?.page && anchor.page >= 1 ? anchor.page : 0;
    let raw: unknown;
    try {
        raw = await PostFileCompanionShareTalk(token, id, body, after, page, quote);
    } catch (err) {
        return hangFailedLine(token, started, id, body, quote, page, talkErrorReason(err));
    }
    if (unsupportedResult(raw)) {
        const key = origin.trim();
        if (key) unsupported.add(key);
        return hangFailedLine(token, started, id, body, quote, page, "");
    }
    const record = (raw ?? {}) as Record<string, unknown>;
    const revision = Number(record.talk_revision ?? record.TalkRevision ?? 0);
    const oldest = Number(record.oldest_seq ?? record.OldestSeq ?? 1);
    const incoming = readMessages(raw);
    const current = tails.get(token) ?? started;
    const already = current.messages.some((line) => !line.failed && line.id === id);
    const landed = incoming.some((line) => line.id === id);
    // Drop only the failed line this send just replaced. A page that starts
    // after this line does not count: deleting it would hide a sentence the
    // response never showed.
    const merged = mergeTalkTail(
        current.messages.filter((line) => (!landed && !already) || !line.failed || line.id !== id),
        oldest,
        incoming,
        record.reset === true || record.Reset === true,
    );
    const added = talkArrivalCount(current.messages, merged.messages);
    tails.set(token, {
        ...current,
        revision: Math.max(current.revision, revision),
        oldest,
        messages: merged.messages,
        gap: merged.gap,
        pending: current.pinned ? 0 : current.pending + added,
        origin: current.origin || origin,
    });
    if (revision > (seenRevision.get(token) ?? 0)) seenRevision.set(token, revision);
    if (openPane.has(token)) unread.delete(token);
    else if (added > 0) unread.add(token);
    emitTalk();
    return landed || already;
}

export function ensureTalkLoaded(token: string, origin = "") {
    const hub = origin.trim();
    if (!token || talkOriginUnsupported(hub)) return;
    const tail = tails.get(token);
    if (tail && hub && tail.origin !== hub) {
        tails.delete(token);
        void fetchTalk(token, 0, hub);
        return;
    }
    if (!tail) {
        void fetchTalk(token, 0, hub);
        return;
    }
    const local = Math.max(0, ...tail.messages.map((line) => line.seq));
    const seen = seenRevision.get(token);
    if (seen !== undefined && seen > Math.max(tail.revision, local)) void fetchTalk(token, local, hub);
}

function authorMark(name: string): string {
    const trimmed = name.trim();
    return trimmed ? [...trimmed][0] : "·";
}

const talkClockFormatter = new Intl.DateTimeFormat(undefined, {
    year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "2-digit", second: "2-digit",
});

function talkClock(at: string): string {
    const parsed = Date.parse(at);
    if (!at || !Number.isFinite(parsed)) return "";
    return talkClockFormatter.format(new Date(parsed));
}

export function FileCompanionTalkPane({
    path,
    token,
    parts,
    onJump,
}: {
    path: string;
    token: string;
    parts: TalkPart[];
    onJump?: (quote: string, page?: number) => void;
}) {
    useTalkStore();
    const tail = tails.get(token);
    const quote = quotes.get(path);
    const origin = parts.find((part) => part.token === token)?.hubOrigin ?? "";
    const tokenRef = useRef(token);
    tokenRef.current = token;
    const logRef = useRef<HTMLDivElement | null>(null);
    const adjustingScroll = useRef(false);
    const scrollAdjustGen = useRef(0);
    const [draft, setDraft] = useState(() => composerFor(token).draft);
    const [sending, setSending] = useState(() => composerFor(token).sending);
    const [retryID, setRetryID] = useState(() => composerFor(token).retryID);
    const [notice, setNotice] = useState(() => composerFor(token).notice);
    useEffect(() => {
        const row = composerFor(token);
        setDraft(row.draft);
        setSending(row.sending);
        setRetryID(row.retryID);
        setNotice(row.notice);
        markTalkPane(token, true);
        if (unread.delete(token)) emitTalk();
        ensureTalkLoaded(token, origin);
        return () => { markTalkPane(token, false); };
    }, [token, origin]);
    useEffect(() => {
        if (typeof ListFileCompanionGroups !== "function") return undefined;
        let dead = false;
        ListFileCompanionGroups().then((raw) => {
            if (!dead) noteTalkGroups(raw);
        }).catch(() => undefined);
        return () => { dead = true; };
    }, []);
    useLayoutEffect(() => {
        const node = logRef.current;
        if (!node || !tail) return;
        const nextTop = tail.pinned ? node.scrollHeight : tail.scroll;
        if (node.scrollTop === nextTop) return;
        // The scroll event from this assignment can land after the effect
        // returns. Hold the flag until the next frame so that event is not
        // read as the reader leaving the bottom.
        adjustingScroll.current = true;
        node.scrollTop = nextTop;
        const gen = ++scrollAdjustGen.current;
        requestAnimationFrame(() => {
            requestAnimationFrame(() => {
                if (scrollAdjustGen.current === gen) adjustingScroll.current = false;
            });
        });
    }, [token, tail?.revision, tail?.oldest, tail?.pinned, tail?.gap, tail?.pending, tail?.messages.length, tail?.messages.at(-1)?.id]);
    const many = parts.length > 1;
    const lines = tail?.messages ?? [];
    const failedLines = lines.filter((line) => line.failed);
    const failed = failedLines.at(-1);
    const shown = lines.filter((line) => !line.failed);
    const room = parts.find((part) => part.token === token);
    const sendLabel = many && room
        ? companionFill(getCompanionUiLang(), "发送到${room}", { room: talkRoomLabel(room) })
        : cs("发送");
    const send = () => {
        const row = composerFor(token);
        if (row.sending) return;
        const typed = cleanTalkBody(draft);
        const hanging = failed;
        const text = typed || cleanTalkBody(hanging?.text ?? "");
        // Control characters and bidi marks trim away to nothing. That is an
        // empty message, not a send that then disappears.
        if (!text) {
            if (draft.trim()) {
                row.notice = "请填写内容";
                setNotice("请填写内容");
            }
            return;
        }
        const problem = talkBodyProblem(text);
        if (problem) {
            row.notice = problem;
            setNotice(problem);
            return;
        }
        row.notice = "";
        setNotice("");
        // Any failed line still on screen owns its id. Matching only the
        // latest one would post the earlier sentence a second time.
        const same = [...failedLines].reverse().find((line) => line.text === text && line.id);
        const id = same?.id || newTalkID();
        row.sending = true;
        row.retryID = id;
        setSending(true);
        setRetryID(id);
        const sentToken = token;
        const sentText = text;
        const sentQuote = quote?.quote ?? "";
        const sentPage = quote?.page;
        void sendTalkLine(sentToken, text, quote, id, origin).then((ok) => {
            const current = composerFor(sentToken);
            current.sending = false;
            // A line typed while this send was in flight is the next message.
            // Only the draft that was actually sent goes away.
            // The box may still hold the bidi marks that were stripped before
            // the post. Compare the cleaned text, or a successful send leaves
            // those marks behind and the next click sends the same words again.
            if (cleanTalkBody(current.draft) === sentText) current.draft = "";
            if (ok) {
                current.retryID = "";
                const still = quotes.get(path);
                if (sentQuote && (!still || (still.quote === sentQuote && still.page === sentPage))) quotes.delete(path);
            } else {
                current.retryID = id;
            }
            if (tokenRef.current === sentToken) {
                setSending(current.sending);
                setDraft(current.draft);
                setRetryID(current.retryID);
            }
            if (ok) emitTalk();
        });
    };
    return (
        <div className="file-companion-talk" data-testid="file-companion-talk">
            {many ? (
                <div className="file-companion-talk-switch" data-testid="file-companion-talk-rooms">
                    {parts.map((part) => (
                        <button
                            key={part.token}
                            type="button"
                            aria-pressed={part.token === token}
                            data-testid={`file-companion-talk-room-${part.token}`}
                            onClick={() => selectTalkRoom(path, part.token)}
                        >
                            {talkRoomLabel(part)}
                            {part.token !== token && talkUnread(part.token) ? <span className="file-companion-talk-unread" aria-label={cs("有新交流")} /> : null}
                        </button>
                    ))}
                </div>
            ) : null}
            <div
                className="file-companion-talk-log"
                data-testid="file-companion-talk-log"
                ref={logRef}
                onScroll={(event) => {
                    if (adjustingScroll.current) return;
                    const node = event.currentTarget;
                    const pinned = node.scrollHeight - node.scrollTop - node.clientHeight < 24;
                    rememberTalkScroll(token, node.scrollTop, pinned);
                }}
            >
                {tail?.gap ? <p className="file-companion-talk-gap">{cs("更早的交流已经不在这里")}</p> : null}
                {shown.length === 0 ? (
                    <p className="file-companion-talk-empty">{cs("能看到这份分享的人可以在这里说一句。这里只留最近的交流。")}</p>
                ) : shown.map((line) => (
                    <div key={line.id} className="file-companion-talk-line" data-testid={`file-companion-talk-${line.id}`}>
                        <p className="file-companion-talk-author">
                            <span aria-hidden="true">{authorMark(line.author)}</span> {line.author}
                            {talkClock(line.at) ? <time dateTime={line.at}>{talkClock(line.at)}</time> : null}
                        </p>
                        <p className="file-companion-talk-text">{line.text}</p>
                        {line.anchor?.quote ? (
                            <button type="button" className="file-companion-talk-quote" onClick={() => onJump?.(line.anchor?.quote ?? "", line.anchor?.page)}>{line.anchor.quote}</button>
                        ) : null}
                    </div>
                ))}
            </div>
            {tail && tail.pending > 0 ? (
                <button type="button" className="file-companion-talk-more" onClick={() => pinTalkToBottom(token)}>{companionFill(getCompanionUiLang(), "${count} 条新交流", { count: tail.pending })}</button>
            ) : null}
            {quote?.quote ? (
                <button type="button" className="file-companion-talk-quote" onClick={() => setTalkQuote(path, null)}>{quote.quote} · {cs("取消")}</button>
            ) : null}
            <form
                className="file-companion-talk-compose"
                onSubmit={(event) => {
                    event.preventDefault();
                    send();
                }}
            >
                <textarea
                    data-testid="file-companion-talk-input"
                    value={draft}
                    placeholder={cs("说一句")}
                    rows={1}
                    onChange={(event) => {
                        const row = composerFor(token);
                        row.draft = event.target.value;
                        row.notice = "";
                        setDraft(row.draft);
                        setNotice("");
                    }}
                    onKeyDown={(event) => {
                        if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing) {
                            event.preventDefault();
                            send();
                        }
                    }}
                />
                <button type="submit" data-testid="file-companion-talk-send" disabled={sending || (!draft.trim() && !failed)}>{sendLabel}</button>
            </form>
            {failedLines.length > 0 ? (
                <div className="file-companion-talk-failed" data-testid="file-companion-talk-failed">
                    {failedLines.map((line) => (
                        <div key={line.id} className="file-companion-talk-line">
                            <p className="file-companion-talk-text">{line.text}</p>
                            <p className="file-companion-talk-fail">{cs(line.reason || "发送失败")}</p>
                        </div>
                    ))}
                </div>
            ) : notice ? (
                <p className="file-companion-talk-fail" data-testid="file-companion-talk-notice">{cs(notice)}</p>
            ) : null}
        </div>
    );
}

let quoteRevealGen = 0;

function quoteHit(root: ParentNode, needle: string): HTMLElement | null {
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode();
    while (node) {
        const parent = node.parentElement;
        // The quote chip and an open PDF menu repeat the same words. Those
        // are not the passage in the document.
        if (!parent || parent.closest(".file-companion-talk, .companion-pdf-menu")) {
            node = walker.nextNode();
            continue;
        }
        if ((node.textContent ?? "").includes(needle)) return parent;
        node = walker.nextNode();
    }
    return null;
}

function scrollQuoteTarget(root: ParentNode, target: HTMLElement) {
    let scroller: HTMLElement | null = target;
    while (scroller && scroller !== root && scroller.scrollHeight <= scroller.clientHeight + 1) {
        scroller = scroller.parentElement;
    }
    if (!scroller || scroller.scrollHeight <= scroller.clientHeight + 1) return;
    const top = target.getBoundingClientRect().top - scroller.getBoundingClientRect().top + scroller.scrollTop;
    scroller.scrollTop = Math.max(0, top - 24);
}

export function revealTalkQuote(root: ParentNode, quote: string, page?: number): boolean {
    const needle = quote.trim();
    // A newer click owns the scroll. A page that is still waiting for its
    // text must not jump the reader after they have moved on.
    const gen = ++quoteRevealGen;
    if (!needle) return false;
    if (root instanceof HTMLTextAreaElement || root instanceof HTMLInputElement) {
        const at = root.value.indexOf(needle);
        if (at < 0) return false;
        root.setSelectionRange(at, at + needle.length);
        return true;
    }
    const pageNo = page && page >= 1 ? Math.floor(page) : 0;
    const pageEl = pageNo > 0 ? root.querySelector<HTMLElement>(`[data-pdf-page="${pageNo}"]`) : null;
    const hit = quoteHit(pageEl ?? root, needle);
    if (hit) {
        scrollQuoteTarget(root, hit);
        return true;
    }
    // A PDF page that has not been revealed yet is only a shell. Bring that
    // shell into view so its text is drawn, then look again.
    if (!pageEl) return false;
    scrollQuoteTarget(root, pageEl);
    const started = performance.now();
    const tick = () => {
        if (quoteRevealGen !== gen) return;
        const later = quoteHit(pageEl, needle);
        if (later) {
            scrollQuoteTarget(root, later);
            return;
        }
        if (performance.now() - started < 1200) requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
    return true;
}
