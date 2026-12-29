/**
 * 新任务配置条（TaskConfigBar）发送拦截的纯逻辑：
 * draft → TaskCreateOptions 映射 + 创建/导航编排。
 *
 * 语义对齐 docs/design/new-task-wizard-design-zh.md §4/§6：
 * - 全默认 draft（isDraftDefault）绝不进入本路径，保持旧行为（硬要求）。
 * - 专家分支由后端 CreateExpertTask 处理，前端随后打开专家页签并把
 *   输入文本作为首条消息发送（后端契约：专家/工作流分支依赖首消息触发）。
 * - 其余分支打开新任务页签并 autoSend 首条消息；工作流 = 「无」时首条消息
 *   带 no_workflow_interception 跳过语义拦截，「自动判断」保持现状语义拦截。
 */
import { describeTaskTitle } from "../describeTaskTitle";
import { isPPTMakerExpert, withConfirmedPPTStyle } from "../pptStyleChoice";
import { isLatexExpertId, LATEX_BLANK_TEMPLATE_ID } from "../../../utils/latexTemplates";
import { codingDirectoryRequired, isDraftDefault, taskCodingModelPinned, taskModelPinned, WORKFLOW_AUTO, type GitWorkspaceTarget, type RemoteTarget, type TaskDraft } from "./taskDraft";
import { tailText } from "../../../i18n/mnTail"

/** 与 wailsjs main.TaskCreateOptions 字段对齐（普通对象，直接可序列化）。 */
export interface UnifiedTaskCreateOptions {
    name: string;
    mode: string;
    workingDir: string;
    remote?: RemoteTarget;
    cloudWorkspaceId: string;
    expertId: string;
    expertName: string;
    workflowTemplateId: string;
    params?: Record<string, string>;
    /** Scheduled LaTeX paper: do not cancel the shared expert turn while allocating the directory. */
    keepExpertSession?: boolean;
    /** Set together. Omitted when this task follows 模型分配. */
    llmProviderId?: string;
    llmModel?: string;
    /** Programming task only. Omitted when coding follows 模型分配's coding model. */
    llmCodingProviderId?: string;
    llmCodingModel?: string;
}

/** 打开新任务页签并自动发送首条消息的导航载荷（EVENT_OPEN_TASK_LAUNCH）。 */
export interface TaskLaunchNavigation {
    projectPath: string;
    taskTitle: string;
    initialMessage: string;
    agentMode?: "coding_dev" | "remote_coding_dev";
    cloudWorkspaceId?: string;
    /** Extra chat: files live in this workspace, and the tab is not that conversation. */
    fileWorkspaceId?: string;
    remoteHost?: string;
    remoteSafety?: "diagnosis";
    /**
     * 远程环境武装失败（CreateTaskUnified 返回 warning）时为 true：打开页签
     * 后首条消息延迟到 SSH 重连成功再发（复用既有 remoteNeedsReconnect 链路）。
     */
    remoteNeedsReconnect?: boolean;
    /**
     * 创建后次级步骤（工作流启动/远程武装）失败的降级说明，展示在新页签内。
     */
    warning?: string;
    /**
     * 工作流 = 「无」：首条消息带 no_workflow_interception，跳过工作流
     * 语义拦截/启动（additive；不带该键的消息行为不变）。
     */
    noWorkflowInterception?: boolean;
    /** Persona for this task. It does not choose the session. */
    expertId?: string;
    /** Persona label. The task title is the instruction, not this name. */
    expertName?: string;
    expertIcon?: string;
    /** LaTeX source already written into this task's workspace. */
    latexRelativePath?: string;
}

/** 是否需要走 CreateTaskUnified 路径（false = 原路径一行不动）。 */
export function shouldCreateUnifiedTask(draft: TaskDraft): boolean {
    return !isDraftDefault(draft);
}

/**
 * draft → TaskCreateOptions（设计 §4 映射）：
 * 会话×本地→chat、会话×云端→cloud、编程×本地→coding_dev、
 * 本地/远程（含会话×远程，走远程 SSH 链路）→remote_coding_dev。
 *
 * 工作流维度：null（无）→ 空模板 id + 首条消息跳过语义拦截；
 * WORKFLOW_AUTO（自动判断）→ 空模板 id（现状语义拦截）；模板 id → 直传。
 */
/** Short rewritten description of the first instruction, not the raw command. */
export function shortTaskLaunchTitle(text: string): string {
    return describeTaskTitle(text);
}

