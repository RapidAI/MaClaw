import { localizeText, normalizeLang } from "../../i18n";
import { presetProviderDisplayName } from "../remote/presetProviderLabel";
import { stripLeadingEmojiCluster } from "./aiAssistantProgressUtils";
import { stripAssistantToolCallMarkers } from "./assistantToolCall";
import type { CodingAgentProcessKind } from "./CodingAgentProcessIcon";
import { codingAgentShellExplorationTarget, codingAgentShellSearchTarget } from "./CodingAgentProgressStatus";

/** Live activity shown on the reasoning-panel summary while a round is in flight. */
export type AssistantLiveActivityKind =
    | "thinking"
    | "preparing"
    | "syncing_context"
    | "analyzing"
    | "accessing_model"
    | "calling_tool"
    | "consulting_advisor"
    | "running_command"
    | "reading_file"
    | "writing_file"
    | "editing_file"
    | "listing_dir"
    | "searching_files"
    | "updating_todo"
    | "searching_content"
    | "checking_diff"
    | "exploring_source"
    | "searching_web"
    | "fetching_page"
    | "using_browser"
    | "running_skill"
    | "generating_pdf"
    | "accessing_memory"
    | "remote_exec"
    | "screenshot"
    | "tts"
    | "asr"
    | "opening"
    | "delegating"
    | "waiting_for_writer"
    | "verifying_ui";

const TOOL_KIND_BY_NAME: Record<string, AssistantLiveActivityKind> = {
    bash: "running_command",
    run_terminal: "running_command",
    shell: "running_command",
    powershell: "running_command",
    read_file: "reading_file",
    read_files: "reading_file",
    read_code: "reading_file",
    read: "reading_file",
    write_file: "writing_file",
    write: "writing_file",
    create_file: "writing_file",
    edit_file: "editing_file",
    edit_lines: "editing_file",
    edit: "editing_file",
    str_replace: "editing_file",
    apply_patch: "editing_file",
    list_directory: "listing_dir",
    list_dir: "listing_dir",
    search_files: "searching_files",
    search: "searching_files",
    glob: "searching_files",
    todo_write: "updating_todo",
    code_navigation: "exploring_source",
    git_diff: "checking_diff",
    ripgrep: "searching_content",
    code_search: "searching_content",
    grep_search: "searching_content",
    grep: "searching_content",
    web_search: "searching_web",
    web_fetch: "fetching_page",
    download_file: "fetching_page",
    open_page: "fetching_page",
    fetch_url: "fetching_page",
    fetch_page: "fetching_page",
    browse_page: "fetching_page",
    http_get: "fetching_page",
    browser: "using_browser",
    computer_click: "using_browser",
    computer_use: "using_browser",
    session_search: "searching_content",
    search_code: "searching_content",
    run_skill: "running_skill",
    manage_skill: "running_skill",
    generate_pdf: "generating_pdf",
    memory: "accessing_memory",
    ssh: "remote_exec",
    screenshot: "screenshot",
    tts: "tts",
    asr: "asr",
    open: "opening",
    delegate_task: "delegating",
    spawn_coding_agent: "delegating",
    consult_advisor: "consulting_advisor",
};

const ACTION_PHRASE_KIND: Array<[RegExp, AssistantLiveActivityKind]> = [
    [/访问模型|contact(?:ing)? (?:the )?model/i, "accessing_model"],
    [/执行命令|命令进度|run command|command progress/i, "running_command"],
    [/读取文件|read file/i, "reading_file"],
    [/写入文件|write file/i, "writing_file"],
    [/编辑文件|edit file/i, "editing_file"],
    [/列出目录|list directory/i, "listing_dir"],
    [/搜索文件|查找文件|(?:^|\s)查找(?:\s|$)|查找$|search files/i, "searching_files"],
    [/待办|update todos/i, "updating_todo"],
    [/探索源码|探索代码|explore source/i, "exploring_source"],
    [/检索内容|search content/i, "searching_content"],
    [/查看差异|查看差異|checking diff|check diff/i, "checking_diff"],
    [/搜索网络|web search/i, "searching_web"],
    [/访问网页|提取网页|open page|fetch(?:ing)? pages?/i, "fetching_page"],
    [/操作浏览器|using browser|^browser$/i, "using_browser"],
    [/执行技能|技能进度|run skill|skill progress/i, "running_skill"],
    [/生成\s*pdf|generate pdf/i, "generating_pdf"],
    [/访问记忆|access memory/i, "accessing_memory"],
    [/远程执行|远程操作|连接服务器|remote exec|remote operation|connect server/i, "remote_exec"],
    [/截取屏幕|^screenshot$/i, "screenshot"],
    [/生成语音|generate speech/i, "tts"],
    [/语音转写|transcribe audio/i, "asr"],
    [/委派任务|delegate task/i, "delegating"],
    [/^打开$|^open$/i, "opening"],
    [/调用工具|call tool|script progress|脚本进度|处理中|^working$/i, "calling_tool"],
];

const IM_TOOL_STATUS_PREFIX = /^(?:工具\s*[·•]\s*|Tool\s*[·•]\s*)(.+)$/i;
const CODING_EVENT_PREFIX = "Coding Agent Event:";
const RUNNING_TOOLS_LINE = /^(?:\u6b63\u5728\u6267\u884c\u5de5\u5177|running tools?)/i;
const RUNNING_SKILL_OR_SHELL_LINE = /^(?:\u6b63\u5728\u6267\u884c|\u6b63\u5728\u542f\u52a8|running|executing|starting|launching)\s+(?:skill\b|(?:shell|skill)\s*\/)/i;

const MODEL_ACTIVITY_KINDS: ReadonlySet<AssistantLiveActivityKind> = new Set(["accessing_model"]);
const TOOL_ACTIVITY_KINDS: ReadonlySet<AssistantLiveActivityKind> = new Set([
    "calling_tool",
    "consulting_advisor",
    "running_command",
    "reading_file",
    "writing_file",
    "editing_file",
    "listing_dir",
    "searching_files",
    "updating_todo",
    "searching_content",
    "checking_diff",
    "exploring_source",
    "searching_web",
    "fetching_page",
    "using_browser",
    "running_skill",
    "generating_pdf",
    "accessing_memory",
    "remote_exec",
    "screenshot",
    "tts",
    "asr",
    "opening",
    "delegating",
]);

