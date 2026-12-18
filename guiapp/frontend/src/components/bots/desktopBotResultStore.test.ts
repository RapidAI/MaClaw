// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { confirmDesktopBotDelivery, confirmDesktopBotDeliveryIfPersisted, handleDesktopBotReport, handleDesktopBotResult } from './desktopBotResultStore';
import { saveBotMessages, messagesForBot, messageNeedsComputerTakeover, resetDesktopBotTranscriptMemoryForTest, type DesktopBotMessage } from './desktopBots';

const speak = vi.hoisted(() => ({ fn: vi.fn((..._args: unknown[]) => Promise.resolve()) }));
const ack = vi.hoisted(() => ({ fn: vi.fn((..._args: unknown[]) => Promise.resolve()) }));

vi.mock('../../../wailsjs/go/main/App', () => ({
    SpeakDesktopBotReply: (...args: unknown[]) => speak.fn(...args),
    AckDesktopBotDelivery: (...args: unknown[]) => ack.fn(...args),
    WriteDesktopBotAck: () => Promise.resolve(''),
    PostDesktopBotCross: () => Promise.resolve({}),
}));

vi.mock('../../../wailsjs/runtime', () => ({
    EventsOn: () => () => {},
    EventsOff: () => {},
}));

function pendingReply(requestId: string): DesktopBotMessage {
    return { id: 'm1', role: 'assistant', content: '', pending: true, requestId } as DesktopBotMessage;
}

function resultPayload(requestId: string, sendToUser: string) {
    return {
        request_id: requestId,
        session_key: 'alice:bot_1',
        send_to_user: sendToUser,
        text: sendToUser,
        run_id: 'run_1',
    };
}

beforeEach(() => {
    localStorage.clear();
    resetDesktopBotTranscriptMemoryForTest();
    speak.fn.mockClear();
    ack.fn.mockClear();
});

describe('desktop bot voice readback', () => {
    it('speaks the exact bubble text once the reply settles', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-r1')]);
        handleDesktopBotResult(resultPayload('desktop-bot-r1', '做好了。'));
        expect(messagesForBot('alice', 'bot_1')[0]?.content).toBe('做好了。');
        expect(speak.fn).toHaveBeenCalledTimes(1);
        expect(speak.fn).toHaveBeenCalledWith('做好了。');
    });

    it('keeps a settled sentence that arrived only as text, and starts no run', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-hi')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-hi',
            session_key: 'alice:bot_1',
            text: '过程记录',
            ack: '在的，说吧。',
        });
        const stored = messagesForBot('alice', 'bot_1');
        expect(stored).toHaveLength(1);
        expect(stored[0]?.content).toBe('在的，说吧。');
        expect(stored[0]?.pending).toBe(false);
        expect(stored[0]?.runId || '').toBe('');
    });

    it('does not speak when the result drops without a bubble', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-r2')]);
        handleDesktopBotResult(resultPayload('desktop-bot-r2', ''));
        expect(speak.fn).not.toHaveBeenCalled();
    });

    it('speaks the ask question and options when the bubble stays empty', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-r3')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-r3',
            session_key: 'alice:bot_1',
            send_to_user: '',
            text: '',
            run_id: 'run_3',
            ask_user_question: '选哪个平台发布？',
            ask_user_options_json: '["小红书","B站"]',
        });
        expect(speak.fn).toHaveBeenCalledTimes(1);
        expect(speak.fn).toHaveBeenCalledWith('选哪个平台发布？\n小红书\nB站');
    });
});


