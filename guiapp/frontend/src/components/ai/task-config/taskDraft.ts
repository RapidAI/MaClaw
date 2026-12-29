/**
 * 新任务引导页配置条（TaskConfigBar）共享的草稿类型与纯函数。
 *
 * 语义对齐 docs/design/new-task-wizard-design-zh.md：
 * - expertId = null 表示「通用专家」（不指定领域专家，系统通用能力处理）
 * - workflowTemplateId = null 表示「无」（默认，不执行工作流）
 * - workflowTemplateId = WORKFLOW_AUTO（'auto'）表示「自动判断」（显式选择；
 *   发送后建任务但模板 id 为空，仍由语义拦截匹配工作流）
 * - workspace.kind = 'local' 且 localPath 为空 = 默认工作目录
 * - 专家 × 工作流互斥（§7）：工作流选择 ≠ 无（含「自动判断」）即锁定专家；
 *   指定专家则工作流回到「无」
 * - 专家 × 工作空间：云端/远程不可用并归约为本地；本地目录会写入任务并作为执行目录
 */

import { isLatexExpertId, LATEX_BLANK_TEMPLATE_ID } from "../../../utils/latexTemplates";
import { isPPTMakerExpert } from "../pptStyleChoice";
import { tailText } from "../../../i18n/mnTail"

/** 「自动判断」哨兵值：发送后由系统语义拦截匹配工作流。 */
export const WORKFLOW_AUTO = 'auto';

export type WorkspaceKind = 'local' | 'cloud' | 'remote' | 'git';

export interface GitWorkspaceTarget {
    service: 'github' | 'gitlab';
    origin: string;
    repo: string;
    ref?: string;
    dir?: string;
    commitPolicy?: 'manual' | 'auto_draft_pr' | 'auto_pr';
    destDir?: string;
    authorName?: string;
    authorEmail?: string;
    source?: 'account' | 'credential';
    credentialId?: string;
}

export interface RemoteTarget {
    host: string;
    port: number;
    user: string;
    password: string;
    workDir: string;
}

export interface WorkspaceTarget {
    kind: WorkspaceKind;
    /** 本地目录；空 / 未设置 = 默认工作目录 */
    localPath?: string;
    cloudWorkspaceId?: string;
    cloudName?: string;
    remote?: RemoteTarget;
    git?: GitWorkspaceTarget;
}

export type TaskType = 'chat' | 'coding';

/** 远控被控机器目标。设置后任务在对方电脑上创建并执行（remote_control create_task/send_message）。 */
export interface MachineTarget {
    /** 远控授权 grant id。 */
    grantId: string;
    /** 被控机器名（仅展示用）。 */
    machineName: string;
    /** 对方电脑上的工作目录；空/未设置 = 对方电脑默认工作目录。 */
    workDir?: string;
}

/** 新建任务的运行时段。立即为默认；定时才写入计划任务。 */
export interface RunWindow {
    mode: 'immediate' | 'scheduled';
    /** 本地时间，`YYYY-MM-DDTHH:mm`。立即模式下为空。 */
    startAt: string;
    /** 本地时间。空表示不设结束，任务完成即结束。 */
    endAt: string;
}

export function immediateRunWindow(): RunWindow {
    return { mode: 'immediate', startAt: '', endAt: '' };
}

export interface TaskDraft {
    name: string;
    taskType: TaskType;
    /**
     * The user opened the type menu and picked 会话 or 编程.
     * That create keeps the pick and does not read the command.
     * Absent on the default draft and on a seed.
     */
    taskTypeExplicit?: boolean;
    /** null = 通用专家（默认） */
    expertId: string | null;
    expertName: string | null;
    /** null = 无（默认，不执行工作流）；WORKFLOW_AUTO = 自动判断（语义拦截）；其余 = 模板 id */
    workflowTemplateId: string | null;
    workspace: WorkspaceTarget;
    workflowParams: Record<string, string>;
    /** LaTeX 论文模板。仅在专家为内置 LaTeX 专家时有效；blank / 空 = 空白模板。 */
    latexTemplateId: string | null;
    latexTemplateName: string | null;
    /** PPT 模板/风格。仅在专家为内置 PPT 制作专家时有效；null / 空 = 按用途自动推荐。 */
    pptTemplateId?: string | null;
    pptTemplateName?: string | null;
    /** 缺省视为立即执行。 */
    runWindow?: RunWindow;
    /** 任务执行位置：null/未设置 = 本机；否则在远控被控机器上创建并执行。 */
    machine?: MachineTarget | null;
    /**
     * 云端任务与本机任务共用这一份新建草稿，只是执行位置不同。
     * cloud 不写入 machine：远控会锁住专家/工作流/工作空间，云端不锁。
     * 缺省与 local 都是本机。
     */
    place?: 'local' | 'cloud';
    /**
     * 这个任务单独使用的服务商和模型。两者都空 = 跟随模型分配（会随分配变化）。
     * 只填一边不算指定。
     */
    llmProviderId?: string;
    llmModel?: string;
    /**
     * 编程任务单独的编码模型——任务的基底。两者都空 = 编码使用模型分配里的
     * 编码模型（审查未设时跟着编码走）。只填一边不算指定。会话任务不用这两项。
     */
    llmCodingProviderId?: string;
    llmCodingModel?: string;
}

