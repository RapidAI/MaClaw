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
    listScheduledTasksMock,
    eventsOnMock,
} = vi.hoisted(() => ({
    renameTaskMock: vi.fn(),
    deleteTaskMock: vi.fn(),
    stopTaskMock: vi.fn(),
    cancelSessionMock: vi.fn(),
    listScheduledTasksMock: vi.fn(),
    eventsOnMock: vi.fn((..._args: unknown[]) => vi.fn()),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    RenameTask: (...args: unknown[]) => renameTaskMock(...args),
    DeleteTask: (...args: unknown[]) => deleteTaskMock(...args),
    BubaoStopTask: (...args: unknown[]) => stopTaskMock(...args),
    CancelAIAssistantSessionForSession: (...args: unknown[]) => cancelSessionMock(...args),
    ListScheduledTasks: (...args: unknown[]) => listScheduledTasksMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (...args: unknown[]) => eventsOnMock(...args),
    EventsOff: vi.fn(),
}));

const KB_PATH = 'D:/work/tasks/kb';

function renderBoard(options: {
    catalog?: Array<{ name?: string; project_path?: string }>;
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

describe('布宝工作台 任务记录行的动作', () => {
    beforeEach(() => {
        resetStewardForTests();
        renameTaskMock.mockReset();
        deleteTaskMock.mockReset();
        stopTaskMock.mockReset();
        cancelSessionMock.mockReset();
        listScheduledTasksMock.mockReset();
        listScheduledTasksMock.mockResolvedValue([]);
        renameTaskMock.mockResolvedValue('新的名字');
        deleteTaskMock.mockResolvedValue(undefined);
        stopTaskMock.mockResolvedValue({});
        cancelSessionMock.mockResolvedValue('');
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
        expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/kb');
    });

    it('暂停：不是 MCP 任务时，会话那一轮照样停', async () => {
        stopTaskMock.mockRejectedValue(new Error('没有找到这个任务'));
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        expect(cancelSessionMock).toHaveBeenCalledWith('desktop-user:D:/work/tasks/kb');
    });

    it('暂停后板面自己的那一行跟着翻成已暂停', async () => {
        // 布宝交待出去的那一件在板面上另有一行。用户自己停掉它以后，watcher
        // 已经不再盯着它 —— 板面那一行不能还写着「进行中」。
        const { task } = commitStewardPlan({
            kind: 'create_task',
            needsConfirm: false,
            goal: '把知识库同步脚本跑一遍',
            hostAuthored: false,
            reply: '',
            mode: 'coding_dev',
            location: '',
            place: 'local',
            name: '知识库同步脚本',
        }, { confirmed: true, files: [] });
        expect(task).toBeTruthy();
        if (!task) return;
        attachStewardProjectPath(task.id, KB_PATH);
        applyStewardTaskStatus(task.id, '进行中');
        renderBoard({ livePaths: [KB_PATH] });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-pause'));
        });
        const row = getStewardTasks().find((item) => item.id === task.id);
        expect(row?.status).toBe('已暂停');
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
        const dialog = screen.getByRole('dialog');
        const dangerBtn = dialog.querySelector('.custom-dialog__footer button.btn-danger');
        if (!dangerBtn) throw new Error('record delete dialog danger button missing');
        await act(async () => {
            fireEvent.click(dangerBtn);
        });
        expect(deleteTaskMock).toHaveBeenCalledWith(KB_PATH);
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
        const footer = dialog.querySelector('.custom-dialog__footer');
        if (!footer) throw new Error('record delete dialog footer missing');
        const dangerBtn = footer.querySelector('button.btn-danger');
        if (!dangerBtn) throw new Error('record delete dialog danger button missing');
        await act(async () => {
            fireEvent.click(dangerBtn);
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
            fireEvent.click(cancelBtn);
        });
        expect(deleteTaskMock).not.toHaveBeenCalled();
    });
});
