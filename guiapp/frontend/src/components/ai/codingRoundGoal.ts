import { isHostGoalChecklistText } from "./aiAssistantPanelSessionUtils";
import { stripUserTurnPromptArtifacts } from "./userTurnDisplay";
import { cutAtRune } from "../../utils/textClip";

/**
 * The goal of a round is what the person asked for.
 *
 * The trail's task title is the engine's wording: a plan step, a rewritten
 * prompt, a task name the agent gave itself. The request the user typed is
 * the goal, so the goal row names the request and keeps the task title as
 * the fallback for a round that has no user row (a host continuation, an
 * adopted offscreen round).
 *
 * Engine rows are not requests: a guide injection steers the running turn,
 * a host continuation opens a turn nobody typed, and the goal checklist is
 * host state. Those never become the goal.
 *
 * A round the host opened on its own — a deploy, an ops run — ends the
 * request in progress: its goal is its own task, not the last thing the
 * person asked for. A send that carried files but no words ends it too: the
 * round that follows answers the files, not the earlier question.
 */
export interface CodingRoundGoalMessage {
    id?: string;
    role?: string;
    content?: string;
    kind?: string;
    /**
     * True for a row the reader did not type in this composer: a
     * remote-control round, a goal continuation, an ACP mirror. It says
     * nothing about who wrote the words — a row the person typed on another
     * surface carries their own words and stays a request.
     */
    hostInitiated?: boolean;
    /**
     * True when the words in the row are the host's: a card action label, a
     * machine payload, a plan-gate command. Never the round's goal.
     */
    hostAuthored?: boolean;
    /**
     * True when the row opens a task of its own: the reader chose "start a
     * new task", so the backend fences the old task and the round it opens
     * is about something else. The request in progress ends there.
     */
    hostOpensOwnTask?: boolean;
    /**
     * The files the turn carried. A send with files but no words is a turn
     * of its own, so the request in progress ends there.
     */
    attachments?: Array<{ filePath?: string; fileName?: string; isImage?: boolean }>;
    /** Present only on a row that shows a process trail. */
    codingTimeline?: unknown[];
    /** Thoughts streamed before the first tool event; they are a trail too. */
    pendingCodingThoughts?: unknown[];
}

/**
 * A leading 〔…〕 marker says where a row came from. The host puts it in
 * front of a row the person did not type in this composer; the words after
 * it are the person's own request, typed on another surface.
 */
const ORIGIN_MARKER = /^\s*〔([^〕]*)〕\s*/;

/**
 * Origins whose text is the person's own words: the remote controller, the
 * editor (ACP Mode B) and the cloud console. Every other marker — a deploy
 * job, an ops task, a progress heartbeat — is the host speaking for itself,
 * and such a row is not a request.
 */
const PERSON_ORIGIN_MARKERS = ["远控", "云端", "VS Code / ACP"];

/** The origin marker of a row, or "" when it carries none. */
function originMarkerOf(text: string): string {
    const match = ORIGIN_MARKER.exec(String(text || ""));
    return match ? match[1].trim() : "";
}

/** True when the row carries a marker of a surface the person typed on. */
export function isPersonOriginText(text: string): boolean {
    const origin = originMarkerOf(text);
    if (!origin) return false;
    return PERSON_ORIGIN_MARKERS.some(marker => origin.startsWith(marker));
}

/**
 * The person's own words: the host's origin marker is not part of them.
 *
 * Only the markers we recognize as ours go. A person who typed a bracket of
 * their own (〔注〕帮我看看) keeps it — it is part of what they wrote, and
 * dropping it would change their request.
 */
function stripOriginMarker(text: string): string {
    const raw = String(text || "");
    if (!isPersonOriginText(raw)) return raw.trim();
    return raw.replace(ORIGIN_MARKER, "").trim();
}

/**
 * The remote controller's turn as the desktop agent receives it: an
 * instruction naming the attached files, then the person's own words under
 * "对方的话：". The instruction is the host's; the words are the person's.
 */
