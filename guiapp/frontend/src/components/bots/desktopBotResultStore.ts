import { EventsOn } from '../../../wailsjs/runtime';
import { AckDesktopBotDelivery, PostDesktopBotCross, SpeakDesktopBotReply } from '../../../wailsjs/go/main/App';
import { desktopBotLine } from './desktopBotAck';
import { startDesktopBotSync } from './desktopBotSync';
import { desktopTurnFromPayload, isDesktopBotFiller } from './visibleDesktopTurn';
// botUnread registers the unread seed handlers (seen merge, adopt-if-unmarked,
// legacy raw) at its module init, but the workspace that imports it is a lazy
// chunk. This side-effect import loads it eagerly with the boot bindings, so
// the boot seed finds the handlers instead of skipping the seen merge and
// counting the seeded history as unread (2026-12-06).
import './botUnread';
import {
    appendDesktopBotReport,
    desktopBotCommandText,
    desktopBotControlText,
    applySupplementOutcomes,
    desktopBotFiles,
    desktopBotImages,
    desktopBotLocalPaths,
    dropPendingBotReply,
    markDesktopBotNotice,
    messagesForBot,
    notePendingBotDesktop,
    persistedBotMessages,
    personaForBot,
    saveBotMessages,
    settlePendingBotReply,
    takeDesktopBotCrossRun,
    type BotPhase,
    type DesktopBotAsk,
} from './desktopBots';

function oneLine(text: string): string {
    const line = text.trim().split(/\r?\n/).find(part => part.trim()) || '';
    const chars = Array.from(line.trim());
    if (chars.length <= 80) return chars.join('');
    return chars.slice(0, 80).join('');
}

// noteDeliveryPipeline reports one delivery-chain decision to the per-bot
// pipeline log through the diagnostic bridge. The ack chain's decisive steps
// happen here in the renderer; without them the per-bot log showed Hub's
// safeguard say with no trace of why the ack never left the page. Content is
// never included — run/request ids and reasons only.
const deliveryPipelineNoted = new Set<string>();

export function noteDeliveryPipeline(botId: string, stage: string, fields: { run?: string; request?: string; reason?: string; detail?: string }, once = true) {
    const key = [botId, stage, fields.run || '', fields.reason || ''].join('\0');
    if (once) {
        if (deliveryPipelineNoted.has(key)) return;
        deliveryPipelineNoted.add(key);
        if (deliveryPipelineNoted.size > 400) deliveryPipelineNoted.clear();
    }
    const log = (window as unknown as { go?: { main?: { App?: { LogFrontendDiagnostic?: (payload: Record<string, string>) => void } } } })?.go?.main?.App?.LogFrontendDiagnostic;
    if (typeof log !== 'function') return;
    try {
        void Promise.resolve(log({ tag: 'bot-pipeline', bot: botId, stage, run: fields.run || '', request: fields.request || '', reason: fields.reason || '', detail: fields.detail || '' })).catch(() => undefined);
    } catch {
        // Logging never breaks the delivery path it observes.
    }
}

function reportedTurnPhase(data: Record<string, unknown>): BotPhase | undefined {
    const phase = String(data.phase || data.Phase || '').trim();
    if (phase === 'execute' || phase === 'plan') return phase;
    return undefined;
}

export function reportDesktopBotCrossResult(userId: string, botId: string, text: string) {
    const run = takeDesktopBotCrossRun(userId, botId);
    const body = (text || '').trim();
    if (!run || !body) return;
    markDesktopBotNotice(userId, `${run.noteId}:result:${botId}`);
    void PostDesktopBotCross(botId, 'result', '', body, '', run.noteId).then(posted => {
        const id = String(posted?.notes?.[0]?.id || '').trim();
        if (id) markDesktopBotNotice(userId, `${id}:target`);
    }).catch(() => undefined);
}

