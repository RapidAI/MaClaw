import { useCallback, useEffect, useState } from 'react';
import {
    KnowledgeConfirmOntologyMetric,
    KnowledgeConfirmOntologyTerm,
    KnowledgeListDatasets,
    KnowledgeListOntology,
    KnowledgeOntologyTry,
    KnowledgeRecompileOntology,
    KnowledgeRejectOntologyJoin,
    KnowledgeRejectOntologyMetric,
    KnowledgeDiscardOntologyOverlay,
    KnowledgeRejectOntologyTerm,
    KnowledgeUpdateOntologyTerm,
} from '../../../wailsjs/go/main/App';

type Props = {
    sourceId: string;
    tableId: string;
};

type OntologyDataset = {
    id?: string;
    source_id?: string;
    sheet_name?: string;
    row_count?: number;
    ontology_state?: string;
    active_columns?: number;
    disabled_columns?: number;
    broken_bindings?: number;
    compile_status?: string;
    compile_error?: string;
};

type OntologyBinding = {
    column_id?: string;
    sheet_name?: string;
    column_name?: string;
    broken?: boolean;
};

type OntologyTerm = {
    id: string;
    name?: string;
    description?: string;
    status?: string;
    origin?: string;
    synonyms?: string[];
    edited?: boolean;
    bindings?: OntologyBinding[];
    local_overlay?: boolean;
    overlay_name?: string;
    overlay_description?: string;
    overlay_synonyms?: string[];
};

type OntologyJoin = {
    id: string;
    status?: string;
    broken?: boolean;
    broken_reason?: string;
    left_dataset_id?: string;
    right_dataset_id?: string;
};

type OntologyMetric = {
    id: string;
    name?: string;
    status?: string;
    broken?: boolean;
    broken_reason?: string;
    dataset_id?: string;
};

type OntologyCatalog = {
    terms?: OntologyTerm[];
    joins?: OntologyJoin[];
    metrics?: OntologyMetric[];
};

type TryResult = {
    coverage?: { covered?: boolean; code?: string; kind?: string; do_not_fall_back?: boolean };
    answer?: {
        value?: number;
        sql?: string;
        code?: string;
        citations?: Array<{ source_title?: string; sheet_name?: string; dataset_id?: string; column_name?: string }>;
    } | null;
};

function statusLabel(status?: string): string {
    return status === 'confirmed' ? '已确认' : '建议稿';
}

function joinIssueLabel(join: OntologyJoin): string {
    if (!join.broken) return '';
    if (join.broken_reason === 'probe_zero') return ' · 数据校验失败';
    return ' · 断裂';
}

function termDraftDescription(term: OntologyTerm): string {
    if (term.local_overlay && term.overlay_description) return term.overlay_description;
    return term.description || '';
}

function termDraftName(term: OntologyTerm): string {
    if (term.local_overlay && term.overlay_name) return term.overlay_name;
    return term.name || '';
}

function termDraftSynonyms(term: OntologyTerm): string[] {
    if (term.local_overlay && term.overlay_synonyms) return term.overlay_synonyms;
    return term.synonyms || [];
}