/** Builtin plugin-author expert. Matches guiapp builtinPluginAuthorExpertID. */
export const PLUGIN_AUTHOR_EXPERT_ID = "builtin-plugin-author";

/** Default first message of a new plugin-author task. It is a template the
 * person completes in the composer, so it deliberately trails into spaces. */
export const PLUGIN_AUTHOR_DEFAULT_COMMAND = "开发一个MaClaw插件，功能是   ";

function pluginAuthorLocalCoding(opts: UnifiedTaskCreateOptions): boolean {
    return opts.expertId === PLUGIN_AUTHOR_EXPERT_ID && opts.mode !== "remote_coding_dev";
}

function launchAgentMode(opts: UnifiedTaskCreateOptions): TaskLaunchNavigation["agentMode"] | undefined {
    if (opts.mode === "remote_coding_dev") return "remote_coding_dev";
    if (opts.mode === "coding_dev" || pluginAuthorLocalCoding(opts)) return "coding_dev";
    return undefined;
}

export function draftToTaskCreateOptions(text: string, draft: TaskDraft): UnifiedTaskCreateOptions {
    const name = describeTaskTitle(text) || (text || "").trim();
    const workspace = draft.workspace;
    const workflowId = (draft.workflowTemplateId || "").trim();
    const base: UnifiedTaskCreateOptions = {
        name,
        mode: "chat",
        workingDir: "",
        cloudWorkspaceId: "",
        expertId: (draft.expertId || "").trim(),
        expertName: (draft.expertName || "").trim(),
        workflowTemplateId: workflowId === WORKFLOW_AUTO ? "" : workflowId,
    };
    if (taskModelPinned(draft)) {
        base.llmProviderId = String(draft.llmProviderId || "").trim();
        base.llmModel = String(draft.llmModel || "").trim();
    }
    if (draft.taskType === "coding" && taskCodingModelPinned(draft)) {
        base.llmCodingProviderId = String(draft.llmCodingProviderId || "").trim();
        base.llmCodingModel = String(draft.llmCodingModel || "").trim();
    }
    if (base.workflowTemplateId) {
        // v1：参数槽弹窗未接入，带空参数对象创建，缺槽位由后端 SubmitForm 兜底。
        base.params = { ...draft.workflowParams };
    }
    if (workspace.kind === "cloud") {
        return { ...base, mode: "cloud", cloudWorkspaceId: (workspace.cloudWorkspaceId || "").trim() };
    }
    if (workspace.kind === "remote" && workspace.remote) {
        return {
            ...base,
            mode: "remote_coding_dev",
            remote: {
                host: workspace.remote.host,
                port: workspace.remote.port,
                user: workspace.remote.user,
                password: workspace.remote.password,
                workDir: workspace.remote.workDir,
            },
        };
    }
    if (workspace.kind === "git") {
        return { ...base, mode: "coding_dev", workingDir: "" };
    }
    const localPath = (workspace.localPath || "").trim();
    if (draft.taskType === "coding") {
        return { ...base, mode: "coding_dev", workingDir: localPath };
    }
    return { ...base, mode: "chat", workingDir: localPath };
}

/** 成功后专家分支的导航参数。 */
export interface ExpertNavigation {
    id: string;
    name: string;
    description?: string;
    initialMessage: string;
    /** Set when a LaTeX document was already written, so the tab reopens that file. */
    latexDocument?: { relativePath: string };
    /**
     * Task directory allocated for this launch. The expert tab binds to it and
     * starts a conversation of its own; LaTeX also rolls the paper back with it
     * if the tab never opens.
     */
    projectPath?: string;
}

export interface LatexDocumentPrep {
    relativePath: string;
    initialMessage: string;
}