export function desktopBotRecentChat(ownerId: string, botId: string): string[] {
    return messagesForBot(ownerId, botId)
        .filter(item => !item.pending && (item.content || '').trim())
        .slice(-6)
        .map(item => `${item.role === 'user' ? '你' : '我'}: ${oneLine(item.content).slice(0, 160)}`);
}

let resultLang = 'en';
export function setDesktopBotResultLang(lang: string) {
    if (lang) resultLang = lang;
}

export function rewordFailedTurn(userId: string, botId: string, messageId: string, shown: string, cause: string) {
    if (!messageId || !shown) return;
    const stored = messagesForBot(userId, botId);
    const idx = stored.findIndex(item => item.id === messageId);
    const earlier = stored.slice(0, idx < 0 ? stored.length : idx).reverse().find(item => item.role === 'user')?.content || '';
    const recent = desktopBotRecentChat(userId, botId).slice(0, -1);
    void desktopBotLine(runWasInterrupted(cause) ? 'interrupted' : 'error', {
        lang: resultLang,
        message: oneLine(earlier).slice(0, 160),
        persona: personaForBot(userId, botId),
        recent,
        status: { stop_reason: oneLine(cause).slice(0, 240), last_task: oneLine(earlier).slice(0, 160) || undefined },
    }, shown).then(line => {
        if (!line || line === shown) return;
        const now = messagesForBot(userId, botId);
        if (!now.some(item => item.id === messageId && item.content === shown)) return;
        saveBotMessages(userId, botId, now.map(item => item.id === messageId ? { ...item, content: line } : item));
    });
}

export function runWasInterrupted(raw: string): boolean {
    return /interrupted|service restarted|中断|中斷|被打断|重启/i.test(raw || '');
}

export type DesktopBotScreenEvent = { url: string; reported: boolean; userControl: boolean; reason: string; cleared: boolean; takeover: boolean };

// takeoverBit reads the structured "a human has to take over the desktop"
// flag. The server sends a boolean; an older peer may send the metadata
// value it came from, "1" or "true".
function takeoverBit(...values: unknown[]): boolean {
    for (const value of values) {
        if (value === true) return true;
        if (typeof value === 'string') {
            const text = value.trim().toLowerCase();
            if (text === '1' || text === 'true') return true;
        }
    }
    return false;
}

export function screenOf(data: Record<string, unknown>): DesktopBotScreenEvent {
    const url = String(data.novnc_url || data.NovncURL || data.desktop_handoff_url || data.DesktopHandoffURL || '');
    const reported = ['user_control', 'desktop_user_control', 'UserControl', 'DesktopUserControl', 'desktop_handoff', 'DesktopHandoff'].some(key => Object.prototype.hasOwnProperty.call(data, key));
    const userControl = data.user_control === true || data.desktop_user_control === true || data.UserControl === true || data.DesktopUserControl === true || data.desktop_handoff === true || data.DesktopHandoff === true;
    const reason = String(data.attention_reason || data.desktop_attention_reason || data.AttentionReason || '').trim();
    const attentionId = String(data.attention_id || data.AttentionID || data.run_id || data.RunID || data.request_id || data.RequestID || '').trim();
    const cleared = data.cleared === true || data.Cleared === true;
    // The takeover bit is the structured signal: this turn needs a person on
    // the computer. The free-text wording stays a fallback.
    const takeover = takeoverBit(data.desktop_ask_user_takeover, data.ask_user_takeover, data.DesktopAskUserTakeover, data.AskUserTakeover);
    return { url, reported, userControl, reason, cleared, takeover };
}

