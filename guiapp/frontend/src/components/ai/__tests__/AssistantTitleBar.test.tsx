import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AssistantTitleBar } from '../AssistantTitleBar';
import { overlayTheme } from '../aiAssistantPanelTheme';
import { ChooseFileCompanionFiles, LaunchFileCompanion } from '../../../../wailsjs/go/main/App';
import { bumpBubaoUnread, resetBubaoUnreadForTests } from '../../layout/bubaoUnread';
import { getBubaoCoverOpen, noteBubaoCoverOpen, resetBubaoCoverForTests } from '../../layout/bubaoCover';
import { isWindowDragArmTarget } from '../../../utils/windowDrag';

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
        urgentToast: null as null | Record<string, unknown>,
        dismissUrgentToast: vi.fn(() => {
            notificationState.current.urgentToast = null;
        }),
    },
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    ChooseFileCompanionFiles: vi.fn(),
    LaunchFileCompanion: vi.fn(),
    LoadConfig: vi.fn(),
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    BrowserOpenURL: vi.fn(),
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
}));

vi.mock('../useNotifications', () => ({
    useNotifications: () => notificationState.current,
}));

const renderTitleBar = (active = true, inline = false) => render(
    <AssistantTitleBar
        active={active}
        clearHistory={vi.fn()}
        inline={inline}
        lang="zh"
        maximized={false}
        onClose={vi.fn()}
        refreshNews={vi.fn()}
        showMaximizeToggle={false}
        theme={overlayTheme}
        themeMode="light"
        title="默认任务"
        trialReflectEnabled={false}
    />,
);