const REMOTE_ATTACHMENT_PROMPT_HEAD = "【远控附件】";
const REMOTE_PERSON_TEXT_MARKER = "对方的话：\n";
/** The counted header of the remote controller's file list. */
const REMOTE_ATTACHMENT_HEADER_PREFIX = "附件（";
const REMOTE_ATTACHMENT_HEADER_SUFFIX = "）：";
/** The uncounted header the controller writes on the phone. */
const REMOTE_ATTACHMENT_HEADER_PLAIN = "附件：";

/**
 * True when the line is the header of the remote file list. The counted
 * form reads "附件（3 个）："; the phone's own form reads "附件：".
 */
function isRemoteAttachmentHeader(line: string): boolean {
    const trimmed = line.trim();
    if (trimmed === REMOTE_ATTACHMENT_HEADER_PLAIN) return true;
    if (!trimmed.startsWith(REMOTE_ATTACHMENT_HEADER_PREFIX)) return false;
    if (!trimmed.endsWith(REMOTE_ATTACHMENT_HEADER_SUFFIX)) return false;
    const middle = trimmed
        .slice(REMOTE_ATTACHMENT_HEADER_PREFIX.length, trimmed.length - REMOTE_ATTACHMENT_HEADER_SUFFIX.length)
        .split(" ")
        .filter(Boolean)
        .join("");
    const count = middle.endsWith("个") ? middle.slice(0, -1) : middle;
    return count.length > 0 && Array.from(count).every(ch => ch >= "0" && ch <= "9");
}

/**
 * The person's words inside a remote controller's turn. A turn that carries
 * only the instruction carried files and no words.
 */
function stripRemoteInstruction(text: string): string {
    const raw = String(text || "");
    if (!raw.startsWith(REMOTE_ATTACHMENT_PROMPT_HEAD)) return raw;
    const marker = raw.indexOf(REMOTE_PERSON_TEXT_MARKER);
    if (marker < 0) return "";
    return raw.slice(marker + REMOTE_PERSON_TEXT_MARKER.length);
}

/**
 * The remote controller's file list at the end of a row. It is what was
 * attached, not what the person asked for, so the goal row leaves it out.
 *
 * Only a row the host composed carries such a list: a row with an origin
 * marker. A row the person typed in this composer keeps their own words,
 * even when they happen to look like a file list.
 */
function stripRemoteAttachmentList(text: string, hostComposed: boolean): string {
    if (!hostComposed) return text.trim();
    const lines = String(text || "").split("\n");
    for (let index = lines.length - 1; index >= 0; index--) {
        if (!isRemoteAttachmentHeader(lines[index])) continue;
        const rest = lines.slice(index + 1);
        if (!rest.every(line => line.trim().startsWith("- "))) continue;
        return lines.slice(0, index).join("\n").trim();
    }
    return text.trim();
}

/**
 * True when the row carried files and no words of the person's own: the
 * remote controller's file list, or its agent instruction with nothing
 * under it. Such a turn ends the request in progress — the round that
 * follows answers the files, not the earlier question.
 */
function isFilesOnlyTurn(text: string): boolean {
    const raw = String(text || "");
    if (!isPersonOriginText(raw)) {
        // Without a person-origin marker the row is either the host's remote
        // instruction (files attached, no words) or ordinary speech. Both
        // answers read off the head, and this predicate runs per user row per
        // flush — a path dump must not pay a full trim copy here.
        if (/^\s*$/.test(raw)) return false;
        if (/^\s*【远控附件】/.test(raw)) return !raw.includes(REMOTE_PERSON_TEXT_MARKER);
        return false;
    }
    const stripped = stripOriginMarker(raw).trim();
    if (!stripped) return false;
    if (stripped.startsWith(REMOTE_ATTACHMENT_PROMPT_HEAD)) {
        return !stripped.includes(REMOTE_PERSON_TEXT_MARKER);
    }
    const lines = stripped.split("\n");
    if (!isRemoteAttachmentHeader(lines[0])) return false;
    return lines.slice(1).every(line => line.trim().startsWith("- "));
}