export function assistantLiveActivityLabel(kind: AssistantLiveActivityKind, lang: string, toolName?: string): string {
    if (kind === "calling_tool") {
        const name = normalizeLiveToolName(toolName);
        if (name) {
            return localizeText(lang, `Calling ${name}`, `正在调用工具 ${name}`, `正在呼叫工具 ${name}`);
        }
    }
    switch (kind) {
        case "thinking":
            return localizeText(lang, "Thinking", "正在思考", "正在思考");
        case "preparing":
            return localizeText(lang, "Preparing", "正在准备", "正在準備");
        case "syncing_context":
            return localizeText(lang, "Syncing context", "正在同步上下文", "正在同步上下文");
        case "analyzing":
            return localizeText(lang, "Analyzing the task", "正在分析任务", "正在分析任務");
        case "accessing_model":
            return localizeText(lang, "Contacting the model", "正在访问模型", "正在訪問模型");
        case "running_command":
            return localizeText(lang, "Running command", "正在执行命令", "正在執行命令");
        case "reading_file":
            return localizeText(lang, "Reading files", "正在读取文件", "正在讀取檔案");
        case "writing_file":
            return localizeText(lang, "Writing files", "正在写入文件", "正在寫入檔案");
        case "editing_file":
            return localizeText(lang, "Editing files", "正在编辑文件", "正在編輯檔案");
        case "listing_dir":
            return localizeText(lang, "Finding files", "正在查找", "正在查找");
        case "searching_files":
            return localizeText(lang, "Finding files", "正在查找", "正在查找");
        case "updating_todo":
            return localizeText(lang, "Updating todos", "正在更新待办", "正在更新待辦");
        case "searching_content":
            return localizeText(lang, "Searching content", "正在检索内容", "正在檢索內容");
        case "checking_diff":
            return localizeText(lang, "Checking diff", "正在查看差异", "正在查看差異");
        case "exploring_source":
            return localizeText(lang, "Exploring source", "正在探索源码", "正在探索原始碼");
        case "searching_web":
            return localizeText(lang, "Searching the web", "正在搜索网络", "正在搜尋網路");
        case "fetching_page":
            return localizeText(lang, "Fetching pages", "正在提取网页", "正在擷取網頁");
        case "using_browser":
            return localizeText(lang, "Using browser", "正在操作浏览器", "正在操作瀏覽器");
        case "running_skill":
            return localizeText(lang, "Running skill", "正在执行技能", "正在執行技能");
        case "generating_pdf":
            return localizeText(lang, "Generating PDF", "正在生成 PDF", "正在產生 PDF");
        case "accessing_memory":
            return localizeText(lang, "Accessing memory", "正在访问记忆", "正在存取記憶");
        case "remote_exec":
            return localizeText(lang, "Remote operation", "正在远程操作", "正在遠端操作");
        case "screenshot":
            return localizeText(lang, "Capturing screen", "正在截取屏幕", "正在擷取螢幕");
        case "tts":
            return localizeText(lang, "Generating speech", "正在生成语音", "正在產生語音");
        case "asr":
            return localizeText(lang, "Transcribing audio", "正在语音转写", "正在語音轉寫");
        case "opening":
            return localizeText(lang, "Opening", "正在打开", "正在開啟");
        case "delegating":
            return localizeText(lang, "Delegating", "正在委派任务", "正在委派任務");
        case "waiting_for_writer":
            return localizeText(lang, "Waiting for the directory", "正在等待目录写入", "正在等待目錄寫入");
        case "verifying_ui":
            return localizeText(lang, "Verifying the interface", "正在验证界面", "正在驗證界面");
        case "consulting_advisor":
            return localizeText(lang, "Consulting advisor", "正在咨询顾问", "正在諮詢顧問");
        case "calling_tool":
        default:
            return localizeText(lang, "Calling tools", "正在调用工具", "正在呼叫工具");
    }
}

/**
 * The process icon a live activity wears on the aggregate line's prefix
 * fragment: the operation it names gets its own mark (正在访问模型→chip,
 * 正在提取网页→globe, 正在读取文件→document) instead of one look-alike mark.
 * Kinds the process set does not draw fall back to the generic tool wrench.
 */
export function assistantLiveActivityIconKind(kind: AssistantLiveActivityKind): CodingAgentProcessKind {
    switch (kind) {
        case "accessing_model": return "model";
        case "thinking":
        case "analyzing": return "brain";
        case "running_command":
        case "remote_exec": return "run";
        case "reading_file": return "read";
        case "writing_file":
        case "generating_pdf": return "write";
        case "editing_file":
        case "checking_diff": return "edit";
        case "listing_dir":
        case "searching_files": return "find";
        case "searching_content":
        case "searching_web": return "search";
        case "updating_todo": return "todo";
        case "exploring_source": return "explore";
        case "fetching_page":
        case "using_browser": return "web";
        case "delegating": return "agent";
        case "consulting_advisor": return "advisor";
        default: return "other";
    }
}

/**
 * The live activity a host-authored label names ("正在提取网页"). The phrase
 * table is the one that resolves streamed events, so a label the host wrote
 * and an event that streamed in resolve to the same kind — and the same icon.
 * A label that matches nothing returns null and the row keeps its generic mark.
 */
export function assistantLiveActivityKindForLabel(label: string): AssistantLiveActivityKind | null {
    const text = (label || "").trim();
    if (!text) return null;
    for (const [pattern, kind] of ACTION_PHRASE_KIND) {
        if (pattern.test(text)) return kind;
    }
    return null;
}

/** Plain-text object after the live action, e.g. "MaClaw官方 auto 模型" or "ssh 工具". */
export function assistantLiveActivityObject(
    kind: AssistantLiveActivityKind | null | undefined,
    lang: string,
    ctx?: {
        providerName?: string;
        modelId?: string;
        isHubService?: boolean;
        toolName?: string;
        /** File, command, glob, or symbol already carried by the in-flight event. */
        target?: string;
    },
): string {
    if (!kind) return "";
    if (kind === "consulting_advisor") {
        return String(ctx?.target || "").trim();
    }
    if (MODEL_ACTIVITY_KINDS.has(kind)) {
        return formatLiveModelObject(lang, ctx?.providerName, ctx?.modelId, ctx?.isHubService);
    }
    if (TOOL_ACTIVITY_KINDS.has(kind)) {
        // The event's own detail is the object. A kind allowlist used to drop
        // read/edit/command targets that the tool row already shows.
        const target = String(ctx?.target || "").trim();
        if (target) return target;
        const toolName = normalizeLiveToolName(ctx?.toolName);
        if (!toolName || isImpliedToolName(kind, toolName)) return "";
        // The generic title already includes the name ("正在调用工具 unknown_mcp").
        if (kind === "calling_tool") return "";
        return formatLiveToolObject(lang, toolName);
    }
    return "";
}