describe('AssistantTitleBar', () => {
    beforeEach(() => {
        resetBubaoUnreadForTests();
        // 盖子开闭是模块级状态（bubaoCover.ts），标题条品牌区跟着它换。
        resetBubaoCoverForTests();
        notificationState.current.notifications = [];
        notificationState.current.unreadCount = 0;
        notificationState.current.panelOpen = false;
        notificationState.current.urgentToast = null;
        notificationState.current.markRead.mockClear();
        notificationState.current.togglePanel.mockClear();
        notificationState.current.dismissUrgentToast.mockClear();
        vi.mocked(ChooseFileCompanionFiles).mockReset();
        vi.mocked(LaunchFileCompanion).mockReset();
    });

    it('opens the picked paths in the companion window', async () => {
        vi.mocked(ChooseFileCompanionFiles).mockResolvedValue(['C:\\Notes\\a.md']);
        vi.mocked(LaunchFileCompanion).mockResolvedValue(undefined);
        renderTitleBar(true, true);
        fireEvent.mouseDown(screen.getByTestId('open-file-companion'));
        await waitFor(() => expect(LaunchFileCompanion).toHaveBeenCalledWith(['C:\\Notes\\a.md']));
    });

    it('does not open an empty companion selection', async () => {
        vi.mocked(ChooseFileCompanionFiles).mockResolvedValue([]);
        renderTitleBar(true, true);
        fireEvent.mouseDown(screen.getByTestId('open-file-companion'));
        await waitFor(() => expect(ChooseFileCompanionFiles).toHaveBeenCalledTimes(1));
        expect(LaunchFileCompanion).not.toHaveBeenCalled();
    });

    it('opens the problem report from the icon left of companion', () => {
        const opened: Event[] = [];
        const listener = (event: Event) => opened.push(event);
        window.addEventListener('maclaw:open-problem-report', listener);
        renderTitleBar(true, true);
        const report = screen.getByTestId('open-problem-report');
        const companion = screen.getByTestId('open-file-companion');
        expect(report.getAttribute('aria-label')).toBe('新功能请求或Bug报告');
        expect(report.compareDocumentPosition(companion) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        fireEvent.mouseDown(report);
        expect(opened).toHaveLength(1);
        window.removeEventListener('maclaw:open-problem-report', listener);
    });

    it('opens the 布宝 workbench from the title-bar pet button', () => {
        const opened: Event[] = [];
        const listener = (event: Event) => opened.push(event);
        window.addEventListener('maclaw:open-bubao-workbench', listener);
        renderTitleBar(true, true);
        const btn = screen.getByTestId('ai-titlebar-bubao');
        expect(btn.getAttribute('aria-label')).toBe('布宝');
        expect(btn.querySelector('img')).toBeTruthy();
        fireEvent.mouseDown(btn);
        expect(opened).toHaveLength(1);
        window.removeEventListener('maclaw:open-bubao-workbench', listener);
    });

    it('counts the unread 布宝 messages on the title-bar button', () => {
        bumpBubaoUnread();
        renderTitleBar();
        const btn = screen.getByTestId('ai-titlebar-bubao');
        expect(btn.getAttribute('data-unread')).toBe('true');
        expect(btn.textContent).toContain('1');
    });

    it('exposes mobile documents as a title-bar icon near tools', () => {
        renderTitleBar();
        const btn = screen.getByTestId('mobile-docs-titlebar-btn');
        expect(btn.getAttribute('aria-label')).toContain('云盘');
    });

    it('no longer hosts global settings controls (moved to the quick settings bar)', () => {
        renderTitleBar();
        expect(screen.queryByTestId('workflow-toggle-btn')).toBeNull();
    });

    it('drops the notification bell on the execution view, which hosts its own in the task header', () => {
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                hideNotifications
                inline={false}
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );
        expect(screen.queryByTestId('notification-bell-btn')).toBeNull();
    });

    it('hides the bell button on the home view while the notification host stays event-driven', () => {
        // The sidebar status row owns the visible bell now; the title-bar host
        // must keep listening (panel/toasts) without rendering a duplicate bell.
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                bellHidden
                inline={false}
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );
        expect(screen.queryByTestId('notification-bell-btn')).toBeNull();
        // The bell-less anchor keeps the bell's height so the panel still
        // drops below the bar (`top: 100%` of a zero-height anchor collapses).
        expect(document.querySelector('.atbn-anchor--bell-less')).toBeTruthy();
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications'));
        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(1);
    });

    it('keeps primary actions directly after the assistant title', () => {
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                inline={false}
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                onSaveCurrentTask={vi.fn()}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );

        const title = screen.getByTestId('ai-titlebar-title');
        const actions = screen.getByTestId('ai-titlebar-primary-actions');
        expect(title.style.flex).toBe('0 1 auto');
        expect(actions.className).toContain('atb-primary-actions');
        expect(actions.previousElementSibling).toBe(title);
    });

    it('renders the inline wordmark with the moved M mark', () => {
        renderTitleBar(true, true);

        const brand = screen.getByTestId('ai-titlebar-brand');
        expect(brand.textContent).toContain('MaClaw');
        expect(brand.querySelector('.mc-header-brand-mark')).toBeTruthy();
        expect(brand.querySelector('.mc-header-brand-mark svg path')?.getAttribute('d')).toBe('M14 58V22l26 25 26-25v36');
    });

    it('swaps the inline brand to 布宝管家 while the bubao cover is open', () => {
        noteBubaoCoverOpen(true);
        expect(getBubaoCoverOpen()).toBe(true);
        renderTitleBar(true, true);

        const brand = screen.getByTestId('ai-titlebar-brand');
        expect(brand.textContent).toContain('布宝管家');
        expect(brand.textContent).not.toContain('MaClaw');
        expect(brand.querySelector('.mc-header-brand-avatar')).toBeTruthy();
        // 标题条是拖动把手：品牌区保持普通 span（不是按钮、不在 no-drag
        // 区里），按住它照旧拖得动窗口。
        expect(brand.tagName).toBe('SPAN');
        expect(brand.closest('[data-window-drag]')).toBeTruthy();
        expect(isWindowDragArmTarget(brand)).toBe(true);
        expect(isWindowDragArmTarget(brand.querySelector('.mc-header-brand-avatar'))).toBe(true);
    });

    it('restores the MaClaw brand when the bubao cover closes again', () => {
        noteBubaoCoverOpen(true);
        renderTitleBar(true, true);
        expect(screen.getByTestId('ai-titlebar-brand').textContent).toContain('布宝管家');

        act(() => { noteBubaoCoverOpen(false); });
        const brand = screen.getByTestId('ai-titlebar-brand');
        expect(brand.textContent).toContain('MaClaw');
        expect(brand.querySelector('.mc-header-brand-mark')).toBeTruthy();
    });

    it('does not keep a search field in the title bar', () => {
        renderTitleBar(true, true);
        expect(screen.queryByTestId('ai-titlebar-search')).toBeNull();
        expect(screen.queryByTestId('ai-titlebar-search-toggle')).toBeNull();
    });

    it('hides the inline window through the provided window handler', () => {
        const onHideWindow = vi.fn();
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                inline
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                onHideWindow={onHideWindow}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );

        fireEvent.mouseDown(screen.getByTestId('ai-hide-toggle'));
        expect(onHideWindow).toHaveBeenCalledTimes(1);
    });

    it('does not toggle twice when the maximize control is double-clicked', () => {
        const onToggleMaximize = vi.fn();
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                inline
                lang="zh"
                maximized
                onClose={vi.fn()}
                onToggleMaximize={onToggleMaximize}
                refreshNews={vi.fn()}
                showMaximizeToggle
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );

        const btn = screen.getByTestId('ai-maximize-toggle');
        fireEvent.click(btn, { detail: 1 });
        fireEvent.click(btn, { detail: 2 });
        fireEvent.doubleClick(btn);
        expect(onToggleMaximize).toHaveBeenCalledTimes(1);
        expect(btn.getAttribute('title')).toBe('还原窗口');
    });

    it('shows the Preview toggle for cloud workspaces even when the panel is closed', () => {
        render(
            <AssistantTitleBar
                clearHistory={vi.fn()}
                inline={false}
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                onTogglePreviewPanel={vi.fn()}
                previewAvailable
                previewPanelOpen={false}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
            />,
        );
        expect(screen.getByTestId('workflow-preview-toggle-btn')).toBeTruthy();
        expect(screen.getByTestId('workflow-preview-toggle-btn').getAttribute('aria-checked')).toBe('false');
    });

    it('opens the shared system notification panel from the redesigned notification center event', () => {
        renderTitleBar();
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications'));
        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(1);
    });

    it('toggles the shared notification panel for the legacy sidebar event', () => {
        renderTitleBar();
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications'));
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications'));
        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(2);
        expect(notificationState.current.panelOpen).toBe(false);
    });

    it('ignores notification events while the assistant shell is hidden on another page', () => {
        renderTitleBar(false);
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications'));
        expect(notificationState.current.togglePanel).not.toHaveBeenCalled();
    });

    it('closes and hides an open notification panel when the assistant shell becomes inactive', () => {
        notificationState.current.panelOpen = true;
        renderTitleBar(false);

        expect(notificationState.current.togglePanel).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId('notification-bell-btn').getAttribute('aria-expanded')).toBe('false');
        expect(screen.getByTestId('notification-panel').getAttribute('aria-hidden')).toBe('true');
    });

    it('keeps an already-open panel open for an explicit cross-page open request', () => {
        notificationState.current.panelOpen = true;
        renderTitleBar();
        window.dispatchEvent(new CustomEvent('maclaw:open-system-notifications', { detail: { toggle: false } }));
        expect(notificationState.current.togglePanel).not.toHaveBeenCalled();
        expect(notificationState.current.panelOpen).toBe(true);
    });

    it('opens the full notification text from the list', () => {
        const notice = {
            id: 'invite-1',
            title: '邀请奖励开启，邀请新用户注册，奖励500积分，被邀请人完成注册后双方均可领取',
            content: '即日起邀请新用户注册可获得 500 积分。被邀请人完成注册后，双方均可领取奖励。',
            category: 'system_announcement' as const,
            priority: 'important' as const,
            is_read: false,
            created_at: new Date().toISOString(),
        };
        notificationState.current.notifications = [notice];
        notificationState.current.unreadCount = 1;
        notificationState.current.panelOpen = true;

        renderTitleBar();
        fireEvent.click(screen.getByTestId('notification-item-invite-1'));

        expect(notificationState.current.markRead).toHaveBeenCalledWith('invite-1');
        expect(screen.getByTestId('notification-detail')).toBeTruthy();
        expect(screen.getByTestId('notification-detail-content').textContent).toContain('双方均可领取奖励');

        fireEvent.click(screen.getByTestId('notification-detail-back'));
        expect(screen.queryByTestId('notification-detail')).toBeNull();
        expect(screen.getByTestId('notification-list')).toBeTruthy();
    });

    it('opens full text from the urgent toast', () => {
        const notice = {
            id: 'urgent-1',
            title: 'Security window',
            content: 'Please rotate **tokens** immediately.',
            category: 'security_alert' as const,
            priority: 'urgent' as const,
            is_read: false,
            created_at: new Date().toISOString(),
        };
        notificationState.current.urgentToast = notice;
        notificationState.current.notifications = [notice];
        notificationState.current.unreadCount = 1;

        renderTitleBar();
        const toast = screen.getByTestId('notification-urgent-toast');
        expect(toast.getAttribute('role')).toBe('status');
        fireEvent.click(screen.getByTestId('notification-urgent-toast-open'));

        expect(notificationState.current.markRead).toHaveBeenCalledWith('urgent-1');
        expect(notificationState.current.togglePanel).toHaveBeenCalled();
        expect(notificationState.current.dismissUrgentToast).toHaveBeenCalled();
        expect(screen.getByTestId('notification-detail-content').textContent).toContain('tokens');
    });

    it('hides the urgent toast while the inbox is open', () => {
        notificationState.current.urgentToast = {
            id: 'urgent-3',
            title: 'Rotate now',
            content: 'Tokens expire tonight.',
            category: 'security_alert',
            priority: 'urgent',
            is_read: false,
            created_at: new Date().toISOString(),
        };
        notificationState.current.panelOpen = true;

        renderTitleBar();
        expect(screen.queryByTestId('notification-urgent-toast')).toBeNull();
    });

    it('dismisses the urgent toast with Escape when the panel is closed', () => {
        notificationState.current.urgentToast = {
            id: 'urgent-2',
            title: 'Rotate now',
            content: 'Tokens expire tonight.',
            category: 'security_alert',
            priority: 'urgent',
            is_read: false,
            created_at: new Date().toISOString(),
        };

        renderTitleBar();
        fireEvent.keyDown(document, { key: 'Escape' });
        expect(notificationState.current.dismissUrgentToast).toHaveBeenCalled();
    });

    describe('sidebar restore cluster', () => {
        const toggles = (paneCollapsed: boolean) => ({
            paneCollapsed,
            railCollapsed: false,
            onTogglePane: vi.fn(),
            onToggleRail: vi.fn(),
        });

        const renderInline = (paneCollapsed: boolean) => render(
            <AssistantTitleBar
                active
                clearHistory={vi.fn()}
                inline
                lang="zh"
                maximized={false}
                onClose={vi.fn()}
                refreshNews={vi.fn()}
                showMaximizeToggle={false}
                theme={overlayTheme}
                themeMode="light"
                title="默认任务"
                trialReflectEnabled={false}
                sidebarToggles={toggles(paneCollapsed)}
            />,
        );

        it('keeps the header clean of collapse buttons while the task pane is expanded', () => {
            const { container } = renderInline(false);
            // The pair lives in the task pane's search row now.
            expect(container.querySelector('[data-testid="sidebar-toggle-cluster"]')).toBeNull();
            expect(screen.queryByTestId('task-pane-toggle')).toBeNull();
        });

        it('shows the restore cluster only while the task pane is collapsed', () => {
            renderInline(true);
            expect(screen.getByTestId('task-pane-toggle').getAttribute('title')).toBe('展开任务列表 (Ctrl+B)');
            expect(screen.getByTestId('nav-rail-toggle')).toBeTruthy();
        });
    });
});