export function KnowledgeDataOntologyPanel({ sourceId, tableId }: Props) {
    const [datasets, setDatasets] = useState<OntologyDataset[]>([]);
    const [catalog, setCatalog] = useState<OntologyCatalog | null>(null);
    const [drafts, setDrafts] = useState<Record<string, string>>({});
    const [question, setQuestion] = useState('');
    const [trial, setTrial] = useState<TryResult | null>(null);
    const [error, setError] = useState('');
    const [busy, setBusy] = useState('');

    const scope = useCallback(() => ({ source_id: sourceId, dataset_id: tableId }), [sourceId, tableId]);

    const reload = useCallback(async () => {
        const [nextDatasets, nextCatalog] = await Promise.all([
            KnowledgeListDatasets({ source_id: sourceId }),
            KnowledgeListOntology(scope()),
        ]);
        const rows = (nextDatasets || []) as OntologyDataset[];
        const listed = (nextCatalog || {}) as OntologyCatalog;
        setDatasets(rows);
        setCatalog({
            terms: listed.terms || [],
            joins: listed.joins || [],
            metrics: listed.metrics || [],
        });
        setDrafts(prev => {
            const next = { ...prev };
            for (const term of listed.terms || []) {
                if (next[term.id] === undefined) next[term.id] = termDraftDescription(term);
            }
            return next;
        });
    }, [scope, sourceId]);

    useEffect(() => {
        let cancelled = false;
        setError('');
        void reload().catch((err: any) => {
            if (!cancelled) setError(err?.message || String(err));
        });
        return () => { cancelled = true; };
    }, [reload]);

    const run = async (name: string, action: () => Promise<unknown>) => {
        setBusy(name);
        setError('');
        try {
            await action();
            await reload();
        } catch (err: any) {
            setError(err?.message || String(err));
        } finally {
            setBusy('');
        }
    };

    const terms = catalog?.terms || [];
    const joins = catalog?.joins || [];
    const metrics = catalog?.metrics || [];

    return (
        <section className="knowledge-stack" data-testid="data-ontology-panel" aria-label="数据本体">
            <strong>数据本体</strong>
            {error ? <div className="knowledge-alert knowledge-alert--error" role="alert">{error}</div> : null}
            <div>
                <div className="knowledge-muted-line">数据集</div>
                {datasets.length === 0 ? <div className="knowledge-muted-line">还没有数据集。</div> : datasets.map(row => (
                    <div key={row.id || row.sheet_name} className="knowledge-muted-line" data-selected={row.id === tableId ? 'true' : undefined}>
                        <span>{row.sheet_name || row.id}</span>
                        <span> · 行数 {row.row_count ?? 0}</span>
                        <span> · {row.ontology_state || 'data_ready'}</span>
                        <span> · 活动列 {row.active_columns ?? 0}</span>
                        <span> · 停用列 {row.disabled_columns ?? 0}</span>
                        <span> · 断裂绑定 {row.broken_bindings ?? 0}</span>
                        {row.compile_status || row.compile_error ? (
                            <span> · 最近编译 {row.compile_status || ''}{row.compile_error ? ` ${row.compile_error}` : ''}</span>
                        ) : null}
                    </div>
                ))}
            </div>
            <div>
                <div className="knowledge-muted-line">术语</div>
                {terms.length === 0 ? <div className="knowledge-muted-line">还没有术语。</div> : terms.map(term => (
                    <div key={term.id} className="knowledge-stack">
                        <div>
                            <strong>{term.name}</strong>
                            <span> · {statusLabel(term.status)}</span>
                            {term.local_overlay ? <span> · 本地未发布修改</span> : null}
                            {term.synonyms?.length ? <span> · {term.synonyms.join('、')}</span> : null}
                            {(term.bindings || []).map(binding => (
                                <span key={binding.column_id || binding.column_name}>
                                    {' '}· {binding.sheet_name || ''} / {binding.column_name || ''}
                                    {binding.broken ? ' 断裂' : ''}
                                </span>
                            ))}
                        </div>
                        <div className="knowledge-inline-actions">
                            <input
                                className="knowledge-input"
                                aria-label={`${term.name || '术语'}说明`}
                                value={drafts[term.id] ?? termDraftDescription(term)}
                                onChange={event => setDrafts(prev => ({ ...prev, [term.id]: event.target.value }))}
                            />
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('edit', () => KnowledgeUpdateOntologyTerm({
                                ...scope(),
                                term_id: term.id,
                                name: termDraftName(term),
                                description: drafts[term.id] ?? termDraftDescription(term),
                                synonyms: termDraftSynonyms(term),
                            }))}>保存说明</button>
                            {term.status !== 'confirmed' ? (
                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={() => void run('confirm-term', () => KnowledgeConfirmOntologyTerm({ ...scope(), term_id: term.id }))}>确认术语</button>
                            ) : null}
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('reject-term', () => KnowledgeRejectOntologyTerm({ ...scope(), term_id: term.id }))}>拒绝术语</button>
                            {term.local_overlay ? (
                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('discard-overlay', async () => {
                                    await KnowledgeDiscardOntologyOverlay({ ...scope(), term_id: term.id });
                                    setDrafts(prev => {
                                        const next = { ...prev };
                                        delete next[term.id];
                                        return next;
                                    });
                                })}>丢弃本地修改</button>
                            ) : null}
                        </div>
                    </div>
                ))}
            </div>
            <div>
                <div className="knowledge-muted-line">连接</div>
                {joins.length === 0 ? <div className="knowledge-muted-line">还没有连接。</div> : joins.map(join => (
                    <div key={join.id} className="knowledge-inline-actions">
                        <span>{join.left_dataset_id} → {join.right_dataset_id} · {statusLabel(join.status)}{joinIssueLabel(join)}</span>
                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('reject-join', () => KnowledgeRejectOntologyJoin({ ...scope(), join_id: join.id }))}>拒绝连接</button>
                    </div>
                ))}
            </div>
            <div>
                <div className="knowledge-muted-line">指标</div>
                {metrics.length === 0 ? <div className="knowledge-muted-line">还没有指标。</div> : metrics.map(metric => (
                    <div key={metric.id} className="knowledge-inline-actions">
                        <span>{metric.name} · {statusLabel(metric.status)}{metric.broken ? ' · 断裂' : ''}</span>
                        {metric.status !== 'confirmed' ? (
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={() => void run('confirm-metric', () => KnowledgeConfirmOntologyMetric({ ...scope(), metric_id: metric.id }))}>确认指标</button>
                        ) : null}
                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('reject-metric', () => KnowledgeRejectOntologyMetric({ ...scope(), metric_id: metric.id }))}>拒绝指标</button>
                    </div>
                ))}
            </div>
            <div className="knowledge-inline-actions">
                <input className="knowledge-input" aria-label="用这句话试" value={question} placeholder="例如：金额多少" onChange={event => setQuestion(event.target.value)} />
                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy || !question.trim()} onClick={() => void run('try', async () => {
                    const result = await KnowledgeOntologyTry({ ...scope(), question: question.trim() }) as TryResult;
                    setTrial(result);
                })}>用这句话试</button>
                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void run('recompile', () => KnowledgeRecompileOntology(scope()))}>重新编译</button>
            </div>
            {trial ? (
                <div data-testid="data-ontology-try">
                    <div>覆盖 {trial.coverage?.code || ''}{trial.coverage?.covered ? ' · 已覆盖' : ' · 未覆盖'}</div>
                    {trial.answer ? (
                        <>
                            <div>数值 {trial.answer.value ?? ''}</div>
                            {trial.answer.sql ? <pre>{trial.answer.sql}</pre> : null}
                            {(trial.answer.citations || []).map(citation => (
                                <div key={`${citation.dataset_id}-${citation.sheet_name}`}>
                                    {citation.source_title || ''} {citation.sheet_name || ''} {citation.dataset_id || ''}
                                </div>
                            ))}
                        </>
                    ) : null}
                </div>
            ) : null}
        </section>
    );
}
