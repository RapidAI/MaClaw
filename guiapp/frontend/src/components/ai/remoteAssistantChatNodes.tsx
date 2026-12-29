import { Fragment, useCallback, useMemo, useRef } from "react";
import { localizeText } from "../../i18n";
import { IconRocket } from "./WorkbenchIcons";
import { downloadRemoteWorkspace } from "./remoteWorkspaceDownload";
import {
    bindStreamingMarkdown,
    createIncrementalRenderState,
    streamingMarkdownUsesIncremental,
} from "./IncrementalMarkdownRenderer";
import { reasoningTrailMarkdownOptions, renderMessage } from "./aiAssistantMarkdown";
import { isTranscriptToolCallText } from "./assistantToolCall";
import { isCodingAgentProgressContent } from "./CodingAgentProgressStatus";
import { CodingAgentProcessTimeline } from "./CodingAgentProcessTimeline";
import { codingRoundGoalTexts, codingRoundThoughtGoalBlocked } from "./codingRoundGoal";
import { codingTimelineLiveThoughtIndex } from "./assistantLiveActivity";
import { remoteAssistantCanSend, remoteAssistantSend, remoteAssistantSending } from "../layout/remoteAssistantSession";
import type { RemoteAssistantSession } from "../layout/remoteAssistantSession";
import type { ChatMessage } from "./useAIAssistant";
import type { Theme } from "./aiAssistantPanelTheme";

/**
 * Everything the main panel paints for a mirrored remote/cloud session:
 * the transcript (ChatMessage projection), the per-message nodes (the
 * mirrored coding round paints the same interleaved process timeline a
 * local coding turn keeps on its bubble), the progress tray, the empty
 * states, and the cloud card-action wiring. Extracted from
 * AIAssistantPanel to keep that file under the UI guard cap.
 */
