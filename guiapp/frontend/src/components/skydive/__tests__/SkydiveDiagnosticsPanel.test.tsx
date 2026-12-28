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
                { ts: 't2', phase: 'control', source: 'ctrl', reason: 'human_takeover', disposition: 'pause' },
            ],
        });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByTestId('skydive-diagnostics-count').textContent).toBe('2'));
        const rows = screen.getAllByTestId('skydive-diagnostics-row');
        expect(rows[0].textContent).toContain('t2');
        expect(rows[0].textContent).toContain('ctrl');
        expect(rows[0].textContent).toContain('human_takeover');
        expect(rows[1].textContent).toContain('computer_click');
        expect(rows[1].textContent).toContain('42ms');
    });

    it('does not render fail/0ms/zero-diff noise on entries without a result', async () => {
        // The Go snapshot emits result_ok=false / model_ms=0 / diff_ratio=0 for
        // entries that carry no such measurement (diff wake, session_end, ...).
        // Rendering those zero values as `fail`, `0ms` and `diff 0.000` made a
        // healthy ring look broken.
        mockState.SkydiveDiagnostics.mockResolvedValue({
            capacity: 64,
            count: 3,
            entries: [
                { ts: 't1', phase: 'diff', diff_ratio: 0.999, result_ok: false },
                { ts: 't2', phase: 'session_end', reason: 'disarmed', outcome: 'completed', result_ok: false },
                { ts: 't3', phase: 'fresh_frame', tool: 'computer_click', result_ok: false },
            ],
        });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByTestId('skydive-diagnostics-count').textContent).toBe('3'));
        const rows = screen.getAllByTestId('skydive-diagnostics-row');
        // Newest-first order: fresh_frame, session_end, diff.
        expect(rows[0].textContent).toContain('fail');
        expect(rows[1].textContent).not.toContain('fail');
        expect(rows[1].textContent).not.toContain('0ms');
        expect(rows[1].textContent).not.toContain('diff ');
        expect(rows[2].textContent).toContain('diff 0.999');
        expect(rows[2].textContent).not.toContain('fail');
    });

    it('shows the empty state when there are no entries', async () => {
        mockState.SkydiveDiagnostics.mockResolvedValue({ capacity: 64, count: 0, entries: [] });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByText('暂无诊断记录')).toBeTruthy());
    });

    it('renders the doctor readiness summary bar when present', async () => {
        mockState.SkydiveDiagnostics.mockResolvedValue({
            capacity: 64,
            count: 0,
            entries: [],
            doctor: {
                ok: false,
                summary: { ok: 1, warn: 1, fail: 0 },
                checks: [
                    { id: 'model_service', status: 'ok', message: '模型服务已就绪' },
                    { id: 'uipi_foreground', status: 'warn', message: '当前前台窗口权限高于本进程', fix: '切换到普通权限窗口' },
                ],
            },
        });
        render(<SkydiveDiagnosticsPanel />);
        await waitFor(() => expect(screen.getByTestId('skydive-doctor-bar')).toBeTruthy());
        const items = screen.getAllByTestId('skydive-doctor-item');
        expect(items).toHaveLength(2);
        expect(items[0].textContent).toContain('模型服务已就绪');
        expect(items[1].textContent).toContain('切换到普通权限窗口');
    });
});
