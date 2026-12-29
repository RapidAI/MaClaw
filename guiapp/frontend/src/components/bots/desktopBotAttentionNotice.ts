// Pending user-confirmation / choice attention banner & soft audio chime for
// DesktopBotWorkspace. Surfaces MBot asks that require a human click (confirm,
// choice, secret) in a high-contrast floating banner at the top of the workspace
// with a subtle, debounced Web Audio chime so the user notices even while
// viewing another MBot or focusing elsewhere.

export interface PendingAskRunLike {
    run_id?: string;
    commitment_id?: string;
    waiting_for_user?: boolean;
    commitment_open_question?: string;
    commitment_pending_ask?: {
        question?: string;
        input_type?: string;
        secret_name?: string;
        options?: string[];
        handoff_answers?: boolean;
        asked_at?: string;
    };
}

export interface PendingAskMessageLike {
    id: string;
    role: 'user' | 'assistant';
    askResolved?: boolean;
    interaction?: { kind?: string };
    askUser?: {
        question?: string;
        inputType?: string;
        options?: string[];
        secretName?: string;
    };
}

export interface PendingAskBotLike {
    id: string;
    title: string;
}

export interface PendingAskCollabAssignmentLike {
    id: string;
    target_bot: string;
    state: string;
    task?: string;
    last_report?: string;
}

export interface PendingAskNotice {
    key: string;
    questionKey: string;
    botId: string;
    botTitle: string;
    question: string;
    optionCount: number;
    kind: 'confirm' | 'choice' | 'secret' | 'text';
}

function compactOneLine(raw: string, maxLen = 96): string {
    const cleaned = String(raw || '').replace(/\s+/g, ' ').trim();
    if (cleaned.length <= maxLen) return cleaned;
    return cleaned.slice(0, maxLen - 1) + '…';
}

function buildQuestionKey(botId: string, question: string): string {
    return `q:${botId}:${question.toLowerCase()}`;
}

export function dismissNoticeKeys(dismissedKeys: Set<string>, notice: PendingAskNotice): void {
    dismissedKeys.add(notice.key);
    if (notice.questionKey) dismissedKeys.add(notice.questionKey);
}

/**
 * Removes resolved `q:...` dedup keys from dismissedKeys / chimeKeys once no
 * bot currently has that pending question active, so a repeated question in a
 * later task (e.g. a second JD purchase 2 hours later) still surfaces the dark
 * banner and plays the chime.
 */
export function pruneResolvedNoticeKeys(params: {
    bots: PendingAskBotLike[];
    activeRunsByBot: Record<string, PendingAskRunLike[] | undefined>;
    messagesByBot: Record<string, PendingAskMessageLike[] | undefined>;
    collabAssignments?: PendingAskCollabAssignmentLike[];
    dismissedKeys: Set<string>;
    chimeKeys: Set<string>;
}): void {
    const { bots, activeRunsByBot, messagesByBot, collabAssignments = [], dismissedKeys, chimeKeys } = params;
    const liveQuestionKeys = new Set<string>();
    for (const bot of bots) {
        for (const row of activeRunsByBot[bot.id] || []) {
            if (!row || !row.waiting_for_user) continue;
            const ask = row.commitment_pending_ask;
            if (!ask || ask.handoff_answers) continue;
            const question = compactOneLine(ask.question || row.commitment_open_question || '');
            const optionCount = Array.isArray(ask.options) ? ask.options.length : 0;
            if (!question && optionCount === 0 && !ask.secret_name) continue;
            const kind = classifyAskKind(ask.input_type, optionCount, ask.secret_name);
            const displayQuestion = question || (kind === 'secret' ? '需要输入安全凭据' : '需要你的确认或选择');
            liveQuestionKeys.add(buildQuestionKey(bot.id, displayQuestion));
        }
        for (const msg of messagesByBot[bot.id] || []) {
            if (!msg || msg.role !== 'assistant' || msg.askResolved || !msg.askUser) continue;
            if (msg.interaction?.kind === 'native_handoff') continue;
            const question = compactOneLine(msg.askUser.question || '');
            const optionCount = Array.isArray(msg.askUser.options) ? msg.askUser.options.length : 0;
            if (!question && optionCount === 0 && !msg.askUser.secretName) continue;
            const kind = classifyAskKind(msg.askUser.inputType, optionCount, msg.askUser.secretName);
            const displayQuestion = question || (kind === 'secret' ? '需要输入安全凭据' : '需要你的确认或选择');
            liveQuestionKeys.add(buildQuestionKey(bot.id, displayQuestion));
        }
    }
    for (const a of collabAssignments) {
        if (!a || (a.state !== 'waiting_human' && a.state !== 'needs_login' && a.state !== 'held')) continue;
        const displayQuestion = collabAssignmentQuestion(a);
        liveQuestionKeys.add(buildQuestionKey(a.target_bot, displayQuestion));
    }
    for (const target of [dismissedKeys, chimeKeys]) {
        for (const key of Array.from(target)) {
            if (key.startsWith('q:') && !liveQuestionKeys.has(key)) {
                target.delete(key);
            }
        }
        // Bound long-running session memory for per-id keys as well.
        while (target.size > 200) {
            const oldest = target.values().next().value;
            if (oldest === undefined) break;
            target.delete(oldest);
        }
    }
}

