import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { DesktopBotOnboardingCard } from './DesktopBotOnboardingCard';

describe('DesktopBotOnboardingCard', () => {
    it('picking an option submits its text as the first message', () => {
        const onPick = vi.fn();
        const onOther = vi.fn();
        const onSkip = vi.fn();
        render(
            <DesktopBotOnboardingCard
                question="你最想先让我帮你做什么？"
                options={['帮我操作电脑完成任务', '先随便聊聊']}
                otherPlaceholder="输入其他答案"
                skipLabel="跳过"
                onPick={onPick}
                onOther={onOther}
                onSkip={onSkip}
            />,
        );
        expect(screen.getByTestId('desktop-bot-onboarding-prompt').textContent).toBe('你最想先让我帮你做什么？');
        expect(screen.getAllByTestId('desktop-bot-onboarding-option')).toHaveLength(2);
        fireEvent.click(screen.getAllByTestId('desktop-bot-onboarding-option')[1]);
        expect(onPick).toHaveBeenCalledWith('先随便聊聊');
        expect(onOther).not.toHaveBeenCalled();
        expect(onSkip).not.toHaveBeenCalled();
    });

    it('Enter in the other-answer input submits the typed text; empty input does not', () => {
        const onPick = vi.fn();
        const onOther = vi.fn();
        const onSkip = vi.fn();
        render(
            <DesktopBotOnboardingCard
                question="q"
                options={['a']}
                otherPlaceholder="输入其他答案"
                skipLabel="跳过"
                onPick={onPick}
                onOther={onOther}
                onSkip={onSkip}
            />,
        );
        const input = screen.getByTestId('desktop-bot-onboarding-other') as HTMLInputElement;
        fireEvent.keyDown(input, { key: 'Enter' });
        expect(onOther).not.toHaveBeenCalled();
        fireEvent.change(input, { target: { value: '  帮我盯行情  ' } });
        fireEvent.keyDown(input, { key: 'Enter' });
        expect(onOther).toHaveBeenCalledWith('帮我盯行情');
        expect(onPick).not.toHaveBeenCalled();
        expect(onSkip).not.toHaveBeenCalled();
    });

    it('skip does not send anything', () => {
        const onPick = vi.fn();
        const onOther = vi.fn();
        const onSkip = vi.fn();
        render(
            <DesktopBotOnboardingCard
                question="q"
                options={['a', 'b']}
                otherPlaceholder="other"
                skipLabel="跳过"
                onPick={onPick}
                onOther={onOther}
                onSkip={onSkip}
            />,
        );
        fireEvent.click(screen.getByTestId('desktop-bot-onboarding-skip'));
        expect(onSkip).toHaveBeenCalledTimes(1);
        expect(onPick).not.toHaveBeenCalled();
        expect(onOther).not.toHaveBeenCalled();
    });
});
