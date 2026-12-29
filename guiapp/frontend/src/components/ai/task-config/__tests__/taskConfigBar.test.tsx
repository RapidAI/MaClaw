import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
    canSpecifyExpert,
    canSpecifyWorkflow,
    defaultTaskDraft,
    isDraftDefault,
    isExpertSpecified,
    isWorkflowChosen,
    needsLocalPath,
    normalizeDraftForTaskType,
    withCloudWorkspace,
    draftFromWizardSeed,
    expertNeedsSetup,
    hasWizardSeedContent,
    withExpert,
    withMachine,
    withMachineWorkDir,
    withLatexTemplate,
    withPPTTemplate,
    withLocalWorkspace,
    withRemoteWorkspace,
    withTaskPlace,
    withTaskType,
    withTaskCodingModel,
    withWorkflow,
    workspaceKindsForExpert,
    workspaceSummaryLabel,
    WORKFLOW_AUTO,
    type TaskDraft,
} from '../taskDraft';
import { TaskConfigBar, type ExpertOption, type RemoteMachineOption, type WorkflowOption } from '../TaskConfigBar';
import { publishCloudTaskPlace, resetCloudTaskPlaceForTests } from '../../../layout/taskPlace';
import { LATEX_BLANK_TEMPLATE_ID, LATEX_EXPERT_ID } from '../../../../utils/latexTemplates';
import { PPT_EXPERT_ID } from '../../pptStyleChoice';
import { nextDefaultCloudWorkspaceName } from '../WorkspacePickerPopover';
import { RemoteServerForm } from '../RemoteServerPopover';

const testRemoteSSHConnection = vi.fn();
vi.mock('../../../../../wailsjs/go/main/App', () => ({
    TestRemoteSSHConnection: (...args: unknown[]) => testRemoteSSHConnection(...args),
    FetchMaclawLLMProfileModels: vi.fn().mockResolvedValue([]),
}));

const theme = {
    bg: '#ffffff',
    text: '#1a2333',
    textMuted: '#8a94a6',
    fieldBg: '#f8fafd',
    fieldBorder: '#dde5f0',
    divider: '#eef1f6',
    btnColor: '#1769e8',
    sendBtnBg: '#1769e8',
    sendBtnColor: '#ffffff',
    errorText: '#ef4444',
} as any;

const experts: ExpertOption[] = [
    { id: 'exp-data', name: '数据分析专家', description: '经营分析 · 报表', icon: '📊' },
    { id: 'exp-writer', name: '科研写作专家', description: '论文 · 申报书' },
];

const workflows: WorkflowOption[] = [
    { id: 'wf-table', title: '数据表格整理', category: '数据表格', phaseCount: 4, requiresWorkingDir: true, hasParamSlots: true },
    { id: 'wf-board', title: '一页管理看板', category: '经营分析', phaseCount: 3, requiresWorkingDir: true, hasParamSlots: false },
];

function renderBar(draft: TaskDraft, onChange: (d: TaskDraft) => void, extra?: Partial<Parameters<typeof TaskConfigBar>[0]>) {
    return render(
        <TaskConfigBar
            draft={draft}
            onChange={onChange}
            experts={experts}
            workflows={workflows}
            theme={theme}
            lang="zh"
            {...extra}
        />,
    );
}

afterEach(() => {
    cleanup();
    testRemoteSSHConnection.mockReset();
    resetCloudTaskPlaceForTests();
});

// Stateful harness for round-trip UI flows (mock-onChange renderBar cannot
// feed the emitted draft back into the controlled component).
function openMoreSettings() {
    const more = screen.queryByTestId('task-config-more');
    if (more && more.getAttribute('aria-expanded') !== 'true') fireEvent.click(more);
}

function renderStatefulBar(initialDraft?: TaskDraft, extra?: Partial<Parameters<typeof TaskConfigBar>[0]>) {
    function Stateful() {
        const [draft, setDraft] = useState(initialDraft ?? defaultTaskDraft());
        return (
            <TaskConfigBar
                draft={draft}
                onChange={setDraft}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                {...extra}
            />
        );
    }
    return render(<Stateful />);
}