export interface TaskConfigSendBindings {
    /**
     * CreateTaskUnified 包装。硬失败 reject；次级步骤失败（工作流启动/远程
     * 武装）时 resolve {projectPath, warning}——任务已建、可打开、已降级。
     */
    createTaskUnified: (opts: UnifiedTaskCreateOptions) => Promise<{ projectPath: string; warning?: string; ownConversation?: boolean }>;
    /** coding_dev 本地任务的后端统一创建不预置环境，这里补一次武装（幂等）。 */
    ensureCodingArmed?: (projectPath: string) => Promise<unknown>;
    openTaskLaunch: (nav: TaskLaunchNavigation) => void;
    openExpert: (nav: ExpertNavigation) => void;
    /**
     * LaTeX expert: write the chosen template into the task workspace before
     * the expert tab opens. Absent in tests that do not exercise LaTeX.
     */
    materializeLatexDocument?: (args: {
        projectPath: string;
        templateId: string;
        templateName: string;
        userText: string;
    }) => Promise<LatexDocumentPrep | null>;
    /**
     * Drop a LaTeX paper that was recorded but never opened, and put the
     * shared expert transcript back on the previous paper.
     */
    abandonFreshLatexTask?: (projectPath: string) => Promise<unknown>;
    /**
     * 远控被控机器目标（draft.machine）：create_task 在对方电脑上建任务，
     * send_message 发首条指令。resolve {projectPath, warning?}——warning 表示
     * 任务已建但首条指令未发出。
     */
    createRemoteMachineTask?: (args: {
        grantId: string;
        name: string;
        mode: string;
        text: string;
        /** 对方电脑上的工作目录；空 = 对方电脑默认工作目录。 */
        workDir?: string;
    }) => Promise<{ projectPath: string; warning?: string }>;
    /** 打开对方电脑上刚创建的任务（展示远程会话）。 */
    openRemoteMachineTask?: (args: { grantId: string; projectPath: string }) => void;
    /**
     * 位置 = 云端：创建云端实例并在同一个助手里打开，首条消息发到该实例。
     * 不走本机 CreateTaskUnified，也不写 cloud_workspace_id。
     */
    createCloudAgentTask?: (args: {
        name: string;
        kind: 'session' | 'coding';
        text: string;
        /** 工作流模板 id + 首段参数（云端实例内运行同一套 v2 引擎）。 */
        workflowTemplateId?: string;
        workflowParams?: Record<string, string>;
        /** AI 专家 id — 由绑定侧解析出 persona 后随 cloud_create_task 下发。 */
        expertId?: string;
        /** 云端编程任务选择的 GitHub/GitLab 仓库（创建实例后调用 ConnectCloudAgentGit）。 */
        gitWorkspace?: GitWorkspaceTarget;
    }) => Promise<{ id?: string; warning?: string } | void>;
    /** 本地编程任务从 GitHub/GitLab 拉取代码到工作区（主仓库缓存 + git worktree）。 */
    prepareGitWorkspace?: (git: GitWorkspaceTarget) => Promise<{ workDir: string; warning?: string }>;
    /** 创建本地编程任务后记录仓库关联元数据（不含令牌）。 */
    connectTaskGit?: (projectPath: string, git: GitWorkspaceTarget) => Promise<unknown>;
}

export type TaskConfigSendResult =
    | { ok: true; warning?: string }
    | { ok: false; error: string };

function errorMessage(err: unknown): string {
    if (err instanceof Error) return err.message || String(err);
    return String(err || "");
}

async function abandonFreshLatexPaper(bindings: TaskConfigSendBindings, projectPath: string): Promise<void> {
    if (!bindings.abandonFreshLatexTask) return;
    try {
        await bindings.abandonFreshLatexTask(projectPath);
    } catch (err) {
        console.warn("[task-config] abandon unopened latex paper failed", err);
    }
}

/**
 * 非默认 draft 的完整发送流程：创建任务 → 打开页签 → 首条消息。
 * 成功 resolve { ok: true }；任何一步失败 resolve { ok: false, error }，
 * 由调用方决定是否展示错误并保留输入。
 *
 * force（新建任务向导页签）：即使 draft 全默认也创建任务——
 * TaskCreateOptions 只有 Name（+ chat 模式），创建后走 EVENT_OPEN_TASK_LAUNCH。
 */