const IMPLIED_TOOL_NAMES: Partial<Record<AssistantLiveActivityKind, readonly string[]>> = {
    searching_web: ["web_search"],
    fetching_page: ["web_fetch"],
    reading_file: ["read_file", "read_files", "read_code", "read"],
    writing_file: ["write_file", "write", "create_file"],
    editing_file: ["edit_file", "edit_lines", "edit", "str_replace", "apply_patch"],
    listing_dir: ["list_directory", "list_dir"],
    searching_files: ["glob", "search_files", "search"],
    updating_todo: ["todo_write"],
    searching_content: ["code_search"],
    checking_diff: ["git_diff"],
    delegating: ["delegate_task", "spawn_coding_agent"],
    generating_pdf: ["generate_pdf"],
    accessing_memory: ["memory"],
    screenshot: ["screenshot"],
    tts: ["tts"],
    asr: ["asr"],
};

function isImpliedToolName(kind: AssistantLiveActivityKind, toolName: string): boolean {
    return (IMPLIED_TOOL_NAMES[kind] || []).includes(toolName.toLowerCase());
}

export type LiveModelProviderRef = {
    name?: string;
    model?: string;
    isHubService?: boolean;
};

/**
 * Model named beside "正在访问模型".
 * A task pin is the model this turn calls. The contact profile is only the
 * assignment that pin replaces, so naming the assignment shows the system
 * default while the request uses the pin.
 * Otherwise prefer the profile that will actually serve the turn. Do not
 * guess from another provider's catalog, and do not fall back to the first
 * provider's default model when the turn has no explicit model id — that
 * list is sorted by name, so an unrelated provider (for example 智谱编程)
 * would be shown while the request uses the assistant profile.
 */
export function resolveLiveModelTarget(input: {
    contactProviderName?: string;
    contactModelId?: string;
    contactIsHubService?: boolean;
    currentModel?: string;
    providers?: LiveModelProviderRef[];
    /** Set only when this task has its own pin. Empty when it follows 模型分配. */
    taskProviderName?: string;
    taskModelId?: string;
    taskIsHubService?: boolean;
}): { providerName: string; modelId: string; isHubService: boolean } {
    const taskModel = String(input.taskModelId || "").trim();
    const taskProvider = String(input.taskProviderName || "").trim();
    if (taskModel || taskProvider) {
        return {
            providerName: taskProvider,
            modelId: taskModel,
            isHubService: !!input.taskIsHubService,
        };
    }
    const contactModel = String(input.contactModelId || "").trim();
    const contactProvider = String(input.contactProviderName || "").trim();
    if (contactModel || contactProvider) {
        return {
            providerName: contactProvider,
            modelId: contactModel,
            isHubService: !!input.contactIsHubService,
        };
    }
    const modelId = String(input.currentModel || "").trim();
    if (!modelId) return { providerName: "", modelId: "", isHubService: false };
    const match = (input.providers || []).find((provider) => String(provider.model || "").trim() === modelId);
    return {
        providerName: String(match?.name || "").trim(),
        modelId,
        isHubService: !!match?.isHubService,
    };
}

/**
 * Resolve the per-task model pin passed to resolveLiveModelTarget.
 * For coding tasks, taskModelProviderName / taskModelCurrent hold the review
 * model while taskCoding holds the coding model that coding turns actually
 * call. Always prefer taskCoding on coding tasks (and never leak the review
 * pin into the coding turn's live status label).
 */
export function resolveTaskLiveModelPin(input: {
    known: boolean;
    taskFollows?: boolean;
    taskProviderName?: string;
    taskModelId?: string;
    taskIsHubService?: boolean;
    taskCoding?: {
        providerName?: string;
        model?: string;
        isHubService?: boolean;
    };
}): { taskProviderName?: string; taskModelId?: string; taskIsHubService?: boolean } {
    if (!input.known) return {};
    if (input.taskCoding) {
        const providerName = String(input.taskCoding.providerName || "").trim();
        const modelId = String(input.taskCoding.model || "").trim();
        if (!providerName && !modelId) return {};
        return {
            taskProviderName: providerName,
            taskModelId: modelId,
            taskIsHubService: !!input.taskCoding.isHubService,
        };
    }
    if (input.taskFollows !== false) return {};
    return {
        taskProviderName: input.taskProviderName,
        taskModelId: input.taskModelId,
        taskIsHubService: input.taskIsHubService,
    };
}

export type LiveModelTarget = { providerName: string; modelId: string; isHubService: boolean };

export type LatchedLiveModel = { held: LiveModelTarget | null; value: LiveModelTarget };

function liveModelNamesSomething(target: LiveModelTarget): boolean {
    return !!(target.providerName || target.modelId);
}

/**
 * Keep the model named for a turn that is already running.
 * A pin edited after the request left applies on the next send. The choice
 * for the open task may still be loading, so nothing is held until it is ready.
 * A blank reading is not held: the profile may still be loading, and holding
 * it would hide the model for the rest of the turn. A later provider record
 * may fill an empty name or the official-hub flag for that same model.
 * A different model stays on the one this turn already named.
 */
export function latchLiveModel(held: LiveModelTarget | null, active: boolean, ready: boolean, next: LiveModelTarget): LatchedLiveModel {
    if (!active) return { held: null, value: next };
    if (!ready) return held ? { held, value: held } : { held: null, value: next };
    if (!liveModelNamesSomething(next)) return held ? { held, value: held } : { held: null, value: next };
    if (!held) return { held: next, value: next };
    if (held.modelId !== next.modelId) return { held, value: held };
    const nameFilled = !held.providerName && !!next.providerName;
    const hubFilled = !held.isHubService && next.isHubService;
    if (!nameFilled && !hubFilled) return { held, value: held };
    const merged = {
        providerName: nameFilled ? next.providerName : held.providerName,
        modelId: held.modelId,
        isHubService: held.isHubService || next.isHubService,
    };
    return { held: merged, value: merged };
}

export function formatLiveModelObject(lang: string, providerName?: string, modelId?: string, isHubService?: boolean): string {
    const provider = isHubService
        ? localizeText(lang, "MaClaw Official", "MaClaw官方", "MaClaw官方")
        : presetProviderDisplayName(lang, providerName);
    const model = String(modelId || "").trim();
    const name = [provider, model].filter(Boolean).join(" ");
    if (!name) return "";
    // "${name} model" is not a catalog template. Once the provider name is
    // already Mongolian, the English word would mix the two languages.
    if (normalizeLang(lang) === "mn") return `${name} загвар`;
    // The en header already says "Contacting the model" — appending " model"
    // again reads like a word-for-word translation ("MaClaw official auto model").
    if (normalizeLang(lang) === "en") return name;
    return localizeText(lang, `${name} model`, `${name} 模型`, `${name} 模型`);
}