describe('taskDraft', () => {
    it('starts fully default (chat / no expert / no workflow / local default dir)', () => {
        const draft = defaultTaskDraft();
        expect(draft.taskType).toBe('chat');
        expect(draft.expertId).toBeNull();
        // 默认工作流 = 无（不执行工作流）
        expect(draft.workflowTemplateId).toBeNull();
        expect(draft.workspace).toEqual({ kind: 'local' });
        expect(isDraftDefault(draft)).toBe(true);
    });

    it('workflow "none" vs "auto": null = 无, WORKFLOW_AUTO = 自动判断', () => {
        // 「自动判断」仍是对工作流行为的选择（chip 高亮）
        expect(isWorkflowChosen(defaultTaskDraft())).toBe(false);
        expect(isWorkflowChosen(withWorkflow(defaultTaskDraft(), WORKFLOW_AUTO))).toBe(true);
        // 「自动判断」是显式选择 → 不再算全默认（发送时建任务，模板 id 仍为空、语义拦截不变）
        expect(isDraftDefault(withWorkflow(defaultTaskDraft(), WORKFLOW_AUTO))).toBe(false);
        expect(isDraftDefault(withWorkflow(defaultTaskDraft(), 'wf-table'))).toBe(false);
    });

    it('auto-detect counts as choosing a workflow and locks the expert (§7)', () => {
        // 未选工作流（= 无）才可指定专家
        expect(canSpecifyExpert(defaultTaskDraft())).toBe(true);
        // 选了「自动判断」也锁定专家
        const autoDraft = withWorkflow(defaultTaskDraft(), WORKFLOW_AUTO);
        expect(canSpecifyExpert(autoDraft)).toBe(false);
        // 指定专家把工作流回到「无」（不是「自动判断」）
        const expertDraft = withExpert(autoDraft, 'exp-data', '数据分析专家');
        expect(expertDraft.workflowTemplateId).toBeNull();
        expect(canSpecifyExpert(expertDraft)).toBe(true);
        expect(canSpecifyWorkflow(expertDraft)).toBe(false);
    });

    it('specifying an expert clears the workflow (mutual exclusion)', () => {
        let draft = withWorkflow(defaultTaskDraft(), 'wf-table');
        expect(draft.workflowTemplateId).toBe('wf-table');
        draft = withExpert(draft, 'exp-data', '数据分析专家');
        expect(isExpertSpecified(draft)).toBe(true);
        expect(draft.workflowTemplateId).toBeNull();
        expect(canSpecifyWorkflow(draft)).toBe(false);
    });

    it('specifying an expert reduces a cloud/remote workspace to local default (§7)', () => {
        const cloud = withExpert(withCloudWorkspace(defaultTaskDraft(), 'c1', '研发环境'), 'exp-data', '数据分析专家');
        expect(cloud.workspace).toEqual({ kind: 'local' });
        const remote = withExpert(
            withRemoteWorkspace(defaultTaskDraft(), { host: '192.168.1.10', port: 22, user: 'root', password: '', workDir: '/opt/app' }),
            'exp-data', '数据分析专家',
        );
        expect(remote.workspace).toEqual({ kind: 'local' });
        // 回到通用专家：workspace 保持本地默认，位置恢复完全可选
        const back = withExpert(cloud, null, null);
        expect(back.workspace).toEqual({ kind: 'local' });
        expect(workspaceKindsForExpert(back)).toEqual(['local', 'cloud', 'remote']);
    });

    it('workspaceKindsForExpert locks non-local kinds only while an expert is specified', () => {
        expect(workspaceKindsForExpert(defaultTaskDraft())).toEqual(['local', 'cloud', 'remote']);
        expect(workspaceKindsForExpert(withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家'))).toEqual(['local']);
    });

    it('specifying a workflow resets the expert to general (mutual exclusion)', () => {
        let draft = withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家');
        draft = withWorkflow(draft, 'wf-table');
        expect(draft.workflowTemplateId).toBe('wf-table');
        expect(draft.expertId).toBeNull();
        expect(draft.expertName).toBeNull();
        expect(canSpecifyExpert(draft)).toBe(false);
    });

    it('clears stale workflow params when the template changes or is reset', () => {
        let draft = withWorkflow(defaultTaskDraft(), 'wf-table');
        draft = { ...draft, workflowParams: { sheet: 'Q1' } };
        draft = withWorkflow(draft, 'wf-board');
        expect(draft.workflowParams).toEqual({});
        draft = { ...draft, workflowParams: { board: '1' } };
        draft = withWorkflow(draft, null);
        expect(draft.workflowParams).toEqual({});
        // 重新选回同一模板时也清空（参数需重新通过参数弹窗收集）
        draft = withWorkflow(draft, 'wf-board');
        draft = { ...draft, workflowParams: { board: '2' } };
        draft = withWorkflow(draft, 'wf-board');
        expect(draft.workflowParams).toEqual({});
    });

    it('coding tasks drop the cloud workspace and require a local path', () => {
        let draft = withCloudWorkspace(defaultTaskDraft(), 'cws-1', '研发环境');
        draft = normalizeDraftForTaskType({ ...draft, taskType: 'coding' });
        expect(draft.workspace.kind).toBe('local');
        expect(needsLocalPath(draft)).toBe(true);
        draft = withLocalWorkspace(draft, 'D:/work/app');
        expect(needsLocalPath(draft)).toBe(false);
        expect(isDraftDefault(draft)).toBe(false);
    });

    it('summarizes workspace labels for chips', () => {
        expect(workspaceSummaryLabel(defaultTaskDraft())).toBe('默认');
        const coding = { ...defaultTaskDraft(), taskType: 'coding' as const };
        expect(workspaceSummaryLabel(coding)).toBe('请选择目录');
        expect(workspaceSummaryLabel(withCloudWorkspace(defaultTaskDraft(), 'c1', '数据分析环境'))).toBe('数据分析环境');
        expect(workspaceSummaryLabel(withRemoteWorkspace(defaultTaskDraft(), { host: '192.168.1.10', port: 22, user: 'root', password: '', workDir: '/opt/app' }))).toBe('192.168.1.10');
    });

    it('defaults a LaTeX expert to the blank template and hides workflow setup', () => {
        const draft = withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家');
        expect(expertNeedsSetup(draft)).toBe(true);
        expect(draft.latexTemplateId).toBe(LATEX_BLANK_TEMPLATE_ID);
        expect(draft.workflowTemplateId).toBeNull();
        expect(expertNeedsSetup(withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家'))).toBe(false);
    });

    it('keeps a chosen LaTeX template when the same expert is reselected', () => {
        let draft = withLatexTemplate(withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家'), 'tpl-ieee', 'IEEE');
        draft = withExpert(draft, LATEX_EXPERT_ID, 'LaTeX 论文专家');
        expect(draft.latexTemplateId).toBe('tpl-ieee');
        expect(draft.latexTemplateName).toBe('IEEE');
        draft = withExpert(draft, 'exp-data', '数据分析专家');
        expect(draft.latexTemplateId).toBeNull();
    });

    it('seeds the new-task draft from a template, workflow, or expert', () => {
        const latex = draftFromWizardSeed({
            expertId: LATEX_EXPERT_ID,
            expertName: 'LaTeX 论文专家',
            latexTemplateId: 'tpl-ieee',
            latexTemplateName: 'IEEE',
        });
        expect(latex.expertId).toBe(LATEX_EXPERT_ID);
        expect(latex.latexTemplateId).toBe('tpl-ieee');
        expect(latex.workflowTemplateId).toBeNull();
        const workflow = draftFromWizardSeed({ workflowTemplateId: 'wf-table' });
        expect(workflow.workflowTemplateId).toBe('wf-table');
        expect(workflow.expertId).toBeNull();
        const blank = draftFromWizardSeed({ expertId: LATEX_EXPERT_ID, expertName: 'LaTeX' });
        expect(blank.latexTemplateId).toBe(LATEX_BLANK_TEMPLATE_ID);
    });

    it('seeds task type and workspace from a task row', () => {
        expect(hasWizardSeedContent({})).toBe(false);
        expect(hasWizardSeedContent({ taskType: 'coding' })).toBe(true);
        expect(hasWizardSeedContent({ workspace: { kind: 'local' } })).toBe(true);

        const coding = draftFromWizardSeed({
            taskType: 'coding',
            workspace: { kind: 'local', localPath: 'D:/work/app' },
        });
        expect(coding.taskType).toBe('coding');
        expect(coding.workspace).toEqual({ kind: 'local', localPath: 'D:/work/app' });
        expect(isDraftDefault(coding)).toBe(false);

        const cloud = draftFromWizardSeed({
            taskType: 'chat',
            workspace: { kind: 'cloud', cloudWorkspaceId: 'cws-1', cloudName: '研发环境' },
        });
        expect(cloud.workspace).toEqual({ kind: 'cloud', cloudWorkspaceId: 'cws-1', cloudName: '研发环境' });

        const remote = draftFromWizardSeed({
            taskType: 'coding',
            workspace: { kind: 'remote', remote: { host: '192.168.1.9', port: 22, user: 'root', password: '', workDir: '/srv/app' } },
        });
        expect(remote.taskType).toBe('coding');
        expect(remote.workspace.kind).toBe('remote');

        // 专家仍优先，并按既有规则把非本地工作空间归约为本地。
        const expert = draftFromWizardSeed({
            expertId: 'exp-data',
            expertName: '数据分析专家',
            workspace: { kind: 'remote', remote: { host: '192.168.1.9', port: 22, user: 'root', password: '', workDir: '/srv/app' } },
        });
        expect(expert.expertId).toBe('exp-data');
        expect(expert.workspace).toEqual({ kind: 'local' });

        // 编程 × 云端按既有规则退回本地默认目录。
        const cloudCoding = draftFromWizardSeed({
            taskType: 'coding',
            workspace: { kind: 'cloud', cloudWorkspaceId: 'cws-1' },
        });
        expect(cloudCoding.workspace.kind).toBe('local');
    });

    it('summarizes workspace labels in English for en lang', () => {
        expect(workspaceSummaryLabel(defaultTaskDraft(), false)).toBe('Default');
        const coding = { ...defaultTaskDraft(), taskType: 'coding' as const };
        expect(workspaceSummaryLabel(coding, false)).toBe('Select directory');
        expect(workspaceSummaryLabel(withCloudWorkspace(defaultTaskDraft(), 'c1', ''), false)).toBe('Cloud workspace');
        expect(workspaceSummaryLabel({ ...defaultTaskDraft(), workspace: { kind: 'remote' } }, false)).toBe('Remote server');
    });
});

describe('TaskConfigBar', () => {
    it('shows a single collapsed chip when the draft is all-default', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        const collapsed = screen.getByTestId('task-config-collapsed');
        expect(collapsed).toBeTruthy();
        expect(collapsed.textContent).toContain('默认');
        expect(collapsed.getAttribute('title')).toContain('无工作流');
        expect(screen.queryByTestId('task-config-chip-type')).toBeNull();
    });

    it('collapsed chip shows English copy for en lang', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { lang: 'en' });
        const collapsed = screen.getByTestId('task-config-collapsed');
        expect(collapsed.textContent).toContain('Default');
        expect(collapsed.getAttribute('title')).toContain('No workflow');
    });

    it('expands the everyday settings onto one row, and keeps model and run window behind More', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        const primary = screen.getByTestId('task-config-primary');
        expect(primary.className).toContain('mc-taskcfg-row');
        expect(primary.querySelector('[data-testid="task-config-chip-type"]')).toBeTruthy();
        expect(primary.querySelector('[data-testid="task-config-chip-expert"]')).toBeTruthy();
        expect(primary.querySelector('[data-testid="task-config-chip-workflow"]')).toBeTruthy();
        expect(primary.querySelector('[data-testid="task-config-chip-workspace"]')).toBeTruthy();
        expect(primary.querySelector('[data-testid="task-config-chip-model"]')).toBeNull();
        expect(primary.querySelector('[data-testid="task-config-chip-window"]')).toBeNull();
        expect(screen.queryByTestId('task-config-chip-window')).toBeNull();
        const more = screen.getByTestId('task-config-more');
        expect(more.textContent).toContain('更多');
        expect(more.querySelector('[data-icon="chevronsRight"]')).toBeTruthy();
        expect(primary.lastElementChild).toBe(more);
        fireEvent.click(more);
        const advanced = screen.getByTestId('task-config-advanced');
        expect(advanced.contains(screen.getByTestId('task-config-chip-window'))).toBe(true);
        expect(advanced.contains(screen.getByTestId('task-config-chip-model'))).toBe(true);
        expect(screen.getByTestId('task-config-chip-window').textContent).toContain('运行时段');
        expect(screen.getByTestId('task-config-chip-window').textContent).toContain('立即');
        expect(screen.getByTestId('task-config-more').textContent).toContain('收起');
        fireEvent.click(screen.getByTestId('task-config-more'));
        expect(screen.queryByTestId('task-config-advanced')).toBeNull();
        expect(screen.queryByTestId('task-config-chip-window')).toBeNull();
    });

    it('lets a new task stay immediate or pick a start and optional end', () => {
        renderStatefulBar(defaultTaskDraft(), { defaultExpanded: true });
        openMoreSettings();
        fireEvent.click(screen.getByTestId('task-config-chip-window'));
        fireEvent.click(screen.getByTestId('run-window-scheduled'));
        expect(screen.getByTestId('run-window-start')).toBeTruthy();
        expect(screen.getByTestId('run-window-end')).toBeTruthy();
        const start = screen.getByTestId('run-window-start') as HTMLInputElement;
        expect(start.style.colorScheme).toBe('light');
        expect(start.labels?.[0]?.textContent).toContain('开始');
        expect(screen.getByTestId('run-window-start-picker').closest('label')).toBeNull();
        const showPicker = vi.fn();
        start.showPicker = showPicker;
        const startPicker = screen.getByTestId('run-window-start-picker');
        expect(fireEvent.mouseDown(startPicker)).toBe(false);
        fireEvent.click(startPicker);
        expect(showPicker).toHaveBeenCalledTimes(1);
        expect(startPicker.querySelector('[data-icon="calendar"]')).toBeTruthy();
        const end = screen.getByTestId('run-window-end') as HTMLInputElement;
        const showEndPicker = vi.fn();
        end.showPicker = showEndPicker;
        fireEvent.click(screen.getByTestId('run-window-end-picker'));
        expect(showEndPicker).toHaveBeenCalledTimes(1);
        fireEvent.change(screen.getByTestId('run-window-start'), { target: { value: '2099-03-01T02:00' } });
        fireEvent.change(screen.getByTestId('run-window-end'), { target: { value: '2099-03-01T06:00' } });
        expect(screen.getByTestId('task-config-chip-window').textContent).toContain('03-01 02:00–06:00');
        fireEvent.click(screen.getByTestId('run-window-immediate'));
        expect(screen.getByTestId('task-config-chip-window').textContent).toContain('立即');
    });

    it('uses a dark native picker when the task bar is dark', () => {
        renderStatefulBar(defaultTaskDraft(), { defaultExpanded: true, theme: { ...theme, isDark: true } });
        openMoreSettings();
        fireEvent.click(screen.getByTestId('task-config-chip-window'));
        fireEvent.click(screen.getByTestId('run-window-scheduled'));
        expect((screen.getByTestId('run-window-start') as HTMLInputElement).style.colorScheme).toBe('dark');
    });

    it('auto-expands when any non-default value is set', () => {
        renderBar(withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家'), vi.fn());
        expect(screen.queryByTestId('task-config-collapsed')).toBeNull();
        expect(screen.getByTestId('task-config-chip-expert').textContent).toContain('数据分析专家');
    });

    it('shows 无 as the default workflow chip value', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        expect(screen.getByTestId('task-config-chip-workflow').textContent).toContain('无');
    });

    it('workflow popover lists 无 (default selected) and 自动判断 on top', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange);
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workflow'));
        const noneItem = screen.getByTestId('workflow-item-none');
        const autoItem = screen.getByTestId('workflow-item-auto');
        expect(noneItem.textContent).toContain('无');
        expect(autoItem.textContent).toContain('自动判断');
        // 选中「自动判断」→ draft.workflowTemplateId = 'auto'
        fireEvent.click(autoItem);
        expect((onChange.mock.calls[0][0] as TaskDraft).workflowTemplateId).toBe(WORKFLOW_AUTO);
    });

    it('auto-detect locks the expert picker (mutual exclusion, §7)', () => {
        // 「自动判断」是显式选择 → 配置条直接展开（无需先点折叠 chip）
        renderBar(withWorkflow(defaultTaskDraft(), WORKFLOW_AUTO), vi.fn());
        expect(screen.queryByTestId('task-config-collapsed')).toBeNull();
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        expect(screen.getByTestId('expert-item-exp-data').getAttribute('role')).toBeNull();
        expect(screen.getByTestId('expert-item-generic').getAttribute('role')).toBe('button');
    });

    it('restores expert pickability after resetting the workflow to 无', () => {
        const onChange = vi.fn();
        renderBar(withWorkflow(defaultTaskDraft(), 'wf-table'), onChange);
        fireEvent.click(screen.getByTestId('task-config-chip-workflow'));
        fireEvent.click(screen.getByTestId('workflow-item-none'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.workflowTemplateId).toBeNull();
        expect(canSpecifyExpert(draft)).toBe(true);
        expect(draft.expertId).toBeNull();
    });

    it('replaces the workflow chip with a LaTeX template picker defaulting to blank', () => {
        const onChange = vi.fn();
        const onPrepareLatexTemplates = vi.fn();
        renderBar(withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家'), onChange, {
            latexTemplates: [
                { id: 'blank', name: '空白模板', description: '从最小骨架开始' },
                { id: 'tpl-ieee', name: 'IEEE 会议模板', description: '会议论文' },
            ],
            onPrepareLatexTemplates,
        });
        expect(screen.queryByTestId('task-config-chip-workflow')).toBeNull();
        const chip = screen.getByTestId('task-config-chip-latex-template');
        expect(chip.textContent).toContain('空白模板');
        fireEvent.click(chip);
        expect(onPrepareLatexTemplates).toHaveBeenCalled();
        expect(screen.getByTestId('latex-template-item-blank')).toBeTruthy();
        fireEvent.click(screen.getByTestId('latex-template-item-tpl-ieee'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.latexTemplateId).toBe('tpl-ieee');
        expect(draft.latexTemplateName).toBe('IEEE 会议模板');
    });

    it('loads the catalogue once when the template menu opens', () => {
        const prepare = vi.fn();
        const draft = withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家');
        function Host({ onPrepare }: { onPrepare: () => void }) {
            return (
                <TaskConfigBar
                    draft={draft}
                    onChange={vi.fn()}
                    experts={experts}
                    workflows={workflows}
                    theme={theme}
                    lang="zh"
                    onPrepareLatexTemplates={onPrepare}
                />
            );
        }
        const view = render(<Host onPrepare={prepare} />);
        fireEvent.click(screen.getByTestId('task-config-chip-latex-template'));
        expect(prepare).toHaveBeenCalledTimes(1);
        const next = vi.fn();
        view.rerender(<Host onPrepare={next} />);
        expect(prepare).toHaveBeenCalledTimes(1);
        expect(next).not.toHaveBeenCalled();
    });

    it('keeps a selected template id visible before its display name loads', () => {
        const draft = withLatexTemplate(withExpert(defaultTaskDraft(), LATEX_EXPERT_ID, 'LaTeX 论文专家'), 'tpl-ieee', null);
        renderBar(draft, vi.fn(), { latexTemplates: [] });
        const chip = screen.getByTestId('task-config-chip-latex-template');
        expect(chip.textContent).toContain('tpl-ieee');
        expect(chip.textContent).not.toContain('空白模板');
    });

    it('replaces the workflow chip with a PPT template picker defaulting to auto', () => {
        const onChange = vi.fn();
        const onPreparePPTTemplates = vi.fn();
        renderBar(withExpert(defaultTaskDraft(), PPT_EXPERT_ID, 'PPT 制作专家'), onChange, {
            pptTemplates: [
                { id: 'clean', label: '清爽专业', summary: '白底蓝条，适合工作汇报', builtin: true, accent: '2563EB' },
                { id: 'corp_q4', label: '企业季度汇报模板', summary: '导入的母版', builtin: false, accent: '0EA5E9' },
            ],
            onPreparePPTTemplates,
        });
        expect(screen.queryByTestId('task-config-chip-workflow')).toBeNull();
        expect(screen.queryByTestId('task-config-chip-latex-template')).toBeNull();
        const chip = screen.getByTestId('task-config-chip-ppt-template');
        expect(chip.textContent).toContain('自动推荐');
        fireEvent.click(chip);
        expect(onPreparePPTTemplates).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId('ppt-template-item-auto')).toBeTruthy();
        expect(screen.getByTestId('ppt-template-item-corp_q4')).toBeTruthy();
        expect(screen.getByTestId('ppt-template-item-clean')).toBeTruthy();
        // Custom/imported templates appear before built-in templates.
        const popover = screen.getByTestId('task-config-popover-ppt-template');
        const items = Array.from(popover.querySelectorAll('[data-testid^="ppt-template-item-"]'));
        expect(items.map((el) => el.getAttribute('data-testid'))).toEqual([
            'ppt-template-item-auto',
            'ppt-template-item-corp_q4',
            'ppt-template-item-clean',
        ]);
        fireEvent.click(screen.getByTestId('ppt-template-item-corp_q4'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.pptTemplateId).toBe('corp_q4');
        expect(draft.pptTemplateName).toBe('企业季度汇报模板');
    });

    it('filters PPT templates by search query and allows resetting to auto', () => {
        const onChange = vi.fn();
        const selectedDraft = withPPTTemplate(
            withExpert(defaultTaskDraft(), PPT_EXPERT_ID, 'PPT 制作专家'),
            'clean',
            '清爽专业',
        );
        renderBar(selectedDraft, onChange, {
            pptTemplates: [
                { id: 'clean', label: '清爽专业', summary: '白底蓝条，适合工作汇报', builtin: true },
                { id: 'magazine', label: '创意杂志', summary: '适合品牌发布', builtin: true },
            ],
        });
        const chip = screen.getByTestId('task-config-chip-ppt-template');
        expect(chip.textContent).toContain('清爽专业');
        fireEvent.click(chip);
        const search = screen.getByPlaceholderText('搜索 PPT 模板');
        fireEvent.change(search, { target: { value: '杂志' } });
        expect(screen.queryByTestId('ppt-template-item-clean')).toBeNull();
        expect(screen.getByTestId('ppt-template-item-magazine')).toBeTruthy();
        fireEvent.change(search, { target: { value: '' } });
        fireEvent.click(screen.getByTestId('ppt-template-item-auto'));
        const resetDraft = onChange.mock.calls[0][0] as TaskDraft;
        expect(resetDraft.pptTemplateId).toBeNull();
        expect(resetDraft.pptTemplateName).toBeNull();
    });

    it('clears the PPT template when switching away from the PPT expert', () => {
        const withPPT = withPPTTemplate(
            withExpert(defaultTaskDraft(), PPT_EXPERT_ID, 'PPT 制作专家'),
            'clean',
            '清爽专业',
        );
        expect(expertNeedsSetup(withPPT)).toBe(true);
        const switched = withExpert(withPPT, 'exp-data', '数据分析专家');
        expect(switched.pptTemplateId).toBeNull();
        expect(switched.pptTemplateName).toBeNull();
        expect(withWorkflow(withPPT, 'wf-1').pptTemplateId).toBeNull();
    });

    it('allows renaming custom PPT templates inline from the picker while keeping built-in ones read-only', async () => {
        const onChange = vi.fn();
        const onRenamePPTTemplate = vi.fn().mockResolvedValue(undefined);
        renderBar(withExpert(defaultTaskDraft(), PPT_EXPERT_ID, 'PPT 制作专家'), onChange, {
            pptTemplates: [
                { id: 'clean', label: '清爽专业', summary: '内置', builtin: true },
                { id: 'corp_q4', label: '企业模板', summary: '自定义', builtin: false },
            ],
            onRenamePPTTemplate,
        });
        fireEvent.click(screen.getByTestId('task-config-chip-ppt-template'));
        expect(screen.queryByTestId('ppt-template-rename-btn-clean')).toBeNull();
        fireEvent.click(screen.getByTestId('ppt-template-rename-btn-corp_q4'));
        // Clicking rename must not select the row or close the popover.
        expect(onChange).not.toHaveBeenCalled();
        const input = screen.getByTestId('ppt-template-rename-input-corp_q4') as HTMLInputElement;
        expect(input.value).toBe('企业模板');
        fireEvent.change(input, { target: { value: '年度复盘母版' } });
        fireEvent.submit(screen.getByTestId('ppt-template-rename-form-corp_q4'));
        await waitFor(() => expect(onRenamePPTTemplate).toHaveBeenCalledWith('corp_q4', '年度复盘母版'));
    });

    it('locks the workflow chip when an expert is specified', () => {
        renderBar(withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家'), vi.fn());
        const workflowChip = screen.getByTestId('task-config-chip-workflow');
        expect(workflowChip.textContent).toContain('由专家决定');
        fireEvent.click(workflowChip);
        const autoItem = screen.getByTestId('workflow-item-auto');
        expect(autoItem.getAttribute('role')).toBeNull();
        expect(screen.getByTestId('workflow-item-wf-table').getAttribute('role')).toBeNull();
    });

    it('resets the expert to general when a workflow is picked and disables expert items', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { onPickTemplateParams: vi.fn() });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workflow'));
        fireEvent.click(screen.getByTestId('workflow-item-wf-table'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.workflowTemplateId).toBe('wf-table');
        expect(draft.expertId).toBeNull();
    });

    it('triggers onPickTemplateParams for templates with param slots', () => {
        const onPickTemplateParams = vi.fn();
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { onPickTemplateParams });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workflow'));
        fireEvent.click(screen.getByTestId('workflow-item-wf-table'));
        expect(onPickTemplateParams).toHaveBeenCalledWith(expect.objectContaining({ id: 'wf-table' }));
    });

    it('highlights the workspace chip with 请选择目录 for coding without a local path', () => {
        renderBar({ ...defaultTaskDraft(), taskType: 'coding' }, vi.fn());
        expect(screen.getByTestId('task-config-chip-workspace').textContent).toContain('请选择目录');
    });

    it('disables the cloud workspace row for coding tasks', () => {
        renderBar({ ...defaultTaskDraft(), taskType: 'coding' }, vi.fn());
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        expect(screen.getByTestId('workspace-row-cloud').getAttribute('role')).toBeNull();
        expect(screen.getByTestId('workspace-row-local').getAttribute('role')).toBe('button');
    });

    it('picks a recent local directory from the workspace popover', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { recentLocalPaths: ['D:/work/app'] });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        fireEvent.click(screen.getByTestId('workspace-local-recent-D:/work/app'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.workspace).toEqual({ kind: 'local', localPath: 'D:/work/app' });
    });

    it('lists cloud workspaces and picks one into the draft', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, {
            cloudWorkspaces: [
                { id: 'cws-1', name: '研发环境', spec: '1.2 GB', state: '运行中' },
                { id: 'cws-2', name: '数据分析环境', spec: '800 MB', state: '已停止' },
            ],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        const row = screen.getByTestId('workspace-cloud-cws-1');
        expect(row.textContent).toContain('研发环境');
        expect(row.textContent).toContain('1.2 GB · 运行中');
        fireEvent.click(row);
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.workspace).toEqual({ kind: 'cloud', cloudWorkspaceId: 'cws-1', cloudName: '研发环境' });
    });

    it('opens an editable default name for a new cloud workspace and creates it on Enter', async () => {
        const onCreateCloud = vi.fn().mockResolvedValue(undefined);
        renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        expect(screen.getByTestId('workspace-cloud-search').getAttribute('placeholder')).toBe('搜索云端工作区');
        expect(screen.getByText('暂无云端工作区')).toBeTruthy();
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        expect(onCreateCloud).not.toHaveBeenCalled();
        const input = screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement;
        expect(input.value).toBe('工作区 1');
        expect(input.getAttribute('placeholder')).toBe('工作区名称');
        const renameButton = screen.getByTestId('workspace-cloud-create-rename');
        expect(renameButton.textContent).toBe('改名');
        // The button shares the input's row. The hint sits underneath, so it cannot pull the button down.
        expect(renameButton.parentElement).toBe(input.parentElement);
        expect(input.parentElement?.textContent).not.toContain('输入名称');
        fireEvent.keyDown(input, { key: 'Enter', keyCode: 229 });
        expect(onCreateCloud).not.toHaveBeenCalled();
        fireEvent.change(input, { target: { value: '  标书项目  ' } });
        await act(async () => {
            fireEvent.keyDown(input, { key: 'Enter' });
        });
        expect(onCreateCloud).toHaveBeenCalledTimes(1);
        expect(onCreateCloud).toHaveBeenCalledWith('标书项目');
    });

    it('numbers default cloud workspace names the way Hub does, including 工作区1', () => {
        expect(nextDefaultCloudWorkspaceName([])).toBe('工作区 1');
        expect(nextDefaultCloudWorkspaceName(['工作区 1', '工作区 3', 'other'])).toBe('工作区 2');
        expect(nextDefaultCloudWorkspaceName(['工作区 1 extra', '工作区 01'])).toBe('工作区 1');
        expect(nextDefaultCloudWorkspaceName(['工作区1'])).toBe('工作区 2');
    });

    it('moves a taken default name to the next 工作区 N and keeps a custom name', async () => {
        const onCreateCloud = vi.fn()
            .mockRejectedValueOnce(new Error('云端工作区名称已存在'))
            .mockRejectedValueOnce(new Error('云端工作区名称已存在'))
            .mockRejectedValueOnce(new Error('云端工作区名称已存在'));
        renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        await act(async () => {
            fireEvent.keyDown(screen.getByTestId('workspace-cloud-create-name'), { key: 'Enter' });
        });
        const advanced = screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement;
        expect(advanced.value).toBe('工作区 2');
        expect(advanced.readOnly).toBe(false);
        expect(document.activeElement).toBe(advanced);
        expect(screen.getByTestId('workspace-cloud-error').textContent).toContain('名称已存在');
        await act(async () => {
            fireEvent.keyDown(screen.getByTestId('workspace-cloud-create-name'), { key: 'Enter' });
        });
        expect((screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement).value).toBe('工作区 3');
        fireEvent.change(screen.getByTestId('workspace-cloud-create-name'), { target: { value: '标书项目' } });
        await act(async () => {
            fireEvent.keyDown(screen.getByTestId('workspace-cloud-create-name'), { key: 'Enter' });
        });
        expect((screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement).value).toBe('标书项目');
    });

    it('moves an untouched default name when the workspace list arrives', () => {
        const view = renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud: vi.fn(), cloudWorkspaces: [] });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        expect((screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement).value).toBe('工作区 1');
        view.rerender(
            <TaskConfigBar
                draft={defaultTaskDraft()}
                onChange={vi.fn()}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                onCreateCloud={vi.fn()}
                cloudWorkspaces={[{ id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' }]}
            />,
        );
        const advanced = screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement;
        expect(advanced.value).toBe('工作区 2');
        expect(document.activeElement).toBe(advanced);
        expect(advanced.selectionStart).toBe(0);
        expect(advanced.selectionEnd).toBe(advanced.value.length);
        fireEvent.change(advanced, { target: { value: '标书项目' } });
        view.rerender(
            <TaskConfigBar
                draft={defaultTaskDraft()}
                onChange={vi.fn()}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                onCreateCloud={vi.fn()}
                cloudWorkspaces={[
                    { id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' },
                    { id: 'cws-2', name: '工作区 2', spec: '0 B', state: '可用' },
                ]}
            />,
        );
        expect((screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement).value).toBe('标书项目');
    });

    it('fills the next 工作区 N and creates that default name on Enter', async () => {
        const onCreateCloud = vi.fn().mockResolvedValue(undefined);
        renderBar(defaultTaskDraft(), vi.fn(), {
            onCreateCloud,
            cloudWorkspaces: [
                { id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' },
                { id: 'cws-3', name: '工作区 3', spec: '0 B', state: '可用' },
                { id: 'cws-x', name: '标书项目', spec: '1 B', state: '可用' },
            ],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        const input = screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement;
        expect(input.value).toBe('工作区 2');
        await act(async () => {
            fireEvent.keyDown(input, { key: 'Enter' });
        });
        expect(onCreateCloud).toHaveBeenCalledWith('工作区 2');
    });

    it('creates the named workspace when the new row rename button is clicked', async () => {
        const onCreateCloud = vi.fn().mockResolvedValue(undefined);
        renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        fireEvent.change(screen.getByTestId('workspace-cloud-create-name'), { target: { value: '标书项目' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('workspace-cloud-create-rename'));
        });
        expect(onCreateCloud).toHaveBeenCalledWith('标书项目');
    });

    it('keeps the rename button at regular weight on the selected workspace name line', () => {
        renderBar(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '工作区 1'), vi.fn(), {
            onRenameCloud: vi.fn(),
            cloudWorkspaces: [{ id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' }],
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        const button = screen.getByTestId('workspace-cloud-rename-cws-1') as HTMLButtonElement;
        expect(button.style.fontWeight).toBe('400');
        expect(button.style.height).toBe('28px');
        expect(button.parentElement?.textContent).toContain('工作区 1');
        expect(button.parentElement?.textContent).not.toContain('0 B');
    });

    it('renames a cloud workspace from the right-side button without selecting the row', async () => {
        const onChange = vi.fn();
        const onRenameCloud = vi.fn().mockResolvedValue(undefined);
        renderBar(defaultTaskDraft(), onChange, {
            onRenameCloud,
            cloudWorkspaces: [
                { id: 'cws-1', name: '工作区 1', spec: '0 B', state: 'active' },
            ],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        const idleRename = screen.getByTestId('workspace-cloud-rename-cws-1');
        expect(idleRename.parentElement?.textContent).toContain('工作区 1');
        expect(idleRename.parentElement?.textContent).not.toContain('0 B');
        fireEvent.click(idleRename);
        expect(onChange).not.toHaveBeenCalled();
        const input = screen.getByTestId('workspace-cloud-rename-input-cws-1') as HTMLInputElement;
        expect(input.value).toBe('工作区 1');
        fireEvent.keyDown(input, { key: 'Enter' });
        expect(onRenameCloud).not.toHaveBeenCalled();
        expect(screen.queryByTestId('workspace-cloud-rename-input-cws-1')).toBeNull();
        fireEvent.click(screen.getByTestId('workspace-cloud-rename-cws-1'));
        fireEvent.change(screen.getByTestId('workspace-cloud-rename-input-cws-1'), { target: { value: '标书项目' } });
        await act(async () => {
            fireEvent.keyDown(screen.getByTestId('workspace-cloud-rename-input-cws-1'), { key: 'Enter' });
        });
        expect(onRenameCloud).toHaveBeenCalledWith('cws-1', '标书项目');
        expect(onChange).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('workspace-cloud-cws-1'));
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({
            kind: 'cloud',
            cloudWorkspaceId: 'cws-1',
            cloudName: '工作区 1',
        });
    });

    it('saves a rename from the button that stays visible while editing', async () => {
        const onRenameCloud = vi.fn().mockResolvedValue(undefined);
        renderBar(defaultTaskDraft(), vi.fn(), {
            onRenameCloud,
            cloudWorkspaces: [{ id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' }],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-rename-cws-1'));
        expect(screen.getByTestId('workspace-cloud-rename-cws-1').textContent).toBe('改名');
        fireEvent.change(screen.getByTestId('workspace-cloud-rename-input-cws-1'), { target: { value: '标书项目' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('workspace-cloud-rename-cws-1'));
        });
        expect(onRenameCloud).toHaveBeenCalledWith('cws-1', '标书项目');
    });

    it('drops a blank rename without saving', () => {
        const onRenameCloud = vi.fn();
        renderBar(defaultTaskDraft(), vi.fn(), {
            onRenameCloud,
            cloudWorkspaces: [{ id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' }],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-rename-cws-1'));
        fireEvent.change(screen.getByTestId('workspace-cloud-rename-input-cws-1'), { target: { value: '   ' } });
        fireEvent.keyDown(screen.getByTestId('workspace-cloud-rename-input-cws-1'), { key: 'Enter' });
        expect(onRenameCloud).not.toHaveBeenCalled();
        expect(screen.queryByTestId('workspace-cloud-rename-input-cws-1')).toBeNull();
        expect(screen.getByTestId('workspace-cloud-cws-1').textContent).toContain('工作区 1');
    });

    it('lets Escape leave the name editor before closing the popover, and ignores IME Escape', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud: vi.fn() });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        fireEvent.change(screen.getByTestId('workspace-cloud-create-name'), { target: { value: '标书' } });
        fireEvent.keyDown(document, { key: 'Escape', keyCode: 229 });
        expect(screen.getByTestId('workspace-cloud-create-name')).toBeTruthy();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('workspace-cloud-create-editor')).toBeNull();
        expect(screen.getByTestId('workspace-cloud-create')).toBeTruthy();
        expect(screen.getByTestId('task-config-popover-workspace')).toBeTruthy();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
    });

    it('shows a create failure inside the cloud pane and keeps the typed name', async () => {
        const onCreateCloud = vi.fn().mockRejectedValue(new Error('hub down'));
        renderBar(defaultTaskDraft(), vi.fn(), { onCreateCloud });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        fireEvent.change(screen.getByTestId('workspace-cloud-create-name'), { target: { value: '标书项目' } });
        await act(async () => {
            fireEvent.keyDown(screen.getByTestId('workspace-cloud-create-name'), { key: 'Enter' });
        });
        expect(screen.getByTestId('workspace-cloud-error').textContent).toContain('hub down');
        expect((screen.getByTestId('workspace-cloud-create-name') as HTMLInputElement).value).toBe('标书项目');
    });

    it('does not select another workspace while a create is in flight', async () => {
        let release: () => void = () => {};
        const onCreateCloud = vi.fn().mockImplementation(() => new Promise<void>((resolve) => { release = resolve; }));
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, {
            onCreateCloud,
            cloudWorkspaces: [{ id: 'cws-1', name: '工作区 1', spec: '0 B', state: '可用' }],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-cloud'));
        fireEvent.click(screen.getByTestId('workspace-cloud-create'));
        fireEvent.change(screen.getByTestId('workspace-cloud-create-name'), { target: { value: '标书项目' } });
        fireEvent.keyDown(screen.getByTestId('workspace-cloud-create-name'), { key: 'Enter' });
        fireEvent.click(screen.getByTestId('workspace-cloud-cws-1'));
        expect(onChange).not.toHaveBeenCalled();
        await act(async () => { release(); });
    });

    it('keeps browse local folder second and outside the recent-path scroller', () => {
        renderBar(defaultTaskDraft(), vi.fn(), {
            onBrowseLocal: async () => null,
            recentLocalPaths: ['D:/work/app', 'E:/testprj/snake1', 'E:\\other\\snake2'],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        expect(document.activeElement).toBe(screen.getByTestId('workspace-local-search'));
        const rowIds = () => Array.from(screen.getByTestId('task-config-popover-workspace').querySelectorAll('[data-testid]'))
            .map((el) => el.getAttribute('data-testid'))
            .filter((id) => id === 'workspace-back-main' || (id?.startsWith('workspace-local-') && id !== 'workspace-local-search'));
        expect(rowIds()).toEqual([
            'workspace-local-default',
            'workspace-local-browse',
            'workspace-local-recent-D:/work/app',
            'workspace-local-recent-E:/testprj/snake1',
            'workspace-local-recent-E:\\other\\snake2',
            'workspace-back-main',
        ]);
        const browse = screen.getByTestId('workspace-local-browse');
        const recent = screen.getByTestId('workspace-local-recent-D:/work/app');
        const back = screen.getByTestId('workspace-back-main');
        expect(recent.getAttribute('title')).toBe('D:/work/app\n最近使用');
        expect(browse.getAttribute('title')).toBeNull();
        expect(browse.parentElement).toBe(screen.getByTestId('workspace-local-default').parentElement);
        expect(browse.parentElement).not.toBe(recent.parentElement);
        expect(back.parentElement).not.toBe(recent.parentElement);
        expect((recent.parentElement as HTMLElement).style.overflowY).toBe('auto');
        expect((browse.parentElement as HTMLElement).style.overflowY).not.toBe('auto');
        expect((back.parentElement as HTMLElement).style.overflowY).not.toBe('auto');
        // An empty description must not leave a blank line under the action.
        const browseMeta = browse.children[1] as HTMLElement;
        expect(browseMeta.childElementCount).toBe(1);
        expect(browseMeta.textContent).toBe('浏览本地目录…');
        const recentTitle = (recent.children[1] as HTMLElement).firstElementChild as HTMLElement;
        expect(recentTitle.textContent).toBe('D:/work/app');
        expect(recentTitle.style.textOverflow).toBe('ellipsis');
        expect(recentTitle.style.whiteSpace).toBe('nowrap');
        fireEvent.change(screen.getByTestId('workspace-local-search'), { target: { value: 'snake' } });
        expect(rowIds()).toEqual([
            'workspace-local-default',
            'workspace-local-browse',
            'workspace-local-recent-E:/testprj/snake1',
            'workspace-local-recent-E:\\other\\snake2',
            'workspace-back-main',
        ]);
        fireEvent.change(screen.getByTestId('workspace-local-search'), { target: { value: 'e:/other' } });
        expect(rowIds()).toEqual([
            'workspace-local-default',
            'workspace-local-browse',
            'workspace-local-manual',
            'workspace-local-recent-E:\\other\\snake2',
            'workspace-back-main',
        ]);
        fireEvent.change(screen.getByTestId('workspace-local-search'), { target: { value: 'zzzz' } });
        expect(rowIds()).toEqual([
            'workspace-local-default',
            'workspace-local-browse',
            'workspace-local-no-match',
            'workspace-back-main',
        ]);
        expect(screen.getByTestId('workspace-local-no-match').textContent).toContain('没有匹配的最近目录');
        expect(screen.getByTestId('workspace-local-no-match').parentElement)
            .toBe(screen.getByTestId('workspace-local-browse').parentElement);
        fireEvent.change(screen.getByTestId('workspace-local-search'), { target: { value: 'D:/typed/path' } });
        expect(rowIds()).toEqual([
            'workspace-local-default',
            'workspace-local-browse',
            'workspace-local-manual',
            'workspace-back-main',
        ]);
        expect(screen.queryByTestId('workspace-local-no-match')).toBeNull();
        expect(screen.getByTestId('workspace-local-manual').getAttribute('title')).toBe('D:/typed/path\n按 Enter 或点击使用此路径');
        expect(screen.getByTestId('workspace-local-browse').parentElement)
            .toBe(screen.getByTestId('workspace-local-manual').parentElement);
    });

    it('selects the directory returned by onBrowseLocal and closes the popover', async () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { onBrowseLocal: async () => 'D:/picked/dir' });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        fireEvent.click(screen.getByTestId('workspace-local-browse'));
        await waitFor(() => {
            expect(onChange).toHaveBeenCalledTimes(1);
        });
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'D:/picked/dir' });
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
    });

    it('keeps the draft untouched when onBrowseLocal resolves empty (cancel)', async () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { onBrowseLocal: async () => '' });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        fireEvent.click(screen.getByTestId('workspace-local-browse'));
        await waitFor(() => {
            expect(screen.getByTestId('workspace-local-browse')).toBeTruthy();
        });
        expect(onChange).not.toHaveBeenCalled();
        // 弹层保持打开，可继续选择
        expect(screen.getByTestId('task-config-popover-workspace')).toBeTruthy();
    });

    it('Enter uses one recent hit, and does not turn a search word into a directory', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, {
            recentLocalPaths: ['E:\\other\\snake2', 'E:/other/snake2-extra'],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const search = screen.getByTestId('workspace-local-search');
        fireEvent.change(search, { target: { value: 'snake' } });
        fireEvent.keyDown(search, { key: 'Enter' });
        expect(onChange).not.toHaveBeenCalled();
        expect(screen.queryByTestId('workspace-local-manual')).toBeNull();
        fireEvent.change(search, { target: { value: 'zzzz' } });
        expect(screen.getByTestId('workspace-local-no-match').textContent).toContain('没有匹配的最近目录');
        fireEvent.keyDown(search, { key: 'Enter' });
        expect(onChange).not.toHaveBeenCalled();
        fireEvent.change(search, { target: { value: '"E:/other/snake2\\"' } });
        expect(screen.queryByTestId('workspace-local-manual')).toBeNull();
        fireEvent.keyDown(search, { key: 'Enter' });
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'E:\\other\\snake2' });
    });

    it('Enter takes the only recent prefix, and the typed path when several match', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { recentLocalPaths: ['E:\\other\\snake2'] });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const search = screen.getByTestId('workspace-local-search');
        fireEvent.change(search, { target: { value: 'e:/other' } });
        const manual = screen.getByTestId('workspace-local-manual');
        expect(manual.textContent).toContain('点击使用这段路径');
        expect(manual.textContent).not.toContain('Enter');
        fireEvent.keyDown(search, { key: 'Enter' });
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'E:\\other\\snake2' });

        cleanup();
        const several = vi.fn();
        renderBar(defaultTaskDraft(), several, {
            recentLocalPaths: ['E:\\other\\snake2', 'E:/other/snake2-extra'],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const again = screen.getByTestId('workspace-local-search');
        fireEvent.change(again, { target: { value: 'e:/other' } });
        fireEvent.keyDown(again, { key: 'Enter' });
        expect((several.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'e:/other' });
    });

    it('marks a recent row selected when only the slashes differ', () => {
        renderBar(withLocalWorkspace(defaultTaskDraft(), 'E:/testprj/snake1'), vi.fn(), {
            recentLocalPaths: ['E:\\testprj\\snake1'],
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        expect(screen.getByTestId('workspace-local-recent-E:\\testprj\\snake1').style.fontWeight).toBe('600');
    });

    it('Enter keeps a drive or share root instead of its only child', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, {
            recentLocalPaths: ['C:\\Users\\ma139\\Desktop\\NeurRank'],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const search = screen.getByTestId('workspace-local-search');
        fireEvent.change(search, { target: { value: 'C:' } });
        expect(screen.getByTestId('workspace-local-manual').textContent).toContain('Enter');
        fireEvent.keyDown(search, { key: 'Enter' });
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'C:\\' });

        cleanup();
        const share = vi.fn();
        renderBar(defaultTaskDraft(), share, {
            recentLocalPaths: ['\\\\fileserver\\projects\\app'],
        });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const shareSearch = screen.getByTestId('workspace-local-search');
        fireEvent.change(shareSearch, { target: { value: '\\\\fileserver\\projects' } });
        fireEvent.keyDown(shareSearch, { key: 'Enter' });
        expect((share.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: '\\\\fileserver\\projects' });
    });

    it('submits a manually typed local path on Enter', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange);
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const search = screen.getByTestId('workspace-local-search');
        fireEvent.change(search, { target: { value: 'D:/typed/path\\' } });
        fireEvent.keyDown(search, { key: 'Enter', keyCode: 229 });
        expect(onChange).not.toHaveBeenCalled();
        fireEvent.keyDown(search, { key: 'Enter' });
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'D:/typed/path' });
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
    });

    it('submits a manually typed local path via the manual row', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange);
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(screen.getByTestId('workspace-row-local'));
        const search = screen.getByTestId('workspace-local-search');
        fireEvent.change(search, { target: { value: '  "D:/typed/other/"  ' } });
        fireEvent.click(screen.getByTestId('workspace-local-manual'));
        expect((onChange.mock.calls[0][0] as TaskDraft).workspace).toEqual({ kind: 'local', localPath: 'D:/typed/other' });
    });

    it('closes the popover on Escape and returns focus to the chip', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        const typeChip = screen.getByTestId('task-config-chip-type');
        fireEvent.click(typeChip);
        expect(screen.getByTestId('task-config-popover-type')).toBeTruthy();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(screen.queryByTestId('task-config-popover-type')).toBeNull();
    });

    it('activates popover items with Enter via keyboard', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange);
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        const codingItem = screen.getByTestId('type-item-coding');
        expect(codingItem.getAttribute('tabindex')).toBe('0');
        fireEvent.keyDown(codingItem, { key: 'Enter' });
        expect((onChange.mock.calls[0][0] as TaskDraft).taskType).toBe('coding');
    });

    it('switches to coding via UI and drops a cloud workspace back to local', () => {
        const onChange = vi.fn();
        renderBar(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '研发环境'), onChange);
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        fireEvent.click(screen.getByTestId('type-item-coding'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.taskType).toBe('coding');
        expect(draft.taskTypeExplicit).toBe(true);
        expect(draft.workspace.kind).toBe('local');
        expect(draft.workspace.cloudWorkspaceId).toBeUndefined();
    });

    it('marks a repeated chat pick as the user choice', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { defaultExpanded: true });
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        fireEvent.click(screen.getByTestId('type-item-chat'));
        const draft = onChange.mock.calls[0][0] as TaskDraft;
        expect(draft.taskType).toBe('chat');
        expect(draft.taskTypeExplicit).toBe(true);
    });

    it('shows the session-type judgment in place of the chips while it runs', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true, classifyingType: true });
        const status = screen.getByTestId('task-type-classifying');
        expect(status.textContent).toContain('自动会话类型判断中．．．');
        expect(status.getAttribute('role')).toBe('status');
        expect(status.querySelector('.mc-taskcfg-type-status__spin')).toBeTruthy();
        const chips = screen.getByTestId('task-config-chips');
        expect(chips.getAttribute('aria-hidden')).toBe('true');
        expect(chips.style.visibility).toBe('hidden');
        expect(screen.getByTestId('task-config-chip-type')).toBeTruthy();
        expect(screen.getByTestId('task-config-primary')).toBeTruthy();
    });

    it('closes an open type menu when the bar is disabled for send', () => {
        const { rerender } = renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true });
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        expect(screen.getByTestId('task-config-popover-type')).toBeTruthy();
        rerender(
            <TaskConfigBar
                draft={defaultTaskDraft()}
                onChange={vi.fn()}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                defaultExpanded
                disabled
            />,
        );
        expect(screen.queryByTestId('task-config-popover-type')).toBeNull();
        expect(screen.getByTestId('task-config-chip-type')).toBeTruthy();
        rerender(
            <TaskConfigBar
                draft={defaultTaskDraft()}
                onChange={vi.fn()}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                defaultExpanded
            />,
        );
        expect(screen.queryByTestId('task-config-popover-type')).toBeNull();
    });

    it('closes an open type menu when session-type judgment starts', () => {
        const { rerender } = renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true });
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        expect(screen.getByTestId('task-config-popover-type')).toBeTruthy();
        rerender(
            <TaskConfigBar
                draft={defaultTaskDraft()}
                onChange={vi.fn()}
                experts={experts}
                workflows={workflows}
                theme={theme}
                lang="zh"
                defaultExpanded
                classifyingType
            />,
        );
        expect(screen.queryByTestId('task-config-popover-type')).toBeNull();
        expect(screen.getByTestId('task-type-classifying')).toBeTruthy();
    });

    it('hides the session-type judgment when classification is idle', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true });
        expect(screen.queryByTestId('task-type-classifying')).toBeNull();
    });

    it('lists the general expert, experts, and a disabled market row without onOpenMarket', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { onOpenMarket: vi.fn() });
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        expect(screen.getByTestId('expert-item-generic')).toBeTruthy();
        expect(screen.getByTestId('expert-item-exp-data').textContent).toContain('数据分析专家');
        fireEvent.click(screen.getByTestId('expert-item-exp-data'));
        // selecting closes the popover and reflects the expert chip
        expect(screen.queryByTestId('task-config-popover-expert')).toBeNull();
    });

    it('renders each expert own emoji icon and falls back to the robot for none', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        expect(screen.getByTestId('expert-item-exp-data').textContent).toContain('📊');
        expect(screen.getByTestId('expert-item-exp-writer').textContent).toContain('🤖');
        // 通用专家仍是系统机器人 SVG 图标位
        expect(screen.getByTestId('expert-item-generic').textContent).not.toContain('🤖');
    });

    it('shows the selected expert emoji on the expert chip', () => {
        renderBar(withExpert(defaultTaskDraft(), 'exp-data', '数据分析专家'), vi.fn());
        expect(screen.getByTestId('task-config-chip-expert').textContent).toContain('📊');
    });

    it('shows no icon on the expert chip for the default general expert', () => {
        renderBar(defaultTaskDraft(), vi.fn());
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        const chip = screen.getByTestId('task-config-chip-expert');
        expect(chip.textContent).toContain('通用专家');
        expect(chip.textContent).not.toContain('🤖');
    });

    it('locks cloud/remote workspace rows while an expert is specified and restores them for general (§7)', () => {
        renderStatefulBar();
        fireEvent.click(screen.getByTestId('task-config-collapsed'));
        // 指定具体专家
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        fireEvent.click(screen.getByTestId('expert-item-exp-data'));
        // 工作空间 chip 说明本地目录仍可选；云端/远程在弹层里锁定
        expect(screen.getByTestId('task-config-chip-workspace').getAttribute('title')).toContain('可选择本地工作目录');
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        const cloudRow = screen.getByTestId('workspace-row-cloud');
        const remoteRow = screen.getByTestId('workspace-row-remote');
        expect(cloudRow.getAttribute('role')).toBeNull();
        expect(cloudRow.getAttribute('title')).toBe('专家任务不携带工作空间');
        expect(remoteRow.getAttribute('role')).toBeNull();
        expect(remoteRow.getAttribute('title')).toBe('专家任务不携带工作空间');
        expect(screen.getByTestId('workspace-row-local').getAttribute('role')).toBe('button');
        fireEvent.keyDown(document, { key: 'Escape' });
        // 切回通用专家 → 云端/远程恢复可选
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        fireEvent.click(screen.getByTestId('expert-item-generic'));
        expect(screen.getByTestId('task-config-chip-workspace').getAttribute('title')).toBeNull();
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        expect(screen.getByTestId('workspace-row-cloud').getAttribute('role')).toBe('button');
        expect(screen.getByTestId('workspace-row-remote').getAttribute('role')).toBe('button');
    });

    it('reduces the workspace chip back to local default when an expert is picked over a cloud workspace', () => {
        renderStatefulBar(withCloudWorkspace(defaultTaskDraft(), 'cws-1', '研发环境'));
        // 云端已选：chip 显示云端徽标 + 工作区名
        expect(screen.getByTestId('task-config-chip-workspace').textContent).toContain('研发环境');
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        fireEvent.click(screen.getByTestId('expert-item-exp-data'));
        // 指定专家 → 云端选择被归约为本地默认（chip 不再显示云端）
        const chip = screen.getByTestId('task-config-chip-workspace');
        expect(chip.textContent).not.toContain('研发环境');
        expect(chip.textContent).toContain('默认');
    });
});