function classifyAskKind(inputType?: string, optionCount = 0, secretName?: string): PendingAskNotice['kind'] {
    const t = String(inputType || '').trim().toLowerCase();
    if (t === 'secret' || t === 'secret_fill' || Boolean(secretName)) return 'secret';
    if (t === 'confirm') return 'confirm';
    if (t === 'choice' || t === 'multi_choice' || optionCount > 0) return 'choice';
    return 'text';
}

function collabAssignmentQuestion(a: PendingAskCollabAssignmentLike): string {
    const summary = compactOneLine(a.last_report || a.task || '', 72);
    if (summary) return summary;
    if (a.state === 'needs_login') return '需要你在桌面完成登录或验证';
    if (a.state === 'held') return '需要你确认后再开始执行';
    return '需要你的回复或确认';
}

/**
 * Picks the highest-priority pending user confirmation/choice across all MBots
 * that has not been dismissed yet. Skips desktop-takeover handoffs (which use
 * the dedicated handoffNotice banner).
 */
export function pickPendingAskNotice(params: {
    bots: PendingAskBotLike[];
    selectedBotId: string;
    activeRunsByBot: Record<string, PendingAskRunLike[] | undefined>;
    messagesByBot: Record<string, PendingAskMessageLike[] | undefined>;
    collabAssignments?: PendingAskCollabAssignmentLike[];
    dismissedKeys: Set<string>;
}): PendingAskNotice | null {
    const { bots, selectedBotId, activeRunsByBot, messagesByBot, collabAssignments = [], dismissedKeys } = params;
    const candidates: Array<PendingAskNotice & { priority: number }> = [];
    const coveredBots = new Set<string>();

    for (const bot of bots) {
        const runs = activeRunsByBot[bot.id] || [];
        let foundForBot = false;
        for (const row of runs) {
            if (!row || !row.waiting_for_user) continue;
            const ask = row.commitment_pending_ask;
            if (ask?.handoff_answers) continue;
            const question = compactOneLine(ask?.question || row.commitment_open_question || '');
            const optionCount = Array.isArray(ask?.options) ? ask!.options!.length : 0;
            const hasStructuredAsk = Boolean(ask && (question || optionCount > 0 || ask.secret_name));
            if (!hasStructuredAsk) continue;
            const kind = classifyAskKind(ask?.input_type, optionCount, ask?.secret_name);
            const displayQuestion = question || (kind === 'secret' ? '需要输入安全凭据' : '需要你的确认或选择');
            const key = `run-ask:${bot.id}:${row.commitment_id || row.run_id || ''}:${ask?.asked_at || displayQuestion}`;
            const questionKey = buildQuestionKey(bot.id, displayQuestion);
            if (dismissedKeys.has(key) || dismissedKeys.has(questionKey)) {
                continue;
            }
            candidates.push({
                key,
                questionKey,
                botId: bot.id,
                botTitle: bot.title,
                question: displayQuestion,
                optionCount,
                kind,
                // Prioritize background bots (user isn't looking at them) slightly
                // above the currently selected bot, though both surface clearly.
                priority: bot.id === selectedBotId ? 1 : 2,
            });
            foundForBot = true;
            coveredBots.add(bot.id);
            break;
        }
        if (foundForBot) continue;

        const msgs = messagesByBot[bot.id] || [];
        for (let i = msgs.length - 1; i >= 0; i--) {
            const msg = msgs[i];
            if (!msg || msg.role !== 'assistant' || msg.askResolved || !msg.askUser) continue;
            if (msg.interaction?.kind === 'native_handoff') continue;
            const question = compactOneLine(msg.askUser.question || '');
            const optionCount = Array.isArray(msg.askUser.options) ? msg.askUser.options.length : 0;
            if (!question && optionCount === 0 && !msg.askUser.secretName) continue;
            const kind = classifyAskKind(msg.askUser.inputType, optionCount, msg.askUser.secretName);
            const displayQuestion = question || (kind === 'secret' ? '需要输入安全凭据' : '需要你的确认或选择');
            const key = `msg-ask:${bot.id}:${msg.id}`;
            const questionKey = buildQuestionKey(bot.id, displayQuestion);
            if (dismissedKeys.has(key) || dismissedKeys.has(questionKey)) break;
            candidates.push({
                key,
                questionKey,
                botId: bot.id,
                botTitle: bot.title,
                question: displayQuestion,
                optionCount,
                kind,
                priority: bot.id === selectedBotId ? 1 : 2,
            });
            coveredBots.add(bot.id);
            break;
        }
    }

    for (const a of collabAssignments) {
        if (!a || (a.state !== 'waiting_human' && a.state !== 'needs_login' && a.state !== 'held')) continue;
        if (coveredBots.has(a.target_bot)) continue;
        const bot = bots.find(item => item.id === a.target_bot);
        if (!bot) continue;
        const displayQuestion = collabAssignmentQuestion(a);
        const key = `collab-ask:${a.id}:${a.state}:${displayQuestion}`;
        const questionKey = buildQuestionKey(bot.id, displayQuestion);
        if (dismissedKeys.has(key) || dismissedKeys.has(questionKey)) continue;
        candidates.push({
            key,
            questionKey,
            botId: bot.id,
            botTitle: bot.title,
            question: displayQuestion,
            optionCount: 0,
            kind: a.state === 'held' ? 'confirm' : 'text',
            priority: bot.id === selectedBotId ? 1 : 2,
        });
        coveredBots.add(bot.id);
    }

    if (candidates.length === 0) return null;
    candidates.sort((a, b) => b.priority - a.priority);
    const { priority: _p, ...best } = candidates[0];
    return best;
}

