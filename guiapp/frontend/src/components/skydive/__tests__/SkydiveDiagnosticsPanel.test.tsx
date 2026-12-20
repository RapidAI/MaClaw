import { cleanup, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

const mockState = vi.hoisted(() => ({ SkydiveDiagnostics: vi.fn() }));

vi.mock('../../../../wailsjs/go/main/App', () => ({
    SkydiveDiagnostics: mockState.SkydiveDiagnostics,
}));

import { SkydiveDiagnosticsPanel } from '../SkydiveDiagnosticsPanel';

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

describe('SkydiveDiagnosticsPanel', () => {
    it('renders entries newest first and shows the count', async () => {
        mockState.SkydiveDiagnostics.mockResolvedValue({
            capacity: 64,
            count: 2,
            entries: [
                { ts: 't1', phase: 'commit', reason: 'ok', tool: 'computer_click', model_ms: 42, diff_ratio: 0.12, result_ok: true },
                { ts: 't2', phase: 'control', reason: 'human_takeover', disposition: 'pause' },
            ],
        });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByTestId('skydive-diagnostics-count').textContent).toBe('2'));
        const rows = screen.getAllByTestId('skydive-diagnostics-row');
        expect(rows[0].textContent).toContain('t2');
        expect(rows[0].textContent).toContain('human_takeover');
        expect(rows[1].textContent).toContain('computer_click');
        expect(rows[1].textContent).toContain('42ms');
    });

    it('shows the empty state when there are no entries', async () => {
        mockState.SkydiveDiagnostics.mockResolvedValue({ capacity: 64, count: 0, entries: [] });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByText('暂无诊断记录')).toBeTruthy());
    });
});
