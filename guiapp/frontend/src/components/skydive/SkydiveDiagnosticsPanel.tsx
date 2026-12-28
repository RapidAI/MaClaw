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

interface SkydiveDoctorCheck {
    id: string;
    status: 'ok' | 'warn' | 'fail' | string;
    message: string;
    fix?: string;
}

interface SkydiveDoctorReport {
    ok: boolean;
    summary?: { ok: number; warn: number; fail: number };
    checks: SkydiveDoctorCheck[];
}

type LoadDiagnostics = () => Promise<unknown>;

const defaultLoad: LoadDiagnostics = () => Promise.resolve(SkydiveDiagnostics());

function doctorReportsEqual(a: SkydiveDoctorReport | null, b: SkydiveDoctorReport | null): boolean {
    if (a === b) return true;
    if (!a || !b || a.ok !== b.ok || a.checks.length !== b.checks.length) return false;
    for (let i = 0; i < a.checks.length; i++) {
        const x = a.checks[i];
        const y = b.checks[i];
        if (x.id !== y.id || x.status !== y.status || x.message !== y.message || x.fix !== y.fix) {
            return false;
        }
    }
    return true;
}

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
    const [doctor, setDoctor] = useState<SkydiveDoctorReport | null>(null);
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
                const obj = raw as { entries?: unknown; doctor?: unknown };
                if (Array.isArray(obj.entries)) {
                    const next = obj.entries.filter((e): e is SkydiveDiagEntry => !!e && typeof e === 'object');
                    setEntries((prev) => (diagEntriesEqual(prev, next) ? prev : next));
                }
                if (obj.doctor && typeof obj.doctor === 'object' && Array.isArray((obj.doctor as { checks?: unknown }).checks)) {
                    const rawDoc = obj.doctor as { ok?: unknown; summary?: { ok: number; warn: number; fail: number }; checks: unknown[] };
                    const checks = rawDoc.checks.filter((c): c is SkydiveDoctorCheck =>
                        !!c && typeof c === 'object' && typeof (c as SkydiveDoctorCheck).id === 'string' && typeof (c as SkydiveDoctorCheck).message === 'string',
                    );
                    const nextDoc: SkydiveDoctorReport = {
                        ok: rawDoc.ok === true,
                        summary: rawDoc.summary,
                        checks,
                    };
                    setDoctor((prev) => (doctorReportsEqual(prev, nextDoc) ? prev : nextDoc));
                }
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
            <details className="skydive-panel__diagnostics-details">
                <summary className="skydive-panel__diagnostics-summary">
                    <span className="skydive-panel__diagnostics-title">诊断日志</span>
                    <span className={'skydive-panel__diagnostics-count' + (entries.length > 0 ? ' is-active' : '')} data-testid="skydive-diagnostics-count">{entries.length}</span>
                </summary>
                <div className="skydive-panel__diagnostics-body">
                    {doctor && doctor.checks.length > 0 ? (
                        <div className="skydive-panel__doctor" data-testid="skydive-doctor-bar">
                            <ul className="skydive-panel__doctor-list">
                                {doctor.checks.map((c) => (
                                    <li key={c.id} className="skydive-panel__doctor-item" data-testid="skydive-doctor-item">
                                        <span className={'skydive-diag__status ' + (c.status === 'ok' ? 'is-ok' : 'is-fail')}>{c.status}</span>{' '}
                                        <span className="skydive-diag__meta">{c.message}</span>
                                        {c.fix ? <span className="skydive-diag__meta">{` — ${c.fix}`}</span> : null}
                                    </li>
                                ))}
                            </ul>
                        </div>
                    ) : null}
                    {rows.length === 0 ? (
                        <p className="skydive-panel__diagnostics-empty">暂无诊断记录</p>
                    ) : (
                        <ul className="skydive-panel__diagnostics-list">
                            {rows.map((e, i) => {
                                const hasResult = entryHasResult(e) && typeof e.result_ok === 'boolean';
                                return (
                                    <li key={`${e.ts ?? ''}-${i}`} className="skydive-panel__diagnostics-row" data-testid="skydive-diagnostics-row">
                                        {e.ts ? <span className="skydive-diag__ts">{e.ts}</span> : null}{' '}
                                        {e.phase ? <span className="skydive-diag__phase">{e.phase}</span> : null}{' '}
                                        {e.source ? <span className="skydive-diag__meta">{e.source}</span> : null}{' '}
                                        {e.reason ? <span className="skydive-diag__meta">{e.reason}</span> : null}{' '}
                                        {e.tool ? <span className="skydive-diag__tool">{e.tool}</span> : null}{' '}
                                        {typeof e.model_ms === 'number' && e.model_ms > 0 ? <span className="skydive-diag__num">{`${e.model_ms}ms`}</span> : null}{' '}
                                        {typeof e.diff_ratio === 'number' && e.diff_ratio > 0 ? <span className="skydive-diag__num">{`diff ${e.diff_ratio.toFixed(3)}`}</span> : null}{' '}
                                        {hasResult ? (
                                            <span className={'skydive-diag__status ' + (e.result_ok ? 'is-ok' : 'is-fail')}>
                                                {e.result_ok ? 'ok' : 'fail'}
                                            </span>
                                        ) : null}{' '}
                                        {e.effect ? <span className="skydive-diag__meta">{e.effect}</span> : null}{' '}
                                        {e.endpoint_source ? <span className="skydive-diag__meta">{e.endpoint_source}</span> : null}
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                </div>
            </details>
        </section>
    );
}

export default SkydiveDiagnosticsPanel;