describe('RemoteServerForm', () => {
    function renderRemoteForm(onConfirm: (r: unknown) => void, extra?: Record<string, unknown>) {
        return render(<RemoteServerForm theme={theme} lang="zh" onConfirm={onConfirm} {...extra} />);
    }

    function fillRemote(fields: Partial<Record<'remote-host' | 'remote-port' | 'remote-user' | 'remote-password' | 'remote-workdir', string>>) {
        for (const [testId, value] of Object.entries(fields)) {
            fireEvent.change(screen.getByTestId(testId), { target: { value } });
        }
    }

    it('rejects an empty form without calling onConfirm or the SSH binding', () => {
        const onConfirm = vi.fn();
        renderRemoteForm(onConfirm);
        fireEvent.click(screen.getByTestId('remote-confirm'));
        expect(screen.getByTestId('remote-form-status').textContent).toContain('请填写主机');
        expect(onConfirm).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('remote-test-connection'));
        expect(testRemoteSSHConnection).not.toHaveBeenCalled();
    });

    it('rejects an invalid port without calling onConfirm', () => {
        const onConfirm = vi.fn();
        renderRemoteForm(onConfirm);
        fillRemote({
            'remote-host': '192.168.1.10',
            'remote-port': 'abc',
            'remote-user': 'root',
            'remote-workdir': '/opt/app',
        });
        fireEvent.click(screen.getByTestId('remote-confirm'));
        expect(screen.getByTestId('remote-form-status').textContent).toContain('端口');
        expect(onConfirm).not.toHaveBeenCalled();
    });

    it('confirms a valid form with the full RemoteTarget including port', () => {
        const onConfirm = vi.fn();
        renderRemoteForm(onConfirm);
        fillRemote({
            'remote-host': ' 192.168.1.10 ',
            'remote-port': '2222',
            'remote-user': 'root',
            'remote-password': 'secret',
            'remote-workdir': '/opt/app',
        });
        fireEvent.click(screen.getByTestId('remote-confirm'));
        expect(onConfirm).toHaveBeenCalledWith({
            host: '192.168.1.10',
            port: 2222,
            user: 'root',
            password: 'secret',
            workDir: '/opt/app',
        });
    });

    it('calls TestRemoteSSHConnection with (host, user, password, workDir, port) order', async () => {
        testRemoteSSHConnection.mockResolvedValueOnce('连接成功');
        renderRemoteForm(vi.fn());
        fillRemote({
            'remote-host': '192.168.1.10',
            'remote-port': '2222',
            'remote-user': 'root',
            'remote-password': 'secret',
            'remote-workdir': '/opt/app',
        });
        fireEvent.click(screen.getByTestId('remote-test-connection'));
        await screen.findByText('连接成功');
        expect(testRemoteSSHConnection).toHaveBeenCalledWith('192.168.1.10', 'root', 'secret', '/opt/app', 2222);
    });
});

