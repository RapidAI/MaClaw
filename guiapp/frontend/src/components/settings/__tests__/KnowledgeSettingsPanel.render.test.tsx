import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { KnowledgeSettingsPanel } from '../KnowledgeSettingsPanel';
import {
    KnowledgeCapabilities,
    KnowledgeExportSnapshotWithOptions,
    KnowledgeBrowseAddFolderWatch,
    KnowledgeHealth,
    KnowledgeListFolderWatches,
    KnowledgeListImportBatches,
    KnowledgeRemoveFolderWatch,
    KnowledgeListSources,
    KnowledgeListCollections,
    KnowledgeListCollectionMembers,
    KnowledgeSaveText,
    KnowledgeShareToHub,
    KnowledgeSearchStructured,
    KnowledgeSearch,
    KnowledgeSearchFacets,
    KnowledgeDeleteFragment,
    KnowledgeGetImageAssetPaths,
    KnowledgeOpenImageAsset,
    KnowledgeSyncStatus,
    KnowledgeSyncUpload,
    KnowledgeSyncVerifyPassword,
    KnowledgeStructuredCatalog,
    EnterpriseKnowledgeListLibraries,
    EnterprisePurgeRevokedLibrary,
	EnterpriseSyncNow,
    EnterpriseSyncStatus,
    GetHubLLMServiceStatus,
    LoadConfig,
    OpenSystemUrl,
    SelectKnowledgeSnapshotExportPath,
} from '../../../../wailsjs/go/main/App';

vi.mock('../../../../wailsjs/runtime', () => ({
    EventsOn: vi.fn(() => vi.fn()),
    EventsOff: vi.fn(),
}));

vi.mock('../../../../wailsjs/go/main/App', () => {
    const arrayResult = vi.fn(async () => []);
    const objectResult = vi.fn(async () => ({}));
    const sourceResult = vi.fn(async () => ({ id: 'ksrc_test', title: 'Test source' }));
    const names = [
        'LoadConfig',
        'PatchConfigFields',
        'KnowledgeCapabilities',
        'KnowledgeBackfillSourceAutoLabels',
        'KnowledgeBrowseAddFolderWatch',
        'KnowledgeDeleteSource',
        'KnowledgeDeleteFragment',
        'KnowledgeDiscoverURLs',
        'KnowledgeDoctor',
        'KnowledgeContextPack',
        'KnowledgeDisableSensitiveSources',
        'KnowledgeDisableSource',
        'KnowledgeDisableSources',
        'KnowledgeDisableSourcesByFilter',
        'KnowledgeEnableSource',
        'KnowledgeEnableSourcesByFilter',
        'KnowledgeEntityProfile',
        'KnowledgeExecuteSourceQualityMaintenancePlan',
        'KnowledgeExplain',
        'KnowledgeFactGraph',
        'KnowledgeFactIndex',
        'KnowledgeGetImageAssetPaths',
        'KnowledgeGetImagePreview',
        'KnowledgeExportSnapshotWithOptions',
        'KnowledgeHealth',
        'KnowledgeImportDirectory',
        'KnowledgeImportFiles',
        'KnowledgeImportSnapshot',
        'SelectKnowledgeSnapshotFile',
        'SelectKnowledgeSnapshotExportPath',
        'OpenSystemUrl',
        'KnowledgeShareToHub',
        'KnowledgeListMyHubShares',
        'KnowledgeDeleteHubShare',
        'KnowledgeUpdateHubShare',
        'KnowledgeImportHubShare',
        'KnowledgeImportJobStatus',
        'KnowledgeListURLDomainPolicies',
        'KnowledgeListImportBatches',
        'KnowledgeListImportItems',
        'KnowledgePreviewNodesBySource',
        'KnowledgeListSourceLinks',
        'KnowledgeListSourceLabels',
        'KnowledgeListSourceLinkEvents',
        'KnowledgeListSourceVersions',
        'KnowledgeListCardsBySource',
        'KnowledgeListDuplicateCards',
        'KnowledgeListFactsBySource',
        'KnowledgeListFolderWatches',
        'KnowledgeListSuppressedCards',
        'KnowledgeListSources',
        'KnowledgeLinkSources',
        'KnowledgeMaintain',
        'KnowledgeOpenImageAsset',
        'KnowledgePreviewSourceRefresh',
        'KnowledgePreviewSourcesRefreshByFilter',
        'KnowledgePreviewSourceTopicLinks',
        'KnowledgeRefreshChangedSources',
        'KnowledgeRefreshChangedSourcesByFilter',
        'KnowledgeRefreshSourceTopicLinks',
        'KnowledgeRefreshSourceTopicLinksByFilter',
        'KnowledgeRebuildSourceDerived',
        'KnowledgeRebuildSourcesDerived',
        'KnowledgeRebuildSourcesDerivedByFilter',
        'KnowledgeRefreshSource',
        'KnowledgeRefreshSources',
        'KnowledgeRefreshSourcesByFilter',
        'KnowledgeRetryImportBatch',
        'KnowledgeRemoveFolderWatch',
        'KnowledgeRestoreSuppressedCards',
        'KnowledgeSaveURL',
        'KnowledgeSaveURLs',
        'KnowledgeScanSensitiveContent',
        'KnowledgeScanDirectory',
        'KnowledgeScanFiles',
        'KnowledgeSearchImages',
        'KnowledgeSearch',
        'KnowledgeSearchStructured',
        'KnowledgeStructuredCatalog',
        'KnowledgeListDatasets',
        'KnowledgeListOntology',
        'KnowledgeOntologyTry',
        'KnowledgeUpdateOntologyTerm',
        'KnowledgeConfirmOntologyTerm',
        'KnowledgeRejectOntologyTerm',
        'KnowledgeDiscardOntologyOverlay',
        'KnowledgeConfirmOntologyMetric',
        'KnowledgeRejectOntologyMetric',
        'KnowledgeRejectOntologyJoin',
        'KnowledgeRecompileOntology',
        'KnowledgeSearchFacets',
        'KnowledgeSourceGraph',
        'KnowledgeSourceNeighborhood',
        'KnowledgeSourcePath',
        'KnowledgeSourceDigest',
        'KnowledgeSourceTimeline',
        'KnowledgeTopicRelevance',
        'KnowledgeQualityMaintenancePolicies',
        'KnowledgeSourceQualityMaintenancePlan',
        'KnowledgeSourceQualityReport',
        'KnowledgeStartImportDirectory',
        'KnowledgeSuggest',
        'KnowledgeSuppressDuplicateCards',
        'KnowledgeUnlinkSources',
        'KnowledgeUpdateURLDomainPolicies',
        'KnowledgeUpdateSourceMetadata',
        'KnowledgeUpdateSourceLabels',
        'KnowledgeDeepCrawl',
        'KnowledgeDeepCrawlPreview',
        'KnowledgeDeepCrawlCancel',
        'KnowledgeSyncDelete',
        'KnowledgeSyncDownload',
        'KnowledgeSyncStatus',
        'KnowledgeSyncUpload',
        'KnowledgeSyncVerifyPassword',
        'EnterpriseKnowledgeListLibraries',
        'EnterpriseKnowledgeSetLibraryUserSync',
        'EnterprisePurgeRevokedLibrary',
        'EnterpriseSetSyncPaused',
        'EnterpriseSyncNow',
        'GetHubLLMServiceStatus',
        'SelectKnowledgeDirectory',
        'SelectKnowledgeFiles',
        'OpenFileOrShowInFolder',
        'OpenSystemUrl',
    ];
    const exports = Object.fromEntries(names.map(name => [name, objectResult]));
    return {
        ...exports,
        KnowledgeCapabilities: vi.fn(async () => ({
            distill_modes: ['rules_only'],
            coverage_filters: ['missing_cards', 'has_links'],
            formats: [{ kind: 'markdown', extensions: ['.md'] }],
        })),
        KnowledgeHealth: vi.fn(async () => ({ status: 'ok', score: 100, quality_avg_score: 100, maintenance_actions: [] })),
        LoadConfig: vi.fn(async () => ({})),
        PatchConfigFields: vi.fn(async (patch: Record<string, unknown>) => patch || {}),
        KnowledgeListSources: arrayResult,
        KnowledgeListCollections: vi.fn(async () => []),
        KnowledgeCreateCollection: vi.fn(async () => ({})),
        KnowledgeListCollectionMembers: vi.fn(async () => []),
        KnowledgeAddCollectionMember: vi.fn(async () => undefined),
        KnowledgeRemoveCollectionMember: vi.fn(async () => undefined),
        KnowledgeListUnassignedSources: vi.fn(async () => []),
        KnowledgeListSourceCollectionRefs: vi.fn(async () => []),
        KnowledgeListFolderWatches: vi.fn(async () => []),
        KnowledgeBrowseAddFolderWatch: vi.fn(async () => ({})),
        KnowledgeRemoveFolderWatch: vi.fn(async () => undefined),
        KnowledgeSearch: arrayResult,
        KnowledgeSearchImages: arrayResult,
        KnowledgeSearchStructured: arrayResult,
        KnowledgeStructuredCatalog: vi.fn(async () => ({
            count: 1,
            tables: [{
                sheet_name: 'Sheet1',
                columns: [{ column_name: 'Department', value_type: 'string' }],
            }],
        })),
        KnowledgeSearchFacets: objectResult,
        KnowledgeSourceQualityReport: objectResult,
        KnowledgeSourceQualityMaintenancePlan: objectResult,
        KnowledgeSaveText: sourceResult,
        KnowledgeSaveURL: sourceResult,
        KnowledgeSaveURLs: objectResult,
        KnowledgeShareToHub: vi.fn(async () => ({
            knowledge_id: 'kn_ui',
            share_url: 'https://hub.example/hub/knowledge/shares/kn_ui',
            agent_import: 'https://hub.example/api/knowledge/shares/kn_ui?intent=import',
            source_count: 2,
            content_sources: 1,
            warnings: ['source ksrc_big content truncated: package content byte limit reached'],
            expires_at: '2026-07-03T00:00:00Z',
            source_summary: {
                content_sources: 1,
                warnings: ['source ksrc_big content truncated: package content byte limit reached'],
            },
        })),
        KnowledgeListMyHubShares: vi.fn(async () => ({
            items: [{
                knowledge_id: 'kn_mine',
                title: 'Team notes',
                description: 'Shared notes for the team',
                visibility_scope: 'hub',
                status: 'active',
                share_url: 'https://hub.example/hub/knowledge/shares/kn_mine',
                source_count: 2,
                import_count: 1,
                updated_at: '2026-07-01T00:00:00Z',
            }],
            total: 1,
            hub_url: 'https://hub.example',
        })),
        KnowledgeDeleteHubShare: vi.fn(async () => undefined),
        KnowledgeDeleteFragment: vi.fn(async () => undefined),
        KnowledgeUpdateHubShare: vi.fn(async (req: any) => ({
            knowledge_id: req?.knowledge_id || 'kn_mine',
            title: req?.title || 'Team notes',
            description: req?.description || 'updated',
            visibility_scope: req?.visibility_scope || 'hub',
            share_url: 'https://hub.example/hub/knowledge/shares/kn_mine',
            status: 'active',
        })),
        KnowledgeSyncStatus: vi.fn(async () => ({
            service_status: 'official_active',
            has_package: false,
            limit_bytes: 524288000,
            message: 'maclaw official service is active',
        })),
        EnterpriseKnowledgeListLibraries: vi.fn(async () => [{
            library_id: 'lib_policies', name: 'Policies', last_rev: 7,
            access_state: 'active', user_sync_enabled: true, hub_sync_enabled: true,
        }]),
        EnterpriseSyncStatus: vi.fn(async () => ({
            paused: false, last_outcome: 'skipped_no_credentials', library_count: 1,
        })),
        GetHubLLMServiceStatus: vi.fn(async () => ({
            active: true,
            active_grants: [{ status: 'active', expires_at: '2099-01-01T00:00:00Z' }],
        })),
        OpenSystemUrl: vi.fn(async () => undefined),
        OpenFileOrShowInFolder: vi.fn(async () => undefined),
        KnowledgeExportSnapshotWithOptions: vi.fn(async () => ({})),
        SelectKnowledgeFiles: vi.fn(async () => []),
        SelectKnowledgeDirectory: vi.fn(async () => ''),
        SelectKnowledgeSnapshotExportPath: vi.fn(async () => ''),
        SelectKnowledgeSnapshotFile: vi.fn(async () => ''),
    };
});