export function formatLiveToolObject(lang: string, toolName?: string): string {
    const name = normalizeLiveToolName(toolName);
    if (!name) return "";
    return localizeText(lang, name, `${name} 工具`, `${name} 工具`);
}

export function extractInFlightToolName(opts: {
    codingProgress?: { event?: string; detail?: string } | null;
    progressMessages?: Array<{ content?: string }>;
    reasoningText?: string;
    latestToolCall?: { name?: string; action?: string } | null;
}): string {
    const codingEvent = (opts.codingProgress?.event || "").trim().toLowerCase();
    if (codingEvent === "tool_started") {
        const fromCoding = normalizeLiveToolName(opts.codingProgress?.detail || "");
        if (fromCoding) return fromCoding;
    }
    // Only the latest progress line is current. Walking older named tools
    // would keep showing web_fetch after the turn had already moved on.
    const latest = latestProgressText(opts.progressMessages);
    const fromProgress = extractToolNameFromProgressText(latest);
    if (fromProgress) return fromProgress;
    if (isUnguidedWaitProgress(latest)) {
        const embedded = normalizeLiveToolName(opts.latestToolCall?.name);
        if (embedded) return embedded;
    }
    return extractToolNameFromProgressText(opts.reasoningText || "");
}

function assistantBodyBesidesToolCalls(content?: string): string {
    return stripAssistantToolCallMarkers(content || "").trim();
}

/** True when the tray has nothing newer than a generic "still working" line. */
function isUnguidedWaitProgress(text: string): boolean {
    const trimmed = (text || "").trim();
    if (!trimmed || trimmed === "__heartbeat__") return true;
    if (/^(?:\[|〔|【)\s*(?:进度|progress)\s*(?:\]|〕|】)/i.test(trimmed)) return true;
    return /仍在执行|正在处理中|已耗时/.test(trimmed);
}

function liveActivityFromEmbeddedToolCall(call?: { name?: string; action?: string } | null): AssistantLiveActivityKind | null {
    if (!call) return null;
    const name = (call.name || "").trim().toLowerCase();
    const bare = name.startsWith("ssh_") ? name.slice(4) : name;
    if (name && (TOOL_KIND_BY_NAME[name] || TOOL_KIND_BY_NAME[bare])) {
        return assistantLiveActivityFromToolName(name);
    }
    if (call.action) return liveActivityFromActionPhrase(call.action);
    if (name) return assistantLiveActivityFromToolName(name);
    return null;
}

function normalizeLiveToolName(name?: string): string {
    const raw = String(name || "").trim();
    if (!raw) return "";
    const token = raw.match(/^[a-zA-Z][a-zA-Z0-9_-]*$/)?.[0] || "";
    return token;
}

function extractToolNameFromProgressText(text: string): string {
    const trimmed = (text || "").trim();
    if (!trimmed) return "";
    const coding = parseCodingToolEvent(trimmed);
    if ((coding?.event || "").trim().toLowerCase() === "tool_started") {
        return normalizeLiveToolName(coding?.detail || "");
    }
    const lines = trimmed.split(/\r?\n/);
    const header = stripLeadingEmojiCluster(lines[0] || "").trim()
        .replace(/^\[Status\]\s*/i, "")
        .replace(/^\u2022\s*/, "");
    // A tool card's arguments are the following lines. Read the name from the
    // header so "ls -la" does not hide "bash".
    if (IM_TOOL_STATUS_PREFIX.test(header)) {
        const parenthetical = header.match(/\(([A-Za-z][A-Za-z0-9_-]*)\)\s*$/);
        if (parenthetical?.[1]) {
            const token = normalizeLiveToolName(parenthetical[1]);
            if (token) return token;
        }
        const prefixed = header.match(IM_TOOL_STATUS_PREFIX);
        if (prefixed?.[1]) {
            const token = normalizeLiveToolName(prefixed[1].trim());
            if (token) return token;
        }
        return "";
    }
    for (let i = lines.length - 1; i >= 0; i--) {
        const firstLine = stripLeadingEmojiCluster(lines[i] || "").trim()
            .replace(/^\[Status\]\s*/i, "")
            .replace(/^\u2022\s*/, "");
        if (!firstLine) continue;
        const isToolStatus = RUNNING_TOOLS_LINE.test(firstLine)
            || /正在调用工具|calling tools?/i.test(firstLine)
            || IM_TOOL_STATUS_PREFIX.test(firstLine);
        if (!isToolStatus) return "";
        const named = firstLine.match(/[:\uff1a]\s*([a-zA-Z][a-zA-Z0-9_-]*)/);
        if (named?.[1]) {
            const token = normalizeLiveToolName(named[1]);
            if (token) return token;
        }
        const parenthetical = firstLine.match(/\(([A-Za-z][A-Za-z0-9_-]*)\)\s*$/);
        if (parenthetical?.[1]) {
            const token = normalizeLiveToolName(parenthetical[1]);
            if (token) return token;
        }
        const prefixed = firstLine.match(IM_TOOL_STATUS_PREFIX);
        if (prefixed?.[1]) return normalizeLiveToolName(prefixed[1].trim());
        return "";
    }
    return "";
}

export function assistantLiveActivityFromToolName(name: string): AssistantLiveActivityKind {
    const raw = (name || "").trim().toLowerCase();
    if (!raw) return "calling_tool";
    const bare = raw.startsWith("ssh_") ? raw.slice(4) : raw;
    return TOOL_KIND_BY_NAME[bare] || TOOL_KIND_BY_NAME[raw] || "calling_tool";
}