describe('TaskConfigBar lead icons', () => {
    it('puts a representative svg before each default dimension, including the default directory', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true });
        openMoreSettings();
        expect(screen.getByTestId('task-config-chip-type-label').querySelector('[data-icon="chat"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-window-label').querySelector('[data-icon="clock"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-expert-label').querySelector('[data-icon="robot"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workflow-label').querySelector('[data-icon="ban"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workspace-label').querySelector('[data-icon="monitor"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workspace-value').querySelector('[data-icon="home"]')).toBeTruthy();
        expect(screen.getByTestId('workspace-badge-local')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workspace').textContent).toContain('默认');
    });

    it('uses spark once a workflow is chosen', () => {
        renderBar(withWorkflow(defaultTaskDraft(), 'wf-table'), vi.fn());
        expect(screen.getByTestId('task-config-chip-workflow-label').querySelector('[data-icon="spark"]')).toBeTruthy();
    });

    it('switches the type mark to code and drops the home mark when a directory is required', () => {
        const draft = { ...defaultTaskDraft(), taskType: 'coding' as const };
        renderBar(draft, vi.fn(), { defaultExpanded: true });
        expect(screen.getByTestId('task-config-chip-type-label').querySelector('[data-icon="code"]')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workspace-value').querySelector('[data-icon="home"]')).toBeNull();
    });

    it('keeps the workspace dimension mark distinct from the kind badge', () => {
        renderBar(withCloudWorkspace(defaultTaskDraft(), 'c1', '数据分析环境'), vi.fn());
        expect(screen.getByTestId('task-config-chip-workspace-label').querySelector('[data-icon="monitor"]')).toBeTruthy();
        expect(screen.getByTestId('workspace-badge-cloud')).toBeTruthy();
        expect(screen.getByTestId('task-config-chip-workspace-value').querySelector('[data-icon="home"]')).toBeNull();
    });
});