export async function runTaskConfigSend(args: {
    text: string;
    draft: TaskDraft;
    bindings: TaskConfigSendBindings;
    isZh?: boolean;
    lang?: string;
    force?: boolean;
    /** First message on the new task. Defaults to `text`. Attachments stay out of the task title. */
    initialMessage?: string;
}): Promise<TaskConfigSendResult> {
    const { text, draft, bindings } = args;
    const isZh = args.isZh !== false;
    const lang = args.lang || (isZh ? "zh-Hans" : "en");
    const trimmed = (text || "").trim();
    const initialMessage = (args.initialMessage || "").trim() || trimmed;
    if (!trimmed) return { ok: false, error: tailText(lang, "Enter a task first", "请先输入任务内容") };
    // 编程任务必须显式选择本地工作目录（硬要求；远控机器目标豁免）。
    if (codingDirectoryRequired(draft)) {
        return {
            ok: false,
            error: tailText(
                lang,
                "Coding tasks need a working directory. Choose one under Workspace before creating.",
                "编程任务必须先选择工作目录：请点开「工作空间」选择目录后再创建",
            ),
        };
    }
    if (!shouldCreateUnifiedTask(draft) && args.force !== true) return { ok: true };
    const opts = draftToTaskCreateOptions(trimmed, draft);
    const pptTemplateId = isPPTMakerExpert(opts.expertId) ? String(draft.pptTemplateId || "").trim() : "";
    const pptTemplateLabel = pptTemplateId ? (String(draft.pptTemplateName || "").trim() || pptTemplateId) : "";
    const effectiveInitialMessage = pptTemplateId
        ? withConfirmedPPTStyle(initialMessage, { id: pptTemplateId, label: pptTemplateLabel })
        : initialMessage;
    // 云端位置与本机共用这一份草稿。类型决定会话/编程，正文是首条消息。
    // 远控机器优先：选了对方电脑就不再走云端。
    const machine = draft.machine || null;
    if (!machine?.grantId && draft.place === 'cloud') {
        if (!bindings.createCloudAgentTask) {
            return { ok: false, error: tailText(lang, 'Cloud runtime is unavailable', '云端运行时不可用') };
        }
        try {
            const created = await bindings.createCloudAgentTask({
                name: opts.name,
                kind: draft.taskType === 'coding' ? 'coding' : 'session',
                text: effectiveInitialMessage,
                workflowTemplateId: opts.workflowTemplateId,
                workflowParams: opts.params,
                expertId: opts.expertId,
                ...(draft.taskType === 'coding' && draft.workspace.kind === 'git' && draft.workspace.git
                    ? { gitWorkspace: draft.workspace.git }
                    : {}),
            });
            return { ok: true, ...(created?.warning ? { warning: created.warning } : {}) };
        } catch (err) {
            return { ok: false, error: errorMessage(err) || tailText(lang, 'Failed to create the cloud task', '云端任务没有创建') };
        }
    }
    // 远控被控机器目标：remote_control create_task 建任务 + send_message 发
    // 首条指令，随后打开对方电脑上的任务——不走本机 CreateTaskUnified。
    if (machine?.grantId) {
        if (!bindings.createRemoteMachineTask) {
            return { ok: false, error: tailText(lang, "Remote control is not ready", "远程控制尚未就绪") };
        }
        try {
            const created = await bindings.createRemoteMachineTask({
                grantId: machine.grantId,
                name: opts.name,
                mode: draft.taskType === "coding" ? "coding_dev" : "chat",
                text: initialMessage,
                workDir: (machine.workDir || "").trim() || undefined,
            });
            const remotePath = (created.projectPath || "").trim();
            if (!remotePath) {
                return { ok: false, error: tailText(lang, "Failed to create task on that computer", "未能在对方电脑上创建任务") };
            }
            bindings.openRemoteMachineTask?.({ grantId: machine.grantId, projectPath: remotePath });
            return { ok: true, ...(created.warning ? { warning: created.warning } : {}) };
        } catch (err) {
            return { ok: false, error: errorMessage(err) || tailText(lang, "Failed to create task on that computer", "未能在对方电脑上创建任务") };
        }
    }
    let projectPath = "";
    let warning = "";
    let ownConversation = false;
    const gitTarget = draft.taskType === "coding" && draft.workspace.kind === "git" ? draft.workspace.git : undefined;
    if (gitTarget) {
        if (!bindings.prepareGitWorkspace) {
            return { ok: false, error: tailText(lang, "Repository checkout is unavailable", "仓库拉取功能不可用") };
        }
        try {
            const checkedOut = await bindings.prepareGitWorkspace(gitTarget);
            const workDir = (checkedOut?.workDir || "").trim();
            if (!workDir) {
                return { ok: false, error: tailText(lang, "Repository checkout did not return a directory", "仓库拉取未返回工作目录") };
            }
            opts.workingDir = workDir;
            if (checkedOut?.warning) warning = checkedOut.warning.trim();
        } catch (err) {
            return { ok: false, error: errorMessage(err) || tailText(lang, "Failed to check out repository", "仓库拉取失败") };
        }
    }
    try {
        const created = await bindings.createTaskUnified(opts);
        projectPath = (created.projectPath || "").trim();
        warning = [warning, (created.warning || "").trim()].filter(Boolean).join(" ");
        ownConversation = created.ownConversation === true;
    } catch (err) {
        return { ok: false, error: errorMessage(err) || (tailText(lang, "Failed to create task", "创建任务失败")) };
    }
    if (!projectPath) {
        return { ok: false, error: tailText(lang, "Failed to create task: no task path returned", "创建任务失败：未返回任务路径") };
    }
    if (gitTarget && bindings.connectTaskGit) {
        try {
            await bindings.connectTaskGit(projectPath, gitTarget);
        } catch (err) {
            console.warn("[task-config] ConnectTaskGit failed", err);
        }
    }
    const agentMode = launchAgentMode(opts);
    if ((opts.mode === "coding_dev" || pluginAuthorLocalCoding(opts)) && bindings.ensureCodingArmed) {
        try {
            await bindings.ensureCodingArmed(projectPath);
        } catch (err) {
            // 武装失败不阻断：任务记录已创建，打开后由重连/准备链路兜底。
            console.warn("[task-config] EnsureCodingWorkbenchArmed failed", err);
        }
    }
    if (opts.expertId) {
        let expertMessage = effectiveInitialMessage;
        let latexDocument: ExpertNavigation["latexDocument"];
        if (isLatexExpertId(opts.expertId) && bindings.materializeLatexDocument) {
            let prepared: LatexDocumentPrep | null = null;
            try {
                prepared = await bindings.materializeLatexDocument({
                    projectPath,
                    templateId: (draft.latexTemplateId || "").trim() || LATEX_BLANK_TEMPLATE_ID,
                    templateName: (draft.latexTemplateName || "").trim(),
                    userText: initialMessage,
                });
            } catch (err) {
                await abandonFreshLatexPaper(bindings, projectPath);
                return { ok: false, error: errorMessage(err) || (tailText(lang, "The LaTeX document could not be created", "无法创建 LaTeX 文档")) };
            }
            if (!prepared?.relativePath) {
                await abandonFreshLatexPaper(bindings, projectPath);
                return { ok: false, error: tailText(lang, "The LaTeX document could not be created", "无法创建 LaTeX 文档") };
            }
            expertMessage = prepared.initialMessage || initialMessage;
            latexDocument = { relativePath: prepared.relativePath };
        }
        // The task record is the conversation. The expert is only who answers.
        // Opening the shared expert tab would put every task of that expert
        // in one transcript.
        bindings.openTaskLaunch({
            projectPath,
            taskTitle: shortTaskLaunchTitle(trimmed) || trimmed.split(/\r?\n/)[0].slice(0, 40),
            initialMessage: expertMessage,
            expertId: opts.expertId,
            expertName: opts.expertName || undefined,
            ...(agentMode ? { agentMode } : {}),
            ...(opts.mode === "cloud" && !ownConversation ? { cloudWorkspaceId: opts.cloudWorkspaceId } : {}),
            ...(opts.mode === "cloud" && ownConversation ? { fileWorkspaceId: opts.cloudWorkspaceId } : {}),
            ...(opts.remote ? { remoteHost: opts.remote.host } : {}),
            ...(opts.mode === "remote_coding_dev" && warning ? { remoteNeedsReconnect: true } : {}),
            ...(warning ? { warning } : {}),
            ...(draft.workflowTemplateId === null ? { noWorkflowInterception: true } : {}),
            ...(latexDocument ? { latexRelativePath: latexDocument.relativePath } : {}),
        });
    } else {
        bindings.openTaskLaunch({
            projectPath,
            // describeTaskTitle returns "" for raw commands it cannot rewrite;
            // fall back to the first line so the tab shows the instruction
            // instead of the project path until the backend's LLM title
            // (project-task:renamed) arrives.
            taskTitle: shortTaskLaunchTitle(trimmed) || trimmed.split(/\r?\n/)[0].slice(0, 40),
            initialMessage,
            ...(agentMode ? { agentMode } : {}),
            // Extra chat: the workspace id would reuse the existing conversation tab.
            // fileWorkspaceId still names the shared files so a later send can renew the lease.
            ...(opts.mode === "cloud" && !ownConversation ? { cloudWorkspaceId: opts.cloudWorkspaceId } : {}),
            ...(opts.mode === "cloud" && ownConversation ? { fileWorkspaceId: opts.cloudWorkspaceId } : {}),
            ...(opts.remote ? { remoteHost: opts.remote.host } : {}),
            // 远程武装失败：首条消息延迟到 SSH 重连成功再发。
            ...(opts.mode === "remote_coding_dev" && warning ? { remoteNeedsReconnect: true } : {}),
            ...(warning ? { warning } : {}),
            // 工作流 = 「无」时首条消息必须跳过语义拦截；「自动判断」与零配置
            // 行为一致（现状语义拦截），不带该键。
            ...(draft.workflowTemplateId === null ? { noWorkflowInterception: true } : {}),
        });
    }
    return { ok: true, ...(warning ? { warning } : {}) };
}