describe('structured takeover bit', () => {
    it('keeps the server takeover bit on the settled row', () => {
        // MaClawSrv marks the assistant message metadata ask_user_takeover.
        // The reply wording carries no keyword here, so only the bit can tell
        // the client that a person has to take over the desktop.
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-takeover-1')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-takeover-1',
            session_key: 'alice:bot_1',
            send_to_user: '流程已经走到最后一步了。',
            text: '流程已经走到最后一步了。',
            run_id: 'run_takeover_1',
            ask_user_takeover: '1',
        });
        const row = messagesForBot('alice', 'bot_1')[0];
        expect(row?.takeover).toBe(true);
        expect(messageNeedsComputerTakeover(row as DesktopBotMessage)).toBe(true);
    });

    it('reads the bit from the desktop field and from the ask it rides on', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-takeover-2')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-takeover-2',
            session_key: 'alice:bot_1',
            send_to_user: '需要你选一个平台。',
            text: '需要你选一个平台。',
            run_id: 'run_takeover_2',
            desktop_ask_user_takeover: true,
            ask_user_question: '选哪个平台发布？',
        });
        const row = messagesForBot('alice', 'bot_1')[0];
        expect(row?.takeover).toBe(true);
        expect(row?.askUser?.takeover).toBe(true);
        expect(messageNeedsComputerTakeover(row as DesktopBotMessage)).toBe(true);
    });

    it('leaves a reply without the bit alone', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-takeover-3')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-takeover-3',
            session_key: 'alice:bot_1',
            send_to_user: '已经处理完了。',
            text: '已经处理完了。',
            run_id: 'run_takeover_3',
        });
        const row = messagesForBot('alice', 'bot_1')[0];
        expect(row?.takeover).toBeUndefined();
        expect(messageNeedsComputerTakeover(row as DesktopBotMessage)).toBe(false);
    });
});

describe('continuation results without a pending bubble', () => {
    it('appends a payment handoff with its metadata instead of dropping it', () => {
        // The continuation's admission settles when the run resumes, so its
        // later pause arrives with no pending row. Before the fallback this
        // result was dropped entirely: no takeover button, no summary
        // (2026-12-04).
        saveBotMessages('alice', 'bot_1', []);
        handleDesktopBotResult({
            request_id: 'desktop-bot-cont-1',
            session_key: 'alice:bot_1',
            send_to_user: '这一步是支付。请先点「人类接管」。',
            text: '这一步是支付。请先点「人类接管」。',
            run_id: 'run_cont_1',
            attention_reason: 'payment_confirm',
            novnc_url: 'http://hub.example/handoff/vnc.html',
        });
        const rows = messagesForBot('alice', 'bot_1');
        expect(rows.length).toBe(1);
        expect(rows[0]?.attentionReason).toBe('payment_confirm');
        expect(rows[0]?.content).toContain('人类接管');
    });

    it('appends the final summary of a continuation too, once per run', () => {
        saveBotMessages('alice', 'bot_1', []);
        const payload = {
            request_id: 'desktop-bot-cont-2',
            session_key: 'alice:bot_1',
            send_to_user: '买好了，金银花茶一瓶，¥4.40。',
            text: '买好了，金银花茶一瓶，¥4.40。',
            run_id: 'run_cont_2',
        };
        handleDesktopBotResult(payload);
        handleDesktopBotResult(payload);
        const rows = messagesForBot('alice', 'bot_1');
        expect(rows.length).toBe(1);
        expect(rows[0]?.content).toContain('买好了');
    });
});

