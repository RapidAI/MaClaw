// @vitest-environment jsdom
import { describe, expect, it, vi } from 'vitest';
import {
    bubaoLineActive,
    bubaoLineForTask,
    bubaoLineGroup,
    bubaoLineMaterialState,
    bubaoLineProjectsText,
    bubaoLineSplitProjects,
    bubaoLineTaskKey,
    loadBubaoLines,
    type BubaoLineView,
} from '../bubaoLine';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    BubaoLines: vi.fn(),
    BubaoLineCreate: vi.fn(),
    BubaoLineUpdate: vi.fn(),
    BubaoLineAssignTask: vi.fn(),
}));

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

describe('布宝工作线辅助', () => {
    it('normalizes task paths so Windows and slash forms match', () => {
        expect(bubaoLineTaskKey('D:\\work\\tasks\\a\\')).toBe('d:/work/tasks/a');
        expect(bubaoLineTaskKey('D:/work/tasks/a')).toBe('d:/work/tasks/a');
        expect(bubaoLineTaskKey('')).toBe('');
        expect(bubaoLineTaskKey('   ')).toBe('');
    });

    it('finds the one work line a task hangs under', () => {
        const lines = [
            line({ id: 'l1', name: '接口重构', task_paths: ['D:/work/tasks/a'] }),
            line({ id: 'l2', name: '发布准备', task_paths: ['D:/work/tasks/b'] }),
            line({ id: 'l3', name: '归档', status: 'archived', task_paths: ['D:/work/tasks/c'] }),
        ];
        expect(bubaoLineForTask(lines, 'd:/work/tasks/a')?.id).toBe('l1');
        expect(bubaoLineForTask(lines, 'D:\\work\\tasks\\b')).toBeTruthy();
        expect(bubaoLineForTask(lines, 'D:/work/tasks/c')).toBeUndefined();
        expect(bubaoLineForTask(lines, '')).toBeUndefined();
        expect(bubaoLineActive(lines).map((item) => item.id)).toEqual(['l1', 'l2']);
    });

    it('groups items by work line and keeps unclassified ones separate', () => {
        const lines = [
            line({ id: 'l1', task_paths: ['D:/work/tasks/a', 'D:/work/tasks/a2'] }),
            line({ id: 'l2', task_paths: ['D:/work/tasks/b'] }),
        ];
        const items = [
            { id: 'x', path: 'D:/work/tasks/a' },
            { id: 'y', path: 'D:/work/tasks/none' },
            { id: 'z', path: 'D:/work/tasks/b' },
            { id: 'w', path: 'D:/work/tasks/a2' },
        ];
        const grouped = bubaoLineGroup(items, (item) => item.path, lines);
        expect(grouped.assigned.map((group) => group.line.id)).toEqual(['l1', 'l2']);
        expect(grouped.assigned[0].items.map((item) => item.id)).toEqual(['x', 'w']);
        expect(grouped.assigned[1].items.map((item) => item.id)).toEqual(['z']);
        expect(grouped.unassigned.map((item) => item.id)).toEqual(['y']);
    });

    it('labels material state: missing file, remote file, local file', () => {
        expect(bubaoLineMaterialState({ file_name: 'a.pdf', exists: true }, 'zh')).toBe('');
        expect(bubaoLineMaterialState({ file_name: 'a.pdf', exists: false }, 'zh')).toBe('已失效');
        expect(bubaoLineMaterialState({ file_name: 'a.pdf', exists: true, remote: true }, 'zh')).toBe('远端');
        expect(bubaoLineMaterialState({ file_name: 'a.pdf', exists: false }, 'en')).toBe('Missing');
        expect(bubaoLineMaterialState({ file_name: 'a.pdf', exists: false }, 'zh-Hant')).toBe('已失效');
    });

    it('splits projects one per line and dedupes the same directory', () => {
        const projects = bubaoLineSplitProjects('D:\\work\\a\nD:/work/a/\n\n  D:/work/b  ');
        expect(projects).toEqual(['D:\\work\\a', 'D:/work/b']);
        expect(bubaoLineProjectsText(line({ id: 'l1', projects: ['D:/work/a', 'D:/work/b'] }))).toBe('D:/work/a\nD:/work/b');
    });

    it('returns an empty list when the binding is unavailable', async () => {
        const lines = await loadBubaoLines();
        expect(Array.isArray(lines)).toBe(true);
    });
});
