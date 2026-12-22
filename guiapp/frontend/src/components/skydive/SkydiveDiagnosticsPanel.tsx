import { useEffect, useState } from 'react';
import { SkydiveDiagnostics } from '../../../wailsjs/go/main/App';
import { startVisibleInterval } from '../../utils/visibleInterval';

// Read-only diagnostic view (A7): polls App.SkydiveDiagnostics and renders
// the ring newest-first. Entries carry structured fields only: no raw
// arguments, transcripts or screen text ever reach this panel.
interface SkydiveDiagEntry {
    ts?: string;
    source?: string;
    phase?: string;
    reason?: string;
    diff_ratio?: number;
    model_ms?: number;
    tool?: string;
    result_ok?: boolean;
    effect?: string;
    endpoint_source?: string;
    decode_count?: number;
}

/** Only these entries carry a real result. The Go snapshot emits result_ok
 *  as a plain bool for every entry, so rendering `false` as `fail` on diff /
 *  session_end / capture rows would paint the whole ring red with "fail"
 *  when nothing failed. */
function entryHasResult(e: SkydiveDiagEntry): boolean {
    if (e.result_ok === true) return true;
    if (e.phase === 'fresh_frame' || e.phase === 'effect') return true;
    // The beat-outcome commit row (skydiveRecordBeatOutcome) has no reason;
    // commit rows with a reason are gate refusals/no-ops, not tool results.
    return e.phase === 'commit' && !e.reason;
}

type LoadDiagnostics = () => Promise<unknown>;

const defaultLoad: LoadDiagnostics = () => Promise.resolve(SkydiveDiagnostics());

function diagEntriesEqual(a: SkydiveDiagEntry[], b: SkydiveDiagEntry[]): boolean {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
        const x = a[i];
        const y = b[i];
        if (
            x.ts !== y.ts ||
            x.source !== y.source ||
            x.phase !== y.phase ||
            x.reason !== y.reason ||
            x.diff_ratio !== y.diff_ratio ||
            x.model_ms !== y.model_ms ||
            x.tool !== y.tool ||
            x.result_ok !== y.result_ok ||
            x.effect !== y.effect ||
            x.endpoint_source !== y.endpoint_source ||
            x.decode_count !== y.decode_count
        ) {
            return false;
        }
    }
    return true;
}

export function SkydiveDiagnosticsPanel({ load = defaultLoad }: { load?: LoadDiagnostics }) {
    const [entries, setEntries] = useState<SkydiveDiagEntry[]>([]);
    useEffect(() => {
        let stopped = false;
        const poll = () => {
            let pending: Promise<unknown>;
            try {
                pending = Promise.resolve(load());
            } catch {
                // Binding absent (older frontend): keep the last view.
                return;
            }
            void pending.then((raw) => {
                if (stopped || !raw || typeof raw !== 'object') return;
                const list = (raw as { entries?: unknown }).entries;
                if (!Array.isArray(list)) return;
                const next = list.filter((e): e is SkydiveDiagEntry => !!e && typeof e === 'object');
                setEntries((prev) => (diagEntriesEqual(prev, next) ? prev : next));
            }).catch(() => {
                // Diagnostics are best-effort; a failed poll keeps the last view.
            });
        };
        poll();
        const stopPoll = startVisibleInterval(poll, 2000);
        return () => {
            stopped = true;
            stopPoll();
        };
    }, [load]);
    const rows = [...entries].reverse();
    return (
        <section className="skydive-panel__diagnostics" data-testid="skydive-diagnostics-panel" aria-label="Skydive 诊断">
            <h3 className="skydive-panel__diagnostics-title">诊断 <span data-testid="skydive-diagnostics-count">{entries.length}</span></h3>
            {rows.length === 0 ? (
                <p className="skydive-panel__diagnostics-empty">暂无诊断记录</p>
            ) : (
                <ul className="skydive-panel__diagnostics-list">
                    {rows.map((e, i) => (
                        <li key={`${e.ts ?? ''}-${i}`} data-testid="skydive-diagnostics-row">
                            <span>{e.ts ?? ''}</span>{' '}
                            <span>{e.phase ?? ''}</span>{' '}
                            <span>{e.source ?? ''}</span>{' '}
                            <span>{e.reason ?? ''}</span>{' '}
                            <span>{e.tool ?? ''}</span>{' '}
                            <span>{typeof e.model_ms === 'number' && e.model_ms > 0 ? `${e.model_ms}ms` : ''}</span>{' '}
                            <span>{typeof e.diff_ratio === 'number' && e.diff_ratio > 0 ? `diff ${e.diff_ratio.toFixed(3)}` : ''}</span>{' '}
                            <span>{entryHasResult(e) && typeof e.result_ok === 'boolean' ? (e.result_ok ? 'ok' : 'fail') : ''}</span>{' '}
                            <span>{e.effect ?? ''}</span>{' '}
                            <span>{e.endpoint_source ?? ''}</span>
                        </li>
                    ))}
                </ul>
            )}
        </section>
    );
}

export default SkydiveDiagnosticsPanel;
