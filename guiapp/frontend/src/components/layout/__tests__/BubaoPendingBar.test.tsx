import { describe, expect, it, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { BubaoPendingBar, type BubaoPendingItem } from '../BubaoPendingBar';

const NOW = Date.parse('2026-12-16T10:00:00Z');

function item(overrides: Partial<BubaoPendingItem>): BubaoPendingItem {
    return { kind: 'task', ...overrides };
}

describe('BubaoPendingBar', () => {
    it('renders nothing when there is nothing pending', () => {
        const { container } = render(<BubaoPendingBar items={[]} now={NOW} />);
        expect(container.firstChild).toBeNull();
        expect(screen.queryByTestId('bubao-pending-bar')).toBeNull();
    });

    it('shows task confirmation and waiting_review items with actions', () => {
        const onOpen = vi.fn();
        const onSteer = vi.fn();
        const items: BubaoPendingItem[] = [
            item({ path: 'D:/tasks/a', name: '生成图表', confirmation_kind: 'plan_review', reason_text: '需要你确认' }),
            item({ path: 'D:/tasks/b', name: '等你看结果', reason_text: '子任务结果待审阅' }),
            item({ path: 'D:/tasks/c', name: '跑着要授权', can_steer: true, reason_text: '需要授权' }),
        ];
        render(<BubaoPendingBar items={items} now={NOW} onOpenTask={onOpen} onSteer={onSteer} />);
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(3);
        expect(screen.getByText('生成图表')).toBeTruthy();
        expect(screen.getByText('子任务结果待审阅')).toBeTruthy();
        fireEvent.click(screen.getAllByTestId('bubao-pending-open')[0]);
        expect(onOpen).toHaveBeenCalledWith(items[0]);
        fireEvent.click(screen.getByTestId('bubao-pending-steer'));
        expect(onSteer).toHaveBeenCalledWith(items[2]);
    });

    it('collapses more than three items and expands on click', () => {
        const items = Array.from({ length: 5 }, (_, i) => item({ path: `D:/tasks/${i}`, name: `任务${i}`, reason_text: '等你确认' }));
        render(<BubaoPendingBar items={items} now={NOW} lang="zh-Hans" />);
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(3);
        const more = screen.getByTestId('bubao-pending-more');
        expect(more.textContent).toContain('还有 2 件待处理');
        fireEvent.click(more);
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(5);
    });

    it('hides expired ops proposals and shows valid ones', () => {
        const onFocus = vi.fn();
        const items: BubaoPendingItem[] = [
            item({ kind: 'ops', token: 'expired', title: '旧的提案', expires_at: '2026-12-16T09:59:00Z' }),
            item({ kind: 'ops', token: 'valid', title: '改配置', reply: '要改密钥', expires_at: '2026-12-16T10:05:00Z' }),
        ];
        render(<BubaoPendingBar items={items} now={NOW} onFocusOps={onFocus} />);
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(1);
        expect(screen.getByText('改配置')).toBeTruthy();
        expect(screen.queryByText('旧的提案')).toBeNull();
        fireEvent.click(screen.getByTestId('bubao-pending-focus-ops'));
        expect(onFocus).toHaveBeenCalledWith(items[1]);
    });

    it('collapses and expands the pending list via the header toggle', () => {
        const items: BubaoPendingItem[] = [
            item({ path: 'D:/tasks/a', name: '生成图表', reason_text: '需要你确认' }),
        ];
        render(<BubaoPendingBar items={items} now={NOW} lang="zh-Hans" />);
        const toggle = screen.getByTestId('bubao-pending-toggle');
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(1);
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-expanded')).toBe('false');
        expect(screen.queryByTestId('bubao-pending-item')).toBeNull();
        fireEvent.click(toggle);
        expect(toggle.getAttribute('aria-expanded')).toBe('true');
        expect(screen.getAllByTestId('bubao-pending-item')).toHaveLength(1);
    });
});