/** 从模板库、工作流页、专家卡片或任务右键菜单带入新建任务页的预填。 */
export interface NewTaskWizardSeed {
    expertId?: string | null;
    expertName?: string | null;
    workflowTemplateId?: string | null;
    latexTemplateId?: string | null;
    latexTemplateName?: string | null;
    pptTemplateId?: string | null;
    pptTemplateName?: string | null;
    /** 任务类型：任务右键「新任务」沿用源任务的会话/编程类型。 */
    taskType?: TaskType;
    /** 工作空间：任务右键「新任务」沿用源任务的工作目录、云端或远程目标。 */
    workspace?: WorkspaceTarget;
    /** 横幅指定的执行位置。placeLocked 时不再跟随侧栏页签。 */
    place?: 'local' | 'cloud';
    placeLocked?: boolean;
    /** 预填到新建任务输入框的第一条消息。 */
    launchCommand?: string;
}

/** 种子是否携带任何需要写入草稿的配置。 */
export function hasWizardSeedContent(seed?: NewTaskWizardSeed | null): boolean {
    if (!seed) return false;
    return !!String(seed.expertId || '').trim()
        || !!String(seed.workflowTemplateId || '').trim()
        || !!seed.taskType
        || !!seed.workspace
        || seed.place === 'local'
        || seed.place === 'cloud'
        || !!seed.placeLocked
        || !!String(seed.launchCommand || '').trim();
}

export function defaultTaskDraft(): TaskDraft {
    return {
        name: '',
        taskType: 'chat',
        expertId: null,
        expertName: null,
        workflowTemplateId: null,
        workspace: { kind: 'local' },
        workflowParams: {},
        latexTemplateId: null,
        latexTemplateName: null,
        pptTemplateId: null,
        pptTemplateName: null,
        runWindow: immediateRunWindow(),
        machine: null,
        llmProviderId: '',
        llmModel: '',
        llmCodingProviderId: '',
        llmCodingModel: '',
    };
}

/** 两者都有值才是这个任务自己的模型。空的一边会把另一边也清掉。 */
export function withTaskModel(draft: TaskDraft, providerId: string, model: string): TaskDraft {
    const id = String(providerId || '').trim();
    const next = String(model || '').trim();
    if (!id || !next) return { ...draft, llmProviderId: '', llmModel: '' };
    return { ...draft, llmProviderId: id, llmModel: next };
}

export function taskModelPinned(draft: TaskDraft | null | undefined): boolean {
    return !!String(draft?.llmProviderId || '').trim() && !!String(draft?.llmModel || '').trim();
}

export function withTaskCodingModel(draft: TaskDraft, providerId: string, model: string): TaskDraft {
    const id = String(providerId || '').trim();
    const next = String(model || '').trim();
    if (!id || !next) return { ...draft, llmCodingProviderId: '', llmCodingModel: '' };
    return { ...draft, llmCodingProviderId: id, llmCodingModel: next };
}

export function taskCodingModelPinned(draft: TaskDraft | null | undefined): boolean {
    return !!String(draft?.llmCodingProviderId || '').trim() && !!String(draft?.llmCodingModel || '').trim();
}

/** 审查或编码任一被单独指定，都算这个任务改过模型。 */
export function taskAnyModelPinned(draft: TaskDraft | null | undefined): boolean {
    return taskModelPinned(draft) || (draft?.taskType === 'coding' && taskCodingModelPinned(draft));
}