export function resolveAssistantLiveActivity(opts: {
    streaming: boolean;
    busy: boolean;
    hasReasoning?: boolean;
    reasoningText?: string;
    progressMessages?: Array<{ content?: string }>;
    codingProgress?: { event?: string; phase?: string; detail?: string; command?: string; target?: string; model?: string; timestamp?: string; round?: number } | null;
    /** Latest call already written into the assistant transcript. */
    latestToolCall?: { name?: string; action?: string } | null;
    /**
     * The assistant bubble already has answer text. Thought tokens then belong
     * in the thought body; the live status is the model request, which has a
     * target. Reporting "thinking" here is discarded by the coding workbench
     * and replaced with the word Working.
     */
    answerStarted?: boolean;
    /**
     * Coding timeline only. False when the latest row is a tool, so an earlier
     * thought must not keep the status. Undefined when there is no timeline.
     */
    thoughtIsCurrent?: boolean;
}): AssistantLiveActivityKind | null {
    if (!opts.busy && !opts.streaming) return null;
    const codingEvent = (opts.codingProgress?.event || "").trim().toLowerCase();
    // An in-flight tool wins even if a few reasoning tokens are still flushing.
    if (codingEvent === "tool_started") {
        return liveActivityFromCodingEvent(codingEvent, opts.codingProgress?.detail || "", opts.codingProgress?.command, opts.codingProgress?.target, opts.codingProgress?.model);
    }
    // The directory writer gate is a turn phase. No model request has started,
    // so the header must not fall through to "contacting the model".
    if ((opts.codingProgress?.phase || "").trim().toLowerCase() === "waiting_writer") {
        return "waiting_for_writer";
    }
    if ((opts.codingProgress?.phase || "").trim().toLowerCase() === "verifying_ui") {
        return "verifying_ui";
    }
    const latestText = latestProgressText(opts.progressMessages);
    if (isInFlightToolProgressText(latestText)) {
        return parseLiveActivityFromProgressText(latestText) || "calling_tool";
    }
    // The transcript owns the call, so the tray may only have a generic wait.
    // Keep the specific action on the header until the next real progress line.
    if (!opts.streaming && isUnguidedWaitProgress(latestText)) {
        const embedded = liveActivityFromEmbeddedToolCall(opts.latestToolCall);
        if (embedded) return embedded;
    }
    // The tool row is done. The next model request is the status, unless the
    // timeline's current row is still the thought that should wear it.
    if (codingEvent === "tool_finished" && opts.streaming) {
        if (!opts.answerStarted && opts.thoughtIsCurrent !== false) return "thinking";
        return "accessing_model";
    }
    const fromStatus = liveActivityFromReasoningStatus(opts.reasoningText)
        || liveActivityFromStatusText(latestText);
    const hasModelThought = opts.hasReasoning || reasoningHasModelThought(opts.reasoningText);
    const toolRowIsCurrent = opts.thoughtIsCurrent === false;
    // Reasoning has closed or a tool row is latest. Earlier "分析任务 / 正在思考"
    // milestones are stale; keeping them hides the model request behind Working.
    const hideStaleGeneric = toolRowIsCurrent || !!opts.answerStarted;
    // Status-only milestones (environment / context / analyze) stay on the
    // header until the model actually writes thought tokens.
    if (opts.streaming && hasModelThought && !opts.answerStarted && !toolRowIsCurrent) return "thinking";
    if (fromStatus && !(hideStaleGeneric && isStaleCodingStatusKind(fromStatus))) return fromStatus;
    if (opts.streaming) return "accessing_model";
    const fromProgress = latestText ? parseLiveActivityFromProgressText(latestText) : null;
    if (fromProgress && !(hideStaleGeneric && isStaleCodingStatusKind(fromProgress))) return fromProgress;
    if (hideStaleGeneric) return "accessing_model";
    // After the model has already produced a thought trail, a silent busy
    // gap is the tool round — show that step on the thinking header.
    // Before any model prose, the round is still contacting the model.
    return hasModelThought ? "calling_tool" : "accessing_model";
}

/** Thought text that should drive the live header: chat reasoning plus coding-timeline thoughts. */
export function assistantLiveReasoningSource(msg: {
    role?: string;
    content?: string;
    reasoning?: string;
    codingTimeline?: Array<{ kind?: string; content?: string }>;
} | undefined): string {
    if (!msg || msg.role !== "assistant" || assistantBodyBesidesToolCalls(msg.content)) return "";
    const timelineThoughts = (msg.codingTimeline || [])
        .filter((item) => item.kind === "thinking")
        .map((item) => String(item.content || "").trim())
        .filter(Boolean);
    return [msg.reasoning || "", ...timelineThoughts].filter(Boolean).join("\n");
}

/**
 * Live-header view of the same message. Status lines stay in reasoningText.
 * Thought bodies are not copied on each token flush; hasReasoning only records
 * that one exists.
 */
export function codingLiveReasoningCue(msg: {
    role?: string;
    content?: string;
    reasoning?: string;
    codingTimeline?: Array<{ kind?: string; content?: string }>;
} | undefined): { reasoningText: string; hasReasoning: boolean; answerProse: boolean } {
    if (!msg || msg.role !== "assistant") {
        return { reasoningText: "", hasReasoning: false, answerProse: false };
    }
    // Real answer text, not a tool-call marker. The header then stops copying
    // this message on every later token.
    if (assistantBodyBesidesToolCalls(msg.content)) {
        return { reasoningText: "", hasReasoning: false, answerProse: true };
    }
    const reasoningText = String(msg.reasoning || "");
    const scanned = scanLiveReasoning(reasoningText);
    const timeline = msg.codingTimeline;
    if (!scanned.hasThought && timeline) {
        // The row being written is the last one. Stop there when it already
        // contains prose, instead of scanning every earlier thought.
        for (let i = timeline.length - 1; i >= 0; i--) {
            const item = timeline[i];
            if (item?.kind !== "thinking") continue;
            if (reasoningHasModelThought(item.content)) {
                scanned.hasThought = true;
                break;
            }
        }
    }
    return { reasoningText: scanned.statusText, hasReasoning: scanned.hasThought, answerProse: false };
}

/** Status lines before the first prose line, and whether prose exists. */
function scanLiveReasoning(reasoning: string): { statusText: string; hasThought: boolean } {
    let start = 0;
    let statusEnd = 0;
    while (start < reasoning.length) {
        let end = reasoning.indexOf("\n", start);
        if (end < 0) end = reasoning.length;
        let lineStart = start;
        let lineEnd = end;
        if (lineEnd > lineStart && reasoning.charCodeAt(lineEnd - 1) === 13) lineEnd -= 1;
        while (lineStart < lineEnd && (reasoning.charCodeAt(lineStart) === 32 || reasoning.charCodeAt(lineStart) === 9)) lineStart += 1;
        while (lineEnd > lineStart && (reasoning.charCodeAt(lineEnd - 1) === 32 || reasoning.charCodeAt(lineEnd - 1) === 9)) lineEnd -= 1;
        if (lineEnd > lineStart) {
            const bullet = reasoning.charCodeAt(lineStart) === 0x2022 && lineStart + 1 < lineEnd && reasoning.charCodeAt(lineStart + 1) === 32;
            const status = reasoning.startsWith("[Status]", lineStart);
            if (!bullet && !status) {
                return { statusText: reasoning.slice(0, statusEnd).trim(), hasThought: true };
            }
            statusEnd = end;
        }
        start = end + 1;
    }
    return { statusText: reasoning.slice(0, statusEnd).trim(), hasThought: false };
}

