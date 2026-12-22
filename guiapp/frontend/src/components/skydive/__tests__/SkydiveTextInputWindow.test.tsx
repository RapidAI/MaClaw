import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import SkydiveTextInputWindow from '../SkydiveTextInputWindow';

const mockState = vi.hoisted(() => ({
    SkydiveSubmitTextInput: vi.fn(),
    SkydiveHideTextInputWindow: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SkydiveSubmitTextInput: mockState.SkydiveSubmitTextInput,
    SkydiveHideTextInputWindow: mockState.SkydiveHideTextInputWindow,
}));

describe('SkydiveTextInputWindow', () => {
    beforeEach(() => {
        mockState.SkydiveSubmitTextInput.mockReset().mockResolvedValue(undefined);
        mockState.SkydiveHideTextInputWindow.mockReset().mockResolvedValue(undefined);
    });

    it('submits the trimmed draft on Enter', () => {
        render(<SkydiveTextInputWindow />);
        const field = screen.getByTestId('skydive-text-input-field');
        fireEvent.change(field, { target: { value: '  打开设置  ' } });
        fireEvent.keyDown(field, { key: 'Enter' });
        expect(mockState.SkydiveSubmitTextInput).toHaveBeenCalledWith('打开设置');
        expect(mockState.SkydiveHideTextInputWindow).not.toHaveBeenCalled();
    });

    it('dismisses on Esc without submitting', () => {
        render(<SkydiveTextInputWindow />);
        const field = screen.getByTestId('skydive-text-input-field');
        fireEvent.change(field, { target: { value: '还没想好' } });
        fireEvent.keyDown(field, { key: 'Escape' });
        expect(mockState.SkydiveHideTextInputWindow).toHaveBeenCalledTimes(1);
        expect(mockState.SkydiveSubmitTextInput).not.toHaveBeenCalled();
    });

    it('ignores Enter while IME composition is active', () => {
        render(<SkydiveTextInputWindow />);
        const field = screen.getByTestId('skydive-text-input-field');
        fireEvent.change(field, { target: { value: '打' } });
        fireEvent.keyDown(field, { key: 'Enter', keyCode: 229 });
        expect(mockState.SkydiveSubmitTextInput).not.toHaveBeenCalled();
    });

    it('ignores Enter on an empty draft', () => {
        render(<SkydiveTextInputWindow />);
        fireEvent.keyDown(screen.getByTestId('skydive-text-input-field'), { key: 'Enter' });
        expect(mockState.SkydiveSubmitTextInput).not.toHaveBeenCalled();
    });
});