/** How many cleaned request texts are kept. A transcript has few requests. */
const REQUEST_CACHE_MAX = 64;
/**
 * A request longer than this is a path dump. Its cache key is the whole
 * dump, so only a few of them are kept: the map outlives the transcript and
 * would otherwise hold megabytes of dropped requests.
 */
const REQUEST_CACHE_TEXT_MAX = 2000;
const REQUEST_CACHE_LONG_MAX = 4;
/**
 * The cache key is the raw request, so every kept entry pins the raw text
 * in memory. The budget is bounded by characters as well as by count, and a
 * request too big to hold is cleaned on demand instead of being kept.
 */
const REQUEST_CACHE_ENTRY_MAX = 64 * 1024;
const REQUEST_CACHE_BYTES_MAX = 256 * 1024;
/**
 * The goal row shows one line, so the cleaned request is cut here. The cache
 * then holds a short string instead of a path dump, and the DOM never gets
 * the whole request.
 */
const REQUEST_TEXT_MAX = 600;
/**
 * A bounded map from the raw request text to its cleaned form.
 *
 * The key is the raw text, so a kept entry pins it: the budget is bounded
 * by count and by characters, and an entry too big to hold is skipped
 * rather than kept.
 */
class RequestTextCache {
    private readonly entries = new Map<string, string>();
    private characters = 0;

    constructor(private readonly maxEntries: number) {}

    get(text: string): string | undefined {
        return this.entries.get(text);
    }

    set(text: string, cleaned: string): void {
        if (text.length > REQUEST_CACHE_ENTRY_MAX) return;
        while (this.entries.size >= this.maxEntries || this.characters + text.length > REQUEST_CACHE_BYTES_MAX) {
            const oldest = this.entries.keys().next();
            if (oldest.done) break;
            this.characters -= oldest.value.length;
            this.entries.delete(oldest.value);
        }
        this.entries.set(text, cleaned);
        this.characters += text.length;
    }
}

const requestTextCache = new RequestTextCache(REQUEST_CACHE_MAX);
const requestTextLongCache = new RequestTextCache(REQUEST_CACHE_LONG_MAX);

/**
 * The user's own words. The composer appends host blocks (the file-picker
 * block, routing notes) to the outgoing text, and the row in the transcript
 * can still carry them; the goal row must show what the person wrote.
 *
 * The transcript is rebuilt on every token flush, so the cleanup is cached
 * by content: the same request text is cleaned once, not once per flush.
 * Every request is cached, long ones too — the cache key is the row's own
 * string, so a path dump is kept as the KEY of its entry, not as the value.
 * That is why long requests get a cache of their own.
 */
export function codingRoundRequestText(raw: string): string {
    const text = String(raw || "");
    if (!text.trim()) return "";
    const long = text.length > REQUEST_CACHE_TEXT_MAX;
    const cache = long ? requestTextLongCache : requestTextCache;
    const cached = cache.get(text);
    if (cached !== undefined) return cached;
    // The origin marker is the host's annotation of where the words came
    // from; the goal names what the person asked for.
    const cleaned = stripUserTurnPromptArtifacts(
        stripRemoteAttachmentList(
            stripRemoteInstruction(stripOriginMarker(text)),
            isPersonOriginText(text),
        ),
    );
    const short = cleaned.length > REQUEST_TEXT_MAX
        ? cutAtRune(cleaned, REQUEST_TEXT_MAX - 1) + "\u2026"
        : cleaned;
    cache.set(text, short);
    return short;
}

/**
 * Host-written row kinds. None of them is something the person typed, so
 * none of them may become the goal. Most of them are no longer produced,
 * but an older transcript can still carry one — a saved guide receipt is a
 * user-role row holding host text.
 */
