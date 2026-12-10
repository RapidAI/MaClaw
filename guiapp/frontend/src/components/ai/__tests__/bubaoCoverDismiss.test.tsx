// @vitest-environment jsdom
import { describe, it, expect, beforeEach, vi } from 'vitest';
import { act, renderHook, waitFor } from '@testing-library/react';
import { usePendingAssistantTabOpen } from '../usePendingAssistantTabOpen';
import { useProjectTaskActivateEvent } from '../useProjectTaskActivateEvent';
import { bindBubaoCoverDismiss, resetBubaoCoverForTests } from '../../layout/bubaoCover';
import type { AITab } from '../AITabTypes';
import type { VirtualEmployeeEntry } from '../VirtualEmployeeTab';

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

    it('retires the cover when a digital employee chat is about to open', async () => {
        const order: string[] = [];
        const dismiss = bindDismissSpy();
        dismiss.mockImplementation(() => { order.push('dismiss'); });
        const createVETab = vi.fn(() => {
            order.push('create');
            return null;
        });
        const handled = vi.fn();
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab: vi.fn(() => null),
            createProjectTab: vi.fn(() => null),
            pendingVEOpen: { id: 've-anny', name: '码卡龙安妮' } as VirtualEmployeeEntry,
            onPendingVEOpenHandled: handled,
        }));
        await waitFor(() => expect(createVETab).toHaveBeenCalledWith(
            've-anny',
            '码卡龙安妮',
            undefined,
            undefined,
            undefined,
            undefined,
        ));
        expect(dismiss).toHaveBeenCalledTimes(1);
        expect(order).toEqual(['dismiss', 'create']);
        expect(handled).toHaveBeenCalled();
    });

    it('opens a digital employee by machine id when the row also has an id', async () => {
        const order: string[] = [];
        const dismiss = bindDismissSpy();
        dismiss.mockImplementation(() => { order.push('dismiss'); });
        const createVETab = vi.fn(() => {
            order.push('create');
            return null;
        });
        const handled = vi.fn();
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab: vi.fn(() => null),
            createProjectTab: vi.fn(() => null),
            pendingVEOpen: {
                id: 'row-id',
                machine_id: 'm_anny',
                name: '码卡龙安妮',
            } as VirtualEmployeeEntry,
            onPendingVEOpenHandled: handled,
        }));
        await waitFor(() => expect(createVETab).toHaveBeenCalledWith(
            'm_anny',
            '码卡龙安妮',
            undefined,
            undefined,
            undefined,
            undefined,
        ));
        expect(dismiss).toHaveBeenCalledTimes(1);
        expect(order).toEqual(['dismiss', 'create']);
        expect(handled).toHaveBeenCalled();
    });

    it('keeps the cover when a digital-employee open has no identity', async () => {
        const dismiss = bindDismissSpy();
        const createVETab = vi.fn(() => null);
        const handled = vi.fn();
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab: vi.fn(() => null),
            createProjectTab: vi.fn(() => null),
            pendingVEOpen: { id: '  ', name: '空' } as VirtualEmployeeEntry,
            onPendingVEOpenHandled: handled,
        }));
        await waitFor(() => expect(handled).toHaveBeenCalled());
        expect(createVETab).not.toHaveBeenCalled();
        expect(dismiss).not.toHaveBeenCalled();
    });

    it('retires the cover when a history session already has a tab', async () => {
        const order: string[] = [];
        const dismiss = bindDismissSpy();
        dismiss.mockImplementation(() => { order.push('dismiss'); });
        const activateTab = vi.fn(() => { order.push('activate'); });
        const createVETab = vi.fn(() => null);
        const createGroupTab = vi.fn(() => null);
        const handled = vi.fn();
        const tab: AITab = { id: 've-1', type: 've', title: '安妮', closable: true };
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab,
            createProjectTab: vi.fn(() => null),
            activateTab,
            getTabList: () => [tab],
            getTabState: () => ({
                history: [],
                scrollTop: 0,
                inputText: '',
                sessionId: 'disc-anny',
            }),
            pendingHistoryDiscussionOpen: { id: 'disc-anny', topic: '安妮的会话' },
            onPendingHistoryDiscussionOpenHandled: handled,
        }));
        await waitFor(() => expect(activateTab).toHaveBeenCalledWith('ve-1'));
        expect(dismiss).toHaveBeenCalledTimes(1);
        expect(order).toEqual(['dismiss', 'activate']);
        expect(createVETab).not.toHaveBeenCalled();
        expect(createGroupTab).not.toHaveBeenCalled();
        expect(handled).toHaveBeenCalled();
    });

    it('retires the cover before a history session opens a new employee chat', async () => {
        const order: string[] = [];
        const dismiss = bindDismissSpy();
        dismiss.mockImplementation(() => { order.push('dismiss'); });
        const createVETab = vi.fn(() => {
            order.push('create');
            return null;
        });
        const createGroupTab = vi.fn(() => {
            order.push('group');
            return null;
        });
        const handled = vi.fn();
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab,
            createProjectTab: vi.fn(() => null),
            pendingHistoryDiscussionOpen: {
                id: 'disc-anny',
                topic: '安妮的会话',
                status: 'open',
                local_relation: 'initiated_by_me',
                participant_ids: ['ve_anny'],
            },
            onPendingHistoryDiscussionOpenHandled: handled,
        }));
        await waitFor(() => expect(createGroupTab).toHaveBeenCalled());
        expect(createVETab).toHaveBeenCalledWith(
            've_anny',
            '安妮的会话',
            'disc-anny',
            undefined,
            undefined,
            undefined,
            { allowIdentityReuse: false },
        );
        expect(order).toEqual(['dismiss', 'create', 'group']);
        expect(handled).toHaveBeenCalled();
    });

    it('keeps the cover when a history session has no id', async () => {
        const dismiss = bindDismissSpy();
        const createVETab = vi.fn(() => null);
        const createGroupTab = vi.fn(() => null);
        const activateTab = vi.fn();
        const handled = vi.fn();
        renderHook(() => usePendingAssistantTabOpen({
            lang: 'zh',
            createVETab,
            createGroupTab,
            createProjectTab: vi.fn(() => null),
            activateTab,
            pendingHistoryDiscussionOpen: { id: '   ', topic: '空' },
            onPendingHistoryDiscussionOpenHandled: handled,
        }));
        await waitFor(() => expect(handled).toHaveBeenCalled());
        expect(createVETab).not.toHaveBeenCalled();
        expect(createGroupTab).not.toHaveBeenCalled();
        expect(activateTab).not.toHaveBeenCalled();
        expect(dismiss).not.toHaveBeenCalled();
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