export function reasoningHasModelThought(reasoning?: string): boolean {
    if (!reasoning) return false;
    return scanLiveReasoning(reasoning).hasThought;
}

function liveActivityFromReasoningStatus(reasoning?: string): AssistantLiveActivityKind | null {
    if (!reasoning) return null;
    const lines = reasoning.split(/\r?\n/);
    for (let i = lines.length - 1; i >= 0; i--) {
        const text = lines[i].trim();
        if (!text) continue;
        if (text.startsWith("\u2022 ") || text.startsWith("[Status]")) {
            const kind = liveActivityFromStatusText(text);
            if (kind) return kind;
        }
    }
    return null;
}

function liveActivityFromStatusText(text: string): AssistantLiveActivityKind | null {
    const body = (text || "")
        .trim()
        .replace(/^\[Status\]\s*/i, "")
        .replace(/^\u2022\s*/, "")
        .trim();
    if (!body) return null;
    if (/正在执行工具|正在调用工具|running tools?/i.test(body)) return "calling_tool";
    if (/模型请求|等待响应|访问模型|准备模型请求|contacting the model|building the request/i.test(body)) return "accessing_model";
    if (/同步会话|同步.*上下文|conversation context/i.test(body)) return "syncing_context";
    if (/分析任务|analyzing the task/i.test(body)) return "analyzing";
    if (/准备执行|执行环境|已接收任务|task received|preparing the execution|environment is ready/i.test(body)) return "preparing";
    return null;
}

export function codingLiveAnswerStarted(msg: { reasoningLive?: boolean; content?: string } | undefined): boolean {
    if (!msg) return false;
    // Reasoning has closed, even if the first answer token has not landed yet.
    if (msg.reasoningLive === false) return true;
    // Thought tokens still own the status while reasoning is live.
    if (msg.reasoningLive === true) return false;
    // A tool-call marker is not answer text. Treating it as one swaps the
    // open thought for a model-request status before the answer exists.
    return !!assistantBodyBesidesToolCalls(msg.content);
}

/**
 * True when the coding bubble's thinking panel is showing the live title.
 * The label is passed only while this message owns the round. An empty
 * placeholder renders no bubble. Once the answer starts, only "正在调用工具"
 * stays on this panel. Named steps keep their trailing bar.
 */
export function codingBubbleHostsLiveTitle(
    msg: {
        codingTimeline?: readonly unknown[];
        reasoningLive?: boolean;
        content?: string;
    } | undefined,
    hasVisibleBody: boolean,
    ownsLive = true,
    liveKind?: AssistantLiveActivityKind | null,
): boolean {
    if (!ownsLive || !hasVisibleBody || !msg || (msg.codingTimeline?.length ?? 0) > 0) return false;
    // Named steps such as editing keep a trailing bar. Generic thinking folds.
    if (codingLiveAnswerStarted(msg) && liveKind !== "calling_tool" && liveKind !== "consulting_advisor") return false;
    return true;
}

/**
 * True when this assistant message is still the round being written.
 * A later user row continues the round only when it carries the same
 * requestId. Any other user row is the next turn. System notes are not turns.
 */
export function assistantMessageIsLiveRound(
    messages: ReadonlyArray<{ role?: string; requestId?: string }> | undefined,
    index: number,
): boolean {
    if (!messages || index < 0 || index >= messages.length) return false;
    if (messages[index]?.role !== "assistant") return false;
    let lastAssistant = -1;
    for (let i = messages.length - 1; i >= 0; i--) {
        if (messages[i]?.role === "assistant") {
            lastAssistant = i;
            break;
        }
    }
    if (index !== lastAssistant) return false;
    const roundId = (messages[index]?.requestId || "").trim();
    for (let i = index + 1; i < messages.length; i++) {
        const later = messages[i];
        if (later?.role !== "user") continue;
        const laterRound = (later.requestId || "").trim();
        if (!roundId || laterRound !== roundId) return false;
    }
    return true;
}

/** Last assistant owns the live header while that round is still in flight. Pass busy for a coding tool pause. */
export function assistantMessageOwnsLiveActivity(
    msg: { role?: string; content?: string } | undefined,
    streaming: boolean,
    isNewestMessage = true,
    busy = false,
): boolean {
    if (!msg || msg.role !== "assistant" || !isNewestMessage) return false;
    if (streaming || busy) return true;
    return !assistantBodyBesidesToolCalls(msg.content);
}

/** Ownership from the transcript: one round, one live-title host. */
export function assistantMessageOwnsLiveActivityAt(
    messages: ReadonlyArray<{ role?: string; content?: string; requestId?: string }> | undefined,
    index: number,
    streaming: boolean,
    busy = false,
): boolean {
    if (!assistantMessageIsLiveRound(messages, index)) return false;
    return assistantMessageOwnsLiveActivity(messages?.[index], streaming, true, busy);
}

/** Label kept on a coding thought. After the answer starts, only a generic tool call stays. */
export function codingShownLiveLabel(
    ownsLive: boolean,
    liveLabel: string | undefined,
    liveKind: AssistantLiveActivityKind | null | undefined,
    msg: { reasoningLive?: boolean; content?: string } | undefined,
): string | undefined {
    if (!ownsLive || !liveLabel) return undefined;
    if (codingLiveAnswerStarted(msg) && liveKind !== "calling_tool" && liveKind !== "consulting_advisor") return undefined;
    return liveLabel;
}

const CODING_THOUGHT_SEPARATOR_LINE = /^(?:[-*_]{1,3}|•|·)$/;
// Same tail rule as Go codingStepHeadingLine. A period or letter after the
// digits is prose ("### T3. The kernel"), not a step banner.
const CODING_THOUGHT_STEP_HEADING = /^###[ \t]*T\d+(?:$|[:： \t])/;

function codingThoughtLineIsChrome(line: string): boolean {
    return CODING_THOUGHT_SEPARATOR_LINE.test(line) || CODING_THOUGHT_STEP_HEADING.test(line) || line.startsWith("[系统续接]");
}

function codingThoughtFenceLine(line: string): boolean {
    return line.startsWith("```") || line.startsWith("~~~");
}

/**
 * Visit each line once. Stops when onLine returns false.
 * A hit on the first prose line does not split the rest of a long thought.
 */