afterEach(() => {
    cleanup();
    vi.clearAllMocks();
});

describe('KnowledgeSettingsPanel component', () => {
    it('renders the restored operational panel instead of the old placeholder', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);

        // The top header owns the page name (MaClaw 知识库) — the panel must
        // not repeat it as a heading; the subtitle carries the description.
        expect(screen.queryByRole('heading', { name: 'Knowledge Base' })).toBeNull();
        expect(screen.getByText('Ingest, search, inspect, and maintain local knowledge sources.')).toBeTruthy();
        expect(screen.queryByText(/available after the panel source is restored/i)).toBeNull();
        expect(screen.getByRole('tab', { name: 'Overview' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Ingest' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Search' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Sources' })).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Quality' })).toBeTruthy();
        const tabNames = screen.getAllByRole('tab').map(tab => tab.textContent);
        expect(tabNames.indexOf('Watch')).toBe(tabNames.indexOf('Quality') - 1);

        await waitFor(() => expect(KnowledgeHealth).toHaveBeenCalled());
        expect(KnowledgeCapabilities).toHaveBeenCalled();
    });

    it('renders grouped vertical navigation with a roving tabindex and arrow-key switching', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);
        await waitFor(() => expect(KnowledgeHealth).toHaveBeenCalled());

        const nav = screen.getByRole('tablist', { name: 'Knowledge sections' });
        expect(nav.getAttribute('aria-orientation')).toBe('vertical');
        // Three groups hold all ten sections; the flat tab list keeps the
        // group order (core → exchange → maintenance).
        expect(screen.getByText('Knowledge Base')).toBeTruthy();
        expect(screen.getByText('Share & Sync')).toBeTruthy();
        expect(screen.getByText('Automation & Quality')).toBeTruthy();
        expect(screen.getAllByRole('tab')).toHaveLength(10);

        // Roving tabindex: exactly the active tab sits in the Tab order.
        const activeTabs = () => screen.getAllByRole('tab')
            .filter(tab => tab.getAttribute('tabindex') === '0')
            .map(tab => tab.textContent);
        expect(activeTabs()).toEqual(['Overview']);

        fireEvent.keyDown(nav, { key: 'ArrowDown' });
        expect(activeTabs()).toEqual(['Search']);
        // The keyboard switch must NOT trigger the search input's autoFocus —
        // focus stays on the tab so arrows keep cycling the tablist.
        expect(document.activeElement?.id).toBe('knowledge-tab-search');
        // The section header follows the active tab, not the clicked group.
        expect(screen.getByText('Semantic search and structured table filtering')).toBeTruthy();

        fireEvent.keyDown(nav, { key: 'End' });
        expect(activeTabs()).toEqual(['Quality']);
        fireEvent.keyDown(nav, { key: 'Home' });
        expect(activeTabs()).toEqual(['Overview']);

        // A pointer switch keeps the click-to-type flow: focus moves into
        // the freshly mounted search hero input.
        fireEvent.pointerDown(screen.getByRole('tab', { name: 'Ingest' }));
        fireEvent.click(screen.getByRole('tab', { name: 'Ingest' }));
        expect(activeTabs()).toEqual(['Ingest']);
        fireEvent.pointerDown(screen.getByRole('tab', { name: 'Search' }));
        fireEvent.click(screen.getByRole('tab', { name: 'Search' }));
        expect(activeTabs()).toEqual(['Search']);
        expect(document.activeElement?.className).toContain('knowledge-search-input--hero');
    });

    it('submits source filters on Enter while ignoring IME composition', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sources' }));
        await waitFor(() => expect(KnowledgeListSources).toHaveBeenCalled());

        const callsBefore = vi.mocked(KnowledgeListSources).mock.calls.length;
        const input = screen.getByPlaceholderText('Query');
        fireEvent.change(input, { target: { value: 'invoice' } });

        fireEvent.keyDown(input, { key: 'Enter', isComposing: true });
        expect(vi.mocked(KnowledgeListSources).mock.calls.length).toBe(callsBefore);

        fireEvent.keyDown(input, { key: 'Enter' });
        await waitFor(() => expect(KnowledgeListSources).toHaveBeenCalledWith(expect.objectContaining({ query: 'invoice' })));
    });

    it('marks the quality section with an attention dot when maintenance actions are pending', async () => {
        vi.mocked(KnowledgeHealth).mockImplementation(async () => ({
            status: 'warning',
            score: 72,
            quality_avg_score: 70,
            maintenance_actions: [{ kind: 'rebuild_index', count: 3 }],
        }));
        render(<KnowledgeSettingsPanel lang="en" />);

        await waitFor(() => expect(KnowledgeHealth).toHaveBeenCalled());
        // Header pill carries the health tone; the quality nav item gains the dot.
        expect(document.querySelector('.knowledge-header-status[data-tone="warning"]')).toBeTruthy();
        const qualityTab = screen.getByRole('tab', { name: 'Quality' });
        expect(qualityTab.querySelector('.knowledge-nav-item__dot')).toBeTruthy();
        // A quiet section carries no dot.
        expect(screen.getByRole('tab', { name: 'Sync' }).querySelector('.knowledge-nav-item__dot')).toBeNull();
    });

    it('adds and removes a watched folder before the quality tab', async () => {
        const watches: Array<Record<string, unknown>> = [];
        vi.mocked(KnowledgeListFolderWatches).mockImplementation(async () => watches.slice());
        vi.mocked(KnowledgeBrowseAddFolderWatch).mockImplementation(async () => {
            const added = { id: 'kfw_notes', path: 'D:\\Notes', status: 'watching', imported_files: 1, skipped_files: 0, failed_files: 0, last_import_at: '2026-10-22T00:00:00Z', last_error: 'stopped watching new directories after 2000' };
            watches.splice(0, watches.length, added);
            return added;
        });
        vi.mocked(KnowledgeRemoveFolderWatch).mockImplementation(async () => {
            watches.splice(0, watches.length);
        });

        try {
            render(<KnowledgeSettingsPanel lang="zh-Hans" />);
            const tabs = screen.getAllByRole('tab').map(tab => tab.textContent);
            expect(tabs.indexOf('监控')).toBe(tabs.indexOf('质量') - 1);

            fireEvent.click(screen.getByRole('tab', { name: '监控' }));
            expect(await screen.findByText('还没有监控文件夹。')).toBeTruthy();
            expect(screen.getByText(/从列表移除文件夹只会停止监控/)).toBeTruthy();

            fireEvent.click(screen.getByRole('button', { name: '添加文件夹' }));
            expect(await screen.findByText('D:\\Notes')).toBeTruthy();
            expect(screen.getByText(/已停止监控新的子目录（上限 2000）/)).toBeTruthy();
            expect(KnowledgeBrowseAddFolderWatch).toHaveBeenCalled();

            fireEvent.click(screen.getByRole('button', { name: '移除监控 D:\\Notes' }));
            expect(await screen.findByText('还没有监控文件夹。')).toBeTruthy();
            expect(KnowledgeRemoveFolderWatch).toHaveBeenCalledWith('kfw_notes');
        } finally {
            vi.mocked(KnowledgeListFolderWatches).mockResolvedValue([]);
            vi.mocked(KnowledgeBrowseAddFolderWatch).mockResolvedValue({});
            vi.mocked(KnowledgeRemoveFolderWatch).mockResolvedValue(undefined);
        }
    });

    it('shows a progress bar and the current file while a watched folder is importing', async () => {
        vi.mocked(KnowledgeListFolderWatches).mockResolvedValue([
            {
                id: 'kfw_doc',
                path: 'E:\\workprj\\mousika\\doc',
                status: 'importing',
                total_files: 10,
                processed_files: 4,
                current_file: 'notes/chapter.docx',
                current_step: 'parsing',
                step_progress: 40,
                imported_files: 3,
                skipped_files: 1,
                failed_files: 0,
            },
            {
                id: 'kfw_scan',
                path: 'E:\\workprj\\mousika\\scan',
                status: 'importing',
                total_files: 0,
                processed_files: 6,
                current_file: 'nested/readme.md',
                current_step: 'scanning',
            },
            {
                id: 'kfw_hash',
                path: 'E:\\workprj\\mousika\\hash',
                status: 'importing',
                total_files: 8,
                processed_files: 3,
                current_file: 'hash.md',
                current_step: 'hashing',
            },
            {
                id: 'kfw_link',
                path: 'E:\\workprj\\mousika\\link',
                status: 'importing',
                total_files: 8,
                processed_files: 8,
                current_step: 'linking',
            },
        ] as never);

        try {
            render(<KnowledgeSettingsPanel lang="zh-Hans" />);
            fireEvent.click(screen.getByRole('tab', { name: '监控' }));

            const fileBar = await screen.findByRole('progressbar', { name: '解析文档... chapter.docx' });
            expect(fileBar.getAttribute('aria-valuenow')).toBe('44');
            expect(fileBar.getAttribute('aria-valuemin')).toBe('0');
            expect(fileBar.getAttribute('aria-valuemax')).toBe('100');
            expect(screen.getByText('44% · 4/10')).toBeTruthy();
            const names = screen.getAllByTestId('knowledge-watch-current-file').map(node => node.textContent);
            expect(names).toEqual(['chapter.docx', 'readme.md', 'hash.md']);
            expect(screen.getByText('解析文档...')).toBeTruthy();

            const scanBar = screen.getByRole('progressbar', { name: '正在扫描... readme.md' });
            expect(scanBar.getAttribute('aria-valuenow')).toBeNull();
            expect(scanBar.getAttribute('aria-valuetext')).toBe('正在扫描...');
            expect(screen.getByText('已发现 6')).toBeTruthy();
            expect(screen.getByText('正在扫描...')).toBeTruthy();

            const hashBar = screen.getByRole('progressbar', { name: '正在校验... hash.md' });
            expect(hashBar.getAttribute('aria-valuenow')).toBeNull();
            expect(screen.getByText('3/8')).toBeTruthy();

            const linkBar = screen.getByRole('progressbar', { name: '关联主题...' });
            expect(linkBar.getAttribute('aria-valuenow')).toBeNull();
            expect(screen.getByText('8/8')).toBeTruthy();
            expect(screen.getByText('关联主题...')).toBeTruthy();
        } finally {
            vi.mocked(KnowledgeListFolderWatches).mockResolvedValue([]);
        }
    });

    it('labels the GUI entry as Enterprise digital assets and explains a skipped sync', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));

        expect(await screen.findByRole('heading', { name: 'Enterprise digital assets' })).toBeTruthy();
        expect(await screen.findByText('Skipped: credentials missing')).toBeTruthy();
        expect(screen.getByText('Hub credentials required')).toBeTruthy();
        expect(screen.getByText('Policies')).toBeTruthy();
        await waitFor(() => expect(EnterpriseKnowledgeListLibraries).toHaveBeenCalled());
        expect(EnterpriseSyncStatus).toHaveBeenCalled();
    });

    it('uses the custom confirmation dialog before purging an enterprise cache', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));

        fireEvent.click(await screen.findByRole('button', { name: 'Purge cache' }));

        expect(await screen.findByRole('dialog', { name: 'Purge local cache' })).toBeTruthy();
        expect(screen.getByText(/Permanently delete local cache for "Policies"/)).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));
        expect(EnterprisePurgeRevokedLibrary).not.toHaveBeenCalled();

        fireEvent.click(screen.getByRole('button', { name: 'Purge cache' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }));

        await waitFor(() => expect(EnterprisePurgeRevokedLibrary).toHaveBeenCalledWith('lib_policies'));
    });

    it('submits the enterprise cache purge only once when Confirm is clicked repeatedly', async () => {
        let resolvePurge: (() => void) | undefined;
        vi.mocked(EnterprisePurgeRevokedLibrary).mockImplementationOnce(() => new Promise<void>(resolve => {
            resolvePurge = resolve;
        }));
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Purge cache' }));

        const confirmButton = await screen.findByRole('button', { name: 'Confirm' });
        fireEvent.click(confirmButton);
        fireEvent.click(confirmButton);

        await waitFor(() => expect(EnterprisePurgeRevokedLibrary).toHaveBeenCalledTimes(1));
        expect(confirmButton.getAttribute('aria-busy')).toBe('true');
        expect(confirmButton.hasAttribute('disabled')).toBe(true);
        expect(screen.getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(true);
        resolvePurge?.();

        await waitFor(() => expect(screen.getByText(/No enterprise libraries yet/)).toBeTruthy());
    });

    it('allows a new confirmation after an enterprise cache purge fails', async () => {
        vi.mocked(EnterprisePurgeRevokedLibrary).mockRejectedValueOnce(new Error('Hub unavailable'));
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Purge cache' }));

        fireEvent.click(await screen.findByRole('button', { name: 'Confirm' }));

        await waitFor(() => expect(EnterprisePurgeRevokedLibrary).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Purge local cache' })).toBeNull());
        expect(screen.getByText('Hub unavailable')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: 'Purge cache' }));
        const retryConfirm = await screen.findByRole<HTMLButtonElement>('button', { name: 'Confirm' });
        expect(retryConfirm.hasAttribute('disabled')).toBe(false);
    });

    it('explains when an administrator has disabled tenant digital-asset sync', async () => {
        vi.mocked(EnterpriseSyncStatus).mockResolvedValueOnce({
            paused: false, last_outcome: 'skipped_tenant_sync_disabled', library_count: 1,
        } as any);
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));

        expect(await screen.findByText('Skipped: tenant sync disabled')).toBeTruthy();
        expect(screen.getByText('Tenant sync is disabled')).toBeTruthy();
    });

    it('does not report a disabled tenant sync as a successful manual sync', async () => {
        vi.mocked(EnterpriseSyncNow).mockResolvedValueOnce({
            paused: false, last_outcome: 'skipped_tenant_sync_disabled', library_count: 1,
        } as any);
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Enterprise digital assets' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Sync now' }));

        expect(await screen.findByText('Tenant sync is disabled')).toBeTruthy();
        expect(screen.queryByText('Digital-asset sync finished.')).toBeNull();
    });

    it('keeps document import as a full-width ingest section', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Ingest' }));

        expect(await screen.findByRole('heading', { name: 'Import Documents' })).toBeTruthy();
        expect(screen.getByText('Add local documents')).toBeTruthy();
        expect(screen.getByText('Import files or directories into your knowledge base')).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Import Documents' })).toBeTruthy();
        expect(screen.getByRole('heading', { name: 'Deep Crawl' })).toBeTruthy();
    });

    it('shows export and Hub sharing in a dedicated export tab', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));

        expect(await screen.findByRole('heading', { name: 'Export / Share Knowledge Base' })).toBeTruthy();
        expect(screen.getByText('Choose knowledge items')).toBeTruthy();
        expect(screen.getByText('Choose an action')).toBeTruthy();
        expect(screen.getByLabelText('Knowledge item selection for export and sharing')).toBeTruthy();
        expect(screen.getByRole('button', { name: 'View Shares' })).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Export Full to File' })).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Share Full to Hub' })).toBeTruthy();
        expect(screen.queryByPlaceholderText('Required knowledge description for readers and Hub management')).toBeNull();
        const shareButton = screen.getByRole('button', { name: 'Share Full to Hub' });
        fireEvent.click(shareButton);
        const dialog = await screen.findByRole('dialog', { name: 'Hub share settings' });
        expect(dialog).toBeTruthy();
        expect(document.activeElement).toBe(dialog);
        expect(screen.getByPlaceholderText('Required knowledge description for readers and Hub management')).toBeTruthy();
        expect(screen.getByText('Confirmed data ontology is published with this knowledge share.')).toBeTruthy();
        expect(document.body.style.overflow).toBe('hidden');
        fireEvent.keyDown(window, { key: 'Escape' });
        await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Hub share settings' })).toBeNull());
        expect(document.body.style.overflow).toBe('');
        expect(document.activeElement).toBe(shareButton);
        expect(screen.queryByRole('heading', { name: 'Import Documents' })).toBeNull();
        expect(screen.queryByRole('heading', { name: 'Deep Crawl' })).toBeNull();
    });

    it('says a confirmed data ontology is published with the knowledge share', async () => {
        render(<KnowledgeSettingsPanel lang="zh-Hans" />);

        fireEvent.click(screen.getByRole('tab', { name: '导出' }));
        fireEvent.click(await screen.findByRole('button', { name: '分享整库到 Hub' }));

        expect(await screen.findByText('已确认的数据本体随这份知识一起发布')).toBeTruthy();
    });

    it('opens the Hub shares page with the configured viewer token in the URL hash', async () => {
        vi.mocked(LoadConfig).mockResolvedValueOnce({
            remote_hub_url: 'https://hub.example',
            remote_viewer_token: 'viewer token/with spaces',
        } as any);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));
        fireEvent.click(await screen.findByRole('button', { name: 'View Shares' }));

        await waitFor(() => expect(OpenSystemUrl).toHaveBeenCalledWith(
            'https://hub.example/hub/knowledge/shares/mine#token=viewer%20token%2Fwith%20spaces',
        ));
    });

    it('opens the tenant scoped Hub card store from the sync renewal action', async () => {
        vi.mocked(LoadConfig).mockResolvedValueOnce({
            remote_hub_url: 'https://hub.example/',
            remote_tenant_id: 'tenant acme',
            remote_email: 'dev@example.com',
            remote_viewer_token: 'viewer token',
        } as any);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Renew maclaw official service' }));

        await waitFor(() => expect(OpenSystemUrl).toHaveBeenCalledWith(
            'https://hub.example/card_store?tenant_id=tenant%20acme&account=dev%40example.com&email=dev%40example.com#token=viewer%20token',
        ));
    });

    it('uses local official service status when Hub sync status still reports temporary quota', async () => {
        vi.mocked(KnowledgeSyncStatus).mockResolvedValueOnce({
            service_status: 'normal',
            has_package: false,
            limit_bytes: 104857600,
            message: 'Temporary sync',
        } as any);
        vi.mocked(GetHubLLMServiceStatus).mockResolvedValueOnce({
            active: true,
            active_grants: [{ status: 'active', expires_at: '2099-01-01T00:00:00Z' }],
        } as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));

        expect(await screen.findByText('Official active')).toBeTruthy();
        expect(screen.getByText('500.0 MB')).toBeTruthy();
        expect(screen.getAllByText(/maclaw official service is active/i).length).toBeGreaterThan(0);
        expect(screen.getByRole('button', { name: 'Sync' })).toBeTruthy();
    });

    it('refreshes sync status after configured tenant identity is loaded', async () => {
        vi.mocked(LoadConfig).mockResolvedValueOnce({
            remote_hub_url: 'https://hub.example',
            remote_tenant_id: 'tenant-paid',
            remote_email: 'paid@example.com',
            remote_viewer_token: 'viewer-token',
        } as any);
        vi.mocked(KnowledgeSyncStatus)
            .mockResolvedValueOnce({
                service_status: 'normal',
                has_package: false,
                limit_bytes: 104857600,
                message: 'Temporary sync',
            } as any)
            .mockResolvedValueOnce({
                service_status: 'official_active',
                has_package: false,
                limit_bytes: 524288000,
                message: 'maclaw official service is active',
            } as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));

        await waitFor(() => expect(KnowledgeSyncStatus).toHaveBeenCalledWith(expect.objectContaining({
            tenant_id: 'tenant-paid',
            email: 'paid@example.com',
        })));
        expect(await screen.findByText('Official active')).toBeTruthy();
        expect(screen.getByText('500.0 MB')).toBeTruthy();
    });

    it('does not auto-retry sync status forever when the status request fails', async () => {
        vi.mocked(KnowledgeSyncStatus).mockRejectedValueOnce(new Error('sync status unavailable'));

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));

        expect(await screen.findByText('sync status unavailable')).toBeTruthy();
        await new Promise(resolve => setTimeout(resolve, 100));
        expect(KnowledgeSyncStatus).toHaveBeenCalledTimes(1);
    });

    it('shows completion feedback after first-time sync upload', async () => {
        const showToastMessage = vi.fn();
        vi.mocked(KnowledgeSyncStatus).mockResolvedValueOnce({
            service_status: 'official_active',
            has_package: false,
            limit_bytes: 524288000,
            message: 'maclaw official service is active',
        } as any);
        vi.mocked(KnowledgeSyncUpload).mockResolvedValueOnce({
            service_status: 'official_active',
            has_package: true,
            package_id: 'ksync_new',
            limit_bytes: 524288000,
        } as any);

        render(<KnowledgeSettingsPanel lang="en" showToastMessage={showToastMessage} />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));
        fireEvent.change(await screen.findByLabelText('Sync password'), { target: { value: 'sync-secret' } });
        fireEvent.change(screen.getByLabelText('Confirm sync password'), { target: { value: 'sync-secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Sync' }));

        await waitFor(() => expect(KnowledgeSyncUpload).toHaveBeenCalledTimes(1));
        expect(showToastMessage).toHaveBeenCalledWith('Knowledge sync completed.', 3000);
    });

    it('verifies the sync password before downloading an existing cloud package', async () => {
        vi.mocked(KnowledgeSyncStatus).mockResolvedValue({
            service_status: 'official_active',
            has_package: true,
            package_id: 'ksync_existing',
            limit_bytes: 524288000,
            message: 'maclaw official service is active',
        } as any);
        vi.mocked(KnowledgeSyncVerifyPassword).mockResolvedValueOnce({
            service_status: 'official_active',
            has_package: true,
            package_id: 'ksync_existing',
            limit_bytes: 524288000,
        } as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sync' }));
        fireEvent.change(await screen.findByLabelText('Sync password'), { target: { value: 'sync-secret' } });
        fireEvent.click(screen.getByRole('button', { name: 'Sync' }));

        await waitFor(() => expect(KnowledgeSyncVerifyPassword).toHaveBeenCalled());
        expect(KnowledgeSyncVerifyPassword).toHaveBeenCalledWith(expect.objectContaining({
            password: 'sync-secret',
        }));
    });

    it('does not auto-retry forever when export source loading fails and allows manual recovery', async () => {
        vi.mocked(KnowledgeListSources)
            .mockRejectedValueOnce(new Error('source list unavailable'))
            .mockResolvedValueOnce([{
                id: 'ksrc_recovered',
                kind: 'file',
                relative_path: 'recovered.md',
                status: 'active',
            }] as any);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));

        expect(await screen.findByText('source list unavailable')).toBeTruthy();
        expect(screen.getByText('Source list could not be loaded. Use Refresh List to try again.')).toBeTruthy();
        await waitFor(() => expect(KnowledgeListSources).toHaveBeenCalledTimes(1));
        fireEvent.click(screen.getByRole('button', { name: 'Refresh List' }));
        expect(await screen.findByText('recovered.md')).toBeTruthy();
        expect(KnowledgeListSources).toHaveBeenCalledTimes(2);
    });

    it('exports selected readable knowledge sources instead of manual Source IDs', async () => {
        vi.mocked(KnowledgeListImportBatches).mockResolvedValueOnce([{
            id: 'batch_docs',
            root_path: 'D:\\docs\\contracts',
            status: 'completed',
            total_files: 2,
            imported_files: 2,
        }] as any);
        vi.mocked(KnowledgeListSources).mockResolvedValueOnce([
            {
                id: 'ksrc_file',
                batch_id: 'batch_docs',
                kind: 'file',
                relative_path: 'contracts\\Lease.pdf',
                status: 'active',
                node_count: 4,
            },
            {
                id: 'ksrc_url',
                kind: 'url',
                uri: 'https://example.com/policy',
                title: 'Policy page',
                status: 'active',
                node_count: 2,
            },
        ] as any);
        vi.mocked(SelectKnowledgeSnapshotExportPath).mockResolvedValueOnce('D:\\tmp\\knowledge.jsonl');
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));

        expect(await screen.findByText(/D:\\docs\\contracts/)).toBeTruthy();
        expect(screen.getByText('Ungrouped sources')).toBeTruthy();
        expect(screen.getByText('Lease.pdf')).toBeTruthy();
        expect(screen.getByText('Policy page')).toBeTruthy();
        fireEvent.click(screen.getByLabelText(/Lease.pdf/i));
        fireEvent.click(screen.getByRole('button', { name: 'Export Selected to File' }));

        await waitFor(() => expect(KnowledgeExportSnapshotWithOptions).toHaveBeenCalledWith(expect.objectContaining({
            output_path: 'D:\\tmp\\knowledge.jsonl',
            source_ids: ['ksrc_file'],
            redact_sensitive: true,
            format: 'jsonl',
        })));
        await waitFor(() => expect(SelectKnowledgeSnapshotExportPath).toHaveBeenCalledWith('jsonl'));
    });

    it('loads my Hub shares panel on the export tab', async () => {
        const { KnowledgeListMyHubShares } = await import('../../../../wailsjs/go/main/App');
        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));
        expect(await screen.findByText('My shares')).toBeTruthy();
        expect(await screen.findByText('Team notes')).toBeTruthy();
        expect(screen.getByText(/kn_mine/)).toBeTruthy();
        await waitFor(() => expect(KnowledgeListMyHubShares).toHaveBeenCalled());
    });

    it('edits a Hub share description from the my shares panel', async () => {
        const { KnowledgeUpdateHubShare } = await import('../../../../wailsjs/go/main/App');
        render(<KnowledgeSettingsPanel lang="en" showToastMessage={vi.fn()} />);
        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));
        expect(await screen.findByText('Team notes')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Edit' }));
        expect(await screen.findByText('Edit share')).toBeTruthy();
        const description = screen.getByPlaceholderText(/Required knowledge description/i);
        fireEvent.change(description, { target: { value: 'Updated description for team' } });
        fireEvent.click(screen.getByRole('button', { name: 'Save' }));
        await waitFor(() => expect(KnowledgeUpdateHubShare).toHaveBeenCalledWith(expect.objectContaining({
            knowledge_id: 'kn_mine',
            description: 'Updated description for team',
        })));
        expect(await screen.findByText('Updated description for team')).toBeTruthy();
    });

    it('shows export success card with path and folder action after export', async () => {
        vi.mocked(KnowledgeListSources).mockResolvedValue([{
            id: 'ksrc_file',
            kind: 'file',
            relative_path: 'docs/a.md',
            status: 'active',
            node_count: 1,
        }] as any);
        vi.mocked(SelectKnowledgeSnapshotExportPath).mockImplementation(async () => 'D:\\tmp\\kb.jsonl');
        vi.mocked(KnowledgeExportSnapshotWithOptions).mockImplementation(async () => ({
            output_path: 'D:\\tmp\\kb.jsonl',
            sources: 1,
            nodes: 2,
            cards: 3,
            facts: 0,
            bytes: 2048,
            redact_sensitive: true,
        } as any));
        const { OpenFileOrShowInFolder } = await import('../../../../wailsjs/go/main/App');
        vi.mocked(OpenFileOrShowInFolder).mockImplementation(async () => undefined);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));
        await screen.findByText('a.md');
        fireEvent.click(screen.getByRole('button', { name: 'Export Full to File' }));

        expect(await screen.findByText('Export successful')).toBeTruthy();
        expect(screen.getByTitle('D:\\tmp\\kb.jsonl')).toBeTruthy();
        expect(screen.getByText(/1 sources/)).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Show in folder' }));
        await waitFor(() => expect(OpenFileOrShowInFolder).toHaveBeenCalledWith('D:\\tmp\\kb.jsonl'));
    });

    it('drops stale selected source IDs after refreshing the export source list', async () => {
        vi.mocked(KnowledgeListSources)
            .mockResolvedValueOnce([{
                id: 'ksrc_old',
                kind: 'file',
                relative_path: 'old.md',
                status: 'active',
            }] as any)
            .mockResolvedValueOnce([{
                id: 'ksrc_new',
                kind: 'file',
                relative_path: 'new.md',
                status: 'active',
            }] as any);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));

        expect(await screen.findByText('old.md')).toBeTruthy();
        fireEvent.click(screen.getByLabelText(/old.md/i));
        expect(screen.getByRole('button', { name: 'Export Selected to File' })).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Refresh List' }));

        expect(await screen.findByText('new.md')).toBeTruthy();
        expect(screen.getByRole('button', { name: 'Export Full to File' })).toBeTruthy();
    });

    it('keeps selected disabled source IDs scoped while include-disabled remains off', async () => {
        vi.mocked(KnowledgeListSources).mockResolvedValueOnce([
            {
                id: 'ksrc_active',
                kind: 'file',
                relative_path: 'active.md',
                status: 'active',
                node_count: 1,
            },
            {
                id: 'ksrc_disabled',
                kind: 'file',
                relative_path: 'disabled.md',
                status: 'disabled',
                node_count: 1,
            },
        ] as any);
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));

        expect(await screen.findByText('active.md')).toBeTruthy();
        fireEvent.click(screen.getByLabelText(/active.md/i));
        fireEvent.click(screen.getByLabelText(/disabled.md/i));
        fireEvent.click(screen.getByRole('button', { name: 'Share Selected to Hub' }));
        expect(await screen.findByRole('dialog', { name: 'Hub share settings' })).toBeTruthy();
        expect(screen.getByText(/1 disabled selected source/)).toBeTruthy();
        fireEvent.change(screen.getByPlaceholderText('Required knowledge description for readers and Hub management'), { target: { value: 'Share active only' } });
        fireEvent.click(screen.getByRole('button', { name: 'Publish Selected to Hub' }));

        await waitFor(() => expect(KnowledgeShareToHub).toHaveBeenCalledWith(expect.objectContaining({
            source_ids: ['ksrc_active', 'ksrc_disabled'],
            include_disabled: false,
        })));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Hub share settings' })).toBeNull());
    });


    it('shows Hub share content summary and warnings after sharing', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Export' }));
        fireEvent.click(await screen.findByRole('button', { name: 'Share Full to Hub' }));
        expect(await screen.findByRole('dialog', { name: 'Hub share settings' })).toBeTruthy();
        const description = await screen.findByPlaceholderText('Required knowledge description for readers and Hub management') as HTMLTextAreaElement;
        expect(description.required).toBe(true);
        expect(description.getAttribute('aria-invalid')).toBe('true');
        expect(screen.getByText('Advanced authentication')).toBeTruthy();
        expect(screen.queryByText('Selected items for sharing')).toBeNull();
        expect((screen.getByRole('button', { name: 'Publish Full to Hub' }) as HTMLButtonElement).disabled).toBe(false);
        expect(screen.getByText('Required before Hub sharing; visible to readers and Hub knowledge managers.')).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: 'Publish Full to Hub' }));
        expect((await screen.findByRole('alert')).textContent).toContain('Knowledge description is required before sharing.');
        expect(document.activeElement).toBe(description);
        expect(KnowledgeShareToHub).not.toHaveBeenCalled();
        fireEvent.change(description, { target: { value: 'Portable package' } });
        expect(description.getAttribute('aria-invalid')).toBe('false');
        await waitFor(() => expect(screen.queryByRole('alert')).toBeNull());
        fireEvent.click(screen.getByRole('button', { name: 'Publish Full to Hub' }));

        await waitFor(() => expect(KnowledgeShareToHub).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Hub share settings' })).toBeNull());
        expect(await screen.findByText('Knowledge ID')).toBeTruthy();
        expect(screen.getByText(/1 importable content sources/)).toBeTruthy();
        expect(screen.getByText('Share warnings')).toBeTruthy();
        expect(screen.getAllByText(/content truncated/).length).toBeGreaterThan(0);
    });
    it('sends successful knowledge actions to toast instead of inline success text', async () => {
        const showToastMessage = vi.fn();
        render(<KnowledgeSettingsPanel lang="en" showToastMessage={showToastMessage} />);

        fireEvent.click(screen.getByRole('tab', { name: 'Ingest' }));
        fireEvent.change(await screen.findByPlaceholderText('Paste text or notes'), { target: { value: 'note body' } });
        fireEvent.click(screen.getByRole('button', { name: 'Save Text' }));

        await waitFor(() => expect(KnowledgeSaveText).toHaveBeenCalledTimes(1));
        expect(showToastMessage).toHaveBeenCalledWith('Text saved to knowledge base successfully.', 3000);
        expect(screen.queryByText('Text saved to knowledge base successfully.')).toBeNull();
    });

    it('runs structured table filters through KnowledgeSearchStructured', async () => {
        render(<KnowledgeSettingsPanel lang="en" />);

        fireEvent.click(screen.getByRole('tab', { name: 'Search' }));
        fireEvent.click(await screen.findByRole('radio', { name: 'Table Filters' }));
        await waitFor(() => expect(KnowledgeStructuredCatalog).toHaveBeenCalledTimes(1));
        fireEvent.change(screen.getByPlaceholderText('Column name, e.g. Department'), { target: { value: 'Department' } });
        fireEvent.change(screen.getByPlaceholderText('Text value'), { target: { value: 'Legal' } });
        fireEvent.keyDown(screen.getByPlaceholderText('Text value'), { key: 'Enter' });

        await waitFor(() => expect(KnowledgeSearchStructured).toHaveBeenCalledTimes(1));
        expect(KnowledgeSearchStructured).toHaveBeenCalledWith(expect.objectContaining({
            column_equals: { Department: 'Legal' },
            limit: 20,
            include_disabled: false,
        }));
        expect(screen.getByTestId('knowledge-search-layout').className).toContain('knowledge-search-results-only');
        expect(screen.queryByRole('heading', { name: 'Facets' })).toBeNull();
        expect(screen.queryByRole('heading', { name: 'Last Operation' })).toBeNull();
    });

    it('previews persisted OfficeRead Markdown nodes without reopening a document', async () => {
        const { KnowledgePreviewNodesBySource } = await import('../../../../wailsjs/go/main/App');
        vi.mocked(KnowledgeListSources).mockResolvedValue([{
            id: 'ksrc_office',
            kind: 'doc',
            relative_path: 'contracts\\agreement.doc',
            status: 'active',
            node_count: 1,
        }] as any);
        vi.mocked(KnowledgePreviewNodesBySource).mockResolvedValue([{
            id: 'kdn_office',
            source_id: 'ksrc_office',
            type: 'section',
            title: 'Terms',
            text: 'Structured agreement body',
            extractor: 'officeread_structured_markdown',
        }] as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        await waitFor(() => expect(KnowledgeCapabilities).toHaveBeenCalled());
        fireEvent.click(screen.getByRole('tab', { name: 'Sources' }));
        fireEvent.click(screen.getByRole('button', { name: 'Load Sources' }));
        await waitFor(() => expect(KnowledgeListSources).toHaveBeenCalled());
        expect(await screen.findAllByText(/agreement\.doc/)).toHaveLength(2);

        fireEvent.click(screen.getByRole('button', { name: 'Preview' }));
        await waitFor(() => expect(KnowledgePreviewNodesBySource).toHaveBeenCalledWith('ksrc_office', 100));
        expect(await screen.findByRole('heading', { name: /Document Preview.*agreement\.doc/i })).toBeTruthy();
        expect(screen.getByText(/OfficeRead Markdown/)).toBeTruthy();
        expect(screen.getByText('Structured agreement body')).toBeTruthy();
        expect(screen.getByText(/does not reopen the original file/i)).toBeTruthy();
    });

    it('lists collections on the sources tab', async () => {
        vi.mocked(KnowledgeListCollections).mockResolvedValueOnce([{
            id: 'kcol_notes',
            title: 'Notes',
            kind: 'manual',
            member_count: 1,
        }] as any);
        vi.mocked(KnowledgeListCollectionMembers).mockResolvedValueOnce([{
            collection_id: 'kcol_notes',
            source_id: 'ksrc_note',
            added_by: 'user',
            source: { id: 'ksrc_note', title: 'Filed note' },
        }] as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Sources' }));

        expect(await screen.findByRole('heading', { name: 'Collections' })).toBeTruthy();
        expect(screen.getByTestId('knowledge-collections')).toBeTruthy();
        expect(await screen.findByText('Notes')).toBeTruthy();
        expect(await screen.findByText('Filed note')).toBeTruthy();
    });

    it('does not restore a stale source preview after its filters change', async () => {
        const { KnowledgePreviewNodesBySource } = await import('../../../../wailsjs/go/main/App');
        let resolvePreview: ((nodes: any[]) => void) | undefined;
        vi.mocked(KnowledgeListSources).mockResolvedValue([{
            id: 'ksrc_office',
            kind: 'doc',
            relative_path: 'contracts\\agreement.doc',
            status: 'active',
            node_count: 1,
        }] as any);
        vi.mocked(KnowledgePreviewNodesBySource).mockImplementationOnce(() => new Promise<any[]>(resolve => {
            resolvePreview = resolve;
        }));

        render(<KnowledgeSettingsPanel lang="en" />);
        await waitFor(() => expect(KnowledgeCapabilities).toHaveBeenCalled());
        fireEvent.click(screen.getByRole('tab', { name: 'Sources' }));
        fireEvent.click(screen.getByRole('button', { name: 'Load Sources' }));
        expect(await screen.findAllByText(/agreement\.doc/)).toHaveLength(2);

        fireEvent.click(screen.getByRole('button', { name: 'Preview' }));
        await waitFor(() => expect(KnowledgePreviewNodesBySource).toHaveBeenCalledWith('ksrc_office', 100));
        fireEvent.change(screen.getByPlaceholderText('Query'), { target: { value: 'different source' } });
        await waitFor(() => expect(screen.queryByText('agreement.doc')).toBeNull());

        resolvePreview?.([{
            id: 'kdn_stale',
            type: 'section',
            title: 'Stale Terms',
            text: 'This preview must not reappear.',
            extractor: 'officeread_structured_markdown',
        }]);
        await waitFor(() => expect(screen.queryByTestId('knowledge-source-preview')).toBeNull());
        expect(screen.queryByText('This preview must not reappear.')).toBeNull();
    });

    it('uses the stable image asset ID to render and open a knowledge image result', async () => {
        vi.mocked(KnowledgeSearch).mockResolvedValueOnce([{
            result_type: 'node',
            node_id: 'generated-image-node',
            node_type: 'image',
            node_title: 'Gateway topology',
            source: { id: 'architecture-doc', kind: 'docx', title: 'Architecture document' },
            media: { asset_id: 'architecture-doc_media-image-7' },
        }] as any);
        vi.mocked(KnowledgeGetImageAssetPaths).mockResolvedValue({
            thumb_data_url: 'data:image/jpeg;base64,AA==',
        } as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        fireEvent.click(screen.getByRole('tab', { name: 'Search' }));
        fireEvent.change(await screen.findByPlaceholderText('Search knowledge base...'), { target: { value: 'gateway topology' } });
        fireEvent.click(screen.getByRole('button', { name: 'Search' }));

        const thumb = await screen.findByAltText('Gateway topology');
        expect(KnowledgeGetImageAssetPaths).toHaveBeenCalledWith('architecture-doc_media-image-7');
        fireEvent.click(thumb.closest('button')!);
        const openOriginalBtn = await screen.findByRole('button', { name: 'Open original' });
        fireEvent.click(openOriginalBtn);
        await waitFor(() => expect(KnowledgeOpenImageAsset).toHaveBeenCalledWith('architecture-doc_media-image-7'));
    });

    it('applies a global header knowledge search onto the Search tab', async () => {
        vi.mocked(KnowledgeSearch).mockResolvedValueOnce([{
            result_type: 'node',
            node_id: 'n1',
            node_title: 'Gateway topology',
            snippet: 'edge nodes',
            source: { id: 'architecture-doc', title: 'Architecture document' },
        }] as any);

        render(<KnowledgeSettingsPanel lang="en" />);
        await act(async () => {
            window.dispatchEvent(new CustomEvent('maclaw:knowledge-search', { detail: { query: 'gateway topology', sourceId: 'architecture-doc' } }));
        });

        expect(await screen.findByPlaceholderText('Search knowledge base...')).toBeTruthy();
        expect(screen.getByRole('tab', { name: 'Search' }).getAttribute('aria-selected')).toBe('true');
        await waitFor(() => expect(KnowledgeSearch).toHaveBeenCalledWith(expect.objectContaining({
            query: 'gateway topology',
            source_ids: ['architecture-doc'],
            include_disabled: false,
            limit: 20,
        })));
        expect(vi.mocked(KnowledgeSearch).mock.calls.at(-1)?.[0]).not.toHaveProperty('source_kinds');
        expect(vi.mocked(KnowledgeSearch).mock.calls.at(-1)?.[0]).not.toHaveProperty('result_types');
        expect((screen.getByPlaceholderText('Search knowledge base...') as HTMLInputElement).value).toBe('gateway topology');
        expect(screen.getByTestId('knowledge-search-source-chip').textContent).toContain('architecture-doc');
        expect((screen.getByDisplayValue('All kinds') as HTMLSelectElement).value).toBe('all');
        expect((screen.getByDisplayValue('All types') as HTMLSelectElement).value).toBe('all');
    });

    it('asks to confirm before deleting a search fragment and removes it after confirm', async () => {
        vi.mocked(KnowledgeSearch)
            .mockResolvedValueOnce([{
                result_type: 'card',
                node_id: 'node-card',
                card_id: 'card-patents',
                card_title: '7.1 已授权中国发明专利(Google Patents)',
                snippet: 'Google Patents listed the authorized invention.',
                score: 2.837,
                source: { id: 'src-card', kind: 'markdown', relative_path: 'znsoft_公开信息调研报告.md' },
            }] as any)
            .mockResolvedValueOnce([]);

        render(<KnowledgeSettingsPanel lang="zh-Hans" />);
        await act(async () => {
            window.dispatchEvent(new CustomEvent('maclaw:knowledge-search', { detail: { query: '专利' } }));
        });

        expect(await screen.findByRole('button', { name: '删除片段' })).toBeTruthy();
        expect(screen.getByText(/已授权中国发明/)).toBeTruthy();
        fireEvent.click(screen.getByRole('button', { name: '删除片段' }));
        expect(await screen.findByRole('dialog', { name: '删除片段' })).toBeTruthy();
        expect(screen.getByText('将删除该段内容')).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: '取消' }));
        expect(KnowledgeDeleteFragment).not.toHaveBeenCalled();
        expect(screen.getByRole('button', { name: '删除片段' })).toBeTruthy();

        fireEvent.click(screen.getByRole('button', { name: '删除片段' }));
        fireEvent.click(await screen.findByRole('button', { name: '确认' }));

        await waitFor(() => expect(KnowledgeDeleteFragment).toHaveBeenCalledWith(expect.objectContaining({
            result_type: 'card',
            node_id: 'node-card',
            card_id: 'card-patents',
        })));
        await waitFor(() => expect(vi.mocked(KnowledgeSearch).mock.calls.length).toBeGreaterThanOrEqual(2));
        await waitFor(() => expect(screen.queryByRole('button', { name: '删除片段' })).toBeNull());
        expect(screen.getByText('暂无检索结果。')).toBeTruthy();
    });

    it('keeps search filters labeled and facets grouped beside results', async () => {
        const longSnippet = '国务院关于印发新一代人工智能发展规划的通知 '.repeat(12);
        const searchHit = {
            result_type: 'node',
            node_id: 'n-long',
            node_title: '中国博士后科学基金面上资助申请书-lxs-v2.0-2026.08.13 part 2 part 3',
            snippet: longSnippet,
            score: 2.895,
            source: { id: 'src-docx', kind: 'docx', relative_path: '中国博士后科学基金面上资助申请书-lxs-v2.0-2026.08.13.docx' },
        };
        const facetPayload = {
            count: 20,
            result_types: [{ label: 'node', count: 20 }],
            source_kinds: [{ label: 'docx', count: 11 }, { label: 'markdown', count: 9 }],
            domains: [{ domain: 'local', label: 'local', count: 20 }],
            labels: [{ label: 'kind:docx', count: 11 }, { label: 'scope:personal', count: 11 }],
            sources: [{ label: 'orphan', count: 1 }, { label: '申请书', source_id: 'src-docx', count: 3 }],
        };
        vi.mocked(KnowledgeSearch).mockResolvedValue([searchHit] as any);
        vi.mocked(KnowledgeSearchFacets).mockResolvedValue(facetPayload as any);
        const showToastMessage = vi.fn();

        render(<KnowledgeSettingsPanel lang="zh-Hans" showToastMessage={showToastMessage} />);
        fireEvent.click(screen.getByRole('tab', { name: '检索' }));

        const modeGroup = screen.getByRole('radiogroup', { name: '检索模式' });
        fireEvent.keyDown(modeGroup, { key: 'ArrowRight' });
        expect(screen.getByRole('radio', { name: '表格筛选' }).getAttribute('aria-checked')).toBe('true');
        fireEvent.keyDown(modeGroup, { key: 'ArrowRight' });
        expect(screen.getByRole('radio', { name: '图片检索' }).getAttribute('aria-checked')).toBe('true');
        fireEvent.keyDown(modeGroup, { key: 'ArrowLeft' });
        expect(screen.getByRole('radio', { name: '表格筛选' }).getAttribute('aria-checked')).toBe('true');
        fireEvent.keyDown(modeGroup, { key: 'ArrowLeft' });
        expect(screen.getByRole('radio', { name: '语义检索' }).getAttribute('aria-checked')).toBe('true');

        expect(screen.getByTestId('knowledge-search-layout')).toBeTruthy();
        expect(screen.getByTestId('knowledge-search-filters')).toBeTruthy();
        expect(screen.getByText('结果类型')).toBeTruthy();
        expect(screen.getByText('来源种类')).toBeTruthy();
        expect(screen.getByText('条数')).toBeTruthy();
        expect((screen.getByTestId('knowledge-search-limit') as HTMLInputElement).value).toBe('20');
        expect((screen.getByDisplayValue('全部种类') as HTMLSelectElement).value).toBe('all');
        expect((screen.getByDisplayValue('全部类型') as HTMLSelectElement).querySelector('option[value="table_row"]')).toBeTruthy();

        fireEvent.change(screen.getByPlaceholderText('搜索知识库...'), { target: { value: '新建' } });
        fireEvent.click(screen.getByRole('button', { name: '检索' }));

        const facetGroups = await screen.findByTestId('knowledge-search-facet-groups');
        const searchCallsAfterFirst = vi.mocked(KnowledgeSearch).mock.calls.length;
        fireEvent.keyDown(screen.getByPlaceholderText('搜索知识库...'), { key: 'Enter', isComposing: true });
        expect(vi.mocked(KnowledgeSearch).mock.calls.length).toBe(searchCallsAfterFirst);
        expect(facetGroups.textContent).toContain('结果类型');
        expect(facetGroups.textContent).toMatch(/node\s*20/);
        expect(facetGroups.textContent).toContain('docx');
        expect(facetGroups.textContent).toContain('kind');
        expect(screen.getByRole('button', { name: 'kind:docx 11' })).toBeTruthy();
        expect(facetGroups.textContent).not.toContain('orphan');
        expect(screen.queryByRole('heading', { name: '最近操作' })).toBeNull();
        expect(screen.getAllByText(/中国博士后科学基金面上资助申请书/).length).toBeGreaterThan(0);
        expect(document.querySelector('.knowledge-result-snippet')).toBeTruthy();
        expect(document.querySelector('.knowledge-result-snippet')?.getAttribute('title')).toContain('国务院');
        expect(document.querySelector('.knowledge-two-column--search')).toBeTruthy();
        expect(document.querySelector('.knowledge-search-results')).toBeTruthy();
        expect(document.querySelector('.knowledge-search-facets')).toBeTruthy();

        fireEvent.click(screen.getByRole('radio', { name: '表格筛选' }));
        await waitFor(() => expect(KnowledgeSearchStructured).toHaveBeenCalledWith(expect.objectContaining({ query: '新建' })));
        expect(screen.getByTestId('knowledge-search-layout').className).toContain('knowledge-search-results-only');
        fireEvent.click(screen.getByRole('radio', { name: '语义检索' }));
        await waitFor(() => expect(document.querySelector('.knowledge-two-column--search')).toBeTruthy());

        fireEvent.click(screen.getByRole('button', { name: 'docx 11' }));
        await waitFor(() => expect(KnowledgeSearch).toHaveBeenCalledWith(expect.objectContaining({
            query: '新建',
            source_kinds: ['docx'],
        })));
        expect((screen.getByDisplayValue('docx') as HTMLSelectElement).value).toBe('docx');
        expect(screen.getByRole('button', { name: 'docx 11' }).getAttribute('aria-pressed')).toBe('true');
        expect(showToastMessage).not.toHaveBeenCalled();

        let resolveHang: (value: any) => void = () => {};
        vi.mocked(KnowledgeSearch).mockImplementationOnce(() => new Promise<any>(resolve => {
            resolveHang = resolve;
        }));
        fireEvent.change(screen.getByDisplayValue('docx'), { target: { value: 'markdown' } });
        expect(screen.getByRole('button', { name: 'markdown 9' }).hasAttribute('disabled')).toBe(false);
        expect(screen.getByRole('button', { name: 'docx 11' }).hasAttribute('disabled')).toBe(false);
        resolveHang([searchHit]);

        await waitFor(() => expect(KnowledgeSearch).toHaveBeenCalledWith(expect.objectContaining({
            query: '新建',
            source_kinds: ['markdown'],
        })));
        expect((screen.getByDisplayValue('markdown') as HTMLSelectElement).value).toBe('markdown');

        fireEvent.click(screen.getByRole('button', { name: '申请书 3' }));
        await waitFor(() => expect(KnowledgeSearch).toHaveBeenCalledWith(expect.objectContaining({
            query: '新建',
            source_ids: ['src-docx'],
        })));
        expect(screen.getByTestId('knowledge-search-source-chip').textContent).toContain('src-docx');

        fireEvent.click(screen.getByTestId('knowledge-search-source-chip'));
        await waitFor(() => {
            const last = vi.mocked(KnowledgeSearch).mock.calls.at(-1)?.[0] as { query?: string; source_ids?: string[] };
            expect(last?.query).toBe('新建');
            expect(last?.source_ids).toBeUndefined();
        });
        expect(screen.queryByTestId('knowledge-search-source-chip')).toBeNull();
        expect(showToastMessage).not.toHaveBeenCalled();
    });
});
