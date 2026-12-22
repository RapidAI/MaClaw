import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import SkydivePaintCanvas from '../SkydivePaintCanvas';

const mockState = vi.hoisted(() => ({
    SkydiveExitPaintingMode: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SkydiveExitPaintingMode: mockState.SkydiveExitPaintingMode,
}));

describe('SkydivePaintCanvas', () => {
    beforeEach(() => {
        mockState.SkydiveExitPaintingMode.mockReset().mockResolvedValue(undefined);
    });

    it('exits painting mode on Esc', () => {
        render(<SkydivePaintCanvas />);
        expect(screen.getByTestId('skydive-paint-canvas')).toBeTruthy();
        fireEvent.keyDown(window, { key: 'Escape' });
        expect(mockState.SkydiveExitPaintingMode).toHaveBeenCalledTimes(1);
    });

    it('does not exit on other keys', () => {
        render(<SkydivePaintCanvas />);
        fireEvent.keyDown(window, { key: 'Enter' });
        expect(mockState.SkydiveExitPaintingMode).not.toHaveBeenCalled();
    });
});
