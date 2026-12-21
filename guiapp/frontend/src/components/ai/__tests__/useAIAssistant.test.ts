import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { takeTeammateWakeReplies } from '../../bots/teammateWakeInbox';
import { act, renderHook, waitFor } from '@testing-library/react';
import * as fc from 'fast-check';
import { corelib, main } from '../../../../wailsjs/go/models';

let mockSendResponse: any = { text: 'ok', error: '', fields: null, actions: null, request_id: 'req-default' };
let mockSendError: Error | null = null;
let mockUIState: any = { messages: [], prompts: [] };
const runtimeHandlers = new Map<string, (payload?: unknown) => void>();

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SendAIAssistantMessage: vi.fn(async (req: string | { text?: string; request_id?: string }) => {
        if (mockSendError) throw mockSendError;
        if (mockSendResponse && typeof req === 'object' && req?.request_id && !mockSendResponse.request_id) {
            return { ...mockSendResponse, request_id: req.request_id };
        }
        return mockSendResponse;
    }),
    ClearAIAssistantHistory: vi.fn(async () => {}),
    ClearAIAssistantHistoryForSession: vi.fn(async () => {}),
    ClearAIAssistantUIState: vi.fn(async () => { mockUIState = { messages: [], prompts: [] }; }),
    LoadAIAssistantUIState: vi.fn(async () => mockUIState),
    SaveAIAssistantUIState: vi.fn(async (state: any) => { mockUIState = state; }),
    SendBtwQuery: vi.fn(async () => ({ text: 'btw ok', error: '' })),
    IsAIAssistantReady: vi.fn(async () => true),
    GetAIAssistantInitStatus: vi.fn(async () => 'ready'),
    GetTrialReflectEnabled: vi.fn(async () => false),
    GetAIAssistantTrace: vi.fn(async () => ({ summary: 'trace ok', event_count: 2, evidence_count: 1, events: [], evidence: [] })),
    LoadConfig: vi.fn(async () => ({ show_ai_trace_entry: false })),
    CancelAIAssistantSession: vi.fn(async () => {}),
    CancelAIAssistantSessionForSession: vi.fn(async () => {}),
    CancelAIAssistantTask: vi.fn(async () => {}),
    StartAIAssistantBackgroundTask: vi.fn(async () => ({ accepted: true, session_id: 'session-test' })),
    ListRemoteSessionSummaries: vi.fn(async () => []),
    FetchNews: vi.fn(async () => []),
    SelectAIAssistantFiles: vi.fn(async () => []),
    InjectAIAssistantSupplementary: vi.fn(async () => false),
    InjectAIAssistantSupplementaryForSession: vi.fn(async () => false),
    InjectAIAssistantGuideReference: vi.fn(async () => true),
    InjectAIAssistantGuideReferenceForSession: vi.fn(async () => true),
    InjectAIAssistantGuideReferenceForSessionWithID: vi.fn(async () => true),
    HasAIAssistantGuideReferenceForSessionWithID: vi.fn(async () => false),
    SubmitAgentView: vi.fn(async () => ({ text: 'submitted', error: '' })),
    DismissAgentView: vi.fn(async () => ({ text: 'dismissed', error: '' })),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn((event: string, handler: (payload?: unknown) => void) => {
        runtimeHandlers.set(event, handler);
    }),
    EventsOff: vi.fn((event: string) => {
        runtimeHandlers.delete(event);
    }),
}));

import { useAIAssistant, applyBufferedStreamParts, applyIncomingStreamDelta, buildOutgoingMessage, buildOutgoingMessageMulti, buildGuideReferenceRejectedNotice, sanitizeAIAssistantStreamText, visibleAppendedChatText, mergeReasoningText, AI_ASSISTANT_HISTORY_STORAGE_KEY, AI_ASSISTANT_PROMPT_HISTORY_STORAGE_KEY, CANCELED_BY_USER_LINE, isImageFilePath, isPinnedNewsMessage, forgetAIAssistantSessionRounds, setActiveSessionKey, type ChatAction } from '../useAIAssistant';
import { REASONING_DISPLAY_MAX_CHARS } from '../assistantReasoningBody';
import { ClearAIAssistantHistory, ClearAIAssistantHistoryForSession, ClearAIAssistantUIState, SendAIAssistantMessage, SendBtwQuery, CancelAIAssistantSession, CancelAIAssistantSessionForSession, CancelAIAssistantTask, StartAIAssistantBackgroundTask, FetchNews, SelectAIAssistantFiles, GetAIAssistantInitStatus, GetTrialReflectEnabled, GetAIAssistantTrace, IsAIAssistantReady, LoadAIAssistantUIState, LoadConfig, ListRemoteSessionSummaries, InjectAIAssistantSupplementary, InjectAIAssistantSupplementaryForSession, InjectAIAssistantGuideReference, InjectAIAssistantGuideReferenceForSession, InjectAIAssistantGuideReferenceForSessionWithID, HasAIAssistantGuideReferenceForSessionWithID, SaveAIAssistantUIState, SubmitAgentView, DismissAgentView } from '../../../../wailsjs/go/main/App';

function renderAssistantHook(options?: Parameters<typeof useAIAssistant>[0]) {
    return renderHook(() => useAIAssistant(options));
}

function parseSentRequest(index = 0) {
    const calls = (SendAIAssistantMessage as any).mock.calls;
    const request = calls[index]?.[0];
    expect(request).toBeDefined();
    return request as { text: string; request_id?: string };
}

function requestEvent(indexOrText: number | string = 0, text = '') {
    const index = typeof indexOrText === 'number' ? indexOrText : 0;
    const eventText = typeof indexOrText === 'string' ? indexOrText : text;
    const req = parseSentRequest(index);
    return { request_id: req.request_id || '', text: eventText };
}

function otherRequestEvent(text = '') {
    return { request_id: 'other-request', text };
}

describe('desktop file path formatting', () => {
    it('adds attachment-first vision guidance only for supported raster images', () => {
        const message = buildOutgoingMessageMulti('inspect', ['/tmp/shot.png', '/tmp/vector.svg']);
        expect(message).toContain('Analyze attached images first');
        expect(message).toContain('/tmp/vector.svg');
    });

    it.each(['/tmp/vector.svg', '/tmp/legacy.bmp', '/tmp/icon.ico', '/tmp/scan.tiff'])('does not claim unsupported image-like files are vision attachments: %s', (path) => {
        const message = buildOutgoingMessage('inspect', path);
        expect(message).not.toContain('vision-capable model');
        expect(isImageFilePath(path)).toBe(false);
    });
});

function messageContents(messages: Array<{ content: string }>) {
    return messages.map(message => message.content);
}

describe('buffered stream updates', () => {
    it('copies the transcript once while preserving token order and settled row identity', () => {
        const messages = Array.from({ length: 80 }, (_, index) => ({
            id: index === 79 ? 'live' : `m${index}`,
            role: index === 79 ? 'assistant' as const : 'user' as const,
            content: index === 79 ? 'prefix' : `message ${index}`,
            timestamp: 1,
        }));
        const iterate = messages[Symbol.iterator];
        let copies = 0;
        Object.defineProperty(messages, Symbol.iterator, {
            value: () => {
                copies += 1;
                return iterate.call(messages);
            },
        });

        const next = applyBufferedStreamParts(messages, 'live', [' one', ' two', ' three'], []);

        expect(copies).toBe(1);
        expect(next.at(-1)?.content).toBe('prefix one two three');
        expect(next[0]).toBe(messages[0]);
        expect(next).not.toBe(messages);
    });
});

function emitRuntimeEvent(event: string, payload: unknown = '') {
    const handler = runtimeHandlers.get(event);
    expect(handler).toBeDefined();
    handler?.(payload);
}

function resetAppMocks() {
    (SendAIAssistantMessage as any).mockReset();
    (SendAIAssistantMessage as any).mockImplementation(async (req: string | { text?: string; request_id?: string }) => {
        if (mockSendError) throw mockSendError;
        if (mockSendResponse && typeof req === 'object' && req?.request_id && !mockSendResponse.request_id) {
            return { ...mockSendResponse, request_id: req.request_id };
        }
        return mockSendResponse;
    });
    (ClearAIAssistantHistory as any).mockReset();
    (ClearAIAssistantHistory as any).mockImplementation(async () => {});
    (ClearAIAssistantHistoryForSession as any).mockReset();
    (ClearAIAssistantHistoryForSession as any).mockImplementation(async () => {});
    (ClearAIAssistantUIState as any).mockReset();
    (ClearAIAssistantUIState as any).mockImplementation(async () => { mockUIState = { messages: [], prompts: [] }; });
    (LoadAIAssistantUIState as any).mockReset();
    (LoadAIAssistantUIState as any).mockImplementation(async () => mockUIState);
    (SaveAIAssistantUIState as any).mockReset();
    (SaveAIAssistantUIState as any).mockImplementation(async (state: any) => { mockUIState = state; });
    (SendBtwQuery as any).mockReset();
    (SendBtwQuery as any).mockImplementation(async () => ({ text: 'btw ok', error: '' }));
    (IsAIAssistantReady as any).mockReset();
    (IsAIAssistantReady as any).mockImplementation(async () => true);
    (GetAIAssistantInitStatus as any).mockReset();
    (GetAIAssistantInitStatus as any).mockImplementation(async () => 'ready');
    (GetTrialReflectEnabled as any).mockReset();
    (GetTrialReflectEnabled as any).mockImplementation(async () => false);
    (GetAIAssistantTrace as any).mockReset();
    (GetAIAssistantTrace as any).mockImplementation(async () => ({ summary: 'trace ok', event_count: 2, evidence_count: 1, events: [], evidence: [] }));
    (LoadConfig as any).mockReset();
    (LoadConfig as any).mockImplementation(async () => new corelib.AppConfig({ show_ai_trace_entry: false, show_token_usage: false, trial_reflect_enabled: false }));
    (CancelAIAssistantSession as any).mockReset();
    (CancelAIAssistantSession as any).mockImplementation(async () => {});
    (CancelAIAssistantSessionForSession as any).mockReset();
    (CancelAIAssistantSessionForSession as any).mockImplementation(async () => {});
    (CancelAIAssistantTask as any).mockReset();
    (CancelAIAssistantTask as any).mockImplementation(async () => {});
    (StartAIAssistantBackgroundTask as any).mockReset();
    (StartAIAssistantBackgroundTask as any).mockImplementation(async () => ({ accepted: true, session_id: 'session-test' }));
    (ListRemoteSessionSummaries as any).mockReset();
    (ListRemoteSessionSummaries as any).mockImplementation(async () => []);
    (FetchNews as any).mockReset();
    (FetchNews as any).mockImplementation(async () => []);
    (SelectAIAssistantFiles as any).mockReset();
    (SelectAIAssistantFiles as any).mockImplementation(async () => []);
    (InjectAIAssistantSupplementary as any).mockReset();
    (InjectAIAssistantSupplementary as any).mockImplementation(async () => false);
    (InjectAIAssistantSupplementaryForSession as any).mockReset();
    (InjectAIAssistantSupplementaryForSession as any).mockImplementation(async () => false);
    (InjectAIAssistantGuideReference as any).mockReset();
    (InjectAIAssistantGuideReference as any).mockImplementation(async () => true);
    (InjectAIAssistantGuideReferenceForSession as any).mockReset();
    (InjectAIAssistantGuideReferenceForSession as any).mockImplementation(async () => true);
    (InjectAIAssistantGuideReferenceForSessionWithID as any).mockReset();
    (InjectAIAssistantGuideReferenceForSessionWithID as any).mockImplementation(async () => true);
    (HasAIAssistantGuideReferenceForSessionWithID as any).mockReset();
    (HasAIAssistantGuideReferenceForSessionWithID as any).mockImplementation(async () => false);
    (SubmitAgentView as any).mockReset();
    (SubmitAgentView as any).mockImplementation(async () => ({ text: 'submitted', error: '' }));
    (DismissAgentView as any).mockReset();
    (DismissAgentView as any).mockImplementation(async () => ({ text: 'dismissed', error: '' }));
}

function assistantMessages(messages: Array<{
    role: string;
    content: string;
    reasoning?: string;
    codingTimeline?: Array<{ kind: 'thinking' | 'progress'; content: string; sequence: number; eventSequences?: number[] }>;
    pendingCodingThoughts?: unknown;
    fields?: unknown;
    actions?: unknown;
    confirmation?: { status?: string };
}>) {
    return messages.filter(message => message.role === 'assistant');
}

async function expectStreamedPartialPreservedOnBackendError(errorText: string, partialText: string, prompt = 'tail timeout error') {
    const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
    (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

    const { result } = renderAssistantHook();

    await act(async () => {
        void result.current.sendMessage(prompt);
    });

    const req = requestEvent();
    await act(async () => {
        emitRuntimeEvent('ai-assistant-new-round', req);
        emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: partialText });
    });

    await act(async () => {
        pending.resolve({
            text: '',
            error: errorText,
            fields: null,
            actions: null,
            request_id: req.request_id || '',
        });
        await pending.promise;
    });

    expect(assistantMessages(result.current.messages)).toHaveLength(1);
    expect(assistantMessages(result.current.messages)[0].content).toBe(partialText);
    expect(result.current.messages.find(message => message.role === 'error')?.content).toBe(errorText);
}

type ProgressPayloadFactory = (req: { request_id: string; text: string }) => unknown;

async function expectProgressPayloadTimeoutBehavior(
    payloadOrFactory: unknown | ProgressPayloadFactory,
    options: { activeSessionKey?: string; expectAlive: boolean; prompt?: string; timeoutSec?: number; projectPath?: string },
) {
    vi.useFakeTimers();
    try {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook(options.activeSessionKey ? { activeSessionKey: options.activeSessionKey } : undefined);

        await act(async () => {
            void result.current.sendMessage(options.prompt || 'long active task', options.projectPath ? { project_path: options.projectPath } : undefined);
            await Promise.resolve();
        });

        const req = requestEvent();
        const payload = typeof payloadOrFactory === 'function'
            ? (payloadOrFactory as ProgressPayloadFactory)(req)
            : payloadOrFactory;
        const timeoutMs = (options.timeoutSec || 600) * 1000;
        const beforeEmitMs = options.expectAlive ? timeoutMs - 1000 : timeoutMs / 2;
        const afterEmitMs = options.expectAlive ? beforeEmitMs - 1 : timeoutMs / 2 + 1;

        await act(async () => {
            await vi.advanceTimersByTimeAsync(beforeEmitMs);
            emitRuntimeEvent('ai-assistant-progress', payload);
            await vi.advanceTimersByTimeAsync(afterEmitMs);
        });

        expect(result.current.progressMessages).toEqual([]);
        if (options.expectAlive) {
            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');
            await act(async () => {
                pending.resolve({ text: 'done', error: '', fields: null, actions: null });
                await pending.promise;
            });
        } else {
            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('请求超时');
        }
    } finally {
        vi.useRealTimers();
    }
}

function deferred<T>() {
    let resolve!: (value: T) => void;
    let reject!: (reason?: unknown) => void;
    const promise = new Promise<T>((res, rej) => {
        resolve = res;
        reject = rej;
    });
    return { promise, resolve, reject };
}

