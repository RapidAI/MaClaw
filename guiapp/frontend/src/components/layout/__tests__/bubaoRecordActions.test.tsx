// @vitest-environment jsdom
// 任务记录行的三个动作：重命名（行内输入框）、暂停（只给进行中的行）、
// 删除（要过确认框）。动作都落在真实的任务目录上 —— 没有目录的记录动不了。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { DialogProvider } from '../../CustomDialog';
import { BubaoBoardPanel } from '../BubaoBoardPanel';
import {
    applyStewardTaskStatus,
    attachStewardProjectPath,
    commitStewardPlan,
    getStewardTasks,
    resetStewardForTests,
} from '../bubaoSteward';

const {
    renameTaskMock,
    deleteTaskMock,
    stopTaskMock,
    cancelSessionMock,
    getDataDirMock,
    listScheduledTasksMock,
    eventsOnMock,
} = vi.hoisted(() => ({
    renameTaskMock: vi.fn(),
    deleteTaskMock: vi.fn(),
    stopTaskMock: vi.fn(),
    cancelSessionMock: vi.fn(),
    getDataDirMock: vi.fn(),
    listScheduledTasksMock: vi.fn(),
    eventsOnMock: vi.fn((..._args: unknown[]) => vi.fn()),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    RenameTask: (...args: unknown[]) => renameTaskMock(...args),
    DeleteTask: (...args: unknown[]) => deleteTaskMock(...args),
    BubaoStopTask: (...args: unknown[]) => stopTaskMock(...args),
    CancelAIAssistantSessionForSession: (...args: unknown[]) => cancelSessionMock(...args),
    GetDataDir: (...args: unknown[]) => getDataDirMock(...args),
    ListScheduledTasks: (...args: unknown[]) => listScheduledTasksMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (...args: unknown[]) => eventsOnMock(...args),
    EventsOff: vi.fn(),
}));

const DATA_DIR = 'C:/Users/test/.maclaw/data';
/** 托管任务目录：<数据目录>/tasks 下面 —— 删的时候整目录删掉。 */
const KB_PATH = 'C:/Users/test/.maclaw/data/tasks/kb-1700000000000';
/** 用户自己存下来的项目：不是托管目录，删除只摘记录。 */
const OWN_PATH = 'D:/work/my-project';

function renderBoard(options: {
    catalog?: Array<{ name?: string; project_path?: string; tags?: string[] }>;
    livePaths?: string[];
} = {}) {
    return render(
        <DialogProvider>
            <BubaoBoardPanel
                lang="zh"
                rows={[]}
                catalog={options.catalog || [{ name: '知识库 macmini 信息', project_path: KB_PATH }]}
                livePaths={options.livePaths}
                onActivate={() => {}}
                onRemove={() => {}}
            />
        </DialogProvider>,
    );
}

/** 布宝自己交待出去的那一行：挂在某个目录上，状态由测试定。 */
function arrangeRow(name: string, path: string, status: string): string {
    const { task } = commitStewardPlan({
        kind: 'create_task',
        needsConfirm: false,
        goal: `把${name}跑一遍`,
        hostAuthored: false,
        reply: '',
        mode: 'coding_dev',
        location: '',
        place: 'local',
        name,
    }, { confirmed: true, files: [] });
    if (!task) throw new Error('steward task missing');
    attachStewardProjectPath(task.id, path);
    applyStewardTaskStatus(task.id, status);
    return task.id;
}

function dangerButton(): HTMLElement {
    const dialog = screen.getByRole('dialog');
    const button = dialog.querySelector('.custom-dialog__footer button.btn-danger');
    if (!button) throw new Error('record delete dialog danger button missing');
    return button as HTMLElement;
}

