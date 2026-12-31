import { act, fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { BubaoWorkbench } from '../BubaoWorkbench';
import { BUBAO_STROLL_STOP_SELECTORS } from '../bubaoTitleStroll';
import { overlayTheme } from '../../ai/aiAssistantPanelTheme';

const notificationState = vi.hoisted(() => ({
    current: {
        notifications: [] as Array<{
            id: string;
            title: string;
            content: string;
            category: 'system_announcement' | 'security_alert';
            priority: 'important' | 'normal' | 'urgent';
            is_read: boolean;
            created_at: string;
        }>,
        unreadCount: 0,
        panelOpen: false,
        categoryFilter: null as string | null,
        togglePanel: vi.fn(() => {
            notificationState.current.panelOpen = !notificationState.current.panelOpen;
        }),
        setCategoryFilter: vi.fn(),
        markRead: vi.fn(),
        markAllRead: vi.fn(),
        executeAction: vi.fn(),
        urgentToast: null as null | Record<string, unknown>,
        dismissUrgentToast: vi.fn(),
    },
}));

vi.mock('../../ai/useNotifications', () => ({
    useNotifications: () => notificationState.current,
    useSharedUnreadCount: () => notificationState.current.unreadCount,
}));

vi.mock('../../../../wailsjs/go/main/App', async (importOriginal) => {
    const actual = await importOriginal<Record<string, unknown>>();
    return {
        ...actual,
        LoadConfig: vi.fn().mockResolvedValue({}),
        ListCloudAgents: vi.fn().mockResolvedValue([]),
        BubaoPendingActions: vi.fn().mockResolvedValue([]),
        SetBubaoPetWorking: vi.fn().mockResolvedValue(undefined),
        IsASRReady: vi.fn().mockResolvedValue(false),
    };
});

vi.mock('../../../../wailsjs/runtime', () => ({
    BrowserOpenURL: vi.fn(),
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
    EventsEmit: vi.fn(),
}));

describe('BubaoWorkbench notification slot', () => {
    beforeEach(() => {
        notificationState.current.panelOpen = false;
        notificationState.current.unreadCount = 0;
        notificationState.current.togglePanel.mockClear();
    });

    it('opens the shared notification panel inside the Bubao cover on maclaw:open-system-notifications', () => {
        const { rerender } = render(
            <BubaoWorkbench
                lang="zh"
                theme={overlayTheme}
                notificationsActive={true}
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );

        const slot = screen.getByTestId('bubao-notification-slot');
        expect(screen.getByTestId('bubao-cover').contains(slot)).toBe(true);
        expect(screen.queryByTestId('notification-panel')).toBeNull();

        act(() => {
            window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications', { detail: { toggle: true } }));
        });
        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(1);

        rerender(
            <BubaoWorkbench
                lang="zh"
                theme={{ ...overlayTheme }}
                notificationsActive={true}
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        const panel = screen.getByTestId('notification-panel');
        expect(slot.contains(panel)).toBe(true);
    });

    it('ignores notification open events when notificationsActive is false', () => {
        render(
            <BubaoWorkbench
                lang="zh"
                theme={overlayTheme}
                notificationsActive={false}
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );

        act(() => {
            window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications', { detail: { toggle: true } }));
        });
        expect(notificationState.current.togglePanel).not.toHaveBeenCalled();
    });

    it('renders a bell button with unread badge and opens the panel when clicked', () => {
        notificationState.current.unreadCount = 3;
        const { rerender } = render(
            <BubaoWorkbench
                lang="zh"
                theme={overlayTheme}
                notificationsActive={true}
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );

        const bell = screen.getByTestId('bubao-notification-bell');
        expect(bell.getAttribute('data-notification-anchor')).toBe('true');
        expect(bell.getAttribute('data-unread')).toBe('true');
        expect(screen.getByTestId('bubao-notification-bell-badge').textContent).toBe('3');

        fireEvent.click(bell);
        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(1);

        rerender(
            <BubaoWorkbench
                lang="zh"
                theme={{ ...overlayTheme }}
                notificationsActive={true}
                onOpenTask={vi.fn()}
                onClose={vi.fn()}
            />,
        );
        expect(screen.getByTestId('bubao-notification-slot').contains(screen.getByTestId('notification-panel'))).toBe(true);
    });

    it('yields Escape to the open notification panel instead of closing the workbench cover', () => {
        notificationState.current.panelOpen = true;
        const onClose = vi.fn();
        render(
            <BubaoWorkbench
                lang="zh"
                theme={overlayTheme}
                notificationsActive={true}
                onOpenTask={vi.fn()}
                onClose={onClose}
            />,
        );

        expect(screen.getByTestId('bubao-notification-slot').contains(screen.getByTestId('notification-panel'))).toBe(true);
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(onClose).not.toHaveBeenCalled();
    });

    it('stops the strolling title pet before the bell button', () => {
        expect(BUBAO_STROLL_STOP_SELECTORS[0]).toBe('.bubao-chat__bell');
    });
});
