import { describe, expect, it, vi } from 'vitest';
import { act, render, screen } from '@testing-library/react';
import SkydiveLabelWindow from '../SkydiveLabelWindow';

const listeners = vi.hoisted(() => new Map<string, (payload: unknown) => void>());

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn((event: string, callback: (payload: unknown) => void) => {
        listeners.set(event, callback);
        return () => { listeners.delete(event); };
    }),
}));

describe('SkydiveLabelWindow', () => {
    it('renders the latest pointer-label text', () => {
        render(<SkydiveLabelWindow />);
        expect(screen.queryByText('点击 保存')).toBeNull();
        act(() => { listeners.get('skydive:pointer-label')?.({ text: '点击 保存' }); });
        expect(screen.getByText('点击 保存')).toBeTruthy();
    });

    it('ignores malformed payloads', () => {
        render(<SkydiveLabelWindow />);
        act(() => { listeners.get('skydive:pointer-label')?.({ text: 42 }); });
        expect(screen.queryByText('42')).toBeNull();
    });
});