const HOST_REQUEST_KINDS = new Set([
    "guideInjection",
    "goalChecklist",
    "guideReceipt",
    "guideRejection",
    "taskContext",
    "chatTask",
]);

/** True when the row is something the person typed. */
function isUserRequestRow(message: CodingRoundGoalMessage): boolean {
    if (message.role !== "user") return false;
    // The host's own words: a card action label, a machine payload, a
    // plan-gate command. Nobody asked for those.
    if (message.hostAuthored) return false;
    if (message.kind && HOST_REQUEST_KINDS.has(message.kind)) return false;
    if (isHostGoalChecklistText(message.content || "")) return false;
    // A machine payload is not something the person typed. The local
    // transcript marks it host-written, but a mirrored transcript carries no
    // flags — the payload's own shape is the only signal there.
    if (isMachinePayloadText(message.content || "")) return false;
    // A /btw side query is not the round's goal. It is a question beside the
    // work, so the round it lands in keeps the request that came before it.
    // The kind is what marks it — the text alone cannot tell a side query
    // apart from a /btw the person sent as a real request (the new-task
    // page turns that one into a task of its own).
    if (message.kind === "btwQuery") return false;
    // A row the host wrote is not a request — unless the person typed it on
    // another surface (the remote controller, the editor, the cloud
    // console). Those rows carry the person's own words behind an origin
    // marker, and they are the request that started their round. Reading
    // them as host text would show the previous round's goal instead.
    if (message.hostInitiated && !isPersonOriginText(message.content || "")) return false;
    return true;
}

/**
 * Machine payloads the host injects into the running round: a structured-form
 * submit, a panel dismiss. They steer the round in progress.
 */
const MACHINE_PAYLOAD_PREFIX = /^__agent_view_/;

/** True when the row carries a machine payload. */
function isMachinePayloadText(text: string): boolean {
    const raw = String(text || "");
    if (MACHINE_PAYLOAD_PREFIX.test(raw)) return true;
    // The prefix is ^-anchored: only leading whitespace can hide it, so the
    // trim copy runs for those rows alone.
    return /^\s/.test(raw) && MACHINE_PAYLOAD_PREFIX.test(raw.trim());
}

/**
 * A host announcement and nothing else: the unattended-workflow round
 * ("【Horizon】"). It opens a round inside the session, not a task of its
 * own, so the request in progress still describes what the session is
 * about.
 *
 * Only a row that carries the announcement alone counts. A host task that
 * says more (a deploy, a file list, the person's own words behind the
 * marker) is a task of its own.
 */
function isHostAnnouncementText(text: string): boolean {
    const trimmed = String(text || "").trim();
    if (!trimmed.startsWith("【") || !trimmed.endsWith("】")) return false;
    return !trimmed.slice(1, -1).includes("】");
}

/**
 * True when a host row opens a task of its own instead of continuing the
 * round in progress.
 *
 * A host row is not always about the round the reader is in: a card action,
 * a plan-gate command, a steer and a checklist step belong to the round in
 * progress and keep its request. A deploy, an ops run or an MCP task is a
 * task of its own — the round it opens must not inherit the request that
 * happened to be in progress when it started.
 */
function hostRowOpensOwnTask(message: CodingRoundGoalMessage): boolean {
    // The reader chose to start a task of its own. The backend fences the
    // old task relation, so the round it opens is about something else and
    // must not inherit the request that happened to be in progress.
    if (message.hostOpensOwnTask) return true;
    // The host's own words inside the round: a card action, a plan-gate
    // command, a machine payload.
    if (!message.hostInitiated || message.hostAuthored) return false;
    // Bookkeeping inside the round: a guide injection, a task context, a
    // goal checklist, a /btw side query.
    if (message.kind && HOST_REQUEST_KINDS.has(message.kind)) return false;
    if (message.kind === "btwQuery") return false;
    // A goal continuation is the same goal, one step further.
    if (isHostGoalChecklistText(message.content || "")) return false;
    // A machine payload steers the round in progress. An older transcript
    // carries it without the host-written flag, so the payload itself is
    // what tells the two apart.
    if (isMachinePayloadText(message.content || "")) return false;
    // An announcement inside the session (the unattended-workflow round) is
    // bookkeeping: the round it opens is about the same work, so the
    // request in progress still describes it.
    if (isHostAnnouncementText(message.content || "")) return false;
    return true;
}