describe('useAIAssistant property tests', () => {
    it('formats rejected guide notices without implying the task accepted the input', () => {
        expect(buildGuideReferenceRejectedNotice('没有运行中的 loop', 'zh-Hans')).toBe(
            '当前步骤已先结束，这条插话未能发出：\n> 没有运行中的 loop\n\n它仍在待执行队列中，将自动作为下一轮指令发送。',
        );
        expect(buildGuideReferenceRejectedNotice('no active loop', 'en')).toBe(
            'The running step ended before this interjection could be delivered:\n> no active loop\n\nIt remains queued and will be sent automatically as the next turn.',
        );
    });

    beforeEach(() => {
        mockSendResponse = { text: 'ok', error: '', fields: null, actions: null, request_id: 'req-default' };
        mockSendError = null;
        mockUIState = { messages: [], prompts: [] };
        runtimeHandlers.clear();
        resetAppMocks();
        localStorage.clear();
        setActiveSessionKey('');
    });

    afterEach(() => {
        mockUIState = { messages: [], prompts: [] };
        localStorage.clear();
        runtimeHandlers.clear();
        resetAppMocks();
        setActiveSessionKey('');
    });

    it('preserves llm_token_usage when AppConfig is reconstructed on the frontend', () => {
        const cfg = new corelib.AppConfig({
            show_ai_trace_entry: false,
            trial_reflect_enabled: false,
            llm_token_usage: {
                '智谱龙虾': { input_tokens: 12, output_tokens: 34, total_tokens: 46 },
            },
        });

        const reconstructed = new corelib.AppConfig({
            ...cfg,
            trial_reflect_enabled: true,
        });

        expect(reconstructed.llm_token_usage).toEqual({
            '智谱龙虾': { input_tokens: 12, output_tokens: 34, total_tokens: 46 },
        });
    });

    it('loads trial-reflect mode from config on mount', async () => {
        (GetTrialReflectEnabled as any).mockResolvedValueOnce(true);
        (LoadConfig as any).mockResolvedValueOnce(new corelib.AppConfig({ show_ai_trace_entry: false, trial_reflect_enabled: true }));

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(GetTrialReflectEnabled).toHaveBeenCalledTimes(1);
            expect(result.current.trialReflectEnabled).toBe(true);
        });
    });

    it('updates trial-reflect badge state after config-changed events', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(result.current.trialReflectEnabled).toBe(false);
        });

        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ trial_reflect_enabled: true, show_ai_trace_entry: false }));
        });

        await waitFor(() => {
            expect(result.current.trialReflectEnabled).toBe(true);
        });
    });

    it('shows an accepted local guide reference as the user interjection itself', async () => {
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        let accepted = false;
        await act(async () => {
            accepted = await result.current.guideLaunchReference('下一轮参考这个');
        });

        expect(accepted).toBe(true);
        expect(InjectAIAssistantGuideReferenceForSession).toHaveBeenCalledWith('下一轮参考这个', 'desktop-user');
        expect(InjectAIAssistantGuideReference).not.toHaveBeenCalled();
        expect(result.current.messages).toHaveLength(1);
        expect(result.current.messages[0]).toMatchObject({
            role: 'user',
            content: '下一轮参考这个',
            sessionKey: 'desktop-user',
        });
    });

    it('binds an accepted project guide interjection to the project session', async () => {
        const { result } = renderAssistantHook();

        let accepted = false;
        await act(async () => {
            accepted = await result.current.guideLaunchReference('项目参考', 'desktop-user:D:/tasks/demo');
        });

        expect(accepted).toBe(true);
        expect(InjectAIAssistantGuideReferenceForSession).toHaveBeenCalledWith('项目参考', 'desktop-user:D:/tasks/demo');
        expect(result.current.messages.at(-1)).toMatchObject({
            role: 'user',
            content: '项目参考',
            sessionKey: 'desktop-user:D:/tasks/demo',
        });
    });

    it('passes a durable queue ID to the idempotent guide transport', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.guideLaunchReference('only once', 'desktop-user', 'buf-123');
        });

        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
            'only once',
            'desktop-user',
            'buf-123',
			'',
        );
        expect(InjectAIAssistantGuideReferenceForSession).not.toHaveBeenCalledWith('only once', 'desktop-user');
    });

	it('binds a durable guide to the currently active request', async () => {
		const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
		(SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
		const { result } = renderAssistantHook();

		await act(async () => {
			void result.current.sendMessage('active work');
			await Promise.resolve();
		});
		const request = parseSentRequest();
		await act(async () => {
			expect(await result.current.guideLaunchReference('change direction', 'desktop-user', 'buf-active')).toBe(true);
		});

		expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
			'change direction', 'desktop-user', 'buf-active', request.request_id,
		);
		expect(result.current.messages.find(message => message.content === 'change direction')).toMatchObject({
			role: 'user',
			kind: 'guideInjection',
			requestId: request.request_id,
		});
		pending.resolve({ text: 'done', error: '', fields: null, actions: null, request_id: request.request_id || '' });
		await act(async () => { await pending.promise; });
	});

	it('stamps a steer with the assistant row after the backend reassigns the request id', async () => {
		(SendAIAssistantMessage as any).mockImplementationOnce(async () => ({
			text: '',
			error: '',
			fields: null,
			actions: null,
			request_id: 'backend-live-round',
			deferred: true,
		}));
		const { result } = renderAssistantHook();

		await act(async () => {
			await result.current.sendMessage('active work');
		});

		await act(async () => {
			expect(await result.current.guideLaunchReference('steer after reassignment', 'desktop-user', 'buf-reassigned')).toBe(true);
		});

		expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
			'steer after reassignment', 'desktop-user', 'buf-reassigned', 'backend-live-round',
		);
		const assistant = result.current.messages.find(message => message.role === 'assistant');
		expect(assistant?.requestId).toBe('backend-live-round');
		expect(result.current.messages.find(message => message.content === 'steer after reassignment')).toMatchObject({
			role: 'user',
			kind: 'guideInjection',
			requestId: 'backend-live-round',
		});
	});

	it('moves a steer captured under the client id when the backend reassigns the round', async () => {
		const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; deferred: boolean }>();
		const acceptance = deferred<boolean>();
		(SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
		(InjectAIAssistantGuideReferenceForSessionWithID as any).mockImplementationOnce(() => acceptance.promise);
		const { result } = renderAssistantHook();

		await act(async () => {
			void result.current.sendMessage('active work');
			await Promise.resolve();
		});
		const request = parseSentRequest();
		let guide!: Promise<boolean>;
		act(() => {
			guide = result.current.guideLaunchReference('steer during send', 'desktop-user', 'buf-during');
		});
		pending.resolve({
			text: '',
			error: '',
			fields: null,
			actions: null,
			request_id: 'backend-live-round',
			deferred: true,
		});
		await act(async () => { await pending.promise; });
		acceptance.resolve(true);
		await act(async () => { expect(await guide).toBe(true); });

		expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
			'steer during send', 'desktop-user', 'buf-during', request.request_id,
		);
		const assistant = result.current.messages.find(message => message.role === 'assistant');
		expect(assistant?.requestId).toBe('backend-live-round');
		expect(result.current.messages.find(message => message.content === 'steer during send')).toMatchObject({
			role: 'user',
			kind: 'guideInjection',
			requestId: 'backend-live-round',
		});
	});

	it('keeps a late steer inside the round that accepted it', async () => {
		const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; deferred: boolean }>();
		const acceptance = deferred<boolean>();
		(SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
		(InjectAIAssistantGuideReferenceForSessionWithID as any).mockImplementationOnce(() => acceptance.promise);
		const { result } = renderAssistantHook();

		await act(async () => {
			void result.current.sendMessage('first turn');
			await Promise.resolve();
		});
		const firstRequest = parseSentRequest();
		let guide!: Promise<boolean>;
		act(() => {
			guide = result.current.guideLaunchReference('late steer', 'desktop-user', 'buf-late-next');
		});
		pending.resolve({
			text: 'first done',
			error: '',
			fields: null,
			actions: null,
			request_id: firstRequest.request_id || '',
			deferred: false,
		});
		await act(async () => { await pending.promise; });

		(SendAIAssistantMessage as any).mockImplementationOnce(async (req: { request_id?: string }) => ({
			text: '',
			error: '',
			fields: null,
			actions: null,
			request_id: req.request_id || '',
			deferred: true,
		}));
		await act(async () => {
			void result.current.sendMessage('second turn');
			await Promise.resolve();
		});
		const secondRequest = parseSentRequest(1);
		acceptance.resolve(true);
		await act(async () => { expect(await guide).toBe(true); });

		const contents = result.current.messages.map(message => message.content);
		const steerAt = contents.indexOf('late steer');
		expect(steerAt).toBeGreaterThan(contents.indexOf('first turn'));
		expect(steerAt).toBeLessThan(contents.indexOf('second turn'));
		expect(result.current.messages[steerAt]).toMatchObject({
			role: 'user',
			kind: 'guideInjection',
			requestId: firstRequest.request_id,
		});
		expect(result.current.messages.find(message => message.role === 'assistant' && message.requestId === secondRequest.request_id)?.requestId)
			.toBe(secondRequest.request_id);
	});

	it('binds a guide to a detached busy project round after the visible round changes', async () => {
		const first = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
		const second = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
		(SendAIAssistantMessage as any)
			.mockImplementationOnce(() => first.promise)
			.mockImplementationOnce(() => second.promise);
		const { result } = renderAssistantHook();

		await act(async () => {
			void result.current.sendMessage('project one', { project_path: 'D:/tasks/one' });
			await Promise.resolve();
		});
		const firstRequest = parseSentRequest(0);
		await act(async () => {
			void result.current.sendMessage('project two', { project_path: 'D:/tasks/two' });
			await Promise.resolve();
		});
		const secondRequest = parseSentRequest(1);

		await act(async () => {
			expect(await result.current.guideLaunchReference(
				'change project one', 'desktop-user:D:/tasks/one', 'buf-detached',
			)).toBe(true);
		});
		expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
			'change project one', 'desktop-user:D:/tasks/one', 'buf-detached', firstRequest.request_id,
		);

		first.resolve({ text: 'one done', error: '', fields: null, actions: null, request_id: firstRequest.request_id || '' });
		second.resolve({ text: 'two done', error: '', fields: null, actions: null, request_id: secondRequest.request_id || '' });
		await act(async () => { await Promise.all([first.promise, second.promise]); });
	});

    it('shows a retried accepted durable guide only once in chat history', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            expect(await result.current.guideLaunchReference('same accepted steer', 'desktop-user', 'buf-same')).toBe(true);
            expect(await result.current.guideLaunchReference('same accepted steer', 'desktop-user', 'buf-same')).toBe(true);
        });

        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledTimes(2);
        expect(result.current.messages.filter(message => message.content === 'same accepted steer')).toHaveLength(1);
    });

    it('allows a durable guide ID to be displayed again after its session is forgotten', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            expect(await result.current.guideLaunchReference('reused after reset', 'desktop-user', 'buf-reused')).toBe(true);
        });
        act(() => forgetAIAssistantSessionRounds('desktop-user'));
        await act(async () => {
            expect(await result.current.guideLaunchReference('reused after reset', 'desktop-user', 'buf-reused')).toBe(true);
        });

        expect(result.current.messages.filter(message => message.content === 'reused after reset')).toHaveLength(2);
    });

	it('does not resurrect a guide interjection when acceptance arrives after session forget', async () => {
		const acceptance = deferred<boolean>();
		(InjectAIAssistantGuideReferenceForSessionWithID as any).mockImplementationOnce(() => acceptance.promise);
		const { result } = renderAssistantHook();
		let pending!: Promise<boolean>;

		act(() => {
			pending = result.current.guideLaunchReference('late accepted steer', 'desktop-user', 'buf-late-forget');
		});
		act(() => forgetAIAssistantSessionRounds('desktop-user'));
		acceptance.resolve(true);
		await act(async () => { expect(await pending).toBe(true); });

		expect(result.current.messages.some(message => message.content === 'late accepted steer')).toBe(false);
	});

	it('does not resurrect a guide interjection when acceptance arrives after clear history', async () => {
		const acceptance = deferred<boolean>();
		(InjectAIAssistantGuideReferenceForSessionWithID as any).mockImplementationOnce(() => acceptance.promise);
		const { result } = renderAssistantHook();
		let pending!: Promise<boolean>;

		act(() => {
			pending = result.current.guideLaunchReference('late after clear', 'desktop-user', 'buf-late-clear');
		});
		await act(async () => { await result.current.clearHistory(); });
		acceptance.resolve(true);
		await act(async () => { expect(await pending).toBe(true); });

		expect(result.current.messages.some(message => message.content === 'late after clear')).toBe(false);
	});

    it('retries a lost guide response with the same durable queue ID', async () => {
        (InjectAIAssistantGuideReferenceForSessionWithID as any)
            .mockRejectedValueOnce(new Error('lost Wails response'))
            .mockResolvedValueOnce(true);
        const { result } = renderAssistantHook();

        let accepted = false;
        await act(async () => {
            accepted = await result.current.guideLaunchReference('retry safely', 'desktop-user', 'buf-retry');
        });

        expect(accepted).toBe(true);
        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledTimes(2);
        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenNthCalledWith(
			1, 'retry safely', 'desktop-user', 'buf-retry', '',
        );
        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenNthCalledWith(
			2, 'retry safely', 'desktop-user', 'buf-retry', '',
        );
        expect(result.current.messages.filter(message => message.content === 'retry safely')).toHaveLength(1);
    });

    it('resolves two lost guide responses through a read-only acceptance check', async () => {
        (InjectAIAssistantGuideReferenceForSessionWithID as any).mockRejectedValue(new Error('lost response'));
        (HasAIAssistantGuideReferenceForSessionWithID as any).mockResolvedValueOnce(true);
        const { result } = renderAssistantHook();

        let accepted = false;
        await act(async () => {
            accepted = await result.current.guideLaunchReference('accepted despite transport loss', 'desktop-user', 'buf-status');
        });

        expect(accepted).toBe(true);
        expect(InjectAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledTimes(2);
        expect(HasAIAssistantGuideReferenceForSessionWithID).toHaveBeenCalledWith(
            'accepted despite transport loss',
            'desktop-user',
            'buf-status',
			'',
        );
        expect(result.current.messages.filter(message => message.content === 'accepted despite transport loss')).toHaveLength(1);
    });

    it('keeps guide transport rejection out of chat history', async () => {
        (InjectAIAssistantGuideReferenceForSession as any).mockResolvedValueOnce(false);
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        let accepted = true;
        await act(async () => {
            accepted = await result.current.guideLaunchReference('没有运行中的 loop');
        });

        expect(accepted).toBe(false);
        expect(result.current.messages).toHaveLength(0);
    });

    it('background launch stores visible session, job, and run identifiers in a system message', async () => {
        (StartAIAssistantBackgroundTask as any).mockResolvedValueOnce({
            accepted: true,
            session_id: 'session-trace',
            job_id: 'job-trace',
            run_id: 'run-trace',
        });

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessageInBackground('trace this task');
        });

        expect(StartAIAssistantBackgroundTask).toHaveBeenCalledWith({
            text: buildOutgoingMessage('trace this task', ''),
            force_background: true,
        });
        expect(result.current.messages.map(m => ({ role: m.role, content: m.content }))).toEqual([
            { role: 'user', content: 'trace this task' },
            {
                role: 'system',
                content: [
                    '已转到后台运行。',
                    '任务会显示在“任务管理”里的后台列表。',
                    'session_id: session-trace',
                    'job_id: job-trace',
                    'run_id: run-trace',
                ].join('\n'),
            },
        ]);
    });

    it('background launch still shows session identifier when job and run ids are absent', async () => {
        (StartAIAssistantBackgroundTask as any).mockResolvedValueOnce({
            accepted: true,
            session_id: 'session-only',
        });

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessageInBackground('background only');
        });

        const systemMessage = result.current.messages.find(m => m.role === 'system');
        expect(systemMessage?.content).toContain('session_id: session-only');
        expect(systemMessage?.content).not.toContain('job_id:');
        expect(systemMessage?.content).not.toContain('run_id:');
    });

    it('Property 2: sendMessage grows message list with user message', async () => {
        await fc.assert(
            fc.asyncProperty(
                fc.string({ minLength: 1, maxLength: 80 }).filter(s => s.trim().length > 0),
                async (text) => {
                    const { result, unmount } = renderAssistantHook();
                    const before = result.current.messages.length;

                    await act(async () => {
                        await result.current.sendMessage(text);
                    });

                    const after = result.current.messages;
                    expect(after.length).toBeGreaterThan(before);

                    const userMsg = after.find(m => m.role === 'user' && m.content === buildOutgoingMessage(text, ''));
                    expect(userMsg).toBeDefined();

                    unmount();
                },
            ),
            { numRuns: 100 },
        );
    });

    it('browseFile adds files and selectedFilePaths state is updated', async () => {
        (SelectAIAssistantFiles as any)
            .mockResolvedValueOnce(['  /tmp/example.png  '])
            .mockResolvedValueOnce(['/tmp/another.txt']);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.browseFile();
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/example.png']);

        await act(async () => {
            await result.current.browseFile();
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/example.png', '/tmp/another.txt']);

        // sendMessage receives pre-formatted text from the panel's handleSend;
        // it no longer injects file paths itself to avoid double-injection.
        await act(async () => {
            const preFormatted = buildOutgoingMessageMulti('inspect this', ['/tmp/example.png', '/tmp/another.txt']);
            await result.current.sendMessage(preFormatted);
        });

        expect(SendAIAssistantMessage).toHaveBeenLastCalledWith({
            text: buildOutgoingMessageMulti('inspect this', ['/tmp/example.png', '/tmp/another.txt']),
            request_id: expect.any(String),
            lang: 'en',
        });
    });

    it('keeps selected files scoped to the active session key', async () => {
        (SelectAIAssistantFiles as any)
            .mockResolvedValueOnce(['/tmp/project.png'])
            .mockResolvedValueOnce(['/tmp/local.txt']);

        const { result } = renderAssistantHook();

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/files-project');
            await result.current.browseFile();
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/project.png']);

        await act(async () => {
            setActiveSessionKey('desktop-user');
        });
        expect(result.current.selectedFilePaths).toEqual([]);

        await act(async () => {
            await result.current.browseFile();
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/local.txt']);

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/files-project');
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/project.png']);
    });

    it('keeps a file picker result with the session that opened the picker', async () => {
        const picker = deferred<string[]>();
        (SelectAIAssistantFiles as any).mockImplementationOnce(() => picker.promise);

        const projectSession = 'desktop-user:D:/tasks/picker-owner';
        const { result } = renderAssistantHook();

        act(() => {
            setActiveSessionKey(projectSession);
        });
        let browsePromise!: Promise<void>;
        act(() => {
            browsePromise = result.current.browseFile();
        });

        act(() => {
            setActiveSessionKey('desktop-user');
        });
        await act(async () => {
            picker.resolve(['/tmp/owned-by-project.txt']);
            await browsePromise;
        });
        expect(result.current.selectedFilePaths).toEqual([]);

        act(() => {
            setActiveSessionKey(projectSession);
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/owned-by-project.txt']);
    });

    it('does not restore a file picker result after its session is forgotten', async () => {
        const picker = deferred<string[]>();
        (SelectAIAssistantFiles as any).mockImplementationOnce(() => picker.promise);

        const projectSession = 'desktop-user:D:/tasks/forgotten-picker';
        const { result } = renderAssistantHook();
        act(() => {
            setActiveSessionKey(projectSession);
        });
        let browsePromise!: Promise<void>;
        act(() => {
            browsePromise = result.current.browseFile();
            forgetAIAssistantSessionRounds(projectSession);
        });

        await act(async () => {
            picker.resolve(['/tmp/should-not-return.txt']);
            await browsePromise;
        });
        expect(result.current.selectedFilePaths).toEqual([]);
    });

    it('clears selected files when a project session is forgotten', async () => {
        (SelectAIAssistantFiles as any).mockResolvedValueOnce(['/tmp/project.png']);

        const { result } = renderAssistantHook();

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/files-project');
            await result.current.browseFile();
        });
        expect(result.current.selectedFilePaths).toEqual(['/tmp/project.png']);

        act(() => {
            forgetAIAssistantSessionRounds('desktop-user:D:/tasks/files-project');
        });
        expect(result.current.selectedFilePaths).toEqual([]);

        act(() => {
            setActiveSessionKey('desktop-user');
            setActiveSessionKey('desktop-user:D:/tasks/files-project');
        });
        expect(result.current.selectedFilePaths).toEqual([]);
    });

    it('init progress ready stops follow-up polling', async () => {
        vi.useFakeTimers();
        const readyDeferred = deferred<boolean>();
        const statusDeferred = deferred<string>();
        (IsAIAssistantReady as any).mockImplementationOnce(() => readyDeferred.promise);
        (GetAIAssistantInitStatus as any).mockImplementationOnce(() => statusDeferred.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-init-progress', 'ready');
            readyDeferred.resolve(false);
            statusDeferred.resolve('loading');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(result.current.ready).toBe(true);
        expect(result.current.initStatus).toBe('ready');

        await act(async () => {
            vi.advanceTimersByTime(2000);
        });

        expect(IsAIAssistantReady).toHaveBeenCalledTimes(1);
        expect(GetAIAssistantInitStatus).toHaveBeenCalledTimes(1);
        vi.useRealTimers();
    });

    it('Property 3: messages remain stable across rerender', async () => {
        await fc.assert(
            fc.asyncProperty(
                fc.array(
                    fc.string({ minLength: 1, maxLength: 40 }).filter(s => s.trim().length > 0),
                    { minLength: 1, maxLength: 5 },
                ),
                async (texts) => {
                    const { result, rerender, unmount } = renderAssistantHook();

                    for (const text of texts) {
                        await act(async () => {
                            await result.current.sendMessage(text);
                        });
                    }

                    const messagesBeforeClose = result.current.messages.map(m => ({
                        id: m.id,
                        content: m.content,
                        role: m.role,
                    }));

                    rerender();

                    const messagesAfterReopen = result.current.messages;
                    expect(messagesAfterReopen.length).toBe(messagesBeforeClose.length);
                    for (let i = 0; i < messagesBeforeClose.length; i++) {
                        expect(messagesAfterReopen[i].id).toBe(messagesBeforeClose[i].id);
                        expect(messagesAfterReopen[i].content).toBe(messagesBeforeClose[i].content);
                        expect(messagesAfterReopen[i].role).toBe(messagesBeforeClose[i].role);
                    }

                    unmount();
                },
            ),
            { numRuns: 100 },
        );
    });

    it('records submitted prompts and restores them on remount', async () => {
        const { result, unmount } = renderAssistantHook();

        await act(async () => {
            result.current.recordSubmittedPrompt('first prompt');
            await result.current.sendMessage('first prompt');
            result.current.recordSubmittedPrompt('second prompt');
            await result.current.sendMessage('second prompt');
        });

        expect(result.current.submittedPrompts).toEqual(['first prompt', 'second prompt']);
        await waitFor(() => {
            expect(mockUIState.prompts).toEqual(['first prompt', 'second prompt']);
        });

        unmount();

        const { result: remounted } = renderAssistantHook();
        await waitFor(() => {
            expect(remounted.current.submittedPrompts).toEqual(['first prompt', 'second prompt']);
        });
    });

    it('deduplicates consecutive submitted prompts', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            result.current.recordSubmittedPrompt('same prompt');
            await result.current.sendMessage('same prompt');
            result.current.recordSubmittedPrompt('same prompt');
            await result.current.sendMessage('same prompt');
            result.current.recordSubmittedPrompt('different prompt');
            await result.current.sendMessage('different prompt');
        });

        expect(result.current.submittedPrompts).toEqual(['same prompt', 'different prompt']);
    });

    it('persists images attached to a submitted prompt and restores them on remount', async () => {
        const image = { filePath: 'D:/shots/see.png', fileName: 'see.png', extension: '.png', isImage: true };
        const { result, unmount } = renderAssistantHook();

        await act(async () => {
            result.current.recordSubmittedPrompt('see this', [image]);
        });

        expect(result.current.submittedPrompts).toEqual(['see this']);
        expect(result.current.submittedPromptAttachments).toEqual([[image]]);
        await waitFor(() => {
            expect(mockUIState.prompts).toEqual(['see this']);
            expect(mockUIState.prompt_attachments).toEqual([[image]]);
        });

        unmount();

        const { result: remounted } = renderAssistantHook();
        await waitFor(() => {
            expect(remounted.current.submittedPrompts).toEqual(['see this']);
            expect(remounted.current.submittedPromptAttachments).toEqual([[image]]);
        });
    });

    it('keeps an image-only prompt and does not collapse the same text when the images differ', async () => {
        const first = { filePath: 'D:/shots/a.png', fileName: 'a.png', extension: '.png', isImage: true };
        const second = { filePath: 'D:/shots/b.png', fileName: 'b.png', extension: '.png', isImage: true };
        const { result } = renderAssistantHook();

        await act(async () => {
            result.current.recordSubmittedPrompt('', [first]);
            result.current.recordSubmittedPrompt('see this', [first]);
            result.current.recordSubmittedPrompt('see this', [second]);
            result.current.recordSubmittedPrompt('see this', [second]);
        });

        expect(result.current.submittedPrompts).toEqual(['', 'see this', 'see this']);
        expect(result.current.submittedPromptAttachments).toEqual([[first], [first], [second]]);
    });

    it('keeps the host-authored mark on a restored card action row', async () => {
        // The mark is what keeps a card action label out of the goal row. It
        // has to survive a reload, or the restored transcript reads the
        // label as the person's request again.
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'u-1', role: 'user', content: '帮我改一下', timestamp: 1 },
            { id: 'u-2', role: 'user', content: '确认并开始', hostAuthored: true, timestamp: 2 },
            { id: 'a-1', role: 'assistant', content: 'done', timestamp: 3 },
        ]));

        const { result } = renderAssistantHook();
        const restored = result.current.messages.find(m => m.id === 'u-2');
        expect(restored?.hostAuthored).toBe(true);
    });

    it('Property 3b: persisted history is restored on remount and reset by clearHistory', async () => {
        const persistedMessages = [
            { id: 'u-1', role: 'user', content: 'remember this', timestamp: 1 },
            { id: 'a-1', role: 'assistant', content: 'restored reply', timestamp: 2 },
            { id: 'a-browser', role: 'assistant', content: 'Browser: leaked browser instruction', reasoning: 'thinking\nBrowser: hidden tool echo', timestamp: 3 },
            { id: 'p-1', role: 'progress', content: 'skip me', timestamp: 3 },
            { id: 's-1', role: 'system', content: 'skip me too', timestamp: 4 },
        ];
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify(persistedMessages));

        const { result, unmount } = renderAssistantHook();
        expect(result.current.messages.map(m => m.id)).toEqual(['u-1', 'a-1', 'a-browser']);
        expect(result.current.messages.find(m => m.id === 'a-browser')?.content).toBe('leaked browser instruction');
        expect(result.current.messages.find(m => m.id === 'a-browser')?.reasoning).toBe('thinking');

        await act(async () => {
            await result.current.clearHistory();
        });

        expect(result.current.messages).toEqual([]);
        await waitFor(() => {
            expect(localStorage.getItem(AI_ASSISTANT_HISTORY_STORAGE_KEY)).toBeNull();
        });

        expect(ClearAIAssistantHistoryForSession).toHaveBeenCalledTimes(1);

        unmount();

        const { result: remounted } = renderAssistantHook();
        expect(remounted.current.messages).toEqual([]);
    });

    it('caps the live transcript at the message ceiling on a turn boundary', async () => {
        // The archive dialog serves deeper history; the live array itself
        // must stay bounded so per-flush scans and retention can't grow with
        // session length.
        const seeded = Array.from({ length: 600 }, (_, i) => ({
            id: `seed-${i}`,
            role: i % 2 === 0 ? 'user' : 'assistant',
            content: `seed message ${i}`,
            timestamp: i,
        }));
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify(seeded));

        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        expect(result.current.messages).toHaveLength(600);

        await act(async () => {
            void result.current.sendMessage('push past the cap');
        });

        expect(result.current.messages.length).toBeLessThanOrEqual(542);
        expect(result.current.messages[0].role).toBe('user');
        const tail = result.current.messages[result.current.messages.length - 1];
        expect(tail.role).toBe('assistant');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('strips assistant protocol tool-call artifacts from legacy localStorage history', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'u-tool', role: 'user', content: '<tool_call[]> keep as user text', timestamp: 1 },
            {
                id: 'a-tool',
                role: 'assistant',
                content: 'visible\n<details><summary>thinking</summary>hidden</details>\n<tool_call[]>\n{"name":"write_file","arguments":{"path":"a.txt","content":"x"}}',
                timestamp: 2,
            },
            {
                id: 'a-fn',
                role: 'assistant',
                content: '<|FunctionCallBegin|>{"name":"run_command","arguments":{"cmd":"pwd"}}<|FunctionCallEnd|>',
                timestamp: 3,
            },
        ]));

        const { result } = renderAssistantHook();

        expect(result.current.messages.find(m => m.id === 'u-tool')?.content).toBe('<tool_call[]> keep as user text');
        expect(result.current.messages.find(m => m.id === 'a-tool')?.content).toBe('visible');
        expect(result.current.messages.find(m => m.id === 'a-fn')?.content).toBe('');
    });

    it('strips leaked thinking protocol closers from restored reasoning', () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            {
                id: 'a-leak',
                role: 'assistant',
                content: '让我调用web_search来获取北京天气。\n</tool_value>\n</thinking>',
                reasoning: '让我调用web_search来获取北京天气。\n</tool_value>\n</thinking>',
                timestamp: 1,
            },
        ]));

        const { result } = renderAssistantHook();
        const restored = result.current.messages.find(m => m.id === 'a-leak');
        expect(restored?.reasoning).toBe('让我调用web_search来获取北京天气。');
        expect(restored?.content).toBe('让我调用web_search来获取北京天气。');
    });

    it('drops a persisted Browser echo field when restoring history', () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            {
                id: 'a-browser-field',
                role: 'assistant',
                content: '确认后我会用 browser 工具重试。',
                timestamp: 2,
                fields: [
                    { label: 'Browser', value: '**诊断结果：**' },
                    { label: 'Turn', value: 'fast · primary · auto' },
                ],
            },
        ]));

        const { result } = renderAssistantHook();
        const restored = result.current.messages.find(m => m.id === 'a-browser-field');
        expect(restored?.content).toContain('browser 工具');
        expect(restored?.fields).toEqual([
            { label: 'Turn', value: 'fast · primary · auto' },
        ]);
    });

    it('keeps legacy localStorage history when backend UI-state migration fails', async () => {
        const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
        const persistedMessages = [
            { id: 'legacy-user', role: 'user', content: 'legacy question', timestamp: 1 },
        ];
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify(persistedMessages));
        (SaveAIAssistantUIState as any).mockRejectedValueOnce(new Error('disk full'));

        try {
            renderAssistantHook();

            await waitFor(() => {
                expect(SaveAIAssistantUIState).toHaveBeenCalled();
            });
            expect(localStorage.getItem(AI_ASSISTANT_HISTORY_STORAGE_KEY)).toBe(JSON.stringify(persistedMessages));
        } finally {
            errorSpy.mockRestore();
        }
    });

    it('merges legacy localStorage history when backend UI-state is partial', async () => {
        const persistedMessages = [
            { id: 'legacy-user', role: 'user', content: 'legacy question', timestamp: 1 },
        ];
        mockUIState = { messages: [], prompts: ['backend prompt'] };
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify(persistedMessages));

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(result.current.messages.map(m => m.content)).toEqual(['legacy question']);
            expect(result.current.submittedPrompts).toEqual(['backend prompt']);
            expect(mockUIState.messages?.map((m: any) => m.content)).toEqual(['legacy question']);
            expect(localStorage.getItem(AI_ASSISTANT_HISTORY_STORAGE_KEY)).toBeNull();
        });
    });

    it('serializes backend UI-state writes so slow saves cannot overwrite newer state', async () => {
        const firstSave = deferred<void>();
        let firstPayload: any = null;
        const laterPayloads: any[] = [];
        (SaveAIAssistantUIState as any)
            .mockImplementationOnce(async (state: any) => {
                firstPayload = state;
                await firstSave.promise;
                mockUIState = state;
            })
            .mockImplementation(async (state: any) => {
                laterPayloads.push(state);
                mockUIState = state;
            });

        const { result } = renderAssistantHook();
        await waitFor(() => expect(LoadAIAssistantUIState).toHaveBeenCalled());

        await act(async () => {
            result.current.recordSubmittedPrompt('first prompt');
        });

        await waitFor(() => expect(SaveAIAssistantUIState).toHaveBeenCalledTimes(1));
        expect(firstPayload.prompts).toEqual(['first prompt']);

        await act(async () => {
            result.current.recordSubmittedPrompt('second prompt');
        });

        expect(SaveAIAssistantUIState).toHaveBeenCalledTimes(1);

        await act(async () => {
            firstSave.resolve();
            await firstSave.promise;
        });

        await waitFor(() => expect(SaveAIAssistantUIState).toHaveBeenCalledTimes(2));
        expect(laterPayloads.at(-1)?.prompts).toEqual(['first prompt', 'second prompt']);
        expect(mockUIState.prompts).toEqual(['first prompt', 'second prompt']);
    });

    it('does not mark failed backend UI-state saves as persisted', async () => {
        const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
        (SaveAIAssistantUIState as any)
            .mockRejectedValueOnce(new Error('temporary disk error'))
            .mockImplementation(async (state: any) => { mockUIState = state; });

        try {
            const { result, unmount } = renderAssistantHook();
            await waitFor(() => expect(LoadAIAssistantUIState).toHaveBeenCalled());

            await act(async () => {
                result.current.recordSubmittedPrompt('retry me');
            });

            await waitFor(() => expect(SaveAIAssistantUIState).toHaveBeenCalledTimes(1));
            expect(mockUIState.prompts).toEqual([]);

            unmount();

            await waitFor(() => expect(SaveAIAssistantUIState).toHaveBeenCalledTimes(2));
            expect(mockUIState.prompts).toEqual(['retry me']);
        } finally {
            errorSpy.mockRestore();
        }
    });

    it('clearHistory clears messages but preserves submitted prompt history', async () => {
        const { result, unmount } = renderAssistantHook();
        await waitFor(() => expect(LoadAIAssistantUIState).toHaveBeenCalled());

        await act(async () => {
            result.current.recordSubmittedPrompt('keep prompt');
            await result.current.sendMessage('clearable message');
        });

        await waitFor(() => expect(mockUIState.prompts).toEqual(['keep prompt']));

        await act(async () => {
            await result.current.clearHistory();
        });

        expect(result.current.messages).toEqual([]);
        await waitFor(() => {
            expect(mockUIState.messages).toEqual([]);
            expect(mockUIState.prompts).toEqual(['keep prompt']);
        });

        unmount();

        const { result: remounted } = renderAssistantHook();
        await waitFor(() => {
            expect(remounted.current.messages).toEqual([]);
            expect(remounted.current.submittedPrompts).toEqual(['keep prompt']);
        });
    });

    it('Property 3c: clearHistory prevents old persisted turns from polluting the next send', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'old-user', role: 'user', content: 'old question', timestamp: 1 },
            { id: 'old-assistant', role: 'assistant', content: 'old answer', timestamp: 2 },
        ]));

        const { result } = renderAssistantHook();
        expect(result.current.messages.some(m => m.content === 'old question')).toBe(true);

        await act(async () => {
            await result.current.clearHistory();
        });

        await act(async () => {
            await result.current.sendMessage('fresh start');
        });

        const contents = messageContents(result.current.messages);
        expect(contents).toContain('fresh start');
        expect(contents).not.toContain('old question');
        expect(contents).not.toContain('old answer');
    });

    it('keeps visible history when backend resets context and excludes older turns from later context', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'old-user', role: 'user', content: 'old question', timestamp: 1 },
            { id: 'old-assistant', role: 'assistant', content: 'old answer', timestamp: 2 },
        ]));
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({ text: 'new answer', clear_ui: true, request_id: req.request_id }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({ text: 'follow answer', request_id: req.request_id }));

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('new task');
        });

        expect(messageContents(result.current.messages)).toEqual([
            'old question',
            'old answer',
            'new task',
            'new answer',
        ]);
        await waitFor(() => {
            expect(mockUIState.messages?.length).toBeGreaterThan(0);
        });

        await act(async () => {
            await result.current.sendMessage('follow up');
        });

        const followRequest = parseSentRequest(1) as any;
        expect(followRequest.recent_messages?.map((m: any) => m.content)).toEqual([
            'new task',
            'new answer',
        ]);
    });

    it('clears visible history for explicit reset commands without reusing old context', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'old-user', role: 'user', content: 'old question', timestamp: 1 },
            { id: 'old-assistant', role: 'assistant', content: 'old answer', timestamp: 2 },
        ]));
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({ text: 'history cleared', clear_ui: true, request_id: req.request_id }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({ text: 'fresh answer', request_id: req.request_id }));

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('/clear');
        });

        expect(messageContents(result.current.messages)).toEqual([]);
        expect(localStorage.getItem(AI_ASSISTANT_HISTORY_STORAGE_KEY)).toBeNull();

        await act(async () => {
            await result.current.sendMessage('fresh start');
        });

        const freshRequest = parseSentRequest(1) as any;
        expect(freshRequest.recent_messages?.map((m: any) => m.content) ?? []).toEqual([]);
    });

    it('ignores stale foreground responses after clearHistory resets the active round', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('will be cleared');
        });
        const req = parseSentRequest();

        await act(async () => {
            await result.current.clearHistory();
        });
        expect(result.current.messages).toEqual([]);

        await act(async () => {
            pending.resolve({ text: '', error: 'stale error', fields: null, actions: null, request_id: req.request_id });
            await pending.promise;
        });

        expect(messageContents(result.current.messages)).not.toContain('stale error');
        expect(result.current.messages).toEqual([]);
    });
    it('rerender-only message changes do not rewrite persisted history', async () => {
        const saveStateSpy = SaveAIAssistantUIState as any;
        const removeItemSpy = vi.spyOn(Storage.prototype, 'removeItem');
        const { result, rerender } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('persist once');
        });

        await waitFor(() => {
            expect(saveStateSpy).toHaveBeenCalled();
        });
        const writesAfterSend = saveStateSpy.mock.calls.length;
        const removesAfterSend = removeItemSpy.mock.calls.length;

        rerender();

        await act(async () => {
            await Promise.resolve();
        });

        expect(saveStateSpy.mock.calls.length).toBe(writesAfterSend);
        expect(removeItemSpy.mock.calls.length).toBe(removesAfterSend);
    });

    it('keeps exactly one assistant placeholder for the active round', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('hello');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
        });

        expect(assistantMessages(result.current.messages).length).toBe(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('');

        await act(async () => {
            pending.resolve({ text: 'done', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages).length).toBe(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('done');
    });

    it('routes streamed tokens to the latest matching assistant message', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream please');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('hello'));
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('next round'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('next round');
        expect(result.current.streaming).toBe(false);
        expect(result.current.sending).toBe(true);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('next round');
        expect(result.current.sending).toBe(false);
        expect(result.current.streaming).toBe(false);
    });

    it('replaces streamed assistant prose at each LLM round instead of concatenating', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('copy the pdf');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('正在把 PDF 复制到当前工作区。'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01thinking about bash'));
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('正在复制 PDF 到当前工作区并投递到对话。'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01call bash now'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        const assistant = assistantMessages(result.current.messages)[0];
        expect(assistant.content).toBe('正在复制 PDF 到当前工作区并投递到对话。');
        // The thinking panel accumulates across rounds; only the answer draft
        // is replaced when a new round starts streaming.
        expect(assistant.reasoning).toBe('thinking about bash\ncall bash now');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('caps a settled turn\'s reasoning trail to the reload-time display cap', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();
        await act(async () => { await Promise.resolve(); });
        await act(async () => { void result.current.sendMessage('long think'); });

        const head = '思考开头标记。';
        const chunk = 'x'.repeat(2048);
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(`\x01${head}`));
            for (let i = 0; i < 12; i++) {
                emitRuntimeEvent('ai-assistant-token', requestEvent(`\x01${chunk}`));
            }
            // The trail stays whole while it streams; only settle caps it.
            await new Promise((resolve) => setTimeout(resolve, 120));
        });
        expect(assistantMessages(result.current.messages)[0].reasoning!.length).toBeGreaterThan(REASONING_DISPLAY_MAX_CHARS);

        await act(async () => {
            pending.resolve({ text: '完成。', error: '', fields: null, actions: null });
            await pending.promise;
        });
        const settled = assistantMessages(result.current.messages)[0];
        // The settled trail matches what a reload would show: head kept, the
        // middle elided by the same cap sanitizeChatMessageForDisplay applies.
        expect(settled.reasoning!.length).toBeLessThanOrEqual(REASONING_DISPLAY_MAX_CHARS + 4);
        expect(settled.reasoning!.startsWith(head)).toBe(true);
        expect(settled.reasoning).toContain('\n…\n');
    });

    it('retires an older settled tool turn once later turns settle', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();
        await act(async () => { await Promise.resolve(); });
        await act(async () => { void result.current.sendMessage('turn 0'); });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01第一轮思考'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('第一轮过程\n\n<!--maclaw-tool:run_command-->\n\n命令完成。'));
            await new Promise((resolve) => setTimeout(resolve, 120));
        });
        const firstRequest = parseSentRequest(0);
        await act(async () => {
            pending.resolve({ text: '第 0 轮终稿', error: '', fields: null, actions: null });
            await pending.promise;
        });

        // Four more quick turns settle on top, pushing round 0 out of the
        // newest-four window. The next finalize compacts it.
        for (let turn = 1; turn <= 4; turn++) {
            const turnPending = deferred<{ text: string; error: string; fields: null; actions: null }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => turnPending.promise);
            await act(async () => { void result.current.sendMessage(`turn ${turn}`); });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', requestEvent(turn));
                emitRuntimeEvent('ai-assistant-token', requestEvent(turn, `第 ${turn} 轮回答`));
                await new Promise((resolve) => setTimeout(resolve, 120));
                turnPending.resolve({ text: `第 ${turn} 轮终稿`, error: '', fields: null, actions: null });
                await turnPending.promise;
            });
        }

        const messages = result.current.messages.filter(m => m.role === 'assistant');
        const firstRoundRow = messages.find(m => m.requestId === (firstRequest.request_id || ''))!;
        expect(firstRoundRow).toBeDefined();
        // The retired round: thinking and transcript gone, terminal answer kept.
        expect(firstRoundRow.reasoning).toBeUndefined();
        expect(firstRoundRow.content).toBe('');
        expect(firstRoundRow.resultText).toBeTruthy();
        // The newest round stays whole.
        const lastRoundRow = messages.at(-1)!;
        expect(lastRoundRow.content).toContain('第 4 轮');
    });

    it('drops a hy3 forecast the parser rejected and keeps an earlier round', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();
        await act(async () => { void result.current.sendMessage('北京天气'); });

        const forecast = '根据搜索到的公开预报信息：北京今天 26°C，适合出行。';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01直接搜索。'));
            emitRuntimeEvent('ai-assistant-token', requestEvent(forecast));
            emitRuntimeEvent('ai-assistant-token', requestEvent('后半段不会刷回去'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x02'));
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('直接搜索。');

        const report = '这是上一轮已经保留的实质汇报，长度超过四十个字符，下一轮的预报草稿不能把它清掉。';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(report));
        });
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(forecast));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x02'));
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe(`${report}\n\n`);
        expect(assistantMessages(result.current.messages)[0].reasoning).toContain('直接搜索。');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps the previous round visible while the next round is waiting for its first token', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();
        await act(async () => { void result.current.sendMessage('keep stream visible'); });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('上一轮输出'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01上一轮思考'));
            // The first token paints now. A later reasoning token shares the 80ms flush.
            await new Promise((resolve) => setTimeout(resolve, 120));
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('上一轮输出');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('上一轮思考');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('上一轮输出');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('上一轮思考');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('新一轮输出'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01新一轮思考'));
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('新一轮输出');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('上一轮思考\n新一轮思考');
    });

    it('deduplicates cumulative stream snapshots for the active assistant message', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream cumulative snapshots');
        });

        const first = '第1步：修改 step2b_detect_nontext_pii 的 prompt，增加 bbox 坐标请求。';
        const second = `${first}\n\n修改1：扩展 is_fa_fp 为更通用的非文字检测标识。`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(first));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(second);
        await waitFor(() => {
            const savedState = (SaveAIAssistantUIState as any).mock.calls
                .map(([state]: [any]) => state)
                .find((state: any) => state?.messages?.some((message: any) => message.role === 'assistant' && message.content === second));
            expect(savedState).toBeTruthy();
            expect(JSON.stringify(savedState)).not.toContain('streamSnapshotMode');
            expect(JSON.stringify(savedState)).not.toContain('reasoningStreamSnapshotMode');
        });

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

	it('drops repeated full snapshots after snapshot mode is detected', async () => {
		const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
		(SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream repeated snapshots');
        });

        const first = 'Step 1: update the prompt to request bbox coordinates.';
        const second = `${first}\nStep 2: run the detector and verify outputs.`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(first));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(second);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps stream snapshot state aligned with role-prefix-stripped display text', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream role prefix snapshots');
        });

        const firstDisplay = 'Step 1: inspect the stream path.';
        const secondDisplay = `${firstDisplay}\nStep 2: normalize snapshots before buffering.`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(`Browser: ${firstDisplay}`));
            emitRuntimeEvent('ai-assistant-token', requestEvent(secondDisplay));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(secondDisplay);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps stream snapshot state aligned when role prefixes arrive split across tokens', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream split role prefix snapshots');
        });

        const firstDisplay = 'Step 1: inspect split role prefixes.';
        const secondDisplay = `${firstDisplay}\nStep 2: keep state aligned with display text.`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('Brow'));
            emitRuntimeEvent('ai-assistant-token', requestEvent(`ser: ${firstDisplay}`));
            emitRuntimeEvent('ai-assistant-token', requestEvent(secondDisplay));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(secondDisplay);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('strips split role prefixes even without a following cumulative snapshot', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream split role prefix only');
        });

        const body = 'Step 1: render only the assistant-visible text.';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('Brow'));
            emitRuntimeEvent('ai-assistant-token', requestEvent(`ser: ${body}`));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(body);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('flushes pending stream buffer before resetting snapshot state on a new round', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream buffered snapshot across new round');
        });

        const first = 'A'.repeat(24);
        const second = `${first}B`;
        const third = `${second}C`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(first));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(third));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(third);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('appends normalized buffered deltas without re-running snapshot overlap detection', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream buffered non-snapshot overlap');
        });

        const overlap = 'ABCDEFGHIJKLMNOPQRSTUVWX';
        const first = `Rendered prefix ${overlap}`;
        const second = overlap.slice(0, 12);
        const third = `${overlap.slice(12)} tail`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(first));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-token', requestEvent(third));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(`${first}${second}${third}`);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('preserves intentionally repeated long streamed deltas', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('repeat stream text');
        });

        const repeated = 'Repeat this exact substantial sentence intentionally.\n';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(repeated));
            emitRuntimeEvent('ai-assistant-token', requestEvent(repeated));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(repeated + repeated);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('trims a code-point snapshot overlap without splitting an emoji', () => {
        const prefix = `😀${'abcdefghijklmnopqrstuvwx'}`;
        const state = {
            content: `ZZZ${prefix}`,
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        const delta = applyIncomingStreamDelta(state, `${prefix} MORE TEXT HERE`);
        expect(Array.from(prefix).length).toBeGreaterThanOrEqual(24);
        expect(delta).toBe(' MORE TEXT HERE');
        expect(state.content).toBe(`ZZZ${prefix} MORE TEXT HERE`);
    });

    it('trims the longest suffix overlap when a shorter prefix is not a suffix', () => {
        const block = 'ABCDEFGHIJKLMNOPQRSTUVWXY';
        const state = {
            content: `ZZZ${block}`,
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        const delta = applyIncomingStreamDelta(state, `${block} more`);
        expect(Array.from(block).length).toBe(25);
        expect(delta).toBe(' more');
        expect(state.content).toBe(`ZZZ${block} more`);
    });

    it('matches a linear code-point overlap scan on gapped suffixes', () => {
        const scan = (existing: string, incoming: string) => {
            const points = Array.from(incoming);
            const max = Math.min(Array.from(existing).length, points.length);
            for (let length = max; length >= 24; length--) {
                const prefix = points.slice(0, length).join('');
                if (existing.endsWith(prefix)) return incoming.slice(prefix.length);
            }
            return incoming;
        };
        const repeated = 'abcdefghij'.repeat(3);
        const cases: Array<[string, string]> = [
            [`ZZZ😀${'abcdefghijklmnopqrstuvwx'}`, `😀${'abcdefghijklmnopqrstuvwx'} MORE TEXT HERE`],
            [`ZZZ${'ABCDEFGHIJKLMNOPQRSTUVWXY'}`, `${'ABCDEFGHIJKLMNOPQRSTUVWXY'} more`],
            [`NOPE${repeated}`, `${repeated}ZZ`],
            [`Prefix ${'🧪'.repeat(24)}`, `${'🧪'.repeat(24)} suffix`],
            [`${'abcd'.repeat(6)}TAIL`, `${'abcd'.repeat(6)}END`],
        ];
        for (const [existing, incoming] of cases) {
            const state = {
                content: existing,
                reasoning: '',
                contentSnapshotMode: false,
                reasoningSnapshotMode: false,
            };
            expect(applyIncomingStreamDelta(state, incoming)).toBe(scan(existing, incoming));
        }
    });

    it('appends a coalesced burst that repeats the visible tail', async () => {
        const existing = 'Alpha beta gamma delta epsilon.';
        const pieces = ['Alpha ', 'beta ', 'gamma ', 'delta ', 'epsilon. ', 'Next.'];
        const burst = pieces.join('');
        const freshState = () => ({
            content: existing,
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        });
        const perDelta = freshState();
        for (const piece of pieces) {
            expect(Array.from(piece).length).toBeLessThan(24);
            applyIncomingStreamDelta(perDelta, piece);
        }
        expect(perDelta.content).toBe(existing + burst);
        const overlapped = freshState();
        applyIncomingStreamDelta(overlapped, burst);
        expect(overlapped.content).not.toBe(perDelta.content);
        expect(overlapped.content.startsWith(existing)).toBe(true);
        expect(overlapped.content.length).toBeLessThan(perDelta.content.length);

        const thought = 'Reasoning tail that is already long enough.';
        const thoughtPieces = ['Reasoning ', 'tail that ', 'is already ', 'long enough.', ' More.'];
        const thoughtBurst = thoughtPieces.join('');
        const thoughtState = () => ({
            content: '',
            reasoning: thought,
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        });
        const thoughtPerDelta = thoughtState();
        for (const piece of thoughtPieces) {
            expect(Array.from(piece).length).toBeLessThan(24);
            applyIncomingStreamDelta(thoughtPerDelta, `\x01${piece}`);
        }
        expect(thoughtPerDelta.reasoning).toBe(thought + thoughtBurst);
        const thoughtOverlapped = thoughtState();
        applyIncomingStreamDelta(thoughtOverlapped, `\x01${thoughtBurst}`);
        expect(thoughtOverlapped.reasoning.length).toBeLessThan(thoughtPerDelta.reasoning.length);

        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('repeat a coalesced burst');
        });
        const req = parseSentRequest();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(existing));
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: burst,
                deltas: pieces,
            }));
            emitRuntimeEvent('ai-assistant-token', requestEvent(`\x01${thought}`));
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: `\x01${thoughtBurst}`,
                deltas: thoughtPieces.map(piece => `\x01${piece}`),
                sequence: 3,
            }));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(existing + burst);
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe(thought + thoughtBurst);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('trims a joined snapshot that arrives as one delta', async () => {
        const existing = 'Alpha beta gamma delta epsilon.';
        const burst = 'Alpha beta gamma delta epsilon. Next.';
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('trim one joined snapshot');
        });
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(existing));
            emitRuntimeEvent('ai-assistant-token', requestEvent(burst));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        const content = assistantMessages(result.current.messages)[0].content;
        expect(content.startsWith(existing)).toBe(true);
        expect(content).not.toBe(existing + burst);
        expect(content.length).toBeLessThan((existing + burst).length);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps the next coalesced piece when a role prefix ended on the previous one', async () => {
        const pieces = ['Hello\nBrowser: ', ' kept'];
        const perDelta = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        for (const piece of pieces) applyIncomingStreamDelta(perDelta, piece);
        expect(perDelta.content).toBe('Hello kept');
        const joined = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        applyIncomingStreamDelta(joined, pieces.join(''));
        expect(joined.content).toBe('Hello');

        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('role prefix across coalesced pieces');
        });
        const req = parseSentRequest();
        const assistant = () => assistantMessages(result.current.messages)[0];
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: pieces.join(''),
                deltas: pieces,
            }));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistant().content).toBe('Hello kept');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: 'Browser: hello',
                deltas: ['Brow', 'ser: hello'],
            }));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistant().content).toBe('hello');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: '\x01think',
                deltas: ['\x01thi', '\x01nk'],
                sequence: 4,
            }));
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: '\x01!',
                sequence: 5,
            }));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistant().reasoning).toBe('think!');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps text that follows a role prefix closed inside one coalesced burst', async () => {
        const pieces = ['Hello\n', 'Brow', 'ser: ', ' kept'];
        const perDelta = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        for (const piece of pieces) applyIncomingStreamDelta(perDelta, piece);
        expect(perDelta.content).toBe('Hello kept');
        const joined = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        applyIncomingStreamDelta(joined, pieces.join(''));
        expect(joined.content).toBe('Hello');

        const reasoningPieces = pieces.map(piece => `\x01${piece}`);
        const reasoningPerDelta = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        for (const piece of reasoningPieces) applyIncomingStreamDelta(reasoningPerDelta, piece);
        expect(reasoningPerDelta.reasoning).toBe('Hello kept');
        const reasoningJoined = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        applyIncomingStreamDelta(reasoningJoined, `\x01${pieces.join('')}`);
        expect(reasoningJoined.reasoning).toBe('Hello');

        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('role prefix closed inside a coalesced burst');
        });
        const req = parseSentRequest();
        const assistant = () => assistantMessages(result.current.messages)[0];
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: pieces.join(''),
                deltas: pieces,
            }));
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: `\x01${pieces.join('')}`,
                deltas: reasoningPieces,
                sequence: 4,
            }));
            emitRuntimeEvent('ai-assistant-token', JSON.stringify({
                request_id: req.request_id,
                text: '\x01!',
                sequence: 5,
            }));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistant().content).toBe('Hello kept');
        expect(assistant().reasoning).toBe('Hello kept!');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('processes a long token stream in linear time', () => {
        // Regression guard for the lazy StreamLane: folding every token through
        // `content + delta` was O(n²) over a long stream — the allocation rate
        // that starved the WebView renderer. A reintroduced eager fold blows
        // past this bound by an order of magnitude.
        const state = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        const start = performance.now();
        for (let i = 0; i < 5000; i += 1) {
            applyIncomingStreamDelta(state, `streamed token number ${i} `);
        }
        const elapsed = performance.now() - start;
        expect(state.content.length).toBeGreaterThan(100_000);
        expect(state.content.endsWith('streamed token number 4999 ')).toBe(true);
        expect(elapsed).toBeLessThan(2000);
    });

    it('keeps text that follows a role prefix closed across buffered tokens', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('role prefix closed across buffered tokens');
        });
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('Hello\n'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('Brow'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('ser: '));
            emitRuntimeEvent('ai-assistant-token', requestEvent(' kept'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('Hello kept');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('deduplicates unicode snapshot overlap without splitting emoji characters', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream emoji overlap');
        });

        const repeatedEmoji = '\u{1F9EA}'.repeat(24);
        const first = `Prefix ${repeatedEmoji}`;
        const second = `${repeatedEmoji} suffix`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent(first));
            emitRuntimeEvent('ai-assistant-token', requestEvent(second));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(`${first} suffix`);
        expect(assistantMessages(result.current.messages)[0].content).not.toContain('\uFFFD');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('keeps streamed thinking and appends final response reasoning', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01先分析问题。'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('最终答案'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('最终答案');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('先分析问题。');

        await act(async () => {
            pending.resolve({ text: '最终答案', reasoning: '再核对官方链路。', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('最终答案');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('先分析问题。\n再核对官方链路。');
    });

    it('deduplicates final reasoning that already contains streamed thinking', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01step one'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('answer'));
        });

        await act(async () => {
            pending.resolve({ text: 'answer', reasoning: 'step one\nstep two', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('step one\nstep two');
    });

    it('does not deduplicate unrelated final reasoning just because it contains a short streamed word', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01step'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('answer'));
        });

        await act(async () => {
            pending.resolve({ text: 'answer', reasoning: 'next step', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('step\nnext step');
    });

    it('does not deduplicate a short streamed prefix of final reasoning', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01step'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('answer'));
        });

        await act(async () => {
            pending.resolve({ text: 'answer', reasoning: 'stepwise plan', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('step\nstepwise plan');
    });

    it('deduplicates a substantial streamed prefix of final reasoning', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01step one'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('answer'));
        });

        await act(async () => {
            pending.resolve({ text: 'answer', reasoning: 'step one and then step two', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('step one and then step two');
    });

    it('does not merge final reasoning on incidental one-character overlap', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('show thinking');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', requestEvent('\x01streamed reasoning.'));
            emitRuntimeEvent('ai-assistant-token', requestEvent('answer'));
        });

        await act(async () => {
            pending.resolve({ text: 'answer', reasoning: '.final reasoning', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('streamed reasoning.\n.final reasoning');
    });

    it('keeps a final response that contains reasoning only', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('reasoning only');
        });

        await act(async () => {
            pending.resolve({ text: '', reasoning: 'checking path', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('checking path');
        await waitFor(() => {
            expect(mockUIState.messages.some((message: any) => message.content === '' && message.reasoning === 'checking path')).toBe(true);
        });
    });

    it('normalizes Go-style final Reasoning responses', async () => {
        const pending = deferred<{ Text: string; Reasoning: string; Error: string; Fields: null; Actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('go style reasoning');
        });

        await act(async () => {
            pending.resolve({ Text: '', Reasoning: 'go style thought', Error: '', Fields: null, Actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('go style thought');
    });

    it('filters control characters from terminal response text and reasoning', async () => {
        const pending = deferred<{ text: string; reasoning: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();
        await act(async () => {
            void result.current.sendMessage('sanitize terminal response');
        });

        await act(async () => {
            pending.resolve({ text: 'visible\u0000 answer', reasoning: '\x01private\u0085 thought', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('visible answer');
        expect(assistantMessages(result.current.messages)[0].reasoning).toBe('private thought');
    });

    it('filters control characters from terminal response errors', async () => {
        expect(sanitizeAIAssistantStreamText('backend\u0000 error')).toBe('backend error');
    });

    it('stream-done clears visual busy before the request promise resolves', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('hello');
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('hello'));
        });

        expect(result.current.streaming).toBe(true);
        expect(result.current.visualBusy).toBe(true);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);

        await act(async () => {
            pending.resolve({ text: 'hello', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('keeps overall sending active after stream-done while the request is still finishing tool work', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('hello');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('hello'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);

        await act(async () => {
            pending.resolve({ text: 'hello', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(result.current.sending).toBe(false);
    });

    it('shows event-driven goal continuation rounds as foreground chat output', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'goal-cont-abc123';
        const prompt = '[系统续接] 继续推进目标：实现一个 C++ 贪吃蛇';
        const displayText = '/goal 继续推进目标：实现一个 C++ 贪吃蛇';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: prompt,
                display_text: displayText,
            });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toBe(displayText);
        expect(messageContents(result.current.messages)).not.toContain(prompt);
        expect(result.current.messages.find(message => message.requestId === requestId)?.goalStageCommand).toBe('继续推进目标：实现一个 C++ 贪吃蛇');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: 'desktop-user' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: 'desktop-user', text: '正在创建项目结构' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: 'desktop-user', text: 'Coding Agent: running T1 - 写入源文件' });
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('正在创建项目结构');
        expect(result.current.progressMessages.map(message => message.content)).toEqual(['Coding Agent: running T1 - 写入源文件']);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '已完成本轮实现。',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
        expect(assistantMessages(result.current.messages)[0].content).toBe('已完成本轮实现。');
        expect(result.current.messages.find(message => message.requestId === requestId)?.goalStageSettled).toBe(true);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: 'goal-cont-next-step',
                session_key: 'desktop-user',
                text: '[系统续接][execute] 当前步骤',
                display_text: '目标清单\n✓ 1. 环境\n→ 2. 物理内核\n进度：第 3/50 轮',
            });
        });

        const checklists = result.current.messages.filter(message => message.kind === 'goalChecklist');
        expect(checklists).toHaveLength(1);
        expect(checklists[0].role).toBe('system');
        expect(checklists[0].content).toContain('→ 2. 物理内核');
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(result.current.messages.find(message => message.requestId === 'goal-cont-next-step')?.goalStageCommand).toBe('本轮只能提交步骤 2：物理内核');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', {
                request_id: 'goal-cont-recovered-later',
                session_key: 'desktop-user',
                text: '补回的输出',
            });
        });

        const afterRecovery = result.current.messages.filter(message => message.kind === 'goalChecklist');
        expect(afterRecovery).toHaveLength(1);
        expect(afterRecovery[0].content).toContain('→ 2. 物理内核');

        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                phase: 'execute',
                steps: [
                    { index: 1, title: '环境', status: 'done' },
                    { index: 2, title: '物理内核', status: 'progress' },
                    { index: 3, title: '渲染', status: 'pending' },
                ],
                turns_used: 2,
                max_turns: 50,
                tokens_used: 9,
                token_budget: 40,
            });
        });

        const fromRecord = result.current.messages.filter(message => message.kind === 'goalChecklist');
        expect(fromRecord).toHaveLength(1);
        expect(fromRecord[0].content).toBe([
            '目标清单',
            '✓ 1. 环境',
            '→ 2. 物理内核',
            '○ 3. 渲染',
            '进度：第 3/50 轮 | Token: 9/40',
        ].join('\n'));

        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                phase: 'execute',
                steps: null,
            });
        });
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('→ 2. 物理内核');

        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\other',
                phase: 'execute',
                steps: [{ index: 1, title: '别的任务', status: 'done' }],
                turns_used: 1,
                max_turns: 50,
            });
        });
        expect(result.current.messages.filter(message => message.kind === 'goalChecklist')).toHaveLength(1);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('→ 2. 物理内核');

        act(() => {
            forgetAIAssistantSessionRounds('desktop-user');
        });
        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                phase: 'execute',
                steps: [{ index: 1, title: '清空后的步骤', status: 'done' }],
                turns_used: 1,
                max_turns: 50,
            });
        });
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('→ 2. 物理内核');
    });

    it('retires the checklist card when the goal is deleted (goal-cleared)', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                phase: 'execute',
                steps: [
                    { index: 1, title: '环境', status: 'done' },
                    { index: 2, title: '物理内核', status: 'progress' },
                ],
                turns_used: 1,
                max_turns: 50,
            });
        });
        expect(result.current.messages.filter(message => message.kind === 'goalChecklist')).toHaveLength(1);

        // Deleting the goal emits the cleared record; the card must go with it
        // or the floating checklist would keep floating a goal that no longer
        // exists.
        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                goal_id: '',
                objective: '',
                status: 'cleared',
                phase: '',
                steps: null,
                visible: false,
            });
        });
        expect(result.current.messages.filter(message => message.kind === 'goalChecklist')).toHaveLength(0);

        // A later state event for the same session re-creates the card (a new goal).
        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user',
                phase: 'plan',
                steps: null,
            });
        });
        expect(result.current.messages.filter(message => message.kind === 'goalChecklist')).toHaveLength(1);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('正在分解');
    });

    it('keeps another session’s checklist card out of this transcript', async () => {
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user' });

        await act(async () => {
            emitRuntimeEvent('goal-state-changed', {
                user_id: 'desktop-user:C:/work/tasks/other',
                phase: 'execute',
                steps: [{ index: 1, title: '别的任务', status: 'done' }],
                turns_used: 1,
                max_turns: 50,
            });
        });
        // Not owned and not the active session: the other session's card never lands here.
        expect(result.current.messages.filter(message => message.kind === 'goalChecklist')).toHaveLength(0);
    });

    it('echoes a user command at once while a goal round still owns the foreground', async () => {
        const { result } = renderAssistantHook();
        const goalRequestId = 'goal-cont-echo-race';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: goalRequestId,
                session_key: 'desktop-user',
                text: '[系统续接][execute] 当前步骤',
                display_text: '目标清单\n→ 2. 物理内核',
            });
        });
        expect(result.current.sending).toBe(true);

        // The backend send is held until the goal round settles, but the
        // submitted command must be on the transcript right away — behind
        // goal rounds it used to stay hidden for minutes while the step
        // list kept moving.
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        let sendPromise: Promise<boolean> | null = null;
        await act(async () => {
            sendPromise = result.current.sendMessage('换一个新的命令');
        });

        const echoRows = result.current.messages.filter(message => message.role === 'user' && message.content === '换一个新的命令');
        expect(echoRows).toHaveLength(1);
        expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(0);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: goalRequestId,
                session_key: 'desktop-user',
                text: '本轮已完成。',
                error: '',
                fields: null,
                actions: null,
            });
        });

        await act(async () => {
            pending.resolve({ text: '好的。', error: '', fields: null, actions: null });
            expect(await sendPromise).toBe(true);
        });

        expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(1);
        expect(parseSentRequest(0).text).toBe('换一个新的命令');
        expect(result.current.messages.filter(message => message.role === 'user' && message.content === '换一个新的命令')).toHaveLength(1);
        expect(assistantMessages(result.current.messages).at(-1)?.content).toBe('好的。');
    });

    it('does not open a workbench round for a teammate wake', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'teammate-wake-1700000000000';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '[队友消息] Bot 1 stuck',
                display_text: '📨 Bot 1',
            });
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: 'desktop-user', text: '' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: 'desktop-user', text: '京东这组有重复任务' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: 'desktop-user', text: '收到，正在处理' });
            emitRuntimeEvent('ai-assistant-stream-done', { request_id: requestId, session_key: 'desktop-user', text: '' });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '京东这组有重复任务',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.messages).toHaveLength(0);
        expect(result.current.busySessionKeys).toEqual([]);
        expect(result.current.sending).toBe(false);
        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(takeTeammateWakeReplies()).toEqual([{ requestId, text: '京东这组有重复任务' }]);
    });

    it('tracks a backend continuation of a task that is not the visible tab', async () => {
        const hiddenSession = 'desktop-user:C:/work/tasks/hidden';
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:C:/work/tasks/visible' });
        const requestId = 'session-round-1700000000000';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: hiddenSession,
                text: '[系统续轮] 继续完成同一任务。',
                display_text: '接着做',
            });
        });

        // The visible transcript stays untouched, but the sidebar needs the task.
        expect(result.current.busySessionKeys).toEqual([]);
        expect(result.current.sending).toBe(false);
        expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);
        expect(result.current.messages).toHaveLength(0);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: hiddenSession, text: '继续实现' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: hiddenSession, text: 'Coding Agent: running T1' });
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);
        expect(assistantMessages(result.current.messages)).toHaveLength(0);
        expect(result.current.progressMessages).toHaveLength(0);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: hiddenSession,
                text: '本轮完成',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.sending).toBe(false);
    });

    it('keeps a bubao background round off the visible transcript until its tab opens', async () => {
        // 布宝 creates the task from its workbench: the round runs for a task
        // whose tab is intentionally not open. The mcp- request id must not
        // paint into the visible transcript just because that prefix used to
        // mean "detached backend round".
        const session = 'desktop-user:C:/work/tasks/bubao-created';
        const requestId = 'mcp-bubao-background';
        const { result, rerender } = renderHook(
            (props: { activeSessionKey: string }) => useAIAssistant({ activeSessionKey: props.activeSessionKey }),
            { initialProps: { activeSessionKey: 'desktop-user:C:/work/tasks/visible' } },
        );

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '查询北京天气，生成pdf',
                display_text: '查询北京天气，生成pdf',
                background: true,
            });
        });

        expect(result.current.messages).toHaveLength(0);
        expect(result.current.sending).toBe(false);
        expect(result.current.offscreenLiveSessionKeys).toEqual([session]);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '正在查询天气' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: session, text: '正在生成 PDF' });
        });

        expect(result.current.messages).toHaveLength(0);
        expect(result.current.progressMessages).toHaveLength(0);
        expect(result.current.offscreenLiveSessionKeys).toEqual([session]);

        // Opening the new task's own tab adopts the hidden round.
        rerender({ activeSessionKey: session });
        await waitFor(() => expect(result.current.busySessionKeys).toEqual([session]));
        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.messages.length).toBeGreaterThan(0);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: session,
                text: '北京今天晴，PDF 已生成。',
                error: '',
                fields: null,
                actions: null,
            });
        });
        expect(result.current.sending).toBe(false);
        expect(assistantMessages(result.current.messages).at(-1)?.content).toContain('PDF 已生成');
    });

    it('continues the same task without a user line or an error close', async () => {
        const session = 'desktop-user:C:/work/tasks/visible';
        const { result } = renderAssistantHook({ activeSessionKey: session });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: 'session-round-1700000000099',
                session_key: session,
                text: '[系统续轮] 继续完成同一任务。',
                display_text: '这轮推理额度已用完',
            });
        });

        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('');
    });

    it('shows remote-control turns as foreground chat on the controlled desktop', async () => {
        const session = 'desktop-user:C:/work/tasks/remote';
        const { result } = renderAssistantHook({ activeSessionKey: session });
        const requestId = 'desktop-ai-1700000000123456';
        const displayText = '〔远控〕北京天气，生成pdf';

        // The controlled desktop never sent this message: the backend must
        // announce the round or every stream event below is dropped as
        // unmatched, leaving the task chat empty while the task runs.
        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '北京天气，生成pdf',
                display_text: displayText,
            });
        });

        expect(result.current.sending).toBe(true);
        const userRows = result.current.messages.filter(message => message.role === 'user');
        expect(userRows).toHaveLength(1);
        expect(userRows[0].content).toBe(displayText);
        // Host-initiated here — the round did not start in this composer — but
        // the words behind the origin marker are the person's own, so the
        // goal row keeps them.
        expect(userRows[0].hostInitiated).toBe(true);
        expect(userRows[0].hostAuthored).toBeFalsy();
        expect(assistantMessages(result.current.messages)).toHaveLength(1);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '正在生成PDF' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: session, text: 'Coding Agent: 写入文件' });
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('正在生成PDF');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-stream-done', { request_id: requestId, session_key: session });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: session,
                text: '已生成北京天气.pdf',
                error: '',
            });
        });
        expect(result.current.sending).toBe(false);
        expect(assistantMessages(result.current.messages).at(-1)?.content).toBe('已生成北京天气.pdf');
    });

    it('stays busy across a quiet continuation until the next round or the hold expires', async () => {
        vi.useFakeTimers();
        try {
            const session = 'desktop-user:C:/work/tasks/visible';
            const requestId = 'req-quiet-handoff';
            const { result } = renderAssistantHook({ activeSessionKey: session });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: requestId,
                    session_key: session,
                    text: '继续优化',
                    display_text: '继续优化',
                });
            });
            expect(result.current.sending).toBe(true);

            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: requestId,
                    session_key: session,
                    text: '',
                    error: '',
                    response_source: 'session_round_continuation',
                });
            });
            expect(result.current.sending).toBe(true);

            await act(async () => { await vi.advanceTimersByTimeAsync(3999); });
            expect(result.current.sending).toBe(true);
            await act(async () => { await vi.advanceTimersByTimeAsync(1); });
            expect(result.current.sending).toBe(false);
        } finally {
            vi.useRealTimers();
        }
    });

    it('drops the busy hold once the next round finishes', async () => {
        vi.useFakeTimers();
        try {
            const session = 'desktop-user:C:/work/tasks/visible';
            const firstId = 'req-quiet-then-done';
            const nextId = 'session-round-1700000000200';
            const { result } = renderAssistantHook({ activeSessionKey: session });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: firstId,
                    session_key: session,
                    text: '继续优化',
                    display_text: '继续优化',
                });
            });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: firstId,
                    session_key: session,
                    text: '',
                    error: '',
                    response_source: 'session_round_continuation',
                });
            });
            expect(result.current.sending).toBe(true);

            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: nextId,
                    session_key: session,
                    text: '[系统续轮] 继续完成同一任务。',
                    display_text: '接着做',
                });
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: nextId,
                    session_key: session,
                    text: '对齐已经补上。',
                    error: '',
                });
            });
            expect(result.current.sending).toBe(false);
            expect(assistantMessages(result.current.messages).at(-1)?.content).toBe('对齐已经补上。');

            await act(async () => { await vi.advanceTimersByTimeAsync(4000); });
            expect(result.current.sending).toBe(false);
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps a hidden task running across a quiet continuation', async () => {
        vi.useFakeTimers();
        try {
            const hiddenSession = 'desktop-user:C:/work/tasks/hidden-handoff';
            const requestId = 'session-round-1700000000300';
            const { result, rerender } = renderHook(
                (props: { activeSessionKey: string }) => useAIAssistant({ activeSessionKey: props.activeSessionKey }),
                { initialProps: { activeSessionKey: 'desktop-user:C:/work/tasks/visible' } },
            );
            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: requestId,
                    session_key: hiddenSession,
                    text: '[系统续轮] 继续完成同一任务。',
                    display_text: '接着做',
                });
            });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: requestId,
                    session_key: hiddenSession,
                    text: '',
                    error: '',
                    response_source: 'session_round_continuation',
                });
            });
            expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);
            expect(result.current.sending).toBe(false);
            expect(result.current.messages).toHaveLength(0);

            rerender({ activeSessionKey: hiddenSession });
            expect(result.current.messages).toHaveLength(0);
            expect(result.current.sending).toBe(false);
            expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);

            await act(async () => { await vi.advanceTimersByTimeAsync(4000 - 1); });
            expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);
            await act(async () => { await vi.advanceTimersByTimeAsync(1); });
            expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        } finally {
            vi.useRealTimers();
        }
    });

    it('adopts a session-round continuation that started while another tab was visible', async () => {
        const session = 'desktop-user:C:/work/tasks/session-round';
        const requestId = 'session-round-1700000000001';
        const { result, rerender } = renderHook(
            (props: { activeSessionKey: string }) => useAIAssistant({ activeSessionKey: props.activeSessionKey }),
            { initialProps: { activeSessionKey: 'desktop-user:C:/work/tasks/visible' } },
        );

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '[系统续轮] 继续完成同一任务。',
                display_text: '接着做',
            });
        });
        expect(result.current.offscreenLiveSessionKeys).toEqual([session]);
        expect(result.current.messages).toHaveLength(0);

        rerender({ activeSessionKey: session });
        await waitFor(() => expect(result.current.busySessionKeys).toEqual([session]));

        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.sending).toBe(true);
        // Adoption is silent: only the assistant placeholder the rest of the
        // round writes into, no duplicated start row.
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(assistantMessages(result.current.messages)).toHaveLength(1);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '继续实现' });
        });
        expect(assistantMessages(result.current.messages)[0].content).toBe('继续实现');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: session,
                text: '本轮完成',
                error: '',
                fields: null,
                actions: null,
            });
        });
        expect(result.current.sending).toBe(false);
        expect(assistantMessages(result.current.messages)[0].content).toBe('本轮完成');
    });

    it('hands an offscreen continuation to the tab once its session becomes visible', async () => {
        const session = 'desktop-user:C:/work/tasks/handoff';
        const requestId = 'goal-cont-handoff';
        const { result, rerender } = renderHook(
            (props: { activeSessionKey: string }) => useAIAssistant({ activeSessionKey: props.activeSessionKey }),
            { initialProps: { activeSessionKey: 'desktop-user:C:/work/tasks/visible' } },
        );

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: 'continue',
                display_text: '接着做',
            });
        });
        expect(result.current.offscreenLiveSessionKeys).toEqual([session]);
        expect(result.current.busySessionKeys).toEqual([]);

        rerender({ activeSessionKey: session });
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '继续' });
        });

        // The visible transcript owns the round now; the sidebar signal does
        // not need (and must not keep) a second identity.
        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.busySessionKeys).toEqual([session]);
    });

    it('keeps the goal stage command when that stage finishes on another tab', async () => {
        const session = 'desktop-user:D:/tasks/goal-stage-offscreen';
        const requestId = 'goal-cont-offscreen-stage';
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/visible' });
        const prompt = [
            '[系统续接][execute] 按步骤执行目标：贪吃蛇',
            '',
            '本轮只能提交步骤 4：实现绘制与界面。已完成的步骤不要再调用 goal。',
        ].join('\n');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: prompt,
                display_text: '目标清单\n→ 9. 别的步骤 | Token: 9/40',
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: session,
                text: '绘制循环已经接上。',
            });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: session,
                text: '步骤 4 已完成。',
                error: '',
                fields: null,
                actions: null,
            });
        });

        const assistant = result.current.messages.find(message => message.requestId === requestId);
        expect(assistant?.goalStageCommand).toBe('本轮只能提交步骤 4：实现绘制与界面');
        expect(assistant?.goalStageSettled).toBe(true);
        expect(assistant?.content).toContain('步骤 4 已完成。');
    });

    it('shows a desktop deploy turn when its task tab opens after the round started', async () => {
        // Production switches tabs with setActiveSessionKey. The hook option
        // is not passed, so a one-click desktopd install that starts on the
        // task list used to stay on the welcome screen.
        const session = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/deploy-desktopd';
        const rawSession = 'desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\deploy-desktopd';
        const requestId = 'desktop-ai-1794750028698029700';
        const displayText = '〔一键部署〕在 znsoft@192.168.1.49 上部署 desktopd';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: rawSession,
                text: '用 ssh 登录下面这台 Linux 服务器，按安装文档完成部署。',
                display_text: displayText,
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '先看安装文档',
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '\u0001正在核对主机指纹',
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '准备登录远程服务器并阅读安装文档',
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '先看安装文档准备登录远程服务器并阅读安装文档。接下来执行命令。',
            });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: rawSession,
                text: '工具 · 执行命令 (ssh)\nssh znsoft@192.168.1.49',
            });
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([session]);
        expect(result.current.messages).toHaveLength(0);

        await act(async () => {
            setActiveSessionKey(session);
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.sending).toBe(true);
        const userRows = result.current.messages.filter(message => message.role === 'user');
        expect(userRows).toHaveLength(1);
        expect(userRows[0].content).toBe(displayText);
        const assistant = assistantMessages(result.current.messages)[0] as {
            content: string;
            reasoning?: string;
            toolCalls?: Array<{ name: string; detail: string }>;
        };
        expect(assistant.content).toContain('先看安装文档');
        expect(assistant.content.split('准备登录远程服务器并阅读安装文档').length - 1).toBe(1);
        expect(assistant.content).toContain('接下来执行命令');
        expect(assistant.content).not.toContain('正在核对主机指纹');
        expect(assistant.reasoning).toContain('正在核对主机指纹');
        expect(assistant.toolCalls?.some(call => call.name === 'ssh' && call.detail.includes('ssh znsoft@192.168.1.49'))).toBe(true);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '，继续安装',
            });
        });
        expect(assistantMessages(result.current.messages)[0].content).toContain('先看安装文档');
        expect(assistantMessages(result.current.messages)[0].content).toContain('，继续安装');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '先看安装文档准备登录远程服务器并阅读安装文档。接下来执行命令。，继续安装。收尾。',
            });
            // The first token after adopt paints immediately. Later pieces wait
            // for the stream flush.
            await new Promise(resolve => setTimeout(resolve, 200));
        });
        const afterSnapshot = assistantMessages(result.current.messages)[0].content;
        expect(afterSnapshot.split('准备登录远程服务器并阅读安装文档').length - 1).toBe(1);
        expect(afterSnapshot).toContain('收尾');
    });

    it('keeps a finished desktop deploy when its task tab opens after the reply', async () => {
        const session = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/deploy-desktopd-done';
        const rawSession = 'desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\deploy-desktopd-done';
        const requestId = 'desktop-ai-1794750028698029701';
        const displayText = '〔一键部署〕在 znsoft@192.168.1.49 上部署 desktopd';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: rawSession,
                text: '用 ssh 登录下面这台 Linux 服务器，按安装文档完成部署。',
                display_text: displayText,
            });
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: rawSession,
                text: '先看安装文档',
            });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: rawSession,
                text: '工具 · 执行命令 (ssh)\nssh znsoft@192.168.1.49',
            });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: rawSession,
                text: '部署完成：desktopd 已安装',
                error: '',
            });
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.sending).toBe(false);
        const taskRows = result.current.messages.filter(message => message.sessionKey === session);
        expect(taskRows.filter(message => message.role === 'user').map(message => message.content)).toEqual([displayText]);
        const assistant = taskRows.find(message => message.role === 'assistant') as {
            content: string;
            resultText?: string;
            toolCalls?: Array<{ name: string; detail: string }>;
        };
        expect(`${assistant.content}\n${assistant.resultText || ''}`).toContain('部署完成：desktopd 已安装');
        expect(assistant.toolCalls?.some(call => call.name === 'ssh' && call.detail.includes('ssh znsoft@192.168.1.49'))).toBe(true);
        expect(result.current.messages.filter(message => !message.sessionKey || message.sessionKey === 'desktop-user')).toHaveLength(0);

        await act(async () => {
            setActiveSessionKey(session);
        });
        expect(result.current.sending).toBe(false);
        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
    });

    it('keeps a hidden deploy when the final reply text is empty', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-empty-final';
        const requestId = 'desktop-ai-empty-final';
        const displayText = '〔一键部署〕在 znsoft@192.168.1.49 上部署 desktopd';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: displayText,
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '先看安装文档准备登录远程服务器并阅读安装文档。' });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: session,
                text: '工具 · 执行命令 (ssh)\nssh znsoft@192.168.1.49',
            });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: session,
                text: '',
                error: '',
            });
        });

        expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        expect(result.current.sending).toBe(false);
        const taskRows = result.current.messages.filter(message => message.sessionKey === session);
        expect(taskRows.filter(message => message.role === 'user').map(message => message.content)).toEqual([displayText]);
        const assistant = taskRows.find(message => message.role === 'assistant') as {
            content: string;
            toolCalls?: Array<{ name: string; detail: string }>;
        };
        expect(assistant.content).toContain('先看安装文档准备登录远程服务器并阅读安装文档。');
        expect(assistant.toolCalls?.some(call => call.detail.includes('ssh znsoft@192.168.1.49'))).toBe(true);
    });

    it('drops a hidden draft when the round is rejected before its tab opens', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-reject';
        const requestId = 'desktop-ai-reject';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕重写',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '先看安装文档' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0002' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '改写后的说明' });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const content = assistantMessages(result.current.messages)[0].content;
        expect(content).toContain('改写后的说明');
        expect(content).not.toContain('先看安装文档');
    });

    it('keeps a hidden status bullet on its own reasoning line', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-status';
        const requestId = 'desktop-ai-status';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕状态',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001• 正在连接' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001然后登录' });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const reasoning = (assistantMessages(result.current.messages)[0] as { reasoning?: string }).reasoning || '';
        expect(reasoning).toContain('• 正在连接\n然后登录');
    });

    it('replaces a hidden short draft when the next model round starts', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-next-round';
        const requestId = 'desktop-ai-next-round';
        const first = '先看一下。';
        const second = '正在复制 PDF 到当前工作区并投递到对话。';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕下一轮',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: first });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001thinking about bash' });
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: session, text: '' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: second });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001call bash now' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: `${second}收尾` });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const assistant = assistantMessages(result.current.messages)[0] as { content: string; reasoning?: string };
        expect(assistant.content).toContain(second);
        expect(assistant.content).toContain('收尾');
        expect(assistant.content.split(second).length - 1).toBe(1);
        expect(assistant.content).not.toContain(first);
        expect(assistant.reasoning).toBe('thinking about bash\ncall bash now');
    });

    it('keeps a hidden draft until the next round sends its first token', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-next-round-wait';
        const requestId = 'desktop-ai-next-round-wait';
        const first = '先看一下。';
        const second = '正在复制 PDF 到当前工作区并投递到对话。';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕等待下一轮',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: first });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001thinking about bash' });
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: session, text: '' });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });
        const opened = assistantMessages(result.current.messages)[0] as { content: string; reasoning?: string };
        expect(opened.content).toContain(first);
        expect(opened.reasoning).toBe('thinking about bash');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: second });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001call bash now' });
            await new Promise(resolve => setTimeout(resolve, 200));
        });
        const assistant = assistantMessages(result.current.messages)[0] as { content: string; reasoning?: string };
        expect(assistant.content).toBe(second);
        expect(assistant.content).not.toContain(first);
        expect(assistant.reasoning).toBe('thinking about bash\ncall bash now');
    });

    it('keeps hidden substantive prose when the next model round starts', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-keep-prose';
        const requestId = 'desktop-ai-keep-prose';
        const kept = '这是上一轮已经保留的实质汇报，长度超过四十个字符，下一轮的预报草稿不能把它清掉。';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕保留正文',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: kept });
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: session, text: '' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '补充一句。' });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const content = assistantMessages(result.current.messages)[0].content;
        expect(content).toContain(`${kept}\n\n补充一句。`);
    });

    it('keeps a hidden report when the next round is rejected', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-reject-next';
        const requestId = 'desktop-ai-reject-next';
        const kept = '这是上一轮已经保留的实质汇报，长度超过四十个字符，下一轮的预报草稿不能把它清掉。';
        const forecast = '根据搜索到的公开预报信息：北京今天 26°C，适合出行。';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕驳回下一轮',
            });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: kept });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001先核对主机。' });
            emitRuntimeEvent('ai-assistant-new-round', { request_id: requestId, session_key: session, text: '' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: forecast });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0001这轮预报作废。' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '\u0002' });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '改写后的说明' });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const assistant = assistantMessages(result.current.messages)[0] as { content: string; reasoning?: string };
        expect(assistant.content).toContain(`${kept}\n\n改写后的说明`);
        expect(assistant.content).not.toContain(forecast);
        expect(assistant.reasoning).toContain('先核对主机。');
        expect(assistant.reasoning).toContain('这轮预报作废。');
    });

    it('keeps one hidden card when the same command is reported again', async () => {
        const session = 'desktop-user:C:/work/tasks/deploy-ssh-once';
        const requestId = 'desktop-ai-ssh-once';
        const ssh = '工具 · 执行命令 (ssh)\nssh znsoft@192.168.1.49';
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: session,
                text: '部署',
                display_text: '〔一键部署〕同一条命令',
            });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: session, text: ssh });
            emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: session, text: '先看安装文档准备登录远程服务器并阅读安装文档。' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestId, session_key: session, text: ssh });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: session,
                text: '工具 · 执行命令 (ssh)\nssh znsoft@192.168.1.49 systemctl status desktopd',
            });
        });

        await act(async () => {
            setActiveSessionKey(session);
        });

        const calls = (assistantMessages(result.current.messages)[0] as {
            toolCalls?: Array<{ name: string; detail: string }>;
        }).toolCalls || [];
        expect(calls.filter(call => call.detail.includes('ssh znsoft@192.168.1.49') && !call.detail.includes('systemctl'))).toHaveLength(1);
        expect(calls.some(call => call.detail.includes('systemctl status desktopd'))).toBe(true);
    });

    it('expires an offscreen continuation that never reports a final response', async () => {
        vi.useFakeTimers();
        try {
            const hiddenSession = 'desktop-user:C:/work/tasks/hidden-expiry';
            const requestId = 'goal-cont-expiry';
            const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:C:/work/tasks/visible' });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: requestId,
                    session_key: hiddenSession,
                    text: 'continue',
                    display_text: '接着做',
                });
            });
            expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);

            // Activity before the deadline pushes the expiry out.
            await act(async () => { await vi.advanceTimersByTimeAsync(30 * 60 * 1000); });
            await act(async () => {
                emitRuntimeEvent('ai-assistant-token', { request_id: requestId, session_key: hiddenSession, text: 'still working' });
                await vi.advanceTimersByTimeAsync(30 * 60 * 1000);
            });
            expect(result.current.offscreenLiveSessionKeys).toEqual([hiddenSession]);

            // Silence past the refreshed bound drops the identity: a lost
            // terminal response must not hold the row in 进行中 forever.
            await act(async () => { await vi.advanceTimersByTimeAsync(11 * 60 * 1000); });
            expect(result.current.offscreenLiveSessionKeys).toEqual([]);
        } finally {
            vi.useRealTimers();
        }
    });

    it('recovers goal continuation output if the foreground start event was missed', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'goal-cont-missed-start';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '恢复后的流式输出',
            });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('Goal checklist');
        expect(assistantMessages(result.current.messages)[0].content).toBe('恢复后的流式输出');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '恢复后的最终输出',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.sending).toBe(false);
        expect(assistantMessages(result.current.messages)[0].content).toBe('恢复后的最终输出');
    });

    it('recovers a goal continuation when the task session key uses Windows separators', async () => {
        const activeKey = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/bird';
        const rawKey = 'desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\bird';
        setActiveSessionKey(activeKey);
        try {
            const { result } = renderAssistantHook();
            const requestId = 'goal-cont-win-sep';

            await act(async () => {
                emitRuntimeEvent('ai-assistant-token', {
                    request_id: requestId,
                    session_key: rawKey,
                    text: '第2步骨架已写好',
                });
            });

            expect(result.current.sending).toBe(true);
            expect(assistantMessages(result.current.messages)[0].content).toBe('第2步骨架已写好');

            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: requestId,
                    session_key: rawKey,
                    text: '第2步完成。',
                    error: '',
                    fields: null,
                    actions: null,
                });
            });

            expect(result.current.sending).toBe(false);
            expect(assistantMessages(result.current.messages)[0].content).toBe('第2步完成。');
        } finally {
            setActiveSessionKey('');
        }
    });

    it('does not recover a goal continuation that belongs to another task path', async () => {
        setActiveSessionKey('desktop-user:C:/Users/ma139/.maclaw/data/tasks/bird');
        try {
            const { result } = renderAssistantHook();

            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', {
                    request_id: 'goal-cont-other-task',
                    session_key: 'desktop-user:C:\\Users\\ma139\\.maclaw\\data\\tasks\\other',
                    text: '别的任务',
                    error: '',
                    fields: null,
                    actions: null,
                });
            });

            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages)).not.toContain('别的任务');
        } finally {
            setActiveSessionKey('');
        }
    });

    it('recovers goal continuation output from progress if the foreground start event was missed', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'goal-cont-progress-first';

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'Coding Agent: running T1 - 准备文件',
            });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toContain('Goal checklist');
        expect(result.current.progressMessages.map(message => message.content)).toEqual(['Coding Agent: running T1 - 准备文件']);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'progress-first done',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
        expect(assistantMessages(result.current.messages)[0].content).toBe('progress-first done');
    });

    it('keeps a goal continuation coding trail after an empty final response', async () => {
        const activeKey = 'desktop-user:D:/tasks/goal-trail-after-done';
        const rawKey = 'desktop-user:D:\\tasks\\goal-trail-after-done';
        setActiveSessionKey(activeKey);
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        try {
            const { result } = renderAssistantHook();
            await act(async () => {
                void result.current.sendMessage('/goal 优化在macos上的性能20%', { project_path: 'D:/tasks/goal-trail-after-done' });
                await Promise.resolve();
            });
            const ack = requestEvent();
            await act(async () => {
                pending.resolve({
                    text: '目标已开始：优化在macos上的性能20%',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: ack.request_id || '',
                });
                await pending.promise;
            });
            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('目标已开始：优化在macos上的性能20%');

            const requestId = 'goal-cont-macos-1';
            const thought = '先比对 qnsrc.tgz 和当前 src。';
            const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"建立 before/after 源码基线比对","turn_id":"turn-1","detail":"todo_write"}';
            const laterThought = '基线一致后再跑远端重建。';
            const emitJson = (name: string, payload: Record<string, unknown>) => {
                emitRuntimeEvent(name, JSON.stringify(payload));
            };
            await act(async () => {
                emitJson('ai-assistant-foreground-round-started', {
                    request_id: requestId,
                    session_key: rawKey,
                    text: '[系统续接][execute] 按步骤执行目标：优化在macos上的性能20%',
                    display_text: '目标清单\n→ 1. 建立 before/after 源码基线比对',
                });
                emitJson('ai-assistant-token', { request_id: requestId, session_key: rawKey, text: `\x01${thought}` });
                emitJson('ai-assistant-progress', { request_id: requestId, session_key: rawKey, text: tool });
                emitJson('ai-assistant-token', { request_id: requestId, session_key: rawKey, text: `\x01${laterThought}` });
            });
            await act(async () => {
                emitJson('ai-assistant-response', {
                    request_id: requestId,
                    session_key: rawKey,
                    text: '',
                    error: '',
                    fields: null,
                    actions: null,
                });
            });

            expect(result.current.sending).toBe(false);
            expect(result.current.progressMessages).toEqual([]);
            const assistant = result.current.messages.find(message => message.requestId === requestId);
            expect(assistant).toBeDefined();
            expect(assistant?.role).toBe('assistant');
            expect(assistant?.codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking']);
            expect(assistant?.codingTimeline?.[0]?.content).toContain(thought);
            expect(assistant?.codingTimeline?.[1]?.content).toContain('todo_write');
            expect(assistant?.codingTimeline?.[2]?.content).toContain(laterThought);
            expect(messageContents(result.current.messages).join('\n')).toContain('目标已开始：优化在macos上的性能20%');
        } finally {
            setActiveSessionKey('');
        }
    });

    it('does not resurrect forgotten goal continuation rounds from late events', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'goal-cont-forgotten';

        act(() => {
            forgetAIAssistantSessionRounds('desktop-user');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'late progress',
            });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'late final',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
        expect(messageContents(result.current.messages)).not.toContain('Goal checklist');
        expect(messageContents(result.current.messages)).not.toContain('late final');
    });

    it('allows a new goal continuation start after the session was forgotten', async () => {
        const { result } = renderAssistantHook();
        const requestId = 'goal-cont-new-after-forget';
        const displayText = '/goal 继续推进目标：重新开始';

        act(() => {
            forgetAIAssistantSessionRounds('desktop-user');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-foreground-round-started', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: '[系统续接] 继续推进目标：重新开始',
                display_text: displayText,
            });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'new progress',
            });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.messages.filter(message => message.role === 'user')).toHaveLength(0);
        expect(result.current.messages.find(message => message.kind === 'goalChecklist')?.content).toBe(displayText);
        expect(result.current.progressMessages.map(message => message.content)).toEqual(['new progress']);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: requestId,
                session_key: 'desktop-user',
                text: 'new final',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(result.current.sending).toBe(false);
        expect(assistantMessages(result.current.messages)[0].content).toBe('new final');
    });

    it('renders a goal failure notice as an error row without a user turn', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            emitRuntimeEvent('ai-continuation', {
                request_id: 'goal-notice-1',
                session_key: 'desktop-user',
                kind: 'notice',
                text: '未能分解任务',
                as_error: true,
            });
        });

        const roles = result.current.messages.map(message => message.role);
        expect(roles).not.toContain('user');
        expect(result.current.messages.map(message => message.content)).toContain('未能分解任务');
        expect(result.current.messages.find(message => message.content === '未能分解任务')?.role).toBe('error');
        expect(result.current.sending).toBe(false);
    });

    it('persists the buffered continuation tail when unmounting before the coalescer timer', async () => {
        const { result, unmount } = renderAssistantHook();
        const requestId = 'continuation-unmount-tail';

        await act(async () => {
            emitRuntimeEvent('ai-continuation', {
                request_id: requestId,
                session_key: 'desktop-user',
                kind: 'token',
                text: 'painted prefix ',
            });
            emitRuntimeEvent('ai-continuation', {
                request_id: requestId,
                session_key: 'desktop-user',
                kind: 'token',
                text: 'buffered tail',
            });
        });
        expect(assistantMessages(result.current.messages)[0]?.content).toBe('painted prefix ');

        unmount();

        await waitFor(() => {
            const saved = (SaveAIAssistantUIState as any).mock.calls.at(-1)?.[0];
            expect(saved?.messages?.find((message: any) => message.requestId === requestId)?.content).toBe('painted prefix buffered tail');
        });
    });

    it('persists a buffered /btw tail when unmounting before the query finishes', async () => {
        const pending = deferred<{ text: string; error: string }>();
        (SendBtwQuery as any).mockImplementationOnce(() => pending.promise);
        const { result, unmount } = renderAssistantHook();

        await act(async () => {
            void result.current.sendBtwMessage('side query');
            await Promise.resolve();
        });
        const requestId = (SendBtwQuery as any).mock.calls[0]?.[1] as string;
        expect(requestId).toBeTruthy();
        await act(async () => {
            emitRuntimeEvent('ai-btw-token', { request_id: requestId, text: 'painted prefix ' });
            emitRuntimeEvent('ai-btw-token', { request_id: requestId, text: 'buffered tail' });
        });
        expect(assistantMessages(result.current.messages)[0]?.content).toBe('painted prefix ');

        unmount();

        await waitFor(() => {
            const saved = (SaveAIAssistantUIState as any).mock.calls.at(-1)?.[0];
            expect(saved?.messages?.find((message: any) => message.requestId === requestId)?.content).toBe('painted prefix buffered tail');
        });
    });

    it('treats stream-done as activity for the foreground timeout window', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('long post-stream work');
                await Promise.resolve();
            });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', requestEvent());
                emitRuntimeEvent('ai-assistant-token', requestEvent('partial'));
                await vi.advanceTimersByTimeAsync(239_000);
                emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
                await vi.advanceTimersByTimeAsync(1_000);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('超时');

            await act(async () => {
                await vi.advanceTimersByTimeAsync(238_999);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('超时');

            await act(async () => {
                pending.resolve({ text: 'done', error: '', fields: null, actions: null });
                await pending.promise;
            });
        } finally {
            vi.useRealTimers();
        }
    });

    it('treats hidden backend heartbeats as activity even when they carry only session scope', async () => {
        await expectProgressPayloadTimeoutBehavior(
            { session_key: 'desktop-user', text: '__heartbeat__' },
            { expectAlive: true, prompt: 'long coding task' },
        );
    });

    it('normalizes legacy stream-event casing before applying timeout activity', async () => {
        await expectProgressPayloadTimeoutBehavior(
            (req: { request_id: string; text: string }) => ({ RequestID: req.request_id, SessionKey: 'desktop-user', Text: '__heartbeat__' }),
            { expectAlive: true, prompt: 'long legacy event task' },
        );
    });

    it('filters control characters from streamed ACP content', async () => {
        expect(sanitizeAIAssistantStreamText('visible\u0000 text\u0085')).toBe('visible text');
        expect(sanitizeAIAssistantStreamText('\x01private\u0000 reasoning')).toBe('\x01private reasoning');
        expect(sanitizeAIAssistantStreamText('I am \uEB90Kate')).toBe('I am Kate');
        expect(sanitizeAIAssistantStreamText('\x01think\uEB90ing')).toBe('\x01thinking');
        expect(sanitizeAIAssistantStreamText('reason\u25A1ing\uFFFC\uFFFD')).toBe('reasoning');
        expect(sanitizeAIAssistantStreamText('\x01The\u0001 user')).toBe('\x01The user');
        expect(visibleAppendedChatText('\x01The\x01 user\x01Ma\x01Cl')).toBe('The userMaCl');
        const glued = {
            content: '',
            reasoning: '',
            contentSnapshotMode: false,
            reasoningSnapshotMode: false,
        };
        expect(applyIncomingStreamDelta(glued, '\x01The\x01 user\x01 wants')).toBe('\x01The user wants');
        expect(glued.reasoning).toBe('The user wants');
        expect(applyIncomingStreamDelta(glued, 'desktop\x01d and Ma\x01Cl')).toBe('desktopd and MaCl');
        expect(glued.content).toBe('desktopd and MaCl');
        expect(applyIncomingStreamDelta(glued, '\x02')).toBe('\x02');
        expect(applyIncomingStreamDelta(glued, '\x02kept')).toBe('\x02kept');
        expect(glued.content).toBe('desktopd and MaCl');
        const clean = 'The user wants desktopd';
        expect(sanitizeAIAssistantStreamText(clean)).toBe(clean);
        expect(sanitizeAIAssistantStreamText('\x01' + clean)).toBe('\x01' + clean);
        expect(sanitizeAIAssistantStreamText('\x02')).toBe('\x02');
        expect(sanitizeAIAssistantStreamText('\x02visible\u0000')).toBe('\x02visible');
        expect(sanitizeAIAssistantStreamText('visible\x02')).toBe('visible');
    });

    it('parses Wails JSON-string heartbeats before applying timeout activity', async () => {
        await expectProgressPayloadTimeoutBehavior(
            JSON.stringify({ session_key: 'desktop-user', text: '__heartbeat__' }),
            { expectAlive: true, prompt: 'long Wails event task' },
        );
    });

    it('does not let another session heartbeat reset the foreground timeout', async () => {
        await expectProgressPayloadTimeoutBehavior(
            { session_key: 'desktop-user:C:/other', text: '__heartbeat__' },
            { activeSessionKey: 'desktop-user:C:/work', expectAlive: false, prompt: 'long project task', timeoutSec: 1800, projectPath: 'C:/work' },
        );
    });

    it('treats matching project-session heartbeats as foreground activity', async () => {
        await expectProgressPayloadTimeoutBehavior(
            { session_key: 'desktop-user:C:/work', text: '__heartbeat__' },
            { activeSessionKey: 'desktop-user:C:/work', expectAlive: true, prompt: 'long matching project task', timeoutSec: 1800, projectPath: 'C:/work' },
        );
    });

    it('gives workbench project sessions a longer activity timeout floor', async () => {
        vi.useFakeTimers();
        try {
            const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/work/bird2' });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: 'wb-wave-1', text: '', session_key: 'desktop-user:D:/work/bird2', display_text: 'workbench wave',
                });
                await vi.advanceTimersByTimeAsync(600_001);
            });
            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');

            await act(async () => {
                await vi.advanceTimersByTimeAsync(1_199_998);
            });
            expect(result.current.sending).toBe(true);

            await act(async () => {
                await vi.advanceTimersByTimeAsync(2);
            });
            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('1800秒无响应');
        } finally {
            vi.useRealTimers();
        }
    });

    it('re-arms the activity timeout while the backend still runs the turn', async () => {
        // The watchdog fires on DELIVERY silence, not on backend death. While
        // the loop is live the round must stay open (the 2026-12-21 report:
        // a two-hour coding loop under the error bubble).
        let backendAlive = true;
        const originalGo = (window as any).go;
        (window as any).go = {
            main: {
                App: {
                    IsAIAssistantSessionTurnActive: () => backendAlive,
                },
            },
        };
        vi.useFakeTimers();
        try {
            const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/work/bird2' });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: 'wb-live-1', text: '', session_key: 'desktop-user:D:/work/bird2', display_text: 'workbench wave',
                });
            });

            // Far past one window: the fire probes the backend, gets "alive",
            // and re-arms instead of killing.
            await act(async () => {
                await vi.advanceTimersByTimeAsync(1_800_001);
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');

            // The re-armed window keeps guarding: a second silent window also
            // re-arms while the turn stays live.
            await act(async () => {
                await vi.advanceTimersByTimeAsync(1_800_001);
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');

            // The backend turn really ends; the next lapsed window kills.
            backendAlive = false;
            await act(async () => {
                await vi.advanceTimersByTimeAsync(1_800_001);
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('1800秒无响应');
        } finally {
            (window as any).go = originalGo;
            vi.useRealTimers();
        }
    });

    it('kills the round without re-arming when the backend reports no live turn', async () => {
        const originalGo = (window as any).go;
        (window as any).go = {
            main: {
                App: {
                    IsAIAssistantSessionTurnActive: () => false,
                },
            },
        };
        vi.useFakeTimers();
        try {
            const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/work/bird2' });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-foreground-round-started', {
                    request_id: 'wb-dead-1', text: '', session_key: 'desktop-user:D:/work/bird2', display_text: 'workbench wave',
                });
                await vi.advanceTimersByTimeAsync(1_800_001);
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('1800秒无响应');
        } finally {
            (window as any).go = originalGo;
            vi.useRealTimers();
        }
    });

    it('does not let a stale request heartbeat reset the active foreground timeout', async () => {
        await expectProgressPayloadTimeoutBehavior(
            { request_id: 'stale-request', session_key: 'desktop-user', text: '__heartbeat__' },
            { expectAlive: false },
        );
    });

    it('does not treat same-session progress without a request id as timeout activity', async () => {
        await expectProgressPayloadTimeoutBehavior(
            { session_key: 'desktop-user', text: 'running but unscoped' },
            { expectAlive: false },
        );
    });

    it('preserves streamed output when a foreground round times out', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('long post-stream work');
                await Promise.resolve();
            });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', requestEvent());
                emitRuntimeEvent('ai-assistant-token', requestEvent('partial output'));
                await vi.advanceTimersByTimeAsync(100);
                emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
                await vi.advanceTimersByTimeAsync(600_001);
            });

            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages)).toContain('partial output');
            expect(messageContents(result.current.messages).join('\n')).toContain('请求超时');
            expect(assistantMessages(result.current.messages)[0].content).toBe('partial output');
        } finally {
            vi.useRealTimers();
        }
    });

    it('uses configured foreground response timeout from config', async () => {
        vi.useFakeTimers();
        try {
            (LoadConfig as any).mockResolvedValueOnce(new corelib.AppConfig({
                show_ai_trace_entry: false,
                trial_reflect_enabled: false,
                agent_response_timeout_sec: 600,
            }));
            const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                await Promise.resolve();
                await Promise.resolve();
            });
            expect(LoadConfig).toHaveBeenCalled();

            await act(async () => {
                void result.current.sendMessage('honor configured timeout');
                await Promise.resolve();
            });

            await act(async () => {
                await vi.advanceTimersByTimeAsync(240_001);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');

            await act(async () => {
                await vi.advanceTimersByTimeAsync(360_000);
            });

            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('600秒无响应');
        } finally {
            vi.useRealTimers();
        }
    });

    it('uses locally saved foreground response timeout without waiting for backend event', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                await Promise.resolve();
                window.dispatchEvent(new CustomEvent('maclaw-config-changed', {
                    detail: new corelib.AppConfig({ agent_response_timeout_sec: 600 }),
                }));
                await Promise.resolve();
            });

            await act(async () => {
                void result.current.sendMessage('honor locally saved timeout');
                await Promise.resolve();
            });

            await act(async () => {
                await vi.advanceTimersByTimeAsync(240_001);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');

            await act(async () => {
                await vi.advanceTimersByTimeAsync(360_000);
            });

            expect(result.current.sending).toBe(false);
            expect(messageContents(result.current.messages).join('\n')).toContain('600秒无响应');
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps sending true after the foreground response returns while an AI session is still active', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-active-session',
            job_id: 'job-active-session',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-active-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-active-session',
                    job_id: 'job-active-session',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-active-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-active-session',
                    job_id: 'job-active-session',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('keep watching');
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('keeps sending true when the active AI session matches by job id only', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            job_id: 'job-only-active-session',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-job-only-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    job_id: 'job-only-active-session',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-job-only-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    job_id: 'job-only-active-session',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('track by job id');
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('keeps the pending AI task lock when refresh events only retain the tracked session id', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-session-id-refresh',
            job_id: 'job-session-id-refresh',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-refresh-by-id',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-session-id-refresh',
                    job_id: 'job-session-id-refresh',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-refresh-by-id',
                    launch_source: 'ai',
                    status: 'busy',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-refresh-by-id',
                    launch_source: 'ai',
                    status: 'busy',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('keep tracking by session id');
        });

        expect(result.current.sending).toBe(true);

        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.sending).toBe(true);
        });
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('does not turn an active remote AI task into a foreground response timeout', async () => {
        vi.useFakeTimers();
        try {
            mockSendResponse = {
                text: 'remote task is still running',
                error: '',
                fields: null,
                actions: null,
                request_id: 'req-default',
                deferred: true,
                run_id: 'run-active-timeout',
                job_id: 'job-active-timeout',
            };
            (ListRemoteSessionSummaries as any).mockResolvedValue([
                {
                    id: 'sess-active-timeout',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-active-timeout',
                    job_id: 'job-active-timeout',
                },
            ]);

            const { result } = renderAssistantHook();

            await act(async () => {
                await result.current.sendMessage('long remote task');
            });

            expect(result.current.sending).toBe(true);

            await act(async () => {
                await vi.advanceTimersByTimeAsync(600_001);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('超时');
        } finally {
            vi.useRealTimers();
        }
    });

    it('does not keep sending true for unrelated remote sessions', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-expected-session',
            job_id: 'job-expected-session',
        };
        (ListRemoteSessionSummaries as any).mockResolvedValueOnce([
            {
                id: 'sess-other-ai',
                launch_source: 'ai',
                status: 'busy',
                run_id: 'run-other-session',
                job_id: 'job-other-session',
            },
            {
                id: 'sess-terminal-match',
                launch_source: 'ai',
                status: 'exited',
                run_id: 'run-expected-session',
                job_id: 'job-expected-session',
            },
            {
                id: 'sess-non-ai-match',
                launch_source: 'manual',
                status: 'busy',
                run_id: 'run-expected-session',
                job_id: 'job-expected-session',
            },
        ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('finish only when the matching ai task is active');
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('clears the pending AI task lock after the tracked remote session exits', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-finished-session',
            job_id: 'job-finished-session',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-finished-session',
                    job_id: 'job-finished-session',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-finished-session',
                    job_id: 'job-finished-session',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-ai',
                    launch_source: 'ai',
                    status: 'exited',
                    run_id: 'run-finished-session',
                    job_id: 'job-finished-session',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('wait for exit');
        });

        expect(result.current.sending).toBe(true);

        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.sending).toBe(false);
        });
    });

    it('clears pending AI task progress when the tracked remote session exits', async () => {
        mockSendResponse = {
            text: 'remote task is still running',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-finished-progress',
            job_id: 'job-finished-progress',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-progress',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-finished-progress',
                    job_id: 'job-finished-progress',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-progress',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-finished-progress',
                    job_id: 'job-finished-progress',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-finished-progress',
                    launch_source: 'ai',
                    status: 'exited',
                    run_id: 'run-finished-progress',
                    job_id: 'job-finished-progress',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('wait for exit progress');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: 'req-default', text: 'running remote task' });
        });
        expect(result.current.progressMessages).toHaveLength(1);

        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.sending).toBe(false);
            expect(result.current.progressMessages).toEqual([]);
        });
    });

    it('cancels the tracked AI task session when only the pending remote task remains', async () => {
        mockSendResponse = {
            text: '\u{1F514} 编程会话还在运行中。回复「继续」可以继续看护，回复其它内容正常对话。',
            error: '',
            fields: null,
            actions: null,
            request_id: 'req-default',
            deferred: true,
            run_id: 'run-cancel-session',
            job_id: 'job-cancel-session',
        };
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                {
                    id: 'sess-cancel-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-cancel-session',
                    job_id: 'job-cancel-session',
                },
            ])
            .mockResolvedValueOnce([
                {
                    id: 'sess-cancel-ai',
                    launch_source: 'ai',
                    status: 'busy',
                    run_id: 'run-cancel-session',
                    job_id: 'job-cancel-session',
                },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('cancel later');
        });

        await act(async () => {
            await result.current.cancelSession();
        });

        expect(CancelAIAssistantTask).toHaveBeenCalledWith('sess-cancel-ai');
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();
        expect(result.current.sending).toBe(false);
    });

    it('finalizes an empty terminal response into a visible fallback with trace details', async () => {
        const pending = deferred<any>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('make pdf');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        await act(async () => {
            pending.resolve({
                text: '',
                error: '',
                fields: null,
                actions: null,
                trace_summary: 'PDF generation stopped before writing the file',
                trace_event_count: 4,
                evidence_count: 2,
                run_id: 'run-empty-result',
                job_id: 'job-empty-result',
            });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toContain('任务已结束，但没有生成可展示的结果。');
        expect(assistantMessages(result.current.messages)[0].content).toContain('PDF generation stopped before writing the file');
        expect(assistantMessages(result.current.messages)[0].fields).toBeUndefined();
        expect(assistantMessages(result.current.messages)[0].actions).toBeUndefined();
        expect(result.current.sending).toBe(false);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('shows failed empty terminal responses as a failure fallback', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: 'PDF generation failed after tool execution',
            trace_status: 'failed',
            run_id: 'run-failed-empty',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('make pdf');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务未完成可交付结果。PDF generation failed after tool execution');
    });

    it('suppresses conversational echo summaries with punctuation for short chit-chat replies', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '结果：没事。',
            run_id: 'run-empty-conversation-zh-punct',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('没事。');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('suppresses english conversational echo summaries with punctuation for short chit-chat replies', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: 'summary: nothing...',
            run_id: 'run-empty-conversation-en-punct',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('nothing...');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('suppresses ok-style conversational echo summaries', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: 'summary: okay.',
            run_id: 'run-empty-conversation-ok',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('okay.');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('keeps direct short chit-chat replies visible instead of applying empty fallback', async () => {
        mockSendResponse = {
            text: '好，没问题。我在这，有需要随时叫我。',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '',
            run_id: 'run-direct-chitchat',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('没事。');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('好，没问题。我在这，有需要随时叫我。');
    });

    it('keeps direct english short chit-chat replies visible instead of applying empty fallback', async () => {
        mockSendResponse = {
            text: 'No problem. I\'m here if you need anything.',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '',
            run_id: 'run-direct-chitchat-en',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('nothing...');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('No problem. I\'m here if you need anything.');
    });

    it('suppresses prompt-like empty terminal summaries to avoid repeating user input', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '请帮我生成一个 PDF，并保存在当前工作目录',
            run_id: 'run-empty-prompt-like',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('make pdf');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('suppresses conversational echo summaries for short chit-chat replies', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '没事',
            run_id: 'run-empty-conversation-zh',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('没事');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('suppresses conversational echo summaries for short english chit-chat replies', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: 'nothing',
            run_id: 'run-empty-conversation-en',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('nothing');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。');
    });

    it('keeps execution-like empty terminal summaries visible', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '文件 review.pdf 已准备好，但未返回正文摘要',
            run_id: 'run-empty-execution-like',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('make pdf');
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务已结束，但没有生成可展示的结果。文件 review.pdf 已准备好，但未返回正文摘要');
    });

    it('finalizes the active tail message without changing streamed content when no terminal status is reported', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('tail finalize');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('streamed'));
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('streamed');
    });

    it('replaces streamed partial content with failed terminal fallback', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; trace_status: string; trace_summary: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('tail finalize');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', req);
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: 'streamed' });
            emitRuntimeEvent('ai-assistant-stream-done', req);
        });

        await act(async () => {
            pending.resolve({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                trace_status: 'failed',
                trace_summary: 'LLM stream failed after partial output',
            });
            await pending.promise;
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('任务未完成可交付结果。LLM stream failed after partial output');
    });

    it('replaces streamed partial content with response.error instead of appending a second message', async () => {
        const pending = deferred<{ text: string; reasoning?: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('tail finalize error');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', req);
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: 'streamed' });
        });

        await act(async () => {
            pending.resolve({
                text: '',
                error: 'LLM 调用失败: status=529',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            });
            await pending.promise;
        });

        expect(result.current.messages.filter(message => message.role === 'assistant' || message.role === 'error')).toHaveLength(1);
        expect(result.current.messages.find(message => message.role === 'error')?.content).toBe('LLM 调用失败: status=529');
        expect(messageContents(result.current.messages)).not.toContain('streamed');
    });

    it('keeps the plan sentence when the loop stops with no_progress', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('read the dwg');
        });

        const req = requestEvent();
        const sentence = '先从 GitHub 上取一份目录清单。';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', req);
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: sentence });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '工具 · 执行命令 (download_file)\nhttps://example.invalid/a.dwg' });
        });

        await act(async () => {
            pending.resolve({
                text: sentence,
                error: 'no_progress',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            });
            await pending.promise;
        });

        const assistant = [...result.current.messages].reverse().find((message) => message.role === 'assistant');
        expect(assistant?.content).toContain(sentence);
        expect(assistant?.content || '').not.toContain('no_progress');
        expect(assistant?.resultText).toBe('先从 GitHub 上取一份目录清单。');
        expect(assistant?.resultStatus).toBe('incomplete');
        expect(result.current.messages.some((message) => message.role === 'error')).toBe(false);
    });

    it('keeps a failed terminal sentence and marks the turn incomplete', async () => {
        const pending = deferred<{ text: string; error: string; trace_status: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('北京天气，生成pdf');
        });

        const req = requestEvent();
        const announcement = '我先查一下北京今天的天气，然后生成 PDF 给你。';
        const sentence = 'required work is still open.';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', req);
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: announcement });
        });

        await act(async () => {
            pending.resolve({
                text: sentence,
                error: sentence,
                trace_status: 'failed',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            });
            await pending.promise;
        });

        const assistant = [...result.current.messages].reverse().find((message) => message.role === 'assistant');
        expect(assistant?.content).toContain(sentence);
        expect(assistant?.content || '').not.toContain(announcement);
        expect(assistant?.resultStatus).toBe('incomplete');
        expect(result.current.messages.some((message) => message.role === 'error')).toBe(false);
    });

    it.each([
        ['请求超时', 'partial output before timeout'],
        ['context deadline exceeded', 'partial output before deadline'],
        ['request time out', 'partial output before spaced timeout'],
    ])('preserves streamed partial content when backend returns timeout-like error %s', async (errorText, partialText) => {
        await expectStreamedPartialPreservedOnBackendError(errorText, partialText);
    });

    it('keeps streamed tokens on the active tail message across many updates', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('stream a lot');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            for (let i = 0; i < 50; i++) {
                emitRuntimeEvent('ai-assistant-token', requestEvent(String(i % 10)));
            }
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('01234567890123456789012345678901234567890123456789');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('repeated stream transitions do not change sending state or duplicate placeholders', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('hello');
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
            emitRuntimeEvent('ai-assistant-stream-done', requestEvent());
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(assistantMessages(result.current.messages)).toHaveLength(1);

        await act(async () => {
            pending.resolve({ text: 'done', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('cancelSession preserves active round content, marks it cancelled, and ignores stale completion', async () => {
        const first = deferred<{ text: string; error: string; fields: null; actions: null }>();
        const second = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(() => first.promise)
            .mockImplementationOnce(() => second.promise);
        (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('retry first request');

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('first request');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', requestEvent());
            emitRuntimeEvent('ai-assistant-token', requestEvent('partial'));
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('partial');

        let cancelResult;
        await act(async () => {
            cancelResult = await result.current.cancelSession();
        });

        expect(cancelResult).toEqual({ canceledText: 'retry first request' });
        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith('desktop-user');
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();
        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe(`partial\n${CANCELED_BY_USER_LINE}`);
        expect(result.current.sending).toBe(false);

        await act(async () => {
            void result.current.sendMessage('second request');
        });

        await act(async () => {
            second.resolve({ text: 'fresh reply', error: '', fields: null, actions: null });
            await second.promise;
        });

        expect(messageContents(result.current.messages)).toContain('first request');
        expect(messageContents(result.current.messages)).toContain('second request');
        expect(messageContents(result.current.messages)).toContain(`partial\n${CANCELED_BY_USER_LINE}`);
        expect(messageContents(result.current.messages)).toContain('fresh reply');

        await act(async () => {
            first.resolve({ text: 'stale reply', error: '', fields: null, actions: null });
            await first.promise;
        });

        expect(messageContents(result.current.messages)).not.toContain('stale reply');
        expect(assistantMessages(result.current.messages)).toHaveLength(2);
        expect(assistantMessages(result.current.messages).map(m => m.content)).toEqual([
            `partial\n${CANCELED_BY_USER_LINE}`,
            'fresh reply',
        ]);
    });

    it('cancelSession clears live progress and stops the deferred response timeout', async () => {
        vi.useFakeTimers();
        try {
            mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
            (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('');
            const { result } = renderAssistantHook();

            await act(async () => {
                await result.current.sendMessage('cancel deferred request');
            });

            const req = requestEvent();
            await act(async () => {
                emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'running task' });
            });
            expect(result.current.progressMessages).toHaveLength(1);

            await act(async () => {
                await result.current.cancelSession();
            });

            expect(result.current.sending).toBe(false);
            expect(result.current.progressMessages).toEqual([]);

            await act(async () => {
                await vi.advanceTimersByTimeAsync(240_001);
            });

            expect(messageContents(result.current.messages).join('\n')).not.toContain('请求超时');
            expect(result.current.sending).toBe(false);
        } finally {
            vi.useRealTimers();
        }
    });

    it('sendMessage waits for backend cancel before starting next foreground request', async () => {
        const first = deferred<{ text: string; error: string; fields: null; actions: null }>();
        const cancel = deferred<string>();
        const second = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(() => first.promise)
            .mockImplementationOnce(() => second.promise);
        (CancelAIAssistantSessionForSession as any).mockImplementationOnce(() => cancel.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('first request');
            await Promise.resolve();
        });

        await act(async () => {
            void result.current.cancelSession();
            await Promise.resolve();
        });

        await act(async () => {
            void result.current.sendMessage('second request');
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith('desktop-user');
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();
        expect(SendAIAssistantMessage).toHaveBeenCalledTimes(1);

        await act(async () => {
            cancel.resolve('first request');
            await cancel.promise;
            await Promise.resolve();
        });

        expect(SendAIAssistantMessage).toHaveBeenCalledTimes(2);

        await act(async () => {
            second.resolve({ text: 'fresh reply', error: '', fields: null, actions: null });
            await second.promise;
        });

        await act(async () => {
            first.resolve({ text: 'stale reply', error: '', fields: null, actions: null });
            await first.promise;
        });

        expect(messageContents(result.current.messages)).toContain('second request');
        expect(messageContents(result.current.messages)).toContain('fresh reply');
        expect(messageContents(result.current.messages)).not.toContain('stale reply');
    });

    it('cancelSession targets the active project session key', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('project request');

        const { result } = renderHook(() => useAIAssistant({ activeSessionKey: 'desktop-user:D:/work/project' }));

        await act(async () => {
            void result.current.sendMessage('project request', { project_path: 'D:/work/project' });
            await Promise.resolve();
        });

        await act(async () => {
            await result.current.cancelSession();
        });

        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith('desktop-user:D:/work/project');
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();

        await act(async () => {
            pending.resolve({ text: 'stale project reply', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('stale canceled requests do not clear the next round response timeout controller', async () => {
        vi.useFakeTimers();
        try {
            const first = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; deferred: boolean }>();
            const second = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; deferred: boolean }>();
            (SendAIAssistantMessage as any)
                .mockImplementationOnce(() => first.promise)
                .mockImplementationOnce(() => second.promise);
            (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('');

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('first slow request');
                await Promise.resolve();
            });

            await act(async () => {
                await result.current.cancelSession();
            });

            await act(async () => {
                void result.current.sendMessage('second slow request');
                await Promise.resolve();
                await Promise.resolve();
            });

            expect(SendAIAssistantMessage).toHaveBeenCalledTimes(2);

            const secondReq = requestEvent();

            await act(async () => {
                first.resolve({ text: 'stale done', error: '', fields: null, actions: null, request_id: 'stale-request', deferred: false });
                await first.promise;
            });

            await act(async () => {
                await vi.advanceTimersByTimeAsync(60_000);
                emitRuntimeEvent('ai-assistant-progress', { request_id: secondReq.request_id, text: 'second still alive' });
            });

            await act(async () => {
                await vi.advanceTimersByTimeAsync(10_000);
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages).join('\n')).not.toContain('超时');

            await act(async () => {
                second.resolve({ text: '', error: '', fields: null, actions: null, request_id: secondReq.request_id || '', deferred: true });
                await second.promise;
                emitRuntimeEvent('ai-assistant-response', { request_id: secondReq.request_id || '', text: 'fresh done' });
            });
        } finally {
            vi.useRealTimers();
        }
    });

    it('cancelSession skips backend cancel when already idle', async () => {
        const { result } = renderAssistantHook();

        let cancelResult;
        await act(async () => {
            cancelResult = await result.current.cancelSession();
        });

        expect(cancelResult).toEqual({ canceledText: '' });
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();
        expect(result.current.sending).toBe(false);
        expect(result.current.messages).toEqual([]);
    });

    it('cancelSession settles a durable running snapshot without an active round', async () => {
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.cancelSession(undefined, true);
        });

        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith('desktop-user');
        expect(result.current.sending).toBe(false);
        expect(result.current.messages).toEqual([]);
    });

    it('normalizes structured unfinished slot payloads into assistant messages', async () => {
        mockSendResponse = {
            text: '检测到未完成任务',
            error: '',
            actions: null,
            unfinished_slot: {
                slot_id: 'slot-1',
                title: '继续 Daily Paper',
                summary: '还差最后一轮整理',
                project_path: 'D:/work/project',
                status: 'pending_resume',
                actions: [
                    { label: '继续上次任务', command: '__resume_unfinished__ slot-1', style: 'default' },
                    { label: '开始新任务', command: '__start_new_task__', style: 'default' },
                ],
            },
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('新的消息');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.unfinishedSlot).toEqual({
            slotID: 'slot-1',
            title: '继续 Daily Paper',
            summary: '还差最后一轮整理',
            projectPath: 'D:/work/project',
            status: 'pending_resume',
            actions: [
                { label: '继续上次任务', command: '__resume_unfinished__ slot-1', style: 'default' },
                { label: '开始新任务', command: '__start_new_task__', style: 'default' },
            ],
        });
    });

    it('normalizes legacy unfinished_task payloads into assistant messages', async () => {
        mockSendResponse = {
            text: '\u68c0\u6d4b\u5230\u672a\u5b8c\u6210\u4efb\u52a1',
            error: '',
            unfinished_task: {
                slot_id: 'slot-task',
                title: '\u7ee7\u7eed\u4efb\u52a1',
                status: 'interrupted',
                actions: [
                    { label: '\u7ee7\u7eed\u4e0a\u6b21\u4efb\u52a1', command: '__resume_unfinished__ slot-task', style: 'default' },
                ],
            },
        };

        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.sendMessage('\u7ee7\u7eed');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.unfinishedSlot).toEqual({
            slotID: 'slot-task',
            title: '\u7ee7\u7eed\u4efb\u52a1',
            summary: undefined,
            projectPath: undefined,
            status: 'interrupted',
            actions: [
                { label: '\u7ee7\u7eed\u4e0a\u6b21\u4efb\u52a1', command: '__resume_unfinished__ slot-task', style: 'default' },
            ],
        });
    });

    it('marks the originating unfinished slot as resumed immediately after its action is selected', async () => {
        mockSendResponse = {
            text: 'unfinished task',
            error: '',
            unfinished_slot: {
                slot_id: 'slot-resume-ui',
                status: 'interrupted',
                actions: [{ label: 'Resume', command: '__resume_unfinished__ slot-resume-ui', style: 'default' }],
            },
        };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('check task');
        });
        mockSendResponse = { text: 'continuing', error: '' };

        await act(async () => {
            await result.current.executeAction('__resume_unfinished__ slot-resume-ui');
        });

        const slot = result.current.messages.find(message => message.unfinishedSlot?.slotID === 'slot-resume-ui')?.unfinishedSlot;
        expect(slot?.status).toBe('resumed');
        expect(slot?.actions).toEqual([]);
    });

    it('clears both recovery buttons when the unfinished slot is dismissed', async () => {
        mockSendResponse = {
            text: 'unfinished task',
            error: '',
            unfinished_slot: {
                slot_id: 'slot-dismiss-ui',
                status: 'interrupted',
                actions: [
                    { label: 'Resume', command: '__resume_unfinished__ slot-dismiss-ui', style: 'default' },
                    { label: 'Start new task', command: '__dismiss_unfinished__ slot-dismiss-ui', style: 'default' },
                ],
            },
        };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('check task');
        });
        mockSendResponse = { text: 'started', error: '' };

        await act(async () => {
            await result.current.executeAction('__dismiss_unfinished__ slot-dismiss-ui');
        });

        const message = result.current.messages.find(message => message.unfinishedSlot?.slotID === 'slot-dismiss-ui');
        expect(message?.unfinishedSlot?.status).toBe('dismissed');
        expect(message?.unfinishedSlot?.actions).toEqual([]);
        expect(message?.content).toBe('unfinished task');
    });

    it('drops the continue-choice notice after the unfinished slot is dismissed', async () => {
        mockSendResponse = {
            text: '检测到未完成任务：查看驱网服务器状态。选择“继续上次任务”可继续。',
            error: '',
            unfinished_slot: {
                slot_id: 'slot-notice',
                status: 'interrupted',
                actions: [
                    { label: 'Resume', command: '__resume_unfinished__ slot-notice', style: 'default' },
                    { label: 'Start new task', command: '__dismiss_unfinished__ slot-notice', style: 'default' },
                ],
            },
        };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('check task');
        });
        mockSendResponse = { text: 'started', error: '' };

        await act(async () => {
            await result.current.executeAction('__dismiss_unfinished__ slot-notice');
        });

        const message = result.current.messages.find(item => item.unfinishedSlot?.slotID === 'slot-notice');
        expect(message?.content).toBe('');
        expect(message?.unfinishedSlot?.status).toBe('dismissed');
    });

    it('normalizes structured recoverable session payloads into assistant messages', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            recoverable_session: {
                session_id: 'sess-1',
                tool: 'claude',
                title: '\u7ee7\u7eed Daily Paper',
                summary: '\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406',
                project_path: 'D:/work/project',
                status: 'exited',
                exit_reason: 'token_limit',
                resume_session_id: 'resume-123',
                resume_count: 2,
                last_progress: '\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406',
                actions: [
                    { label: '\u6062\u590d\u4f1a\u8bdd', command: '__resume_session__ sess-1', style: 'default' },
                    { label: '\u5ffd\u7565\u4f1a\u8bdd', command: '__dismiss_recoverable_session__ sess-1', style: 'danger' },
                ],
            },
        };

        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.sendMessage('\u7ee7\u7eed');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('');
        expect(assistantMsg?.recoverableSession).toEqual({
            sessionID: 'sess-1',
            tool: 'claude',
            title: '\u7ee7\u7eed Daily Paper',
            summary: '\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406',
            projectPath: 'D:/work/project',
            status: 'exited',
            exitReason: 'token_limit',
            resumeSessionID: 'resume-123',
            resumeCount: 2,
            lastProgress: '\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406',
            actions: [
                { label: '\u6062\u590d\u4f1a\u8bdd', command: '__resume_session__ sess-1', style: 'default' },
                { label: '\u5ffd\u7565\u4f1a\u8bdd', command: '__dismiss_recoverable_session__ sess-1', style: 'danger' },
            ],
        });

        await waitFor(() => {
            expect(mockUIState.messages?.some((m: any) => m.recoverableSession?.sessionID === 'sess-1')).toBe(true);
        });

        mockSendResponse = { text: 'ok', error: '' };
        await act(async () => {
            await result.current.executeAction('__resume_session__ sess-1');
        });

        const updatedRecoverableMsg = result.current.messages.find(m => m.recoverableSession?.sessionID === 'sess-1');
        expect(updatedRecoverableMsg?.recoverableSession?.actions).toEqual([
            { label: '\u5ffd\u7565\u4f1a\u8bdd', command: '__dismiss_recoverable_session__ sess-1', style: 'danger' },
        ]);
    });

    it('sends persisted structured task handoff cards as concise follow-up context', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: any) => ({
                text: '',
                error: '',
                request_id: req.request_id,
                recoverable_session: {
                    session_id: 'sess-context',
                    title: '\u7ee7\u7eed Daily Paper',
                    summary: '\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406',
                    project_path: 'D:/work/project',
                    status: 'exited',
                },
            }))
            .mockImplementationOnce(async (req: any) => ({ text: 'ok', error: '', request_id: req.request_id }));

        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.sendMessage('\u7ee7\u7eed');
        });
        await act(async () => {
            await result.current.sendMessage('\u8865\u5145\u4e00\u4e0b');
        });

        const followRequest = parseSentRequest(1) as any;
        expect(followRequest.recent_messages?.map((m: any) => m.content)).toEqual([
            '\u7ee7\u7eed',
            expect.stringContaining('Assistant showed recoverable session card'),
        ]);
        expect(followRequest.recent_messages?.[1]?.content).toContain('title=\u7ee7\u7eed Daily Paper');
        expect(followRequest.recent_messages?.[1]?.content).toContain('progress=\u8fd8\u5dee\u6700\u540e\u4e00\u8f6e\u6574\u7406');
    });

    it('executeAction routes explicit unfinished slot commands through sendMessage options', async () => {
        const calls: any[] = [];
        (SendAIAssistantMessage as any).mockImplementation(async (req: any) => {
            calls.push(req);
            return { text: 'ok', error: '', fields: null, actions: null, request_id: req.request_id || 'req' };
        });

        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.executeAction('__resume_unfinished__ slot-99');
            await result.current.executeAction('__start_new_task__');
            await result.current.executeAction('__dismiss_unfinished__ slot-99');
            await result.current.executeAction('__resume_session__ sess-99');
            await result.current.executeAction('__dismiss_recoverable_session__ sess-99');
        });

        expect(calls[0]?.resume_slot_id).toBe('slot-99');
        expect(calls[0]?.ui_action).toBe(true);
        expect(calls[0]?.text).toBe('\u7ee7\u7eed\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1');
        expect(calls[0]?.lang).toBe('zh-Hans');
        expect(calls[1]?.start_new_task).toBe(true);
        expect(calls[1]?.text).toBe('\u5f00\u59cb\u4e00\u4e2a\u65b0\u4efb\u52a1');
        expect(calls[1]?.lang).toBe('zh-Hans');
        expect(calls[2]?.dismiss_slot_id).toBe('slot-99');
        expect(calls[2]?.start_new_task).toBe(true);
        expect(calls[2]?.text).toBe('\u5ffd\u7565\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1');
        expect(calls[2]?.lang).toBe('zh-Hans');
        expect(calls[3]?.resume_session_id).toBe('sess-99');
        expect(calls[3]?.ui_action).toBe(true);
        expect(calls[3]?.text).toBe('\u6062\u590d\u4f1a\u8bdd');
        expect(calls[3]?.lang).toBe('zh-Hans');
        expect(calls[4]?.dismiss_recoverable_session_id).toBe('sess-99');
        expect(calls[4]?.ui_action).toBe(true);
        expect(calls[4]?.text).toBe('\u5ffd\u7565\u4f1a\u8bdd');
        expect(calls[4]?.lang).toBe('zh-Hans');
        const userMessages = result.current.messages.filter(m => m.role === 'user');
        expect(userMessages[0]?.content).toBe('\u7ee7\u7eed\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1');
        expect(userMessages[2]?.content).toBe('\u5ffd\u7565\u4e0a\u6b21\u672a\u5b8c\u6210\u4efb\u52a1');
        expect(userMessages[3]?.content).toBe('\u6062\u590d\u4f1a\u8bdd');
        expect(userMessages[4]?.content).toBe('\u5ffd\u7565\u4f1a\u8bdd');
    });

    it('executeAction confirms workflow abort through the injected dialog before sending', async () => {
        const showConfirm = vi.fn()
            .mockResolvedValueOnce(false)
            .mockResolvedValueOnce(true);
        const calls: any[] = [];
        (SendAIAssistantMessage as any).mockImplementation(async (req: any) => {
            calls.push(req);
            return { text: 'ok', error: '', fields: null, actions: null, request_id: req.request_id || 'req' };
        });

        const { result } = renderAssistantHook({ lang: 'zh-Hans', showConfirm });

        await act(async () => {
            await result.current.executeAction('__wf_review__ abort');
        });

        expect(showConfirm).toHaveBeenCalledWith(
            expect.stringContaining('\u786e\u5b9a\u8981\u4e2d\u6b62\u5f53\u524d\u5de5\u4f5c\u6d41\u5417'),
            '\u4e2d\u6b62\u5f53\u524d\u5de5\u4f5c\u6d41\uff1f',
            { confirmText: '\u4e2d\u6b62', cancelText: '\u53d6\u6d88', confirmVariant: 'danger' },
        );
        expect(calls).toHaveLength(0);

        await act(async () => {
            await result.current.executeAction('__wf_review__ abort');
        });

        expect(calls[0]?.text).toBe('__wf_review__ abort');
        expect(calls[0]?.ui_action).toBe(true);
    });

    it('executeAction keeps project tab action commands on the active project session', async () => {
        const calls: any[] = [];
        (SendAIAssistantMessage as any).mockImplementation(async (req: any) => {
            calls.push(req);
            return { text: 'ok', error: '', fields: null, actions: null, request_id: req.request_id || 'req' };
        });

        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/action-project', lang: 'zh-Hans' });

        await act(async () => {
            await result.current.executeAction('__resume_unfinished__ slot-project');
            await result.current.executeAction('__dismiss_recoverable_session__ sess-project');
            await result.current.executeAction('plain project action');
        });

        expect(calls[0]?.project_path).toBe('D:/tasks/action-project');
        expect(calls[0]?.resume_slot_id).toBe('slot-project');
        expect(calls[1]?.project_path).toBe('D:/tasks/action-project');
        expect(calls[1]?.dismiss_recoverable_session_id).toBe('sess-project');
        expect(calls[2]?.project_path).toBe('D:/tasks/action-project');
        expect(calls[2]?.ui_action).toBe(true);
        expect(calls[2]?.text).toBe('plain project action');
        expect(result.current.messages.filter(m => m.role === 'user').every(m => m.sessionKey === 'desktop-user:D:/tasks/action-project')).toBe(true);
    });

    it('normalizes confirmation payloads into assistant messages', async () => {
        mockSendResponse = {
            text: '请先确认',
            error: '',
            fields: null,
            actions: [
                { label: '确认并开始', command: '确认，按这个开始', style: 'default' },
                { label: '取消', command: '取消这个任务', style: 'default' },
            ],
            confirmation: {
                id: 'c1',
                summary: '我理解你想让我修复登录问题',
                task_type: 'coding',
                target_paths: ['D:/work/project'],
                planned_actions: ['检查登录流程'],
                risk_flags: ['会修改代码'],
                revision_hints: ['如目录不对请直接改正'],
                status: 'pending',
            },
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('修登录 bug');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('请先确认');
        expect(assistantMsg?.confirmation).toEqual({
            id: 'c1',
            summary: '我理解你想让我修复登录问题',
            taskType: 'coding',
            targetPaths: ['D:/work/project'],
            plannedActions: ['检查登录流程'],
            riskFlags: ['会修改代码'],
            revisionHints: ['如目录不对请直接改正'],
            status: 'pending',
        });
        expect(assistantMsg?.actions).toEqual([
            { label: '确认并开始', command: '确认，按这个开始', style: 'default' },
            { label: '取消', command: '取消这个任务', style: 'default' },
        ]);
    });

    it('supports PascalCase confirmation payload fields', async () => {
        mockSendResponse = {
            Text: '请确认再继续',
            Error: '',
            Actions: null,
            Confirmation: {
                ID: 'c2',
                Summary: '默认工作目录：D:/fixed/project',
                TaskType: 'coding',
                TargetPaths: ['D:/fixed/project'],
                PlannedActions: ['修改代码'],
                RiskFlags: ['影响现有逻辑'],
                RevisionHints: ['补充正确目录'],
                Status: 'pending',
                Labels: {
                    Title: '执行前确认',
                    Status: '状态',
                    TargetPaths: '目标路径',
                    PlannedActions: '计划操作',
                    RiskFlags: '风险标记',
                    RevisionHints: '修订提示',
                },
            },
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('继续');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('请确认再继续');
        expect(assistantMsg?.confirmation).toEqual({
            id: 'c2',
            summary: '默认工作目录：D:/fixed/project',
            taskType: 'coding',
            targetPaths: ['D:/fixed/project'],
            plannedActions: ['修改代码'],
            riskFlags: ['影响现有逻辑'],
            revisionHints: ['补充正确目录'],
            status: 'pending',
            labels: {
                title: '执行前确认',
                status: '状态',
                target_paths: '目标路径',
                planned_actions: '计划操作',
                risk_flags: '风险标记',
                revision_hints: '修订提示',
            },
        });
    });

    it('marks the latest confirmation as running before approval request resolves', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        mockSendResponse = {
            text: '请先确认',
            error: '',
            fields: null,
            actions: [
                { label: '确认并开始', command: '确认，按这个开始', style: 'default' },
            ],
            confirmation: {
                id: 'c1',
                summary: '我理解你想让我修复登录问题',
                task_type: 'coding',
                target_paths: ['D:/work/project'],
                planned_actions: ['检查登录流程'],
                risk_flags: ['会修改代码'],
                revision_hints: ['如目录不对请直接改正'],
                status: 'pending',
            },
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('修登录 bug');
        });

        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        await act(async () => {
            void result.current.executeAction('确认，按这个开始');
        });

        const assistantMsgs = assistantMessages(result.current.messages);
        expect(assistantMsgs).toHaveLength(2);
        expect(assistantMsgs[0].confirmation?.status).toBe('running');
        expect(assistantMsgs[1].content).toBe('');

        await act(async () => {
            pending.resolve({ text: '已开始处理', error: '', fields: null, actions: null });
            await pending.promise;
        });

        const finalAssistantMsgs = assistantMessages(result.current.messages);
        expect(finalAssistantMsgs[0].confirmation?.status).toBe('running');
        expect(finalAssistantMsgs[1].content).toBe('已开始处理');
    });

    it('uses localized structured confirmation action labels as the user echo', async () => {
        mockSendResponse = {
            text: '请先确认',
            error: '',
            fields: null,
            actions: [
                { label: 'Confirm and start', command: '__confirm_execution__ c1', style: 'primary' },
                { label: 'Cancel', command: '__cancel_execution__ c1', style: 'secondary' },
            ],
            confirmation: {
                id: 'c1',
                summary: '确认任务',
                task_type: 'coding',
                status: 'pending',
            },
        };

        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.sendMessage('修复登录问题');
        });

        mockSendResponse = { text: '已开始', error: '', fields: null, actions: null };

        await act(async () => {
            await result.current.executeAction('__confirm_execution__ c1');
        });

        const userMessages = result.current.messages.filter(m => m.role === 'user');
        expect(userMessages.at(-1)?.content).toBe('确认并开始');
        expect(parseSentRequest(1).text).toBe('__confirm_execution__ c1');
    });

    it('localizes legacy task panel fallback user echoes', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async () => {
            throw new Error('legacy submit path');
        });
        (DismissAgentView as any).mockImplementationOnce(async () => {
            throw new Error('legacy dismiss path');
        });
        mockSendResponse = { text: 'ok', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });

        await act(async () => {
            await result.current.submitAgentView('plain-form', { value: 1 });
        });
        expect(result.current.messages.filter(m => m.role === 'user').at(-1)?.content).toBe('\u63d0\u4ea4\u7ed3\u6784\u5316\u6570\u636e');

        await act(async () => {
            await result.current.dismissAgentView('plain-form', { value: 1 });
        });
        expect(result.current.messages.filter(m => m.role === 'user').at(-1)?.content).toBe('\u5173\u95ed\u4efb\u52a1\u9762\u677f');
    });

    it('marks a card action send as a host row so it cannot become the goal', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async () => {
            throw new Error('legacy submit path');
        });
        mockSendResponse = { text: 'ok', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });
        // The hook loads the config on mount. Let that call settle here, or it
        // resolves inside a later test and eats its one-shot config mock.
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.submitAgentView('plain-form', { value: 1 });
        });

        const echoed = result.current.messages.filter(m => m.role === 'user').at(-1);
        expect(echoed?.content).toBe('提交结构化数据');
        // The label is the host's, not something the person typed.
        expect(echoed?.hostAuthored).toBe(true);
        // The reader did click a button, so the row is still a new turn for
        // the scroll follow: it must not carry the host-initiated mark.
        expect(echoed?.hostInitiated).toBeFalsy();
    });

    it('routes legacy task panel fallback injection to active desktop session', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async () => {
            throw new Error('legacy submit path');
        });
        (InjectAIAssistantSupplementaryForSession as any).mockResolvedValueOnce(true);
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/demo' });

        await act(async () => {
            await result.current.submitAgentView('plain-form', { value: 1 });
        });

        expect(InjectAIAssistantSupplementaryForSession).toHaveBeenCalledWith(
            expect.stringContaining('__agent_view_submit__'),
            'desktop-user:D:/tasks/demo',
        );
        expect(InjectAIAssistantSupplementary).not.toHaveBeenCalled();
        expect(SendAIAssistantMessage).not.toHaveBeenCalled();
    });

    it('marks a host-written task panel injection so it cannot become the goal', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async () => {
            throw new Error('legacy submit path');
        });
        (InjectAIAssistantSupplementaryForSession as any).mockResolvedValueOnce(true);
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/demo' });
        // The hook loads the config on mount. Let that call settle here, or it
        // resolves inside a later test and eats its one-shot config mock.
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.submitAgentView('plain-form', { value: 1 });
        });

        const injected = result.current.messages.filter(m => m.role === 'user').at(-1);
        expect(injected?.content).toContain('__agent_view_submit__');
        // Machine payload, not something the person typed: the goal row and
        // the session's user turns must not pick it up.
        expect(injected?.hostAuthored).toBe(true);
        expect(injected?.hostInitiated).toBe(true);
    });

    it('marks a host-authored send without making it host-initiated', async () => {
        // The plan gate sends "/plan approve" on the person's behalf. The
        // label is the host's, so the goal row must skip it — but the reader
        // did act, so the row is still a new turn for the scroll follow.
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.sendMessage('/plan approve', { hostAuthored: true });
        });

        const sent = result.current.messages.filter(m => m.role === 'user').at(-1);
        expect(sent?.content).toBe('/plan approve');
        expect(sent?.hostAuthored).toBe(true);
        expect(sent?.hostInitiated).toBeFalsy();
    });

    it('tells the backend that a host-authored send is host-written', async () => {
        // The stored row has to carry the mark too: the panel restores the
        // transcript from the backend, and a row that comes back unmarked
        // reads as a request the person typed.
        const calls: any[] = [];
        (SendAIAssistantMessage as any).mockImplementation(async (req: any) => {
            calls.push(req);
            return { text: 'ok', error: '', fields: null, actions: null, request_id: req.request_id || 'req' };
        });
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.sendMessage('/plan approve', { hostAuthored: true });
        });
        expect(calls[0]?.host_authored).toBe(true);

        await act(async () => {
            await result.current.sendMessage('把日志也打开');
        });
        expect(calls[1]?.host_authored).toBeUndefined();
    });

    it('marks a start-new-task send so it cannot inherit the request in progress', async () => {
        // The reader chose to start a task of its own. The backend fences the
        // old task, so the round it opens must not show the request that was
        // in progress when it started.
        const { result } = renderAssistantHook({ lang: 'zh-Hans' });
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.sendMessage('开始一个新任务', { uiAction: true, startNewTask: true });
        });

        const sent = result.current.messages.filter(m => m.role === 'user').at(-1);
        expect(sent?.content).toBe('开始一个新任务');
        expect(sent?.hostOpensOwnTask).toBe(true);
    });

    it('keeps a steer the person typed out of the host rows', async () => {
        (InjectAIAssistantSupplementaryForSession as any).mockResolvedValueOnce(true);
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/demo' });
        // The hook loads the config on mount. Let that call settle here, or it
        // resolves inside a later test and eats its one-shot config mock.
        await act(async () => { await Promise.resolve(); });

        await act(async () => {
            await result.current.injectSupplementary('帮我先看日志', 'desktop-user:D:/tasks/demo');
        });

        const steered = result.current.messages.filter(m => m.role === 'user').at(-1);
        expect(steered?.content).toBe('帮我先看日志');
        expect(steered?.hostInitiated).toBeFalsy();
        expect(steered?.hostAuthored).toBeFalsy();
    });

    it('keeps an explicit supplementary owner across active-session changes', async () => {
        (InjectAIAssistantSupplementaryForSession as any).mockResolvedValueOnce(true);
        let activeSessionKey = 'desktop-user:D:/tasks/alpha';
        const { result, rerender } = renderHook(() => useAIAssistant({ activeSessionKey }));
        const injectOwned = result.current.injectSupplementary;

        activeSessionKey = 'desktop-user:D:/tasks/beta';
        rerender();
        await act(async () => {
            await injectOwned('owned supplementary', 'desktop-user:D:/tasks/alpha');
        });

        expect(InjectAIAssistantSupplementaryForSession).toHaveBeenCalledWith(
            'owned supplementary',
            'desktop-user:D:/tasks/alpha',
        );
        expect(result.current.messages.at(-1)).toMatchObject({
            role: 'user',
            content: 'owned supplementary',
            sessionKey: 'desktop-user:D:/tasks/alpha',
        });
    });

    it('normalizes action styles from assistant responses', async () => {
        const responseActions = [
            { label: '  Safe  ', command: '  safe-cmd  ', style: 'default' },
            { label: 'Approve', command: 'approve-cmd', style: 'primary' },
            { label: 'Later', command: 'later-cmd', style: 'secondary' },
            { label: 'Delete', command: 'danger-cmd', style: 'danger' },
            { Label: 'Pascal', Command: 'pascal-cmd', Style: 'primary' },
            { label: 'Fallback', command: 'fallback-cmd', style: 'warning' },
            { label: 'No command', style: 'primary' },
        ];
        mockSendResponse = { text: 'ok', error: '', fields: null, actions: responseActions };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('normalize actions');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.actions).toEqual([
            { label: 'Safe', command: 'safe-cmd', style: 'default' },
            { label: 'Approve', command: 'approve-cmd', style: 'primary' },
            { label: 'Later', command: 'later-cmd', style: 'secondary' },
            { label: 'Delete', command: 'danger-cmd', style: 'danger' },
            { label: 'Pascal', command: 'pascal-cmd', style: 'primary' },
            { label: 'Fallback', command: 'fallback-cmd', style: 'default' },
        ] satisfies ChatAction[]);
    });

    it('drops empty action payloads after normalization', async () => {
        mockSendResponse = {
            text: 'ok',
            error: '',
            fields: null,
            actions: [
                { label: 'No command', style: 'primary' },
                { command: 'no-label', style: 'primary' },
                null,
            ],
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('normalize empty actions');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.actions).toBeUndefined();
    });

    it('preserves draft input state across rerenders until cleared', async () => {
        const { result, rerender } = renderAssistantHook();

        act(() => {
            result.current.setDraftInputValue('draft survives rerender');
        });
        rerender();

        expect(result.current.draftInputValue).toBe('draft survives rerender');

        await act(async () => {
            await result.current.clearHistory();
        });

        expect(result.current.draftInputValue).toBe('');
    });

    it('hides token usage fields by default when detail entry is disabled', async () => {
        mockSendResponse = {
            Text: 'done',
            Error: '',
            Fields: [
                { Label: 'Input tokens', Value: '120' },
                { Label: 'Output tokens', Value: '30' },
                { Label: 'Total tokens', Value: '150' },
                { Label: 'Cache read tokens', Value: '96' },
                { Label: 'Cache write tokens', Value: '12' },
            ],
            Actions: null,
            RequestID: 'req-pascal',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('done');
        // Verbose token fields hidden; compact Turn chip stays when counters exist.
        expect(assistantMsg?.fields).toBeUndefined();
    });

    it('keeps token usage fields when token usage is enabled', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_token_usage: true });
        mockSendResponse = {
            Text: 'done',
            Error: '',
            Fields: [
                { Label: 'Input tokens', Value: '120' },
                { Label: 'Output tokens', Value: '30' },
                { Label: 'Total tokens', Value: '150' },
                { Label: 'Cache read tokens', Value: '96' },
                { Label: 'Cache write tokens', Value: '12' },
            ],
            Actions: null,
            RequestID: 'req-pascal',
        };

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
            expect(result.current.messages).toEqual([]);
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_token_usage: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('show token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('done');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Input tokens', value: '120' },
            { label: 'Output tokens', value: '30' },
            { label: 'Total tokens', value: '150' },
            { label: 'Cache read tokens', value: '96' },
            { label: 'Cache write tokens', value: '12' },
        ]);
    });

    it('hides token usage fields and the Turn chip from normalized assistant response by default', async () => {
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [
                { label: 'Input tokens', value: '120' },
                { label: 'Output tokens', value: '30' },
                { label: 'Total tokens', value: '150' },
                { label: 'Cache read tokens', value: '96' },
                { label: 'Cache write tokens', value: '12' },
            ],
            actions: null,
            input_tokens: 120,
            output_tokens: 30,
            total_tokens: 150,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        // Token usage is opt-in (show_token_usage): neither the verbose counters
        // nor the synthesized compact Turn chip render by default.
        expect(assistantMsg?.fields).toBeUndefined();
    });

    it('appends settled official credits to the synthesized turn chip when token usage is enabled', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_token_usage: true });
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [],
            actions: null,
            input_tokens: 1000,
            output_tokens: 804,
            credits_deducted: 1.25,
        };

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
            expect(result.current.messages).toEqual([]);
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_token_usage: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('show deducted credits');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Input tokens', value: '1000' },
            { label: 'Output tokens', value: '804' },
            { label: 'Total tokens', value: '1804' },
            { label: 'Turn', value: 'in=1.0k out=804 · credits=1.25' },
        ]);
    });

    it('hides session token sums, the Turn chip and internal cost fields by default', async () => {
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [
                { label: 'session_est_cost_rmb', value: '0.0377', internal: true },
                { label: 'session_tokens', value: 'in=33150 out=2200 total=35350', internal: true },
            ],
            actions: null,
            input_tokens: 33150,
            output_tokens: 2200,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('usage with cost');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        // Money must never render as a chip; session sums and the Turn chip are
        // token usage and stay hidden until show_token_usage is enabled.
        expect(assistantMsg?.fields).toBeUndefined();
    });

    it('shows session token sums and the Turn chip when token usage is enabled, still hiding cost', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_token_usage: true });
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [
                { label: 'session_est_cost_rmb', value: '0.0377', internal: true },
                { label: 'session_tokens', value: 'in=33150 out=2200 total=35350', internal: true },
            ],
            actions: null,
            input_tokens: 33150,
            output_tokens: 2200,
        };

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
            expect(result.current.messages).toEqual([]);
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_token_usage: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('usage with cost');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'session_tokens', value: 'in=33150 out=2200 total=35350' },
            { label: 'Input tokens', value: '33150' },
            { label: 'Output tokens', value: '2200' },
            { label: 'Total tokens', value: '35350' },
            { label: 'Turn', value: 'in=33k out=2.2k' },
        ]);
    });

    it('hides a Browser echo chip without hiding the answer', async () => {
        mockSendResponse = {
            text: '确认后我会用 browser 工具重试。',
            error: '',
            fields: [
                { Label: 'Browser', Value: '**诊断结果：**\n| 问题 | 原因 | 状态 |' },
                { label: 'Turn', value: 'fast · primary · auto' },
            ],
            actions: null,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('retry after key check');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        // The Turn chip is token usage and follows show_token_usage (off here).
        expect(assistantMsg?.fields).toBeUndefined();
        expect(assistantMsg?.content).toContain('browser 工具');
    });

    it('keeps token usage fields from normalized assistant response when token usage is enabled', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_token_usage: true });
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [
                { label: 'Input tokens', value: '120' },
                { label: 'Output tokens', value: '30' },
                { label: 'Total tokens', value: '150' },
                { label: 'Cache read tokens', value: '96' },
                { label: 'Cache write tokens', value: '12' },
            ],
            actions: null,
            input_tokens: 120,
            output_tokens: 30,
            total_tokens: 150,
            cache_read_tokens: 96,
        };

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
            expect(result.current.messages).toEqual([]);
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_token_usage: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('show token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Input tokens', value: '120' },
            { label: 'Output tokens', value: '30' },
            { label: 'Total tokens', value: '150' },
            { label: 'Cache read tokens', value: '96' },
            { label: 'Cache write tokens', value: '12' },
            { label: 'Turn', value: 'in=120 out=30 · cache=96' },
        ]);
    });

    it('builds token usage fields from numeric response counters when token usage is enabled', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_token_usage: true });
        mockSendResponse = {
            Text: 'done',
            Error: '',
            Fields: null,
            Actions: null,
            InputTokens: 120,
            OutputTokens: 30,
            TotalTokens: 150,
            CacheReadTokens: 96,
            CacheWriteTokens: 12,
        } as any;

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
            expect(result.current.messages).toEqual([]);
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_token_usage: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('show numeric token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Input tokens', value: '120' },
            { label: 'Output tokens', value: '30' },
            { label: 'Total tokens', value: '150' },
            { label: 'Cache read tokens', value: '96' },
            { label: 'Cache write tokens', value: '12' },
            { label: 'Turn', value: 'in=120 out=30 · cache=96' },
        ]);
    });

    it('hides the compact Turn chip for numeric counters by default', async () => {
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: null,
            actions: null,
            input_tokens: 120,
            output_tokens: 30,
            total_tokens: 150,
            cache_read_tokens: 96,
            cache_write_tokens: 12,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('hide numeric token usage');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        // Token usage is opt-in: no chip without show_token_usage.
        expect(assistantMsg?.fields).toBeUndefined();
    });

    it('hides trace summary fields by default when trace entry is disabled', async () => {
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [{ label: 'Existing', value: 'keep me' }],
            actions: null,
            trace_summary: 'trial loop stabilized after one retry',
            trace_event_count: 8,
            evidence_count: 3,
            trial_reflect_summary: 'tools=bash; failures=1; repeat guard avoided duplicate failed actions; recovered after failure',
            trial_reflect_status: 'recovered_success',
            trial_reflect_failures: 1,
            run_id: 'run-trace-1',
            job_id: 'job-trace-1',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show trace');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Existing', value: 'keep me' },
        ]);
        expect(assistantMsg?.actions).toBeUndefined();
    });

    it('drops a backend trace invite and View trace action when the entry is off', async () => {
        mockSendResponse = {
            text: '任务已结束，但没有生成可展示的结果。可查看 Trace 了解详情。',
            error: '',
            fields: null,
            actions: [
                { label: 'View trace', command: '__view_trace__ run-trace-1', style: 'default' },
                { label: 'Retry', command: 'retry now', style: 'default' },
            ],
            run_id: 'run-trace-1',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show trace');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('任务已结束，但没有生成可展示的结果。');
        expect(assistantMsg?.actions).toEqual([
            { label: 'Retry', command: 'retry now', style: 'default' },
        ]);
    });

    it('keeps one View trace action and the invite when the entry is on', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_ai_trace_entry: true });
        mockSendResponse = {
            text: '任务已结束，但没有生成可展示的结果。可查看 Trace 了解详情。',
            error: '',
            fields: null,
            actions: [
                { label: 'View trace', command: '__view_trace__ run-trace-1', style: 'default' },
            ],
            run_id: 'run-trace-1',
        };

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
        });
        act(() => {
            emitRuntimeEvent('config-changed', new corelib.AppConfig({ show_ai_trace_entry: true, trial_reflect_enabled: false }));
        });

        await act(async () => {
            await result.current.sendMessage('show trace');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('任务已结束，但没有生成可展示的结果。可查看 Trace 了解详情。');
        expect(assistantMsg?.actions).toEqual([
            { label: 'View trace', command: '__view_trace__ run-trace-1', style: 'default' },
        ]);
    });

    it('shows trace fields and action when trace entry is enabled in config', async () => {
        (LoadConfig as any).mockResolvedValueOnce({ show_ai_trace_entry: true });
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: [{ label: 'Existing', value: 'keep me' }],
            actions: null,
            trace_summary: 'trial loop stabilized after one retry',
            trace_event_count: 8,
            evidence_count: 3,
            trial_reflect_summary: 'tools=bash; failures=1; repeat guard avoided duplicate failed actions; recovered after failure',
            trial_reflect_status: 'recovered_success',
            trial_reflect_failures: 1,
            run_id: 'run-trace-1',
            job_id: 'job-trace-1',
        };

        const { result } = renderAssistantHook();

        // 挂载时那次 LoadConfig 要落地：它决定 preferences.showTraceEntry，
        // 而字段是按 preferences 画的。没等它落地就发消息，字段按旧值画
        // —— 全量跑时序一变，这条就红了。
        await act(async () => {
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(LoadConfig).toHaveBeenCalled();
        });

        await act(async () => {
            await result.current.sendMessage('show trace');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toEqual([
            { label: 'Existing', value: 'keep me' },
            { label: 'Trace', value: 'trial loop stabilized after one retry' },
            { label: 'Recovery', value: 'Recovered after retry' },
            { label: 'Failures', value: '1' },
            { label: 'Trial reflect', value: 'tools=bash; failures=1; repeat guard avoided duplicate failed actions; recovered after failure' },
            { label: 'Trace events', value: '8' },
            { label: 'Evidence', value: '3' },
            { label: 'Run ID', value: 'run-trace-1' },
            { label: 'Job ID', value: 'job-trace-1' },
        ]);
        expect(assistantMsg?.actions).toEqual([
            { label: 'View trace', command: '__view_trace__ run-trace-1', style: 'default' },
        ]);
    });

    it('executeAction fetches and appends trace detail messages for trace actions', async () => {
        (GetAIAssistantTrace as any).mockResolvedValueOnce({
            job_id: 'job-trace-1',
            status: 'completed',
            summary: 'trial loop stabilized after one retry',
            event_count: 8,
            evidence_count: 3,
            trial_reflect_summary: {
                failure_count: 1,
                failure_categories: ['args'],
                final_outcome: 'recovered_success',
                strategy_note: 'tools=bash; failures=1; categories=args; repeat guard avoided duplicate failed actions; recovered after failure',
            },
            events: [{ kind: 'trial.started' }, { kind: 'trial.observed' }],
            evidence: [{ source_kind: 'trial_reflect', category: 'repeat_guard' }],
        });
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.executeAction('__view_trace__ run-trace-1');
        });

        expect(GetAIAssistantTrace).toHaveBeenCalledWith('run-trace-1');
        const systemMessage = result.current.messages.findLast(m => m.role === 'system');
        expect(systemMessage?.kind).toBe('trace');
        expect(systemMessage?.fields).toEqual([
            { label: 'Run ID', value: 'run-trace-1' },
            { label: 'Recovery', value: 'Recovered after retry' },
            { label: 'Failures', value: '1' },
            { label: 'Job ID', value: 'job-trace-1' },
            { label: 'Trace events', value: '8' },
            { label: 'Evidence', value: '3' },
            { label: 'Status', value: 'completed' },
        ]);
        expect(systemMessage?.content).toContain('Trace details for run-trace-1');
        expect(systemMessage?.content).toContain('Summary: trial loop stabilized after one retry');
        expect(systemMessage?.content).toContain('Recovery status: Recovered after retry');
        expect(systemMessage?.content).toContain('Trial-reflect: tools=bash; failures=1; categories=args; repeat guard avoided duplicate failed actions; recovered after failure');
        expect(systemMessage?.content).toContain('Recovery: recovered_success');
        expect(systemMessage?.content).toContain('Failure categories: args');
        expect(systemMessage?.content).toContain('Events: 8');
        expect(systemMessage?.content).toContain('Evidence: 3');
        expect(systemMessage?.content).toContain('Event kinds: trial.started, trial.observed');
        expect(systemMessage?.content).toContain('Evidence kinds: trial_reflect/repeat_guard');
    });

    it('executeAction surfaces trace fetch failures as error messages', async () => {
        (GetAIAssistantTrace as any).mockRejectedValueOnce(new Error('trace not found'));
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.executeAction('__view_trace__ missing-run');
        });

        const errorMessage = result.current.messages.findLast(m => m.role === 'error');
        expect(errorMessage?.content).toBe('trace not found');
    });

    it('omits empty trace summary fields when counts are absent', async () => {
        mockSendResponse = {
            text: 'done',
            error: '',
            fields: null,
            actions: null,
            trace_summary: '   ',
            trace_event_count: 0,
            evidence_count: 0,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show no trace');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.fields).toBeUndefined();
    });

    it('maps fetched news into typed pinned messages', async () => {
        (FetchNews as any).mockResolvedValueOnce([
            { id: 7, category: 'tip', title: 'Read this', content: 'Structured news body' },
        ]);

        const { result } = renderAssistantHook();

        await waitFor(() => {
            const newsMessages = result.current.messages.filter(isPinnedNewsMessage);
            expect(newsMessages).toHaveLength(1);
            expect(newsMessages[0].news).toEqual({
                articleId: '7',
                category: 'tip',
                title: 'Read this',
                body: 'Structured news body',
                icon: 'TIP',
            });
            expect(newsMessages[0].content).toBe('Structured news body');
        });
    });

    it('refreshNews skips redundant news replacements for identical payloads', async () => {
        (FetchNews as any)
            .mockResolvedValueOnce([{ id: 7, category: 'tip', title: 'Read this', content: 'Structured news body' }])
            .mockResolvedValueOnce([{ id: 7, category: 'tip', title: 'Read this', content: 'Structured news body' }]);

        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(result.current.messages.filter(isPinnedNewsMessage)).toHaveLength(1);
        });

        const previousMessages = result.current.messages;
        const previousScrollSeq = result.current.scrollToTopSeq;

        await act(async () => {
            result.current.refreshNews();
            await Promise.resolve();
        });

        expect(result.current.messages).toBe(previousMessages);
        expect(result.current.scrollToTopSeq).toBe(previousScrollSeq);
    });

    it('ignores stream events from a different request id', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('only my stream');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', otherRequestEvent());
            emitRuntimeEvent('ai-assistant-token', otherRequestEvent('wrong'));
            emitRuntimeEvent('ai-assistant-stream-done', otherRequestEvent());
        });

        expect(assistantMessages(result.current.messages)).toHaveLength(1);
        expect(assistantMessages(result.current.messages)[0].content).toBe('');
        expect(result.current.streaming).toBe(false);
        expect(result.current.sending).toBe(true);

        const req = parseSentRequest();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', { request_id: req.request_id || '', text: '' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id || '', text: 'right' });
            emitRuntimeEvent('ai-assistant-stream-done', { request_id: req.request_id || '', text: '' });
        });

        expect(assistantMessages(result.current.messages)[0].content).toBe('right');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('keeps stale final responses from replacing a newer round when the original placeholder was removed', async () => {
        const first = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        const second = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(() => first.promise)
            .mockImplementationOnce(() => second.promise);
        (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('retry first request');

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('first request');
        });

        const firstReq = requestEvent(0);
        await act(async () => {
            emitRuntimeEvent('ai-assistant-new-round', firstReq);
            emitRuntimeEvent('ai-assistant-token', { request_id: firstReq.request_id, text: 'first partial' });
        });

        await act(async () => {
            await result.current.cancelSession();
        });

        await act(async () => {
            void result.current.sendMessage('second request');
        });

        const secondReq = requestEvent(1);
        await act(async () => {
            second.resolve({ text: 'fresh reply', error: '', fields: null, actions: null, request_id: secondReq.request_id || '' });
            await second.promise;
        });

        await act(async () => {
            first.resolve({ text: '', error: 'stale error', fields: null, actions: null, request_id: firstReq.request_id || '' });
            await first.promise;
        });

        expect(messageContents(result.current.messages)).toContain('fresh reply');
        expect(messageContents(result.current.messages)).not.toContain('stale error');
    });

    it('shows grace-round wrap-up progress without changing busy state', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('make pdf');
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: requestEvent().request_id, text: '\u{23F3} 已接近最大推理轮次，正在基于现有信息收尾并生成最终结果…' });
        });

        expect(result.current.progressMessages[result.current.progressMessages.length - 1]?.content).toBe('\u{23F3} 已接近最大推理轮次，正在基于现有信息收尾并生成最终结果…');
        expect(result.current.sending).toBe(true);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, local_file_path: '/tmp/review.pdf' } as any);
            await pending.promise;
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.streaming).toBe(false);
        expect(result.current.visualBusy).toBe(false);
    });

    it('ignores late progress after the round has finalized', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; trace_summary?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('make pdf');
        });

        const req = requestEvent();
        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, trace_summary: 'PDF generation stopped before writing the file' });
            await pending.promise;
        });

        expect(result.current.progressMessages).toHaveLength(0);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '正在执行工具，请稍候...' });
        });

        expect(result.current.progressMessages).toHaveLength(0);
    });

    it('puts a tool call on the assistant message and leaves the live tray for progress ticks', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('run ls');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 正在重新请求模型（第 2 次）' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '工具 · 执行命令 (bash)\nls -la' });
        });

        expect(result.current.progressMessages.some((message) => (message.content || '').includes('正在重新请求模型'))).toBe(false);
        const assistant = [...result.current.messages].reverse().find((message) => message.role === 'assistant');
        expect(assistant?.toolCalls?.[0]).toMatchObject({ name: 'bash', action: '执行命令', detail: 'ls -la' });
        expect(assistant?.content || '').toContain('maclaw-tool:');
        expect(result.current.progressMessages.some((message) => (message.content || '').includes('ls -la'))).toBe(false);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '工具 · 命令进度\n仍在运行' });
        });

        expect(result.current.progressMessages.some((message) => (message.content || '').includes('命令进度'))).toBe(true);
        expect(result.current.progressMessages.some((message) => (message.content || '').includes('ls -la'))).toBe(false);

        await act(async () => {
            pending.resolve({ text: 'done', error: '', fields: null, actions: null, request_id: req.request_id });
            await pending.promise;
        });
    });

    it('hides the generic task acknowledgement', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('prepare the report');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '收到，正在处理' });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.progressMessages).toEqual([]);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] 收到，正在处理' });
        });
        expect(result.current.progressMessages).toEqual([]);
        expect(result.current.messages.find(message => message.role === 'assistant')?.reasoning || '').not.toContain('收到，正在处理');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Хүлээн авлаа, боловсруулж байна...' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Төлөв] Хүлээн авлаа, боловсруулж байна...' });
        });
        expect(result.current.progressMessages).toEqual([]);
        expect(result.current.messages.find(message => message.role === 'assistant')?.reasoning || '').not.toContain('Хүлээн авлаа');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '正在生成报告' });
        });

        expect(result.current.progressMessages.map(message => message.content)).toEqual(['正在生成报告']);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 重试 1/5：API 暂时不可用，2 秒后重试' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 已刷新模型登录状态，即将重试...' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 正在重新请求模型（第 1 次）' });
        });
        expect(result.current.progressMessages.map(message => message.content)).toEqual([
            '正在生成报告',
            '正在重新请求模型（第 1 次）',
        ]);
        expect(result.current.progressMessages.some(message => (message.content || '').includes('即将重试'))).toBe(false);
        expect(result.current.progressMessages.find(message => message.content === '正在重新请求模型（第 1 次）')?.progressSlot).toBe('llm-retry');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 重试 2/5：API 暂时不可用，4 秒后重试' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[LiveStatus:llm-retry] 仍在重试，第 6 次：服务暂时不可用，32 秒后继续' });
        });

        expect(result.current.progressMessages.map(message => message.content)).toEqual([
            '正在生成报告',
            '仍在重试，第 6 次：服务暂时不可用，32 秒后继续',
        ]);
        expect(result.current.progressMessages.some(message => (message.content || '').includes('LiveStatus'))).toBe(false);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '正在读取文件' });
        });
        expect(result.current.progressMessages.map(message => message.content)).toEqual([
            '正在生成报告',
            '正在读取文件',
        ]);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '重试 1/5：API 暂时不可用，2 秒后重试' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '重试 4/5：API 暂时不可用，16 秒后重试' });
        });
        expect(result.current.progressMessages.map(message => message.content)).toEqual([
            '正在生成报告',
            '正在读取文件',
            '重试 4/5：API 暂时不可用，16 秒后重试',
        ]);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id });
            await pending.promise;
        });
    });

    it('ignores progress without the active request id', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('make pdf');
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', 'legacy progress');
            emitRuntimeEvent('ai-assistant-progress', { request_id: 'other-request', text: 'wrong progress' });
        });

        expect(result.current.progressMessages).toHaveLength(0);

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'right progress' });
        });

        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].content).toBe('right progress');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await pending.promise;
        });
    });

    it('opens and clears AgentView from lifecycle events', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'expense-form',
                    type: 'form',
                    title: 'Expense',
                    fields: [{ name: 'amount', label: 'Amount', type: 'number', value: 86 }],
                },
            });
        });

        expect(result.current.agentView?.id).toBe('expense-form');

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', { action: 'dismiss', view_id: 'expense-form' });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('keeps AgentView state scoped to the active session key', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            setActiveSessionKey('desktop-user:D:/tasks/agent-view-project');
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:project',
                    type: 'form',
                    title: 'Project form',
                    fields: [
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:D:/tasks/agent-view-project' },
                    ],
                },
            });
        });
        expect(result.current.agentView?.id).toBe('workflow:form:project');

        act(() => {
            setActiveSessionKey('desktop-user');
        });
        expect(result.current.agentView).toBeNull();

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:local',
                    type: 'form',
                    title: 'Local form',
                    fields: [
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user' },
                    ],
                },
            });
        });
        expect(result.current.agentView?.id).toBe('workflow:form:local');

        act(() => {
            setActiveSessionKey('desktop-user:D:/tasks/agent-view-project');
        });
        expect(result.current.agentView?.id).toBe('workflow:form:project');
    });

    it('mirrors workflow forms to the active task tab when the workflow owner session differs', async () => {
        const taskTabSession = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/word-123';
        const workflowOwnerSession = 'desktop-user:D:/real-working-dir';
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook({ activeSessionKey: taskTabSession });

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        await act(async () => {
            void result.current.sendMessage('高考志愿申请');
            await Promise.resolve();
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                workflow_user_id: workflowOwnerSession,
                view: {
                    id: 'workflow:form:gaokao_profile',
                    type: 'form',
                    title: '高考志愿申请',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'gaokao_profile' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-gaokao' },
                        { name: '_workflow_user_id', type: 'hidden', value: workflowOwnerSession },
                        { name: 'region', label: '地区', type: 'text', value: '' },
                    ],
                },
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:gaokao_profile');

        const sent = parseSentRequest();
        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: sent.request_id || '' });
            await pending.promise;
        });
    });

    it('does not mirror a workflow form from another expert task onto the open book', async () => {
        const openBook = 'desktop-user:expert:book-writer:task:C:/Users/ma139/.maclaw/data/tasks/quantum';
        const otherBook = 'desktop-user:expert:book-writer:task:C:/Users/ma139/.maclaw/data/tasks/mongolian';
        const { result } = renderAssistantHook({ activeSessionKey: openBook });

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                workflow_user_id: otherBook,
                view: {
                    id: 'workflow:form:outline',
                    type: 'form',
                    title: '蒙文提纲',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'outline' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-mongolian' },
                        { name: '_workflow_user_id', type: 'hidden', value: otherBook },
                        { name: 'title', label: '标题', type: 'text', value: '' },
                    ],
                },
            });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('does not mirror non-workflow forms from a different owner session into the active task tab', async () => {
        const taskTabSession = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/word-123';
        const workflowOwnerSession = 'desktop-user:D:/real-working-dir';
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook({ activeSessionKey: taskTabSession });

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        await act(async () => {
            void result.current.sendMessage('ordinary task');
            await Promise.resolve();
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                workflow_user_id: workflowOwnerSession,
                view: {
                    id: 'expense-form',
                    type: 'form',
                    title: 'Expense',
                    fields: [
                        { name: '_workflow_user_id', type: 'hidden', value: workflowOwnerSession },
                        { name: 'amount', label: 'Amount', type: 'number', value: 86 },
                    ],
                },
            });
        });

        expect(result.current.agentView).toBeNull();

        const sent = parseSentRequest();
        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: sent.request_id || '' });
            await pending.promise;
        });
    });

    it('keeps lifecycle complete result views visible', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'complete',
                view: {
                    id: 'tool-result',
                    type: 'result_browser',
                    title: 'Result',
                    results: [{ title: 'Status', status: 'Committed' }],
                },
            });
        });

        expect(result.current.agentView?.id).toBe('tool-result');
    });

    it('ignores stale AgentView lifecycle close events for a newer view', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: { id: 'workflow:form:new', type: 'form', title: 'New', fields: [] },
            });
            emitRuntimeEvent('agent-view:lifecycle', { action: 'dismiss', view_id: 'workflow:form:old' });
            emitRuntimeEvent('agent-view:lifecycle', { action: 'complete', view_id: 'workflow:form:old' });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:new');
    });

    it('ignores stale AgentView lifecycle open events by sequence', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                seq: 2,
                view: { id: 'workflow:form:new', type: 'form', title: 'New', fields: [] },
            });
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                seq: 1,
                view: { id: 'workflow:form:old', type: 'form', title: 'Old', fields: [] },
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:new');
    });

    it('ignores stale lifecycle dismiss events by sequence even when workflow identity matches', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                seq: 2,
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'dismiss',
                seq: 1,
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-new',
                workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('ignores stale workflow form close events with the same phase view id', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'dismiss',
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-old',
                workflow_user_id: 'desktop-user:C:/old',
            });
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'complete',
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-old',
                workflow_user_id: 'desktop-user:C:/old',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('guards legacy AgentView clear events with workflow identity before lifecycle is active', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view')).toBe(true);
            expect(runtimeHandlers.has('agent-view-clear')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view', {
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
            emitRuntimeEvent('agent-view-clear', {
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-old',
                workflow_user_id: 'desktop-user:C:/old',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('ignores stale legacy AgentView open events by sequence before lifecycle is active', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view', {
                seq: 2,
                view: { id: 'workflow:form:new', type: 'form', title: 'New', fields: [] },
            });
            emitRuntimeEvent('agent-view', {
                seq: 1,
                view: { id: 'workflow:form:old', type: 'form', title: 'Old', fields: [] },
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:new');
    });

    it('ignores stale legacy AgentView clear events by sequence before lifecycle is active', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view')).toBe(true);
            expect(runtimeHandlers.has('agent-view-clear')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view', {
                seq: 2,
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
            emitRuntimeEvent('agent-view-clear', {
                seq: 1,
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-new',
                workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('keeps workflow forms when old clear events omit workflow identity', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view')).toBe(true);
            expect(runtimeHandlers.has('agent-view-clear')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view', {
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
            emitRuntimeEvent('agent-view-clear', { view_id: 'workflow:form:requirements' });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('does not let malformed lifecycle events disable legacy AgentView events', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view')).toBe(true);
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', { action: 'unknown' });
            emitRuntimeEvent('agent-view', {
                view: { id: 'legacy-form', type: 'form', title: 'Legacy', fields: [] },
            });
        });

        expect(result.current.agentView?.id).toBe('legacy-form');
    });

    it('surfaces lifecycle AgentView errors as chat errors', async () => {
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'error',
                view_id: 'expense-form',
                error: 'Amount must be greater than zero.',
            });
        });

        const last = result.current.messages[result.current.messages.length - 1];
        expect(last.role).toBe('error');
        expect(last.content).toBe('Amount must be greater than zero.');
    });

    it('keeps workflow forms visible when dismiss backend rejects', async () => {
        (DismissAgentView as any).mockImplementationOnce(async () => {
            throw new Error('save skipped phase form state: disk full');
        });
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });

        await act(async () => {
            await result.current.dismissAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
        expect(messageContents(result.current.messages)).toContain('save skipped phase form state: disk full');
        expect(InjectAIAssistantSupplementary).not.toHaveBeenCalled();
    });

    it('clears workflow forms from dismiss lifecycle after backend accepts', async () => {
        (DismissAgentView as any).mockImplementationOnce(async () => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'dismiss',
                view_id: 'workflow:form:requirements',
                workflow_phase: 'requirements',
                workflow_id: 'wf-new',
                workflow_user_id: 'desktop-user:C:/new',
            });
            return { text: 'dismissed', error: '' };
        });
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });

        await act(async () => {
            await result.current.dismissAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('clears workflow forms after cancel succeeds even without confirmation text', async () => {
        (DismissAgentView as any).mockImplementationOnce(async () => ({ text: '', error: '' }));
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });

        await act(async () => {
            await result.current.dismissAgentView('workflow:form:requirements', {
                __cancel_workflow: true,
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('clearHistory dismisses workflow form agentView that normally survives dismiss', async () => {
        const { result } = renderAssistantHook();
        // Simulate a workflow form being opened
        await act(async () => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                seq: 10,
                session_key: 'desktop-user',
                view: { type: 'form', id: 'workflow:form:requirements', title: 'Info', fields: [{ name: 'goal', label: 'Goal' }] },
            });
        });
        expect(result.current.agentView).not.toBeNull();
        expect(result.current.agentView?.id).toBe('workflow:form:requirements');

        // Clear history — should unconditionally dismiss agentView
        await act(async () => {
            await result.current.clearHistory();
        });
        expect(result.current.agentView).toBeNull();

        // Stale event arriving after clear should NOT reopen the panel
        await act(async () => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                seq: 10, // same seq as before clear — stale
                session_key: 'desktop-user',
                view: { type: 'form', id: 'workflow:form:requirements', title: 'Info', fields: [{ name: 'goal', label: 'Goal' }] },
            });
        });
        expect(result.current.agentView).toBeNull();
    });

    it('opens a workflow form submit round before backend events arrive', async () => {
        const pending = deferred<{ text: string; error: string; request_id: string; deferred: boolean }>();
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => {
            emitRuntimeEvent('ai-assistant-token', { request_id: payload.request_id || '', session_key: 'desktop-user:C:/work', text: 'early token' });
            return pending.promise;
        });

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.submitAgentView('workflow:form:requirements', { project_name: 'snake' });
            await Promise.resolve();
        });

        await waitFor(() => expect(SubmitAgentView).toHaveBeenCalledTimes(1));
        const submitPayload = (SubmitAgentView as any).mock.calls[0][0] as { request_id?: string };
        expect(submitPayload.request_id).toMatch(/^desktop-ai-/);
        await waitFor(() => expect(messageContents(result.current.messages)).toContain('early token'));

        await act(async () => {
            pending.resolve({ text: '', error: '', request_id: submitPayload.request_id || '', deferred: true });
            await pending.promise;
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', { request_id: submitPayload.request_id || '', text: '' });
        });

        await waitFor(() => expect(result.current.sending).toBe(false));
        expect(messageContents(result.current.messages)).toContain('early token');
    });

    it('does not wait for the previous workflow round to become idle before showing submit progress', async () => {
        const openingRound = deferred<{ text: string; error: string; request_id: string }>();
        const submitRound = deferred<{ text: string; error: string; request_id: string; deferred: boolean }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => openingRound.promise);
        (SubmitAgentView as any).mockImplementationOnce((payload: { request_id?: string }) => submitRound.promise.then(response => ({
            ...response,
            request_id: response.request_id || payload.request_id || '',
        })));

        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:C:/work' });

        await act(async () => {
            void result.current.sendMessage('__workflow_choice__ complex wf-new', { project_path: 'C:/work' });
            await Promise.resolve();
        });
        await waitFor(() => expect(result.current.sending).toBe(true));

        await act(async () => {
            void result.current.submitAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/work',
                project_name: 'snake',
            });
            await Promise.resolve();
        });

        await waitFor(() => expect(SubmitAgentView).toHaveBeenCalledTimes(1));
        const submitPayload = (SubmitAgentView as any).mock.calls[0][0] as { request_id?: string };
        expect(submitPayload.request_id).toMatch(/^desktop-ai-/);
        expect(result.current.busySessionKeys).toContain('desktop-user:C:/work');

        await act(async () => {
            openingRound.resolve({ text: '', error: '', request_id: parseSentRequest().request_id || '' });
            submitRound.resolve({ text: '', error: '', request_id: submitPayload.request_id || '', deferred: true });
            await Promise.all([openingRound.promise, submitRound.promise]);
        });
    });

    it('closes workflow form when structured submit is accepted and deferred', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => ({
            text: '',
            error: '',
            request_id: payload.request_id || '',
            deferred: true,
        }));
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });
        expect(result.current.agentView?.id).toBe('workflow:form:requirements');

        await act(async () => {
            await result.current.submitAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('closes workflow form from active view owner when submitted data omits workflow user id', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => ({
            text: '',
            error: '',
            request_id: payload.request_id || '',
            deferred: true,
        }));
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                        { name: 'project_name', label: 'Project', type: 'text', value: 'snake' },
                    ],
                },
            });
        });
        expect(result.current.agentView?.id).toBe('workflow:form:requirements');

        await act(async () => {
            await result.current.submitAgentView('workflow:form:requirements', {
                project_name: 'snake',
            });
        });

        expect(result.current.agentView).toBeNull();
    });

    it('clears mirrored workflow forms from the active task tab after submit is accepted', async () => {
        const taskTabSession = 'desktop-user:C:/Users/ma139/.maclaw/data/tasks/word-123';
        const workflowOwnerSession = 'desktop-user:D:/real-working-dir';
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => ({
            text: '',
            error: '',
            request_id: payload.request_id || '',
            deferred: true,
        }));
        const { result } = renderAssistantHook({ activeSessionKey: taskTabSession });

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        await act(async () => {
            void result.current.sendMessage('高考志愿申请');
            await Promise.resolve();
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                workflow_user_id: workflowOwnerSession,
                view: {
                    id: 'workflow:form:gaokao_profile',
                    type: 'form',
                    title: '高考志愿申请',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'gaokao_profile' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-gaokao' },
                        { name: '_workflow_user_id', type: 'hidden', value: workflowOwnerSession },
                        { name: 'region', label: '地区', type: 'text', value: '' },
                    ],
                },
            });
        });
        expect(result.current.agentView?.id).toBe('workflow:form:gaokao_profile');

        await act(async () => {
            await result.current.submitAgentView('workflow:form:gaokao_profile', {
                _workflow_phase: 'gaokao_profile',
                _workflow_id: 'wf-gaokao',
                _workflow_user_id: workflowOwnerSession,
                region: '福建',
            });
        });

        expect(result.current.agentView).toBeNull();

        const sent = parseSentRequest();
        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: sent.request_id || '' });
            await pending.promise;
        });
    });

    it('uses workflow owner session for workflow form submit rounds', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => ({
            text: '',
            error: '',
            request_id: payload.request_id || '',
            deferred: true,
        }));
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user' });

        await act(async () => {
            await result.current.submitAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/project',
                project_name: 'snake',
            });
        });

        const assistantMsg = result.current.messages.find(message => message.role === 'assistant' && message.requestId);
        expect(assistantMsg?.sessionKey).toBe('desktop-user:C:/project');
    });

    it('keeps workflow forms visible when submit backend rejects without lifecycle dismiss', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async (payload: { request_id?: string }) => ({
            text: 'The workflow form phase is no longer current.',
            error: 'workflow phase field mismatch',
            request_id: payload.request_id || '',
            deferred: false,
        }));
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });

        await act(async () => {
            await result.current.submitAgentView('workflow:form:requirements', {
                _workflow_phase: 'stale_phase',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
    });

    it('does not fall back to synthetic workflow form submit when structured submit rejects', async () => {
        (SubmitAgentView as any).mockImplementationOnce(async () => {
            throw new Error('structured submit failed');
        });
        const { result } = renderAssistantHook();

        await waitFor(() => {
            expect(runtimeHandlers.has('agent-view:lifecycle')).toBe(true);
        });

        act(() => {
            emitRuntimeEvent('agent-view:lifecycle', {
                action: 'open',
                view: {
                    id: 'workflow:form:requirements',
                    type: 'form',
                    title: 'Requirements',
                    fields: [
                        { name: '_workflow_phase', type: 'hidden', value: 'requirements' },
                        { name: '_workflow_id', type: 'hidden', value: 'wf-new' },
                        { name: '_workflow_user_id', type: 'hidden', value: 'desktop-user:C:/new' },
                    ],
                },
            });
        });

        await act(async () => {
            await result.current.submitAgentView('workflow:form:requirements', {
                _workflow_phase: 'requirements',
                _workflow_id: 'wf-new',
                _workflow_user_id: 'desktop-user:C:/new',
            });
        });

        expect(result.current.agentView?.id).toBe('workflow:form:requirements');
        expect(messageContents(result.current.messages)).toContain('structured submit failed');
        expect(InjectAIAssistantSupplementary).not.toHaveBeenCalled();
    });

    it('stops workflow form submit timeout after final response', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; request_id: string; deferred: boolean }>();
            (SubmitAgentView as any).mockImplementationOnce(async () => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.submitAgentView('workflow:form:requirements', { project_name: 'snake' });
                await Promise.resolve();
            });

            const submitPayload = (SubmitAgentView as any).mock.calls[0][0] as { request_id?: string };

            await act(async () => {
                pending.resolve({ text: '', error: '', request_id: submitPayload.request_id || '', deferred: true });
                await pending.promise;
            });

            await act(async () => {
                emitRuntimeEvent('ai-assistant-response', { request_id: submitPayload.request_id || '', text: 'done' });
                await Promise.resolve();
            });

            expect(result.current.sending).toBe(false);

            await act(async () => {
                vi.advanceTimersByTime(240_000);
            });

            expect(messageContents(result.current.messages).join('\n')).not.toContain('超时');
        } finally {
            vi.useRealTimers();
        }
    });

    it('keeps coding agent progress events visible in live progress state', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('fix stale edit guard');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'Coding Agent: running T2 - Fix stale edit guard' });
        });

        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].role).toBe('progress');
        expect(result.current.progressMessages[0].content).toBe('Coding Agent: running T2 - Fix stale edit guard');
        expect(result.current.sending).toBe(true);

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await pending.promise;
        });
    });

    it('keeps single local_file_path responses visible without fallback text', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            local_file_path: '/tmp/review.pdf',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('make pdf');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('');
        expect(assistantMsg?.localFilePath).toBe('/tmp/review.pdf');
        expect(assistantMsg?.localFilePaths).toEqual(['/tmp/review.pdf']);
    });

    it('keeps a delivered PDF when the loop also returned a stale LLM error', async () => {
        mockSendResponse = {
            text: '今天多云，26℃。',
            error: 'LLM call failed: timeout',
            fields: null,
            actions: null,
            local_file_path: '/tmp/hangzhou-weather.pdf',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('杭州天气，生成pdf报告');
        });

        expect(result.current.messages.find(m => m.role === 'error')).toBeUndefined();
        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.localFilePath).toBe('/tmp/hangzhou-weather.pdf');
        expect(assistantMsg?.content).toContain('今天多云');
    });

    it('shows host-reject copy instead of the capability error code', async () => {
        mockSendResponse = {
            text: '当前能力目录未覆盖这项请求。',
            error: 'semantic_capability_unmet',
            response_source: 'semantic_host_reject',
            fields: null,
            actions: null,
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('北京天所');
        });

        expect(result.current.messages.find(m => m.role === 'error')?.content).toBe('当前能力目录未覆盖这项请求。');
        expect(messageContents(result.current.messages)).not.toContain('semantic_capability_unmet');
    });

    it('keeps the dismiss action on an external-delivery host reject', async () => {
        mockSendResponse = {
            text: '上一次外部发送的结果还不能确定。这一轮不会再次投递，也不会重放那次发送。',
            error: 'semantic_external_delivery_review_required',
            response_source: 'semantic_host_reject',
            fields: null,
            actions: [
                { label: '开始新任务', command: '__dismiss_unfinished__ slot-external', style: 'primary' },
            ],
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('继续上次未完成任务');
        });

        expect(result.current.messages.find(m => m.role === 'error')).toBeUndefined();
        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toContain('不会再次投递');
        expect(assistantMsg?.actions?.map(action => action.command)).toEqual(['__dismiss_unfinished__ slot-external']);
    });

    it('removes the external-delivery dismiss button after it is used', async () => {
        mockSendResponse = {
            text: '上一次外部发送的结果还不能确定。这一轮不会再次投递，也不会重放那次发送。',
            error: 'semantic_external_delivery_review_required',
            response_source: 'semantic_host_reject',
            fields: null,
            actions: [
                { label: '开始新任务', command: '__dismiss_unfinished__ slot-external', style: 'primary' },
            ],
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('继续上次未完成任务');
        });
        mockSendResponse = { text: '已忽略上次未完成任务。请告诉我新的任务。', error: '', fields: null, actions: null };

        await act(async () => {
            await result.current.executeAction('__dismiss_unfinished__ slot-external');
        });

        const review = result.current.messages.find(message => (message.content || '').includes('不会再次投递'));
        expect(review?.actions?.some(action => action.command.startsWith('__dismiss_unfinished__'))).toBeFalsy();
        expect(SendAIAssistantMessage).toHaveBeenLastCalledWith(expect.objectContaining({
            start_new_task: true,
            dismiss_slot_id: 'slot-external',
            ui_action: true,
        }));
    });

    it('keeps Go-style artifact responses visible', async () => {
        mockSendResponse = {
            Text: '',
            Error: '',
            Fields: null,
            Actions: null,
            LocalFilePath: '/tmp/review.pdf',
            ResponseSource: ' File_Delivery ',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('make pdf');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('');
        expect(assistantMsg?.localFilePath).toBe('/tmp/review.pdf');
        expect(assistantMsg?.localFilePaths).toEqual(['/tmp/review.pdf']);
    });

    it('keeps image_key screenshot responses visible', async () => {
        mockSendResponse = {
            text: '',
            error: '',
            fields: null,
            actions: null,
            image_key: 'screenshot-base64',
            response_source: 'agent_loop',
        };

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('take screenshot');
        });

        const assistantMsg = result.current.messages.find(m => m.role === 'assistant');
        expect(assistantMsg?.content).toBe('');
        expect(assistantMsg?.imageKey).toBe('screenshot-base64');
    });

    it('persists an image-only user turn so the attachment chip survives reload', async () => {
        const { result, unmount } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('Selected file:\nD:\\tmp\\paste.png', {
                displayText: '',
                displayAttachments: [{
                    filePath: 'D:\\tmp\\paste.png',
                    fileName: 'paste.png',
                    extension: '.png',
                    isImage: true,
                    thumbnailDataUrl: 'blob:maclaw/paste',
                }],
            });
        });

        await waitFor(() => {
            expect(SaveAIAssistantUIState).toHaveBeenCalled();
        });
        const saved = (SaveAIAssistantUIState as any).mock.calls.at(-1)?.[0];
        const user = saved.messages.find((message: { role: string }) => message.role === 'user');
        expect(user.content).toBe('');
        expect(user.attachments).toEqual([{
            filePath: 'D:\\tmp\\paste.png',
            fileName: 'paste.png',
            extension: '.png',
            isImage: true,
        }]);

        unmount();
        const { result: remounted } = renderAssistantHook();
        await waitFor(() => {
            const restored = remounted.current.messages.find(message => message.role === 'user');
            expect(restored?.attachments).toEqual([{
                filePath: 'D:\\tmp\\paste.png',
                fileName: 'paste.png',
                extension: '.png',
                isImage: true,
            }]);
        });
    });

    it('deduplicates consecutive identical progress events', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('track progress');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'same progress' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'same progress' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'same progress' });
        });

        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].content).toBe('same progress');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await pending.promise;
        });
    });

    it('deduplicates consecutive coding agent events that only differ by timestamp', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('track coding progress');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T0","title":"初始化 CMake 构建环境和依赖配置","turn_id":"turn-1","detail":"bash","ts":"2026-05-23T01:00:00Z"}' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T0","title":"初始化 CMake 构建环境和依赖配置","turn_id":"turn-1","detail":"bash","ts":"2026-05-23T01:00:01Z"}' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T0","title":"初始化 CMake 构建环境和依赖配置","turn_id":"turn-1","detail":"bash","ts":"2026-05-23T01:00:02Z"}' });
        });

        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].content).toContain('"detail":"bash"');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await pending.promise;
        });
    });

    it.each([
        ['local CodingSubAgent', undefined, 'desktop-user'],
        ['remote RemoteCodingSubAgent', 'D:/remote/project', 'desktop-user:D:/remote/project'],
    ])('keeps thinking and tool activity interleaved for %s', async (_agent, projectPath, sessionKey) => {
        const pending = deferred<{ text: string; reasoning?: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            if (projectPath) setActiveSessionKey(sessionKey);
            void result.current.sendMessage('make the change', projectPath ? { project_path: projectPath } : undefined);
            await Promise.resolve();
        });

        const req = requestEvent();
        const firstTool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        const secondTool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"completed","task_id":"T1","title":"Update source","turn_id":"turn-1","detail":"Edit"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, session_key: sessionKey, sequence: 10, text: '\x01First inspect the implementation.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, session_key: sessionKey, sequence: 20, text: firstTool });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, session_key: sessionKey, sequence: 30, text: '\x01Now apply the focused change.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, session_key: sessionKey, sequence: 40, text: secondTool });
        });

        const assistant = assistantMessages(result.current.messages)[0];
        expect(assistant.codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking', 'progress']);
        expect(assistant.codingTimeline?.map(item => item.content)).toEqual([
            'First inspect the implementation.',
            firstTool,
            'Now apply the focused change.',
            secondTool,
        ]);
        expect(assistant.codingTimeline?.map(item => item.sequence)).toEqual([10, 20, 30, 40]);

        await act(async () => {
            pending.resolve({ text: 'Done.', reasoning: 'Finally verify the completed edit.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
        expect(assistantMessages(result.current.messages)[0].codingTimeline?.map(item => item.kind)).toEqual([
            'thinking', 'progress', 'thinking', 'progress', 'thinking',
        ]);
        expect(assistantMessages(result.current.messages)[0].codingTimeline?.at(-1)?.content).toBe('Finally verify the completed edit.');
    });

    it('keeps the coding trail when a continuation ends without prose', async () => {
        const pending = deferred<{ text: string; reasoning?: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('continue the goal step');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T2","title":"Update metrics","turn_id":"turn-2","detail":"todo_write"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Step 2 is complete.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
            pending.resolve({ text: '', reasoning: '', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });

        const assistant = assistantMessages(result.current.messages)[0];
        expect(assistant).toBeDefined();
        expect(assistant.codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress']);
        expect(assistant.codingTimeline?.[0]?.content).toContain('Step 2 is complete.');
        expect(assistant.codingTimeline?.[1]?.content).toContain('todo_write');
    });

    it('keeps a dash prefix and a fenced rule, and drops a finished step banner', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep real thought text');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Latency is ' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 11, text: '\x01-' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 12, text: '\x013 ms' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 21, text: '\x01```\n' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 22, text: '\x01---\n' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 23, text: '\x01```\n' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 24, text: '\x01\n\n---\n### T3: title\n\n' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 25, text: '\x01Next sentence.' });
            await new Promise((resolve) => setTimeout(resolve, 120));
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking']);
        expect(timeline?.[0].content).toBe('Latency is -3 ms');
        expect(timeline?.[2].content).toBe('```\n---\n```\nNext sentence.');
        expect(timeline?.some(item => item.content.includes('### T3'))).toBe(false);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('does not interleave leaked reasoning-lane assistant notes into the coding timeline', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep leaked reasoning off the trail');
            await Promise.resolve();
        });

        const req = requestEvent();
        const leaked = `Coding Agent Event: ${JSON.stringify({
            version: 1,
            agent: 'coding',
            event: 'assistant_note',
            phase: 'running',
            task_id: 'T1',
            title: 'Fix parser',
            detail: '\x01The\x01 user\x01 wants me to continue',
        })}`;
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect the implementation.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: leaked });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Apply the focused change.' });
            // Nothing after this thought forces a paint. It shares the 80ms flush.
            await new Promise((resolve) => setTimeout(resolve, 120));
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['thinking', 'thinking']);
        expect(timeline?.map(item => item.content)).toEqual([
            'Inspect the implementation.',
            'Apply the focused change.',
        ]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('replaces a completed tool result at its original action position', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep completed tool actions compact');
            await Promise.resolve();
        });

        const req = requestEvent();
        const started = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"read_file"}';
        const finished = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"completed","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"read_file","outcome":"success","files":["src/main.ts"]}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect the implementation.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: started });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Apply the focused change.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 40, text: finished });
            // The runtime may retransmit the completion after the UI has merged it.
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 40, text: finished });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking']);
        expect(timeline?.map(item => item.sequence)).toEqual([10, 20, 30]);
        expect(timeline?.[1].content).toBe(finished);
        expect(timeline?.[1].eventSequences).toEqual([20, 40]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('folds search catch-up into the open search row', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep one search row while the index catches up');
            await Promise.resolve();
        });

        const req = requestEvent();
        const started = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"code_search","target":"desktop delivery"}';
        const unmatched = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_progress","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"ripgrep","target":"other","summary":"\\u5df2\\u8ddf\\u4e0a 1/1 \\u4e2a\\u6539\\u52a8","count":1}';
        const progress = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_progress","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"code_search","target":"desktop delivery","summary":"\\u5df2\\u8ddf\\u4e0a 2/5 \\u4e2a\\u6539\\u52a8","count":2}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 10, text: unmatched });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: started });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 30, text: progress });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['progress']);
        const raw = JSON.parse(String(timeline?.[0].content || '').replace(/^Coding Agent Event:\s*/, '')) as { event?: string; summary?: string; count?: number; detail?: string };
        expect(raw.event).toBe('tool_started');
        expect(raw.detail).toBe('code_search');
        expect(raw.summary).toBe('已跟上 2/5 个改动');
        expect(raw.count).toBe(2);
        expect(timeline?.[0].eventSequences).toEqual([20, 30]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('publishes a waiting thought when search progress matches no open row', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep the thought when catch-up has no row');
            await Promise.resolve();
        });

        const req = requestEvent();
        const unmatched = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_progress","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"ripgrep","target":"other","summary":"\\u5df2\\u8ddf\\u4e0a 1/1 \\u4e2a\\u6539\\u52a8","count":1}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect the implementation.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: unmatched });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['thinking']);
        expect(timeline?.[0].content).toBe('Inspect the implementation.');

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('pairs repeated tools with their matching command instead of the latest same-name start', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('preserve repeated tool lifecycles');
            await Promise.resolve();
        });

        const req = requestEvent();
        const firstStart = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"bash","command":"rg first src"}';
        const secondStart = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"bash","command":"rg second src"}';
        const firstFinished = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"completed","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"bash","command":"rg first src","outcome":"success"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 10, text: firstStart });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: secondStart });
            // The first command completes after the second starts.
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 30, text: firstFinished });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.sequence)).toEqual([10, 20]);
        expect(timeline?.[0].content).toBe(firstFinished);
        expect(timeline?.[0].eventSequences).toEqual([10, 30]);
        expect(timeline?.[1].content).toBe(secondStart);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('backfills a late tool start into its already delivered completion', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('preserve reverse-delivered tool lifecycle');
            await Promise.resolve();
        });

        const req = requestEvent();
        const started = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"read_file","files":["src/main.ts"]}';
        const finished = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_finished","phase":"completed","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"read_file","outcome":"success","files":["src/main.ts"]}';
        await act(async () => {
            // The transport can batch events out of order across its channels.
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: finished });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Summarize the inspected file.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 10, text: started });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.sequence)).toEqual([10, 30]);
        expect(timeline?.map(item => item.kind)).toEqual(['progress', 'thinking']);
        expect(timeline?.[0].content).toBe(finished);
        expect(timeline?.[0].eventSequences).toEqual([10, 20]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('places a late-delivered coding tool between its surrounding thoughts by backend sequence', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('keep exact coding event order');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01First inspect the implementation.' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Now apply the focused change.' });
            // A transport can batch the progress callback after the next token.
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
        });

        const assistant = assistantMessages(result.current.messages)[0];
        expect(assistant.codingTimeline?.map(item => item.sequence)).toEqual([10, 20, 30]);
        expect(assistant.codingTimeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking']);
        expect(assistant.codingTimeline?.map(item => item.content)).toEqual([
            'First inspect the implementation.',
            tool,
            'Now apply the focused change.',
        ]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('does not render a duplicate tool inside a thought token sequence range', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('dedupe overlapping stream delivery');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01First ' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 11, text: '\x01inspect.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 11, text: tool });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 12, text: tool });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.kind)).toEqual(['thinking', 'progress']);
        expect(timeline?.map(item => item.content)).toEqual(['First inspect.', tool]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('keeps separate same-text tool calls when their backend sequences differ', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('dedupe retransmitted tool event');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect first.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Apply the edit.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 40, text: tool });
        });

        const timeline = assistantMessages(result.current.messages)[0].codingTimeline;
        expect(timeline?.map(item => item.sequence)).toEqual([10, 20, 30, 40]);
        expect(timeline?.map(item => item.kind)).toEqual(['thinking', 'progress', 'thinking', 'progress']);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('drops a retransmitted tool event when its backend sequence is unchanged', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('dedupe same sequence tool event');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect first.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 30, text: '\x01Apply the edit.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
        });

        expect(assistantMessages(result.current.messages)[0].codingTimeline?.map(item => item.sequence)).toEqual([10, 20, 30]);

        await act(async () => {
            pending.resolve({ text: 'Done.', error: '', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });
    });

    it('clears transient coding timeline state when the round ends with an error', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('clear transient coding trail on failure');
            await Promise.resolve();
        });

        const req = requestEvent();
        const tool = 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","task_id":"T1","title":"Inspect source","turn_id":"turn-1","detail":"Read"}';
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, sequence: 10, text: '\x01Inspect first.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, sequence: 20, text: tool });
            pending.resolve({ text: '', error: 'Tool execution failed.', fields: null, actions: null, request_id: req.request_id || '' });
            await pending.promise;
        });

        const message = result.current.messages.find(message => message.role === 'error');
        expect(message).toBeDefined();
        if (!message) return;
        expect(message.role).toBe('error');
        expect(message.codingTimeline).toBeUndefined();
    });

    it('caps live progress messages to the latest three entries', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('track many progress updates');
        });

        const req = requestEvent();
        await act(async () => {
            for (let i = 0; i < 35; i++) {
                emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: `progress-${i}` });
            }
        });

        expect(result.current.progressMessages).toHaveLength(3);
        expect(result.current.progressMessages[0].content).toBe('progress-32');
        expect(result.current.progressMessages[2].content).toBe('progress-34');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await pending.promise;
        });
    });

    it('clears live progress when a deferred response finalizes the active round', async () => {
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('track deferred progress');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'running task' });
        });
        expect(result.current.sending).toBe(true);
        expect(result.current.progressMessages).toHaveLength(1);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', { request_id: req.request_id, text: 'done', error: '' });
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
    });

    it('adds structured status milestones to the active assistant reasoning', async () => {
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('show status milestones');
        });
        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Task received' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Preparing the execution path' });
        });

        const assistant = result.current.messages.find(message => message.role === 'assistant');
        expect(assistant?.reasoning).toContain('• Task received');
        expect(assistant?.reasoning).toContain('• Preparing the execution path');
        expect(result.current.progressMessages).toEqual([]);
    });

    it('drops system status milestones from reasoning once a coding trail starts', async () => {
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('write hello.cpp');
        });
        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Task received' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Preparing the execution path' });
            emitRuntimeEvent('ai-assistant-progress', {
                request_id: req.request_id,
                text: 'Coding Agent Event: {"version":1,"agent":"coding","event":"tool_started","phase":"running","detail":"write_file","files":["hello.cpp"]}',
            });
        });

        const assistant = result.current.messages.find(message => message.role === 'assistant');
        expect(assistant?.reasoning || '').not.toContain('Task received');
        expect(assistant?.reasoning || '').not.toContain('Preparing the execution path');
        expect(result.current.progressMessages.some(message => (message.content || '').includes('tool_started'))).toBe(true);
    });

    it('separates a system status milestone from the first streamed reasoning token', async () => {
        const pending = deferred<{ text: string; error: string; fields: null; actions: null }>();
        (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('separate status from reasoning');
        });
        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Building the request' });
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: '\x01The model is now reasoning.' });
        });

        expect(assistantMessages(result.current.messages)[0]?.reasoning).toBe('• Building the request\nThe model is now reasoning.');

        await act(async () => {
            pending.resolve({ text: '', error: '', fields: null, actions: null });
            await pending.promise;
        });
    });

    it('retains model reasoning when a later status milestone arrives', async () => {
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('preserve reasoning around status updates');
        });
        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: req.request_id, text: '\x01The model examined the repository.' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: '[Status] Step complete' });
        });

        const reasoning = assistantMessages(result.current.messages)[0]?.reasoning || '';
        expect(reasoning).toContain('The model examined the repository.');
        expect(reasoning).toContain('• Step complete');
    });

    it('keeps live progress scoped to the active session key', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: any) => ({ deferred: true, text: '', error: '', fields: null, actions: null, request_id: req.request_id }))
            .mockImplementationOnce(async (req: any) => ({ deferred: true, text: '', error: '', fields: null, actions: null, request_id: req.request_id }));
        const { result } = renderAssistantHook();

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/progress-project');
            void result.current.sendMessage('project progress task', { project_path: 'D:/tasks/progress-project' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: projectReq.request_id, session_key: 'desktop-user:D:/tasks/progress-project', text: 'project progress' });
        });
        expect(result.current.progressMessages.map(m => m.content)).toEqual(['project progress']);

        await act(async () => {
            setActiveSessionKey('desktop-user');
        });
        expect(result.current.progressMessages).toEqual([]);

        await act(async () => {
            void result.current.sendMessage('local progress task');
            await Promise.resolve();
        });
        const localReq = parseSentRequest(1);
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: localReq.request_id, session_key: 'desktop-user', text: 'local progress' });
        });
        expect(result.current.progressMessages.map(m => m.content)).toEqual(['local progress']);

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/progress-project');
        });
        expect(result.current.progressMessages.map(m => m.content)).toEqual(['project progress']);
    });

    it('ignores malformed deferred responses without the active request id', async () => {
        vi.useFakeTimers();
        try {
            mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
            const { result } = renderAssistantHook();

            await act(async () => {
                await result.current.sendMessage('track malformed response');
            });

            const req = requestEvent();
            await act(async () => {
                emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'running task' });
                emitRuntimeEvent('ai-assistant-response', { text: 'wrong terminal event', error: '' });
            });

            expect(result.current.sending).toBe(true);
            expect(messageContents(result.current.messages)).not.toContain('wrong terminal event');

            await act(async () => {
                await vi.advanceTimersByTimeAsync(600_001);
            });

            expect(result.current.sending).toBe(false);
            expect(result.current.progressMessages).toEqual([]);
        } finally {
            vi.useRealTimers();
        }
    });

    it('ignores deferred final responses with the wrong request id', async () => {
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('track wrong response id');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'running task' });
            emitRuntimeEvent('ai-assistant-response', { request_id: 'other-request', text: 'wrong terminal event', error: '' });
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.progressMessages).toHaveLength(1);
        expect(messageContents(result.current.messages)).not.toContain('wrong terminal event');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', { request_id: req.request_id, text: 'right terminal event', error: '' });
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
        expect(messageContents(result.current.messages)).toContain('right terminal event');
    });

    it('clears live progress when a deferred round times out', async () => {
        vi.useFakeTimers();
        mockSendResponse = { deferred: true, text: '', error: '', fields: null, actions: null };
        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('timeout deferred progress');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'running task' });
        });
        expect(result.current.progressMessages).toHaveLength(1);

        await act(async () => {
            await vi.advanceTimersByTimeAsync(600_001);
        });

        expect(result.current.sending).toBe(false);
        expect(result.current.progressMessages).toEqual([]);
        vi.useRealTimers();
    });

    it('clearHistory resets progress dedupe state', async () => {
        const first = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        const second = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; local_file_path?: string }>();
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(() => first.promise)
            .mockImplementationOnce(() => second.promise);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('track progress');
        });

        const req = requestEvent();
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'same progress' });
            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id, text: 'same progress' });
        });
        expect(result.current.progressMessages).toHaveLength(1);

        await act(async () => {
            await result.current.clearHistory();
        });
        expect(result.current.progressMessages).toEqual([]);

        await act(async () => {
            void result.current.sendMessage('track progress again');
        });

        const nextReq = requestEvent(1);
        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', { request_id: nextReq.request_id, text: 'same progress' });
        });
        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].content).toBe('same progress');

        await act(async () => {
            second.resolve({ text: '', error: '', fields: null, actions: null, request_id: nextReq.request_id, local_file_path: '/tmp/review-2.pdf' });
            await second.promise;
        });

        await act(async () => {
            first.resolve({ text: '', error: '', fields: null, actions: null, request_id: req.request_id, local_file_path: '/tmp/review.pdf' });
            await first.promise;
        });
    });

    it('does not queue local foreground send behind an active project tab send', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local done',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project keeps running', { project_path: 'D:/tasks/weather' });
            await Promise.resolve();
        });
        expect(SendAIAssistantMessage).toHaveBeenCalledTimes(1);

        await act(async () => {
            void result.current.sendMessage('local should enter agent');
            await Promise.resolve();
        });

        expect(SendAIAssistantMessage).toHaveBeenCalledTimes(2);
        expect((SendAIAssistantMessage as any).mock.calls[0][0]).toEqual(expect.objectContaining({
            text: 'project keeps running',
            project_path: 'D:/tasks/weather',
        }));
        expect((SendAIAssistantMessage as any).mock.calls[1][0]).toEqual(expect.objectContaining({
            text: 'local should enter agent',
        }));
        expect((SendAIAssistantMessage as any).mock.calls[1][0]).not.toHaveProperty('project_path');
        expect(messageContents(result.current.messages)).toContain('local done');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'project later',
                error: '',
                fields: null,
                actions: null,
                request_id: parseSentRequest(0).request_id || '',
            });
        });
        expect(messageContents(result.current.messages)).toContain('project later');
    });

    it('keeps detached project progress scoped when progress has only session key', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local done',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project keeps running', { project_path: 'D:/tasks/weather' });
            await Promise.resolve();
        });

        await act(async () => {
            void result.current.sendMessage('local should enter agent');
            await Promise.resolve();
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-progress', {
                session_key: 'desktop-user:D:/tasks/weather',
                text: 'project tool still running',
            });
        });

        expect(result.current.progressMessages).toEqual([]);

        await act(async () => {
            setActiveSessionKey('desktop-user:D:/tasks/weather');
            await Promise.resolve();
        });

        expect(result.current.progressMessages).toHaveLength(1);
        expect(result.current.progressMessages[0].content).toBe('project tool still running');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'project later',
                error: '',
                fields: null,
                actions: null,
                request_id: parseSentRequest(0).request_id || '',
            });
        });
    });

    it('reports the session key that currently owns foreground busy state', async () => {
        (SendAIAssistantMessage as any).mockImplementationOnce(async (req: { request_id?: string }) => ({
            text: '',
            error: '',
            fields: null,
            actions: null,
            request_id: req.request_id || '',
            deferred: true,
        }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project owns busy state', { project_path: 'D:/tasks/busy-owner' });
            await Promise.resolve();
        });

        expect(result.current.sending).toBe(true);
        expect(result.current.sendingSessionKey).toBe('desktop-user:D:/tasks/busy-owner');
        expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/busy-owner');
        expect(result.current.panelState.sendingSessionKey).toBe('desktop-user:D:/tasks/busy-owner');
        expect(result.current.panelState.busySessionKeys).toContain('desktop-user:D:/tasks/busy-owner');
    });

    it('uses explicit project recent messages instead of local assistant history', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'local-user', role: 'user', content: '南京天气', timestamp: 1 },
            { id: 'local-assistant', role: 'assistant', content: '南京本地天气结果', timestamp: 2 },
        ]));
        (SendAIAssistantMessage as any).mockImplementationOnce(async (req: { request_id?: string }) => ({
            text: 'project reply',
            error: '',
            fields: null,
            actions: null,
            request_id: req.request_id || '',
        }));

        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/beijing-weather' });

        await act(async () => {
            await result.current.sendMessage('成都天气', {
                project_path: 'D:/tasks/beijing-weather',
                recentMessages: [
                    { role: 'user', content: '北京天气' },
                    { role: 'assistant', content: '北京天气旧结果' },
                ],
            } as any);
        });

        const request = parseSentRequest(0) as any;
        expect(request.project_path).toBe('D:/tasks/beijing-weather');
        expect(request.recent_messages?.map((m: any) => m.content)).toEqual(['北京天气', '北京天气旧结果']);
        expect(request.recent_messages?.map((m: any) => m.content)).not.toContain('南京本地天气结果');
    });

    it('never falls back to local history for a project recovery action', async () => {
        localStorage.setItem(AI_ASSISTANT_HISTORY_STORAGE_KEY, JSON.stringify([
            { id: 'local-user', role: 'user', content: '本地任务读取 C:/local/private-file.txt', timestamp: 1 },
            { id: 'local-assistant', role: 'assistant', content: '本地任务已暂停', timestamp: 2 },
        ]));
        const { result } = renderAssistantHook({ activeSessionKey: 'desktop-user:D:/tasks/isolated' });

        await act(async () => {
            await result.current.executeAction('__resume_unfinished__ slot-isolated');
        });

        const request = parseSentRequest(0) as any;
        expect(request.project_path).toBe('D:/tasks/isolated');
        expect(request.resume_slot_id).toBe('slot-isolated');
        expect(request.recent_messages).toBeUndefined();
    });

    it('does not send completed project messages as local recent context', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project answer should stay project scoped',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local answer',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('project question', { project_path: 'D:/tasks/context-isolated', tabId: 'proj-context-isolated' } as any);
        });
        await act(async () => {
            await result.current.sendMessage('local question');
        });

        const localRequest = parseSentRequest(1) as any;
        const localContext = (localRequest.recent_messages || []).map((message: any) => message.content);
        expect(localContext).not.toContain('project question');
        expect(localContext).not.toContain('project answer should stay project scoped');
    });

    it('keeps detached project stream tokens after local foreground send takes over', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local answer',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project streams later', { project_path: 'D:/tasks/weather' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);

        await act(async () => {
            void result.current.sendMessage('local takes over');
            await Promise.resolve();
        });
        expect(messageContents(result.current.messages)).toContain('local answer');
        expect(result.current.sending).toBe(true);
        expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/weather');
        expect(result.current.busySessionKeys).not.toContain('desktop-user');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', { request_id: projectReq.request_id || '', session_key: 'desktop-user:D:/tasks/weather', text: 'detached token' });
        });
        expect(result.current.streaming).toBe(true);
        expect(result.current.streamingSessionKeys).toContain('desktop-user:D:/tasks/weather');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: projectReq.request_id || '',
            });
        });

        expect(messageContents(result.current.messages)).toContain('detached token');
    });

    it('flushes buffered tokens when a detached round reaches stream-done', async () => {
        vi.useFakeTimers();
        try {
            (SendAIAssistantMessage as any)
                .mockImplementationOnce(async (req: { request_id?: string }) => ({
                    text: '',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: req.request_id || '',
                    deferred: true,
                }))
                .mockImplementationOnce(async (req: { request_id?: string }) => ({
                    text: 'local answer',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: req.request_id || '',
                }));

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('project buffers before detach', { project_path: 'D:/tasks/weather' });
                await Promise.resolve();
            });
            const projectReq = parseSentRequest(0);
            const projectEvent = {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/weather',
            };

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', projectEvent);
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' kept' });
            });

            const projectContent = () => result.current.messages.find(
                message => message.role === 'assistant' && message.requestId === projectReq.request_id,
            )?.content;
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                void result.current.sendMessage('local takes over');
                await Promise.resolve();
            });
            expect(projectContent()).toBe('Hello\n');
            expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/weather');

            await act(async () => {
                emitRuntimeEvent('ai-assistant-stream-done', projectEvent);
            });

            expect(projectContent()).toBe('Hello kept');
        } finally {
            vi.useRealTimers();
        }
    });

    it('writes buffered tokens before a detached synchronous result settles the round', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
            (SendAIAssistantMessage as any)
                .mockImplementationOnce(() => pending.promise)
                .mockImplementationOnce(async (req: { request_id?: string }) => ({
                    text: 'local answer',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: req.request_id || '',
                }));

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('project buffers before sync result', { project_path: 'D:/tasks/weather' });
                await Promise.resolve();
            });
            const projectReq = parseSentRequest(0);
            const projectEvent = {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/weather',
            };

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', projectEvent);
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' kept' });
            });

            const projectContent = () => result.current.messages.find(
                message => message.role === 'assistant' && message.requestId === projectReq.request_id,
            )?.content;
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                void result.current.sendMessage('local takes over');
                await Promise.resolve();
            });
            expect(messageContents(result.current.messages)).toContain('local answer');
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                pending.resolve({
                    text: '',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: projectReq.request_id || '',
                });
                await pending.promise;
            });

            expect(projectContent()).toBe('Hello kept');
        } finally {
            vi.useRealTimers();
        }
    });

    it('writes buffered tokens when a detached send fails', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
            (SendAIAssistantMessage as any)
                .mockImplementationOnce(() => pending.promise)
                .mockImplementationOnce(async (req: { request_id?: string }) => ({
                    text: 'local answer',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: req.request_id || '',
                }));

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('project buffers before send failure', { project_path: 'D:/tasks/weather' });
                await Promise.resolve();
            });
            const projectReq = parseSentRequest(0);
            const projectEvent = {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/weather',
            };

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', projectEvent);
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' kept' });
            });

            const projectContent = () => result.current.messages.find(
                message => message.role === 'assistant' && message.requestId === projectReq.request_id,
            )?.content;
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                void result.current.sendMessage('local takes over');
                await Promise.resolve();
            });
            expect(messageContents(result.current.messages)).toContain('local answer');
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                pending.reject(new Error('backend failed'));
                await pending.promise.catch(() => undefined);
            });

            expect(projectContent()).toBe('Hello kept');
            expect(messageContents(result.current.messages)).toContain('local answer');
            expect(messageContents(result.current.messages)).not.toContain('backend failed');
        } finally {
            vi.useRealTimers();
        }
    });

    it('flushes buffered tokens before a detached round accepts another token', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
            (SendAIAssistantMessage as any)
                .mockImplementationOnce(() => pending.promise)
                .mockImplementationOnce(async (req: { request_id?: string }) => ({
                    text: 'local answer',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: req.request_id || '',
                }));

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('project buffers before detached token', { project_path: 'D:/tasks/weather' });
                await Promise.resolve();
            });
            const projectReq = parseSentRequest(0);
            const projectEvent = {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/weather',
            };

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', projectEvent);
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' kept' });
            });

            const projectContent = () => result.current.messages.find(
                message => message.role === 'assistant' && message.requestId === projectReq.request_id,
            )?.content;
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                void result.current.sendMessage('local takes over');
                await Promise.resolve();
            });
            expect(messageContents(result.current.messages)).toContain('local answer');
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' tail' });
            });

            expect(projectContent()).toBe('Hello kept tail');
        } finally {
            vi.useRealTimers();
        }
    });

    it('flushes buffered tokens on the timer after the backend reassigns the request id', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string; deferred: boolean }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);

            const { result } = renderAssistantHook();

            await act(async () => {
                void result.current.sendMessage('buffer survives request reassignment');
                await Promise.resolve();
            });
            const clientEvent = requestEvent();

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', clientEvent);
                emitRuntimeEvent('ai-assistant-token', { ...clientEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...clientEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...clientEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...clientEvent, text: ' kept' });
            });

            const projectContent = () => assistantMessages(result.current.messages)[0]?.content;
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                pending.resolve({
                    text: '',
                    error: '',
                    fields: null,
                    actions: null,
                    request_id: 'backend-reassigned-request',
                    deferred: true,
                });
                await pending.promise;
            });
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                emitRuntimeEvent('ai-assistant-token', {
                    request_id: 'backend-reassigned-request',
                    text: ' tail',
                });
            });
            expect(projectContent()).toBe('Hello\n');

            await act(async () => {
                vi.advanceTimersByTime(100);
            });

            expect(projectContent()).toBe('Hello kept tail');
        } finally {
            vi.useRealTimers();
        }
    });

    it('publishes buffered tokens when the active session changes', async () => {
        vi.useFakeTimers();
        try {
            const pending = deferred<{ text: string; error: string; fields: null; actions: null; request_id: string }>();
            (SendAIAssistantMessage as any).mockImplementationOnce(() => pending.promise);
            let activeSessionKey = 'desktop-user:D:/tasks/weather';
            const { result, rerender } = renderHook(() => useAIAssistant({ activeSessionKey }));

            await act(async () => {
                void result.current.sendMessage('buffer across session change', { project_path: 'D:/tasks/weather' });
                await Promise.resolve();
            });
            const projectReq = parseSentRequest(0);
            const projectEvent = {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/weather',
            };

            await act(async () => {
                emitRuntimeEvent('ai-assistant-new-round', projectEvent);
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Hello\n' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'Brow' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: 'ser: ' });
                emitRuntimeEvent('ai-assistant-token', { ...projectEvent, text: ' kept' });
            });

            const projectContent = () => result.current.messages.find(
                message => message.role === 'assistant' && message.requestId === projectReq.request_id,
            )?.content;
            expect(projectContent()).toBe('Hello\n');

            activeSessionKey = 'desktop-user';
            await act(async () => {
                rerender();
            });

            expect(projectContent()).toBe('Hello kept');
        } finally {
            vi.useRealTimers();
        }
    });

    it('recreates a missing project assistant placeholder before applying the terminal response', async () => {
        (SendAIAssistantMessage as any).mockImplementationOnce(async (req: { request_id?: string }) => ({
            text: '',
            error: '',
            fields: null,
            actions: null,
            request_id: req.request_id || '',
            deferred: true,
        }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project placeholder can disappear', { project_path: 'D:/tasks/missing-placeholder' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);

        await act(async () => {
            result.current.messages.splice(1, 1);
            emitRuntimeEvent('ai-assistant-response', {
                request_id: projectReq.request_id || '',
                session_key: 'desktop-user:D:/tasks/missing-placeholder',
                text: 'project terminal survives missing placeholder',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(messageContents(result.current.messages)).toContain('project terminal survives missing placeholder');
        expect(result.current.messages.find(m => m.content === 'project terminal survives missing placeholder')?.sessionKey).toBe('desktop-user:D:/tasks/missing-placeholder');
        expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/missing-placeholder');
    });

    it('cancelSession cancels detached project round after local foreground send completes', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local finished',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));
        (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('');

        const { result } = renderHook(() => useAIAssistant({ activeSessionKey: 'desktop-user:D:/tasks/weather' }));

        await act(async () => {
            void result.current.sendMessage('project to cancel', { project_path: 'D:/tasks/weather' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);

        await act(async () => {
            void result.current.sendMessage('local finishes first');
            await Promise.resolve();
        });
        expect(messageContents(result.current.messages)).toContain('local finished');

        await act(async () => {
            await result.current.cancelSession();
        });

        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith('desktop-user:D:/tasks/weather');
        expect(CancelAIAssistantSession).not.toHaveBeenCalled();
        expect(messageContents(result.current.messages).join('\n')).toContain(CANCELED_BY_USER_LINE);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'stale project after cancel',
                error: '',
                fields: null,
                actions: null,
                request_id: projectReq.request_id || '',
            });
        });
        expect(messageContents(result.current.messages)).not.toContain('stale project after cancel');
    });

    it('cancelSession cancels the round an explicit session key names, not the tab session', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }));
        (CancelAIAssistantSessionForSession as any).mockResolvedValueOnce('');

        const workspaceKey = 'desktop-user:D:/tasks/indra/workspace';
        const taskFolderKey = 'desktop-user:D:/tasks/indra/workspace/.maclaw/data/tasks/qnuni';
        const { result } = renderHook(() => useAIAssistant({ activeSessionKey: workspaceKey }));

        await act(async () => {
            void result.current.sendMessage('task folder round', { project_path: 'D:/tasks/indra/workspace/.maclaw/data/tasks/qnuni' });
            await Promise.resolve();
        });
        await act(async () => {
            void result.current.sendMessage('workspace round', { project_path: 'D:/tasks/indra/workspace' });
            await Promise.resolve();
        });

        // The workspace send owns the foreground; the task-folder round keeps
        // painting the same transcript from the detached map.
        expect(result.current.busySessionKeys).toContain(taskFolderKey);
        expect(result.current.busySessionKeys).toContain(workspaceKey);

        await act(async () => {
            await result.current.cancelSession(taskFolderKey);
        });

        expect(CancelAIAssistantSessionForSession).toHaveBeenCalledWith(taskFolderKey);
        const cancelled = result.current.messages.filter(message => message.content.includes(CANCELED_BY_USER_LINE));
        expect(cancelled).toHaveLength(1);
        expect(cancelled[0]?.sessionKey).toBe(taskFolderKey);
        expect(result.current.busySessionKeys).toContain(workspaceKey);
    });

    it('removes reassigned synchronous request from detached round tracking', async () => {
        (SendAIAssistantMessage as any).mockImplementationOnce(async () => ({
            text: 'sync done',
            error: '',
            fields: null,
            actions: null,
            request_id: 'backend-reassigned-request',
        }));

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('sync reassigned id');
        });
        expect(messageContents(result.current.messages)).toContain('sync done');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'late duplicate should not land',
                error: '',
                fields: null,
                actions: null,
                request_id: 'backend-reassigned-request',
            });
        });

        expect(messageContents(result.current.messages)).not.toContain('late duplicate should not land');
    });

    it('keeps deferred reassigned project requests isolated under the backend request id', async () => {
        (SendAIAssistantMessage as any).mockImplementationOnce(async () => ({
            text: '',
            error: '',
            fields: null,
            actions: null,
            request_id: 'backend-deferred-project-request',
            deferred: true,
        }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project deferred reassigned', { project_path: 'D:/tasks/reassigned-project' });
            await Promise.resolve();
        });
        expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/reassigned-project');

        await act(async () => {
            emitRuntimeEvent('ai-assistant-token', {
                request_id: 'backend-deferred-project-request',
                session_key: 'desktop-user:D:/tasks/reassigned-project',
                text: 'project token ',
            });
            emitRuntimeEvent('ai-assistant-response', {
                request_id: 'backend-deferred-project-request',
                text: 'project final',
                error: '',
                fields: null,
                actions: null,
            });
        });

        expect(messageContents(result.current.messages)).toContain('project final');
        expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/reassigned-project');
    });

    it('serializes sends within the same project session until the deferred round finishes', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'second project answer',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project first', { project_path: 'D:/tasks/same-session' });
            await Promise.resolve();
        });
        const firstReq = parseSentRequest(0);

        await act(async () => {
            void result.current.sendMessage('project second', { project_path: 'D:/tasks/same-session' });
            await Promise.resolve();
        });
        expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(1);

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                request_id: firstReq.request_id || '',
                text: 'first project answer',
                error: '',
                fields: null,
                actions: null,
            });
            await Promise.resolve();
        });

        await waitFor(() => {
            expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(2);
        });
        expect(parseSentRequest(1).text).toBe('project second');
    });

    it('forgets detached project rounds when the project tab closes', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: '',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local done',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project tab will close', { project_path: 'D:/tasks/close-me' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);

        await act(async () => {
            void result.current.sendMessage('local done first');
            await Promise.resolve();
        });
        expect(messageContents(result.current.messages)).toContain('local done');

        act(() => {
            forgetAIAssistantSessionRounds('desktop-user:D:/tasks/close-me');
        });
        await waitFor(() => {
            expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/close-me');
            expect(result.current.sending).toBe(false);
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'stale closed project reply',
                error: '',
                fields: null,
                actions: null,
                request_id: projectReq.request_id || '',
            });
        });

        expect(messageContents(result.current.messages)).not.toContain('stale closed project reply');
    });

    it('clears a detached pending project task when its remote session exits', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project remote still running',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
                run_id: 'run-detached-exit',
                job_id: 'job-detached-exit',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local done after detached pending',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));
        (ListRemoteSessionSummaries as any)
            .mockResolvedValueOnce([
                { id: 'sess-detached-exit', launch_source: 'ai', status: 'busy', run_id: 'run-detached-exit', job_id: 'job-detached-exit' },
            ])
            .mockResolvedValueOnce([
                { id: 'sess-detached-exit', launch_source: 'ai', status: 'busy', run_id: 'run-detached-exit', job_id: 'job-detached-exit' },
            ])
            .mockResolvedValueOnce([
                { id: 'sess-detached-exit', launch_source: 'ai', status: 'exited', run_id: 'run-detached-exit', job_id: 'job-detached-exit' },
            ]);

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project pending exits later', { project_path: 'D:/tasks/detached-exit' });
            await Promise.resolve();
        });
        const projectReq = parseSentRequest(0);

        await act(async () => {
            void result.current.sendMessage('local takes active round');
            await Promise.resolve();
        });
        expect(messageContents(result.current.messages)).toContain('local done after detached pending');
        expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/detached-exit');

        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/detached-exit');
            expect(result.current.sending).toBe(false);
        });

        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'stale detached exited reply',
                error: '',
                fields: null,
                actions: null,
                request_id: projectReq.request_id || '',
            });
        });
        expect(messageContents(result.current.messages)).not.toContain('stale detached exited reply');
    });

    it('tracks multiple detached pending project tasks independently', async () => {
        let sessions: any[] = [
            { id: 'sess-pending-a', launch_source: 'ai', status: 'busy', run_id: 'run-pending-a', job_id: 'job-pending-a' },
            { id: 'sess-pending-b', launch_source: 'ai', status: 'busy', run_id: 'run-pending-b', job_id: 'job-pending-b' },
        ];
        (ListRemoteSessionSummaries as any).mockImplementation(async () => sessions);
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project a pending',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
                run_id: 'run-pending-a',
                job_id: 'job-pending-a',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project b pending',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
                run_id: 'run-pending-b',
                job_id: 'job-pending-b',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('project a pending', { project_path: 'D:/tasks/pending-a' });
            await Promise.resolve();
        });
        await act(async () => {
            void result.current.sendMessage('project b pending', { project_path: 'D:/tasks/pending-b' });
            await Promise.resolve();
        });

        expect(result.current.busySessionKeys).toEqual(expect.arrayContaining([
            'desktop-user:D:/tasks/pending-a',
            'desktop-user:D:/tasks/pending-b',
        ]));

        sessions = [
            { id: 'sess-pending-b', launch_source: 'ai', status: 'busy', run_id: 'run-pending-b', job_id: 'job-pending-b' },
        ];
        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/pending-a');
            expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/pending-b');
            expect(result.current.sending).toBe(true);
        });

        sessions = [];
        await act(async () => {
            emitRuntimeEvent('remote-state-changed');
            await Promise.resolve();
        });

        await waitFor(() => {
            expect(result.current.busySessionKeys).not.toContain('desktop-user:D:/tasks/pending-b');
            expect(result.current.sending).toBe(false);
        });
    });

    it('unblocks a session queue when that session finishes even if another project is still pending', async () => {
        let sessions: any[] = [
            { id: 'sess-local', launch_source: 'ai', status: 'busy', run_id: 'run-local', job_id: 'job-local' },
            { id: 'sess-project', launch_source: 'ai', status: 'busy', run_id: 'run-project', job_id: 'job-project' },
        ];
        (ListRemoteSessionSummaries as any).mockImplementation(async () => sessions);
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local pending',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
                run_id: 'run-local',
                job_id: 'job-local',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project pending',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                deferred: true,
                run_id: 'run-project',
                job_id: 'job-project',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local second done',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            void result.current.sendMessage('local first');
            await Promise.resolve();
        });
        await act(async () => {
            void result.current.sendMessage('project pending', { project_path: 'D:/tasks/still-running' });
            await Promise.resolve();
        });

        const localReq = parseSentRequest(0);
        expect(result.current.busySessionKeys).toEqual(expect.arrayContaining([
            'desktop-user',
            'desktop-user:D:/tasks/still-running',
        ]));

        await act(async () => {
            void result.current.sendMessage('local second');
            await Promise.resolve();
        });
        expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(2);

        sessions = [
            { id: 'sess-project', launch_source: 'ai', status: 'busy', run_id: 'run-project', job_id: 'job-project' },
        ];
        await act(async () => {
            emitRuntimeEvent('ai-assistant-response', {
                text: 'local first done',
                error: '',
                fields: null,
                actions: null,
                request_id: localReq.request_id || '',
                session_key: 'desktop-user',
            });
            await Promise.resolve();
        });

        await waitFor(() => {
            expect((SendAIAssistantMessage as any).mock.calls).toHaveLength(3);
        });
        expect(parseSentRequest(2).text).toBe('local second');
        expect(result.current.busySessionKeys).toContain('desktop-user:D:/tasks/still-running');
    });

    it('does not let project clear_ui responses wipe local desktop history', async () => {
        (SendAIAssistantMessage as any)
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'local seed answer',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
            }))
            .mockImplementationOnce(async (req: { request_id?: string }) => ({
                text: 'project reset done',
                error: '',
                fields: null,
                actions: null,
                request_id: req.request_id || '',
                clear_ui: true,
            }));

        const { result } = renderAssistantHook();

        await act(async () => {
            await result.current.sendMessage('local seed');
        });
        await act(async () => {
            await result.current.sendMessage('/reset', { project_path: 'D:/tasks/reset-project' });
        });

        expect(messageContents(result.current.messages)).toContain('local seed');
        expect(messageContents(result.current.messages)).toContain('local seed answer');
        expect(messageContents(result.current.messages)).toContain('project reset done');
    });

    it('Property 10: assistant reply is populated after progress messages', async () => {
        await fc.assert(
            fc.asyncProperty(
                fc.string({ minLength: 1, maxLength: 40 }).filter(s => s.trim().length > 0),
                fc.array(fc.string({ minLength: 1, maxLength: 40 }), { minLength: 1, maxLength: 5 }),
                async (userText, progressTexts) => {
                    const { result, unmount } = renderAssistantHook();

                    (SendAIAssistantMessage as any).mockImplementationOnce(async (req: { request_id?: string }) => {
                        await Promise.resolve();
                        for (const pt of progressTexts) {
                            emitRuntimeEvent('ai-assistant-progress', { request_id: req.request_id || '', text: pt });
                        }
                        return { text: 'done', error: '', fields: null, actions: null, request_id: req.request_id || '' };
                    });

                    await act(async () => {
                        await result.current.sendMessage(userText);
                    });

                    const msgs = result.current.messages;
                    const assistantMsg = msgs.find(m => m.role === 'assistant');

                    expect(assistantMsg).toBeDefined();
                    expect(assistantMsg!.content).toBe('done');
                    expect(result.current.progressMessages).toEqual([]);

                    unmount();
                },
            ),
            { numRuns: 100 },
        );
    }, 10000);
});