describe('布宝工作台 任务记录行的动作', () => {
    beforeEach(() => {
        resetStewardForTests();
        renameTaskMock.mockReset();
        deleteTaskMock.mockReset();
        stopTaskMock.mockReset();
        cancelSessionMock.mockReset();
        getDataDirMock.mockReset();
        listScheduledTasksMock.mockReset();
        listScheduledTasksMock.mockResolvedValue([]);
        renameTaskMock.mockResolvedValue('新的名字');
        deleteTaskMock.mockResolvedValue(undefined);
        stopTaskMock.mockResolvedValue({});
        cancelSessionMock.mockResolvedValue('');
        getDataDirMock.mockResolvedValue(DATA_DIR);
    });

    afterEach(() => {
        cleanup();
    });

    it('给进行中的记录行补上重命名、暂停、删除', () => {
        renderBoard({ livePaths: [KB_PATH] });
        expect(screen.getByTestId('bubao-record-rename')).toBeTruthy();
        expect(screen.getByTestId('bubao-record-pause')).toBeTruthy();
        expect(screen.getByTestId('bubao-record-delete')).toBeTruthy();
    });

    it('没在跑的记录行不给暂停', () => {
        renderBoard();
        expect(screen.getByTestId('bubao-record-rename')).toBeTruthy();
        expect(screen.getByTestId('bubao-record-delete')).toBeTruthy();
        expect(screen.queryByTestId('bubao-record-pause')).toBeNull();
    });

    it('没有任务目录的记录动不了', () => {
        renderBoard({ catalog: [{ name: '只有名字的一件事' }] });
        expect(screen.getByTestId('bubao-record')).toBeTruthy();
        expect(screen.queryByTestId('bubao-record-rename')).toBeNull();
        expect(screen.queryByTestId('bubao-record-delete')).toBeNull();
        expect(screen.queryByTestId('bubao-record-pause')).toBeNull();
    });

    it('行内改名：Enter 保存新名字', async () => {
        renderBoard();
        fireEvent.click(screen.getByTestId('bubao-record-rename'));
        const input = screen.getByTestId('bubao-record-rename-input') as HTMLInputElement;
        expect(input.value).toBe('知识库 macmini 信息');
        fireEvent.change(input, { target: { value: '新的名字' } });
        await act(async () => {
            fireEvent.keyDown(input, { key: 'Enter' });
        });
        expect(renameTaskMock).toHaveBeenCalledWith(KB_PATH, '新的名字');
        expect(screen.queryByTestId('bubao-record-rename-input')).toBeNull();
    });

    it('行内改名：清空后保存等于恢复自动名', async () => {
        renderBoard();
        fireEvent.click(screen.getByTestId('bubao-record-rename'));
        const input = screen.getByTestId('bubao-record-rename-input');
        fireEvent.change(input, { target: { value: '   ' } });
        await act(async () => {
            fireEvent.keyDown(input, { key: 'Enter' });
        });
        expect(renameTaskMock).toHaveBeenCalledWith(KB_PATH, '');
    });

    it('行内改名：Esc 取消，不动后端', async () => {
        renderBoard();
        fireEvent.click(screen.getByTestId('bubao-record-rename'));
        const input = screen.getByTestId('bubao-record-rename-input');
        fireEvent.change(input, { target: { value: '算了' } });
        await act(async () => {
            fireEvent.keyDown(input, { key: 'Escape' });
        });
        expect(renameTaskMock).not.toHaveBeenCalled();
        expect(screen.queryByTestId('bubao-record-rename-input')).toBeNull();
    });

    it('暂停：MCP 那一轮和会话那一轮都停', async () => {
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        expect(stopTaskMock).toHaveBeenCalledWith(KB_PATH);
        expect(cancelSessionMock).toHaveBeenCalledWith(`desktop-user:${KB_PATH}`);
    });

    it('暂停：不是 MCP 任务时，会话那一轮照样停', async () => {
        stopTaskMock.mockRejectedValue(new Error('没有找到这个任务'));
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        expect(cancelSessionMock).toHaveBeenCalledWith(`desktop-user:${KB_PATH}`);
    });

    it('暂停后板面自己的那一行跟着翻成已暂停', async () => {
        // 布宝交待出去的那一件在板面上另有一行。用户自己停掉它以后，watcher
        // 已经不再盯着它 —— 板面那一行不能还写着「进行中」。
        const id = arrangeRow('知识库同步脚本', KB_PATH, '进行中');
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        const row = getStewardTasks().find((item) => item.id === id);
        expect(row?.status).toBe('已暂停');
    });

    it('暂停停不掉：不写「已暂停」，把失败说出来', async () => {
        stopTaskMock.mockRejectedValue(new Error('没有找到这个任务'));
        cancelSessionMock.mockRejectedValue(new Error('AI assistant not initialized'));
        const id = arrangeRow('知识库同步脚本', KB_PATH, '进行中');
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        // 那一轮还在跑，行上的状态词不能说「已暂停」。
        const row = getStewardTasks().find((item) => item.id === id);
        expect(row?.status).toBe('进行中');
        const dialog = screen.getByRole('dialog');
        expect(dialog.textContent).toContain('没能暂停');
    });

    it('暂停只翻正在跑的那一行：同一个目录下的历史行不动', async () => {
        const live = arrangeRow('正在跑的那一件', KB_PATH, '进行中');
        const history = arrangeRow('早先做完的那一件', KB_PATH, '已完成');
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        expect(getStewardTasks().find((item) => item.id === live)?.status).toBe('已暂停');
        // 已经落地的那一行是历史：翻它等于改写过去发生的事。
        expect(getStewardTasks().find((item) => item.id === history)?.status).toBe('已完成');
    });

    it('改完名再点删除：改名不能把删除作废', async () => {
        renderBoard();
        fireEvent.click(screen.getByTestId('bubao-record-rename'));
        const input = screen.getByTestId('bubao-record-rename-input');
        fireEvent.change(input, { target: { value: '新名字' } });
        // 真浏览器里点别的按钮就是这个顺序：先失焦（存一次名），再落点击。
        await act(async () => {
            fireEvent.focusOut(input);
        });
        expect(renameTaskMock).toHaveBeenCalledWith(KB_PATH, '新名字');
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        await act(async () => {
            fireEvent.click(dangerButton());
        });
        expect(deleteTaskMock).toHaveBeenCalledWith(KB_PATH);
    });

    it('删除：先停掉还在跑的那一轮，再删', async () => {
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        await act(async () => {
            fireEvent.click(dangerButton());
        });
        expect(stopTaskMock).toHaveBeenCalledWith(KB_PATH);
        expect(deleteTaskMock).toHaveBeenCalledWith(KB_PATH);
        // 顺序不能反：目录删了之后还在跑的那一轮会重新落盘。
        expect(stopTaskMock.mock.invocationCallOrder[0])
            .toBeLessThan(deleteTaskMock.mock.invocationCallOrder[0]);
    });

    it('删除：确认框问清楚了才删', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        // 确认框先问：没点头之前后端不能收到删除。
        expect(deleteTaskMock).not.toHaveBeenCalled();
        const dialog = screen.getByRole('dialog');
        // 文案得说清产出物一起没。
        expect(dialog.textContent).toContain('任务目录');
        expect(dialog.textContent).toContain('产出物');
        await act(async () => {
            fireEvent.click(dangerButton());
        });
        expect(deleteTaskMock).toHaveBeenCalledWith(KB_PATH);
    });

    it('删除：确认框取消就不删', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        const dialog = screen.getByRole('dialog');
        const footer = dialog.querySelector('.custom-dialog__footer');
        if (!footer) throw new Error('record delete dialog footer missing');
        const [cancelBtn] = Array.from(footer.querySelectorAll('button'));
        await act(async () => {
            fireEvent.click(cancelBtn as HTMLElement);
        });
        expect(deleteTaskMock).not.toHaveBeenCalled();
    });

    it('删除：确认框开着的时候这一行锁着', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        const button = screen.getByTestId('bubao-record-delete') as HTMLButtonElement;
        expect(button.disabled).toBe(true);
    });

    it('删除：不是托管目录的记录，不说产出物一起没', async () => {
        renderBoard({ catalog: [{ name: '我自己存的项目', project_path: OWN_PATH }] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        const dialog = screen.getByRole('dialog');
        expect(dialog.textContent).toContain('任务目录');
        // 用户自己的目录不会被删：不能把没发生的事说给他听。
        expect(dialog.textContent).not.toContain('产出物');
    });

    it('删除：远端任务说远端的产出物不动', async () => {
        renderBoard({
            catalog: [{ name: '远端那一件', project_path: KB_PATH, tags: ['remote_coding_dev', 'remote_host:10.0.0.1'] }],
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        const dialog = screen.getByRole('dialog');
        expect(dialog.textContent).toContain('远端机器上的产出物不动');
    });

    it('删除：远端任务但本地目录不在托管下，按「目录不动」说', async () => {
        // 后端删目录的判据是「路径在 <数据目录>/tasks 下面」。本地目录不在
        // 那儿，就别把远端那一套说成「本地目录一起删」。
        renderBoard({
            catalog: [{ name: '远端那一件', project_path: 'D:/remote/project', tags: ['remote_coding_dev'] }],
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        const dialog = screen.getByRole('dialog');
        expect(dialog.textContent).toContain('任务目录不动');
        expect(dialog.textContent).not.toContain('远端机器上的产出物不动');
    });

    it('删除：只从清单里摘掉的那一件，标题不叫「删除任务」', async () => {
        renderBoard({ catalog: [{ name: '我自己存的项目', project_path: OWN_PATH }] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        expect(screen.getByRole('dialog').textContent).toContain('从任务清单移除');
    });

    it('删除：读不到数据目录时按最坏的说', async () => {
        getDataDirMock.mockRejectedValue(new Error('data dir unavailable'));
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        // 宁可把话说重，也不能让用户以为产出物还在。
        expect(screen.getByRole('dialog').textContent).toContain('产出物');
    });

    it('删除：数据目录搬走以后按新的判，不拿旧值说', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        expect(screen.getByRole('dialog').textContent).toContain('产出物');
        // 取消，把这一行放开。
        const dialog = screen.getByRole('dialog');
        const footer = dialog.querySelector('.custom-dialog__footer');
        if (!footer) throw new Error('record delete dialog footer missing');
        const [cancelBtn] = Array.from(footer.querySelectorAll('button'));
        await act(async () => {
            fireEvent.click(cancelBtn as HTMLElement);
        });
        // 数据目录搬走了：同一个任务不再在托管目录下面。
        getDataDirMock.mockResolvedValue('D:/other/data');
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        expect(screen.getByRole('dialog').textContent).not.toContain('产出物');
    });

    it('删除：路径带 .. 段也按托管目录判', async () => {
        renderBoard({
            catalog: [{ name: '带点路径的任务', project_path: `${DATA_DIR}/tasks/../tasks/kb-1` }],
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        // 后端清理路径后再比；前端不清理就会把托管目录说成「目录不动」。
        expect(screen.getByRole('dialog').textContent).toContain('产出物');
    });

    it('删除：路径爬到根目录之上，不算托管目录', async () => {
        // 前端剥「..」段时会把盘符也剥掉，后端不会 —— 两边都判成「不是托管
        // 目录」，这条用例钉住前端这一侧。
        renderBoard({
            catalog: [{ name: '爬到根上的路径', project_path: `${DATA_DIR}/tasks/../../..` }],
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        expect(screen.getByRole('dialog').textContent).not.toContain('产出物');
    });

    it('删除：目录正好等于 tasks 根，不算托管目录', async () => {
        // 后端删目录要「严格在 tasks/ 之下」：根目录本身它不动，前端也不该
        // 把话说成产出物一起没。
        renderBoard({
            catalog: [{ name: '正好是根目录', project_path: `${DATA_DIR}/tasks` }],
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-delete'));
        });
        expect(screen.getByRole('dialog').textContent).not.toContain('产出物');
    });
});