describe('desktop bot delivery correlation and acknowledgement', () => {
    it('settles the exact client message id and acks after the transcript write', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-1')]);
        handleDesktopBotReport({
            request_id: 'desktop-bot-deliver-run_1',
            delivery_report: true,
            client_message_id: 'desktop-bot-client-1',
            session_key: 'alice:bot_1',
            send_to_user: '报表好了。',
            text: '报表好了。',
            run_id: 'run_delivery_1',
        });
        const rows = messagesForBot('alice', 'bot_1');
        expect(rows).toHaveLength(1);
        expect(rows[0]?.pending).toBe(false);
        expect(rows[0]?.content).toBe('报表好了。');
        expect(rows[0]?.requestId).toBe('desktop-bot-client-1');
        expect(rows[0]?.runId).toBe('run_delivery_1');
        expect(ack.fn).toHaveBeenCalledWith('bot_1', 'run_delivery_1');
    });

    it('acks a redelivery when an older settled row has the exact request id but no run id', () => {
        saveBotMessages('alice', 'bot_1', [{
            id: 'm-legacy',
            role: 'assistant',
            content: '报表好了。',
            pending: false,
            requestId: 'desktop-bot-client-legacy',
        } as DesktopBotMessage]);
        confirmDesktopBotDeliveryIfPersisted('alice', 'bot_1', 'desktop-bot-client-legacy', 'run_delivery_legacy');
        expect(ack.fn).toHaveBeenCalledWith('bot_1', 'run_delivery_legacy');
    });

    it('does not ack while the durable transcript still has only the pending intake row', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-1')]);
        confirmDesktopBotDeliveryIfPersisted('alice', 'bot_1', 'desktop-bot-client-1', 'run_delivery_1');
        expect(ack.fn).not.toHaveBeenCalled();
    });

    it('does not ack a result that only reached the quota fallback memory', () => {
        const proto = Object.getPrototypeOf(localStorage) as Storage;
        const originalSetItem = proto.setItem;
        proto.setItem = function (key: string, value: string) {
            if (key === 'maclaw.desktopBotMessages.v1') {
                throw new DOMException("Failed to execute 'setItem' on 'Storage': quota exceeded", 'QuotaExceededError');
            }
            return originalSetItem.call(this, key, value);
        };
        try {
            saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-1')]);
            handleDesktopBotReport({
                request_id: 'desktop-bot-deliver-run_1',
                delivery_report: true,
                client_message_id: 'desktop-bot-client-1',
                session_key: 'alice:bot_1',
                send_to_user: '报表好了。',
                text: '报表好了。',
                run_id: 'run_delivery_1',
            });
        } finally {
            proto.setItem = originalSetItem;
        }
        expect(messagesForBot('alice', 'bot_1')[0]?.content).toBe('报表好了。');
        expect(ack.fn).not.toHaveBeenCalled();
    });

    it('does not guess an unrelated pending bubble when the correlation id is absent', () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-a')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-other-result',
            session_key: 'alice:bot_1',
            send_to_user: '另一个任务好了。',
            text: '另一个任务好了。',
            run_id: 'run_other',
        });
        const rows = messagesForBot('alice', 'bot_1');
        // The unrelated pending bubble stays untouched; the orphan result is
        // appended as its own row rather than dropped (a dropped continuation
        // outcome lost payment handoffs and summaries, 2026-12-04).
        expect(rows).toHaveLength(2);
        expect(rows[0]?.pending).toBe(true);
        expect(rows[0]?.content).toBe('');
        expect(rows[1]?.content).toBe('另一个任务好了。');
        expect(rows[1]?.pending).toBeFalsy();
    });

    it('defers a failed direct result ack until the post-listener transcript check', async () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-fail')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-client-fail',
            session_key: 'alice:bot_1',
            error: '浏览器中断了',
            run_id: 'run_failed_direct',
        });
        expect(ack.fn).not.toHaveBeenCalled();
        await new Promise(resolve => window.setTimeout(resolve, 1));
        expect(messagesForBot('alice', 'bot_1')[0]?.pending).toBe(false);
        expect(ack.fn).toHaveBeenCalledWith('bot_1', 'run_failed_direct');
    });

    it('withholds the deferred failure ack if the workspace row is still pending', async () => {
        saveBotMessages('alice', 'bot_1', [pendingReply('desktop-bot-client-fail')]);
        handleDesktopBotResult({
            request_id: 'desktop-bot-client-fail',
            session_key: 'alice:bot_1',
            error: '浏览器中断了',
            run_id: 'run_failed_direct',
        });
        // The workspace writes this temporary state while it composes the
        // persona version of a failure. It is not yet a visible result.
        saveBotMessages('alice', 'bot_1', messagesForBot('alice', 'bot_1').map(item => ({
            ...item,
            content: '',
            pending: true,
        })));
        await new Promise(resolve => window.setTimeout(resolve, 1));
        expect(ack.fn).not.toHaveBeenCalled();
    });
});

describe('delivery ack cache retention', () => {
    it('evicts the oldest acked delivery once the cache reaches its bound', async () => {
        const total = 513;
        for (let i = 0; i < total; i++) {
            confirmDesktopBotDelivery('bot-cache', `run_cache_${i}`, 'alice');
        }
        await new Promise(resolve => window.setTimeout(resolve, 1));
        expect(ack.fn).toHaveBeenCalledTimes(total);
        // The first key is older than the bounded cache and was evicted, so a
        // redelivery is acknowledged again instead of being ignored forever.
        confirmDesktopBotDelivery('bot-cache', 'run_cache_0', 'alice');
        await new Promise(resolve => window.setTimeout(resolve, 1));
        expect(ack.fn).toHaveBeenCalledTimes(total + 1);
    });
});