describe('TaskConfigBar variant', () => {
    it('chip variant (default) renders bordered chips with pill radius', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true });
        const chip = screen.getByTestId('task-config-chip-type');
        expect(chip.style.border).toContain('1px');
        expect(chip.style.borderRadius).toBe('15px');
        expect(chip.style.height).toBe('30px');
        expect(chip.style.background).not.toBe('transparent');
    });

    it('bare variant renders borderless transparent chips for the below-card strip', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true, variant: 'bare' });
        openMoreSettings();
        for (const testId of ['task-config-chip-type', 'task-config-chip-expert', 'task-config-chip-workflow', 'task-config-chip-workspace', 'task-config-chip-window']) {
            const chip = screen.getByTestId(testId);
            expect(chip.style.borderStyle).toBe('none');
            expect(chip.style.background).toBe('transparent');
            expect(chip.style.height).toBe('28px');
        }
    });

    it('bare variant keeps active-state and warning-state coloring', () => {
        // 编程类型 → 类型 chip 激活；编程任务缺少本地路径 → 工作空间值用柔和砖红提示（不刺眼）。
        const draft = { ...defaultTaskDraft(), taskType: 'coding' as const };
        renderBar(draft, vi.fn(), { variant: 'bare' });
        const typeChip = screen.getByTestId('task-config-chip-type');
        // jsdom 将十六进制颜色规范化为 rgb()。
        expect(typeChip.style.color).toBe('rgb(23, 105, 232)');
        const workspaceChip = screen.getByTestId('task-config-chip-workspace');
        expect(screen.getByTestId('task-config-chip-workspace-value').style.color).toBe('rgb(208, 86, 86)');
        const labelIcon = workspaceChip.querySelector('[data-testid="task-config-chip-workspace-label"] [data-icon="monitor"]') as SVGElement;
        expect(labelIcon).toBeTruthy();
        expect(labelIcon.style.color).toBe('rgb(138, 148, 166)');
        const typeIcon = typeChip.querySelector('[data-icon="code"]') as SVGElement;
        expect(typeIcon.style.color).toBe('rgb(138, 148, 166)');
    });
});

