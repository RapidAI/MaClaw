// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { BubaoBoardPanel } from '../BubaoBoardPanel';
import type { BubaoLineView } from '../bubaoLine';
import type { StewardTask } from '../bubaoSteward';

const {
    bubaoLinesMock,
    lineCreateMock,
    lineUpdateMock,
    lineAssignMock,
} = vi.hoisted(() => ({
    bubaoLinesMock: vi.fn(),
    lineCreateMock: vi.fn(),
    lineUpdateMock: vi.fn(),
    lineAssignMock: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', async (importOriginal) => {
    const actual = await importOriginal<typeof import('../../../../wailsjs/go/main/App')>();
    return {
        ...actual,
        BubaoLines: (...args: unknown[]) => bubaoLinesMock(...args),
        BubaoLineCreate: (...args: unknown[]) => lineCreateMock(...args),
        BubaoLineUpdate: (...args: unknown[]) => lineUpdateMock(...args),
        BubaoLineAssignTask: (...args: unknown[]) => lineAssignMock(...args),
    };
});

function row(over: Partial<StewardTask> & { id: string }): StewardTask {
    return {
        name: 'row ' + over.id,
        goal: 'goal ' + over.id,
        status: '进行中',
        recency: Date.now(),
        hostAuthored: false,
        referenceFiles: [],
        projectPath: 'D:/work/tasks/' + over.id,
        ...over,
    };
}

const line = (over: Partial<BubaoLineView> & { id: string }): BubaoLineView => ({
    name: '工作线 ' + over.id,
    status: 'active',
    projects: [],
    materials: [],
    task_paths: [],
    task_count: 0,
    brief_rev: 0,
    ...over,
});

describe('布宝板面工作线', () => {
    beforeEach(() => {
        bubaoLinesMock.mockReset();
        lineCreateMock.mockReset();
        lineUpdateMock.mockReset();
        lineAssignMock.mockReset();
        bubaoLinesMock.mockResolvedValue([]);
    });

    it('layers the board by work line, shows materials and never says the retired term', async () => {
        bubaoLinesMock.mockResolvedValue([
            line({
                id: 'l1',
                name: '接口重构',
                goal: '统一接口层',
                brief: '先改鉴权，再改列表。',
                projects: ['D:/work/proj'],
                task_paths: ['D:/work/tasks/a'],
                task_count: 1,
                materials: [
                    { task_path: 'D:/work/tasks/a', file_name: 'report.pdf', path: 'D:/work/tasks/a/report.pdf', exists: true },
                    { task_path: 'D:/work/tasks/a', file_name: 'old.pdf', path: 'D:/work/tasks/a/old.pdf', exists: false },
                ],
            }),
        ]);
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[
                    row({ id: 'a', name: '接口重构一期', projectPath: 'D:/work/tasks/a', status: '进行中' }),
                    row({ id: 'c', name: '无关任务', projectPath: 'D:/work/tasks/c', status: '待处理' }),
                ]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const lineNode = await screen.findByTestId('bubao-line');
        expect(lineNode.textContent).toContain('接口重构');
        expect(lineNode.textContent).toContain('统一接口层');
        expect(screen.getByTestId('bubao-line-brief').textContent).toContain('先改鉴权，再改列表。');
        // 归属的卡在线上，未归属的仍在普通分区里。
        const lineCards = lineNode.querySelectorAll('[data-testid="bubao-card"]');
        expect(lineCards.length).toBe(1);
        expect(lineNode.textContent).toContain('接口重构一期');
        const allCards = screen.getAllByTestId('bubao-card');
        expect(allCards.length).toBe(2);
        expect(allCards.map((node) => node.textContent || '').join('|')).toContain('无关任务');

        fireEvent.click(screen.getByTestId('bubao-line-materials-toggle'));
        const materials = screen.getAllByTestId('bubao-line-material');
        expect(materials.length).toBe(2);
        const missing = materials.find((node) => (node.textContent || '').includes('old.pdf'));
        expect(missing?.getAttribute('data-exists')).toBe('false');
        expect(missing?.textContent).toContain('已失效');
        // 用户可见文案不出现退休的那个词。
        expect(document.body.textContent || '').not.toContain('事项');
    });

    it('saves a brief edit with brief_rev and loads the latest content on conflict', async () => {
        bubaoLinesMock.mockResolvedValue([
            line({
                id: 'l1',
                name: '接口重构',
                goal: '统一接口层',
                projects: ['D:/work/proj'],
                brief: '旧口径',
                brief_rev: 2,
            }),
        ]);
        lineUpdateMock.mockResolvedValue({
            conflict: true,
            latest: line({
                id: 'l1',
                name: '接口重构',
                goal: '统一接口层',
                projects: ['D:/work/proj'],
                brief: '别处改的口径',
                brief_rev: 3,
            }),
        });
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'c', name: '无关任务', projectPath: 'D:/work/tasks/c' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const edit = await screen.findByTestId('bubao-line-edit');
        fireEvent.click(edit);
        const brief = screen.getByTestId('bubao-line-input-brief') as HTMLTextAreaElement;
        expect(brief.value).toBe('旧口径');
        fireEvent.change(brief, { target: { value: '新口径' } });
        fireEvent.click(screen.getByTestId('bubao-line-save'));
        await waitFor(() => expect(lineUpdateMock).toHaveBeenCalledWith({
            id: 'l1',
            name: '接口重构',
            goal: '统一接口层',
            projects: ['D:/work/proj'],
            brief: '新口径',
            expected_brief_rev: 2,
        }));
        expect((await screen.findByTestId('bubao-line-error')).textContent).toContain('简报已被别处修改');
        expect((screen.getByTestId('bubao-line-input-brief') as HTMLTextAreaElement).value).toBe('别处改的口径');
    });

    it('creates a work line from the board and shows it immediately', async () => {
        let created: BubaoLineView | null = null;
        lineCreateMock.mockImplementation(async () => {
            created = line({
                id: 'l-new',
                name: '接口重构',
                projects: ['D:/work/proj'],
                task_paths: [],
                task_count: 0,
            });
            return created;
        });
        bubaoLinesMock.mockImplementation(async () => (created ? [created] : []));
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'c', name: '无关任务', projectPath: 'D:/work/tasks/c' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        fireEvent.click(screen.getByTestId('bubao-board-line-new'));
        fireEvent.change(screen.getByTestId('bubao-line-input-name'), { target: { value: '接口重构' } });
        fireEvent.change(screen.getByTestId('bubao-line-input-goal'), { target: { value: '统一接口层' } });
        fireEvent.change(screen.getByTestId('bubao-line-input-projects'), { target: { value: 'D:/work/proj\nD:/work/proj/' } });
        fireEvent.change(screen.getByTestId('bubao-line-input-brief'), { target: { value: '先改鉴权' } });
        fireEvent.click(screen.getByTestId('bubao-line-save'));
        await waitFor(() => expect(lineCreateMock).toHaveBeenCalledWith({
            name: '接口重构',
            goal: '统一接口层',
            projects: ['D:/work/proj'],
            brief: '先改鉴权',
        }));
        expect((await screen.findByTestId('bubao-line-name')).textContent).toBe('接口重构');
        expect(document.body.textContent || '').not.toContain('事项');
    });

    it('attaches a task to a work line by hand (reassign from another line)', async () => {
        bubaoLinesMock.mockResolvedValue([
            line({ id: 'l1', name: '接口重构', task_paths: [] }),
            line({ id: 'l2', name: '发布准备', task_paths: ['D:/work/tasks/c'], task_count: 1 }),
        ]);
        lineAssignMock.mockResolvedValue({ task_path: 'D:/work/tasks/c', line_id: 'l1', source: 'manual' });
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'c', name: '另一条线的任务', projectPath: 'D:/work/tasks/c' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const lineNodes = await screen.findAllByTestId('bubao-line');
        const target = lineNodes.find((node) => (node.textContent || '').includes('接口重构'));
        expect(target).toBeTruthy();
        const select = target?.querySelector('[data-testid="bubao-line-attach-select"]') as HTMLSelectElement;
        expect(select).toBeTruthy();
        fireEvent.change(select, { target: { value: 'D:/work/tasks/c' } });
        await waitFor(() => expect(lineAssignMock).toHaveBeenCalledWith({
            line_id: 'l1',
            task_path: 'D:/work/tasks/c',
        }));
    });

    it('collapses a work line body and toggles brief expansion', async () => {
        bubaoLinesMock.mockResolvedValue([
            line({
                id: 'l1',
                name: '接口重构',
                brief: '第一行口径\n第二行口径\n第三行口径\n第四行口径',
                task_paths: ['D:/work/tasks/a'],
                task_count: 1,
            }),
        ]);
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'a', name: '接口重构一期', projectPath: 'D:/work/tasks/a', status: '进行中' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        const brief = await screen.findByTestId('bubao-line-brief');
        expect(brief.getAttribute('aria-expanded')).toBe('false');
        fireEvent.click(brief);
        expect(screen.getByTestId('bubao-line-brief').getAttribute('aria-expanded')).toBe('true');

        const toggle = screen.getByTestId('bubao-line-toggle');
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-expanded')).toBe('false');
        expect(screen.queryByTestId('bubao-line-brief')).toBeNull();
        expect(screen.getByTestId('bubao-line').getAttribute('data-collapsed')).toBe('true');

        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        expect(screen.getByTestId('bubao-line-brief')).toBeTruthy();
    });

    it('closes the inline work line editor on Escape without leaking', () => {
        render(
            <BubaoBoardPanel
                lang="zh"
                rows={[row({ id: 'c', name: '无关任务', projectPath: 'D:/work/tasks/c' })]}
                onActivate={() => {}}
                onRemove={() => {}}
            />,
        );
        fireEvent.click(screen.getByTestId('bubao-board-line-new'));
        const nameInput = screen.getByTestId('bubao-line-input-name');
        expect(screen.getByTestId('bubao-line-editor')).toBeTruthy();
        fireEvent.keyDown(nameInput, { key: 'Escape' });
        expect(screen.queryByTestId('bubao-line-editor')).toBeNull();
    });
});
