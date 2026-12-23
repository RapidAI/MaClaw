/**
 * Pure state types and monotonic merge helpers for knowledge import jobs.
 * Kept free of React, Wails bindings, and dialog UI so KnowledgeImportProvider
 * at the app root does not eagerly pull KnowledgeImportDialog into the entry chunk.
 */

export type KnowledgeImportTFunc = (en: string, zhHans: string, zhHant?: string) => string;

export type ImportFailedItem = {
    file_path?: string;
    error?: string;
};

export type ImportResult = {
    batch_id?: string;
    status?: string;
    root_path?: string;
    total_files?: number;
    queued_files?: number;
    duplicate_files?: number;
    skipped_files?: number;
    imported_files?: number;
    failed_files?: number;
    processed_files?: number;
    current_file?: string;
    current_step?: string;
    step_progress?: number;
    total_steps?: number;
    current_step_num?: number;
    estimated_bytes?: number;
    warnings?: string[];
    ext_counts?: Record<string, number>;
    failed_items?: ImportFailedItem[];
    last_item_path?: string;
    last_item_status?: string;
    last_item_reason?: string;
};

export type ImportJob = {
    id?: string;
    status?: string;
    error?: string;
    result?: ImportResult;
};

/** True when the import job is still in flight (including background indexing). */
export function isKnowledgeImportJobActive(job: ImportJob | null | undefined): boolean {
    const st = String(job?.status || '').toLowerCase();
    return ['queued', 'running', 'pending', 'indexing'].includes(st);
}

/** True when the import job has finished (success or failure). */
export function isKnowledgeImportJobTerminal(job: ImportJob | null | undefined): boolean {
    const st = String(job?.status || '').toLowerCase();
    return st === 'completed' || st === 'failed';
}

export function importJobStatusRank(status?: string): number {
    switch (String(status || '').toLowerCase()) {
        case 'failed': return 5;
        case 'completed': return 4;
        case 'indexing': return 3;
        case 'running': return 2;
        case 'queued':
        case 'pending': return 1;
        default: return 0;
    }
}

function indexingStepRank(step?: string): number {
    switch (String(step || '').toLowerCase()) {
        case 'embedding': return 3;
        case 'linking': return 2;
        case 'post_index': return 1;
        default: return 0;
    }
}

function importJobsEquivalent(a: ImportJob, b: ImportJob): boolean {
    if (String(a.id || '') !== String(b.id || '')) return false;
    if (String(a.status || '') !== String(b.status || '')) return false;
    if (String(a.error || '') !== String(b.error || '')) return false;
    const ar = a.result;
    const br = b.result;
    if (!ar && !br) return true;
    if (!ar || !br) return false;
    return (
        String(ar.status || '') === String(br.status || '') &&
        (ar.total_files || 0) === (br.total_files || 0) &&
        (ar.processed_files || 0) === (br.processed_files || 0) &&
        (ar.imported_files || 0) === (br.imported_files || 0) &&
        (ar.skipped_files || 0) === (br.skipped_files || 0) &&
        (ar.failed_files || 0) === (br.failed_files || 0) &&
        String(ar.current_file || '') === String(br.current_file || '') &&
        String(ar.current_step || '') === String(br.current_step || '') &&
        (ar.step_progress || 0) === (br.step_progress || 0) &&
        (ar.current_step_num || 0) === (br.current_step_num || 0) &&
        (ar.total_steps || 0) === (br.total_steps || 0) &&
        String(ar.last_item_path || '') === String(br.last_item_path || '') &&
        String(ar.last_item_status || '') === String(br.last_item_status || '') &&
        String(ar.last_item_reason || '') === String(br.last_item_reason || '') &&
        (ar.failed_items?.length || 0) === (br.failed_items?.length || 0)
    );
}

function isStaleSamePhaseUpdate(
    prev: ImportJob,
    nextStatus: string,
    nextResult: ImportResult | undefined,
): boolean {
    const st = String(prev.status || '').toLowerCase();
    if (st !== nextStatus) return false;
    if (st === 'running' || st === 'queued' || st === 'pending') {
        const prevProcessed = prev.result?.processed_files || 0;
        const nextProcessed = nextResult?.processed_files || 0;
        if (nextProcessed < prevProcessed) return true;
        if (nextProcessed === prevProcessed) {
            const prevFile = String(prev.result?.current_file || '');
            const nextFile = String(nextResult?.current_file || '');
            if (prevFile && nextFile === prevFile) {
                const prevStepNum = prev.result?.current_step_num || 0;
                const nextStepNum = nextResult?.current_step_num || 0;
                if (prevStepNum > 0 && nextStepNum > 0 && nextStepNum < prevStepNum) return true;
                if (
                    String(prev.result?.current_step || '') === String(nextResult?.current_step || '') &&
                    (nextResult?.step_progress || 0) < (prev.result?.step_progress || 0)
                ) {
                    return true;
                }
            }
        }
    } else if (st === 'indexing') {
        const prevIdx = indexingStepRank(prev.result?.current_step);
        const nextIdx = indexingStepRank(nextResult?.current_step);
        if (prevIdx > 0 && nextIdx > 0 && nextIdx < prevIdx) return true;
        if (
            prevIdx > 0 &&
            nextIdx === prevIdx &&
            (nextResult?.step_progress || 0) < (prev.result?.step_progress || 0)
        ) {
            return true;
        }
    }
    return false;
}