describe('machine (位置) chip', () => {
    const machines: RemoteMachineOption[] = [
        { grantId: 'gb', machineName: 'B机', online: true, operate: true },
        { grantId: 'gv', machineName: 'V机', online: true, operate: false },
        { grantId: 'go', machineName: 'O机', online: false, operate: true },
    ];

    it('is hidden when no controlled machine is available', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { variant: 'bare', defaultExpanded: true });
        expect(screen.queryByTestId('task-config-chip-machine')).toBeNull();
        renderBar(defaultTaskDraft(), vi.fn(), { variant: 'bare', defaultExpanded: true, remoteMachines: [] });
        expect(screen.queryByTestId('task-config-chip-machine')).toBeNull();
    });

    it('shows 本机 by default and lists remote machines with states', async () => {
        renderStatefulBar(undefined, { variant: 'bare', defaultExpanded: true, remoteMachines: machines });
        const chip = screen.getByTestId('task-config-chip-machine');
        expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('本机');
        fireEvent.click(chip);
        const popover = await screen.findByTestId('task-config-popover-machine');
        expect(popover.textContent).toContain('本机');
        expect(popover.textContent).toContain('B机');
        expect(popover.textContent).toContain('V机');
        expect(popover.textContent).toContain('O机');
        // 离线/仅查看不可选：行内给出原因
        expect(popover.textContent).toContain('离线');
        expect(popover.textContent).toContain('仅查看');
    });

    it('selecting a machine shows its name and locks non-remote-capable chips', async () => {
        renderStatefulBar(undefined, { variant: 'bare', defaultExpanded: true, remoteMachines: machines });
        fireEvent.click(screen.getByTestId('task-config-chip-machine'));
        fireEvent.click(await screen.findByTestId('machine-item-gb'));
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('B机');
        });
        // 远程目标仍保持默认一行：模型/运行时段不自动展开。
        expect(screen.queryByTestId('task-config-chip-window')).toBeNull();
        expect(screen.getByTestId('task-config-more').getAttribute('data-customized')).toBe('false');
        // 工作空间锁定且不再开弹层；运行时段点开「更多」后同样锁定。
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
        openMoreSettings();
        fireEvent.click(screen.getByTestId('task-config-chip-window'));
        expect(screen.queryByTestId('task-config-popover-window')).toBeNull();
        // 专家 chip 也不可开
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        expect(screen.queryByTestId('task-config-popover-expert')).toBeNull();
        // 但位置 chip 仍可切回本机
        fireEvent.click(screen.getByTestId('task-config-chip-machine'));
        fireEvent.click(await screen.findByTestId('machine-item-local'));
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('本机');
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        await screen.findByTestId('task-config-popover-workspace');
    });

    it('shows 云端 after 本机 when cloud tasks are enabled, and does not lock the other chips', async () => {
        publishCloudTaskPlace({ enabled: true, selected: false });
        renderStatefulBar(undefined, { variant: 'bare', defaultExpanded: true, remoteMachines: machines });
        fireEvent.click(screen.getByTestId('task-config-chip-machine'));
        const popover = await screen.findByTestId('task-config-popover-machine');
        const local = popover.querySelector('[data-testid="machine-item-local"]');
        const cloud = popover.querySelector('[data-testid="machine-item-cloud"]');
        const remote = popover.querySelector('[data-testid="machine-item-gb"]');
        expect(local).toBeTruthy();
        expect(cloud).toBeTruthy();
        expect(remote).toBeTruthy();
        expect(popover.innerHTML.indexOf('machine-item-local')).toBeLessThan(popover.innerHTML.indexOf('machine-item-cloud'));
        expect(popover.innerHTML.indexOf('machine-item-cloud')).toBeLessThan(popover.innerHTML.indexOf('machine-item-gb'));
        fireEvent.click(cloud!);
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('云端');
        });
        fireEvent.click(screen.getByTestId('task-config-chip-expert'));
        expect(await screen.findByTestId('task-config-popover-expert')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-config-chip-workflow'));
        expect(await screen.findByTestId('task-config-popover-workflow')).toBeTruthy();
    });

    it('hides 云端 when cloud tasks are not enabled', async () => {
        renderStatefulBar(undefined, { variant: 'bare', defaultExpanded: true, remoteMachines: machines });
        fireEvent.click(screen.getByTestId('task-config-chip-machine'));
        const popover = await screen.findByTestId('task-config-popover-machine');
        expect(popover.querySelector('[data-testid="machine-item-cloud"]')).toBeNull();
        expect(popover.textContent).toContain('本机');
    });

    it('shows the location chip for cloud alone, with no remote machines', () => {
        publishCloudTaskPlace({ enabled: true, selected: false });
        renderBar(withTaskPlace(defaultTaskDraft(), 'cloud'), vi.fn(), { variant: 'bare', defaultExpanded: true, remoteMachines: [] });
        expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('云端');
    });

    it('cloud place: workspace chip shows 云端 read-only, tooltip carries the server info', () => {
        publishCloudTaskPlace({ enabled: true, selected: false });
        renderBar(withTaskPlace(defaultTaskDraft(), 'cloud'), vi.fn(), {
            variant: 'bare',
            defaultExpanded: true,
            remoteMachines: [],
            cloudServerLabel: '私有 maclawsrv · my-srv · 10.0.0.8',
        });
        const chip = screen.getByTestId('task-config-chip-workspace');
        expect(screen.getByTestId('task-config-chip-workspace-value').textContent).toBe('云端');
        expect(chip.getAttribute('title')).toBe('云端服务器：私有 maclawsrv · my-srv · 10.0.0.8');
        // 只读展示：点击不开工作空间弹层
        fireEvent.click(chip);
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
    });

    it('cloud place without server info falls back to a generic cloud tooltip', () => {
        publishCloudTaskPlace({ enabled: true, selected: false });
        renderBar(withTaskPlace(defaultTaskDraft(), 'cloud'), vi.fn(), { variant: 'bare', defaultExpanded: true, remoteMachines: [] });
        const chip = screen.getByTestId('task-config-chip-workspace');
        expect(chip.getAttribute('title')).toBe('任务在云端服务器上执行');
    });

    it('view-only machine cannot be picked', async () => {
        renderStatefulBar(undefined, { variant: 'bare', defaultExpanded: true, remoteMachines: machines });
        fireEvent.click(screen.getByTestId('task-config-chip-machine'));
        fireEvent.click(await screen.findByTestId('machine-item-gv'));
        await act(async () => {});
        expect(screen.getByTestId('task-config-chip-machine-value').textContent).toBe('本机');
    });

    it('a machine draft survives draft normalization', () => {
        const draft = withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' });
        expect(draft.machine?.grantId).toBe('gb');
        expect(draft.expertId).toBeNull();
        expect(draft.workflowTemplateId).toBeNull();
        expect(draft.workspace.kind).toBe('local');
        expect(draft.runWindow?.mode).toBe('immediate');
    });

    it('withMachineWorkDir sets and clears the remote working directory', () => {
        const draft = withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' });
        const withDir = withMachineWorkDir(draft, '  D:/remote/repo  ');
        expect(withDir.machine?.workDir).toBe('D:/remote/repo');
        expect(withMachineWorkDir(withDir, '  ').machine?.workDir).toBeUndefined();
        // no machine target → no-op
        expect(withMachineWorkDir(defaultTaskDraft(), 'D:/x').machine).toBeNull();
    });

    it('re-picking the same machine keeps its chosen workDir; another machine does not', () => {
        const draft = withMachineWorkDir(
            withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' }),
            'D:/remote/repo',
        );
        const reselected = withMachine(draft, { grantId: 'gb', machineName: 'B机' });
        expect(reselected.machine?.workDir).toBe('D:/remote/repo');
        const switched = withMachine(draft, { grantId: 'gc', machineName: 'C机' });
        expect(switched.machine?.workDir).toBeUndefined();
    });
});