export function askFrom(data: Record<string, unknown>): DesktopBotAsk | undefined {
    const inputType = String(data.ask_user_input_type || data.AskUserInputType || '').trim();
    const secretName = String(data.ask_user_secret_name || data.AskUserSecretName || '').trim();
    const question = String(data.ask_user_question || data.AskUserQuestion || '').trim();
    let options: string[] | undefined;
    const raw = data.ask_user_options_json ?? data.AskUserOptionsJSON;
    if (typeof raw === 'string' && raw.trim()) {
        try {
            const parsed = JSON.parse(raw) as unknown;
            if (Array.isArray(parsed)) {
                const kept = parsed.map(item => String(item).trim()).filter(item => item !== '' && !isDesktopBotFiller(item));
                if (kept.length) options = kept;
            }
        } catch {
            options = undefined;
        }
    }
    // The takeover bit is the structured "a human has to take over the
    // desktop" mark. It rides with the ask, so a row that keeps the ask
    // also keeps the bit.
    const takeover = takeoverBit(data.ask_user_takeover, data.desktop_ask_user_takeover, data.AskUserTakeover, data.DesktopAskUserTakeover);
    if (!inputType && !secretName && !question && !(options && options.length)) return undefined;
    return { inputType, secretName, question, options, takeover: takeover || undefined };
}


const DESKTOP_DELIVERY_ACKED_LIMIT = 512;
const desktopDeliveryAcked = new Set<string>();
const desktopDeliveryAcking = new Set<string>();

function rememberDesktopDeliveryAcked(key: string): void {
    desktopDeliveryAcked.add(key);
    // Runs stay in memory for the whole desktop session; keep only the most
    // recently acknowledged deliveries so confirmations cannot grow forever.
    while (desktopDeliveryAcked.size > DESKTOP_DELIVERY_ACKED_LIMIT) {
        const oldest = desktopDeliveryAcked.values().next().value;
        if (oldest === undefined) break;
        desktopDeliveryAcked.delete(oldest);
    }
}

function desktopDeliveryAckKey(userId: string, botId: string, runId: string): string {
    return `${userId.trim()}\0${botId.trim()}\0${runId.trim()}`;
}

export function clientMessageIDFrom(data: Record<string, unknown>): string {
    return String(data.client_message_id || data.ClientMessageID || '').trim();
}

export function runIDFrom(data: Record<string, unknown>): string {
    return String(data.run_id || data.RunID || '').trim();
}

// The backend event is only a transport. Hub's delivered mark is written
// after this transcript write, so a reload before the listener runs cannot
// make Hub forget a result nobody saw.
export function confirmDesktopBotDelivery(botId: string, runId: string, userId = '') {
    botId = (botId || '').trim();
    runId = (runId || '').trim();
    if (!botId || !runId) return;
    const key = desktopDeliveryAckKey(userId, botId, runId);
    if (desktopDeliveryAcked.has(key) || desktopDeliveryAcking.has(key)) return;
    desktopDeliveryAcking.add(key);
    noteDeliveryPipeline(botId, 'delivery_ack_send', { run: runId });
    void AckDesktopBotDelivery(botId, runId)
        .then(() => { rememberDesktopDeliveryAcked(key); })
        .catch(err => {
            noteDeliveryPipeline(botId, 'delivery_ack_send', { run: runId, reason: 'binding_failed', detail: String(err || '').slice(0, 120) }, false);
        })
        .finally(() => { desktopDeliveryAcking.delete(key); });
}

export function desktopBotRunPersisted(userId: string, botId: string, requestId: string, runId: string): boolean {
    const request = (requestId || '').trim();
    const run = (runId || '').trim();
    if (!run) return false;
    // The pending intake row often already carries requestId before the run
    // finishes. That is not the result. Ack only once the durable transcript
    // has a settled row carrying this delivery's run/result key.
    return persistedBotMessages(userId, botId).some(item => {
        if (item.pending === true) return false;
        // Run id is the strongest key once present. A result written by an
        // older build may predate runId on transcript rows; its exact client
        // message id is still enough to recognise the durable copy and avoid
        // re-answering it forever after upgrade.
        if (item.runId === run) return true;
        return !!request && !item.runId && item.requestId === request;
    });
}

