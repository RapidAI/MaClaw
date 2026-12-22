import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { useEffect, useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { KnowledgeImportProvider, useKnowledgeImport } from '../KnowledgeImportContext';
import { KnowledgeImportDialog, type ImportJob } from '../KnowledgeImportDialog';

const mocks = vi.hoisted(() => ({
    status: vi.fn(),
    selectFiles: vi.fn(),
    scanFiles: vi.fn(),
    startImportFiles: vi.fn(),
    listeners: new Map<string, Set<(data: any) => void>>(),
}));

vi.mock('../../../../wailsjs/go/main/App', async importOriginal => ({
    ...(await importOriginal() as object),
    KnowledgeImportJobStatus: mocks.status,
    SelectKnowledgeFiles: mocks.selectFiles,
    KnowledgeScanFiles: mocks.scanFiles,
    KnowledgeStartImportFiles: mocks.startImportFiles,
}));

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn((event: string, cb: (data: any) => void) => {
        let set = mocks.listeners.get(event);
        if (!set) {
            set = new Set();
            mocks.listeners.set(event, set);
        }
        set.add(cb);
        return () => { set?.delete(cb); };
    }),
    EventsOff: vi.fn(),
}));

function emitWailsEvent(event: string, data: any) {
    const set = mocks.listeners.get(event);
    if (!set) return;
    for (const cb of Array.from(set)) {
        cb(data);
    }
}

function ImportHarness() {
    const { job, publishJob } = useKnowledgeImport();
    return (
        <button onClick={() => publishJob({ id: 'job_1', status: 'running' })}>
            job:{job?.status || 'none'}
        </button>
    );
}

function renderProvider() {
    return render(
        <KnowledgeImportProvider>
            <ImportHarness />
        </KnowledgeImportProvider>,
    );
}