const CHIME_COOLDOWN_MS = 2500;
let lastChimeAt = 0;

export function resetAttentionChimeCooldownForTest(): void {
    lastChimeAt = 0;
}

/**
 * Plays a gentle two-tone notification chime via Web Audio API so the user
 * notices an MBot confirmation/choice/takeover even when focused elsewhere.
 * Debounced to avoid overlapping chimes when multiple bots update together.
 */
export function playDesktopBotAttentionChime(now = Date.now()): boolean {
    if (now - lastChimeAt < CHIME_COOLDOWN_MS) return false;
    if (typeof window === 'undefined') return false;
    const AudioContextCtor = window.AudioContext || (window as unknown as { webkitAudioContext?: typeof AudioContext }).webkitAudioContext;
    if (!AudioContextCtor) return false;
    try {
        const ctx = new AudioContextCtor();
        const scheduleNotes = () => {
            try {
                const t0 = ctx.currentTime + 0.01;
                const notes = [
                    { freq: 659.25, start: t0, dur: 0.12 },       // E5
                    { freq: 880.0, start: t0 + 0.09, dur: 0.16 }, // A5
                ];
                for (const note of notes) {
                    const osc = ctx.createOscillator();
                    const gain = ctx.createGain();
                    osc.type = 'sine';
                    osc.frequency.setValueAtTime(note.freq, note.start);
                    gain.gain.setValueAtTime(0.0001, note.start);
                    gain.gain.exponentialRampToValueAtTime(0.08, note.start + 0.018);
                    gain.gain.exponentialRampToValueAtTime(0.0001, note.start + note.dur);
                    osc.connect(gain);
                    gain.connect(ctx.destination);
                    osc.start(note.start);
                    osc.stop(note.start + note.dur + 0.02);
                }
                if (typeof ctx.close === 'function') {
                    setTimeout(() => { void ctx.close().catch(() => {}); }, 500);
                }
            } catch {
                if (typeof ctx.close === 'function') {
                    void ctx.close().catch(() => {});
                }
            }
        };
        lastChimeAt = now;
        if (ctx.state === 'suspended' && typeof ctx.resume === 'function') {
            void ctx.resume().then(scheduleNotes).catch(() => {
                if (typeof ctx.close === 'function') void ctx.close().catch(() => {});
            });
        } else {
            scheduleNotes();
        }
        return true;
    } catch {
        return false;
    }
}