export function confirmDesktopBotDeliveryIfPersisted(userId: string, botId: string, requestId: string, runId: string, allowInvisible = false) {
    if (!runId) return;
    if (!allowInvisible && !desktopBotRunPersisted(userId, botId, requestId, runId)) {
        // THE ack-loss signature: the result is on screen, yet the persisted
        // check cannot see it (memory-only transcript after a quota failure,
        // or a row written without this run id), so Hub never learns the
        // delivery and its safeguard says the result again two minutes on.
        noteDeliveryPipeline(botId, 'delivery_ack_skip', { run: runId, request: requestId, reason: 'not_persisted' }, false);
        return;
    }
    confirmDesktopBotDelivery(botId, runId, userId);
}

let desktopBotResultBound = false;

export function bindDesktopBotResultStore() {
    if (desktopBotResultBound) return;
    desktopBotResultBound = true;
    startDesktopBotSync();
    EventsOn('ai-assistant-response', handleDesktopBotResult);
    EventsOn('desktop-bot-view', handleDesktopBotView);
    EventsOn('desktop-bot-report', handleDesktopBotReport);
    EventsOn('desktop-bot-supplement-state', handleDesktopBotSupplementState);
}

export function handleDesktopBotSupplementState(payload: unknown) {
    let data: Record<string, unknown>;
    try {
        data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
    } catch {
        return;
    }
    if (!data || typeof data !== 'object') return;
    const sessionKey = String(data.session_key || data.SessionKey || '');
    const split = sessionKey.lastIndexOf(':');
    const botId = String(data.bot_id || data.BotID || '').trim() || (split > 0 ? sessionKey.slice(split + 1) : '');
    if (!botId) return;
    const userId = split > 0 ? sessionKey.slice(0, split) : '';
    if (!userId) return;
    const runId = String(data.run_id || data.RunID || '').trim();
    if (!runId) return;
    const items = Array.isArray(data.items) ? data.items as Array<{ id?: string; state?: string; content?: string }> : [];
    applySupplementOutcomes(userId, botId, runId, items);
}

export function handleDesktopBotView(payload: unknown) {
    let data: Record<string, unknown>;
    try {
        data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
    } catch {
        return;
    }
    if (!data || typeof data !== 'object') return;
    const requestId = String(data.request_id || data.RequestID || '');
    if (!requestId.startsWith('desktop-bot-')) return;
    const sessionKey = String(data.session_key || data.SessionKey || '');
    const split = sessionKey.lastIndexOf(':');
    if (split <= 0) return;
    const screen = screenOf(data);
    if (screen.cleared || (!screen.userControl && screen.reason === '')) return;
    notePendingBotDesktop(sessionKey.slice(0, split), sessionKey.slice(split + 1), {
        handoffUrl: screen.url,
        userControl: screen.userControl,
        attentionReason: screen.reason,
        reported: screen.reported,
        requestId,
    });
}

function conversationFrom(data: Record<string, unknown>): string | undefined {
    const session = String(data.conversation || data.Conversation || '').trim();
    return session || undefined;
}

