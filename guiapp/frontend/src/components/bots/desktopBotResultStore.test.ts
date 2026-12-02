// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { confirmDesktopBotDeliveryIfPersisted, handleDesktopBotReport, handleDesktopBotResult } from './desktopBotResultStore';
import { saveBotMessages, messagesForBot, resetDesktopBotTranscriptMemoryForTest, type DesktopBotMessage } from './desktopBots';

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
        expect(rows).toHaveLength(1);
        expect(rows[0]?.pending).toBe(true);
        expect(rows[0]?.content).toBe('');
        expect(ack.fn).not.toHaveBeenCalled();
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
