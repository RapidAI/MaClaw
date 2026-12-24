import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { BotMessageBody } from './botMessageBody';
import { MarkdownExternalLink } from '../ai/markdownMedia';
import { OPEN_GUI_NAV_EVENT, type GuiNavOpenDetail } from '../../utils/guiNavLink';

describe('maclaw://nav/email button rendering', () => {
    it('renders markdown maclaw://nav/email link as a clickable button in BotMessageBody', () => {
        const received: GuiNavOpenDetail[] = [];
        const onNav = (e: Event) => {
            received.push((e as CustomEvent<GuiNavOpenDetail>).detail);
        };
        window.addEventListener(OPEN_GUI_NAV_EVENT, onNav);
        try {
            render(<BotMessageBody text="尚未配置邮箱，请先登录并连接邮箱：[前往邮件连接](maclaw://nav/email)" />);
            const btn = screen.getByTestId('bot-chip-nav');
            expect(btn.tagName).toBe('BUTTON');
            expect(btn.textContent).toBe('前往邮件连接');
            expect(btn.getAttribute('data-nav-id')).toBe('email');
            fireEvent.click(btn);
            expect(received).toHaveLength(1);
            expect(received[0].id).toBe('email');
        } finally {
            window.removeEventListener(OPEN_GUI_NAV_EVENT, onNav);
        }
    });

    it('renders bare maclaw://nav/email URL as a button and ignores unknown nav ids', () => {
        const received: GuiNavOpenDetail[] = [];
        const onNav = (e: Event) => {
            received.push((e as CustomEvent<GuiNavOpenDetail>).detail);
        };
        window.addEventListener(OPEN_GUI_NAV_EVENT, onNav);
        try {
            render(<BotMessageBody text="请前往 maclaw://nav/email 登录；非法链接 [bad](maclaw://nav/not-a-page) 不渲染按钮。" />);
            const buttons = screen.getAllByTestId('bot-chip-nav');
            expect(buttons).toHaveLength(1);
            expect(buttons[0].getAttribute('data-nav-id')).toBe('email');
            fireEvent.click(buttons[0]);
            expect(received).toHaveLength(1);
            expect(received[0].id).toBe('email');
        } finally {
            window.removeEventListener(OPEN_GUI_NAV_EVENT, onNav);
        }
    });

    it('renders MarkdownExternalLink for maclaw://nav/email as an internal nav button', () => {
        const spy = vi.fn();
        window.addEventListener(OPEN_GUI_NAV_EVENT, spy);
        try {
            render(<MarkdownExternalLink href="maclaw://nav/email">前往邮件连接</MarkdownExternalLink>);
            const btn = screen.getByTestId('markdown-nav-button');
            expect(btn.textContent).toBe('前往邮件连接');
            fireEvent.click(btn);
            expect(spy).toHaveBeenCalledTimes(1);
            expect((spy.mock.calls[0][0] as CustomEvent<GuiNavOpenDetail>).detail.id).toBe('email');
        } finally {
            window.removeEventListener(OPEN_GUI_NAV_EVENT, spy);
        }
    });
});
