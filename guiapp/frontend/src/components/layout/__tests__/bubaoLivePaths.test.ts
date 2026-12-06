import { describe, expect, it } from 'vitest';
import { bubaoLiveProjectPaths } from '../bubaoLivePaths';
import type { TaskManagementItem } from '../SidebarTaskManagement';

function row(overrides: Partial<TaskManagementItem> & { project_path: string }): TaskManagementItem {
    return { name: overrides.project_path, ...overrides };
}

describe('bubaoLiveProjectPaths', () => {
    it('keeps a live run that only remembers earlier output, and leaves a finished sibling out', () => {
        const paths = bubaoLiveProjectPaths(
            [
                row({ project_path: 'D:/work/tasks/made', has_output: true }),
                row({ project_path: 'D:/work/tasks/kept', has_output: true }),
                row({ project_path: 'D:/work/tasks/done', has_output: true, active_workflow: { status: 'completed' } }),
                row({ project_path: 'D:/work/tasks/hidden', has_output: false }),
            ],
            { busyTaskRuns: { projectPaths: ['D:/work/tasks/made', 'D:/work/tasks/hidden'], expertIds: [] } },
        );
        expect(paths).toEqual(['D:/work/tasks/made', 'D:/work/tasks/hidden']);
    });

    it('counts the open tab as live when its snapshot has no running word', () => {
        const paths = bubaoLiveProjectPaths(
            [
                row({ project_path: 'D:/work/tasks/open', has_output: true }),
                row({ project_path: 'D:/work/tasks/other', has_output: true }),
            ],
            {
                activeAssistantTaskRunning: true,
                activeAssistantTask: { projectPath: 'D:/work/tasks/open' },
            },
        );
        expect(paths).toEqual(['D:/work/tasks/open']);
    });

    it('names only the newest task of a busy expert', () => {
        const paths = bubaoLiveProjectPaths(
            [
                row({
                    project_path: 'D:/work/tasks/expert-old',
                    tags: ['source:expert:exp-1'],
                    created_at: '2026-01-01T00:00:00Z',
                    has_output: true,
                }),
                row({
                    project_path: 'D:/work/tasks/expert-new',
                    tags: ['source:expert:exp-1'],
                    created_at: '2026-12-01T00:00:00Z',
                    has_output: true,
                }),
            ],
            { busyTaskRuns: { projectPaths: [], expertIds: ['exp-1'] } },
        );
        expect(paths).toEqual(['D:/work/tasks/expert-new']);
    });
});