/**
 * Goal text per assistant row: the request that started that round.
 *
 * One pass over the transcript, and only the rows that show a trail get an
 * entry — a round without a trail has no goal row to fill.
 */
export function codingRoundGoalTexts(messages: readonly CodingRoundGoalMessage[]): Map<string, string> {
    return codingRoundGoalMaps(messages).goals;
}

/**
 * Assistant rows whose round a host opened on its own.
 *
 * Such a round shows no goal of its own: the request in progress must not
 * leak onto it, and a thinking paragraph must not be promoted to
 * manufacture one either — the deploy card above the trail already says
 * what the round is.
 */
export function codingRoundThoughtGoalBlocked(messages: readonly CodingRoundGoalMessage[]): Set<string> {
    return codingRoundGoalMaps(messages).thoughtGoalBlocked;
}

interface CodingRoundGoalMaps {
    goals: Map<string, string>;
    thoughtGoalBlocked: Set<string>;
}

function codingRoundGoalMaps(messages: readonly CodingRoundGoalMessage[]): CodingRoundGoalMaps {
    const goals = new Map<string, string>();
    const thoughtGoalBlocked = new Set<string>();
    // The raw request is kept until a round needs it: cleaning a request is
    // a regex pass, and the transcript is rebuilt on every token flush.
    let request = "";
    for (const message of messages) {
        if (!message) continue;
        if (message.role === "user") {
            if (!isUserRequestRow(message)) {
                // A host row. Some of them belong to the round in progress —
                // a card action, a plan-gate command, a steer, a checklist
                // step — and some open a task of their own, such as a deploy
                // or an ops run. The latter must not inherit the request in
                // progress: the round it opens is about something else.
                if (hostRowOpensOwnTask(message)) request = "";
                continue;
            }
            const raw = message.content || "";
            const hasFiles = !!message.attachments?.length;
            // A row with nothing but whitespace carries no request. It must
            // not wipe the previous goal either. The regex keeps a huge row
            // from paying a trim copy on every transcript pass.
            if (/^\s*$/.test(raw)) {
                // A send that carried files and no words is a turn of its
                // own. It ends the request in progress, so the round it
                // opens does not inherit a goal that is not its own.
                if (hasFiles) request = "";
                continue;
            }
            // A row with nothing but an attachment carries no typed request.
            // It ends the previous one, so the next round does not inherit a
            // goal that is not its own.
            if (hasFiles && !codingRoundRequestText(raw)) {
                request = "";
                continue;
            }
            // A remote turn lists its files in the row itself: the file list
            // and nothing else means the same thing as a local send that
            // carried only files.
            if (isFilesOnlyTurn(raw)) {
                request = "";
                continue;
            }
            request = raw;
            continue;
        }
        if (message.role !== "assistant") continue;
        const id = message.id || "";
        if (!id) continue;
        // A round shows a trail when it has coding rows or the thoughts it
        // streamed before the first tool event. A round without either has no
        // goal row to fill.
        const hasTrail = (message.codingTimeline && message.codingTimeline.length > 0)
            || (message.pendingCodingThoughts && message.pendingCodingThoughts.length > 0);
        if (!request) {
            // No request in progress: the round was opened by a host row, or
            // a files-only send ended the previous one. It shows no goal of
            // its own, so a thought must not be promoted to one either.
            if (hasTrail) thoughtGoalBlocked.add(id);
            continue;
        }
        if (!hasTrail) continue;
        const text = codingRoundRequestText(request);
        if (text) goals.set(id, text);
    }
    return { goals, thoughtGoalBlocked };
}