describe('remote working directory (远控目录) picker', () => {
    const machines: RemoteMachineOption[] = [
        { grantId: 'gb', machineName: 'B机', online: true, operate: true },
    ];
    const listing = {
        path: 'D:/work',
        parent: 'D:/',
        home: 'C:/Users/b',
        default_dir: 'D:/work',
        roots: ['C:\\', 'D:\\'],
        dirs: [{ name: 'repo', path: 'D:/work/repo' }, { name: 'docs', path: 'D:/work/docs' }],
    };

    it('workspace chip opens the remote dir browser instead of staying locked', async () => {
        const onListRemoteDirs = vi.fn(async () => listing);
        renderStatefulBar(withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' }), {
            variant: 'bare', defaultExpanded: true, remoteMachines: machines, onListRemoteDirs,
        });
        expect(screen.getByTestId('task-config-chip-workspace-value').textContent).toBe('对方电脑默认');
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        await screen.findByTestId('task-config-popover-remote-dir');
        // local workspace picker must not render for a machine target
        expect(screen.queryByTestId('task-config-popover-workspace')).toBeNull();
        await waitFor(() => expect(screen.getByTestId('remote-dir-repo')).toBeTruthy());
        expect(onListRemoteDirs).toHaveBeenCalledWith('gb', '');
        // descend into a subdirectory
        fireEvent.click(screen.getByTestId('remote-dir-repo'));
        await waitFor(() => expect(onListRemoteDirs).toHaveBeenCalledWith('gb', 'D:/work/repo'));
    });

    it('selecting a browsed folder puts it on the chip; 默认 clears it', async () => {
        const onListRemoteDirs = vi.fn(async () => listing);
        renderStatefulBar(withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' }), {
            variant: 'bare', defaultExpanded: true, remoteMachines: machines, onListRemoteDirs,
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        await screen.findByTestId('remote-dir-use-current');
        fireEvent.click(screen.getByTestId('remote-dir-use-current'));
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-workspace-value').textContent).toBe('D:/work');
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        fireEvent.click(await screen.findByTestId('remote-dir-default'));
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-workspace-value').textContent).toBe('对方电脑默认');
        });
    });

    it('typed path navigates and a list error stays visible', async () => {
        const onListRemoteDirs = vi.fn(async (_grantId: string, path: string) => {
            if (path === 'D:/missing') throw new Error('没有找到这个目录');
            return listing;
        });
        renderStatefulBar(withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' }), {
            variant: 'bare', defaultExpanded: true, remoteMachines: machines, onListRemoteDirs,
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        await screen.findByTestId('remote-dir-use-current');
        const input = screen.getByTestId('remote-dir-path-input');
        fireEvent.change(input, { target: { value: 'D:/missing' } });
        fireEvent.keyDown(input, { key: 'Enter' });
        await screen.findByTestId('remote-dir-error');
        expect(onListRemoteDirs).toHaveBeenCalledWith('gb', 'D:/missing');
    });

    it('the manual row selects a typed path directly (new folder not yet on disk)', async () => {
        const onListRemoteDirs = vi.fn(async () => listing);
        renderStatefulBar(withMachine(defaultTaskDraft(), { grantId: 'gb', machineName: 'B机' }), {
            variant: 'bare', defaultExpanded: true, remoteMachines: machines, onListRemoteDirs,
        });
        fireEvent.click(screen.getByTestId('task-config-chip-workspace'));
        await screen.findByTestId('remote-dir-use-current');
        const input = screen.getByTestId('remote-dir-path-input');
        fireEvent.change(input, { target: { value: 'D:/work/newproj' } });
        // Manual row appears only while the typed path differs from the browsed one.
        const manual = await screen.findByTestId('remote-dir-manual');
        expect(onListRemoteDirs).not.toHaveBeenCalledWith('gb', 'D:/work/newproj');
        fireEvent.click(manual);
        await waitFor(() => {
            expect(screen.getByTestId('task-config-chip-workspace-value').textContent).toBe('D:/work/newproj');
        });
    });
});