function walkCodingThoughtLines(
    text: string,
    onLine: (raw: string, trimmed: string) => boolean | void,
): void {
    const n = text.length;
    let start = 0;
    for (let p = 0; p <= n; p++) {
        const atEnd = p === n;
        const code = atEnd ? 10 : text.charCodeAt(p);
        if (!atEnd && code !== 10 && code !== 13) continue;
        const raw = text.slice(start, p);
        if (!atEnd && code === 13 && p + 1 < n && text.charCodeAt(p + 1) === 10) p += 1;
        start = p + 1;
        if (atEnd && raw === "" && p !== 0) break;
        if (onLine(raw, raw.trim()) === false) return;
        if (atEnd) break;
    }
}

function classifyCodingThoughtLines(text: string): "empty" | "chrome" | "prose" {
    let lead = 0;
    while (lead < text.length && text.charCodeAt(lead) === 1) lead += 1;
    let sawChrome = false;
    let sawProse = false;
    walkCodingThoughtLines(lead === 0 ? text : text.slice(lead), (_raw, trimmed) => {
        if (!trimmed) return;
        if (codingThoughtLineIsChrome(trimmed)) {
            sawChrome = true;
            return;
        }
        sawProse = true;
        return false;
    });
    if (sawProse) return "prose";
    return sawChrome ? "chrome" : "empty";
}

/**
 * A stream delta that is only a finished markdown rule or a `### T<n>` banner.
 * The chunk must end on a newline. An unterminated "-" or "---" can still grow
 * into "-3" or "- item", so it is not chrome. Whitespace-only deltas are
 * paragraph breaks. Absent text is not chrome.
 */
export function codingThoughtDeltaIsChrome(text: string | undefined | null): boolean {
    if (!text) return false;
    const end = text.charCodeAt(text.length - 1);
    if (end !== 10 && end !== 13) return false;
    return classifyCodingThoughtLines(text) === "chrome";
}

/** True when a later rule line is still inside an unclosed ``` or ~~~ fence. */
export function codingThoughtHasOpenFence(text: string | undefined | null): boolean {
    if (!text) return false;
    let lead = 0;
    while (lead < text.length && text.charCodeAt(lead) === 1) lead += 1;
    const body = lead === 0 ? text : text.slice(lead);
    let fence = false;
    walkCodingThoughtLines(body, (_raw, trimmed) => {
        if (codingThoughtFenceLine(trimmed)) fence = !fence;
    });
    return fence;
}

/**
 * A coding thought with nothing to read: whitespace, a markdown rule (`-`, `---`),
 * or the runner step banner (`---\\n### T3: title`). Those were opening their own
 * 思考过程 row. Absent content is not blank — kind-only rows still count.
 */
export function codingThoughtTextIsBlank(text: string | undefined | null): boolean {
    if (text == null) return false;
    const kind = classifyCodingThoughtLines(text);
    return kind === "empty" || kind === "chrome";
}

/** Drop rule and step-banner lines outside fenced code. Prose on the other lines stays. */
export function stripCodingThoughtChrome(text: string): string {
    if (!text) return "";
    let lead = 0;
    while (lead < text.length && text.charCodeAt(lead) === 1) lead += 1;
    const body = lead === 0 ? text : text.slice(lead);
    let fence = false;
    let changed = false;
    walkCodingThoughtLines(body, (_raw, trimmed) => {
        if (codingThoughtFenceLine(trimmed)) {
            fence = !fence;
            return;
        }
        if (!fence && trimmed && codingThoughtLineIsChrome(trimmed)) {
            changed = true;
            return false;
        }
    });
    if (!changed) return body;
    fence = false;
    const kept: string[] = [];
    walkCodingThoughtLines(body, (raw, trimmed) => {
        if (codingThoughtFenceLine(trimmed)) {
            fence = !fence;
            kept.push(raw);
            return;
        }
        if (!fence && trimmed && codingThoughtLineIsChrome(trimmed)) return;
        kept.push(raw);
    });
    return kept.join("\n").replace(/^\n+|\n+$/g, "");
}

/** True when the latest visible coding timeline row is a thought. Undefined with no timeline. */
export function codingTimelineThoughtIsCurrent(
    timeline: Array<{ kind?: string; content?: string }> | undefined,
): boolean | undefined {
    if (!timeline?.length) return undefined;
    for (let index = timeline.length - 1; index >= 0; index--) {
        const item = timeline[index];
        if (item?.kind === "thinking" && codingThoughtTextIsBlank(item.content)) continue;
        return item?.kind === "thinking";
    }
    return false;
}

/**
 * Coding timeline: the live sheen belongs on the last thought while that
 * thought is still the last item. A generic tool call has no trail row, so
 * its title stays on the latest thought. Named steps such as edit keep a
 * trailing header instead of relabeling that thought.
 */
export function codingTimelineLiveThoughtIndex(
    timeline: Array<{ kind?: string; content?: string }> | undefined,
    ownsLive: boolean,
    liveKind?: AssistantLiveActivityKind | null,
): number {
    if (!ownsLive || !timeline?.length) return -1;
    const last = timeline.length - 1;
    if (timeline[last]?.kind === "thinking" && !codingThoughtTextIsBlank(timeline[last]?.content)) return last;
    // "正在调用工具" has no trail row of its own: the index keeps the last
    // thought as the timeline's live row so the panel treats the status as
    // owned here (no second standalone bar) — but the thought's TITLE stays
    // static 思考过程 (the trail gates the live title on actual thinking) and
    // the running status paints on the round's aggregate line instead.
    if (liveKind === "calling_tool" || liveKind === "consulting_advisor") return codingTimelineLastThoughtIndex(timeline);
    return -1;
}

/** Latest reasoning node in a coding turn, even when a tool row follows it. Blank thoughts are skipped. */
export function codingTimelineLastThoughtIndex(
    timeline: Array<{ kind?: string; content?: string }> | undefined,
): number {
    if (!timeline?.length) return -1;
    for (let index = timeline.length - 1; index >= 0; index--) {
        const item = timeline[index];
        if (item?.kind !== "thinking" || codingThoughtTextIsBlank(item.content)) continue;
        return index;
    }
    return -1;
}

/** Only thinking is already worn by the thought row. Prepare, sync, and analyze name the current operation. */
const GENERIC_CODING_LIVE_KINDS: ReadonlySet<AssistantLiveActivityKind> = new Set([
    "thinking",
]);

/** Milestones that are stale once a tool row is latest or the answer has started. */
const STALE_CODING_STATUS_KINDS: ReadonlySet<AssistantLiveActivityKind> = new Set([
    "thinking",
    "preparing",
    "syncing_context",
    "analyzing",
]);

/**
 * Kinds the thought row already displays.
 * Hiding a named operation is what leaves the hardcoded Working trail on screen.
 */
export function isGenericCodingLiveKind(kind?: AssistantLiveActivityKind | null): boolean {
    return !!kind && GENERIC_CODING_LIVE_KINDS.has(kind);
}