export function handleDesktopBotResult(payload: unknown) {
    let data: Record<string, unknown>;
    try {
        data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
    } catch {
        return;
    }
    if (!data || typeof data !== 'object') return;
    const requestId = String(data.request_id || data.RequestID || '');
    if (!requestId.startsWith('desktop-bot-')) return;
    const sessionKey = String(data.session_key || data.SessionKey || '');
    const split = sessionKey.lastIndexOf(':');
    if (split <= 0) return;
    const result = responseText(settledVisiblePayload(data));
    const screen = screenOf(data);
    const attached = attachedFiles(data, result.failed);
    const resultUser = sessionKey.slice(0, split);
    const resultBot = sessionKey.slice(split + 1);
    const images = result.failed ? undefined : imagesFrom(data);
    const shotPaths = result.failed ? undefined : shotPathsFrom(data);
    const attachmentIds = result.failed ? undefined : attachmentIdsFrom(data);
    const ask = askFrom(data);
    const correlationId = clientMessageIDFrom(data) || requestId;
    const runId = runIDFrom(data);
    if (!turnHasVisibleResult(result, ask, images, shotPaths, attached, attachmentIds)) {
        dropPendingBotReply(resultUser, resultBot, correlationId);
        // An intentionally silent terminal turn is still consumed. There is no
        // user-visible result to lose, so it can be acked without a transcript row.
        confirmDesktopBotDeliveryIfPersisted(resultUser, resultBot, correlationId, runId, true);
        return;
    }
    const shown = sentenceForTurn(result, ask);
    let settledId = settlePendingBotReply(resultUser, resultBot, {
        content: shown,
        failed: result.failed,
        handoffUrl: screen.userControl || screen.reason ? screen.url : '',
        userControl: screen.userControl,
        takeover: screen.takeover,
        attentionReason: screen.reason,
        askUser: ask,
        requestId: correlationId,
        images,
        shotPaths,
        attachmentIds,
        files: attached.files,
        localPaths: attached.localPaths,
        runId: runId || undefined,
        conversation: conversationFrom(data),
    });
    if (!settledId) {
        // No pending row owns this result: a continuation's turn settles the
        // moment the run resumes, so its later pause/finish arrives with
        // nothing pending. Dropping it here lost both the payment handoff's
        // metadata (no takeover button, 2026-12-04) and the final shopping
        // summary after hand-back. Append it as a new row instead; the
        // append dedupes on requestId/runId, so a doubly-delivered result
        // still lands once.
        appendDesktopBotReport(resultUser, resultBot, {
            content: shown,
            failed: result.failed,
            handoffUrl: screen.userControl || screen.reason ? screen.url : '',
            userControl: screen.userControl,
            takeover: screen.takeover,
            attentionReason: screen.reason,
            askUser: ask,
            requestId: correlationId,
            images,
            shotPaths,
            attachmentIds,
            files: attached.files,
            localPaths: attached.localPaths,
            phase: 'execute',
            runId: runId || undefined,
            conversation: conversationFrom(data),
        });
        settledId = 'appended';
    }
    // The workspace may have won the same event and already written this row.
    // Either way, acknowledgement happens only after the shared transcript
    // contains the result (settlePendingBotReply is synchronous). A failed
    // turn is special: the workspace may replace the raw failure with a
    // persona-written line after all listeners run. Defer that recheck to the
    // next task so an overwritten still-pending row is not acked as visible.
    if (result.failed && !ask && typeof window !== 'undefined') {
        window.setTimeout(() => confirmDesktopBotDeliveryIfPersisted(resultUser, resultBot, correlationId, runId), 0);
    } else {
        confirmDesktopBotDeliveryIfPersisted(resultUser, resultBot, correlationId, runId);
    }
    // Voice readback: the backend speaks `spoken` only when
    // bot_voice_readback_enabled + tts_enabled are both on, so calling here
    // unconditionally costs one no-op binding call when it is off. Option
    // cards keep the bubble empty by design, so their question and choices
    // are spoken instead — a hands-free user still hears and can answer.
    const spoken = shown || spokenForAskCard(ask);
    if (settledId && spoken) void SpeakDesktopBotReply(spoken).catch(() => {});
    if (!result.silent) reportDesktopBotCrossResult(resultUser, resultBot, result.content);
    if (result.failed && !ask && settledId) rewordFailedTurn(resultUser, resultBot, settledId, shown, String(result.content || ''));
}

