import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { KnowledgeDataOntologyPanel } from '../KnowledgeDataOntologyPanel';
import {
    KnowledgeConfirmOntologyMetric,
    KnowledgeConfirmOntologyTerm,
    KnowledgeListDatasets,
    KnowledgeListOntology,
    KnowledgeOntologyTry,
    KnowledgeRejectOntologyMetric,
    KnowledgeDiscardOntologyOverlay,
    KnowledgeRejectOntologyTerm,
    KnowledgeUpdateOntologyTerm,
} from '../../../../wailsjs/go/main/App';

vi.mock('../../../../wailsjs/go/main/App', () => ({
    KnowledgeListDatasets: vi.fn(),
    KnowledgeListOntology: vi.fn(),
    KnowledgeOntologyTry: vi.fn(),
    KnowledgeUpdateOntologyTerm: vi.fn(async () => undefined),
    KnowledgeConfirmOntologyTerm: vi.fn(async () => undefined),
    KnowledgeRejectOntologyTerm: vi.fn(async () => undefined),
    KnowledgeDiscardOntologyOverlay: vi.fn(async () => undefined),
    KnowledgeConfirmOntologyMetric: vi.fn(async () => undefined),
    KnowledgeRejectOntologyMetric: vi.fn(async () => undefined),
    KnowledgeRejectOntologyJoin: vi.fn(async () => undefined),
    KnowledgeRecompileOntology: vi.fn(async () => undefined),
}));

const catalog = {
    metricStatus: 'suggested',
    termStatus: 'suggested',
    description: '金额合计',
};

function datasets() {
    return [{
        id: 'ktbl1',
        source_id: 'ksrc1',
        sheet_name: 'Sheet1',
        row_count: 2,
        ontology_state: catalog.metricStatus === 'confirmed' ? 'confirmed' : 'draft_ready',
        active_columns: 1,
        disabled_columns: 1,
        broken_bindings: 1,
        compile_status: 'draft_failed',
        compile_error: 'join_probe_not_attempted',
    }];
}

function ontology() {
    return {
        terms: [{
            id: 'kont1',
            name: '销售额',
            description: catalog.description,
            status: catalog.termStatus,
            synonyms: ['营收'],
            bindings: [{ column_id: 'kcol1', sheet_name: 'Sheet1', column_name: '金额', broken: true }],
        }],
        joins: [{
            id: 'konj1',
            status: 'confirmed',
            broken: true,
            left_dataset_id: 'ktbl1',
            right_dataset_id: 'ktbl2',
        }, {
            id: 'konj_probe',
            status: 'confirmed',
            broken: true,
            broken_reason: 'probe_zero',
            left_dataset_id: 'ktbl3',
            right_dataset_id: 'ktbl4',
        }],
        metrics: [{
            id: 'konm1',
            name: '销售额',
            status: catalog.metricStatus,
            dataset_id: 'ktbl1',
            broken: false,
        }],
    };
}