export function withRunWindow(draft: TaskDraft, runWindow: RunWindow): TaskDraft {
    return { ...draft, runWindow };
}

export function isExpertSpecified(draft: TaskDraft): boolean {
    return !!draft.expertId;
}

/** 工作流是否做出了非「无」的选择（含「自动判断」）——chip 高亮用。 */
export function isWorkflowChosen(draft: TaskDraft): boolean {
    return draft.workflowTemplateId !== null;
}

/**
 * 未选工作流（= 无）时才允许指定专家（互斥，§7）。
 * 「自动判断」也算指定了工作流行为，同样锁定专家。
 */
export function canSpecifyExpert(draft: TaskDraft): boolean {
    return draft.workflowTemplateId === null;
}

/** 未指定专家时才允许选择工作流（含「自动判断」）（互斥，§7）。 */
export function canSpecifyWorkflow(draft: TaskDraft): boolean {
    return !isExpertSpecified(draft);
}

/** 专家还要再选一项参数（LaTeX 模板 / PPT 模板）。此时工作流条让位给该参数。 */
export function expertNeedsSetup(draft: TaskDraft): boolean {
    return isLatexExpertId(draft.expertId) || isPPTMakerExpert(draft.expertId);
}

/**
 * 全默认（零配置）= 旧行为：会话 / 通用专家 / 无工作流 / 本地默认目录。
 * 「自动判断」是显式选择，不算全默认——发送时经 CreateTaskUnified 建任务，
 * 但模板 id 仍映射为空（语义拦截不变，见 taskConfigSend）。
 */
export function isDraftDefault(draft: TaskDraft): boolean {
    return draft.taskType === 'chat'
        && !isExpertSpecified(draft)
        && !isWorkflowChosen(draft)
        && draft.workspace.kind === 'local'
        && !draft.workspace.localPath
        && !draft.machine
        && draft.place !== 'cloud'
        && !taskAnyModelPinned(draft);
}

/** 位置切到云端或回到本机。只改执行位置，专家、类型、工作流、工作空间保持原样。 */
export function withTaskPlace(draft: TaskDraft, place: 'local' | 'cloud'): TaskDraft {
    if (place === 'cloud') return { ...draft, place: 'cloud', machine: null };
    return { ...draft, place: 'local', machine: null };
}

/**
 * 选择任务执行位置：null = 本机；否则在远控被控机器上创建并执行。
 * 远控 create_task 不支持专家/工作流/云端与 SSH 工作空间/定时——全部归约为默认；
 * 工作目录仍可经 machine.workDir 指定（list_dirs 浏览对方电脑目录）。
 */
export function withMachine(draft: TaskDraft, machine: MachineTarget | null): TaskDraft {
    if (!machine || !machine.grantId) return { ...draft, machine: null, place: 'local' };
    const target = { ...machine };
    // Re-picking the same machine (位置弹层里再点一次) must not drop the
    // workDir already chosen for it; a different machine never inherits it.
    if (!target.workDir && draft.machine?.grantId === target.grantId) {
        target.workDir = draft.machine.workDir;
    }
    return {
        ...draft,
        place: 'local',
        machine: target,
        expertId: null,
        expertName: null,
        workflowTemplateId: null,
        workflowParams: {},
        latexTemplateId: null,
        latexTemplateName: null,
        pptTemplateId: null,
        pptTemplateName: null,
        workspace: { kind: 'local' },
        runWindow: immediateRunWindow(),
    };
}

/** 设置远控被控机器上的工作目录；空 = 对方电脑默认工作目录。无机器目标时是空操作。 */
export function withMachineWorkDir(draft: TaskDraft, workDir: string): TaskDraft {
    if (!draft.machine?.grantId) return draft;
    const dir = workDir.trim();
    return { ...draft, machine: { ...draft.machine, workDir: dir || undefined } };
}

/** 指定专家（id = null 表示回到通用专家）；指定专家把工作流回到「无」，
 * 且云端/远程工作空间归约为本地默认（专家任务不携带工作空间，§7）。 */
