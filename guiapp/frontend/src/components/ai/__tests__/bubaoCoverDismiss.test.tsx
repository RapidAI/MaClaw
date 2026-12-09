// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { act, renderHook, waitFor } from '@testing-library/react';
import { usePendingAssistantTabOpen } from '../usePendingAssistantTabOpen';
import { useProjectTaskActivateEvent } from '../useProjectTaskActivateEvent';
import { bindBubaoCoverDismiss, resetBubaoCoverForTests } from '../../layout/bubaoCover';
import type { AITab } from '../AITabTypes';

const { eventsOnMock } = vi.hoisted(() => ({ eventsOnMock: vi.fn() }));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: eventsOnMock,
    EventsOff: vi.fn(),
}));

/** 盖子退场只有一个出口：dismissBubaoCover → 绑进去的 requestClose。 */
function bindDismissSpy() {
    const dismiss = vi.fn();
    bindBubaoCoverDismiss(dismiss);
    return dismiss;
}

describe('panel-side cover dismissal', () => {
    beforeEach(() => {
        resetBubaoCoverForTests();
        eventsOnMock.mockReset();
    });

    it('retires the cover when a task tab is about to open', async () => {
        const dismiss = bindDismissSpy();
        const tab: AITab = {
            id: 'proj-1',
            type: 'project',
            title: '任务',
            projectPath: 'D:/tasks/one',
            closable: true,
        };
        const createProjectTab = vi.fn(() => tab);
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab: vi.fn(() => null),
            createGroupTab: vi.fn(() => null),
            createProjectTab,
            activateTab: vi.fn(),
            pendingProjectTabOpen: { projectPath: 'D:/tasks/one', taskTitle: '任务' },
            onPendingProjectTabOpenHandled: vi.fn(),
            newTaskCoverHeld: () => false,
        }));
        await waitFor(() => expect(createProjectTab).toHaveBeenCalled());
        expect(dismiss).toHaveBeenCalled();
    });

    it('retires the cover when an already-open task is focused', () => {
        const dismiss = bindDismissSpy();
        let handler: ((payload: unknown) => void) | null = null;
        eventsOnMock.mockImplementation((_name: string, cb: (payload: unknown) => void) => {
            handler = cb;
            return vi.fn();
        });
        const activateTab = vi.fn();
        const tabs: AITab[] = [{
            id: 'proj-1',
            type: 'project',
            title: '任务',
            projectPath: 'D:/tasks/one',
            closable: true,
        }];
        renderHook(() => useProjectTaskActivateEvent({ activateTab, getTabs: () => tabs }));
        expect(handler).toBeTruthy();
        act(() => { (handler as (payload: unknown) => void)({ projectPath: 'D:/tasks/one' }); });
        expect(dismiss).toHaveBeenCalled();
        expect(activateTab).toHaveBeenCalledWith('proj-1');
    });
});