export function handleDesktopBotReport(payload: unknown) {
    let data: Record<string, unknown>;
    try {
        data = (typeof payload === 'string' ? JSON.parse(payload) : payload) as Record<string, unknown>;
    } catch {
        return;
    }
    if (!data || typeof data !== 'object') return;
    const schedule = data.schedule_report === true || data.ScheduleReport === true;
    const delivery = data.delivery_report === true || data.DeliveryReport === true;
    if (!schedule && !delivery) return;
    const requestId = String(data.request_id || data.RequestID || '');
    if (schedule && !requestId.startsWith('desktop-bot-sched-')) return;
    if (delivery && !requestId.startsWith('desktop-bot-deliver-')) return;
    const sessionKey = String(data.session_key || data.SessionKey || '');
    const split = sessionKey.lastIndexOf(':');
    if (split <= 0) return;
    const result = responseText(data);
    const screen = screenOf(data);
    const attached = attachedFiles(data, result.failed);
    const images = result.failed ? undefined : imagesFrom(data);
    const shotPaths = result.failed ? undefined : shotPathsFrom(data);
    const attachmentIds = result.failed ? undefined : attachmentIdsFrom(data);
    const ask = askFrom(data);
    const reportUser = sessionKey.slice(0, split);
    const reportBot = sessionKey.slice(split + 1);
    const correlationId = delivery ? clientMessageIDFrom(data) : '';
    const resultRequestId = correlationId || requestId;
    const runId = runIDFrom(data);
    if (!turnHasVisibleResult(result, ask, images, shotPaths, attached, attachmentIds)) {
        if (delivery) confirmDesktopBotDeliveryIfPersisted(reportUser, reportBot, resultRequestId, runId, true);
        return;
    }
    const sentence = sentenceForTurn(result, ask);
    // A machine-written round carries engine text as its task (a timer's
    // action, with the ssh line in it). It is never quoted as the person's
    // request (2026-12-06).
    const machineInput = data.control_input === true || data.ControlInput === true;
    const deliveryTask = machineInput ? '' : String(data.task || data.Task || '');
    const patch = {
        content: delivery ? deliveryAnswering(sentence, deliveryTask, messagesForBot(reportUser, reportBot), correlationId) : sentence,
        failed: result.failed,
        handoffUrl: screen.userControl || screen.reason ? screen.url : '',
        userControl: screen.userControl,
        takeover: screen.takeover,
        attentionReason: screen.reason,
        askUser: ask,
        requestId: resultRequestId,
        images,
        shotPaths,
        attachmentIds,
        files: attached.files,
        localPaths: attached.localPaths,
        phase: reportedTurnPhase(data),
        runId: runId || undefined,
        conversation: conversationFrom(data),
    };
    // A pulled delivery can belong to a pending bubble this page wrote before
    // a reload. The original client message id is exact correlation; only when
    // no such pending row exists is this an out-of-band report appended as a
    // new assistant message.
    const settled = correlationId ? settlePendingBotReply(reportUser, reportBot, { ...patch, content: sentence }) : '';
    if (!settled) appendDesktopBotReport(reportUser, reportBot, patch);
    if (delivery) confirmDesktopBotDeliveryIfPersisted(reportUser, reportBot, resultRequestId, runId);
}

export function imagesFrom(data: Record<string, unknown>) {
    return desktopBotImages(data.desktop_images ?? data.DesktopImages);
}

export function shotPathsFrom(data: Record<string, unknown>) {
    return desktopBotLocalPaths(data.desktop_shot_paths ?? data.DesktopShotPaths);
}

export function attachmentIdsFrom(data: Record<string, unknown>) {
    const raw = data.desktop_attachment_ids ?? data.DesktopAttachmentIDs;
    if (!Array.isArray(raw)) return undefined;
    const ids = raw.map(item => String(item || '').trim()).filter(id => /^[A-Za-z0-9_.:-]{1,80}$/.test(id));
    return ids.length ? ids : undefined;
}

function filesFrom(data: Record<string, unknown>) {
    return desktopBotFiles(data.desktop_files ?? data.DesktopFiles);
}

function localPathsFrom(data: Record<string, unknown>) {
    return desktopBotLocalPaths(data.local_file_paths ?? data.LocalFilePaths ?? data.local_file_path ?? data.LocalFilePath);
}

export function attachedFiles(data: Record<string, unknown>, failed: boolean) {
    if (failed) return { localPaths: undefined, files: undefined };
    const localPaths = localPathsFrom(data);
    return { localPaths, files: localPaths?.length ? undefined : filesFrom(data) };
}

