import { afterEach, describe, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { AssistantArchivedDetailDialog } from '../AssistantArchivedDetailDialog';
import { lightTheme } from '../aiAssistantPanelTheme';
import type { ChatMessage } from '../useAIAssistant';

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

const theme = { ...lightTheme };

const fullRow: ChatMessage = {
    id: 'm0',
    role: 'assistant',
    content: '完整过程\n\n命令完成。',
    reasoning: '完整思考',
    resultText: '完成。',
    timestamp: 1,
};

describe('AssistantArchivedDetailDialog', () => {
    it('renders nothing without state', () => {
        const { container } = render(<AssistantArchivedDetailDialog state={null} lang="zh-Hans" theme={theme} onClose={() => {}} />);
        expect(container.querySelector('[data-testid="archived-detail-dialog"]')).toBeNull();
    });

    it('shows the archived body through the archive row renderer', () => {
        render(<AssistantArchivedDetailDialog state={{ id: 'm0', status: 'ready', message: fullRow }} lang="zh-Hans" theme={theme} onClose={() => {}} />);
        expect(screen.getByTestId('archived-detail-dialog')).toBeTruthy();
        expect(screen.getByTestId('conversation-archive-message')).toBeTruthy();
        expect(screen.getByTestId('archived-detail-scroller').textContent).toContain('完整过程');
    });

    it('shows loading and missing states', () => {
        const { rerender } = render(<AssistantArchivedDetailDialog state={{ id: 'm0', status: 'loading' }} lang="zh-Hans" theme={theme} onClose={() => {}} />);
        expect(screen.getByTestId('archived-detail-scroller').textContent).toContain('加载中');
        rerender(<AssistantArchivedDetailDialog state={{ id: 'm0', status: 'missing' }} lang="zh-Hans" theme={theme} onClose={() => {}} />);
        expect(screen.getByTestId('archived-detail-scroller').textContent).toContain('归档中没有保留');
    });

    it('closes on the close button and on Escape', () => {
        const onClose = vi.fn();
        render(<AssistantArchivedDetailDialog state={{ id: 'm0', status: 'ready', message: fullRow }} lang="zh-Hans" theme={theme} onClose={onClose} />);
        fireEvent.click(screen.getByTestId('archived-detail-close'));
        expect(onClose).toHaveBeenCalledTimes(1);
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(onClose).toHaveBeenCalledTimes(2);
    });
});
