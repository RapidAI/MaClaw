import { useEffect, useState } from 'react';
import { SkydiveDiagnostics } from '../../../wailsjs/go/main/App';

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

type LoadDiagnostics = () => Promise<unknown>;

const defaultLoad: LoadDiagnostics = () => Promise.resolve(SkydiveDiagnostics());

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
                setEntries(list.filter((e): e is SkydiveDiagEntry => !!e && typeof e === 'object'));
            }).catch(() => {
                // Diagnostics are best-effort; a failed poll keeps the last view.
            });
        };
        poll();
        const timer = window.setInterval(poll, 2000);
        return () => {
            stopped = true;
            window.clearInterval(timer);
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
                            <span>{e.reason ?? ''}</span>{' '}
                            <span>{e.tool ?? ''}</span>{' '}
                            <span>{typeof e.model_ms === 'number' ? `${e.model_ms}ms` : ''}</span>{' '}
                            <span>{typeof e.diff_ratio === 'number' ? `diff ${e.diff_ratio.toFixed(3)}` : ''}</span>{' '}
                            <span>{e.result_ok === true ? 'ok' : e.result_ok === false ? 'fail' : ''}</span>{' '}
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
