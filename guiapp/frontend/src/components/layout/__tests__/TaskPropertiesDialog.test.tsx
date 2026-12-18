// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { TaskPropertiesDialog, formatTaskDateTime, formatTokenCount } from '../TaskPropertiesDialog';

const { getTaskTokenUsageMock } = vi.hoisted(() => ({
    getTaskTokenUsageMock: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetTaskTokenUsage: (...args: unknown[]) => getTaskTokenUsageMock(...args),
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
    });

    afterEach(() => {
        cleanup();
        vi.useRealTimers();
    });

    it('renders the six properties rows with formatted values', async () => {
        getTaskTokenUsageMock.mockResolvedValueOnce({ project_path: baseTask.projectPath, estimated_tokens: 987654 });
        render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);

        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('987,654（估算）'));
        expect(getTaskTokenUsageMock).toHaveBeenCalledWith('D:/work/tasks/port-gui');
        expect(screen.getByTestId('task-properties-value-name').textContent).toBe('移植 GUI framework 到 Go 语言');
        expect(screen.getByTestId('task-properties-value-dir').textContent).toBe('D:/work/tasks/port-gui');
        expect(screen.getByTestId('task-properties-value-status').textContent).toBe('进行中');
        expect(screen.getByTestId('task-properties-value-created').textContent).toBe('2026-12-18 07:15');
        expect(screen.getByTestId('task-properties-value-last-run').textContent).toBe('2026-12-18 09:30');
    });

    it('falls back to the execution dir and the created stamp when later fields are missing', async () => {
        render(<TaskPropertiesDialog open lang="zh" task={{ name: 'X', projectPath: 'D:/p', executionDir: 'D:/p/workspace', createdAt: '2026-12-18T07:15:00' }} onClose={() => {}} />);

        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('0（估算）'));
        expect(screen.getByTestId('task-properties-value-dir').textContent).toBe('D:/p/workspace');
        expect(screen.getByTestId('task-properties-value-status').textContent).toBe('—');
        // 上次运行时间 falls back to the creation stamp for a never-rerun task.
        expect(screen.getByTestId('task-properties-value-last-run').textContent).toBe('2026-12-18 07:15');
    });

    it('shows a counting placeholder first and a dash when the lookup fails', async () => {
        getTaskTokenUsageMock.mockReturnValueOnce(new Promise(() => {}));
        const { rerender } = render(<TaskPropertiesDialog open lang="zh" task={baseTask} onClose={() => {}} />);
        expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('统计中…');

        getTaskTokenUsageMock.mockReturnValueOnce(Promise.reject(new Error('boom')));
        rerender(<TaskPropertiesDialog open lang="zh" task={{ ...baseTask, projectPath: 'D:/other' }} onClose={() => {}} />);
        await waitFor(() => expect(screen.getByTestId('task-properties-value-tokens').textContent).toBe('—'));
    });

    it('closes on Escape and does not query while closed', () => {
        const onClose = vi.fn();
        render(<TaskPropertiesDialog open={false} lang="zh" task={baseTask} onClose={onClose} />);
        expect(screen.queryByTestId('task-properties-dialog')).toBeNull();
        expect(getTaskTokenUsageMock).not.toHaveBeenCalled();

        fireEvent.keyDown(window, { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();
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
});