describe('KnowledgeDataOntologyPanel', () => {
    beforeEach(() => {
        catalog.metricStatus = 'suggested';
        catalog.termStatus = 'suggested';
        catalog.description = '金额合计';
        vi.mocked(KnowledgeListDatasets).mockImplementation(async () => datasets() as any);
        vi.mocked(KnowledgeListOntology).mockImplementation(async () => ontology() as any);
        vi.mocked(KnowledgeConfirmOntologyMetric).mockImplementation(async () => {
            catalog.metricStatus = 'confirmed';
        });
        vi.mocked(KnowledgeConfirmOntologyTerm).mockImplementation(async () => {
            catalog.termStatus = 'confirmed';
        });
        vi.mocked(KnowledgeUpdateOntologyTerm).mockImplementation(async (req: any) => {
            catalog.description = req.description;
        });
        vi.mocked(KnowledgeRejectOntologyMetric).mockImplementation(async () => {
            catalog.metricStatus = 'suggested';
        });
        vi.mocked(KnowledgeOntologyTry).mockResolvedValue({
            coverage: { covered: true, code: 'ok', kind: 'measure' },
            answer: {
                value: 20,
                sql: 'SELECT SUM(c.number_value) FROM kb_cells c WHERE c.table_id = ? AND c.column_id = ?',
                citations: [{ source_title: 'amount.csv', sheet_name: 'Sheet1', dataset_id: 'ktbl1' }],
            },
        } as any);
    });

    it('confirms a metric and shows the aggregate when the sentence is covered', async () => {
        render(<KnowledgeDataOntologyPanel sourceId="ksrc1" tableId="ktbl1" />);

        expect(await screen.findByText(/行数 2/)).toBeTruthy();
        expect(screen.getByText(/活动列 1/)).toBeTruthy();
        expect(screen.getByText(/停用列 1/)).toBeTruthy();
        expect(screen.getByText(/断裂绑定 1/)).toBeTruthy();
        expect(screen.getByText(/最近编译 draft_failed join_probe_not_attempted/)).toBeTruthy();
        expect(screen.getAllByText(/断裂/).length).toBeGreaterThan(1);
        expect(screen.getByText(/ktbl1 → ktbl2 · 已确认 · 断裂/)).toBeTruthy();
        expect(screen.getByText(/ktbl3 → ktbl4 · 已确认 · 数据校验失败/)).toBeTruthy();
        expect(screen.getByRole('button', { name: '确认指标' })).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: '确认指标' }));

        await waitFor(() => expect(KnowledgeConfirmOntologyMetric).toHaveBeenCalledWith(expect.objectContaining({
            source_id: 'ksrc1',
            dataset_id: 'ktbl1',
            metric_id: 'konm1',
        })));
        await waitFor(() => expect(screen.queryByRole('button', { name: '确认指标' })).toBeNull());
        expect(screen.getAllByText(/已确认/).length).toBeGreaterThan(0);

        fireEvent.change(screen.getByLabelText('用这句话试'), { target: { value: '销售额多少' } });
        fireEvent.click(screen.getByRole('button', { name: '用这句话试' }));

        await waitFor(() => expect(KnowledgeOntologyTry).toHaveBeenCalledWith(expect.objectContaining({
            source_id: 'ksrc1',
            dataset_id: 'ktbl1',
            question: '销售额多少',
        })));
        expect(await screen.findByText(/SUM\(c\.number_value\)/)).toBeTruthy();
        expect(screen.getByText(/数值 20/)).toBeTruthy();
        expect(screen.getByText(/amount.csv/)).toBeTruthy();
        expect(screen.getByText(/已覆盖/)).toBeTruthy();
    });

    it('saves an edited description and can reject the term', async () => {
        render(<KnowledgeDataOntologyPanel sourceId="ksrc1" tableId="ktbl1" />);
        const input = await screen.findByLabelText('销售额说明');
        fireEvent.change(input, { target: { value: '人改的说明' } });
        fireEvent.click(screen.getByRole('button', { name: '保存说明' }));

        await waitFor(() => expect(KnowledgeUpdateOntologyTerm).toHaveBeenCalledWith(expect.objectContaining({
            term_id: 'kont1',
            description: '人改的说明',
            synonyms: ['营收'],
        })));

        fireEvent.click(screen.getByRole('button', { name: '拒绝术语' }));
        await waitFor(() => expect(KnowledgeRejectOntologyTerm).toHaveBeenCalledWith(expect.objectContaining({ term_id: 'kont1' })));
        expect(KnowledgeRejectOntologyMetric).not.toHaveBeenCalled();
        expect(KnowledgeConfirmOntologyTerm).not.toHaveBeenCalled();
    });

    it('labels a subscriber overlay and can discard it', async () => {
        vi.mocked(KnowledgeListOntology).mockImplementation(async () => ({
            ...ontology(),
            terms: [{
                ...ontology().terms[0],
                origin: 'synced',
                local_overlay: true,
                description: '金额合计',
                overlay_description: '人改的说明',
            }],
        }) as any);
        render(<KnowledgeDataOntologyPanel sourceId="ksrc1" tableId="ktbl1" />);

        expect(await screen.findByText(/本地未发布修改/)).toBeTruthy();
        expect(screen.getByLabelText('销售额说明')).toBeTruthy();
        expect((screen.getByLabelText('销售额说明') as HTMLInputElement).value).toBe('人改的说明');

        fireEvent.click(screen.getByRole('button', { name: '丢弃本地修改' }));
        await waitFor(() => expect(KnowledgeDiscardOntologyOverlay).toHaveBeenCalledWith(expect.objectContaining({
            source_id: 'ksrc1',
            dataset_id: 'ktbl1',
            term_id: 'kont1',
        })));
    });
});