describe('TaskConfigBar model chip', () => {
    afterEach(() => cleanup());

    const catalog = {
        providers: [
            { id: 'devin', name: 'Devin', model: 'swe-2-max', models: ['swe-2-max', 'other-model'] },
            { id: 'local', name: 'Local', model: 'coder', models: ['coder'] },
        ],
        chat: { providerId: 'devin', providerName: 'Devin', model: 'swe-2-max' },
        coding: { providerId: 'local', providerName: 'Local', model: 'coder' },
    };

    it('stays collapsed while the task follows model assignment', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { modelCatalog: catalog });
        expect(screen.getByTestId('task-config-collapsed')).toBeTruthy();
        expect(screen.queryByTestId('task-config-chip-model')).toBeNull();
        expect(screen.queryByTestId('task-config-more')).toBeNull();
    });

    it('shows the assignment for the task type and pins a different model', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { defaultExpanded: true, modelCatalog: catalog });
        expect(screen.queryByTestId('task-config-chip-model')).toBeNull();
        openMoreSettings();
        const chip = screen.getByTestId('task-config-chip-model');
        expect(chip.textContent).toContain('跟随分配');
        expect(chip.textContent).toContain('Devin');
        expect(chip.textContent).toContain('swe-2-max');
        fireEvent.click(chip);
        expect(screen.getByTestId('task-model-popover')).toBeTruthy();
        fireEvent.click(screen.getByTestId('task-model-provider-local'));
        expect(onChange).not.toHaveBeenCalled();
        fireEvent.click(screen.getByTestId('task-model-option-coder'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmProviderId: 'local',
            llmModel: 'coder',
        }));
        expect(screen.queryByTestId('task-model-coding-follow')).toBeNull();
    });

    it('clears the pin when the chosen pair is the assignment', () => {
        const onChange = vi.fn();
        renderBar(defaultTaskDraft(), onChange, { defaultExpanded: true, modelCatalog: catalog });
        openMoreSettings();
        fireEvent.click(screen.getByTestId('task-config-chip-model'));
        fireEvent.click(screen.getByTestId('task-model-option-swe-2-max'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmProviderId: '',
            llmModel: '',
        }));
    });

    it('shows a pin as this task and can return to the assignment', () => {
        const onChange = vi.fn();
        const draft = { ...defaultTaskDraft(), llmProviderId: 'local', llmModel: 'coder' };
        renderBar(draft, onChange, { modelCatalog: catalog });
        const chip = screen.getByTestId('task-config-chip-model');
        expect(chip.textContent).toContain('Local');
        expect(chip.textContent).toContain('coder');
        expect(chip.textContent).not.toContain('跟随分配');
        fireEvent.click(chip);
        fireEvent.click(screen.getByTestId('task-model-follow'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmProviderId: '',
            llmModel: '',
        }));
    });

    it('locks the model chip for a task on another computer', () => {
        const onChange = vi.fn();
        const draft = withMachine(defaultTaskDraft(), { grantId: 'g1', machineName: 'office' });
        renderBar(draft, onChange, {
            modelCatalog: catalog,
            remoteMachines: [{ grantId: 'g1', machineName: 'office', online: true, operate: true }],
        });
        expect(screen.queryByTestId('task-config-chip-model')).toBeNull();
        openMoreSettings();
        const chip = screen.getByTestId('task-config-chip-model');
        expect(chip.textContent).toContain('对方电脑');
        expect(chip.getAttribute('title')).toContain('不可配置');
        fireEvent.click(chip);
        expect(screen.queryByTestId('task-model-popover')).toBeNull();
        expect(onChange).not.toHaveBeenCalled();
    });

    it('opens the extra row for a scheduled window, and Less can hide it again', () => {
        renderBar({
            ...defaultTaskDraft(),
            runWindow: { mode: 'scheduled', startAt: '2099-03-01T02:00', endAt: '' },
        }, vi.fn(), { defaultExpanded: true });
        expect(screen.getByTestId('task-config-chip-window').textContent).toContain('03-01 02:00');
        expect(screen.getByTestId('task-config-advanced').contains(screen.getByTestId('task-config-chip-window'))).toBe(true);
        fireEvent.click(screen.getByTestId('task-config-more'));
        expect(screen.queryByTestId('task-config-chip-window')).toBeNull();
        const hidden = screen.getByTestId('task-config-more');
        expect(hidden.getAttribute('aria-expanded')).toBe('false');
        expect(hidden.getAttribute('data-customized')).toBe('true');
        expect(hidden.getAttribute('title')).toContain('已设置');
        expect(screen.getByTestId('task-config-primary').querySelector('[data-testid="task-config-chip-type"]')).toBeTruthy();
    });

    it('uses English More / Less when lang is en', () => {
        renderBar(defaultTaskDraft(), vi.fn(), { defaultExpanded: true, lang: 'en' });
        const more = screen.getByTestId('task-config-more');
        expect(more.textContent).toContain('More');
        fireEvent.click(more);
        expect(screen.getByTestId('task-config-more').textContent).toContain('Less');
    });

    it('keeps a pin when the task type changes', () => {
        const onChange = vi.fn();
        const draft = { ...defaultTaskDraft(), llmProviderId: 'local', llmModel: 'coder' };
        renderBar(draft, onChange, { modelCatalog: catalog });
        fireEvent.click(screen.getByTestId('task-config-chip-type'));
        fireEvent.click(screen.getByTestId('type-item-coding'));
        const next = onChange.mock.calls[0][0];
        expect(next.taskType).toBe('coding');
        expect(next.llmProviderId).toBe('local');
        expect(next.llmModel).toBe('coder');
    });

    it('shows review and coding in the same menu and keeps an effective coding pair as a follow', () => {
        const onChange = vi.fn();
        const codingCatalog = {
            ...catalog,
            providers: [
                { id: 'devin', name: 'Devin', model: 'swe-2-max', models: ['swe-2-max'] },
                { id: 'local', name: 'Local', model: 'coder', models: ['coder', 'other-coder'] },
            ],
            codingImplement: { providerId: 'local', providerName: 'Local', model: 'coder' },
        };
        const draft = withTaskType(defaultTaskDraft(), 'coding');
        renderBar(draft, onChange, { defaultExpanded: true, modelCatalog: codingCatalog });
        openMoreSettings();
        const chip = screen.getByTestId('task-config-chip-model');
        expect(chip.textContent).toContain('跟随分配');
        expect(chip.textContent).toContain('Local');
        expect(chip.textContent).toContain('coder');
        expect(chip.textContent).not.toContain('other-coder');
        fireEvent.click(chip);
        const menu = screen.getByTestId('task-model-popover');
        expect(menu.textContent).toContain('审查');
        expect(menu.textContent).toContain('编码');
        expect(screen.getByTestId('task-model-follow').textContent).toContain('与编码相同');
        expect(screen.getByTestId('task-model-coding-follow').textContent).toContain('使用模型分配');
        fireEvent.click(screen.getByTestId('task-model-coding-option-coder'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmCodingProviderId: '',
            llmCodingModel: '',
        }));

        onChange.mockClear();
        fireEvent.click(screen.getByTestId('task-config-chip-model'));
        fireEvent.click(screen.getByTestId('task-model-coding-option-other-coder'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmCodingProviderId: 'local',
            llmCodingModel: 'other-coder',
        }));
    });

    it('shows 使用模型分配 selected on an empty coding pin, and pins a different coding model', () => {
        const onChange = vi.fn();
        const codingCatalog = {
            ...catalog,
            providers: [
                { id: 'local', name: 'Local', model: 'review-model', models: ['review-model', 'coder-model'] },
            ],
            coding: { providerId: 'local', providerName: 'Local', model: 'review-model' },
            codingImplement: { providerId: 'local', providerName: 'Local', model: 'coder-model' },
        };
        renderBar(withTaskType(defaultTaskDraft(), 'coding'), onChange, { defaultExpanded: true, modelCatalog: codingCatalog });
        openMoreSettings();
        fireEvent.click(screen.getByTestId('task-config-chip-model'));
        const follow = screen.getByTestId('task-model-coding-follow');
        // Empty coding pin: 使用模型分配 selected, showing the assignment's
        // coding model. The review row upgrade (review-model) is not the
        // coding slot's concern.
        expect(follow.textContent).toContain('使用模型分配');
        expect(follow.textContent).toContain('coder-model');
        expect(follow.textContent).not.toContain('review-model');
        expect(follow.style.fontWeight).toBe('600');
        expect(screen.getByTestId('task-model-coding-option-review-model').style.fontWeight).toBe('400');
        fireEvent.click(follow);
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmCodingProviderId: '',
            llmCodingModel: '',
        }));

        onChange.mockClear();
        fireEvent.click(screen.getByTestId('task-config-chip-model'));
        fireEvent.click(screen.getByTestId('task-model-coding-option-review-model'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmCodingProviderId: 'local',
            llmCodingModel: 'review-model',
        }));

        onChange.mockClear();
        fireEvent.click(screen.getByTestId('task-config-chip-model'));
        fireEvent.click(screen.getByTestId('task-model-coding-option-coder-model'));
        expect(onChange).toHaveBeenCalledWith(expect.objectContaining({
            llmCodingProviderId: '',
            llmCodingModel: '',
        }));
    });

    it('names both models on the same chip when coding differs from review', () => {
        const draft = withTaskCodingModel(withTaskType(defaultTaskDraft(), 'coding'), 'devin', 'swe-2-max');
        renderBar(draft, vi.fn(), { modelCatalog: catalog });
        const chip = screen.getByTestId('task-config-chip-model');
        expect(chip.textContent).toContain('Local');
        expect(chip.textContent).toContain('coder');
        expect(chip.textContent).toContain('Devin');
        expect(chip.textContent).toContain('swe-2-max');
        expect(chip.textContent).not.toContain('跟随分配');
        expect(chip.getAttribute('title')).toContain('Devin');
        expect(chip.getAttribute('title')).toContain('swe-2-max');
        expect(chip.getAttribute('title')).toContain('默认来自模型分配');
    });
});
