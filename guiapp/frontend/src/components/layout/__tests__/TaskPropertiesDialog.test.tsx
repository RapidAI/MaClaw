// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { TaskPropertiesDialog, formatTaskDateTime, formatTokenCount, resolveTaskStatusTone } from '../TaskPropertiesDialog';

const { getTaskTokenUsageMock, openProjectDirectoryMock } = vi.hoisted(() => ({
    getTaskTokenUsageMock: vi.fn(),
    openProjectDirectoryMock: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetTaskTokenUsage: (...args: unknown[]) => getTaskTokenUsageMock(...args),
    OpenProjectDirectory: (...args: unknown[]) => openProjectDirectoryMock(...args),
}));

const baseTask = {
    name: '移植 GUI framework 到 Go 语言',
    projectPath: 'D:/work/tasks/port-gui',
    workingDir: 'D:/work/tasks/port-gui',
    statusLabel: '进行中',
    createdAt: '2026-12-18T07:15:00',
    lastActivity: '2026-12-18T09:30:00',
};

describe('TaskPropertiesDialog', () => {
    beforeEach(() => {
        getTaskTokenUsageMock.mockReset();
        getTaskTokenUsageMock.mockResolvedValue({ project_path: baseTask.projectPath, estimated_tokens: 0 });
        openProjectDirectoryMock.mockReset();
        openProjectDirectoryMock.mockResolvedValue(undefined);
    });

    afterEach(() => {
        cleanup();
        vi.useRealTimers();
    });

    it('renders the six properties rows with exact cumulative tokens, breakdown chips, and tooltip', async () => {
        getTaskTokenUsageMock.mockResolvedValueOnce({
            project_path: baseTask.projectPath,
            input_tokens: 900000,
            output_tokens: 87654,
            total_tokens: 987654,
            cached_input_tokens: 500000,
            requests: 14,
            exact: true,
            estimated_tokens: 0,
        });
        render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);

        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('987,654'));
        expect(screen.getByTestId('task-properties-value-tokens').getAttribute('title')).toBe('累计实际消耗：输入 900,000 · 输出 87,654 · 缓存读取 500,000 · 请求 14 次');
        expect(screen.getByTestId('task-properties-token-breakdown').textContent).toContain('900,000');
        expect(screen.getByTestId('task-properties-token-breakdown').textContent).toContain('87,654');
        expect(screen.getByTestId('task-properties-token-breakdown').textContent).toContain('500,000');
        expect(getTaskTokenUsageMock).toHaveBeenCalledWith('D:/work/tasks/port-gui');
        expect(screen.getByTestId('task-properties-value-name').textContent).toBe('移植 GUI framework 到 Go 语言');
        expect(screen.getByTestId('task-properties-value-dir').textContent).toBe('D:/work/tasks/port-gui');
        expect(screen.getByTestId('task-properties-value-status').textContent).toBe('进行中');
        expect(screen.getByTestId('task-properties-status').getAttribute('data-tone')).toBe('running');
        expect(screen.getByTestId('task-properties-value-created').textContent).toBe('2026-12-18 07:15');
        expect(screen.getByTestId('task-properties-value-last-run').textContent).toBe('2026-12-18 09:30');
    });

    it('labels legacy tasks without recorded usage as estimated', async () => {
        getTaskTokenUsageMock.mockResolvedValueOnce({
            project_path: baseTask.projectPath,
            exact: false,
            estimated_tokens: 1234,
        });
        render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);

        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('1,234（估算）'));
        expect(screen.queryByTestId('task-properties-token-breakdown')).toBeNull();
    });

    it('falls back to the execution dir and the created stamp when later fields are missing', async () => {
        render(<TaskPropertiesDialog open lang="zh" task={{ name: 'X', projectPath: 'D:/p', executionDir: 'D:/p/workspace', createdAt: '2026-12-18T07:15:00' }} onClose={() => {}} />);

        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('0（估算）'));
        expect(screen.getByTestId('task-properties-value-dir').textContent).toBe('D:/p/workspace');
        expect(screen.getByTestId('task-properties-value-status').textContent).toBe('—');
        expect(screen.getByTestId('task-properties-status').getAttribute('data-tone')).toBe('neutral');
        // 上次运行时间 falls back to the creation stamp for a never-rerun task.
        expect(screen.getByTestId('task-properties-value-last-run').textContent).toBe('2026-12-18 07:15');
    });

    it('opens the working directory and copies the path on action click', async () => {
        const writeText = vi.fn().mockResolvedValue(undefined);
        Object.defineProperty(navigator, 'clipboard', {
            value: { writeText },
            configurable: true,
        });

        render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);

        fireEvent.click(screen.getByTestId('task-properties-open-dir'));
        expect(openProjectDirectoryMock).toHaveBeenCalledWith('D:/work/tasks/port-gui');

        fireEvent.click(screen.getByTestId('task-properties-copy-dir'));
        await waitFor(() => expect(writeText).toHaveBeenCalledWith('D:/work/tasks/port-gui'));
        expect(screen.getByTestId('task-properties-copy-dir').textContent).toContain('已复制');
    });

    it('shows a counting placeholder first and a dash when the lookup fails', async () => {
        getTaskTokenUsageMock.mockReturnValueOnce(new Promise(() => {}));
        const { rerender } = render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);
        expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('统计中…');

        getTaskTokenUsageMock.mockReturnValueOnce(Promise.reject(new Error('boom')));
        rerender(<TaskPropertiesDialog open lang="zh" task={{ ...baseTask, projectPath: 'D:/other' }} onClose={() => {}} />);
        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('—'));
    });

    it('closes on Escape when open and does not query while closed', () => {
        const onClose = vi.fn();
        const { rerender } = render(<TaskPropertiesDialog open={false} lang="zh" task={baseTask} onClose={onClose} />);
        expect(screen.queryByTestId('task-properties-dialog')).toBeNull();
        expect(getTaskTokenUsageMock).not.toHaveBeenCalled();

        fireEvent.keyDown(document, { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();

        rerender(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={onClose} />);
        fireEvent.keyDown(screen.getByRole('dialog'), { key: 'Escape' });
        expect(onClose).toHaveBeenCalledTimes(1);
    });

    it('prefers statusKind over custom workflow status labels for tone resolution', () => {
        render(
            <TaskPropertiesDialog
                open
                lang="zh"
                task={{ ...baseTask, statusLabel: '评审中', statusKind: 'pending' }}
                onClose={() => {}}
            />,
        );
        expect(screen.getByTestId('task-properties-status').getAttribute('data-tone')).toBe('warning');
    });
});