describe('mergeReasoningText', () => {
    it('keeps one copy when the final trail is the streamed rounds joined by blank lines', () => {
        const round = '我目前没有可用的图像生成工具，无法完成该请求。\n\n我将尝试通过 discover_tool 寻找可用的图像生成工具。';
        const later = '已确认本轮工具列表确实不含图像生成能力。准备向用户说明当前无法生成图片。';
        const streamed = `${round}${later}`;
        const final = `${round}\n\n${later}`;
        expect(mergeReasoningText(streamed, final)).toBe(final);
        expect(mergeReasoningText(final, final)).toBe(final);
    });

    it('keeps streamed text that the final summary does not already contain', () => {
        const streamed = '先核对文件路径，再决定要不要改配置。这一步还没写进最终摘要，必须留在思考过程里。';
        const final = '先核对文件路径，再决定要不要改配置。';
        expect(mergeReasoningText(streamed, final)).toBe(streamed);
    });
});

// The progress list lives in an external store so a progress flush no longer
// re-renders the hook's owner. In production that owner is the App root: it
// carries 119 typed useState and renders the panel, the sidebar and the task
// list under it, so one progress flush used to re-render all of it four times
// a second while an agent was working.
describe('useAIAssistant progress store', () => {
    it('publishes progress to subscribers without re-rendering the owner', async () => {
        const seen: string[] = [];
        let renders = 0;

        const { result } = renderHook(() => {
            renders += 1;
            return useAIAssistant();
        });

        const store = result.current.progressStore;
        expect(store).toBeTruthy();

        const unsubscribe = store!.subscribe(() => {
            seen.push(store!.get().map(message => message.content).join('|'));
        });

        // Let the hook settle first: its init effects publish their own
        // state, and those renders are not what this test is about.
        await act(async () => { await Promise.resolve(); });
        await act(async () => { await new Promise<void>(resolve => setTimeout(resolve, 20)); });
        const rendersBefore = renders;
        await act(async () => {
            store!.set([{ id: 'p1', role: 'assistant', content: 'step one' } as any]);
        });

        // The subscriber saw the new value.
        expect(seen.length).toBeGreaterThan(0);
        expect(store!.get().map(message => message.content)).toEqual(['step one']);
        // The owner did not re-render for it: that is the whole point of the
        // store.
        expect(renders).toBe(rendersBefore);

        unsubscribe();
    });
});