export function withExpert(draft: TaskDraft, id: string | null, name: string | null): TaskDraft {
    const latex = !!(id && isLatexExpertId(id));
    const keepLatexTemplate = latex && isLatexExpertId(draft.expertId);
    const ppt = !!(id && isPPTMakerExpert(id));
    const keepPPTTemplate = ppt && isPPTMakerExpert(draft.expertId);
    const next: TaskDraft = {
        ...draft,
        expertId: id,
        expertName: name,
        workflowTemplateId: null,
        workflowParams: id ? {} : draft.workflowParams,
        latexTemplateId: latex
            ? (keepLatexTemplate ? (draft.latexTemplateId || LATEX_BLANK_TEMPLATE_ID) : LATEX_BLANK_TEMPLATE_ID)
            : null,
        latexTemplateName: keepLatexTemplate ? (draft.latexTemplateName || null) : null,
        pptTemplateId: keepPPTTemplate ? (draft.pptTemplateId || null) : null,
        pptTemplateName: keepPPTTemplate ? (draft.pptTemplateName || null) : null,
    };
    if (id && next.workspace.kind !== 'local') {
        next.workspace = { kind: 'local' };
    }
    return next;
}

/** 选择 PPT 模板/风格。空 id 或 auto 归约为按用途自动推荐。 */
export function withPPTTemplate(draft: TaskDraft, id: string | null, name: string | null): TaskDraft {
    const templateId = String(id || "").trim();
    if (!templateId || templateId.toLowerCase() === "auto") {
        return {
            ...draft,
            pptTemplateId: null,
            pptTemplateName: null,
        };
    }
    return {
        ...draft,
        pptTemplateId: templateId,
        pptTemplateName: String(name || "").trim() || null,
    };
}

/** 选择 LaTeX 模板。空 id 归约为空白模板。 */
export function withLatexTemplate(draft: TaskDraft, id: string | null, name: string | null): TaskDraft {
    const templateId = String(id || "").trim() || LATEX_BLANK_TEMPLATE_ID;
    const blank = templateId === LATEX_BLANK_TEMPLATE_ID;
    return {
        ...draft,
        latexTemplateId: templateId,
        latexTemplateName: blank ? null : (String(name || "").trim() || null),
    };
}

/** 模板库 / 工作流 / 专家卡片 / 任务右键「新任务」点进来时的草稿。
 *  先落工作空间与任务类型，再应用专家/工作流：专家与工作流仍互斥，专家优先；
 *  指定专家时非本地工作空间按既有规则归约为本地。 */
export function draftFromWizardSeed(seed: NewTaskWizardSeed | null | undefined): TaskDraft {
    if (!seed) return defaultTaskDraft();
    let draft = defaultTaskDraft();
    if (seed.workspace) draft = withWorkspace(draft, seed.workspace);
    if (seed.taskType) draft = withTaskType(draft, seed.taskType);
    const expertId = String(seed.expertId || "").trim();
    const workflowId = String(seed.workflowTemplateId || "").trim();
    if (expertId) {
        draft = withExpert(draft, expertId, String(seed?.expertName || "").trim() || expertId);
        if (isLatexExpertId(expertId)) {
            draft = withLatexTemplate(draft, seed?.latexTemplateId || LATEX_BLANK_TEMPLATE_ID, seed?.latexTemplateName || null);
        } else if (isPPTMakerExpert(expertId)) {
            draft = withPPTTemplate(draft, seed?.pptTemplateId || null, seed?.pptTemplateName || null);
        }
        return draft;
    }
    if (workflowId) return withWorkflow(draft, workflowId);
    return draft;
}

/**
 * 当前 draft 下可用的工作空间位置（§7）：指定专家时专家任务不携带工作空间，
 * 仅本地可用；通用专家时三种位置皆可。
 */
export function workspaceKindsForExpert(draft: TaskDraft): WorkspaceKind[] {
    return isExpertSpecified(draft) ? ['local'] : ['local', 'cloud', 'remote'];
}

/**
 * 指定工作流（id = null 表示「无」；WORKFLOW_AUTO 表示「自动判断」）。
 * 任何 ≠ 无 的选择都会强制专家回到「通用专家」并清空参数槽
 * （参数由父级在参数弹窗中重新回填）。
 */
export function withWorkflow(draft: TaskDraft, id: string | null): TaskDraft {
    if (id === null) {
        return {
            ...draft,
            workflowTemplateId: null,
            workflowParams: {},
        };
    }
    return {
        ...draft,
        workflowTemplateId: id,
        workflowParams: {},
        expertId: null,
        expertName: null,
        latexTemplateId: null,
        latexTemplateName: null,
        pptTemplateId: null,
        pptTemplateName: null,
    };
}

