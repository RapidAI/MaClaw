/**
 * The two interfaces the useAIAssistant hook fills in.
 *
 * They were split out of aiAssistantPanelTypes.ts when that file grew past
 * the 300-line cap (check-main-ui-guards.mjs): the panel's own props stay
 * there, the hook's contract lives here. aiAssistantPanelTypes.ts re-exports
 * both, so every existing import keeps working.
 */
import type { AIAssistantInitStatus, CancelAIAssistantResult, ChatMessage, AIAssistantActionRouteOptions } from "./useAIAssistant";
import type { PromptHistoryAttachment } from "./promptHistory";
import type { AgentView } from "./agentViewTypes";

/**
 * State fields provided by useAIAssistant hook.
 * All fields are required — TypeScript will error if the hook omits any.
 * This eliminates the "forgot to wire a field" class of bugs.
 */
export interface AIAssistantPanelHookState {
    /**
     * Live transcript. The hook keeps it in an external store instead of
     * component state so a stream flush re-renders only the subscribing
     * panel, not the App root. `messages` stays for direct `state` props
     * (tests); production panels should read through the store.
     */
    messagesStore: import("./useAIAssistant").AssistantMessagesStore;
    messages?: ChatMessage[];
    /**
     * Live progress list, in its own external store for the same reason the
     * transcript is: a progress flush must re-render the subscribing panel
     * only, not the App root. `progressMessages` stays for direct `state`
     * props (tests); production panels should read through the store.
     */
    progressStore?: import("./useAIAssistant").AssistantProgressStore;
    progressMessages: ChatMessage[];
    sending: boolean;
    sendingSessionKey?: string;
    busySessionKeys?: string[];
    /**
     * Sessions running a backend-started round that is not the visible
     * transcript (goal and session-round continuations). Not this tab's work,
     * but their tasks are running and the sidebar must show them as such.
     */
    offscreenLiveSessionKeys?: string[];
    streaming: boolean;
    streamingSessionKey?: string;
    streamingSessionKeys?: string[];
    visualBusy: boolean;
    ready: boolean;
    initStatus: AIAssistantInitStatus;
    selectedFilePaths: string[];
    submittedPrompts: string[];
    /** Files attached to each submittedPrompts entry, same index order. */
    submittedPromptAttachments?: PromptHistoryAttachment[][];
    draftInputValue: string;
    /**
     * True when the owner wrote the draft itself. The composer's own echo
     * lags behind the text it owns and must not be read as an outside write.
     */
    draftInputExternal?: boolean;
    trialReflectEnabled: boolean;
    scrollToTopSeq: number;
    /** Increments on each outbound LLM request round in the active turn. */
    liveRoundSeq?: number;
    agentView: AgentView | null;
    chatTasks: import("./chatTaskModel").ChatTaskView[];
}

/**
 * Action callbacks provided by useAIAssistant hook.
 * All fields are required — TypeScript will error if the hook omits any.
 */
export interface AIAssistantPanelHookActions {
    browseFile: () => Promise<void>;
    clearSelectedFile: () => void;
    /** Replace the active session's picker files. Used to restore a covered composer. */
    setSelectedFilePaths?: (paths: string[]) => void;
    removeSelectedFile: (filePath: string) => void;
    sendMessage: (text: string, options?: Record<string, unknown>) => Promise<boolean>;
    sendBtwMessage: (query: string) => Promise<void>;
    sendMessageInBackground: (text: string) => Promise<void>;
    injectSupplementary: (text: string, sessionKey?: string) => Promise<boolean>;
    guideLaunchReference: (text: string, sessionKey?: string, launchId?: string) => Promise<boolean>;
    clearHistory: () => Promise<void>;
    recordSubmittedPrompt: (text: string, attachments?: PromptHistoryAttachment[]) => void;
    setDraftInputValue: (text: string) => void;
    /**
     * The composer's own publish. The owner mirrors it back, and that mirror
     * lags: the field must not follow it.
     *
     * A host that cannot provide this cannot tell "my own snapshot came
     * back" from "the draft changed behind my back", and the field then
     * follows the owner — the behaviour before the split.
     */
    publishDraftInputValue: (text: string) => void;
    executeAction: (command: string, routeOptions?: AIAssistantActionRouteOptions) => Promise<boolean | undefined | void>;
    refreshNews: () => void;
    /** Stop the open session's work. Pass a key to stop a round that paints this transcript under another session key. */
    cancelSession: (sessionKey?: string, forceBackend?: boolean) => Promise<CancelAIAssistantResult>;
    submitAgentView: (viewId: string | undefined, data: Record<string, unknown>) => void | Promise<void>;
    dismissAgentView: (viewId: string | undefined, data?: Record<string, unknown>, options?: { force?: boolean }) => void | Promise<void>;
    /** Mark a record_audio card inactive so the mic UI does not re-open. */
    deactivateRecordingSession: (messageId: string) => void;
    dispatchChatTask: (text: string, options?: { session_key?: string; project_path?: string }) => Promise<boolean>;
    resumeChatTask: (taskID: string, text?: string) => Promise<void>;
    cancelChatTask: (taskID: string) => Promise<void>;
    steerChatTask: (taskID: string, text: string) => Promise<void>;
    answerChatTask: (taskID: string, text: string) => Promise<void>;
    /** True when this session has no foreground turn and no pending task. */
    isSessionIdle: (sessionKey?: string) => boolean;
    /** Resolves when that session's foreground turn has finished. */
    waitForForegroundIdle: (sessionKey?: string) => Promise<void>;
    /** True when no task of this expert has a foreground turn. */
    isExpertSessionIdle?: (expertId: string) => boolean;
    /** Resolves when every live task of this expert has finished. */
    waitForExpertSessionIdle?: (expertId: string) => Promise<void>;
}