function desktopTurnHasAttachment(images: unknown[] | undefined, shotPaths: string[] | undefined, attached: { files?: unknown[]; localPaths?: string[] }, attachmentIds?: string[]) {
    return (images && images.length > 0) || (shotPaths && shotPaths.length > 0) || (attachmentIds && attachmentIds.length > 0) || (attached.files && attached.files.length > 0) || (attached.localPaths && attached.localPaths.length > 0);
}

// settledVisiblePayload keeps a finished sentence that arrived only as text
// or ack. The visible layer reads send_to_user; without this copy a settled
// chat is silent, the pending bubble is deleted, and the stock start line
// is what remains. A named run is not rewritten: its sentence is send_to_user.
export function settledVisiblePayload(payload: Record<string, unknown>): Record<string, unknown> {
    const runId = String(payload.run_id || payload.RunID || '').trim();
    if (runId) return payload;
    const send = String(payload.send_to_user ?? payload.SendToUser ?? '').trim();
    if (send) return payload;
    const ack = String(payload.ack || payload.Ack || '').trim();
    if (!ack || isDesktopBotFiller(ack)) return payload;
    return { ...payload, send_to_user: ack };
}

export function responseText(payload: Record<string, unknown>) {
    const view = desktopTurnFromPayload(payload);
    return { content: view.sentence, failed: view.failed, silent: !view.bubble };
}

export function askKeepsTurn(ask: DesktopBotAsk | undefined): boolean {
    if (!ask) return false;
    const questionText = (ask.question || '').trim();
    if (questionText && !isDesktopBotFiller(questionText)) return true;
    if ((ask.secretName || '').trim()) return true;
    return choiceLine(ask) !== '';
}

function choiceLine(ask: DesktopBotAsk | undefined): string {
    return (ask?.options || [])
        .map(item => (item || '').trim())
        .filter(item => item && !isDesktopBotFiller(item))
        .join('\n');
}

export function sentenceForTurn(result: { content: string; failed?: boolean }, ask: DesktopBotAsk | undefined): string {
    if (result.content && !result.failed) return result.content;
    // Option-inquiry cards own the prompt + lettered choices; keep the bubble
    // free so the gray card under the message matches the Grok-style UX.
    if (!result.failed && ask?.options && ask.options.length > 0) {
        return '';
    }
    const question = (ask?.question || '').trim();
    if (question && !isDesktopBotFiller(question)) return question;
    if (!result.failed) {
        const choices = choiceLine(ask);
        if (choices) return choices;
        const secret = (ask?.secretName || '').trim();
        if (secret && !isDesktopBotFiller(secret)) return secret;
    }
    return result.content || '';
}

/** What voice readback says when the bubble is empty by design: option-inquiry
 *  cards own the prompt + lettered choices on screen, so voice speaks the
 *  question and its options — the user can then answer by voice. */
function spokenForAskCard(ask: DesktopBotAsk | undefined): string {
    if (!ask?.options?.length) return '';
    const question = (ask.question || '').trim();
    const head = question && !isDesktopBotFiller(question) ? question : '';
    return [head, choiceLine(ask)].filter(Boolean).join('\n');
}

export function turnHasVisibleResult(result: { silent: boolean }, ask: DesktopBotAsk | undefined, images: unknown[] | undefined, shotPaths: string[] | undefined, attached: { files?: unknown[]; localPaths?: string[] }, attachmentIds?: string[]) {
    return !result.silent || askKeepsTurn(ask) || desktopTurnHasAttachment(images, shotPaths, attached, attachmentIds);
}

/**
 * A delivered result belongs to the run that produced it, not to whatever the
 * person said last. When its own request is not the latest thing they said,
 * the result names that request, so a run started elsewhere (another window, a
 * script, a missed result) never reads as the answer to the newest message.
 */