export function withWorkspace(draft: TaskDraft, workspace: WorkspaceTarget): TaskDraft {
    return { ...draft, workspace };
}

/**
 * Identity of a local directory. Slashes, case, and one trailing separator
 * compare equal, so D:/Work\ is the same directory as D:\work.
 * A drive root folds to `c:`. A slash-only value folds to `\`.
 */
export function localPathKey(value: string): string {
    const folded = value.trim().toLowerCase().replace(/[\\/]+/g, "\\");
    return folded.length > 1 && folded.endsWith("\\") ? folded.slice(0, -1) : folded;
}

/** 本地目录；path 为空 = 默认工作目录。 */
export function withLocalWorkspace(draft: TaskDraft, path: string): TaskDraft {
    return withWorkspace(draft, { kind: 'local', localPath: path.trim() || undefined });
}

export function withCloudWorkspace(draft: TaskDraft, id: string, name: string): TaskDraft {
    return withWorkspace(draft, { kind: 'cloud', cloudWorkspaceId: id, cloudName: name });
}

export function withRemoteWorkspace(draft: TaskDraft, remote: RemoteTarget): TaskDraft {
    return withWorkspace(draft, { kind: 'remote', remote });
}

export function withGitWorkspace(draft: TaskDraft, git: GitWorkspaceTarget): TaskDraft {
    return withWorkspace(draft, { kind: 'git', git });
}

/** 切换任务类型；编程类型下云端工作区退回本地默认，会话类型下 GitHub/GitLab 退回本地默认。 */
export function withTaskType(draft: TaskDraft, taskType: TaskType): TaskDraft {
    return normalizeDraftForTaskType({ ...draft, taskType });
}

/**
 * The type menu is the only way to mark a pick as the user's.
 * Later chip edits keep the flag. A replacement draft does not.
 */
export function withUserChosenTaskType(draft: TaskDraft, taskType: TaskType): TaskDraft {
    return { ...withTaskType(draft, taskType), taskTypeExplicit: true };
}

/** 编程类型下云端工作区不可用；会话类型下 GitHub/GitLab 不可用。 */
export function normalizeDraftForTaskType(draft: TaskDraft): TaskDraft {
    if (draft.taskType === 'coding' && draft.workspace.kind === 'cloud') {
        return withWorkspace(draft, { kind: 'local' });
    }
    if (draft.taskType === 'chat' && draft.workspace.kind === 'git') {
        return withWorkspace(draft, { kind: 'local' });
    }
    return draft;
}

/** 编程 + 本地且未选目录（空白路径也算未选）→ 需要用户补目录（chip 高亮「请选择目录」）。 */
export function needsLocalPath(draft: TaskDraft): boolean {
    // 云端位置用实例自己的工作目录，不要求再选一个本机目录。
    if (draft.place === 'cloud') return false;
    return draft.taskType === 'coding'
        && draft.workspace.kind === 'local'
        && !(draft.workspace.localPath || '').trim();
}

/**
 * 创建/定时编程任务前的目录硬校验：本地目录必须显式选择——不选会落到默认
 * home 目录。远控机器目标（draft.machine）可选 machine.workDir，不选则用
 * 对方电脑自己的默认工作目录，同样豁免。
 */
export function codingDirectoryRequired(draft: TaskDraft): boolean {
    return needsLocalPath(draft) && !draft.machine?.grantId;
}

/** 工作空间 chip 上显示的摘要值。 */
export function workspaceSummaryLabel(draft: TaskDraft, isZh: boolean | string = true): string {
    const ws = draft.workspace;
    if (ws.kind === 'git') {
        const repo = ws.git?.repo || '';
        const ref = ws.git?.ref ? `@${ws.git.ref}` : '';
        return repo ? `${repo}${ref}` : 'GitHub / GitLab';
    }
    if (ws.kind === 'local') {
        if (ws.localPath) return ws.localPath;
        return needsLocalPath(draft)
            ? (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), 'Select directory', '请选择目录'))
            : (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), 'Default', '默认'));
    }
    if (ws.kind === 'cloud') return ws.cloudName || (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), 'Cloud workspace', '云端工作区'));
    return ws.remote?.host || (tailText((typeof isZh === "string" ? isZh : (isZh ? "zh-Hans" : "en")), 'Remote server', '远程服务器'));
}
