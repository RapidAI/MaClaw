// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const mocks = vi.hoisted(() => ({
    get: vi.fn(),
    save: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    GetStartupView: (...args: unknown[]) => mocks.get(...args),
    SetStartupView: (...args: unknown[]) => mocks.save(...args),
}));

import { StartupViewSettingsCard } from '../StartupViewSettingsCard';
import { resetStartupViewSaveQueue } from '../../startup/startupViewSetting';

const settle = async () => {
    for (let i = 0; i < 6; i++) await Promise.resolve();
};

beforeEach(() => {
    vi.clearAllMocks();
    resetStartupViewSaveQueue();
    mocks.save.mockResolvedValue(undefined);
});

afterEach(() => {
    resetStartupViewSaveQueue();
});

describe('StartupViewSettingsCard', () => {
    it('shows the new-task option as the default choice', () => {
        render(<StartupViewSettingsCard lang="zh-Hans" view="new_task" />);
        expect(screen.getByText('启动界面')).toBeTruthy();
        expect(screen.getByText('新任务')).toBeTruthy();
        expect(screen.getByText('布宝工作台')).toBeTruthy();
        const newTask = screen.getByTestId('startup-view-option-new_task').querySelector('input') as HTMLInputElement;
        const workbench = screen.getByTestId('startup-view-option-bubao_workbench').querySelector('input') as HTMLInputElement;
        expect(newTask.checked).toBe(true);
        expect(workbench.checked).toBe(false);
    });

    it('publishes the workbench choice and marks it selected', async () => {
        const onChanged = vi.fn();
        const draft = { current: null as string | null };
        render(<StartupViewSettingsCard lang="zh-Hans" view="new_task" draftRef={draft} onChanged={onChanged} />);
        fireEvent.click(screen.getByTestId('startup-view-option-bubao_workbench').querySelector('input') as HTMLInputElement);
        // Optimistic: the setter moved at once, the draft guards the echo.
        expect(onChanged).toHaveBeenCalledWith('bubao_workbench');
        expect(draft.current).toBe('bubao_workbench');
        expect(mocks.save).toHaveBeenCalledWith('bubao_workbench');
        await settle();
        expect(mocks.get).not.toHaveBeenCalled();
    });

    it('retries the same choice when clicking the already-selected option', () => {
        render(<StartupViewSettingsCard lang="zh-Hans" view="bubao_workbench" />);
        const workbench = screen.getByTestId('startup-view-option-bubao_workbench').querySelector('input') as HTMLInputElement;
        expect(workbench.checked).toBe(true);
        // change does not fire on an already-selected radio; the click must retry.
        fireEvent.click(workbench);
        expect(mocks.save).toHaveBeenCalledWith('bubao_workbench');
    });
});