/**
 * A delivered result belongs to the run that produced it, not to whatever the
 * person said last. When its own request is not the latest thing they said,
 * the result names that request.
 *
 * The request is named in the person's own words. The task the delivery
 * carries is the host's rewording of it — the intake turned "从hugging face
 * 找一篇热门论文，做成图文综述后，发到csdn" into "从 Hugging Face 的热门论文中
 * 挑选一篇（选当下最热门的一篇），围绕它写一篇带插图的图文综述，并发布到
 * CSDN。" — and a person must never read the host's wording as their own
 * sentence (2026-12-06, Bot 4 的 CSDN 综述：聊天里冒出一行人没写过的说明).
 */
export function deliveryAnswering(sentence: string, task: string, messages: Array<{ id?: string; role: string; content: string; requestId?: string; ack?: boolean }>, correlationId?: string): string {
    const asked = oneLineTask(task);
    if (!asked || !sentence || desktopBotControlText(asked)) return sentence;
    // A command is not a request. Quoting it would put the whole ssh line
    // and the key path into the chat (2026-12-06).
    if (desktopBotCommandText(asked)) return sentence;
    const lastUser = lastUserMessage(messages);
    // The request that started this run is known by its client message id.
    // When the person made it in this chat, their own words name it.
    const id = (correlationId || '').trim();
    if (id) {
        const own = userWordsForRequest(messages, id);
        if (!own) {
            // The request was not made in this chat. The only name this chat
            // has for it is the host's rewording, and that is not shown.
            return sentence;
        }
        if (lastUser && sameMessage(lastUser, own)) return sentence;
        const ownLine = oneLineTask(own.content);
        if (!ownLine) return sentence;
        return quoteRequest(ownLine, sentence);
    }
    // No client message id to correlate with (an older build). The task may
    // still be the person's own words when they are in this chat; anything
    // else is the host's wording and stays off the screen.
    if (lastUser && oneLineTask(lastUser.content) === asked) return sentence;
    const own = messages.find(item => item.role === 'user' && oneLineTask(item.content) === asked);
    if (!own) return sentence;
    return quoteRequest(asked, sentence);
}

function quoteRequest(request: string, sentence: string): string {
    const quoted = request.length > 40 ? `${request.slice(0, 40)}…` : request;
    return `「${quoted}」\n${sentence}`;
}

function lastUserMessage(messages: Array<{ id?: string; role: string; content: string; requestId?: string }>): { id?: string; role: string; content: string; requestId?: string } | undefined {
    for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i].role === 'user') return messages[i];
    }
    return undefined;
}

// userWordsForRequest finds the person's own words for a turn. The durable
// client message id sits on the run's bubble - it is the idempotency key
// Hub and MaClawSrv use - and not on the person's own row, so the request
// is the user line that bubble answers. Only this turn's own lines (its
// ack bubble) may sit between them: another turn's bubble in between
// means those words belong to a different request, and a queued request
// has no line of its own in this chat yet.
function userWordsForRequest(
    messages: Array<{ id?: string; role: string; content: string; requestId?: string; ack?: boolean }>,
    id: string,
): { id?: string; role: string; content: string; requestId?: string } | undefined {
    const direct = messages.find(item => item.role === 'user' && (item.requestId || '').trim() === id);
    if (direct) return direct;
    const turn = messages.findIndex(item => item.role !== 'user' && (item.requestId || '').trim() === id);
    if (turn < 0) return undefined;
    for (let i = turn - 1; i >= 0; i--) {
        const item = messages[i];
        if (item.role === 'user') return item;
        if (!item.ack && (item.requestId || '').trim() !== id) return undefined;
    }
    return undefined;
}

// sameMessage reports that two transcript rows are the same turn of the
// conversation. The rows carry an id once they are stored; a transcript
// without ids still has to tell the latest message from an earlier one.
function sameMessage(
    a: { id?: string; role: string; content: string },
    b: { id?: string; role: string; content: string },
): boolean {
    if (a.id && b.id) return a.id === b.id;
    return a.role === b.role && oneLineTask(a.content) === oneLineTask(b.content);
}

function oneLineTask(text: string): string {
    return (text || '').replace(/\s+/g, ' ').trim();
}
