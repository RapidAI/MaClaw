// 布宝的数据管理面（前端这一层）。
//
// 这一层只做两件事：把目录读成好用的形状、把写请求拼对。
// 判断在后端 —— 布宝改的东西和用户在面板上改的是同一件事。

import { beforeEach, describe, expect, it, vi } from 'vitest';

const { catalogMock, readMock, writeMock } = vi.hoisted(() => ({
    catalogMock: vi.fn(),
    readMock: vi.fn(),
    writeMock: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    BubaoDataCatalog: (...args: unknown[]) => catalogMock(...args),
    BubaoDataRead: (...args: unknown[]) => readMock(...args),
    BubaoDataWrite: (...args: unknown[]) => writeMock(...args),
}));

import {
    bubaoDataActionNeedsConfirm,
    bubaoTaskEditDiff,
    bubaoTaskEditHasChanges,
    findBubaoDataAction,
    loadBubaoDataCatalog,
    readBubaoData,
    writeBubaoData,
} from '../bubaoDataManage';

const CATALOG = [
    {
        id: 'task',
        title: '任务',
        summary: '每一件活',
        actions: [
            { id: 'task.rename', domain: 'task', title: '改名', summary: '', requires_confirm: false, destructive: false },
            { id: 'task.delete', domain: 'task', title: '删除', summary: '', requires_confirm: true, destructive: true },
        ],
    },
    {
        id: 'memory',
        title: '记忆',
        summary: '记得的事',
        actions: [
            { id: 'memory.save', domain: 'memory', title: '加记忆', summary: '', requires_confirm: false, destructive: false },
        ],
    },
];

describe('布宝数据管理面', () => {
    beforeEach(() => {
        catalogMock.mockReset();
        readMock.mockReset();
        writeMock.mockReset();
        catalogMock.mockResolvedValue(CATALOG);
        readMock.mockResolvedValue({ items: [], count: 0 });
        writeMock.mockResolvedValue({ ok: true, message: '改好了。' });
    });

    it('读目录：空目录也认，不把它读成装了一堆东西', async () => {
        catalogMock.mockResolvedValue([]);
        expect(await loadBubaoDataCatalog()).toEqual([]);
    });

    it('读目录：拿到域和动作', async () => {
        const domains = await loadBubaoDataCatalog();
        expect(domains).toHaveLength(2);
        expect(domains[0].actions[0].id).toBe('task.rename');
    });

    it('找动作：登记的找得到，没登记的找不到', () => {
        expect(findBubaoDataAction(CATALOG, 'task.rename')?.title).toBe('改名');
        expect(findBubaoDataAction(CATALOG, 'task.explode')).toBeNull();
        expect(findBubaoDataAction(CATALOG, '')).toBeNull();
    });

    it('要确认的动作标着要确认；目录读不到时按要确认算', () => {
        expect(bubaoDataActionNeedsConfirm(CATALOG, 'task.delete')).toBe(true);
        expect(bubaoDataActionNeedsConfirm(CATALOG, 'task.rename')).toBe(false);
        // 目录读不到的时候宁可多问一趟：布宝不能替用户做主。
        expect(bubaoDataActionNeedsConfirm([], 'task.rename')).toBe(true);
    });

    it('读：把请求原样送下去', async () => {
        await readBubaoData({ action: 'task.read', id: 'C:/tmp/task' });
        expect(readMock).toHaveBeenCalledWith({ action: 'task.read', id: 'C:/tmp/task' });
    });

    it('写：把请求原样送下去', async () => {
        await writeBubaoData({ action: 'task.rename', id: 'C:/tmp/task', name: '新名字' });
        expect(writeMock).toHaveBeenCalledWith({ action: 'task.rename', id: 'C:/tmp/task', name: '新名字' });
    });

    it('改任务信息：没碰过的字段不进请求（用户没碰的字段不许被写空）', () => {
        const fields = bubaoTaskEditDiff(
            { name: '新名字', description: '换个说法', provider: '官方', model: 'auto' },
            { name: '旧名字', description: '原来的说法', provider: '官方', model: 'auto' },
        );
        expect(fields).toEqual({ name: '新名字', description: '换个说法' });
        expect(bubaoTaskEditHasChanges(fields)).toBe(true);
    });

    it('改任务信息：模型那对整组送（模型得配得上它的服务商）', () => {
        const fields = bubaoTaskEditDiff(
            { provider: '官方', model: '换个模型' },
            { provider: '官方', model: 'auto' },
        );
        expect(fields).toEqual({ provider: '官方', model: '换个模型' });
    });

    it('改任务信息：远端目标整组送（只改端口也得把整组带上）', () => {
        const fields = bubaoTaskEditDiff(
            { ssh_host: '192.168.1.201', ssh_user: 'root', ssh_port: 2222, ssh_work_dir: '/srv/data' },
            { ssh_host: '192.168.1.201', ssh_user: 'root', ssh_port: 22, ssh_work_dir: '/srv/data' },
        );
        expect(fields).toEqual({
            ssh_host: '192.168.1.201',
            ssh_user: 'root',
            ssh_port: 2222,
            ssh_work_dir: '/srv/data',
        });
    });

    it('改任务信息：一样都没改就说没有要改的', () => {
        const fields = bubaoTaskEditDiff(
            { name: '旧名字', provider: '官方', model: 'auto' },
            { name: '旧名字', provider: '官方', model: 'auto' },
        );
        expect(bubaoTaskEditHasChanges(fields)).toBe(false);
    });
});