export function useRemoteAssistantChatNodes({ remoteChat, lang, theme: t }: {
    remoteChat: RemoteAssistantSession | null;
    lang: string;
    theme: Theme;
}): {
    remoteTranscript: ChatMessage[];
    remoteRenderedMessages: React.ReactNode[] | null;
    remoteRenderedProgress: React.ReactNode[] | null;
    remoteEmptyContent: React.ReactNode | undefined;
} {
    // A remote transcript file lives on the controlled machine. Opening one
    // asks that desktop for the bytes (fetch_file op), saves them into this
    // computer's Downloads folder, and returns the local path for the card.
    // Read the changing session/lang through refs so this callback keeps one
    // identity across stream emits; a new closure identity would defeat the
    // transcript/render caches for every settled row on every token batch.
    const remoteChatRef = useRef(remoteChat);
    remoteChatRef.current = remoteChat;
    const remoteLangRef = useRef(lang);
    remoteLangRef.current = lang;
    const remoteFileFetch = useCallback(async (filePath: string): Promise<string> => {
        const chat = remoteChatRef.current;
        if (!chat) return '';
        const langNow = remoteLangRef.current;
        const bindings = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
        const op = bindings?.['RemoteControlOp'] as ((...args: unknown[]) => Promise<unknown>) | undefined;
        const save = bindings?.['SaveRemoteControlFile'] as ((...args: unknown[]) => Promise<unknown>) | undefined;
        if (typeof op !== 'function' || typeof save !== 'function') {
            throw new Error(localizeText(langNow, 'Remote control is not ready', '远控尚未就绪'));
        }
        // Cloud artifacts live on the srv instance (no desktop project_path);
        // cloud_fetch_file serves only paths a recorded turn produced.
        const opName = chat.cloud ? 'cloud_fetch_file' : 'fetch_file';
        const request = chat.cloud
            ? JSON.stringify({ path: filePath })
            : JSON.stringify({ project_path: chat.projectPath, path: filePath });
        console.debug('[remote-artifact] fetch', { op: opName, path: filePath });
        const raw = String(await op(chat.grantId, opName, request) || '{}');
        let parsed: { name?: string; data_base64?: string; error?: string };
        try {
            parsed = JSON.parse(raw) as { name?: string; data_base64?: string; error?: string };
        } catch {
            throw new Error(localizeText(langNow, 'The remote file could not be read', '远端文件暂时无法读取'));
        }
        if (parsed.error) throw new Error(parsed.error);
        if (!parsed.data_base64) {
            throw new Error(localizeText(langNow, 'The remote file could not be read', '远端文件暂时无法读取'));
        }
        const saved = String(await save(parsed.name || 'remote-file', parsed.data_base64) || '');
        if (!saved) {
            throw new Error(localizeText(langNow, 'The file could not be saved', '文件保存失败'));
        }
        console.debug('[remote-artifact] saved', { op: opName, path: filePath, saved });
        return saved;
    }, []);
    // The card-head 导出 packs the whole cloud workspace into one .tar.gz —
    // the same srv call the task list's 打包下载 context entry runs. The
    // session's projectPath carries the instance id as "cloud-agent:<id>".
    const remoteWorkspaceDownload = useCallback((): Promise<string> => downloadRemoteWorkspace(remoteChatRef.current, remoteLangRef.current), []);
    // Incremental markdown state for the mirrored round's live row — the
    // same freeze-completed-paragraphs treatment a local streaming bubble
    // gets, so a cloud token batch does not re-parse the whole transcript.
    const remoteIncrementalStateRef = useRef({ messageId: '', state: createIncrementalRenderState() });
    const remoteReasoningIncrementalStateRef = useRef({ messageId: '', state: createIncrementalRenderState() });
    // Cloud ask/confirm card buttons send their command through the same
    // composer path a typed answer would take. Desktop-remote cards stay
    // display-only here (the controlled desktop owns its own session UI).
    const remoteExecuteAction = useCallback((command: string) => {
        if (!remoteChatRef.current?.cloud || !remoteAssistantCanSend() || remoteAssistantSending()) return;
        void remoteAssistantSend(command);
    }, []);
    // Projection cache: a streaming emit creates a new session object but the
    // historical message objects keep their identity. Reusing their ChatMessage
    // projections lets the render cache below skip every settled row's Markdown
    // parse instead of rebuilding the whole remote transcript per token batch.
    type RemoteTranscriptSourceCache = {
        sourceMessages: readonly unknown[];
        grantId: string;
        cloud: boolean;
        canSend: boolean;
        messages: ChatMessage[];
    };
    const remoteTranscriptCacheRef = useRef<{
        entries: WeakMap<object, { index: number; grantId: string; cloud: boolean; canSend: boolean; message: ChatMessage }>;
        source: RemoteTranscriptSourceCache | null;
    }>({ entries: new WeakMap(), source: null });
    const remoteTranscript = useMemo(() => {
        if (!remoteChat) return [];
        const cache = remoteTranscriptCacheRef.current;
        const prevSource = cache.source;
        if (
            prevSource
            && prevSource.grantId === remoteChat.grantId
            && prevSource.cloud === !!remoteChat.cloud
            && prevSource.canSend === !!remoteChat.canSend
            && prevSource.sourceMessages.length === remoteChat.messages.length
            && prevSource.sourceMessages.every((message, index) => message === remoteChat.messages[index])
        ) {
            return prevSource.messages;
        }
        const grantId = remoteChat.grantId;
        const cloud = !!remoteChat.cloud;
        const canSend = !!remoteChat.canSend;
        const messages = remoteChat.messages.map((message, index): ChatMessage => {
            const cached = cache.entries.get(message as object);
            if (cached && cached.index === index && cached.grantId === grantId && cached.cloud === cloud && cached.canSend === canSend) {
                return cached.message;
            }
            let role: ChatMessage["role"] = "assistant";
            if (message.role === "user" || message.role === "system" || message.role === "error") role = message.role;
            const localFilePaths = (message.localFilePaths || []).map(path => String(path || '').trim()).filter(Boolean);
            const projected: ChatMessage = {
                id: `remote-${grantId}-${index}`,
                role,
                content: message.content || '',
                reasoning: message.reasoning || '',
                localFilePaths: localFilePaths.length ? localFilePaths : undefined,
                remoteFileFetch: localFilePaths.length ? remoteFileFetch : undefined,
                // A grantless cloud session (grantId fell back to the item id)
                // cannot serve cloud_fetch_file — keep the manual fetch
                // button instead of painting an error on every artifact.
                remoteArtifactsAutoFetch: localFilePaths.length && cloud && canSend ? true : undefined,
                remoteWorkspaceDownload: localFilePaths.length && cloud ? remoteWorkspaceDownload : undefined,
                fields: message.fields,
                queued: message.queued || undefined,
                // A host task on the controlled machine (a deploy, an ops run)
                // is a task of its own: the round it opens must not inherit
                // the request that happened to be in progress.
                hostInitiated: message.hostInitiated ?? (message.hostTask ? true : undefined),
                hostAuthored: message.hostAuthored ? true : undefined,
                hostOpensOwnTask: message.hostOpensOwnTask ? true : undefined,
                // The controlled machine's row kind: it says the words are
                // the host's, so the row is never the round's goal.
                kind: message.kind as ChatMessage["kind"],
                toolCalls: message.toolCalls,
                codingTimeline: message.codingTimeline,
                thumbnailBase64: message.thumbnailBase64
                    ? (message.thumbnailMimeType && message.thumbnailMimeType !== 'image/png' && !message.thumbnailBase64.startsWith('data:image/')
                        ? `data:${message.thumbnailMimeType};base64,${message.thumbnailBase64}`
                        : message.thumbnailBase64)
                    : undefined,
                confirmation: message.confirmation ? { id: message.confirmation.id, summary: message.confirmation.summary || message.content || '' } : undefined,
                actions: message.actions?.map(action => ({ label: action.label, command: action.command, style: 'primary' as const })),
                timestamp: index + 1,
            };
            cache.entries.set(message as object, { index, grantId, cloud, canSend, message: projected });
            return projected;
        });
        cache.source = {
            sourceMessages: remoteChat.messages.slice(),
            grantId,
            cloud,
            canSend,
            messages,
        };
        return messages;
    }, [remoteChat, remoteFileFetch, remoteWorkspaceDownload]);
    // The goal row names the request the person typed for that round. The
    // same walk marks the rounds a host opened on its own: they show no
    // goal of their own, so a thought must not be promoted to one.
    const remoteGoalTexts = useMemo(() => codingRoundGoalTexts(remoteTranscript), [remoteTranscript]);
    const remoteThoughtGoalBlocked = useMemo(() => codingRoundThoughtGoalBlocked(remoteTranscript), [remoteTranscript]);
    // Settled mirrored rows keep their ChatMessage identity through the
    // projection cache above, so their rendered React node can be reused
    // across token batches instead of re-parsing Markdown for every older row.
    const remoteRenderConfigRef = useRef<{ lang: string; theme: Theme; action: typeof remoteExecuteAction } | null>(null);
    const remoteRenderCacheRef = useRef(new WeakMap<ChatMessage, { key: string; node: React.ReactNode }>());
    const remoteRenderedMessages = useMemo(() => {
        if (!remoteTranscript.length) return null;
        const prevConfig = remoteRenderConfigRef.current;
        if (!prevConfig || prevConfig.lang !== lang || prevConfig.theme !== t || prevConfig.action !== remoteExecuteAction) {
            remoteRenderConfigRef.current = { lang, theme: t, action: remoteExecuteAction };
            remoteRenderCacheRef.current = new WeakMap();
        }
        const renderCache = remoteRenderCacheRef.current;
        const last = remoteTranscript.length - 1;
        const live = remoteChat?.live;
        const rawMessages = remoteChat?.messages || [];
        return remoteTranscript.map((message, index) => {
            const rawMsg = rawMessages[index];
            const isLastAssistant = index === last && message.role === "assistant";
            // A queued user send or notice card can sit after the live assistant
            // row; key streaming off remoteLive so incremental markdown and the
            // live thinking panel stay smooth even while follow-ups are parked.
            const isLiveRow = rawMsg?.remoteLive === true || isLastAssistant;
            const streaming = isLiveRow && message.role === "assistant" && !!live && !live.responded;
            const liveThinking = streaming && (rawMsg?.liveThinking === true || live.parts.some(part => part.kind === "thinking" && !part.done));
            // Incremental markdown on the live row: completed paragraphs
            // freeze and only the tail re-parses, matching the local panel.
            const longStreamingContent = !!(streaming && message.content && streamingMarkdownUsesIncremental(message.content.length));
            const longStreamingReasoning = !!(streaming && message.reasoning && streamingMarkdownUsesIncremental(message.reasoning.length));
            const contentRenderer = longStreamingContent
                ? bindStreamingMarkdown(remoteIncrementalStateRef.current, message.id, t)
                : undefined;
            const reasoningRenderer = longStreamingReasoning
                ? bindStreamingMarkdown(remoteReasoningIncrementalStateRef.current, message.id, t, reasoningTrailMarkdownOptions)
                : undefined;
            if (isLiveRow && !streaming) {
                // Reset incremental state when streaming ends so the final
                // render is a clean full parse (100% correct).
                if (remoteIncrementalStateRef.current.messageId === message.id) {
                    remoteIncrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
                }
                if (remoteReasoningIncrementalStateRef.current.messageId === message.id) {
                    remoteReasoningIncrementalStateRef.current = { messageId: '', state: createIncrementalRenderState() };
                }
            }
            // Events of a turn that never replied sit on the user line.
            const codingTimeline = message.codingTimeline;
            const goalText = remoteGoalTexts.get(message.id);
            const goalAllowed = !remoteThoughtGoalBlocked.has(message.id);
            const cloudThinkingLabel = liveThinking
                ? (remoteChat?.cloud
                    ? localizeText(lang, "Thinking in the cloud…", "云端正在思考…", "雲端正在思考…")
                    : localizeText(lang, "Thinking on the other computer…", "对方正在思考…", "對方正在思考…"))
                : undefined;
            const rowKey = `${message.role}|${message.content.length}|${(message.reasoning || '').length}|${(message.thumbnailBase64 || '').length}|${isLastAssistant ? 1 : 0}|${streaming ? 1 : 0}|${liveThinking ? 1 : 0}|${codingTimeline?.length ? 1 : 0}|${goalText || ''}|${goalAllowed ? 1 : 0}|${cloudThinkingLabel || ''}|${remoteChat?.cloud ? 1 : 0}`;
            if (!streaming) {
                const cached = renderCache.get(message);
                if (cached && cached.key === rowKey) return cached.node;
            }
            let node: React.ReactNode;
            if (codingTimeline?.length) {
                // The mirrored coding round paints the same interleaved
                // thought/tool transcript a local coding turn keeps on its
                // bubble — live rows open, settled rows fold.
                const liveLabel = liveThinking
                    ? localizeText(lang, "Thinking", "正在思考", "正在思考")
                    : (streaming ? localizeText(lang, "Working", "处理中", "處理中") : undefined);
                const liveStatusPrefixKind: "think" | "agent" | null = liveThinking
                    ? "think"
                    : (streaming ? "agent" : null);
                const lastThinkingIndex = codingTimelineLiveThoughtIndex(codingTimeline, !!liveLabel, liveThinking ? "thinking" : null);
                const reply = renderMessage(
                    message,
                    remoteExecuteAction,
                    t,
                    isLastAssistant,
                    "",
                    lang,
                    streaming,
                    contentRenderer,
                    undefined,
                    true,
                    reasoningRenderer,
                    liveLabel,
                    undefined,
                    streaming,
                );
                node = (
                    <Fragment key={message.id}>
                        <CodingAgentProcessTimeline
                            items={codingTimeline}
                            theme={t}
                            lang={lang}
                            lastThinkingIndex={lastThinkingIndex}
                            liveLabel={liveLabel}
                            liveStatusPrefix={liveLabel}
                            liveStatusPrefixKind={liveStatusPrefixKind}
                            live={streaming}
                            goalText={goalText}
                            thoughtGoalAllowed={goalAllowed}
                        />
                        {reply}
                    </Fragment>
                );
            } else {
                node = (
                    <Fragment key={message.id}>
                        {renderMessage(
                            message,
                            remoteExecuteAction,
                            t,
                            isLastAssistant,
                            "",
                            lang,
                            streaming,
                            contentRenderer,
                            undefined,
                            false,
                            reasoningRenderer,
                            cloudThinkingLabel,
                            undefined,
                            streaming,
                            // The mirrored label says where the model thinks, not that
                            // it thinks — the block needs the fact, not the wording.
                            undefined,
                            liveThinking,
                        )}
                    </Fragment>
                );
            }
            if (!streaming) renderCache.set(message, { key: rowKey, node });
            return node;
        });
    }, [lang, remoteChat, remoteExecuteAction, remoteTranscript, remoteGoalTexts, remoteThoughtGoalBlocked, t]);
    const remoteProgressConfigRef = useRef<{ lang: string; theme: Theme } | null>(null);
    const remoteProgressCacheRef = useRef(new WeakMap<object, { key: string; node: React.ReactNode }>());
    const remoteRenderedProgress = useMemo(() => {
        // Styled tool-status rows live on the assistant bubble's toolCalls
        // timeline, and coding-event rows live on its process timeline —
        // rendering them here too doubled every call and leaked the raw
        // "Coding Agent Event:" JSON. Only plain non-coding lines stay.
        const parts = (remoteChat?.live?.parts || []).filter(part =>
            part.kind === "progress" && part.text
            && !isTranscriptToolCallText(part.text)
            && !isCodingAgentProgressContent(part.text));
        if (!remoteChat || parts.length === 0) return null;
        const prevConfig = remoteProgressConfigRef.current;
        if (!prevConfig || prevConfig.lang !== lang || prevConfig.theme !== t) {
            remoteProgressConfigRef.current = { lang, theme: t };
            remoteProgressCacheRef.current = new WeakMap();
        }
        const progressCache = remoteProgressCacheRef.current;
        return parts.map((part, index) => {
            const key = `${remoteChat.grantId}|${part.seq || index}|${index}|${part.text}`;
            const cached = progressCache.get(part as object);
            if (cached && cached.key === key) return cached.node;
            const node = (
                <Fragment key={`remote-progress-${remoteChat.grantId}-${part.seq || index}`}>
                    {renderMessage({
                        id: `remote-progress-${remoteChat.grantId}-${part.seq || index}`,
                        role: "progress",
                        content: part.text,
                        timestamp: index + 1,
                    }, () => undefined, t, false, "", lang, false)}
                </Fragment>
            );
            progressCache.set(part as object, { key, node });
            return node;
        });
    }, [lang, remoteChat, t]);
    const remoteEmptyContent = useMemo(() => {
        if (!remoteChat) return undefined;
        if (remoteChat.loading) {
            return (
                <div data-testid="remote-chat-loading" className="aap-remote-loading">
                    <div className="aap-wf-icon"><IconRocket size={28} color="currentColor" /></div>
                    <div className="aap-wf-title">{remoteChat.cloud
                        ? localizeText(lang, "Opening cloud task…", "正在打开云端任务…", "正在開啟雲端任務…")
                        : localizeText(lang, "Opening remote task…", "正在打开远端任务…", "正在開啟遠端任務…")}</div>
                    <div className="aap-wf-sub">{localizeText(lang, "Please wait...", "请稍候...", "請稍候...")}</div>
                </div>
            );
        }
        if (remoteChat.offline) {
            return (
                <span data-testid="remote-chat-offline" className="aap-remote-empty-hint">
                    {localizeText(lang, "That computer is offline. Its conversation stays here for viewing.", "对方离线。会话仍可查看，暂时不能发送。", "對方離線。會話仍可查看，暫時不能傳送。")}
                </span>
            );
        }
        if (!remoteChat.canSend) {
            return (
                <span data-testid="remote-chat-readonly" className="aap-remote-empty-hint">
                    {remoteChat.cloud
                        ? localizeText(lang, "View only. You cannot send messages to this cloud task.", "仅查看。不能向云端任务发送消息。", "唯讀。不能向雲端任務傳送訊息。")
                        : localizeText(lang, "View only. You cannot send messages to that computer.", "仅查看。不能向对方电脑发送消息。", "唯讀。不能向對方電腦傳送訊息。")}
                </span>
            );
        }
        // The live activity panel owns the bottom of an empty busy transcript;
        // an idle "connected" hint beside it reads as a contradiction.
        if (remoteChat.busy) return null;
        return (
            <span data-testid="remote-chat-idle" className="aap-remote-empty-hint">
                {remoteChat.cloud
                    ? localizeText(lang, "Connected. Messages sent here run on the cloud server.", "已连接云端任务，输入的消息会在云端服务器上执行。", "已連接雲端任務，輸入的訊息會在雲端伺服器上執行。")
                    : localizeText(lang, "Connected. Messages sent here run on that computer.", "已连接远端任务，输入的消息会在对方电脑上执行。", "已連接遠端任務，輸入的訊息會在對方電腦上執行。")}
            </span>
        );
    }, [lang, remoteChat, t]);
    return { remoteTranscript, remoteRenderedMessages, remoteRenderedProgress, remoteEmptyContent };
}