describe('KnowledgeImportProvider polling', () => {
    beforeEach(() => {
        vi.useFakeTimers();
        Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
        mocks.status.mockResolvedValue({ id: 'job_1', status: 'running' });
    });

    afterEach(() => {
        cleanup();
        vi.useRealTimers();
        vi.clearAllMocks();
        mocks.listeners.clear();
        Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
    });

    it('pauses while hidden and refreshes immediately when visible', async () => {
        renderProvider();
        fireEvent.click(screen.getByRole('button'));
        expect(mocks.status).not.toHaveBeenCalled();
        await act(async () => {
            vi.advanceTimersByTime(2000);
            await Promise.resolve();
        });
        expect(mocks.status).toHaveBeenCalledTimes(1);

        act(() => {
            Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
            document.dispatchEvent(new Event('visibilitychange'));
            vi.advanceTimersByTime(6000);
        });
        expect(mocks.status).toHaveBeenCalledTimes(1);

        await act(async () => {
            Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
            document.dispatchEvent(new Event('visibilitychange'));
            await Promise.resolve();
        });
        expect(mocks.status).toHaveBeenCalledTimes(2);
    });

    it('stops polling after a terminal snapshot', async () => {
        mocks.status.mockResolvedValue({ id: 'job_1', status: 'completed' });
        renderProvider();
        fireEvent.click(screen.getByRole('button'));
        await act(async () => {
            vi.advanceTimersByTime(2000);
            await Promise.resolve();
        });
        expect(mocks.status).toHaveBeenCalledTimes(1);
        expect(screen.getByRole('button', { name: /job:/ }).textContent).toBe('job:completed');
        await act(async () => {
            vi.advanceTimersByTime(10000);
            await Promise.resolve();
        });
        expect(mocks.status).toHaveBeenCalledTimes(1);
    });

    it('does not ping-pong or regress when dialog and provider receive concurrent progress and stale polls', async () => {
        let panelRenders = 0;
        mocks.selectFiles.mockResolvedValue(['C:\\docs\\DeepSeek_V4.pdf']);
        mocks.scanFiles.mockResolvedValue({ total_files: 1, queued_files: 1 });
        mocks.startImportFiles.mockResolvedValue({
            id: 'job_pdf',
            status: 'running',
            result: { total_files: 1, processed_files: 0, current_file: 'DeepSeek_V4.pdf', current_step: 'saving', step_progress: 20 },
        });
        // Simulate a stale in-flight poll response that still reports 20% saving.
        mocks.status.mockResolvedValue({
            id: 'job_pdf',
            status: 'running',
            result: { total_files: 1, processed_files: 0, current_file: 'DeepSeek_V4.pdf', current_step: 'saving', step_progress: 20 },
        });

        function DialogHost() {
            panelRenders += 1;
            const globalImport = useKnowledgeImport();
            const [open, setOpen] = useState(true);
            const [localJob, setLocalJob] = useState<ImportJob | null>(null);
            const setGlobalDialogOpen = globalImport.setDialogOpen;
            useEffect(() => {
                setGlobalDialogOpen(open);
            }, [open, setGlobalDialogOpen]);
            return (
                <>
                    <div data-testid="panel-status">{localJob?.status || 'none'}</div>
                    <KnowledgeImportDialog
                        open={open}
                        onClose={() => {
                            setOpen(false);
                            globalImport.setDialogOpen(false);
                        }}
                        onJobUpdate={next => {
                            if (next) setLocalJob(next);
                            globalImport.publishJob(next);
                        }}
                        restoreJob={globalImport.job}
                        t={(en) => en}
                        lang="en"
                    />
                </>
            );
        }

        render(
            <KnowledgeImportProvider>
                <DialogHost />
            </KnowledgeImportProvider>,
        );

        await act(async () => {
            fireEvent.click(screen.getByText('Select Files'));
            await Promise.resolve();
            await Promise.resolve();
        });

        await act(async () => {
            fireEvent.click(screen.getByText('Start Import'));
            await Promise.resolve();
            await Promise.resolve();
        });

        const rendersBeforeEvents = panelRenders;

        // Concurrent progress events update both provider and dialog.
        act(() => {
            emitWailsEvent('knowledge:import-progress', {
                job_id: 'job_pdf',
                status: 'running',
                total_files: 1,
                processed_files: 0,
                current_file: 'DeepSeek_V4.pdf',
                current_step: 'saving',
                step_progress: 20,
            });
            emitWailsEvent('knowledge:import-progress', {
                job_id: 'job_pdf',
                status: 'indexing',
                total_files: 1,
                processed_files: 1,
                imported_files: 1,
                current_step: 'linking',
                step_progress: 40,
                last_item_path: 'DeepSeek_V4.pdf',
                last_item_status: 'imported',
            });
        });

        // Stale poll resolves while job is indexing — must not regress to 20% saving or loop.
        await act(async () => {
            vi.advanceTimersByTime(2000);
            await Promise.resolve();
            await Promise.resolve();
        });

        expect(screen.getByRole('heading', { name: 'Files imported · indexing…' })).toBeTruthy();
        expect(panelRenders - rendersBeforeEvents).toBeLessThan(10);

        // Terminal event completes import; must stay completed and bounded.
        act(() => {
            emitWailsEvent('knowledge:import-progress', {
                job_id: 'job_pdf',
                status: 'completed',
                total_files: 1,
                processed_files: 1,
                imported_files: 1,
            });
        });

        expect(screen.getByText('Import Completed')).toBeTruthy();
        expect(screen.getByTestId('panel-status').textContent).toBe('completed');
        expect(panelRenders - rendersBeforeEvents).toBeLessThan(15);

        // Closing the completed dialog dismisses the terminal job; a late terminal event
        // for the same job must not resurrect the floating bar.
        fireEvent.click(screen.getByText('Close'));
        act(() => {
            emitWailsEvent('knowledge:import-progress', {
                job_id: 'job_pdf',
                status: 'completed',
                total_files: 1,
                processed_files: 1,
                imported_files: 1,
            });
        });
        expect(screen.queryByRole('status')).toBeNull();
    });
});