describe('task properties formatting helpers', () => {
    it('groups token counts in thousands', () => {
        expect(formatTokenCount(0)).toBe('0');
        expect(formatTokenCount(999)).toBe('999');
        expect(formatTokenCount(12345)).toBe('12,345');
        expect(formatTokenCount(1234567)).toBe('1,234,567');
    });

    it('formats stamps absolutely and rejects junk', () => {
        expect(formatTaskDateTime('2026-12-18T07:15:00')).toBe('2026-12-18 07:15');
        expect(formatTaskDateTime('not-a-date')).toBe('—');
        expect(formatTaskDateTime('')).toBe('—');
        expect(formatTaskDateTime(undefined)).toBe('—');
        // The properties dialog never invents a clock from a seconds epoch.
        expect(formatTaskDateTime('1766030400')).toBe('—');
    });

    it('resolves semantic status tones across locales', () => {
        expect(resolveTaskStatusTone('已完成')).toBe('success');
        expect(resolveTaskStatusTone('Completed')).toBe('success');
        expect(resolveTaskStatusTone('进行中')).toBe('running');
        expect(resolveTaskStatusTone('待处理')).toBe('warning');
        expect(resolveTaskStatusTone('需要处理')).toBe('danger');
        expect(resolveTaskStatusTone('未开始')).toBe('neutral');
        expect(resolveTaskStatusTone('—')).toBe('neutral');
    });
});
