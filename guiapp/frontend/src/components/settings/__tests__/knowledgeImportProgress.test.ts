import { describe, expect, it } from 'vitest';
import {
    isKnowledgeImportJobActive,
    isKnowledgeImportJobTerminal,
    knowledgeImportSupportedFormatsHint,
    knowledgeImportSupportedFormatsHintZhHans,
    mergeKnowledgeImportJobSnapshot,
    mergeKnowledgeImportProgress,
} from '../KnowledgeImportDialog';

describe('knowledge import job helpers', () => {
    it('advertises every Office format while retaining the PPT rich-content caveat', () => {
        expect(knowledgeImportSupportedFormatsHint).toContain('PPT/PPTX');
        expect(knowledgeImportSupportedFormatsHint).toContain('DOC/DOCX');
        expect(knowledgeImportSupportedFormatsHint).toContain('XLS/XLSX');
        expect(knowledgeImportSupportedFormatsHintZhHans).toContain('PPT/PPTX');
        expect(knowledgeImportSupportedFormatsHintZhHans).toContain('.ppt 富内容需启用 OfficeRead 知识库灰度');
    });

    it('detects active and terminal statuses', () => {
        expect(isKnowledgeImportJobActive({ status: 'running' })).toBe(true);
        expect(isKnowledgeImportJobActive({ status: 'queued' })).toBe(true);
        expect(isKnowledgeImportJobActive({ status: 'pending' })).toBe(true);
        expect(isKnowledgeImportJobActive({ status: 'indexing' })).toBe(true);
        expect(isKnowledgeImportJobActive({ status: 'completed' })).toBe(false);
        expect(isKnowledgeImportJobTerminal({ status: 'completed' })).toBe(true);
        expect(isKnowledgeImportJobTerminal({ status: 'failed' })).toBe(true);
        expect(isKnowledgeImportJobTerminal({ status: 'indexing' })).toBe(false);
        expect(isKnowledgeImportJobTerminal({ status: 'running' })).toBe(false);
    });

    it('merges indexing post-work step fields', () => {
        const prev = {
            id: 'kjob_1',
            status: 'indexing',
            result: { processed_files: 10, imported_files: 10, total_files: 10 },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'indexing',
            processed_files: 10,
            imported_files: 10,
            total_files: 10,
            current_step: 'embedding',
            step_progress: 40,
        });
        expect(next.status).toBe('indexing');
        expect(next.result?.current_step).toBe('embedding');
        expect(next.result?.step_progress).toBe(40);
    });

    it('does not regress completed status back to indexing', () => {
        const prev = {
            id: 'kjob_1',
            status: 'completed',
            result: { processed_files: 2, imported_files: 2, total_files: 2, current_step: '' },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'indexing',
            processed_files: 2,
            imported_files: 2,
            total_files: 2,
            current_step: 'linking',
            step_progress: 0,
        });
        expect(next.status).toBe('completed');
    });

    it('does not overwrite failed with completed', () => {
        const prev = {
            id: 'kjob_1',
            status: 'failed',
            result: { processed_files: 3, imported_files: 2, failed_files: 1 },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'completed',
            processed_files: 3,
            imported_files: 2,
            failed_files: 1,
        });
        expect(next.status).toBe('failed');
    });

    it('clears step fields on terminal completion events', () => {
        const prev = {
            id: 'kjob_1',
            status: 'indexing',
            result: { processed_files: 2, imported_files: 2, current_step: 'embedding', step_progress: 80 },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'completed',
            processed_files: 2,
            imported_files: 2,
        });
        expect(next.status).toBe('completed');
        expect(next.result?.current_step).toBe('');
        expect(next.result?.step_progress).toBe(0);
    });

    it('merges progress events and clears stale step fields when a file completes', () => {
        const prev = {
            id: 'kjob_1',
            status: 'running',
            result: {
                processed_files: 1,
                current_step: 'parsing',
                step_progress: 40,
                current_step_num: 2,
                total_steps: 5,
            },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'running',
            processed_files: 2,
            imported_files: 2,
            current_file: 'b.md',
            // omit step fields (omitempty zeros)
        });
        expect(next.status).toBe('running');
        expect(next.result?.processed_files).toBe(2);
        expect(next.result?.imported_files).toBe(2);
        expect(next.result?.current_step).toBe('');
        expect(next.result?.step_progress).toBe(0);
        expect(next.result?.current_step_num).toBe(0);
        expect(next.result?.total_steps).toBe(0);
    });

    it('creates a job from the first progress event', () => {
        const next = mergeKnowledgeImportProgress(null, {
            job_id: 'kjob_new',
            status: 'running',
            total_files: 3,
            processed_files: 0,
        });
        expect(next.id).toBe('kjob_new');
        expect(next.status).toBe('running');
        expect(next.result?.total_files).toBe(3);
    });

    it('does not regress indexing back to running on late progress events', () => {
        const prev = {
            id: 'kjob_1',
            status: 'indexing',
            result: { processed_files: 1, imported_files: 1, total_files: 1, current_step: 'linking', step_progress: 30 },
        };
        const next = mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'running',
            processed_files: 0,
            imported_files: 0,
            total_files: 1,
            current_step: 'saving',
            step_progress: 20,
        });
        expect(next).toBe(prev);
    });

    it('monotonically merges polled snapshots without regressing status or step progress', () => {
        const current = {
            id: 'kjob_1',
            status: 'running',
            result: {
                total_files: 1,
                processed_files: 0,
                current_file: 'DeepSeek_V4.pdf',
                current_step: 'saving',
                step_progress: 60,
            },
        };
        const stalePoll = {
            id: 'kjob_1',
            status: 'running',
            result: {
                total_files: 1,
                processed_files: 0,
                current_file: 'DeepSeek_V4.pdf',
                current_step: 'saving',
                step_progress: 20,
            },
        };
        expect(mergeKnowledgeImportJobSnapshot(current, stalePoll)).toBe(current);

        const equivalent = {
            ...current,
            result: { ...current.result },
        };
        expect(mergeKnowledgeImportJobSnapshot(current, equivalent)).toBe(current);

        const done = {
            id: 'kjob_1',
            status: 'completed',
            result: {
                total_files: 1,
                processed_files: 1,
                imported_files: 1,
            },
        };
        const mergedDone = mergeKnowledgeImportJobSnapshot(current, done);
        expect(mergedDone?.status).toBe('completed');
        expect(mergedDone?.result?.current_file).toBe('');
        expect(mergedDone?.result?.current_step).toBe('');
        expect(mergeKnowledgeImportJobSnapshot(mergedDone, stalePoll)).toBe(mergedDone);
    });

    it('clears omitted step fields when a polled snapshot advances processed_files or enters indexing', () => {
        const running = {
            id: 'kjob_1',
            status: 'running',
            result: {
                total_files: 2,
                processed_files: 0,
                current_file: 'a.pdf',
                current_step: 'saving',
                step_progress: 40,
                current_step_num: 2,
                total_steps: 5,
            },
        };
        const nextFilePoll = {
            id: 'kjob_1',
            status: 'running',
            result: {
                total_files: 2,
                processed_files: 1,
                current_file: 'b.pdf',
            },
        };
        const advanced = mergeKnowledgeImportJobSnapshot(running, nextFilePoll);
        expect(advanced?.result?.current_step).toBe('');
        expect(advanced?.result?.step_progress).toBe(0);

        const indexingPoll = {
            id: 'kjob_1',
            status: 'indexing',
            result: {
                total_files: 2,
                processed_files: 2,
                current_step: 'linking',
                step_progress: 10,
            },
        };
        const indexing = mergeKnowledgeImportJobSnapshot(advanced, indexingPoll);
        expect(indexing?.result?.current_file).toBe('');
        expect(indexing?.result?.current_step).toBe('linking');
    });

    it('ignores stale same-phase progress events that move indexing or file progress backwards', () => {
        const prev = {
            id: 'kjob_1',
            status: 'indexing',
            result: {
                total_files: 1,
                processed_files: 1,
                current_step: 'embedding',
                step_progress: 60,
            },
        };
        expect(mergeKnowledgeImportProgress(prev, {
            job_id: 'kjob_1',
            status: 'indexing',
            total_files: 1,
            processed_files: 1,
            current_step: 'linking',
            step_progress: 90,
        })).toBe(prev);
    });
});
