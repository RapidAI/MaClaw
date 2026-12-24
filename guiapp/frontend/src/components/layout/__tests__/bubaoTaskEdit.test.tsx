// @vitest-environment jsdom
// 任务记录行的「编辑信息」入口，和那个弹窗本身。
//
// 弹窗改的是这件活的信息（名字、说明、目录、模型、远端目标），保存走的是
// 后端那一个统一入口 —— 布宝改的和用户在面板上改的是同一件事。

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { DialogProvider } from '../../CustomDialog';
import { BubaoBoardPanel } from '../BubaoBoardPanel';

const {
    renameTaskMock,
    deleteTaskMock,
    stopTaskMock,
    cancelSessionMock,
    getDataDirMock,
    listScheduledTasksMock,
    dataReadMock,
    dataWriteMock,
    eventsOnMock,
} = vi.hoisted(() => ({
    renameTaskMock: vi.fn(),
    deleteTaskMock: vi.fn(),
    stopTaskMock: vi.fn(),
    cancelSessionMock: vi.fn(),
    getDataDirMock: vi.fn(),
    listScheduledTasksMock: vi.fn(),
    dataReadMock: vi.fn(),
    dataWriteMock: vi.fn(),
    eventsOnMock: vi.fn((..._args: unknown[]) => vi.fn()),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    RenameTask: (...args: unknown[]) => renameTaskMock(...args),
    DeleteTask: (...args: unknown[]) => deleteTaskMock(...args),
    BubaoStopTask: (...args: unknown[]) => stopTaskMock(...args),
    CancelAIAssistantSessionForSession: (...args: unknown[]) => cancelSessionMock(...args),
    GetDataDir: (...args: unknown[]) => getDataDirMock(...args),
    ListScheduledTasks: (...args: unknown[]) => listScheduledTasksMock(...args),
    BubaoDataRead: (...args: unknown[]) => dataReadMock(...args),
    BubaoDataWrite: (...args: unknown[]) => dataWriteMock(...args),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: (...args: unknown[]) => eventsOnMock(...args),
    EventsOff: vi.fn(),
}));

const DATA_DIR = 'C:/Users/test/.maclaw/data';
const KB_PATH = 'C:/Users/test/.maclaw/data/tasks/kb-1700000000000';

function renderBoard() {
    return render(
        <DialogProvider>
            <BubaoBoardPanel
                lang="zh"
                rows={[]}
                catalog={[{ name: '知识库 macmini 信息', project_path: KB_PATH }]}
                onActivate={() => {}}
                onRemove={() => {}}
            />
        </DialogProvider>,
    );
}

describe('布宝工作台 任务信息编辑', () => {
    beforeEach(() => {
        renameTaskMock.mockReset();
        deleteTaskMock.mockReset();
        stopTaskMock.mockReset();
        cancelSessionMock.mockReset();
        getDataDirMock.mockReset();
        listScheduledTasksMock.mockReset();
        dataReadMock.mockReset();
        dataWriteMock.mockReset();
        listScheduledTasksMock.mockResolvedValue([]);
        renameTaskMock.mockResolvedValue('新的名字');
        deleteTaskMock.mockResolvedValue(undefined);
        stopTaskMock.mockResolvedValue({});
        cancelSessionMock.mockResolvedValue('');
        getDataDirMock.mockResolvedValue(DATA_DIR);
        dataReadMock.mockResolvedValue({
            name: '知识库 macmini 信息',
            description: '把 macmini 上的知识库同步回来',
            working_dir: 'D:/work/macmini',
            provider: '官方',
            model: 'auto',
            ssh_host: '192.168.1.201',
            ssh_user: 'root',
            ssh_port: 22,
            ssh_work_dir: '/srv/data',
        });
        dataWriteMock.mockResolvedValue({ ok: true, message: '改好了。' });
    });

    afterEach(() => {
        cleanup();
    });

    it('记录行上多一个编辑信息的入口', () => {
        renderBoard();
        expect(screen.getByTestId('bubao-record-edit')).toBeTruthy();
    });

    it('点开编辑：先读回这一件活的信息', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        expect(dataReadMock).toHaveBeenCalledWith({ action: 'task.read', id: KB_PATH });
        const description = screen.getByTestId('bubao-task-edit-description') as HTMLTextAreaElement;
        expect(description.value).toBe('把 macmini 上的知识库同步回来');
    });

    it('保存：只把改过的字段送出去', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const description = screen.getByTestId('bubao-task-edit-description');
        fireEvent.change(description, { target: { value: '换个说法：把知识库同步回来' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        expect(dataWriteMock).toHaveBeenCalledWith({
            action: 'task.edit',
            id: KB_PATH,
            description: '换个说法：把知识库同步回来',
        });
    });

    it('保存失败：把后端的原话给用户看，不说成改好了', async () => {
        dataWriteMock.mockRejectedValue(new Error('工作目录改不了'));
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const description = screen.getByTestId('bubao-task-edit-description');
        fireEvent.change(description, { target: { value: '换个说法' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        const error = screen.getByTestId('bubao-task-edit-error');
        expect(error.textContent).toContain('工作目录改不了');
        // 弹窗还开着：没做成就不装作做完了。
        expect(screen.getByTestId('bubao-task-edit')).toBeTruthy();
    });

    it('改名字：送的是新名字（收了却不用，就是拿没改当改了）', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const name = screen.getByTestId('bubao-task-edit-name');
        fireEvent.change(name, { target: { value: '知识库 macmini 同步' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        expect(dataWriteMock).toHaveBeenCalledWith({
            action: 'task.edit',
            id: KB_PATH,
            name: '知识库 macmini 同步',
        });
    });

    it('只改端口：远端目标整组送（主机、用户、端口、远程目录）', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const port = screen.getByTestId('bubao-task-edit-ssh-port');
        fireEvent.change(port, { target: { value: '2222' } });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        expect(dataWriteMock).toHaveBeenCalledWith({
            action: 'task.edit',
            id: KB_PATH,
            ssh_host: '192.168.1.201',
            ssh_user: 'root',
            ssh_port: 2222,
            ssh_work_dir: '/srv/data',
        });
    });

    it('换了服务商：模型要重新选一个（半对的服务商/模型送不出去）', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const provider = screen.getByTestId('bubao-task-edit-provider');
        fireEvent.change(provider, { target: { value: '别家' } });
        const model = screen.getByTestId('bubao-task-edit-model') as HTMLInputElement;
        expect(model.value).toBe('');
        expect(screen.getByTestId('bubao-task-edit-pair-hint')).toBeTruthy();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        expect(dataWriteMock).not.toHaveBeenCalled();
    });

    it('一样都没改：不送后端', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-task-edit-save'));
        });
        expect(dataWriteMock).not.toHaveBeenCalled();
    });

    it('已有远端配置时自动展开远端目标，且按 Escape 可关闭弹窗', async () => {
        renderBoard();
        await act(async () => {
            fireEvent.click(screen.getByTestId('bubao-record-edit'));
        });
        const remote = screen.getByTestId('bubao-task-edit-remote') as HTMLDetailsElement;
        expect(remote.open).toBe(true);
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-task-edit')).toBeNull();
    });
});