function isStaleCodingStatusKind(kind?: AssistantLiveActivityKind | null): boolean {
    return !!kind && STALE_CODING_STATUS_KINDS.has(kind);
}

/** Live header that is not already attached to a coding timeline thought. */
export function resolveStandaloneLiveActivityLabel(opts: {
    liveLabel?: string;
    liveKind?: AssistantLiveActivityKind | null;
    coding: boolean;
    lastAssistantOwnsLive: boolean;
    lastMessageRole?: string;
    timelineOwnsLiveThought?: boolean;
    /** Coding bubble is already rendering this same live title. */
    bubbleHostsLiveTitle?: boolean;
}): string | undefined {
    if (!opts.liveLabel) return undefined;
    if (opts.coding) {
        // Timeline thoughts and the plan card already cover generic thinking.
        // Require an explicit tool kind so a missing kind cannot resurrect the
        // extra "正在思考" bar between the transcript and the plan.
        if (!opts.liveKind || isGenericCodingLiveKind(opts.liveKind) || opts.timelineOwnsLiveThought) return undefined;
        if (opts.bubbleHostsLiveTitle) return undefined;
        return opts.liveLabel;
    }
    if (!opts.lastAssistantOwnsLive && opts.lastMessageRole !== "assistant") return opts.liveLabel;
    return undefined;
}

function latestProgressText(messages?: Array<{ content?: string }>): string {
    if (!messages?.length) return "";
    for (let i = messages.length - 1; i >= 0; i--) {
        const text = (messages[i]?.content || "").trim();
        if (text) return text;
    }
    return "";
}

/** True for an in-progress execution line, not a lingering IM tool-status card. */
export function isInFlightToolProgressText(text: string): boolean {
    const trimmed = (text || "").trim();
    if (!trimmed) return false;
    const coding = parseCodingToolEvent(trimmed);
    if ((coding?.event || "").trim().toLowerCase() === "tool_started") return true;
    const firstLine = stripLeadingEmojiCluster((trimmed.split(/\r?\n/)[0] || "")).trim();
    if (RUNNING_TOOLS_LINE.test(firstLine)) return true;
    return RUNNING_SKILL_OR_SHELL_LINE.test(firstLine);
}

export function parseLiveActivityFromProgressText(text: string): AssistantLiveActivityKind | null {
    const trimmed = (text || "").trim();
    if (!trimmed) return null;
    const coding = parseCodingToolEvent(trimmed);
    if (coding) return liveActivityFromCodingEvent(coding.event, coding.detail, coding.command, coding.target, coding.model);
    const firstLine = stripLeadingEmojiCluster((trimmed.split(/\r?\n/)[0] || "")).trim();
    const runningTools = parseRunningToolsLine(firstLine);
    if (runningTools) return runningTools;
    if (RUNNING_SKILL_OR_SHELL_LINE.test(firstLine)) {
        return /shell/i.test(firstLine) ? "running_command" : "running_skill";
    }
    const prefixed = firstLine.match(IM_TOOL_STATUS_PREFIX);
    if (!prefixed?.[1]) return null;
    return liveActivityFromIMHeader(prefixed[1].trim());
}

/** Known tool id in the card header. The localized verb is only the fallback. */
function knownLiveToolKind(name: string): AssistantLiveActivityKind | null {
    const raw = (name || "").trim().toLowerCase();
    if (!raw) return null;
    const bare = raw.startsWith("ssh_") ? raw.slice(4) : raw;
    return TOOL_KIND_BY_NAME[bare] || TOOL_KIND_BY_NAME[raw] || null;
}

function liveActivityFromIMHeader(headerBody: string): AssistantLiveActivityKind | null {
    const parenthetical = headerBody.match(/\(([A-Za-z][A-Za-z0-9_-]*)\)\s*$/);
    const named = parenthetical?.[1] ? knownLiveToolKind(parenthetical[1]) : null;
    if (named) return named;
    return liveActivityFromActionPhrase(headerBody);
}

function parseRunningToolsLine(firstLine: string): AssistantLiveActivityKind | null {
    if (!RUNNING_TOOLS_LINE.test(firstLine)) return null;
    const named = firstLine.match(/[:\uff1a]\s*([a-zA-Z][a-zA-Z0-9_-]*)/);
    return named?.[1] ? assistantLiveActivityFromToolName(named[1]) : "calling_tool";
}

function parseCodingToolEvent(text: string): { event: string; detail: string; command: string; target: string; model: string } | null {
    if (!text.startsWith(CODING_EVENT_PREFIX)) return null;
    try {
        const raw = JSON.parse(text.slice(CODING_EVENT_PREFIX.length).trim()) as Record<string, unknown>;
        if (raw?.agent !== "coding") return null;
        return {
            event: typeof raw.event === "string" ? raw.event : "",
            detail: typeof raw.detail === "string" ? raw.detail : "",
            command: typeof raw.command === "string" ? raw.command : "",
            target: typeof raw.target === "string" ? raw.target : "",
            model: typeof raw.model === "string" ? raw.model : "",
        };
    } catch {
        return null;
    }
}

function codingShellExploresSource(detail?: string, command?: string, target?: string): boolean {
    return !!codingAgentShellExplorationTarget({
        phase: "running",
        title: "",
        event: "tool_started",
        detail,
        command,
        target,
    });
}

function liveActivityFromCodingEvent(event: string, detail: string, command?: string, target?: string, model?: string): AssistantLiveActivityKind | null {
    const normalized = (event || "").trim().toLowerCase();
    if (normalized === "tool_started" && codingAgentShellSearchTarget({ phase: "running", title: "", event: "tool_started", detail, command, target })) return "searching_content";
    if (normalized === "tool_started" && codingShellExploresSource(detail, command, target)) return "exploring_source";
    if (normalized === "tool_started") {
        const kind = assistantLiveActivityFromToolName(detail);
        // Waiting state for the review-slot advisor only appears when a
        // distinct model is actually pending; a same-model short-circuit
        // (R5) has no model in the started event and shows no wait.
        if (kind === "consulting_advisor") return (model || "").trim() ? "consulting_advisor" : "calling_tool";
        return kind;
    }
    if (normalized === "tool_finished") return "thinking";
    return null;
}

function liveActivityFromActionPhrase(phrase: string): AssistantLiveActivityKind | null {
    const text = phrase.replace(/\s+/g, " ").trim();
    if (!text) return null;
    for (const [pattern, kind] of ACTION_PHRASE_KIND) {
        if (pattern.test(text)) return kind;
    }
    return "calling_tool";
}