/**
 * Monotonically merge a polled or externally synced ImportJob snapshot into prev.
 * Prevents stale polls or out-of-order snapshots from regressing status/progress,
 * and returns `prev` by reference when nothing material changed.
 */
export function mergeKnowledgeImportJobSnapshot(
    prev: ImportJob | null,
    incoming: ImportJob | null | undefined,
): ImportJob | null {
    if (!incoming) return prev;
    if (!prev) return incoming;
    if (prev === incoming) return prev;

    const prevId = String(prev.id || '').trim();
    const nextId = String(incoming.id || '').trim();
    if (prevId && nextId && prevId !== nextId) return incoming;

    const prevRank = importJobStatusRank(prev.status);
    const nextRank = importJobStatusRank(incoming.status);
    if (nextRank > 0 && prevRank > 0 && nextRank < prevRank) {
        return prev;
    }
    const nextStatus = String(incoming.status || prev.status || '').toLowerCase();
    if (nextRank === prevRank && isStaleSamePhaseUpdate(prev, nextStatus, incoming.result)) {
        return prev;
    }

    const mergedResult: ImportResult = { ...(prev.result || {}), ...(incoming.result || {}) };
    if ((incoming.result?.processed_files || 0) > (prev.result?.processed_files || 0)) {
        if (incoming.result?.current_step === undefined) mergedResult.current_step = '';
        if (incoming.result?.step_progress === undefined) mergedResult.step_progress = 0;
        if (incoming.result?.current_step_num === undefined) mergedResult.current_step_num = 0;
        if (incoming.result?.total_steps === undefined) mergedResult.total_steps = 0;
    }
    if (nextStatus === 'indexing' && incoming.result?.current_file === undefined) {
        mergedResult.current_file = '';
    }
    if ((nextStatus === 'completed' || nextStatus === 'failed') && !incoming.result?.current_step) {
        if (incoming.result?.current_file === undefined) mergedResult.current_file = '';
        mergedResult.current_step = '';
        mergedResult.step_progress = 0;
        mergedResult.current_step_num = 0;
        mergedResult.total_steps = 0;
    }
    const merged: ImportJob = {
        ...prev,
        ...incoming,
        id: incoming.id || prev.id,
        status: incoming.status || prev.status,
        error: incoming.error || prev.error,
        result: mergedResult,
    };
    return importJobsEquivalent(prev, merged) ? prev : merged;
}

/** Merge a progress event payload into an ImportJob (shared by dialog + global host). */
export function mergeKnowledgeImportProgress(prev: ImportJob | null, data: any): ImportJob {
    const base: ImportJob = prev || { id: data?.job_id };
    const prevRank = importJobStatusRank(base.status);
    const nextRank = importJobStatusRank(data?.status || base.status);
    // Never regress terminal -> active, failed -> completed, or indexing -> running.
    if (prev && prevRank > 0 && nextRank > 0 && nextRank < prevRank) {
        return prev;
    }
    const status = data?.status || base.status;
    const nextStatus = String(status || '').toLowerCase();
    if (prev && nextRank === prevRank && isStaleSamePhaseUpdate(prev, nextStatus, data)) {
        return prev;
    }

    const mergedResult = { ...(base.result || {}), ...data };
    // When a new file completes, clear stale per-file step fields if omitted (omitempty).
    if ((data?.processed_files || 0) > (base.result?.processed_files || 0)) {
        if (data.current_step === undefined) mergedResult.current_step = '';
        if (data.step_progress === undefined) mergedResult.step_progress = 0;
        if (data.current_step_num === undefined) mergedResult.current_step_num = 0;
        if (data.total_steps === undefined) mergedResult.total_steps = 0;
    }
    // Explicit post-import indexing events always win for step fields.
    if (data?.status === 'indexing' || data?.current_step === 'embedding' || data?.current_step === 'linking') {
        if (data.current_step !== undefined) mergedResult.current_step = data.current_step ?? '';
        if (data.step_progress !== undefined) mergedResult.step_progress = data.step_progress;
        if (data.current_step_num !== undefined) mergedResult.current_step_num = data.current_step_num;
        if (data.total_steps !== undefined) mergedResult.total_steps = data.total_steps;
    }
    // Terminal events clear step labels even when omitempty drops empty strings.
    if (nextStatus === 'completed' || nextStatus === 'failed') {
        if (!data?.current_step) {
            mergedResult.current_step = '';
            mergedResult.step_progress = 0;
            mergedResult.current_step_num = 0;
            mergedResult.total_steps = 0;
        }
    }
    const merged: ImportJob = {
        ...base,
        id: data?.job_id || base.id,
        status,
        error: data?.error || base.error,
        result: mergedResult,
    };
    return prev && importJobsEquivalent(prev, merged) ? prev : merged;
}
