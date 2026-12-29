import { ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { localizeText } from '../../i18n';
import { EventsOn } from '../../../wailsjs/runtime';
import { KnowledgeImportDialog, mergeKnowledgeImportJobSnapshot } from './KnowledgeImportDialog';
import { KnowledgeDataOntologyPanel } from './KnowledgeDataOntologyPanel';
import { KNOWLEDGE_IMPORT_EXPAND_EVENT, consumeKnowledgeImportExpandFlag, useKnowledgeImportOptional } from './KnowledgeImportContext';
import { consumePendingKnowledgeSearch, KNOWLEDGE_SEARCH_EVENT, peekPendingKnowledgeSearch, type KnowledgeSearchOpenDetail } from '../../utils/knowledgeSearchNavigation';
import { ConfirmDialog } from '../modals/ConfirmDialog';
import { DeepCrawlConfig, DeepCrawlPanel, DeepCrawlPreviewResult, DeepCrawlRunResult } from './DeepCrawlPanel';
import { buildHubCardStoreURL } from '../../utils/hubCredits';
import { EnterpriseKnowledgeListLibraries, EnterpriseKnowledgeSetLibraryUserSync, EnterprisePurgeRevokedLibrary, EnterpriseSetSyncPaused, EnterpriseSyncNow, EnterpriseSyncStatus, GetHubLLMServiceStatus, KnowledgeBackfillSourceAutoLabels, KnowledgeBrowseAddFolderWatch, KnowledgeCapabilities, KnowledgeClearAll, KnowledgeCloudSyncNow, KnowledgeCloudSyncSetEnabled, KnowledgeCloudSyncStatus, KnowledgeContextPack, KnowledgeDeepCrawl, KnowledgeDeepCrawlPreview, KnowledgeDeleteHubShare, KnowledgeDeleteFragment, KnowledgeDeleteSource, KnowledgeDisableSensitiveSources, KnowledgeDisableSource, KnowledgeDisableSources, KnowledgeDisableSourcesByFilter, KnowledgeDiscoverURLs, KnowledgeDoctor, KnowledgeEnableSource, KnowledgeEnableSourcesByFilter, KnowledgeEntityProfile, KnowledgeExecuteSourceQualityMaintenancePlan, KnowledgeExplain, KnowledgeExportSnapshotWithOptions, KnowledgeFactGraph, KnowledgeFactIndex, KnowledgeGetImageAssetPaths, KnowledgeGetImagePreview, KnowledgeHealth, KnowledgeImportDirectory, KnowledgeImportFiles, KnowledgeImportHubShare, KnowledgeImportSnapshot, KnowledgeLinkSources, KnowledgeListCardsBySource, KnowledgeListDuplicateCards, KnowledgeListFactsBySource, KnowledgeListFolderWatches, KnowledgeListImportBatches, KnowledgeListImportItems, KnowledgeListMyHubShares, KnowledgeListSourceLabels, KnowledgeListSourceLinkEvents, KnowledgeListSourceLinks, KnowledgeListSourceVersions, KnowledgeListSources, KnowledgeListCollections, KnowledgeCreateCollection, KnowledgeListCollectionMembers, KnowledgeAddCollectionMember, KnowledgeRemoveCollectionMember, KnowledgeListUnassignedSources, KnowledgeListSourceCollectionRefs, KnowledgeListSuppressedCards, KnowledgeListURLDomainPolicies, KnowledgeMaintain, KnowledgeOpenImageAsset, KnowledgePreviewNodesBySource, KnowledgePreviewSourceRefresh, KnowledgePreviewSourceTopicLinks, KnowledgePreviewSourcesRefreshByFilter, KnowledgeQualityMaintenancePolicies, KnowledgeRebuildSourceDerived, KnowledgeRebuildSourcesDerived, KnowledgeRebuildSourcesDerivedByFilter, KnowledgeRefreshChangedSources, KnowledgeRefreshChangedSourcesByFilter, KnowledgeRefreshSource, KnowledgeRefreshSourceTopicLinks, KnowledgeRefreshSourceTopicLinksByFilter, KnowledgeRefreshSources, KnowledgeRefreshSourcesByFilter, KnowledgeRemoveFolderWatch, KnowledgeRestoreSuppressedCards, KnowledgeRetryImportBatch, KnowledgeSaveText, KnowledgeSaveURL, KnowledgeSaveURLs, KnowledgeScanDirectory, KnowledgeScanFiles, KnowledgeScanSensitiveContent, KnowledgeSearch, KnowledgeSearchFacets, KnowledgeSearchImages, KnowledgeSearchStructured, DigitalAssetListContributableLibraries, DigitalAssetListMySubmissions, DigitalAssetWithdrawSubmission, KnowledgeContributeToOrg, KnowledgeShareToHub, KnowledgeSourceDigest, KnowledgeSourceGraph, KnowledgeSourceNeighborhood, KnowledgeSourcePath, KnowledgeSourceQualityMaintenancePlan, KnowledgeSourceQualityReport, KnowledgeSourceTimeline, KnowledgeStartImportDirectory, KnowledgeStructuredCatalog, KnowledgeSuggest, KnowledgeSuppressDuplicateCards, KnowledgeSyncDelete, KnowledgeSyncDownload, KnowledgeSyncStatus, KnowledgeSyncUpload, KnowledgeSyncVerifyPassword, KnowledgeTopicRelevance, KnowledgeUnlinkSources, KnowledgeUpdateHubShare, KnowledgeUpdateSourceLabels, KnowledgeUpdateSourceMetadata, KnowledgeUpdateURLDomainPolicies, LoadConfig, OpenFileOrShowInFolder, OpenSystemUrl, SelectKnowledgeDirectory, SelectKnowledgeFiles, SelectKnowledgeSnapshotExportPath, SelectKnowledgeSnapshotFile } from '../../../wailsjs/go/main/App';
import { knowledge } from '../../../wailsjs/go/models';
import { SuggestCombobox } from '../ui/SuggestCombobox';
import { knowledgeEnterpriseLabel, knowledgeHitPreview, knowledgeHitTitle, knowledgeResultKey } from '../ai/unifiedHeaderSearch';

type Props = {
    lang?: string;
    showToastMessage?: (message: string, duration?: number) => void;
};

type Source = {
    id?: string;
    batch_id?: string;
    kind?: string;
    uri?: string;
    canonical_uri?: string;
    title?: string;
    status?: string;
    project_path?: string;
    relative_path?: string;
    topic_hint?: string;
    source_trust?: number;
    error_message?: string;
    updated_at?: string;
    node_count?: number;
    card_count?: number;
    fact_count?: number;
    labels?: string[];
    export_batch?: string;
};

type KnowledgeCollectionView = {
    id?: string;
    title?: string;
    kind?: string;
    folder_path?: string;
    member_count?: number;
};

type KnowledgeCollectionMemberView = {
    collection_id?: string;
    source_id?: string;
    added_by?: string;
    source?: Source;
};

type SourceLabelSummary = {
    label?: string;
    count?: number;
    source_ids?: string[];
    source_names?: string[];
};

type SourceChangePreview = {
    source_id?: string;
    refreshable?: boolean;
    changed?: boolean;
    hash_changed?: boolean;
    requires_refresh?: boolean;
    old_status?: string;
    new_status?: string;
    old_node_count?: number;
    new_node_count?: number;
    added_nodes?: number;
    removed_nodes?: number;
    unchanged_nodes?: number;
    error?: string;
    samples?: Array<{ kind?: string; title?: string; snippet?: string }>;
};

type KnowledgeNode = {
    id?: string;
    source_id?: string;
    parent_id?: string;
    type?: string;
    title?: string;
    text?: string;
    level?: number;
    page?: number;
    sheet_name?: string;
    row_range?: string;
    col_range?: string;
    xpath?: string;
    offset?: number;
    extractor?: string;
    image_asset_id?: string;
    truncated?: boolean;
    token_count?: number;
};

type SourcePreview = {
    sourceID: string;
    sourceKind?: string;
    title: string;
    nodes: KnowledgeNode[];
};

type SourceVersion = {
    id?: string;
    source_id?: string;
    kind?: string;
    uri?: string;
    canonical_uri?: string;
    title?: string;
    content_hash?: string;
    status?: string;
    reason?: string;
    fetched_at?: string;
    node_count?: number;
    card_count?: number;
    fact_count?: number;
    created_at?: string;
};

type SourceLink = {
    source_id?: string;
    related_source_id?: string;
    relation?: string;
    score?: number;
    terms?: string[];
    evidence?: string[];
    related_source?: Source;
    created_at?: string;
    updated_at?: string;
};

type SourceTopicLinkBuildResult = {
    source_id?: string;
    scanned?: number;
    candidates?: number;
    linked?: number;
    skipped?: number;
    links?: SourceLink[];
    notes?: string[];
};

type SourceLinkEvent = {
    id?: string;
    source_id?: string;
    related_source_id?: string;
    relation?: string;
    action?: string;
    score?: number;
    terms?: string[];
    evidence?: string[];
    note?: string;
    created_at?: string;
};

type SourceTimelineEvent = {
    id?: string;
    source_id?: string;
    kind?: string;
    action?: string;
    title?: string;
    detail?: string;
    status?: string;
    relation?: string;
    related_source_id?: string;
    score?: number;
    terms?: string[];
    evidence?: string[];
    version_id?: string;
    content_hash?: string;
    node_count?: number;
    card_count?: number;
    fact_count?: number;
    occurred_at?: string;
};

type SourceTimelineResult = {
    source_id?: string;
    count?: number;
    limit?: number;
    events?: SourceTimelineEvent[];
    notes?: string[];
};

type SourceDigestResult = {
    source_id?: string;
    source?: Source;
    title?: string;
    labels?: string[];
    topics?: string[];
    entities?: string[];
    tags?: string[];
    node_count?: number;
    card_count?: number;
    fact_count?: number;
    link_count?: number;
    timeline_count?: number;
    nodes?: KnowledgeNode[];
    cards?: KnowledgeCard[];
    facts?: KnowledgeFact[];
    links?: SourceLink[];
    timeline?: SourceTimelineEvent[];
    notes?: string[];
};

type KnowledgeCard = {
    id?: string;
    source_id?: string;
    node_id?: string;
    title?: string;
    claim?: string;
    summary?: string;
    entities?: string[];
    topics?: string[];
    tags?: string[];
    confidence?: number;
    importance?: number;
    updated_at?: string;
};

type KnowledgeFact = {
    id?: string;
    card_id?: string;
    source_id?: string;
    subject?: string;
    predicate?: string;
    object?: string;
    confidence?: number;
};

type DuplicateCardGroup = {
    key?: string;
    claim?: string;
    count?: number;
    card_ids?: string[];
    source_ids?: string[];
    examples?: string[];
    owner_id?: string;
    tenant_id?: string;
    project_path?: string;
};

type CardSuppression = {
    card_id?: string;
    source_id?: string;
    claim?: string;
    source_title?: string;
    relative_path?: string;
    reason?: string;
    created_at?: string;
};

type SensitiveFinding = {
    kind?: string;
    severity?: string;
    source_id?: string;
    source_title?: string;
    relative_path?: string;
    uri?: string;
    field?: string;
    redacted?: string;
    snippet?: string;
};

type SensitiveScanResult = {
    count?: number;
    max_severity?: string;
    findings?: SensitiveFinding[];
};

type SensitiveIsolationResult = {
    scan?: SensitiveScanResult;
    source_ids?: string[];
    update?: {
        requested?: number;
        updated?: number;
        failed?: number;
        status?: string;
    };
};

type SourceQualityItem = {
    source?: Source;
    score?: number;
    grade?: string;
    signals?: string[];
    actions?: string[];
    sensitive_findings?: number;
    duplicate_claims?: number;
};

type SourceQualityReport = {
    count?: number;
    average_score?: number;
    grades?: Record<string, number>;
    signals?: Record<string, number>;
    actions?: Record<string, number>;
    items?: SourceQualityItem[];
    notes?: string[];
};

type SourceQualityMaintenanceAction = {
    kind?: string;
    title?: string;
    description?: string;
    severity?: string;
    count?: number;
    source_ids?: string[];
    signals?: string[];
    tool?: string;
    args?: Record<string, any>;
};

type SourceQualityMaintenancePlan = {
    quality?: SourceQualityReport;
    count?: number;
    actions?: SourceQualityMaintenanceAction[];
    notes?: string[];
};

type SourceQualityMaintenancePolicy = {
    name?: string;
    title?: string;
    description?: string;
    actions?: string[];
    default_dry_run?: boolean;
    distill_mode?: string;
    max_sources_per_action?: number;
    allow_sensitive_disable?: boolean;
    allow_duplicate_suppression?: boolean;
    query_requires_llm?: boolean;
    may_use_llm_for_structuring?: boolean;
    requires_explicit_write?: boolean;
    notes?: string[];
};

type SourceQualityMaintenanceExecuteResult = {
    plan?: SourceQualityMaintenancePlan;
    dry_run?: boolean;
    count?: number;
    results?: Array<{
        kind?: string;
        requested?: number;
        updated?: number;
        failed?: number;
        skipped?: number;
        dry_run?: boolean;
        source_ids?: string[];
        result?: any;
        failures?: Array<{ source_id?: string; error?: string }>;
        warnings?: string[];
        error?: string;
    }>;
    warnings?: string[];
    notes?: string[];
};

type MaintenanceResult = {
    integrity_ok?: boolean;
    integrity_check?: string;
    optimized_fts?: string[];
    checkpointed?: boolean;
    vacuumed?: boolean;
    warnings?: string[];
    errors?: string[];
};

type ExportResult = {
    output_path?: string;
    format?: string;
    redact_sensitive?: boolean;
    scoped?: boolean;
    source_ids?: string[];
    url_policies?: number;
    sources?: number;
    source_versions?: number;
    source_links?: number;
    source_link_events?: number;
    nodes?: number;
    cards?: number;
    facts?: number;
    bytes?: number;
    generated_at?: string;
};

type SnapshotImportResult = {
    input_path?: string;
    dry_run?: boolean;
    overwrite?: boolean;
    safety_backup_path?: string;
    safety_backup?: ExportResult;
    records?: number;
    would_import?: number;
    imported?: number;
    skipped?: number;
    conflicts?: number;
    unknown_records?: number;
    missing_references?: number;
    failed?: number;
    url_policies?: number;
    sources?: number;
    source_versions?: number;
    source_links?: number;
    source_link_events?: number;
    nodes?: number;
    cards?: number;
    facts?: number;
    conflict_items?: Array<{ line?: number; type?: string; id?: string }>;
    failures?: Array<{ line?: number; type?: string; id?: string; error?: string }>;
};

type FormatCapability = {
    kind?: string;
    extensions?: string[];
    parser?: string;
    search_unit?: string;
    status?: string;
    refreshable?: boolean;
    default_import?: boolean;
    notes?: string;
};

type KnowledgeCapabilitiesResult = {
    default_include_exts?: string[];
    default_auto_labels?: boolean;
    auto_label_rules?: string[];
    formats?: FormatCapability[];
    query_requires_llm?: boolean;
    write_llm_optional?: boolean;
    distill_modes?: string[];
    coverage_filters?: string[];
    coverage_aliases?: Record<string, string>;
    local_indexes?: string[];
    storage_backend?: string;
    search_backend?: string;
};

type ImportResult = {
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
    estimated_bytes?: number;
    warnings?: string[];
};

type URLBatchSaveResult = {
    requested?: number;
    saved?: number;
    failed?: number;
    skipped?: number;
    items?: Array<{ url?: string; source_id?: string; title?: string; status?: string; error?: string }>;
};

type URLDiscoveryResult = {
    requested?: number;
    candidates?: number;
    rejected?: number;
    skipped?: number;
    urls?: string[];
    items?: Array<{ url?: string; host?: string; status?: string; reason?: string }>;
};

type URLDomainPolicy = {
    domain?: string;
    action?: string;
    reason?: string;
    updated_at?: string;
};

type ImportJob = {
    id?: string;
    status?: string;
    error?: string;
    result?: ImportResult;
};

type ImportBatch = {
    id?: string;
    root_path?: string;
    status?: string;
    total_files?: number;
    queued_files?: number;
    imported_files?: number;
    skipped_files?: number;
    failed_files?: number;
    updated_at?: string;
};

type ImportItem = {
    id?: string;
    batch_id?: string;
    source_id?: string;
    file_path?: string;
    relative_path?: string;
    file_hash?: string;
    file_size?: number;
    kind?: string;
    status?: string;
    error_message?: string;
    updated_at?: string;
};

type SearchResult = {
    source?: Source;
    library_id?: string;
	result_type?: string;
	node_id?: string;
	parent_node_id?: string;
	language?: string;
	script?: string;
	node_title?: string;
    node_type?: string;
    page?: number;
    sheet_name?: string;
    row_range?: string;
    col_range?: string;
    citation?: string;
    card_id?: string;
    card_title?: string;
    fact_id?: string;
    table_id?: string;
    row_id?: string;
    cell_id?: string;
    row_index?: number;
    column_name?: string;
    subject?: string;
    predicate?: string;
    object?: string;
    claim?: string;
    summary?: string;
    snippet?: string;
    score?: number;
    media?: {
        asset_id?: string;
        thumbnail_url?: string;
        preview_url?: string;
        original_url?: string;
        alt?: string;
        caption?: string;
    };
};

type Citation = {
    label?: string;
    source_title?: string;
    source_kind?: string;
    uri?: string;
    relative_path?: string;
    result_type?: string;
    snippet?: string;
};

type ExplainResult = {
    query?: string;
    count?: number;
    results?: SearchResult[];
    citations?: Citation[];
    notes?: string[];
};

type SearchFacetBucket = {
    label?: string;
    kind?: string;
    count?: number;
    source_id?: string;
    source_kind?: string;
    domain?: string;
    collection_id?: string;
    examples?: string[];
};

type SearchFacetsResult = {
    query?: string;
    count?: number;
    result_types?: SearchFacetBucket[];
    source_kinds?: SearchFacetBucket[];
    domains?: SearchFacetBucket[];
    labels?: SearchFacetBucket[];
    collections?: SearchFacetBucket[];
    sources?: SearchFacetBucket[];
    entities?: SearchFacetBucket[];
    predicates?: SearchFacetBucket[];
    notes?: string[];
};

type StructuredCatalogColumn = {
    column_name?: string;
    normalized_name?: string;
    value_type?: string;
};

type StructuredCatalogTable = {
    id?: string;
    source_id?: string;
    source_title?: string;
    source_kind?: string;
    sheet_name?: string;
    table_title?: string;
    row_count?: number;
    column_count?: number;
    columns?: StructuredCatalogColumn[];
};

type StructuredCatalogResult = {
    count?: number;
    tables?: StructuredCatalogTable[];
};

type TopicRelevanceSource = {
    source?: Source;
    score?: number;
    matched_terms?: string[];
    label_matches?: string[];
    source_hits?: number;
    card_hits?: number;
    fact_hits?: number;
    node_hits?: number;
};

type TopicRelevanceReport = {
    topic_hint?: string;
    query?: string;
    terms?: string[];
    count?: number;
    sources?: TopicRelevanceSource[];
    notes?: string[];
};

type SourceGraphNode = {
    id?: string;
    label?: string;
    kind?: string;
    status?: string;
    topic_hint?: string;
    project_path?: string;
    labels?: string[];
    node_count?: number;
    card_count?: number;
    fact_count?: number;
    degree?: number;
    component_id?: number;
    source_trust?: number;
    relative_path?: string;
    uri?: string;
};

type SourceGraphEdge = {
    id?: string;
    source_id?: string;
    related_source_id?: string;
    relation?: string;
    score?: number;
    terms?: string[];
    evidence?: string[];
};

type SourceGraphComponent = {
    id?: number;
    count?: number;
    edge_count?: number;
    density?: number;
    average_degree?: number;
    top_node_ids?: string[];
    top_labels?: string[];
    terms?: string[];
    isolated?: boolean;
};

type SourceGraphResult = {
    count?: number;
    edge_count?: number;
    focus_source_id?: string;
    depth?: number;
    component_count?: number;
    largest_component_size?: number;
    density?: number;
    nodes?: SourceGraphNode[];
    edges?: SourceGraphEdge[];
    components?: SourceGraphComponent[];
    isolates?: SourceGraphNode[];
    notes?: string[];
};

type SourcePathStep = {
    from_source_id?: string;
    to_source_id?: string;
    relation?: string;
    score?: number;
    terms?: string[];
    evidence?: string[];
};

type SourcePathResult = {
    from_source_id?: string;
    to_source_id?: string;
    found?: boolean;
    hop_count?: number;
    max_depth?: number;
    visited_count?: number;
    searched_edge_count?: number;
    truncated?: boolean;
    nodes?: SourceGraphNode[];
    steps?: SourcePathStep[];
    notes?: string[];
};

type KnowledgeSuggestion = {
    label?: string;
    kind?: string;
    count?: number;
    source_id?: string;
    source_kind?: string;
    domain?: string;
    source_label?: string;
    uri?: string;
    examples?: string[];
};

type KnowledgeSuggestResult = {
    query?: string;
    count?: number;
    items?: KnowledgeSuggestion[];
    notes?: string[];
};

type ContextPackItem = {
    label?: string;
    result_type?: string;
    title?: string;
    text?: string;
    source_id?: string;
    citation?: string;
    score?: number;
};

type ContextPackResult = {
    query?: string;
    count?: number;
    character_count?: number;
    items?: ContextPackItem[];
    citations?: Citation[];
    notes?: string[];
};

const sourceKindOptions = ['url', 'html', 'pdf', 'ppt', 'pptx', 'doc', 'docx', 'xls', 'xlsx', 'csv', 'markdown', 'text', 'image', 'conversation', 'workflow_artifact'];
const resultTypeOptions = ['node', 'card', 'fact', 'table_row'];
const sourceStatusOptions = ['pending', 'parsed', 'distilled', 'failed', 'stale', 'disabled'];
const sourceCoverageOptions = ['missing_nodes', 'missing_cards', 'missing_facts', 'missing_links', 'missing_labels', 'pdf_ocr_needed', 'complete', 'has_nodes', 'has_cards', 'has_facts', 'has_links'];
const refreshableSourceKinds = new Set(['url', 'html', 'pdf', 'doc', 'docx', 'ppt', 'pptx', 'xls', 'xlsx', 'csv', 'markdown', 'text']);
const preferredCoverageAliasOrder = ['rebuildcards', 'rebuild_cards', 'rebuildfacts', 'rebuild_facts', 'needsocr', 'needs_ocr', 'haslinks', 'linked', 'missinglabels', 'unlabeled'];

type KnowledgeOptionLabelEntry = [en: string, zhHans: string];
const knowledgeOptionLabelSets = {
    status: {
        pending: ['Pending import', '待导入'],
        parsed: ['Parsed', '已解析'],
        distilled: ['Distilled', '已提炼'],
        stale: ['Stale', '内容过期'],
        failed: ['Import failed', '导入失败'],
        disabled: ['Disabled', '已禁用'],
    } as Record<string, KnowledgeOptionLabelEntry>,
    health_status: {
        ok: ['Healthy', '健康'],
        warning: ['Needs attention', '需要注意'],
        error: ['Has errors', '存在错误'],
        unknown: ['Unknown', '未知'],
    } as Record<string, KnowledgeOptionLabelEntry>,
    coverage: {
        all: ['All', '全部'],
        missing_nodes: ['Missing nodes', '缺少节点'],
        missing_cards: ['Missing cards', '缺少卡片'],
        missing_facts: ['Missing facts', '缺少事实'],
        missing_links: ['Missing links', '缺少链接'],
        missing_labels: ['Missing labels', '缺少标签'],
        pdf_ocr_needed: ['Needs PDF OCR', 'PDF 需要 OCR'],
        complete: ['Complete', '内容完整'],
        has_nodes: ['Has nodes', '已有节点'],
        has_cards: ['Has cards', '已有卡片'],
        has_facts: ['Has facts', '已有事实'],
        has_links: ['Has links', '已有链接'],
    } as Record<string, KnowledgeOptionLabelEntry>,
    distill_mode: {
        auto: ['Auto', '自动提炼'],
        rules_only: ['Rules only', '仅规则提炼'],
        llm_if_available: ['Use LLM when available', '可用时用 LLM 提炼'],
        llm_optional: ['LLM optional', '可选 LLM 提炼'],
        llm_required: ['LLM required', '必须 LLM 提炼'],
    } as Record<string, KnowledgeOptionLabelEntry>,
    source_kind: {
        url: ['Web page (URL)', '网页（URL）'],
        html: ['Web page (HTML)', '网页（HTML）'],
        pdf: ['PDF', 'PDF'],
        ppt: ['PPT', 'PPT'],
        pptx: ['PPTX', 'PPTX'],
        doc: ['Word', 'Word'],
        docx: ['DOCX', 'DOCX'],
        xls: ['Excel', 'Excel'],
        xlsx: ['Excel', 'Excel'],
        csv: ['CSV', 'CSV'],
        markdown: ['Markdown', 'Markdown'],
        text: ['Plain text', '纯文本'],
        image: ['Image', '图片'],
        conversation: ['Conversation', '会话'],
        workflow_artifact: ['Workflow artifact', '工作流产物'],
    } as Record<string, KnowledgeOptionLabelEntry>,
    quality_policy: {
        balanced: ['Balanced', '均衡'],
        conservative: ['Conservative', '保守'],
        aggressive: ['Aggressive', '进取'],
    } as Record<string, KnowledgeOptionLabelEntry>,
} satisfies Record<string, Record<string, KnowledgeOptionLabelEntry>>;

export function knowledgeOptionDisplayLabel(
    group: keyof typeof knowledgeOptionLabelSets,
    value: string,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    const entry = knowledgeOptionLabelSets[group][String(value || '').trim().toLowerCase()];
    return entry ? t(entry[0], entry[1]) : value;
}

// Operation results are shown as a compact human summary (counts, key fields,
// warnings, failures) instead of a raw JSON dump. Fields outside the allow
// lists stay hidden so unrelated payloads never leak into the panel.
const knowledgeOperationCountLabels: Record<string, KnowledgeOptionLabelEntry> = {
    records: ['Records read', '读取记录'],
    would_import: ['Would import', '将导入'],
    imported: ['Imported', '已导入'],
    skipped: ['Skipped', '已跳过'],
    conflicts: ['Conflicts', '冲突'],
    failed: ['Failed', '失败'],
    unknown_records: ['Unknown records', '未知记录'],
    missing_references: ['Missing references', '缺失引用'],
    url_policies: ['URL policies', 'URL 策略'],
    sources: ['Sources', '来源'],
    source_versions: ['Source versions', '来源版本'],
    source_links: ['Source links', '来源链接'],
    source_link_events: ['Link events', '链接事件'],
    nodes: ['Nodes', '节点'],
    cards: ['Cards', '卡片'],
    facts: ['Facts', '事实'],
    total_files: ['Files found', '发现文件'],
    queued_files: ['Files queued', '排队文件'],
    duplicate_files: ['Duplicate files', '重复文件'],
    processed_files: ['Files processed', '已处理文件'],
    imported_files: ['Files imported', '已导入文件'],
    skipped_files: ['Files skipped', '已跳过文件'],
    failed_files: ['Files failed', '失败文件'],
    requested: ['Requested', '请求'],
    saved: ['Saved', '已保存'],
};

const knowledgeOperationTextLabels: Record<string, KnowledgeOptionLabelEntry> = {
    import_status: ['Import status', '导入状态'],
    status: ['Status', '状态'],
    batch_id: ['Batch', '批次'],
    root_path: ['Root path', '根目录'],
    input_path: ['Source file', '来源文件'],
    output_path: ['Output file', '输出文件'],
    safety_backup_path: ['Safety backup', '安全备份'],
    current_file: ['Current file', '当前文件'],
    knowledge_id: ['Knowledge ID', '知识 ID'],
    title: ['Title', '标题'],
};

export type KnowledgeOperationResultSummaryModel = {
    countStats: Array<{ key: string; value: number }>;
    textChips: Array<{ key: string; value: string }>;
    warnings: string[];
    sourceChips: string[];
    failureLines: string[];
    hasContent: boolean;
};

export function knowledgeOperationResultSummaryModel(result: any): KnowledgeOperationResultSummaryModel {
    const model: KnowledgeOperationResultSummaryModel = {
        countStats: [],
        textChips: [],
        warnings: [],
        sourceChips: [],
        failureLines: [],
        hasContent: false,
    };
    if (!result || typeof result !== 'object') return model;
    for (const [key, rawValue] of Object.entries(result as Record<string, unknown>)) {
        if (rawValue == null) continue;
        if (typeof rawValue === 'number') {
            const label = knowledgeOperationCountLabels[key];
            if (label && Number.isFinite(rawValue)) model.countStats.push({ key, value: rawValue });
        } else if (typeof rawValue === 'string') {
            const label = knowledgeOperationTextLabels[key];
            const value = rawValue.trim();
            if (label && value) model.textChips.push({ key, value });
        } else if (Array.isArray(rawValue)) {
            const listKey = key.toLowerCase();
            for (const entry of rawValue.slice(0, 12)) {
                if (typeof entry === 'string') {
                    const value = entry.trim();
                    if (value) {
                        if (listKey === 'warnings' || listKey === 'errors') model.warnings.push(value);
                        else if (listKey.endsWith('_source_ids')) model.sourceChips.push(value);
                    }
                } else if (entry && typeof entry === 'object') {
                    const record = entry as Record<string, any>;
                    const who = [record.id, record.url, record.type, record.sheet_name]
                        .map(item => String(item || '').trim())
                        .filter(Boolean)[0] || '';
                    const line = [record.line != null ? `#${String(record.line).trim()}` : '', who, record.error || record.reason || '']
                        .map(item => String(item || '').trim())
                        .filter(Boolean)
                        .join(' · ');
                    if (line) model.failureLines.push(line);
                }
            }
        }
    }
    model.hasContent = !!(model.countStats.length || model.textChips.length || model.warnings.length || model.sourceChips.length || model.failureLines.length);
    return model;
}

function OperationResultSummary({ t, model }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    model: KnowledgeOperationResultSummaryModel;
}) {
    return (
        <div className="knowledge-stack">
            {model.countStats.length ? (
                <div className="knowledge-stats-grid">
                    {model.countStats.map(item => {
                        const entry = knowledgeOperationCountLabels[item.key];
                        return <Stat key={item.key} label={entry ? t(entry[0], entry[1]) : item.key} value={item.value} />;
                    })}
                </div>
            ) : null}
            {model.textChips.length ? <KeyValueList values={model.textChips.map(chip => {
                const entry = knowledgeOperationTextLabels[chip.key];
                return entry ? `${t(entry[0], entry[1])}: ${chip.value}` : `${chip.key}: ${chip.value}`;
            })} empty="" /> : null}
            {model.sourceChips.length ? <KeyValueList values={model.sourceChips} empty="" /> : null}
            {model.warnings.length ? (
                <div className="knowledge-alert knowledge-alert--warning">
                    <strong>{t('Warnings', '警告')}</strong>
                    <ul>{model.warnings.map((warning, index) => <li key={`${warning}-${index}`}>{warning}</li>)}</ul>
                </div>
            ) : null}
            {model.failureLines.length ? (
                <div className="knowledge-list">
                    {model.failureLines.map((line, index) => (
                        <div key={`${line}-${index}`} className="knowledge-failure-row"><span>{line}</span></div>
                    ))}
                </div>
            ) : null}
        </div>
    );
}



export function normalizeKnowledgeCoverageOption(value: string) {
    return value.trim().toLowerCase().replace(/[-_./]+/g, ' ').split(/\s+/).filter(Boolean).join('_');
}

function normalizedKnowledgeCoverageAliases(capabilities: KnowledgeCapabilitiesResult | null | undefined) {
    const aliases = capabilities?.coverage_aliases;
    const normalizedAliases = new Map<string, string>();
    if (!aliases || typeof aliases !== 'object') return normalizedAliases;
    Object.entries(aliases)
        .filter(([alias, canonical]) => alias.trim() && typeof canonical === 'string' && canonical.trim())
        .forEach(([alias, canonical]) => {
            const normalizedAlias = normalizeKnowledgeCoverageOption(alias);
            const normalizedCanonical = normalizeKnowledgeCoverageOption(canonical);
            normalizedAliases.set(normalizedAlias, normalizedCanonical);
            normalizedAliases.set(normalizedAlias.replaceAll('_', ''), normalizedCanonical);
        });
    return normalizedAliases;
}

function displayKnowledgeCoverageAliases(capabilities: KnowledgeCapabilitiesResult | null | undefined) {
    const aliases = capabilities?.coverage_aliases;
    const normalizedAliases = new Map<string, string>();
    if (!aliases || typeof aliases !== 'object') return normalizedAliases;
    Object.entries(aliases)
        .filter(([alias, canonical]) => alias.trim() && typeof canonical === 'string' && canonical.trim())
        .forEach(([alias, canonical]) => normalizedAliases.set(normalizeKnowledgeCoverageOption(alias), normalizeKnowledgeCoverageOption(canonical)));
    return normalizedAliases;
}

export function resolveKnowledgeCoverageOption(capabilities: KnowledgeCapabilitiesResult | null | undefined, value: string) {
    const normalized = normalizeKnowledgeCoverageOption(value);
    if (!normalized) return '';
    const aliases = normalizedKnowledgeCoverageAliases(capabilities);
    return aliases.get(normalized) || aliases.get(normalized.replaceAll('_', '')) || normalized;
}

export function knowledgeSourceCoverageOptions(capabilities: KnowledgeCapabilitiesResult | null | undefined, selectedCoverage = 'all') {
    const capabilityFilters = Array.isArray(capabilities?.coverage_filters)
        ? capabilities.coverage_filters
            .filter(item => typeof item === 'string' && item.trim())
            .map(item => resolveKnowledgeCoverageOption(capabilities, item))
        : [];
    const base = capabilityFilters.length ? capabilityFilters : sourceCoverageOptions;
    const values = new Set(base);
    const selected = resolveKnowledgeCoverageOption(capabilities, selectedCoverage);
    if (selected !== 'all' && selected) values.add(selected);
    return Array.from(values);
}

export function knowledgeSourceCoverageStateValue(capabilities: KnowledgeCapabilitiesResult | null | undefined, selectedCoverage: string) {
    return resolveKnowledgeCoverageOption(capabilities, selectedCoverage || 'all') || 'all';
}

export function knowledgeCoverageFilterSummary(capabilities: KnowledgeCapabilitiesResult | null | undefined) {
    if (!Array.isArray(capabilities?.coverage_filters)) return [];
    const values = new Set(
        capabilities.coverage_filters
            .filter(item => typeof item === 'string' && item.trim())
            .map(item => resolveKnowledgeCoverageOption(capabilities, item)),
    );
    return Array.from(values);
}

export function knowledgeCoverageAliasSummary(capabilities: KnowledgeCapabilitiesResult | null | undefined, limit = 8) {
    const aliases = capabilities?.coverage_aliases;
    if (!aliases || typeof aliases !== 'object') return [];
    const preferredRank = new Map(preferredCoverageAliasOrder.map((alias, index) => [alias, index]));
    const normalizedAliases = displayKnowledgeCoverageAliases(capabilities);
    return Array.from(normalizedAliases.entries())
        .sort(([left], [right]) => {
            const leftRank = preferredRank.get(left) ?? Number.MAX_SAFE_INTEGER;
            const rightRank = preferredRank.get(right) ?? Number.MAX_SAFE_INTEGER;
            return leftRank - rightRank || left.localeCompare(right);
        })
        .slice(0, Math.max(0, limit))
        .map(([alias, canonical]) => `${alias} -> ${canonical}`);
}

export function normalizeKnowledgeSourceLimit(limit: number | undefined, fallback = 100, max = 5000) {
    const fallbackLimit = Math.max(1, Math.floor(fallback));
    const maxLimit = Math.max(1, Math.floor(max));
    if (!Number.isFinite(limit) || Number(limit) <= 0) return Math.min(fallbackLimit, maxLimit);
    return Math.min(Math.floor(Number(limit)), maxLimit);
}

export function normalizeKnowledgeFilterToken(value?: string) {
    return (value || '').trim().toLowerCase();
}

function normalizeKnowledgeDomainHost(value: string) {
    return value.toLowerCase().replace(/^\*\./, '').replace(/\.+$/, '');
}

export function normalizeKnowledgeDomainFilter(value?: string) {
    const raw = (value || '').trim();
    if (!raw) return '';
    try {
        const parsed = normalizeKnowledgeDomainHost(new URL(raw).hostname);
        if (parsed) return parsed;
    } catch {
        // Try protocol-less URL-like filters below.
    }
    try {
        const parsed = normalizeKnowledgeDomainHost(new URL(`https://${raw}`).hostname);
        if (parsed) return parsed;
    } catch {
        // Fall back to plain domain-like text below.
    }
    return normalizeKnowledgeDomainHost(raw);
}

export function applyKnowledgeDomainFilterPayload(payload: any, domainValue?: string) {
    const domain = normalizeKnowledgeDomainFilter(domainValue);
    if (domain) payload.domain = domain;
}

export function applyKnowledgeSearchFilterPayload(payload: any, filters: {
    resultType?: string;
    sourceKind?: string;
    domain?: string;
    sourceID?: string;
    labels?: string;
    collectionID?: string;
} = {}) {
    const resultType = normalizeKnowledgeFilterToken(filters.resultType);
    if (resultType && resultType !== 'all') payload.result_types = [resultType];
    const sourceKind = normalizeKnowledgeFilterToken(filters.sourceKind);
    if (sourceKind && sourceKind !== 'all') payload.source_kinds = [sourceKind];
    applyKnowledgeDomainFilterPayload(payload, filters.domain);
    const sourceID = (filters.sourceID || '').trim();
    if (sourceID) payload.source_ids = [sourceID];
    const labels = parseLabelList(filters.labels || '');
    if (labels.length) payload.labels = labels;
    const collectionID = (filters.collectionID || '').trim();
    if (collectionID) payload.collection_ids = [collectionID];
}

export type KnowledgeSearchFacetGroup = 'result_types' | 'source_kinds' | 'domains' | 'labels' | 'collections' | 'sources';

export type KnowledgeSearchFormFilters = {
    resultType: string;
    sourceKind: string;
    domain: string;
    sourceID: string;
    labels: string;
    collectionID?: string;
};

export function knowledgeSearchTokenOptions(preset: readonly string[], current?: string, extras: Array<{ label?: string; kind?: string }> = []): string[] {
    const seen = new Set<string>();
    const options: string[] = [];
    for (const kind of [...preset, current || '', ...extras.map(item => item.label || item.kind || '')]) {
        const token = normalizeKnowledgeFilterToken(kind);
        if (!token || token === 'all' || seen.has(token)) continue;
        seen.add(token);
        options.push(token);
    }
    return options;
}

export function knowledgeSearchKindOptions(currentKind?: string, facetKinds: Array<{ label?: string; kind?: string }> = []): string[] {
    return knowledgeSearchTokenOptions(sourceKindOptions, currentKind, facetKinds);
}

export function knowledgeSearchResultTypeOptions(currentType?: string, facetTypes: Array<{ label?: string; kind?: string }> = []): string[] {
    return knowledgeSearchTokenOptions(resultTypeOptions, currentType, facetTypes);
}

export function splitKnowledgeFacetChip(label: string, count = 0): { kicker: string; name: string; count: number } {
    const name = String(label || '').trim();
    const colon = name.indexOf(':');
    if (colon > 0 && colon < name.length - 1 && !name.includes('://')) {
        return { kicker: name.slice(0, colon), name: name.slice(colon + 1).trim(), count };
    }
    return { kicker: '', name, count };
}

export function clusterKnowledgeFacetChips<T extends { kicker: string }>(chips: T[]): Array<{ kicker: string; chips: T[] }> {
    const clusters: Array<{ kicker: string; chips: T[] }> = [];
    const index = new Map<string, number>();
    for (const chip of chips) {
        const key = chip.kicker || '';
        let slot = index.get(key);
        if (slot === undefined) {
            slot = clusters.length;
            index.set(key, slot);
            clusters.push({ kicker: key, chips: [] });
        }
        clusters[slot].chips.push(chip);
    }
    return clusters;
}

export function knowledgeSearchFacetActive(form: KnowledgeSearchFormFilters, group: KnowledgeSearchFacetGroup, value: string): boolean {
    const token = String(value || '').trim();
    if (!token) return false;
    switch (group) {
        case 'result_types':
            return normalizeKnowledgeFilterToken(form.resultType) === normalizeKnowledgeFilterToken(token);
        case 'source_kinds':
            return normalizeKnowledgeFilterToken(form.sourceKind) === normalizeKnowledgeFilterToken(token);
        case 'domains': {
            const current = normalizeKnowledgeDomainFilter(form.domain);
            const next = normalizeKnowledgeDomainFilter(token);
            return !!current && current === next;
        }
        case 'labels':
            return parseLabelList(form.labels).some(label => normalizeKnowledgeFilterToken(label) === normalizeKnowledgeFilterToken(token));
        case 'collections':
            return (form.collectionID || '').trim() === token;
        case 'sources':
            return form.sourceID.trim() === token;
        default:
            return false;
    }
}

export function toggleKnowledgeSearchFacet<T extends KnowledgeSearchFormFilters>(form: T, group: KnowledgeSearchFacetGroup, value: string): T {
    const token = String(value || '').trim();
    if (!token) return form;
    const active = knowledgeSearchFacetActive(form, group, token);
    switch (group) {
        case 'result_types':
            return { ...form, resultType: active ? 'all' : normalizeKnowledgeFilterToken(token) };
        case 'source_kinds':
            return { ...form, sourceKind: active ? 'all' : normalizeKnowledgeFilterToken(token) };
        case 'domains':
            return { ...form, domain: active ? '' : (normalizeKnowledgeDomainFilter(token) || token) };
        case 'labels': {
            const labels = parseLabelList(form.labels);
            const needle = normalizeKnowledgeFilterToken(token);
            return {
                ...form,
                labels: active
                    ? labels.filter(label => normalizeKnowledgeFilterToken(label) !== needle).join(', ')
                    : [...labels, needle].join(', '),
            };
        }
        case 'collections':
            return { ...form, collectionID: active ? '' : token };
        case 'sources':
            return { ...form, sourceID: active ? '' : token };
        default:
            return form;
    }
}

export function applyKnowledgeStructuredSearchPayload(payload: any, filters: {
    query?: string;
    sourceID?: string;
    sheetName?: string;
    columnName?: string;
    matchMode?: string;
    columnValue?: string;
    numberMin?: string;
    numberMax?: string;
    dateStart?: string;
    dateEnd?: string;
    limit?: number;
    includeDisabled?: boolean;
} = {}) {
    const query = (filters.query || '').trim();
    if (query) payload.query = query;
    const sourceID = (filters.sourceID || '').trim();
    if (sourceID) payload.source_ids = [sourceID];
    const sheetName = (filters.sheetName || '').trim();
    if (sheetName) payload.sheet_names = [sheetName];
    const columnName = (filters.columnName || '').trim();
    const matchMode = normalizeKnowledgeFilterToken(filters.matchMode) || 'equals';
    const columnValue = (filters.columnValue || '').trim();
    if (columnName && columnValue && matchMode === 'contains') {
        payload.column_contains = { [columnName]: columnValue };
    } else if (columnName && columnValue && matchMode === 'equals') {
        payload.column_equals = { [columnName]: columnValue };
    }
    const numberRange: Record<string, number> = {};
    const numberMin = (filters.numberMin || '').trim();
    const numberMax = (filters.numberMax || '').trim();
    const min = parseKnowledgeStructuredNumber(numberMin);
    const max = parseKnowledgeStructuredNumber(numberMax);
    if (numberMin && Number.isFinite(min)) numberRange.min = min;
    if (numberMax && Number.isFinite(max)) numberRange.max = max;
    if (columnName && Object.keys(numberRange).length) payload.number_ranges = { [columnName]: numberRange };
    const dateRange: Record<string, string> = {};
    const dateStart = (filters.dateStart || '').trim();
    const dateEnd = (filters.dateEnd || '').trim();
    if (dateStart) dateRange.start = dateStart;
    if (dateEnd) dateRange.end = dateEnd;
    if (columnName && Object.keys(dateRange).length) payload.date_ranges = { [columnName]: dateRange };
    payload.limit = normalizeKnowledgeSourceLimit(filters.limit, 20, 100);
    payload.include_disabled = !!filters.includeDisabled;
}

function parseKnowledgeStructuredNumber(value: string) {
    return Number(value.replace(/,/g, ''));
}

export function knowledgeSourceListPayload(capabilities: KnowledgeCapabilitiesResult | null | undefined, filter: {
    query?: string;
    kind?: string;
    status?: string;
    coverage?: string;
    domain?: string;
    labels?: string;
    limit?: number;
}) {
    const payload: any = { limit: normalizeKnowledgeSourceLimit(filter.limit) };
    const query = (filter.query || '').trim();
    if (query) payload.query = query;
    const kind = normalizeKnowledgeFilterToken(filter.kind);
    if (kind && kind !== 'all') payload.kind = kind;
    const status = normalizeKnowledgeFilterToken(filter.status);
    if (status && status !== 'all') payload.status = status;
    else payload.include_disabled = true;
    const coverageFilter = resolveKnowledgeCoverageOption(capabilities, filter.coverage || 'all');
    if (coverageFilter !== 'all' && coverageFilter) payload.coverage_filter = coverageFilter;
    applyKnowledgeDomainFilterPayload(payload, filter.domain);
    const labels = parseLabelList(filter.labels || '');
    if (labels.length) payload.labels = labels;
    return payload;
}

function topCounts(value: any, limit: number) {
    if (!value || typeof value !== 'object') return [];
    return Object.entries(value)
        .map(([key, count]) => `${key} ${Number(count || 0)}`)
        .sort((left, right) => {
            const leftCount = Number(left.split(' ').pop() || 0);
            const rightCount = Number(right.split(' ').pop() || 0);
            return rightCount - leftCount || left.localeCompare(right);
        })
        .slice(0, limit);
}

export function knowledgeHealthSummaryModel(health: any) {
    if (!health || typeof health !== 'object') return null;
    const score = Number(health.score || 0);
    const qualityAvgScore = Number(health.quality_avg_score || 0);
    const actions = Array.isArray(health.maintenance_actions) ? health.maintenance_actions : [];
    return {
        status: String(health.status || 'unknown'),
        score: Number.isFinite(score) ? score : 0,
        doctorScore: health.doctor_score ?? 0,
        qualityAvgScore: Number.isFinite(qualityAvgScore) ? qualityAvgScore : 0,
        gradeEntries: topCounts(health.quality_grades, 4),
        signalEntries: topCounts(health.quality_signals, 5),
        findingEntries: topCounts(health.doctor_findings, 4),
        actions: actions.slice(0, 5),
        actionEntries: actions.slice(0, 5).map((item: any) => `${item.kind || item.tool || 'action'} ${Number(item.count || 0)}`),
    };
}

export function knowledgeHealthActionExecutionPayload(baseFilter: any, action: any, options: {
    policy?: string;
    dryRun?: boolean;
    distillMode?: string;
    maxSourcesPerAction?: number;
    allowSensitiveDisable?: boolean;
    allowDuplicateSuppression?: boolean;
} = {}) {
    const kind = String(action?.kind || '').trim();
    if (!kind) return null;
    const filter = { ...(baseFilter || {}) };
    const actionSourceIDs = Array.isArray(action?.source_ids)
        ? Array.from(new Set(action.source_ids.map((id: unknown) => String(id || '').trim()).filter(Boolean)))
        : [];
    const sourceCount = actionSourceIDs.length;
    if (sourceCount > 0) {
        filter.source_ids = actionSourceIDs;
        filter.limit = Math.max(normalizeKnowledgeSourceLimit(filter.limit, sourceCount, 5000), sourceCount);
    }
    const maxSourcesPerAction = Math.max(normalizeKnowledgeSourceLimit(options.maxSourcesPerAction, 100, 5000), sourceCount);
    return {
        filter,
        policy: options.policy || '',
        actions: [kind],
        dry_run: options.dryRun !== false,
        distill_mode: options.distillMode || '',
        max_sources_per_action: maxSourcesPerAction,
        allow_sensitive_disable: !!options.allowSensitiveDisable,
        allow_duplicate_suppression: !!options.allowDuplicateSuppression,
    };
}

export function knowledgeQualityExecutionContextLabel(context: { source?: string; action?: string; dryRun?: boolean } | null | undefined) {
    if (!context) return '';
    const source = String(context.source || '').trim();
    const action = String(context.action || '').trim();
    const mode = context.dryRun ? 'preview' : 'run';
    return [source, action, mode].filter(Boolean).join(' / ');
}

export function knowledgeExecutionResultSourceIDs(result: any, limit = 5000) {
    if (!result || typeof result !== 'object') return [];
    const seen = new Set<string>();
    const ids: string[] = [];
    const append = (value: unknown) => {
        const id = String(value || '').trim();
        if (!id || seen.has(id) || ids.length >= limit) return;
        seen.add(id);
        ids.push(id);
    };
    const appendFromObjects = (values: unknown) => {
        if (!Array.isArray(values)) return;
        values.forEach((item: any) => append(item?.source_id || item?.sourceID || item?.id));
    };
    if (Array.isArray(result.source_ids)) {
        result.source_ids.forEach(append);
    }
    append(result.source_id || result.sourceID);
    appendFromObjects(result.sources);
    appendFromObjects(result.failures);
    appendFromObjects(result.previews);
    if (Array.isArray(result.results)) {
        result.results.forEach((item: any) => {
            append(item?.source_id || item?.sourceID);
            if (Array.isArray(item?.source_ids)) item.source_ids.forEach(append);
            appendFromObjects(item?.sources);
            appendFromObjects(item?.failures);
            appendFromObjects(item?.previews);
            append(item?.result?.source_id || item?.result?.sourceID);
            if (Array.isArray(item?.result?.source_ids)) item.result.source_ids.forEach(append);
            appendFromObjects(item?.result?.sources);
            appendFromObjects(item?.result?.failures);
            appendFromObjects(item?.result?.previews);
        });
    }
    return ids;
}

export function knowledgeExecutionActionSourceIDs(action: any, limit = 12) {
    if (!action || typeof action !== 'object') return [];
    return knowledgeExecutionResultSourceIDs({ results: [action] }, limit);
}

export function knowledgeExecutionFailureDetails(result: any, limit = 50) {
    if (!result || typeof result !== 'object') return [];
    const failures: Array<{ action: string; sourceID: string; error: string }> = [];
    const seen = new Set<string>();
    const append = (action: string, sourceID: unknown, error: unknown) => {
        if (failures.length >= limit) return;
        const message = String(error || '').trim();
        if (!message) return;
        const safeAction = String(action || '').trim();
        const safeSourceID = String(sourceID || '').trim();
        const key = `${safeAction}\u0000${safeSourceID}\u0000${message}`;
        if (seen.has(key)) return;
        seen.add(key);
        failures.push({
            action: safeAction,
            sourceID: safeSourceID,
            error: message,
        });
    };
    const collectNestedFailures = (action: string, value: any) => {
        if (!value || typeof value !== 'object') return;
        const nested = Array.isArray(value.failures) ? value.failures : [];
        nested.forEach((failure: any) => append(action, failure?.source_id || failure?.sourceID || failure?.id, failure?.error || failure?.message));
    };
    const collectPreviewErrors = (action: string, value: any) => {
        if (!value || typeof value !== 'object') return;
        const previews = Array.isArray(value.previews) ? value.previews : [];
        previews.forEach((preview: any) => append(action, preview?.source_id || preview?.sourceID || preview?.id, preview?.error || preview?.message));
    };
    const appendErrorForSources = (action: string, value: any, error: unknown) => {
        if (!value || typeof value !== 'object') {
            append(action, '', error);
            return;
        }
        const directID = value.source_id || value.sourceID;
        if (directID) {
            append(action, directID, error);
            return;
        }
        if (Array.isArray(value.source_ids) && value.source_ids.length > 0) {
            value.source_ids.forEach((sourceID: unknown) => append(action, sourceID, error));
            return;
        }
        append(action, '', error);
    };
    if (Array.isArray(result.failures)) {
        result.failures.forEach((failure: any) => append('', failure?.source_id || failure?.sourceID || failure?.id, failure?.error || failure?.message));
    }
    collectPreviewErrors('', result);
    if (result.error) appendErrorForSources('', result, result.error);
    if (Array.isArray(result.results)) {
        result.results.forEach((item: any) => {
            const action = String(item?.kind || '').trim();
            collectNestedFailures(action, item);
            collectNestedFailures(action, item?.result);
            collectPreviewErrors(action, item);
            collectPreviewErrors(action, item?.result);
            if (item?.result?.error) appendErrorForSources(action, item.result, item.result.error);
            if (item?.error) appendErrorForSources(action, item, item.error);
        });
    }
    return failures;
}

export function knowledgeExecutionSourceFilterLabel(context: string, count: number) {
    const safeCount = Math.max(0, Math.floor(Number(count) || 0));
    const safeContext = String(context || '').trim() || 'execution';
    return `${safeContext} / sources ${safeCount}`;
}

export function knowledgeHealthActionConfirmMessage(action: any) {
    const title = String(action?.title || action?.kind || action?.tool || 'action').trim();
    const kind = String(action?.kind || action?.tool || 'action').trim();
    const count = Math.max(0, Math.floor(Number(action?.count || 0)));
    const signals = Array.isArray(action?.signals) ? action.signals.filter(Boolean).join(', ') : '';
    return [
        `Run knowledge health action: ${title || kind}?`,
        kind ? `Kind: ${kind}` : '',
        count > 0 ? `Affected sources: ${count}` : '',
        signals ? `Signals: ${signals}` : '',
    ].filter(Boolean).join('\n');
}

export function knowledgeHealthActionExecutable(action: any) {
    if (action?.executable === false) return false;
    const kind = String(action?.kind || action?.tool || '').trim();
    return !!kind;
}

export function knowledgeHealthActionManualLabel(action: any) {
    const reason = String(action?.manual_reason || '').trim();
    return reason ? `Manual: ${reason}` : 'Manual';
}

export function knowledgeSearchFragmentDeletable(result: SearchResult | null | undefined) {
    if (!result) return false;
    return [result.node_id, result.card_id, result.fact_id, result.row_id].some(value => String(value || '').trim());
}

export function knowledgeSearchFragmentPayload(result: SearchResult) {
    return {
        result_type: String(result.result_type || '').trim(),
        node_id: String(result.node_id || '').trim(),
        card_id: String(result.card_id || '').trim(),
        fact_id: String(result.fact_id || '').trim(),
        row_id: String(result.row_id || '').trim(),
    };
}

export function knowledgeStructuredSearchHasFilter(form: { columnName?: string; columnValue?: string; numberMin?: string; numberMax?: string; dateStart?: string; dateEnd?: string }) {
    return !!String(form.columnName || '').trim() && (
        !!String(form.columnValue || '').trim() ||
        !!String(form.numberMin || '').trim() ||
        !!String(form.numberMax || '').trim() ||
        !!String(form.dateStart || '').trim() ||
        !!String(form.dateEnd || '').trim()
    );
}

export function knowledgeSearchShouldReload(mode: 'semantic' | 'structured' | 'images', query: string, structured: { columnName?: string; columnValue?: string; numberMin?: string; numberMax?: string; dateStart?: string; dateEnd?: string }) {
    if (mode === 'structured') {
        return !!String(query || '').trim() || knowledgeStructuredSearchHasFilter(structured);
    }
    return !!String(query || '').trim();
}

export function knowledgeSearchFragmentMatchesDeleted(item: SearchResult, deleted: SearchResult, deletedNodeIDs?: string[] | null) {
    const type = String(deleted.result_type || '').trim().toLowerCase();
    const deletedNode = String(deleted.node_id || '').trim();
    const deletedCard = String(deleted.card_id || '').trim();
    const deletedFact = String(deleted.fact_id || '').trim();
    const deletedRow = String(deleted.row_id || '').trim();
    const itemNode = String(item.node_id || '').trim();
    const itemParent = String(item.parent_node_id || '').trim();
    const itemCard = String(item.card_id || '').trim();
    const itemFact = String(item.fact_id || '').trim();
    const itemRow = String(item.row_id || '').trim();
    if (Array.isArray(deletedNodeIDs) && deletedNodeIDs.length) {
        const extra = new Set(deletedNodeIDs.map(id => String(id || '').trim()).filter(Boolean));
        if (extra.has(itemNode) || extra.has(itemParent)) return true;
    }
    if (deletedRow && itemRow === deletedRow) return true;
    if (type === 'fact' && deletedFact) return itemFact === deletedFact;
    if ((type === 'node' || type === 'card') && deletedNode) {
        return itemNode === deletedNode || itemParent === deletedNode || (!!deletedCard && itemCard === deletedCard);
    }
    if (deletedNode && itemNode === deletedNode) return true;
    if (deletedCard && itemCard === deletedCard) return true;
    if (deletedFact && itemFact === deletedFact) return true;
    return false;
}

type KnowledgeSubTab = 'overview' | 'ingest' | 'export' | 'sync' | 'cloud' | 'enterprise' | 'search' | 'sources' | 'watch' | 'quality';

type KnowledgeFolderWatch = {
    id?: string;
    path?: string;
    status?: string;
    last_import_at?: string;
    last_error?: string;
    last_file?: string;
    imported_files?: number;
    skipped_files?: number;
    failed_files?: number;
    total_files?: number;
    processed_files?: number;
    current_file?: string;
    current_step?: string;
    step_progress?: number;
};

type EnterpriseLibrary = {
    library_id?: string;
    name?: string;
    last_rev?: number;
    access_state?: string;
    acl_fingerprint?: string;
    last_sync_at?: string;
    last_error?: string;
    user_sync_enabled?: boolean;
    hub_sync_enabled?: boolean;
};

type EnterpriseSyncStatusView = {
    running?: boolean;
    paused?: boolean;
    last_run_at?: string;
    last_error?: string;
    last_outcome?: string;
    library_count?: number;
};

type ExportSourceGroup = {
    id: string;
    label: string;
    meta: string;
    sources: Source[];
};

function SyncIcon() {
    return (
        <svg className="knowledge-button-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
            <path d="M21 12a9 9 0 0 1-15.4 6.4L3 16" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
            <path d="M3 16v5h5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
            <path d="M3 12A9 9 0 0 1 18.4 5.6L21 8" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
            <path d="M21 8V3h-5" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
    );
}

function KnowledgeNavIcon({ tab }: { tab: KnowledgeSubTab }) {
    const common = {
        className: 'knowledge-nav-icon',
        viewBox: '0 0 20 20',
        fill: 'none',
        stroke: 'currentColor',
        strokeWidth: 1.65,
        strokeLinecap: 'round' as const,
        strokeLinejoin: 'round' as const,
        'aria-hidden': true,
        focusable: false,
    };
    switch (tab) {
        case 'overview':
            return (
                <svg {...common}>
                    <rect x="3" y="3" width="6" height="6" rx="1.4" />
                    <rect x="11" y="3" width="6" height="6" rx="1.4" />
                    <rect x="3" y="11" width="6" height="6" rx="1.4" />
                    <rect x="11" y="11" width="6" height="6" rx="1.4" />
                </svg>
            );
        case 'search':
            return (
                <svg {...common}>
                    <circle cx="9" cy="9" r="5.5" />
                    <path d="m13.5 13.5 3.5 3.5" />
                </svg>
            );
        case 'sources':
            return (
                <svg {...common}>
                    <path d="M4.5 3.5h7.5L15.5 7v9.5a1 1 0 0 1-1 1h-10a1 1 0 0 1-1-1v-12a1 1 0 0 1 1-1Z" />
                    <path d="M12 3.5V7h3.5" />
                    <path d="M7 10.5h6M7 13.5h4" />
                </svg>
            );
        case 'ingest':
            return (
                <svg {...common}>
                    <path d="M10 3.5v9" />
                    <path d="m6.5 9 3.5 3.5L13.5 9" />
                    <path d="M3.5 14v1.5a1.5 1.5 0 0 0 1.5 1.5h10a1.5 1.5 0 0 0 1.5-1.5V14" />
                </svg>
            );
        case 'export':
            return (
                <svg {...common}>
                    <path d="M10 12.5v-9" />
                    <path d="m6.5 7 3.5-3.5L13.5 7" />
                    <path d="M3.5 14v1.5a1.5 1.5 0 0 0 1.5 1.5h10a1.5 1.5 0 0 0 1.5-1.5V14" />
                </svg>
            );
        case 'sync':
            return (
                <svg {...common}>
                    <path d="M16.5 10a6.5 6.5 0 0 1-11.2 4.5L3.5 13" />
                    <path d="M3.5 16.5V13H7" />
                    <path d="M3.5 10a6.5 6.5 0 0 1 11.2-4.5L16.5 7" />
                    <path d="M16.5 3.5V7H13" />
                </svg>
            );
        case 'cloud':
            return (
                <svg {...common}>
                    <path d="M6.2 15.5h8.2a3.1 3.1 0 0 0 .4-6.17A4.5 4.5 0 0 0 6.1 8.1a3.2 3.2 0 0 0 .1 7.4Z" />
                </svg>
            );
        case 'enterprise':
            return (
                <svg {...common}>
                    <path d="M4 16.5V4.5a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v12" />
                    <path d="M12 8.5h3a1 1 0 0 1 1 1v7" />
                    <path d="M2.5 16.5h15" />
                    <path d="M7 7h2M7 10h2M7 13h2" />
                </svg>
            );
        case 'watch':
            return (
                <svg {...common}>
                    <path d="M3 6.5a1.5 1.5 0 0 1 1.5-1.5h3.2l1.6 1.8h6.2A1.5 1.5 0 0 1 17 8.3v6.2a1.5 1.5 0 0 1-1.5 1.5h-11A1.5 1.5 0 0 1 3 14.5v-8Z" />
                    <circle cx="10" cy="11.5" r="1.5" />
                </svg>
            );
        case 'quality':
            return (
                <svg {...common}>
                    <path d="M10 3 16 5.5v4.3c0 3.7-2.5 6.4-6 7.4-3.5-1-6-3.7-6-7.4V5.5L10 3Z" />
                    <path d="m7.5 10.2 1.8 1.8 3.4-3.6" />
                </svg>
            );
    }
}

function SearchHeroIcon({ structured }: { structured: boolean }) {
    if (structured) {
        return (
            <svg className="knowledge-search-svg" viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
                <rect x="3" y="4" width="14" height="12" rx="1.6" />
                <path d="M3 8.5h14M8.5 8.5V16" />
            </svg>
        );
    }
    return (
        <svg className="knowledge-search-svg" viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
            <circle cx="9" cy="9" r="5.5" />
            <path d="m13.5 13.5 3.5 3.5" />
        </svg>
    );
}

function basenameFromPath(value?: string) {
    const text = String(value || '').trim();
    if (!text) return '';
    const parts = text.split(/[\\/]+/).filter(Boolean);
    return parts[parts.length - 1] || text;
}

function hostnameFromURL(value?: string) {
    const text = String(value || '').trim();
    if (!text) return '';
    try {
        return new URL(text).hostname;
    } catch {
        return '';
    }
}

function knowledgeExportSourceLabel(source: Source) {
    const kind = String(source.kind || '').toLowerCase();
    if (kind.includes('url') || /^https?:\/\//i.test(source.uri || '')) {
        return source.title || hostnameFromURL(source.uri) || source.uri || source.id || 'URL';
    }
    if (source.relative_path) return basenameFromPath(source.relative_path);
    if (source.title) return source.title;
    if (source.uri) return basenameFromPath(source.uri) || source.uri;
    return source.id || 'source';
}

function knowledgeExportSourceMeta(source: Source) {
    const location = source.relative_path || source.uri || source.canonical_uri || '';
    return [
        source.kind,
        source.status,
        location,
        source.export_batch ? `${source.export_batch}` : '',
        source.labels?.length ? source.labels.join(', ') : '',
        `nodes ${source.node_count || 0}`,
    ].filter(Boolean).join(' · ');
}

export type KnowledgeExportCollectionRef = {
    id?: string;
    title?: string;
    kind?: string;
    folder_path?: string;
    source_id?: string;
};

export function knowledgeCollectionKindLabel(kind: string | undefined, t: (en: string, zhHans: string, zhHant?: string) => string): string {
    switch (String(kind || '').trim()) {
        case 'manual':
            return t('Manual', '手动');
        case 'folder':
            return t('Folder', '文件夹');
        case 'project':
            return t('Project', '项目');
        default:
            return String(kind || '').trim();
    }
}

function knowledgeExportSourceWithBatch(source: Source, batchMap: Map<string, ImportBatch>): Source {
    if (String(source.export_batch || '').trim()) return source;
    const batchID = String(source.batch_id || '').trim();
    const batch = batchID ? batchMap.get(batchID) : undefined;
    if (!batch) return source;
    const label = String(batch.root_path || batch.id || batchID).trim();
    if (!label) return source;
    return { ...source, export_batch: label };
}

export function knowledgeExportGroups(sources: Source[], batches: ImportBatch[], collections: KnowledgeExportCollectionRef[], t: (en: string, zhHans: string, zhHant?: string) => string): ExportSourceGroup[] {
    const batchMap = new Map<string, ImportBatch>();
    for (const batch of batches || []) {
        const id = String(batch.id || '').trim();
        if (id) batchMap.set(id, batch);
    }
    const collectionMeta = new Map<string, KnowledgeExportCollectionRef>();
    const members = new Map<string, string[]>();
    for (const ref of collections || []) {
        const id = String(ref.id || '').trim();
        const sourceID = String(ref.source_id || '').trim();
        if (!id) continue;
        if (!collectionMeta.has(id)) collectionMeta.set(id, ref);
        if (!sourceID) continue;
        const list = members.get(sourceID) || [];
        if (!list.includes(id)) list.push(id);
        members.set(sourceID, list);
    }

    const grouped = new Map<string, Source[]>();
    const unassigned: Source[] = [];
    for (const source of sources || []) {
        const annotated = knowledgeExportSourceWithBatch(source, batchMap);
        const sourceID = String(source.id || '').trim();
        const collectionIDs = sourceID ? (members.get(sourceID) || []) : [];
        if (!collectionIDs.length) {
            unassigned.push(annotated);
            continue;
        }
        for (const collectionID of collectionIDs) {
            const items = grouped.get(collectionID);
            if (items) items.push(annotated);
            else grouped.set(collectionID, [annotated]);
        }
    }

    const groups = Array.from(grouped.entries()).map(([collectionID, items]) => {
        const ref = collectionMeta.get(collectionID) || {};
        const label = String(ref.title || ref.folder_path || collectionID).trim() || collectionID;
        return {
            id: `collection:${collectionID}`,
            label,
            meta: [
                t('Collection', '文集'),
                knowledgeCollectionKindLabel(ref.kind, t),
                ref.folder_path || '',
            ].filter(Boolean).join(' · '),
            sources: items,
        };
    });

    groups.sort((left, right) => left.label.localeCompare(right.label));
    if (unassigned.length) {
        groups.push({
            id: 'unassigned',
            label: t('Ungrouped sources', '未归属来源'),
            meta: t('These sources are not in a collection. The import batch stays on each row.', '这些来源不属于任何文集。导入批次仍显示在每条记录上。'),
            sources: unassigned,
        });
    }
    return groups;
}

function knowledgeSyncLocalOfficialActive(status: any) {
    if (!status || typeof status !== 'object') return false;
    if (status.active) return true;
    const grants = [
        ...(Array.isArray(status.active_grants) ? status.active_grants : []),
        ...(Array.isArray(status.credit_grants) ? status.credit_grants : []),
    ];
    const now = Date.now();
    return grants.some((grant: any) => {
        const state = String(grant?.status || (grant?.active === false ? 'queued' : 'active')).toLowerCase();
        if (['expired', 'revoked', 'disabled', 'inactive'].includes(state)) return false;
        const startsAt = Date.parse(String(grant?.starts_at || ''));
        if (Number.isFinite(startsAt) && startsAt > now) return false;
        const expiresAt = Date.parse(String(grant?.expires_at || ''));
        if (Number.isFinite(expiresAt)) return expiresAt > now;
        return grant?.active === true || ['active', 'valid', 'period_limited', 'limited'].includes(state);
    });
}


export function KnowledgeSettingsPanel({ lang, showToastMessage }: Props) {
    const t = (en: string, zhHans: string, zhHant: string = zhHans) => (
        localizeText(lang, en, zhHans, zhHant)
    );
    const [activeTab, setActiveTab] = useState<KnowledgeSubTab>('overview');
    const [health, setHealth] = useState<any>(null);
    const [capabilities, setCapabilities] = useState<KnowledgeCapabilitiesResult | null>(null);
    const [sources, setSources] = useState<Source[] | null>(null);
    const [sourcePreview, setSourcePreview] = useState<SourcePreview | null>(null);
    const sourcePreviewRequestRef = useRef(0);
    const [searchResults, setSearchResults] = useState<SearchResult[]>([]);
    const [facets, setFacets] = useState<SearchFacetsResult | null>(null);
    const [structuredCatalog, setStructuredCatalog] = useState<StructuredCatalogResult | null>(null);
    const [dataOntologyOn, setDataOntologyOn] = useState(false);
    const [ontologyTable, setOntologyTable] = useState<{ sourceId: string; tableId: string } | null>(null);
    const [qualityReport, setQualityReport] = useState<SourceQualityReport | null>(null);
    const [qualityPlan, setQualityPlan] = useState<SourceQualityMaintenancePlan | null>(null);
    const [executionResult, setExecutionResult] = useState<SourceQualityMaintenanceExecuteResult | null>(null);
    const [executionContext, setExecutionContext] = useState<{ source?: string; action?: string; dryRun?: boolean } | null>(null);
    const [importJob, setImportJob] = useState<ImportJob | null>(null);
    const [importDialogKey, setImportDialogKey] = useState(0);
    const [operationResult, setOperationResult] = useState<any>(null);
    const [error, setError] = useState('');
    const [loading, setLoading] = useState(false);
    const [busy, setBusy] = useState('');
    const [textForm, setTextForm] = useState({ title: '', text: '', labels: '', topicHint: '', saveScope: 'project', distillMode: '' });
    const [urlForm, setURLForm] = useState({ urls: '', labels: '', topicHint: '', saveScope: 'project', distillMode: '', autoLabels: true });
    const [fileForm, setFileForm] = useState({ directory: '', labels: '', topicHint: '', saveScope: 'project', distillMode: '', includeExts: '', excludeGlobs: '', recursive: true, autoLabels: true, dryRun: false, maxFileBytes: 10485760 });
    const [exchangeForm, setExchangeForm] = useState({ redactSensitive: true, importPath: '', dryRun: true, overwrite: false, replaceAll: false });
    const [hubShareForm, setHubShareForm] = useState({ hubURL: '', hubToken: '', title: '', description: '', visibilityScope: 'hub', visibilityUsers: '', ttl: '7d', includeDisabled: false });
    const [showContributeDialog, setShowContributeDialog] = useState(false);
    const [contributeForm, setContributeForm] = useState({ libraryID: '', title: '', summary: '' });
    const [contributeLibraries, setContributeLibraries] = useState<Array<{ id?: string; name?: string }>>([]);
    const [mySubmissions, setMySubmissions] = useState<any[]>([]);
    const [hubImportForm, setHubImportForm] = useState({ hubURL: '', hubToken: '', knowledgeID: '', shareLink: '', dryRun: true });
    const [syncForm, setSyncForm] = useState({ hubURL: '', hubToken: '', tenantID: '', email: '', hubCenterURL: '', hubID: '', tenantName: '', password: '', passwordConfirm: '', conflictStrategy: '' });
    const [syncStatus, setSyncStatus] = useState<any>(null);
    const [syncConflictResult, setSyncConflictResult] = useState<any>(null);
    const [enterpriseLibraries, setEnterpriseLibraries] = useState<EnterpriseLibrary[] | null>(null);
    const [enterpriseSyncStatus, setEnterpriseSyncStatus] = useState<EnterpriseSyncStatusView | null>(null);
    const [enterpriseLoaded, setEnterpriseLoaded] = useState(false);
    const [hubLLMServiceStatus, setHubLLMServiceStatus] = useState<any>(null);
    const [hubShareResult, setHubShareResult] = useState<any>(null);
    const [exportResult, setExportResult] = useState<any>(null);
    const [exportFormat, setExportFormat] = useState<'jsonl' | 'package'>('jsonl');
    const [myShares, setMyShares] = useState<any[] | null>(null);
    const [mySharesTotal, setMySharesTotal] = useState(0);
    const [mySharesLoading, setMySharesLoading] = useState(false);
    const [mySharesError, setMySharesError] = useState('');
    const [mySharesAttempted, setMySharesAttempted] = useState(false);
    const [editingShareID, setEditingShareID] = useState('');
    const [editShareForm, setEditShareForm] = useState({ title: '', description: '', visibilityScope: 'hub', visibilityUsers: '' });
    const [editShareSaving, setEditShareSaving] = useState(false);
    const [exportSources, setExportSources] = useState<Source[] | null>(null);
    const [exportBatches, setExportBatches] = useState<ImportBatch[] | null>(null);
    const [exportCollectionRefs, setExportCollectionRefs] = useState<KnowledgeExportCollectionRef[]>([]);
    const [knowledgeCollections, setKnowledgeCollections] = useState<KnowledgeCollectionView[] | null>(null);
    const [selectedCollectionID, setSelectedCollectionID] = useState('');
    const [collectionTitle, setCollectionTitle] = useState('');
    const [collectionMembers, setCollectionMembers] = useState<KnowledgeCollectionMemberView[]>([]);
    const [unassignedCollectionSources, setUnassignedCollectionSources] = useState<Source[]>([]);
    const [collectionReload, setCollectionReload] = useState(0);
    const [exportSelection, setExportSelection] = useState<Record<string, boolean>>({});
    const [exportListLoading, setExportListLoading] = useState(false);
    const [exportListAttempted, setExportListAttempted] = useState(false);
    const [showHubShareDialog, setShowHubShareDialog] = useState(false);
    const hubShareButtonRef = useRef<HTMLButtonElement | null>(null);
    const hubShareDialogRef = useRef<HTMLElement | null>(null);
    const hubShareDescriptionRef = useRef<HTMLTextAreaElement | null>(null);
    const busyRef = useRef(busy);
    const workGenRef = useRef(0);
    const enterprisePurgeInFlightRef = useRef(false);
    const fragmentDeleteInFlightRef = useRef(false);
    const syncStatusIdentityRef = useRef('');
    const [selectedFiles, setSelectedFiles] = useState<string[]>([]);
    const [searchForm, setSearchForm] = useState({ query: '', resultType: 'all', sourceKind: 'all', domain: '', sourceID: '', labels: '', collectionID: '', limit: 20, includeDisabled: false });
    const searchFormRef = useRef(searchForm);
    const searchRequestRef = useRef(0);
    const loadSearchResultsRef = useRef<(form?: typeof searchForm) => Promise<{ count: number }>>(async () => ({ count: 0 }));
    const runPanelSearchRef = useRef<(form: typeof searchForm) => Promise<unknown>>(async () => null);
    const [searchMode, setSearchMode] = useState<'semantic' | 'structured' | 'images'>('semantic');
    const searchModeRef = useRef(searchMode);
    const [structuredSearchForm, setStructuredSearchForm] = useState({ sheetName: '', columnName: '', matchMode: 'equals', columnValue: '', numberMin: '', numberMax: '', dateStart: '', dateEnd: '' });
    const structuredSearchFormRef = useRef(structuredSearchForm);
    searchFormRef.current = searchForm;
    searchModeRef.current = searchMode;
    structuredSearchFormRef.current = structuredSearchForm;
    const [sourceFilter, setSourceFilter] = useState({ query: '', kind: 'all', status: 'all', coverage: 'all', domain: '', labels: '', limit: 100 });
    const [qualityFilter, setQualityFilter] = useState({ query: '', kind: 'all', status: 'all', coverage: 'all', domain: '', labels: '', limit: 100 });
    const [qualityOptions, setQualityOptions] = useState({ policy: 'balanced', dryRun: true, distillMode: '', maxSourcesPerAction: 100, allowSensitiveDisable: false, allowDuplicateSuppression: true });
    const [showImportDialog, setShowImportDialog] = useState(false);
    const [confirmDialog, setConfirmDialog] = useState<{ show: boolean; title: string; message: string; onConfirm: () => void }>({ show: false, title: '', message: '', onConfirm: () => {} });
    const [enterprisePurgePending, setEnterprisePurgePending] = useState(false);
    const [deepCrawlBusy, setDeepCrawlBusy] = useState(false);
    const knowledgeImportGlobal = useKnowledgeImportOptional();
    const beginWork = (name: string) => {
        const gen = ++workGenRef.current;
        busyRef.current = name;
        setBusy(name);
        return gen;
    };
    const endWork = (gen: number) => {
        if (gen !== workGenRef.current) return;
        busyRef.current = '';
        setBusy('');
    };

    // Keep global float hidden while the dialog is open; reopen on Expand from any page.
    const setGlobalImportDialogOpen = knowledgeImportGlobal?.setDialogOpen;
    useEffect(() => {
        setGlobalImportDialogOpen?.(showImportDialog);
    }, [showImportDialog, setGlobalImportDialogOpen]);

    useEffect(() => {
        const openDialog = () => setShowImportDialog(true);
        if (consumeKnowledgeImportExpandFlag()) openDialog();
        window.addEventListener(KNOWLEDGE_IMPORT_EXPAND_EVENT, openDialog);
        return () => window.removeEventListener(KNOWLEDGE_IMPORT_EXPAND_EVENT, openDialog);
    }, []);

    useEffect(() => {
        const applyKnowledgeSearch = (detail?: KnowledgeSearchOpenDetail | null) => {
            if (!detail) return;
            const query = String(detail.query || '').trim();
            const sourceId = String(detail.sourceId || '').trim();
            if (!query && !sourceId) return;
            setActiveTab('search');
            const next = {
                ...searchFormRef.current,
                query: query || searchFormRef.current.query,
                sourceID: sourceId,
                resultType: 'all',
                sourceKind: 'all',
                domain: '',
                labels: '',
                collectionID: '',
            };
            searchFormRef.current = next;
            searchModeRef.current = 'semantic';
            setSearchMode('semantic');
            setSearchForm(next);
            if (!query) return;
            void runPanelSearchRef.current(next);
        };
        let cancelled = false;
        applyKnowledgeSearch(peekPendingKnowledgeSearch());
        const timer = window.setTimeout(() => {
            if (!cancelled) consumePendingKnowledgeSearch();
        }, 0);
        const onSearch = (event: Event) => {
            consumePendingKnowledgeSearch();
            applyKnowledgeSearch((event as CustomEvent<KnowledgeSearchOpenDetail>).detail);
        };
        window.addEventListener(KNOWLEDGE_SEARCH_EVENT, onSearch);
        return () => {
            cancelled = true;
            window.clearTimeout(timer);
            window.removeEventListener(KNOWLEDGE_SEARCH_EVENT, onSearch);
        };
    }, []);

    // After global float Dismiss (job cleared), remount dialog so the next open is Step 1.
    const prevGlobalImportJobIdRef = useRef<string>('');
    useEffect(() => {
        const id = String(knowledgeImportGlobal?.job?.id || '').trim();
        const prev = prevGlobalImportJobIdRef.current;
        prevGlobalImportJobIdRef.current = id;
        if (prev && !id && !showImportDialog) {
            setImportJob(null);
            setImportDialogKey(k => k + 1);
        }
    }, [knowledgeImportGlobal?.job?.id, showImportDialog]);

    const notifySuccess = useCallback((message: string) => {
        showToastMessage?.(message, 3000);
    }, [showToastMessage]);

    const confirmT = (key: string) => {
        const map: Record<string, { en: string; zh: string }> = {
            cancel: { en: 'Cancel', zh: '取消' },
            confirm: { en: 'Confirm', zh: '确认' },
            processing: { en: 'Clearing cache. Please wait…', zh: '正在清除缓存，请稍候…' },
        };
        const row = map[key];
        return row ? localizeText(lang, row.en, row.zh) : key;
    };

    /** Map camelCase DeepCrawlConfig to snake_case Go struct for Wails bindings */
    const mapConfigToRequest = useCallback((config: DeepCrawlConfig) => ({
        seed_url: config.seedURL,
        max_depth: config.maxDepth,
        same_domain_only: config.sameDomainOnly,
        save_scope: config.saveScope || '',
        topic_hint: config.topicHint || '',
        labels: config.labels || [],
        client_run_id: config.clientRunID || '',
        // Go marks preview_only as a required field; the Preview/Crawl binding
        // decides the actual mode, so this stays false.
        preview_only: false,
    }), []);

    const handleDeepCrawlPreview = useCallback(async (config: DeepCrawlConfig): Promise<DeepCrawlPreviewResult | void> => {
        setDeepCrawlBusy(true);
        setError('');
        try {
            const result = await KnowledgeDeepCrawlPreview(mapConfigToRequest(config));
            if (result && result.by_depth) {
                return result as DeepCrawlPreviewResult;
            }
        } catch (err: any) {
            setError(err?.message || String(err));
        } finally {
            setDeepCrawlBusy(false);
        }
    }, [mapConfigToRequest]);

    const handleDeepCrawlStart = useCallback(async (config: DeepCrawlConfig): Promise<DeepCrawlRunResult | void> => {
        setDeepCrawlBusy(true);
        setError('');
        try {
            return await KnowledgeDeepCrawl(mapConfigToRequest(config)) as DeepCrawlRunResult;
        } catch (err: any) {
            setError(err?.message || String(err));
            throw err;
        } finally {
            setDeepCrawlBusy(false);
        }
    }, [mapConfigToRequest]);

    const refresh = async () => {
        setLoading(true);
        setError('');
        try {
            const [healthResult, capabilityResult] = await Promise.all([
                KnowledgeHealth({}),
                KnowledgeCapabilities(),
            ]);
            setHealth(healthResult || null);
            setCapabilities(capabilityResult || null);
        } catch (err: any) {
            setError(err?.message || String(err));
        } finally {
            setLoading(false);
        }
    };

    useEffect(() => {
        void refresh();
    }, []);

    useEffect(() => {
        let cancelled = false;
        void LoadConfig()
            .then((cfg: any) => {
                if (cancelled || !cfg) return;
                setDataOntologyOn(cfg.data_ontology_enabled === true);
                setHubShareForm(prev => ({
                    ...prev,
                    hubURL: prev.hubURL || cfg.remote_hub_url || '',
                    hubToken: prev.hubToken || cfg.remote_viewer_token || '',
                }));
                setHubImportForm(prev => ({
                    ...prev,
                    hubURL: prev.hubURL || cfg.remote_hub_url || '',
                    hubToken: prev.hubToken || cfg.remote_viewer_token || '',
                }));
                setSyncForm(prev => ({
                    ...prev,
                    hubURL: prev.hubURL || cfg.remote_hub_url || '',
                    hubToken: prev.hubToken || cfg.remote_viewer_token || '',
                    tenantID: prev.tenantID || cfg.remote_tenant_id || '',
                    email: prev.email || cfg.remote_email || '',
                    hubCenterURL: prev.hubCenterURL || cfg.remote_hubcenter_url || '',
                    hubID: prev.hubID || cfg.remote_hub_id || '',
                    tenantName: prev.tenantName || cfg.remote_tenant_name || '',
                }));
            })
            .catch(() => {});
        return () => { cancelled = true; };
    }, []);

    const summary = knowledgeHealthSummaryModel(health);
    const sourcePayload = useMemo(() => knowledgeSourceListPayload(capabilities, sourceFilter), [capabilities, sourceFilter]);
    const knowledgeTabGroups = useMemo<Array<{
        id: string;
        label: string;
        tabs: Array<{ id: KnowledgeSubTab; label: string; desc: string }>;
    }>>(() => ([
        {
            id: 'core',
            label: t('Knowledge Base', '知识库'),
            tabs: [
                { id: 'overview' as const, label: t('Overview', '总览'), desc: t('Health status, quality score, and engine capabilities', '健康状态、质量评分与检索引擎能力') },
                { id: 'search' as const, label: t('Search', '检索'), desc: t('Semantic search and structured table filtering', '语义检索与结构化表格筛选') },
                { id: 'sources' as const, label: t('Sources', '来源'), desc: t('Inspect, preview, organize collections, and manage sources', '查看来源、预览节点、管理文集与清理') },
                { id: 'ingest' as const, label: t('Ingest', '导入'), desc: t('Import local files, text notes, URLs, crawls, and snapshots', '导入本地文档、文本、URL、深度抓取与快照') },
            ],
        },
        {
            id: 'exchange',
            label: t('Share & Sync', '分享与同步'),
            tabs: [
                { id: 'export' as const, label: t('Export', '导出'), desc: t('Export backup files, share via Hub links, or contribute to your organization', '导出本地备份文件、生成 Hub 分享链接或投稿给组织') },
                { id: 'sync' as const, label: t('Sync', '同步'), desc: t('Manually upload or download an encrypted backup via Hub to move between computers', '把本地知识加密上传到 Hub，方便在另一台电脑手动同步') },
                { id: 'cloud' as const, label: t('MBot Cloud', 'MBot 云端'), desc: t('Automatically mirror local updates to the cloud so MBot can still search while this computer is offline', '自动将本机更新同步到云端，电脑关机或离线时 MBot 也能检索') },
                { id: 'enterprise' as const, label: t('Enterprise digital assets', '企业数字资产'), desc: t('Read-only one-way sync of company knowledge libraries from Hub', '从公司 Hub 单向同步团队共享知识库到本机') },
            ],
        },
        {
            id: 'maintenance',
            label: t('Automation & Quality', '监控与维护'),
            tabs: [
                { id: 'watch' as const, label: t('Watch', '监控'), desc: t('Watch local folders and auto-import new or changed files', '监控本地文件夹并自动导入新增与变更文件') },
                { id: 'quality' as const, label: t('Quality', '质量'), desc: t('Generate quality reports and execute maintenance plans', '生成质量诊断报告并执行自动化维护计划') },
            ],
        },
    ]), [t]);
    const knowledgeTabs = useMemo(
        () => knowledgeTabGroups.flatMap(group => group.tabs),
        [knowledgeTabGroups],
    );
    const activeTabMeta = useMemo(
        () => knowledgeTabs.find(tab => tab.id === activeTab) || knowledgeTabs[0],
        [knowledgeTabs, activeTab],
    );
    // Whether the current tab switch came from the keyboard. The search hero
    // input carries autoFocus, which would otherwise yank focus into the
    // panel content right after this handler focuses the next tab — an
    // arrow-key user would land inside a text box and lose the tablist
    // pattern. Pointer switches keep the autoFocus (click Search, start
    // typing); keyboard switches suppress it so focus stays on the tab.
    const knowledgeNavKeyboardRef = useRef(false);
    const onKnowledgeNavPointerDown = () => { knowledgeNavKeyboardRef.current = false; };
    const onKnowledgeNavKeyDown = (event: React.KeyboardEvent<HTMLElement>) => {
        const ids = knowledgeTabs.map(tab => tab.id);
        const currentIndex = ids.indexOf(activeTab);
        if (currentIndex < 0) return;
        let nextIndex = -1;
        if (event.key === 'ArrowDown' || event.key === 'ArrowRight') nextIndex = (currentIndex + 1) % ids.length;
        else if (event.key === 'ArrowUp' || event.key === 'ArrowLeft') nextIndex = (currentIndex - 1 + ids.length) % ids.length;
        else if (event.key === 'Home') nextIndex = 0;
        else if (event.key === 'End') nextIndex = ids.length - 1;
        if (nextIndex < 0) return;
        event.preventDefault();
        knowledgeNavKeyboardRef.current = true;
        const nextId = ids[nextIndex];
        setActiveTab(nextId);
        const target = document.getElementById(`knowledge-tab-${nextId}`);
        target?.focus();
    };
    // Invalidate stale results when the query payload changes (filter or capabilities update).
    // sourcePayload is the direct input to KnowledgeListSources — sources is its cached output.
    useEffect(() => { setSources(null); }, [sourcePayload]);
    const sourcePayloadRef = useRef(sourcePayload);
    sourcePayloadRef.current = sourcePayload;
    const qualityPayload = useMemo(() => knowledgeSourceListPayload(capabilities, qualityFilter), [capabilities, qualityFilter]);
    const coverageOptions = useMemo(() => knowledgeSourceCoverageOptions(capabilities, sourceFilter.coverage), [capabilities, sourceFilter.coverage]);
    const qualityCoverageOptions = useMemo(() => knowledgeSourceCoverageOptions(capabilities, qualityFilter.coverage), [capabilities, qualityFilter.coverage]);
    const exportSourceGroups = useMemo(
        () => knowledgeExportGroups(exportSources || [], exportBatches || [], exportCollectionRefs, t),
        [exportSources, exportBatches, exportCollectionRefs, t],
    );
    const selectedExportSourceIDs = useMemo(
        () => Object.keys(exportSelection).filter(id => exportSelection[id]),
        [exportSelection],
    );
    const selectedDisabledShareCount = useMemo(() => {
        if (hubShareForm.includeDisabled || !selectedExportSourceIDs.length) return 0;
        const disabledIDs = new Set((exportSources || [])
            .filter(source => String(source.status || '').toLowerCase() === 'disabled')
            .map(source => String(source.id || '').trim())
            .filter(Boolean));
        return selectedExportSourceIDs.filter(id => disabledIDs.has(id)).length;
    }, [exportSources, hubShareForm.includeDisabled, selectedExportSourceIDs]);
    const exportSourceCount = exportSources?.length || 0;
    const exportSelectionLabel = selectedExportSourceIDs.length
        ? t(`${selectedExportSourceIDs.length} selected`, `已选择 ${selectedExportSourceIDs.length} 项`)
        : t('All sources', '全部来源');
    const hubShareDescriptionMissing = !hubShareForm.description.trim();
    const distillModes = capabilities?.distill_modes?.length ? capabilities.distill_modes : ['rules_only', 'llm_optional'];
    const formatSummary = (capabilities?.formats || []).slice(0, 6).map(format => {
        const kindRaw = format.kind || 'format';
        const kindLabel = knowledgeOptionDisplayLabel('source_kind', kindRaw, t);
        const extensions = format.extensions?.length ? ` (${format.extensions.join(', ')})` : '';
        return `${kindLabel}${extensions}`;
    });
    const structuredColumnSuggestions = useMemo(() => {
        const seen = new Map<string, StructuredCatalogColumn>();
        for (const table of structuredCatalog?.tables || []) {
            for (const column of table.columns || []) {
                const name = String(column.column_name || '').trim();
                if (!name) continue;
                const key = name.toLowerCase();
                if (!seen.has(key)) seen.set(key, column);
            }
        }
        return Array.from(seen.values()).sort((a, b) => String(a.column_name || '').localeCompare(String(b.column_name || '')));
    }, [structuredCatalog]);
    const structuredSheetSuggestions = useMemo(() => {
        const values = new Set<string>();
        for (const table of structuredCatalog?.tables || []) {
            const name = String(table.sheet_name || '').trim();
            if (name) values.add(name);
        }
        return Array.from(values).sort((a, b) => a.localeCompare(b));
    }, [structuredCatalog]);

    const refreshSourceList = async () => {
        const requestPayload = sourcePayload;
        const result = await KnowledgeListSources(requestPayload);
        // Discard stale response if filter changed during the request.
        if (sourcePayloadRef.current !== requestPayload) return [];
        const nextSources = Array.isArray(result) ? result : [];
        setSources(nextSources);
        return nextSources;
    };

    useEffect(() => {
        // Invalidate both the visible preview and any request that was started
        // for the prior source-filter result set. A late bridge response must
        // never reopen a preview for a source the user can no longer see.
        sourcePreviewRequestRef.current += 1;
        setSourcePreview(null);
    }, [sourcePayload]);

    useEffect(() => {
        // The request may resolve after navigating away from Sources. Keep the
        // source inspector local to its tab instead of leaving stale indexed
        // text mounted in another workflow surface.
        if (activeTab !== 'sources') {
            sourcePreviewRequestRef.current += 1;
            setSourcePreview(null);
        }
    }, [activeTab]);

    useEffect(() => {
        if (activeTab !== 'sources') return;
        let cancelled = false;
        void (async () => {
            try {
                const [nextCollections, nextUnassigned] = await Promise.all([
                    KnowledgeListCollections(),
                    KnowledgeListUnassignedSources(200),
                ]);
                if (cancelled) return;
                const list = Array.isArray(nextCollections) ? nextCollections : [];
                setKnowledgeCollections(list);
                setUnassignedCollectionSources(Array.isArray(nextUnassigned) ? nextUnassigned : []);
                setSelectedCollectionID(prev => (prev && list.some(item => item.id === prev) ? prev : String(list[0]?.id || '')));
            } catch (err: any) {
                if (!cancelled) setError(err?.message || String(err));
            }
        })();
        return () => { cancelled = true; };
    }, [activeTab, collectionReload]);

    useEffect(() => {
        if (activeTab !== 'sources' || !selectedCollectionID) {
            setCollectionMembers([]);
            return;
        }
        let cancelled = false;
        void KnowledgeListCollectionMembers(selectedCollectionID)
            .then(members => {
                if (!cancelled) setCollectionMembers(Array.isArray(members) ? members : []);
            })
            .catch((err: any) => {
                if (!cancelled) setError(err?.message || String(err));
            });
        return () => { cancelled = true; };
    }, [activeTab, selectedCollectionID, collectionReload]);

    const loadExportSelectionData = useCallback(async () => {
        setExportListAttempted(true);
        setExportListLoading(true);
        setError('');
        try {
            const [nextSources, nextBatches, nextRefs] = await Promise.all([
                KnowledgeListSources({ limit: 5000, include_disabled: true }),
                KnowledgeListImportBatches(200),
                KnowledgeListSourceCollectionRefs(),
            ]);
            const normalizedSources = Array.isArray(nextSources) ? nextSources : [];
            setExportSources(normalizedSources);
            setExportBatches(Array.isArray(nextBatches) ? nextBatches : []);
            setExportCollectionRefs(Array.isArray(nextRefs) ? nextRefs : []);
            const availableIDs = new Set(normalizedSources.map(source => String(source.id || '').trim()).filter(Boolean));
            setExportSelection(prev => Object.fromEntries(
                Object.entries(prev).filter(([id, selected]) => selected && availableIDs.has(id)),
            ));
        } catch (err: any) {
            setError(err?.message || String(err));
        } finally {
            setExportListLoading(false);
        }
    }, []);

    useEffect(() => {
        if (activeTab !== 'export' || exportSources !== null || exportListLoading || exportListAttempted) return;
        void loadExportSelectionData();
    }, [activeTab, exportSources, exportListLoading, exportListAttempted, loadExportSelectionData]);

    useEffect(() => {
        if (activeTab !== 'sync' || busy) return;
        const identityKey = [
            syncForm.hubURL.trim(),
            syncForm.hubToken.trim(),
            syncForm.tenantID.trim(),
            syncForm.email.trim(),
        ].join('\n');
        if (syncStatusIdentityRef.current === identityKey) return;
        syncStatusIdentityRef.current = identityKey;
        void refreshKnowledgeSyncStatus();
    }, [activeTab, busy, syncForm.hubURL, syncForm.hubToken, syncForm.tenantID, syncForm.email, syncStatus]);

    useEffect(() => {
        if (activeTab !== 'enterprise' || enterpriseLoaded || busy === 'enterpriseList') return;
        void loadEnterpriseLibraries({ quiet: true });
    }, [activeTab, enterpriseLoaded, busy]);

    useEffect(() => {
        busyRef.current = busy;
    }, [busy]);

    useEffect(() => {
        if (!showHubShareDialog) return;
        const previousOverflow = document.body.style.overflow;
        document.body.style.overflow = 'hidden';
        hubShareDialogRef.current?.focus();
        const handleKeyDown = (event: KeyboardEvent) => {
            if (event.key === 'Escape' && busyRef.current !== 'shareToHub') {
                setShowHubShareDialog(false);
            }
        };
        window.addEventListener('keydown', handleKeyDown);
        return () => {
            document.body.style.overflow = previousOverflow;
            window.removeEventListener('keydown', handleKeyDown);
            if (hubShareButtonRef.current && document.contains(hubShareButtonRef.current)) {
                hubShareButtonRef.current.focus();
            }
        };
    }, [showHubShareDialog]);

    const runTask = async (name: string, task: () => Promise<any>, options: { refreshSources?: boolean; refreshHealth?: boolean; successMessage?: string | false; recordResult?: boolean } = {}) => {
        const gen = beginWork(name);
        setError('');
        if (name !== 'executeQuality') {
            setExecutionResult(null);
            setExecutionContext(null);
        }
        try {
            const result = await task();
            if (options.recordResult !== false) setOperationResult(result ?? { ok: true });
            if (options.refreshSources) await refreshSourceList();
            if (options.refreshHealth) await refresh();
            if (options.successMessage !== false) {
                notifySuccess(options.successMessage || t('Operation completed successfully.', '操作成功完成。', '操作成功完成。'));
            }
            return result;
        } catch (err: any) {
            setError(err?.message || String(err));
            return null;
        } finally {
            endWork(gen);
        }
    };

    const createManualCollection = async () => {
        const title = collectionTitle.trim();
        if (!title) {
            setError(t('Enter a collection title.', '请填写文集标题。'));
            return;
        }
        await runTask('createCollection', async () => {
            const created = await KnowledgeCreateCollection(title);
            setCollectionTitle('');
            const createdID = String(created?.id || '').trim();
            if (createdID) setSelectedCollectionID(createdID);
            setCollectionReload(value => value + 1);
            return created;
        }, { successMessage: false, recordResult: false });
    };

    const addCollectionMember = async (sourceID: string) => {
        const id = String(sourceID || '').trim();
        if (!selectedCollectionID || !id) return;
        await runTask('addCollectionMember', async () => {
            await KnowledgeAddCollectionMember(selectedCollectionID, id);
            setCollectionReload(value => value + 1);
            return { ok: true };
        }, { successMessage: false, recordResult: false });
    };

    const removeCollectionMember = async (sourceID: string) => {
        const id = String(sourceID || '').trim();
        if (!selectedCollectionID || !id) return;
        await runTask('removeCollectionMember', async () => {
            await KnowledgeRemoveCollectionMember(selectedCollectionID, id);
            setCollectionReload(value => value + 1);
            return { ok: true };
        }, { successMessage: false, recordResult: false });
    };

    const importPayload = () => ({
        root_path: fileForm.directory.trim(),
        topic_hint: fileForm.topicHint.trim(),
        save_scope: fileForm.saveScope,
        distill_mode: fileForm.distillMode,
        labels: parseLabelList(fileForm.labels),
        auto_labels: fileForm.autoLabels,
        recursive: fileForm.recursive,
        include_exts: parseLabelList(fileForm.includeExts).map(ext => ext.startsWith('.') ? ext : `.${ext}`),
        exclude_globs: parseLabelList(fileForm.excludeGlobs),
        max_file_bytes: normalizeKnowledgeSourceLimit(fileForm.maxFileBytes, 10485760, 1024 * 1024 * 1024),
        dry_run: fileForm.dryRun,
    });

    const exportKnowledgeSnapshot = async () => {
        const outputPath = await SelectKnowledgeSnapshotExportPath(exportFormat);
        if (!outputPath) return;
        setExportResult(null);
        const result = await runTask('exportSnapshot', () => KnowledgeExportSnapshotWithOptions({
            output_path: outputPath,
            format: exportFormat,
            redact_sensitive: exchangeForm.redactSensitive,
            source_ids: selectedExportSourceIDs,
            title: exportFormat === 'package'
                ? t('Knowledge export', '知识导出')
                : '',
            description: exportFormat === 'package'
                ? t('Local knowledge package exported from Maclaw.', '从 Maclaw 导出的本地知识包。')
                : '',
        }), {
            recordResult: false,
            successMessage: exportFormat === 'package'
                ? t('Knowledge package exported.', '知识包已导出。')
                : t('Knowledge snapshot exported.', '知识库快照已导出。'),
        });
        if (result) setExportResult(result);
    };

    const revealExportPath = async (path: string) => {
        const p = String(path || '').trim();
        if (!p) return;
        try {
            await OpenFileOrShowInFolder(p);
        } catch (err: any) {
            setError(err?.message || String(err));
        }
    };

    const openShareURL = async (url: string) => {
        const u = String(url || '').trim();
        if (!u) return;
        try {
            await OpenSystemUrl(u);
        } catch (err: any) {
            setError(err?.message || String(err));
        }
    };

    const visibilityScopeHint = (scope: string) => {
        switch (scope) {
            case 'public':
                return t('Anyone who can browse public Hub knowledge may import this share.', '任何可访问公开知识的 Hub 用户都可能导入此知识。');
            case 'hub':
                return t('Only users on the current Hub can browse and import this share.', '仅当前 Hub 用户可浏览和导入。');
            case 'tenant':
                return t('Only users in the current tenant can browse and import this share.', '仅当前租户用户可浏览和导入。');
            case 'private':
                return t('Only you can browse and import this share.', '仅你自己可浏览和导入。');
            case 'users':
                return t('Only the listed users can browse and import this share. At least one user is required.', '仅列表中的用户可浏览和导入；至少填写 1 个用户。');
            default:
                return '';
        }
    };

    const formatExportBytes = (bytes: number) => {
        if (!Number.isFinite(bytes) || bytes <= 0) return '';
        if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
        if (bytes >= 1024) return `${Math.max(1, Math.round(bytes / 1024))} KB`;
        return `${bytes} B`;
    };

    const chooseKnowledgeSnapshotImport = async () => {
        const inputPath = await SelectKnowledgeSnapshotFile();
        if (!inputPath) return;
        setExchangeForm(prev => ({ ...prev, importPath: inputPath }));
    };

    const importKnowledgeSnapshot = async (dryRun = exchangeForm.dryRun) => {
        const inputPath = exchangeForm.importPath.trim();
        if (!inputPath) {
            setError(t('Choose a knowledge snapshot before importing.', '请先选择知识库快照文件。'));
            return;
        }
        await runTask(dryRun ? 'importSnapshotDryRun' : 'importSnapshot', () => KnowledgeImportSnapshot({
            input_path: inputPath,
            dry_run: dryRun,
            overwrite: exchangeForm.overwrite,
            replace_all: exchangeForm.replaceAll,
            abort_on_error: true,
            safety_backup_redact: true,
        }), {
            refreshSources: !dryRun,
            refreshHealth: !dryRun,
            successMessage: dryRun
                ? t('Knowledge snapshot checked. Review the result before importing.', '知识库快照已检查，请确认结果后再导入。')
                : t('Knowledge snapshot imported.', '知识库快照已导入。'),
        });
    };

    const importHubShare = async (dryRun = hubImportForm.dryRun) => {
        if (!hubImportForm.shareLink.trim() && !hubImportForm.knowledgeID.trim()) {
            setError(t('Paste a share link or knowledge ID before importing.', '请先粘贴分享链接或知识 ID。'));
            return;
        }
        await runTask(dryRun ? 'importHubShareDryRun' : 'importHubShare', () => KnowledgeImportHubShare({
            hub_url: hubImportForm.hubURL.trim(),
            hub_token: hubImportForm.hubToken.trim(),
            knowledge_id: hubImportForm.knowledgeID.trim(),
            share_link: hubImportForm.shareLink.trim(),
            dry_run: dryRun,
        }), {
            refreshSources: !dryRun,
            refreshHealth: !dryRun,
            successMessage: dryRun
                ? t('Hub knowledge share checked. Review the result before importing.', 'Hub 知识分享已检查，请确认结果后再导入。')
                : t('Hub knowledge share imported.', 'Hub 知识分享已导入。'),
        });
    };

    const shareKnowledgeToHub = async () => {
        const description = hubShareForm.description.trim();
        if (!description) {
            setError(t('Knowledge description is required before sharing.', '分享前必须填写知识描述。'));
            hubShareDescriptionRef.current?.focus();
            return;
        }
        setHubShareResult(null);
        setError('');
        await runTask('shareToHub', async () => {
            const result = await KnowledgeShareToHub({
                hub_url: hubShareForm.hubURL.trim(),
                hub_token: hubShareForm.hubToken.trim(),
                title: hubShareForm.title.trim(),
                description,
                visibility_scope: hubShareForm.visibilityScope,
                visibility_users: parseLabelList(hubShareForm.visibilityUsers),
                ttl: hubShareForm.ttl,
                source_ids: selectedExportSourceIDs,
                redact_sensitive: exchangeForm.redactSensitive,
                include_disabled: hubShareForm.includeDisabled,
            });
            setHubShareResult(result || null);
            setShowHubShareDialog(false);
            void loadMyHubShares();
            return result;
        }, {
            recordResult: false,
            successMessage: t('Knowledge shared to Hub.', '知识已分享到 Hub。'),
        });
    };

    const loadContributeLibraries = async () => {
        try {
            const items = await DigitalAssetListContributableLibraries('business');
            setContributeLibraries(items || []);
        } catch {
            setContributeLibraries([]);
        }
    };

    const loadMySubmissions = async () => {
        try {
            const items = await DigitalAssetListMySubmissions();
            setMySubmissions(items || []);
        } catch {
            setMySubmissions([]);
        }
    };

    const openContributeDialog = async () => {
        setError('');
        setShowContributeDialog(true);
        await loadContributeLibraries();
        await loadMySubmissions();
    };

    const contributeKnowledgeToOrg = async () => {
        const summary = contributeForm.summary.trim();
        if (!summary) {
            setError(t('Write why this experience helps the organization.', '请写明这条经验对组织的价值。'));
            return;
        }
        if (!contributeForm.libraryID.trim()) {
            setError(t('Select a target enterprise library.', '请选择目标企业数字资产库。'));
            return;
        }
        await runTask('contributeToOrg', async () => {
            const result = await KnowledgeContributeToOrg({
                library_id: contributeForm.libraryID.trim(),
                title: contributeForm.title.trim(),
                summary,
                source_ids: selectedExportSourceIDs,
                redact_sensitive: exchangeForm.redactSensitive,
            } as any);
            setShowContributeDialog(false);
            await loadMySubmissions();
            return result;
        }, {
            recordResult: false,
            successMessage: t('Submitted to the organization. An admin will review it.', '已投稿到组织，等待管理员审批。'),
        });
    };

    const withdrawMySubmission = async (id: string) => {
        await runTask('withdrawSubmission', async () => {
            const result = await DigitalAssetWithdrawSubmission(id);
            await loadMySubmissions();
            return result;
        }, {
            recordResult: false,
            successMessage: t('Submission withdrawn.', '已撤回投稿。'),
        });
    };

    const openHubShareDialog = () => {
        setError('');
        setShowHubShareDialog(true);
    };

    const openHubKnowledgeShares = async () => {
        const hubURL = (hubShareForm.hubURL || hubShareResult?.hub_url || '').trim().replace(/\/+$/, '');
        if (!hubURL) {
            setError(t('Hub URL is required to open shared knowledge.', '需要 Hub 地址才能查看分享。'));
            return;
        }
        const token = hubShareForm.hubToken.trim();
        const tokenHash = token ? `#token=${encodeURIComponent(token)}` : '';
        await OpenSystemUrl(`${hubURL}/hub/knowledge/shares/mine${tokenHash}`);
    };

    const loadMyHubShares = useCallback(async () => {
        setMySharesAttempted(true);
        setMySharesLoading(true);
        setMySharesError('');
        try {
            const result = await KnowledgeListMyHubShares({
                hub_url: hubShareForm.hubURL.trim(),
                hub_token: hubShareForm.hubToken.trim(),
                limit: 20,
            });
            const items = Array.isArray(result?.items) ? result.items : [];
            setMyShares(items);
            setMySharesTotal(Number(result?.total || items.length || 0));
        } catch (err: any) {
            setMyShares(null);
            setMySharesTotal(0);
            setMySharesError(err?.message || String(err));
        } finally {
            setMySharesLoading(false);
        }
    }, [hubShareForm.hubURL, hubShareForm.hubToken]);

    useEffect(() => {
        if (activeTab !== 'export' || mySharesAttempted || mySharesLoading) return;
        // Auto-load once when export tab is opened (Hub URL/token may still be empty → shows error/empty).
        void loadMyHubShares();
        void loadMySubmissions();
    }, [activeTab, mySharesAttempted, mySharesLoading, loadMyHubShares]);

    const openEditMyHubShare = (share: any) => {
        const id = String(share?.knowledge_id || '').trim();
        if (!id) return;
        setEditingShareID(id);
        setEditShareForm({
            title: String(share?.title || ''),
            description: String(share?.description || ''),
            visibilityScope: String(share?.visibility_scope || 'hub'),
            visibilityUsers: '',
        });
        setMySharesError('');
    };

    const saveEditMyHubShare = async () => {
        const id = editingShareID.trim();
        const description = editShareForm.description.trim();
        if (!id) return;
        if (!description) {
            setMySharesError(t('Knowledge description is required before sharing.', '分享前必须填写知识描述。'));
            return;
        }
        setEditShareSaving(true);
        setMySharesError('');
        try {
            const updated = await KnowledgeUpdateHubShare({
                hub_url: hubShareForm.hubURL.trim(),
                hub_token: hubShareForm.hubToken.trim(),
                knowledge_id: id,
                title: editShareForm.title.trim(),
                description,
                visibility_scope: editShareForm.visibilityScope,
                visibility_users: editShareForm.visibilityScope === 'users'
                    ? parseLabelList(editShareForm.visibilityUsers)
                    : [],
            });
            setMyShares(prev => {
                if (!Array.isArray(prev)) return prev;
                return prev.map(item => String(item.knowledge_id || '') === id ? { ...item, ...updated } : item);
            });
            setEditingShareID('');
            notifySuccess(t('Share updated.', '分享已更新。'));
        } catch (err: any) {
            setMySharesError(err?.message || String(err));
        } finally {
            setEditShareSaving(false);
        }
    };

    const deleteMyHubShare = async (knowledgeID: string) => {
        const id = String(knowledgeID || '').trim();
        if (!id) return;
        setConfirmDialog({
            show: true,
            title: t('Delete share', '删除分享'),
            message: t(
                'After deletion the share link can no longer be imported. Your local knowledge base is not deleted.',
                '删除后，分享链接将不可再导入，但不会删除你本地知识库中的内容。',
            ),
            onConfirm: async () => {
                setConfirmDialog(prev => ({ ...prev, show: false }));
                setMySharesError('');
                try {
                    await KnowledgeDeleteHubShare({
                        hub_url: hubShareForm.hubURL.trim(),
                        hub_token: hubShareForm.hubToken.trim(),
                        knowledge_id: id,
                    });
                    notifySuccess(t('Share deleted.', '分享已删除。'));
                    await loadMyHubShares();
                } catch (err: any) {
                    setMySharesError(err?.message || String(err));
                }
            },
        });
    };

    const visibilityLabel = (scope: string) => {
        switch (String(scope || '').toLowerCase()) {
            case 'public': return t('Public internet', '全网公开');
            case 'hub': return t('This Hub public', '本 Hub 公开');
            case 'tenant': return t('Tenant public', '本租户公开');
            case 'private': return t('Only me', '仅自己');
            case 'users': return t('User list', '用户列表可见');
            default: return scope || '-';
        }
    };

    const truncateShareDescription = (text: string, max = 80) => {
        const s = String(text || '').trim();
        if (!s) return '';
        const runes = Array.from(s);
        return runes.length > max ? `${runes.slice(0, max).join('')}…` : s;
    };

    const openKnowledgeSyncCardStore = async () => {
        const storeURL = buildHubCardStoreURL(syncForm.hubURL, syncForm.tenantID, syncForm.email, syncForm.hubToken, syncForm.hubCenterURL, syncForm.hubID, undefined, syncForm.tenantName);
        if (!storeURL) {
            setError(t('Hub URL is required to open the maclaw service card store.', '需要 Hub 地址才能打开 maclaw 服务卡商店。'));
            return;
        }
        await OpenSystemUrl(storeURL);
    };

    const syncPayload = () => ({
        hub_url: syncForm.hubURL.trim(),
        hub_token: syncForm.hubToken.trim(),
        tenant_id: syncForm.tenantID.trim(),
        email: syncForm.email.trim(),
        password: syncForm.password,
        conflict_strategy: syncForm.conflictStrategy,
    });

    const normalizeSyncStatusWithLocalService = (status: any, serviceStatus = hubLLMServiceStatus) => {
        if (!status || typeof status !== 'object') return status || null;
        if (!knowledgeSyncLocalOfficialActive(serviceStatus)) return status;
        return {
            ...status,
            service_status: 'official_active',
            readonly_reason: '',
            retention_days: 0,
            limit_bytes: 500 * 1024 * 1024,
            expires_at: '',
            message: t('maclaw official service is active: sync data has no fixed expiry while the service is valid, with a 500MB server space limit.', 'maclaw 官方服务有效中：同步数据不设固定有效期，服务器空间上限 500MB。'),
        };
    };

    const refreshKnowledgeSyncStatus = async () => {
        await runTask('syncStatus', async () => {
            const [result, serviceStatus] = await Promise.all([
                KnowledgeSyncStatus(syncPayload()),
                GetHubLLMServiceStatus().catch(() => null),
            ]);
            setHubLLMServiceStatus(serviceStatus || null);
            const normalized = normalizeSyncStatusWithLocalService(result, serviceStatus);
            setSyncStatus(normalized || null);
            return normalized;
        }, { successMessage: false, recordResult: false });
    };

    const loadEnterpriseLibraries = async (opts?: { quiet?: boolean }) => {
        const quiet = !!opts?.quiet;
        const run = async () => {
            const [libs, status] = await Promise.all([
                EnterpriseKnowledgeListLibraries(),
                EnterpriseSyncStatus().catch(() => null),
            ]);
            setEnterpriseLibraries(Array.isArray(libs) ? libs : []);
            setEnterpriseSyncStatus(status || null);
            setEnterpriseLoaded(true);
            return libs;
        };
        if (quiet) {
            try {
                await run();
            } catch (err: any) {
                setError(err?.message || String(err));
                setEnterpriseLibraries([]);
                setEnterpriseLoaded(true);
            }
            return;
        }
        await runTask('enterpriseList', run, { successMessage: false, recordResult: false });
    };

    const toggleEnterpriseLibraryUserSync = async (lib: EnterpriseLibrary, enabled: boolean) => {
        const id = String(lib.library_id || '').trim();
        if (!id) return;
        await runTask(`enterpriseUserSync:${id}`, async () => {
            await EnterpriseKnowledgeSetLibraryUserSync(id, enabled);
            setEnterpriseLibraries(prev => (prev || []).map(item => (
                item.library_id === id ? { ...item, user_sync_enabled: enabled } : item
            )));
            notifySuccess(enabled
                ? t('Digital-asset sync enabled.', '已开启该数字资产同步。')
                : t('Digital-asset sync disabled.', '已禁止该数字资产同步。'));
            return true;
        }, { successMessage: false, recordResult: false });
    };

    const purgeEnterpriseLibrary = async (lib: EnterpriseLibrary) => {
        const id = String(lib.library_id || '').trim();
        if (!id || busyRef.current || enterprisePurgeInFlightRef.current) return;
        const name = lib.name || id;
        setConfirmDialog({
            show: true,
            title: t('Purge local cache', '清除本地缓存'),
            message: t(
                `Permanently delete local cache for "${name}"? It will only return after the next Hub sync.`,
                `将永久删除「${name}」的本地缓存，仅在下次 Hub 同步后重新拉取。确认清除？`,
            ),
            onConfirm: () => {
                if (busyRef.current || enterprisePurgeInFlightRef.current) return;
                enterprisePurgeInFlightRef.current = true;
                setEnterprisePurgePending(true);
                void runTask(`enterprisePurge:${id}`, async () => {
                    try {
                        await EnterprisePurgeRevokedLibrary(id);
                        setEnterpriseLibraries(prev => (prev || []).filter(item => item.library_id !== id));
                        notifySuccess(t('Digital-asset cache purged.', '已清除该数字资产本地缓存。'));
                        return true;
                    } finally {
                        enterprisePurgeInFlightRef.current = false;
                        setEnterprisePurgePending(false);
                        setConfirmDialog(prev => ({ ...prev, show: false }));
                    }
                }, { successMessage: false, recordResult: false });
            },
        });
    };

    const runEnterpriseSyncNow = async () => {
        await runTask('enterpriseSyncNow', async () => {
            const status = await EnterpriseSyncNow();
            setEnterpriseSyncStatus(status || null);
            const libs = await EnterpriseKnowledgeListLibraries();
            setEnterpriseLibraries(Array.isArray(libs) ? libs : []);
            setEnterpriseLoaded(true);
            const syncView = status as unknown as EnterpriseSyncStatusView | null;
            if (syncView?.last_error || syncView?.last_outcome === 'skipped_no_credentials' || syncView?.last_outcome === 'skipped_tenant_sync_disabled') {
                const fallback = syncView?.last_outcome === 'skipped_tenant_sync_disabled'
                    ? t('Tenant digital-asset sync is disabled in Hub.', 'Hub 已关闭租户数字资产同步。')
                    : t('Hub connection credentials are missing.', '缺少 Hub 连接凭据。');
                throw new Error(String(syncView?.last_error || fallback));
            }
            notifySuccess(t('Digital-asset sync finished.', '企业数字资产同步已完成。'));
            return status;
        }, { successMessage: false, recordResult: false });
    };

    const setEnterpriseSyncPaused = async (paused: boolean) => {
        await runTask('enterprisePause', async () => {
            await EnterpriseSetSyncPaused(paused);
            const status = await EnterpriseSyncStatus();
            setEnterpriseSyncStatus(status || null);
            notifySuccess(paused
                ? t('Digital-asset auto-sync paused.', '已暂停数字资产自动同步。')
                : t('Digital-asset auto-sync resumed.', '已恢复数字资产自动同步。'));
            return status;
        }, { successMessage: false, recordResult: false });
    };

    const enterpriseOutcomeLabel = (outcome?: string) => {
        switch (String(outcome || '').trim()) {
            case 'completed': return t('Completed', '已完成');
            case 'failed': return t('Failed', '失败');
            case 'skipped_no_credentials': return t('Skipped: credentials missing', '未执行：缺少 Hub 凭据');
            case 'skipped_feature_disabled': return t('Skipped: feature disabled on Hub', '未执行：Hub 未启用该功能');
			case 'skipped_tenant_sync_disabled': return t('Skipped: tenant sync disabled', '未执行：租户已关闭数字资产同步');
            case 'running': return t('Running', '运行中');
            default: return outcome || '—';
        }
    };

    const ensureKnowledgeSyncCanWrite = (latestStatus: any) => {
        if (String(latestStatus?.service_status || '') === 'official_expired') {
            throw new Error(t('Upload failed: maclaw official service has expired. Renew maclaw official service before updating sync data.', '上传失败：当前服务已过期，请续费 maclaw 官方服务后再更新同步数据。'));
        }
    };

    const uploadKnowledgeSyncPackage = async (latestStatus: any, verifyExistingPassword: boolean, serviceStatus = hubLLMServiceStatus) => {
        ensureKnowledgeSyncCanWrite(latestStatus);
        if (latestStatus?.has_package && verifyExistingPassword) {
            await KnowledgeSyncVerifyPassword(syncPayload());
        } else if (!latestStatus?.has_package && syncForm.password !== syncForm.passwordConfirm) {
            throw new Error(t('The two sync passwords do not match.', '两次输入的同步密码不一致。'));
        }
        const result = await KnowledgeSyncUpload(syncPayload());
        const normalized = normalizeSyncStatusWithLocalService(result, serviceStatus);
        setSyncStatus(normalized || null);
        return normalized;
    };

    const syncKnowledgeNow = async () => {
        if (!syncForm.password.trim()) {
            setError(t('Enter the sync password before syncing. Hub never stores this password.', '同步前请输入同步密码。Hub 不会保存该密码。'));
            return;
        }
        if (syncReadonly && !knowledgeSyncLocalOfficialActive(hubLLMServiceStatus)) {
            setError(t('Upload failed: maclaw official service has expired. Renew maclaw official service before updating sync data.', '上传失败：当前服务已过期，请续费 maclaw 官方服务后再更新同步数据。'));
            return;
        }
        await runTask('syncNow', async () => {
            setSyncConflictResult(null);
            const [remoteStatus, serviceStatus] = await Promise.all([
                KnowledgeSyncStatus(syncPayload()),
                GetHubLLMServiceStatus().catch(() => null),
            ]);
            setHubLLMServiceStatus(serviceStatus || null);
            const latestStatus = normalizeSyncStatusWithLocalService(remoteStatus, serviceStatus);
            setSyncStatus(latestStatus || null);
            ensureKnowledgeSyncCanWrite(latestStatus);
            if (!latestStatus?.has_package) {
                const uploadResult = await uploadKnowledgeSyncPackage(latestStatus, false, serviceStatus);
                notifySuccess(t('Knowledge sync completed.', '知识库同步完成。'));
                return uploadResult;
            }
            await KnowledgeSyncVerifyPassword(syncPayload());
            const checkResult = await KnowledgeSyncDownload({ ...syncPayload(), conflict_strategy: 'check' });
            setSyncStatus(normalizeSyncStatusWithLocalService(checkResult || latestStatus, serviceStatus) || null);
            if (checkResult?.requires_resolution) {
                setSyncConflictResult(checkResult);
                notifySuccess(t('Knowledge sync checked. Resolve conflicts to continue syncing.', '已检查同步内容，请先处理冲突后继续同步。'));
                return checkResult;
            }
            await KnowledgeSyncDownload({ ...syncPayload(), conflict_strategy: 'import' });
            const uploadResult = await KnowledgeSyncUpload(syncPayload());
            setSyncStatus(normalizeSyncStatusWithLocalService(uploadResult, serviceStatus) || null);
            notifySuccess(t('Knowledge sync completed.', '知识库同步完成。'));
            return uploadResult;
        }, {
            refreshSources: true,
            refreshHealth: true,
            successMessage: false,
            recordResult: false,
        });
    };

    const resolveKnowledgeSyncAndContinue = async (conflictStrategy: 'skip' | 'import') => {
        if (!syncForm.password.trim()) {
            setError(t('Enter the sync password before syncing. Hub never stores this password.', '同步前请输入同步密码。Hub 不会保存该密码。'));
            return;
        }
        await runTask('syncResolve', async () => {
            const serviceStatus = await GetHubLLMServiceStatus().catch(() => hubLLMServiceStatus);
            setHubLLMServiceStatus(serviceStatus || null);
            const latestStatus = normalizeSyncStatusWithLocalService(syncStatus, serviceStatus);
            ensureKnowledgeSyncCanWrite(latestStatus);
            await KnowledgeSyncVerifyPassword(syncPayload());
            const importResult = await KnowledgeSyncDownload({ ...syncPayload(), conflict_strategy: conflictStrategy });
            setSyncStatus(normalizeSyncStatusWithLocalService(importResult, serviceStatus) || null);
            const uploadResult = await KnowledgeSyncUpload(syncPayload());
            setSyncStatus(normalizeSyncStatusWithLocalService(uploadResult, serviceStatus) || null);
            setSyncConflictResult(null);
            return uploadResult;
        }, {
            refreshSources: true,
            refreshHealth: true,
            successMessage: t('Knowledge sync completed.', '知识库同步完成。'),
            recordResult: false,
        });
    };

    const deleteKnowledgeSync = async () => {
        await runTask('syncDelete', async () => {
            const result = await KnowledgeSyncDelete(syncPayload());
            setSyncStatus(result || null);
            return result;
        }, {
            successMessage: t('Cloud sync package deleted.', '云端同步包已删除。'),
            recordResult: false,
        });
    };

    const toggleExportSource = (sourceID?: string) => {
        const id = String(sourceID || '').trim();
        if (!id) return;
        setExportSelection(prev => ({ ...prev, [id]: !prev[id] }));
    };

    const setExportGroupSelection = (group: ExportSourceGroup, selected: boolean) => {
        setExportSelection(prev => {
            const next = { ...prev };
            for (const source of group.sources) {
                const id = String(source.id || '').trim();
                if (id) next[id] = selected;
            }
            return next;
        });
    };

    const clearExportSelection = () => setExportSelection({});

    const copyText = async (value: string) => {
        const text = String(value || '').trim();
        if (!text) return;
        try {
            await navigator.clipboard.writeText(text);
            notifySuccess(t('Copied.', '已复制。'));
        } catch {
            setError(t('Copy failed. Select and copy the link manually.', '复制失败，请手动选择并复制链接。'));
        }
    };

    const loadSources = async () => {
        // Loading the list is browsing, not an operation: no toast, no "Last Operation" entry.
        await runTask('sources', async () => {
            const nextSources = await refreshSourceList();
            return { count: nextSources.length };
        }, { successMessage: false, recordResult: false });
    };

    // Auto-load the sources list when entering the tab and after each filter
    // change, so the panel never dead-ends behind a manual "Load Sources"
    // click. The request stays quiet so the manual button and its busy state
    // remain in the user's control; failures keep manual retry working
    // without a retry loop. Debounced because every keystroke in the filter
    // fields changes the payload; the payload key is consumed only when the
    // request actually starts so a cancelled debounce can still retry later.
    const sourcesAutoLoadPayloadRef = useRef('');
    const [sourcesAutoLoading, setSourcesAutoLoading] = useState(false);
    useEffect(() => {
        if (activeTab !== 'sources') return;
        const payloadKey = JSON.stringify(sourcePayload);
        if (sourcesAutoLoadPayloadRef.current === payloadKey) return;
        setSourcesAutoLoading(true);
        const timer = window.setTimeout(() => {
            sourcesAutoLoadPayloadRef.current = payloadKey;
            void (async () => {
                try {
                    await refreshSourceList();
                } catch (err: any) {
                    setError(err?.message || String(err));
                } finally {
                    setSourcesAutoLoading(false);
                }
            })();
        }, 400);
        return () => {
            window.clearTimeout(timer);
            setSourcesAutoLoading(false);
        };
    }, [activeTab, sourcePayload]);

    // Source previews deliberately render persisted knowledge nodes rather than
    // reopening a local document. This makes the GUI show the exact bounded
    // content that was indexed (including explicitly enabled OfficeRead
    // Markdown), while keeping attachment/chat reads on their text-only path.
    const previewSourceNodes = async (source: Source) => {
        const sourceID = String(source.id || '').trim();
        if (!sourceID) return;
        const requestID = sourcePreviewRequestRef.current + 1;
        sourcePreviewRequestRef.current = requestID;
        setSourcePreview(null);
        await runTask('sourcePreview', async () => {
            const nodes = await KnowledgePreviewNodesBySource(sourceID, 100);
            const safeNodes = Array.isArray(nodes) ? nodes : [];
            if (sourcePreviewRequestRef.current === requestID) {
                setSourcePreview({
                    sourceID,
                    sourceKind: String(source.kind || '').trim().toLowerCase(),
                    title: String(source.title || source.relative_path || source.uri || sourceID),
                    nodes: safeNodes,
                });
            }
            return { source_id: sourceID, nodes: safeNodes.length };
        }, { successMessage: false, recordResult: false });
    };

    const loadStructuredCatalog = async () => {
        await runTask('structuredCatalog', async () => {
            const payload: any = {
                limit: 500,
                include_disabled: searchForm.includeDisabled,
            };
            if (searchForm.sourceID.trim()) payload.source_ids = [searchForm.sourceID.trim()];
            if (structuredSearchForm.sheetName.trim()) payload.sheet_names = [structuredSearchForm.sheetName.trim()];
            const result = await KnowledgeStructuredCatalog(payload);
            setStructuredCatalog(result || null);
            return { tables: result?.count || 0 };
        }, { successMessage: false, recordResult: false });
    };

    const saveText = async () => {
        if (!textForm.text.trim()) {
            setError(t('Text is required.', '请输入文本内容。'));
            return;
        }
        const result = await runTask('saveText', () => KnowledgeSaveText({
            text: textForm.text,
            title: textForm.title.trim(),
            kind: 'text',
            topic_hint: textForm.topicHint.trim(),
            save_scope: textForm.saveScope,
            distill_mode: textForm.distillMode,
            labels: parseLabelList(textForm.labels),
            auto_labels: true,
        } as knowledge.TextSaveRequest), { refreshSources: true, refreshHealth: true, successMessage: false, recordResult: false });
        if (result) {
            if (result.save_status === 'duplicate') {
                notifySuccess(t('Content already exists in knowledge base (updated).', '内容已存在于知识库中（已更新）。'));
            } else {
                notifySuccess(t('Text saved to knowledge base successfully.', '文本已成功保存到知识库。'));
            }
        }
    };

    const saveURLs = async () => {
        const urls = parseURLBatch(urlForm.urls);
        if (!urls.length) {
            setError(t('At least one URL is required.', '请输入至少一个 URL。'));
            return;
        }
        const result = await runTask('saveURLs', () => urls.length === 1
            ? KnowledgeSaveURL(urls[0], urlForm.saveScope, urlForm.topicHint.trim(), urlForm.distillMode, parseLabelList(urlForm.labels), urlForm.autoLabels)
            : KnowledgeSaveURLs(urls, urlForm.saveScope, urlForm.topicHint.trim(), urlForm.distillMode, parseLabelList(urlForm.labels), urlForm.autoLabels), { refreshSources: true, refreshHealth: true, successMessage: false, recordResult: false });
        if (result) {
            if (urls.length === 1) {
                // Single URL: result is a Source with save_status
                if (result.save_status === 'duplicate') {
                    notifySuccess(t('URL already exists in knowledge base (updated).', 'URL 已存在于知识库中（已更新）。'));
                } else {
                    notifySuccess(t('URL saved to knowledge base successfully.', 'URL 已成功保存到知识库。'));
                }
            } else {
                // Batch URLs: result is URLBatchSaveResult with duplicates count
                const saved = result.saved || 0;
                const duplicates = result.duplicates || 0;
                const skipped = result.skipped || 0;
                const failed = result.failed || 0;
                const fresh = saved - duplicates;
                let msg = '';
                if (saved === 0 && skipped > 0) {
                    msg = t(`All ${skipped} URL(s) were duplicates in this batch (skipped).`, `本批次中全部 ${skipped} 个 URL 重复（已跳过）。`);
                } else if (duplicates > 0 && fresh === 0) {
                    msg = t(`All ${duplicates} URL(s) already exist in knowledge base (updated).`, `全部 ${duplicates} 个 URL 已存在于知识库中（已更新）。`);
                } else if (duplicates > 0) {
                    msg = t(`${fresh} URL(s) saved, ${duplicates} already existed (updated).`, `${fresh} 个 URL 已保存，${duplicates} 个已存在（已更新）。`);
                } else {
                    msg = t(`${saved} URL(s) saved to knowledge base successfully.`, `${saved} 个 URL 已成功保存到知识库。`);
                }
                if (failed > 0) {
                    msg += t(` ${failed} failed.`, ` ${failed} 个失败。`);
                }
                notifySuccess(msg);
            }
        }
    };

    const chooseFiles = async () => {
        await runTask('chooseFiles', async () => {
            const files = await SelectKnowledgeFiles();
            setSelectedFiles(Array.isArray(files) ? files : []);
            return { files: Array.isArray(files) ? files.length : 0 };
        }, { successMessage: false, recordResult: false });
    };

    const importFiles = async () => {
        if (!selectedFiles.length) {
            setError(t('Select files before importing.', '请先选择文件。'));
            return;
        }
        await runTask('importFiles', () => KnowledgeImportFiles(importPayload(), selectedFiles), { refreshSources: true, refreshHealth: true });
    };

    const chooseDirectory = async () => {
        await runTask('chooseDirectory', async () => {
            const directory = await SelectKnowledgeDirectory();
            if (directory) setFileForm(form => ({ ...form, directory }));
            return { directory };
        }, { successMessage: false, recordResult: false });
    };

    const startDirectoryImport = async () => {
        if (!fileForm.directory.trim()) {
            setError(t('Select a directory before importing.', '请先选择目录。'));
            return;
        }
        await runTask('importDirectory', async () => {
            const job = await KnowledgeStartImportDirectory(importPayload());
            setImportJob(job || null);
            return job;
        }, { refreshSources: true, refreshHealth: true });
    };

    const loadSearchResults = async (form = searchFormRef.current) => {
        const requestId = ++searchRequestRef.current;
        const payload: any = {
            limit: normalizeKnowledgeSourceLimit(form.limit, 20, 200),
            include_disabled: form.includeDisabled,
        };
        let results: any[] = [];
        let facetResult: any = null;
        if (searchModeRef.current === 'structured') {
            applyKnowledgeStructuredSearchPayload(payload, { ...form, ...structuredSearchFormRef.current });
            results = await KnowledgeSearchStructured(payload);
        } else if (searchModeRef.current === 'images') {
            payload.query = form.query.trim();
            applyKnowledgeSearchFilterPayload(payload, form);
            results = await KnowledgeSearchImages(payload);
        } else {
            payload.query = form.query.trim();
            applyKnowledgeSearchFilterPayload(payload, form);
            [results, facetResult] = await Promise.all([
                KnowledgeSearch(payload),
                KnowledgeSearchFacets(payload),
            ]);
        }
        if (requestId !== searchRequestRef.current) return { count: Array.isArray(results) ? results.length : 0 };
        setSearchResults(Array.isArray(results) ? results : []);
        setFacets(facetResult || null);
        return { count: Array.isArray(results) ? results.length : 0 };
    };
    loadSearchResultsRef.current = loadSearchResults;
    const requestPanelSearch = (form: typeof searchForm) => runTask('search', () => loadSearchResultsRef.current(form), { successMessage: false, recordResult: false });
    runPanelSearchRef.current = requestPanelSearch;
    const isSearchBlockingBusy = (name: string) => !!name && name !== 'search' && name !== 'structuredCatalog';

    const commitSearchForm = (patch: Partial<typeof searchForm>) => {
        const next = { ...searchFormRef.current, ...patch };
        searchFormRef.current = next;
        setSearchForm(next);
        return next;
    };

    const commitSearchFilters = (next: typeof searchForm, reload: boolean) => {
        searchFormRef.current = next;
        setSearchForm(next);
        if (!reload) return;
        if (isSearchBlockingBusy(busyRef.current)) return;
        if (!knowledgeSearchShouldReload(searchModeRef.current, next.query, structuredSearchFormRef.current)) return;
        void requestPanelSearch(next);
    };

    const runSearch = async () => {
        const form = searchFormRef.current;
        if (!knowledgeSearchShouldReload(searchModeRef.current, form.query, structuredSearchFormRef.current)) {
            setError(searchModeRef.current === 'structured'
                ? t('Enter a query or at least one table column filter.', '请输入问题，或至少填写一个表格列筛选条件。')
                : t('Search query is required.', '请输入搜索问题。'));
            return;
        }
        if (isSearchBlockingBusy(busyRef.current)) return;
        await requestPanelSearch(form);
    };

    const applySearchFacet = (group: KnowledgeSearchFacetGroup, value: string) => {
        if (isSearchBlockingBusy(busyRef.current)) return;
        commitSearchFilters(toggleKnowledgeSearchFacet(searchFormRef.current, group, value), true);
    };

    const changeSearchMode = (mode: 'semantic' | 'structured' | 'images') => {
        if (searchModeRef.current === mode) return;
        searchModeRef.current = mode;
        setSearchMode(mode);
        if (isSearchBlockingBusy(busyRef.current)) return;
        if (!knowledgeSearchShouldReload(mode, searchFormRef.current.query, structuredSearchFormRef.current)) return;
        void requestPanelSearch(searchFormRef.current);
    };

    const commitStructuredForm = (patch: Partial<typeof structuredSearchForm>) => {
        const next = { ...structuredSearchFormRef.current, ...patch };
        structuredSearchFormRef.current = next;
        setStructuredSearchForm(next);
    };

    const onSearchEnter = (event: { key: string; preventDefault: () => void; isComposing?: boolean; nativeEvent?: { isComposing?: boolean; keyCode?: number }; keyCode?: number }) => {
        if (event.key !== 'Enter') return;
        if (event.isComposing || event.nativeEvent?.isComposing || event.keyCode === 229 || event.nativeEvent?.keyCode === 229) return;
        event.preventDefault();
        void runSearch();
    };

    const onSearchModeKeyDown = (event: { key: string; preventDefault: () => void; currentTarget: HTMLElement }) => {
        if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft' && event.key !== 'ArrowDown' && event.key !== 'ArrowUp') return;
        event.preventDefault();
        const order: Array<'semantic' | 'structured' | 'images'> = ['semantic', 'structured', 'images'];
        const curIdx = order.indexOf(searchModeRef.current);
        const step = (event.key === 'ArrowLeft' || event.key === 'ArrowUp') ? -1 : 1;
        const next = order[(curIdx + step + order.length) % order.length];
        changeSearchMode(next);
        event.currentTarget.querySelector<HTMLElement>(`[role="radio"][data-mode="${next}"]`)?.focus();
    };

    const searchFiltersLocked = isSearchBlockingBusy(busy);

    const loadQuality = async () => {
        await runTask('quality', async () => {
            const [report, plan] = await Promise.all([
                KnowledgeSourceQualityReport(qualityPayload),
                KnowledgeSourceQualityMaintenancePlan(qualityPayload),
            ]);
            setQualityReport(report || null);
            setQualityPlan(plan || null);
            return { sources: report?.count || 0, actions: plan?.count || plan?.actions?.length || 0 };
        }, { successMessage: false, recordResult: false });
    };

    const executeQualityAction = async (action?: SourceQualityMaintenanceAction) => {
        const payload = action
            ? knowledgeHealthActionExecutionPayload(qualityPayload, action, qualityOptions)
            : {
                filter: qualityPayload,
                policy: qualityOptions.policy,
                dry_run: qualityOptions.dryRun,
                distill_mode: qualityOptions.distillMode,
                max_sources_per_action: normalizeKnowledgeSourceLimit(qualityOptions.maxSourcesPerAction, 100, 5000),
                allow_sensitive_disable: qualityOptions.allowSensitiveDisable,
                allow_duplicate_suppression: qualityOptions.allowDuplicateSuppression,
            };
        if (!payload) return;
        await runTask('executeQuality', async () => {
            const result = await KnowledgeExecuteSourceQualityMaintenancePlan(payload as knowledge.SourceQualityMaintenanceExecuteRequest);
            setExecutionResult(result || null);
            setExecutionContext({ source: action ? 'quality_action' : 'quality_plan', action: action?.kind || 'all_actions', dryRun: qualityOptions.dryRun });
            return result;
        }, { refreshSources: true, refreshHealth: true });
    };

    const toggleSource = async (source: Source) => {
        if (!source.id) return;
        const isDisabled = String(source.status || '').toLowerCase() === 'disabled';
        await runTask(isDisabled ? 'enableSource' : 'disableSource', () => isDisabled ? KnowledgeEnableSource(source.id || '') : KnowledgeDisableSource(source.id || ''), { refreshSources: true, refreshHealth: true, recordResult: false });
    };

    const deleteSource = async (source: Source) => {
        if (!source.id) return;
        setConfirmDialog({
            show: true,
            title: t('Delete Source', '删除来源'),
            message: t('Delete this knowledge source?', '确定删除这个知识来源？'),
            onConfirm: async () => {
                setConfirmDialog(prev => ({ ...prev, show: false }));
                await runTask('deleteSource', () => KnowledgeDeleteSource(source.id || ''), { refreshSources: true, refreshHealth: true, recordResult: false });
            },
        });
    };

    const deleteSearchFragment = (result: SearchResult) => {
        if (!knowledgeSearchFragmentDeletable(result) || busy || busyRef.current || fragmentDeleteInFlightRef.current) return;
        setConfirmDialog({
            show: true,
            title: t('Delete fragment', '删除片段'),
            message: t('This fragment will be deleted.', '将删除该段内容'),
            onConfirm: async () => {
                if (busyRef.current || fragmentDeleteInFlightRef.current) return;
                fragmentDeleteInFlightRef.current = true;
                setConfirmDialog(prev => ({ ...prev, show: false }));
                try {
                    await runTask('deleteFragment', async () => {
                        const deletedNodeIDs = await KnowledgeDeleteFragment(knowledgeSearchFragmentPayload(result) as knowledge.SearchResult);
                        setSearchResults(prev => prev.filter(item => !knowledgeSearchFragmentMatchesDeleted(item, result, Array.isArray(deletedNodeIDs) ? deletedNodeIDs : [])));
                        if (knowledgeSearchShouldReload(searchModeRef.current, searchFormRef.current.query, structuredSearchFormRef.current)) {
                            try {
                                await loadSearchResults(searchFormRef.current);
                            } catch {
                                // Keep the optimistic removal if a follow-up search fails.
                            }
                        }
                        return { ok: true };
                    }, {
                        successMessage: t('Fragment deleted.', '该段内容已删除。'),
                    });
                } finally {
                    fragmentDeleteInFlightRef.current = false;
                }
            },
        });
    };

    const handleClearAll = async () => {
        setConfirmDialog({
            show: true,
            title: t('Clear All', '清除全部'),
            message: t('This will permanently delete ALL knowledge base content (all imported documents, URLs, cards, facts). This cannot be undone.\n\nAre you sure?',
                '此操作将永久删除知识库中的所有内容（所有导入的文档、URL、卡片、事实），且无法恢复。\n\n确定要继续吗？'),
            onConfirm: () => {
                setConfirmDialog({
                    show: true,
                    title: t('Final Confirmation', '最终确认'),
                    message: t('FINAL CONFIRMATION: All knowledge base data will be permanently erased. Proceed?',
                        '最终确认：知识库所有数据将被永久清除。确认执行？'),
                    onConfirm: async () => {
                        setConfirmDialog(prev => ({ ...prev, show: false }));
                        await runTask('clearAll', async () => {
                            await KnowledgeClearAll();
                            return { ok: true };
                        }, { refreshSources: true, refreshHealth: true });
                    },
                });
            },
        });
    };

    useEffect(() => {
        const snapshot = knowledgeImportGlobal?.job;
        if (!snapshot?.id) return;
        setImportJob(prev => mergeKnowledgeImportJobSnapshot(prev, snapshot) || snapshot);
    }, [knowledgeImportGlobal?.job]);

    const refreshedImportJobRef = useRef('');
    useEffect(() => {
        const id = String(importJob?.id || '').trim();
        const status = String(importJob?.status || '').toLowerCase();
        if (!id || (status !== 'completed' && status !== 'failed')) return;
        const key = `${id}:${status}`;
        if (refreshedImportJobRef.current === key) return;
        refreshedImportJobRef.current = key;
        setOperationResult(importJob);
        void refreshSourceList();
        void refresh();
    }, [importJob?.id, importJob?.status, sourcePayload]);

    useEffect(() => {
        if (searchMode !== 'structured' || structuredCatalog) return;
        void loadStructuredCatalog();
    }, [searchMode, structuredCatalog]);

    const hubShareSourceSummary = (hubShareResult?.source_summary || hubShareResult?.raw?.source_summary || {}) as Record<string, any>;
    const hubShareWarnings = Array.isArray(hubShareSourceSummary.warnings)
        ? hubShareSourceSummary.warnings.map((item: any) => String(item || '').trim()).filter(Boolean)
        : [];
    const hubShareContentSources = Number(hubShareResult?.content_sources || hubShareSourceSummary.content_sources || 0);
    const formatSyncBytes = (value: any) => {
        const bytes = Number(value || 0);
        if (!Number.isFinite(bytes) || bytes <= 0) return '-';
        if (bytes >= 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
        return `${Math.max(1, Math.round(bytes / 1024))} KB`;
    };
    const syncServiceStatus = String(syncStatus?.service_status || 'normal');
    const syncReadonly = syncServiceStatus === 'official_expired' && !knowledgeSyncLocalOfficialActive(hubLLMServiceStatus);
    const syncMessage = syncStatus?.message || (syncReadonly
        ? t('maclaw official service has expired: you can still download existing sync data, but cannot upload a new version. If service is not restored for 7 consecutive days, sync data will be deleted automatically.', 'maclaw 官方服务已过期：你仍可下载已有同步数据，但无法上传新版本。若连续 7 天未恢复服务，同步数据将自动删除。')
        : syncServiceStatus === 'official_active'
            ? t('maclaw official service is active: sync data has no fixed expiry while the service is valid, with a 500MB server space limit.', 'maclaw 官方服务有效中：同步数据不设固定有效期，服务器空间上限 500MB。')
            : t('Temporary sync: sync data is deleted after 7 days, with a 100MB server space limit. Upgrade maclaw official service for 500MB and no fixed expiry while valid.', '当前为临时同步：同步数据将在 7 天后自动删除，服务器空间上限 100MB。升级 maclaw 官方服务后，可获得 500MB 同步空间，并在服务有效期内不设固定有效期。'));
    const syncExpiryLine = syncStatus?.expires_at
        ? `${t('Expires', '到期时间')}: ${syncStatus.expires_at}`
        : syncStatus?.has_package && syncServiceStatus === 'official_active'
            ? t('No fixed expiry while official service is valid.', '官方服务有效期内不设固定有效期。')
            : syncStatus?.has_package && syncReadonly
                ? t('Download is still available now. Renew within 7 days to keep update capability and avoid automatic deletion.', '当前仍可下载。请在 7 天内续费以恢复更新能力并避免自动删除。')
                : syncStatus?.has_package
                    ? t('Temporary package expires 7 days after upload.', '临时同步包会在上传 7 天后到期。')
                    : t('No cloud sync package yet.', '暂无云端同步包。');
    const lastOperationIsQuality = !!executionResult && operationResult === executionResult;
    const lastOperationIsJob = !!importJob && operationResult?.id === importJob.id && !lastOperationIsQuality;
    const operationSummaryModel = !lastOperationIsQuality && !lastOperationIsJob
        ? knowledgeOperationResultSummaryModel(operationResult)
        : null;

    const importJobRunning = !!importJob && ['running', 'queued', 'pending'].includes(String(importJob.status || '').toLowerCase());
    const healthTone: 'ok' | 'warning' | 'error' | 'neutral' = summary?.status === 'ok'
        ? 'ok'
        : summary?.status === 'warning'
            ? 'warning'
            : summary?.status === 'error'
                ? 'error'
                : 'neutral';

    return (
        <>
        <section className="knowledge-panel">
            <div className="knowledge-panel-header">
                {/* No in-page title: the top header already shows MaClaw 知识库. */}
                <p className="knowledge-panel-subtitle">{t('Ingest, search, inspect, and maintain local knowledge sources.', '导入、检索、查看并维护本地知识来源。')}</p>
                <div className="knowledge-panel-actions">
                    {summary?.status ? (
                        <span className="knowledge-header-status" data-tone={healthTone}>
                            <span className="knowledge-status-dot" aria-hidden="true" />
                            <span>{knowledgeOptionDisplayLabel('health_status', summary.status, t)} · {summary.score ?? 0}</span>
                        </span>
                    ) : null}
                    <button type="button" className="knowledge-button knowledge-button--secondary" onClick={refresh} disabled={loading}>
                        {loading ? t('Refreshing...', '刷新中...') : t('Refresh', '刷新')}
                    </button>
                </div>
            </div>
            {error ? <div className="knowledge-alert knowledge-alert--error">{error}</div> : null}

            <div className="knowledge-workspace">
                <nav
                    className="knowledge-nav"
                    role="tablist"
                    aria-orientation="vertical"
                    aria-label={t('Knowledge sections', '知识库分区')}
                    onKeyDown={onKnowledgeNavKeyDown}
                    onPointerDown={onKnowledgeNavPointerDown}
                >
                    {knowledgeTabGroups.map(group => (
                        <div key={group.id} className="knowledge-nav-group">
                            <div className="knowledge-nav-group__label">{group.label}</div>
                            <div className="knowledge-nav-group__items">
                                {group.tabs.map(tab => {
                                    const hasAttention = (tab.id === 'quality' && (summary?.actions || []).length > 0)
                                        || (tab.id === 'ingest' && importJobRunning);
                                    return (
                                        <button
                                            key={tab.id}
                                            id={`knowledge-tab-${tab.id}`}
                                            className="knowledge-nav-item"
                                            data-active={activeTab === tab.id ? 'true' : undefined}
                                            type="button"
                                            role="tab"
                                            aria-selected={activeTab === tab.id}
                                            aria-controls={`knowledge-panel-${tab.id}`}
                                            aria-label={tab.label}
                                            title={tab.desc}
                                            tabIndex={activeTab === tab.id ? 0 : -1}
                                            onClick={() => setActiveTab(tab.id)}
                                        >
                                            <KnowledgeNavIcon tab={tab.id} />
                                            <span className="knowledge-nav-item__label">{tab.label}</span>
                                            {hasAttention ? <span className="knowledge-nav-item__dot" aria-hidden="true" /> : null}
                                        </button>
                                    );
                                })}
                            </div>
                        </div>
                    ))}
                </nav>

                <div className="knowledge-content" onPointerDown={onKnowledgeNavPointerDown}>
                    <div className="knowledge-section-header">
                        <h2 className="knowledge-section-title">{activeTabMeta.label}</h2>
                        <p className="knowledge-section-desc">{activeTabMeta.desc}</p>
                    </div>

            {activeTab === 'overview' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-overview" aria-labelledby="knowledge-tab-overview">
                    <div className="knowledge-stats-grid">
                        <Stat label={t('Status', '状态')} value={knowledgeOptionDisplayLabel('health_status', summary?.status || 'unknown', t)} tone={healthTone} />
                        <Stat label={t('Health score', '健康评分')} value={summary?.score ?? 0} />
                        <Stat label={t('Avg. source score', '来源平均分')} value={summary?.qualityAvgScore ?? 0} />
                        <Stat label={t('Pending suggestions', '待处理建议')} value={(summary?.actions || []).length} tone={(summary?.actions || []).length > 0 ? 'warning' : undefined} />
                    </div>
                    <div className="knowledge-quick-actions" aria-label={t('Quick actions', '常用操作')}>
                        <button type="button" className="knowledge-quick-action" onClick={() => setActiveTab('search')}>
                            <KnowledgeNavIcon tab="search" />
                            <span className="knowledge-quick-action__copy">
                                <strong>{t('Search Knowledge', '检索知识')}</strong>
                                <span>{t('Semantic & table queries', '语义与结构化表格检索')}</span>
                            </span>
                        </button>
                        <button type="button" className="knowledge-quick-action" onClick={() => setShowImportDialog(true)}>
                            <KnowledgeNavIcon tab="ingest" />
                            <span className="knowledge-quick-action__copy">
                                <strong>{t('Add Local Files', '添加本地文档')}</strong>
                                <span>{t('Import files or folders', '快速导入文件或目录')}</span>
                            </span>
                        </button>
                        <button type="button" className="knowledge-quick-action" onClick={() => setActiveTab('sources')}>
                            <KnowledgeNavIcon tab="sources" />
                            <span className="knowledge-quick-action__copy">
                                <strong>{t('Manage Sources', '管理来源')}</strong>
                                <span>{t('Preview & organize collections', '预览内容与文集归类')}</span>
                            </span>
                        </button>
                        <button type="button" className="knowledge-quick-action" onClick={() => setActiveTab('watch')}>
                            <KnowledgeNavIcon tab="watch" />
                            <span className="knowledge-quick-action__copy">
                                <strong>{t('Watch Folders', '监控文件夹')}</strong>
                                <span>{t('Auto-sync local directories', '自动跟踪目录文档变化')}</span>
                            </span>
                        </button>
                    </div>
                    <PanelBlock title={t('Recommended Maintenance', '建议维护')}>
                        {(summary?.actions || []).length ? (
                            <div className="knowledge-list">
                                {(summary?.actions || []).map((action: any, index: number) => (
                                    <div key={`${action.kind || action.tool || index}`} className="knowledge-row">
                                        <div className="knowledge-row-main">
                                            <strong>{action.title || action.kind || action.tool || t('Action', '动作')}</strong>
                                            <span className="knowledge-muted-line">{action.description || [action.kind || action.tool, action.count ? `${action.count} sources` : ''].filter(Boolean).join(' · ')}</span>
                                        </div>
                                        {knowledgeHealthActionExecutable(action) ? (
                                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => executeQualityAction(action)}>{t('Preview', '预览')}</button>
                                        ) : <span className="knowledge-chip knowledge-chip--badge">{knowledgeHealthActionManualLabel(action)}</span>}
                                    </div>
                                ))}
                            </div>
                        ) : <div className="knowledge-empty">{t('No maintenance action is required.', '当前知识库状态良好，无需维护操作。')}</div>}
                    </PanelBlock>
                    <details className="knowledge-advanced-panel">
                        <summary className="knowledge-advanced-panel__summary">{t('System capabilities & health details', '查看系统能力与详细健康信号')}</summary>
                        <div className="knowledge-two-column knowledge-advanced-panel__body">
                            <PanelBlock title={t('Health Signals', '健康信号')}>
                                <KeyValueList values={[...(summary?.gradeEntries || []), ...(summary?.signalEntries || []), ...(summary?.findingEntries || [])]} empty={t('No health signals.', '暂无健康信号。')} />
                            </PanelBlock>
                            <PanelBlock title={t('Capabilities', '能力')}>
                                <KeyValueList values={[
                                    capabilities?.storage_backend ? `${t('Storage engine', '存储引擎')}: ${capabilities.storage_backend}` : '',
                                    capabilities?.search_backend ? `${t('Search engine', '检索引擎')}: ${capabilities.search_backend}` : '',
                                    ...(formatSummary.length ? formatSummary : []),
                                ]} empty={t('Capabilities are not loaded yet.', '能力信息尚未加载。')} />
                            </PanelBlock>
                        </div>
                    </details>
                </div>
            )}

            {activeTab === 'export' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-export" aria-labelledby="knowledge-tab-export">
                <PanelBlock title={t('Export / Share Knowledge Base', '知识库导出 / 分享')}>
                        <div className="knowledge-export-share-box">
                            <div className="knowledge-export-head">
                                <div>
                                    <strong>{t('Choose knowledge items', '选择知识条目')}</strong>
                                    <span className="knowledge-muted-line">{t('Select readable knowledge sources once, then export them to a file or share them to Hub. No selection means the whole knowledge base.', '先统一选择知识条目，然后导出为文件或分享到 Hub；不选择则表示整库。')}</span>
                                </div>
                                <div className="knowledge-inline-actions">
                                    <span className="knowledge-chip knowledge-chip--badge">{exportSelectionLabel}</span>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={exportListLoading || !!busy} onClick={loadExportSelectionData}>
                                        {exportListLoading ? t('Loading...', '加载中...') : t('Refresh List', '刷新列表')}
                                    </button>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!selectedExportSourceIDs.length || !!busy} onClick={clearExportSelection}>
                                        {t('Clear Selection', '清空选择')}
                                    </button>
                                </div>
                            </div>
                            <div className="knowledge-export-source-list" aria-label={t('Knowledge item selection for export and sharing', '用于导出和分享的知识条目选择')}>
                                {exportListLoading ? (
                                    <div className="knowledge-empty">{t('Loading existing knowledge sources...', '正在加载现有知识来源...')}</div>
                                ) : exportSources === null && exportListAttempted ? (
                                    <div className="knowledge-empty">{t('Source list could not be loaded. Use Refresh List to try again.', '来源列表未能加载，请点击刷新列表重试。')}</div>
                                ) : exportSources === null ? (
                                    <div className="knowledge-empty">{t('Open the export tab to load existing knowledge sources.', '打开导出页后加载现有知识来源。')}</div>
                                ) : exportSourceCount ? exportSourceGroups.map(group => {
                                    const selectable = group.sources.filter(source => source.id);
                                    const selectedCount = selectable.filter(source => !!exportSelection[String(source.id)]).length;
                                    const allSelected = selectable.length > 0 && selectedCount === selectable.length;
                                    const someSelected = selectedCount > 0 && !allSelected;
                                    return (
                                        <div key={group.id} className="knowledge-export-group">
                                            <div className="knowledge-export-group__head">
                                                <label className="knowledge-checkbox knowledge-export-group__title">
                                                    <input
                                                        type="checkbox"
                                                        checked={allSelected}
                                                        disabled={!selectable.length}
                                                        ref={input => { if (input) input.indeterminate = someSelected; }}
                                                        onChange={event => setExportGroupSelection(group, event.target.checked)}
                                                    />
                                                    <span>{group.label}</span>
                                                </label>
                                                <span className="knowledge-muted-line">{selectedCount}/{selectable.length} {t('selected', '已选')}</span>
                                            </div>
                                            <span className="knowledge-muted-line">{group.meta}</span>
                                            <div className="knowledge-export-source-items">
                                                {group.sources.map(source => {
                                                    const id = String(source.id || '').trim();
                                                    return (
                                                        <label key={id || source.uri || source.title} className="knowledge-export-source-row">
                                                            <input type="checkbox" checked={!!id && !!exportSelection[id]} disabled={!id} onChange={() => toggleExportSource(id)} />
                                                            <span className="knowledge-export-source-row__main">
                                                                <strong>{knowledgeExportSourceLabel(source)}</strong>
                                                                <span className="knowledge-muted-line">{knowledgeExportSourceMeta(source)}</span>
                                                            </span>
                                                        </label>
                                                    );
                                                })}
                                            </div>
                                        </div>
                                    );
                                }) : (
                                    <div className="knowledge-empty">{t('No knowledge sources are available to export yet.', '当前还没有可导出的知识来源。')}</div>
                                )}
                            </div>
                            <div className="knowledge-export-action-panel">
                                <div className="knowledge-hub-share-head">
                                    <div>
                                        <strong>{t('Choose an action', '选择操作')}</strong>
                                        <span className="knowledge-muted-line">{t('Both actions use the same selected items above.', '两个操作都会使用上方同一份已选条目。')}</span>
                                    </div>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={openHubKnowledgeShares}>
                                        {t('View Shares', '查看分享')}
                                    </button>
                                </div>
                                <details className="knowledge-advanced-details">
                                    <summary className="knowledge-details-summary">
                                        {t(
                                            `Export format & redaction (${exportFormat === 'package' ? 'Exchange JSON' : 'Snapshot JSONL'}${exchangeForm.redactSensitive ? ', redacted' : ''})`,
                                            `导出格式与脱敏设置（${exportFormat === 'package' ? '交换知识包 JSON' : '完整快照 JSONL'}${exchangeForm.redactSensitive ? ' · 已脱敏' : ''}）`,
                                        )}
                                    </summary>
                                    <div className="knowledge-checkbox-row">
                                        <label className="knowledge-checkbox"><input type="checkbox" checked={exchangeForm.redactSensitive} onChange={event => setExchangeForm({ ...exchangeForm, redactSensitive: event.target.checked })} /> {t('Redact sensitive fields', '脱敏敏感字段')}</label>
                                    </div>
                                    <div className="knowledge-export-format-row" role="radiogroup" aria-label={t('Export format', '导出格式')}>
                                        <label className="knowledge-checkbox">
                                            <input
                                                type="radio"
                                                name="knowledge-export-format"
                                                checked={exportFormat === 'jsonl'}
                                                onChange={() => setExportFormat('jsonl')}
                                            />
                                            {t('Snapshot JSONL (full restore)', '快照 JSONL（完整还原）')}
                                        </label>
                                        <label className="knowledge-checkbox">
                                            <input
                                                type="radio"
                                                name="knowledge-export-format"
                                                checked={exportFormat === 'package'}
                                                onChange={() => setExportFormat('package')}
                                            />
                                            {t('Exchange package JSON (share/import)', '交换知识包 JSON（分享/导入）')}
                                        </label>
                                    </div>
                                    <span className="knowledge-field-hint">
                                        {exportFormat === 'package'
                                            ? t('Package JSON matches Hub share packages and is easier for agents to re-import. It may truncate large source bodies.', '知识包 JSON 与 Hub 分享包一致，便于 Agent 再导入；大正文可能被截断。')
                                            : t('JSONL is a full local snapshot (sources/nodes/cards/facts) for backup and replace-all restore.', 'JSONL 是完整本地快照（来源/节点/卡片/事实），适合备份与整库还原。')}
                                    </span>
                                </details>
                                <div className="knowledge-action-buttons">
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={exportKnowledgeSnapshot}>
                                        {busy === 'exportSnapshot'
                                            ? t('Exporting...', '导出中...')
                                            : selectedExportSourceIDs.length
                                                ? t('Export Selected to File', '导出已选到文件')
                                                : t('Export Full to File', '导出整库到文件')}
                                    </button>
                                    <button type="button" ref={hubShareButtonRef} className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={openHubShareDialog}>
                                        {selectedExportSourceIDs.length
                                            ? t('Share Selected to Hub', '分享已选到 Hub')
                                            : t('Share Full to Hub', '分享整库到 Hub')}
                                    </button>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void openContributeDialog()}>
                                        {selectedExportSourceIDs.length
                                            ? t('Submit selected to organization', '投稿已选到组织')
                                            : t('Submit to organization', '投稿到组织')}
                                    </button>
                                </div>
                            </div>
                            {exportResult ? (
                                <div className="knowledge-export-result" role="status">
                                    <div className="knowledge-export-result__head">
                                        <strong>{t('Export successful', '导出成功')}</strong>
                                        <button type="button" className="knowledge-modal-close" aria-label={t('Dismiss', '关闭')} onClick={() => setExportResult(null)}>×</button>
                                    </div>
                                    <div className="knowledge-export-result__path">
                                        <code title={exportResult.output_path || ''}>{exportResult.output_path || '-'}</code>
                                    </div>
                                    <div className="knowledge-export-result__stats">
                                        {[
                                            exportResult.format ? `${t('Format', '格式')} ${exportResult.format}` : '',
                                            exportResult.sources != null ? `${exportResult.sources} ${t('sources', '来源')}` : '',
                                            exportResult.nodes != null ? `${exportResult.nodes} ${t('nodes', '节点')}` : '',
                                            exportResult.cards != null ? `${exportResult.cards} ${t('cards', '卡片')}` : '',
                                            exportResult.facts != null ? `${exportResult.facts} ${t('facts', '事实')}` : '',
                                            formatExportBytes(Number(exportResult.bytes || 0)),
                                            exportResult.redact_sensitive ? t('redacted', '已脱敏') : '',
                                        ].filter(Boolean).join(' · ')}
                                    </div>
                                    <div className="knowledge-inline-actions knowledge-export-result__actions">
                                        <button type="button" className="knowledge-button knowledge-button--secondary" onClick={() => copyText(exportResult.output_path)}>
                                            {t('Copy path', '复制路径')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--secondary" onClick={() => void revealExportPath(exportResult.output_path)}>
                                            {t('Show in folder', '打开所在文件夹')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={openHubShareDialog}>
                                            {t('Share to Hub', '发布到 Hub')}
                                        </button>
                                    </div>
                                </div>
                            ) : null}
                            {showContributeDialog ? (
                                <div className="knowledge-share-modal-overlay" role="presentation">
                                    <section className="knowledge-share-modal" role="dialog" aria-modal="true">
                                        <div className="knowledge-share-modal__header">
                                            <div>
                                                <strong>{t('Submit personal experience to the organization', '把个人经验投稿到组织数字资产')}</strong>
                                                <span className="knowledge-muted-line">{t('An admin must approve before this becomes an enterprise library.', '管理员审批后才会进入企业库并同步给同事。')}</span>
                                            </div>
                                            <button type="button" className="knowledge-modal-close" onClick={() => setShowContributeDialog(false)}>×</button>
                                        </div>
                                        <div className="knowledge-share-modal__body">
                                            <select className="knowledge-input" value={contributeForm.libraryID} onChange={event => setContributeForm({ ...contributeForm, libraryID: event.target.value })}>
                                                <option value="">{t('Select a business digital-asset library', '选择业务数字资产库')}</option>
                                                {contributeLibraries.map(lib => (
                                                    <option key={lib.id} value={lib.id}>{lib.name || lib.id}</option>
                                                ))}
                                            </select>
                                            <input className="knowledge-input" value={contributeForm.title} onChange={event => setContributeForm({ ...contributeForm, title: event.target.value })} placeholder={t('Title (optional)', '标题（可选）')} />
                                            <textarea className="knowledge-input knowledge-textarea knowledge-textarea--compact" value={contributeForm.summary} onChange={event => setContributeForm({ ...contributeForm, summary: event.target.value })} placeholder={t('Why this helps the organization', '为什么这对组织有用')} />
                                            <span className="knowledge-muted-line">{selectedExportSourceIDs.length
                                                ? t(`Submitting ${selectedExportSourceIDs.length} selected source(s).`, `将投稿已选择的 ${selectedExportSourceIDs.length} 个来源。`)
                                                : t('No source is selected, so the whole eligible personal library will be submitted.', '未选择来源时将投稿整库中符合条件的个人知识。')}</span>
                                            {error ? <div className="knowledge-alert knowledge-alert--error" role="alert">{error}</div> : null}
                                        </div>
                                        <div className="knowledge-share-modal__footer">
                                            <button type="button" className="knowledge-button knowledge-button--secondary" onClick={() => setShowContributeDialog(false)}>{t('Cancel', '取消')}</button>
                                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={() => void contributeKnowledgeToOrg()}>
                                                {busy === 'contributeToOrg' ? t('Submitting...', '投稿中...') : t('Submit for review', '提交审批')}
                                            </button>
                                        </div>
                                    </section>
                                </div>
                            ) : null}
                            {mySubmissions.length ? (
                                <div className="knowledge-share-result" role="status">
                                    <strong>{t('My contributions', '我的投稿')}</strong>
                                    {mySubmissions.map(item => (
                                        <div key={item.id} className="knowledge-muted-line knowledge-submission-item">
                                            <div><code>{item.title || item.id}</code> · {item.status} · {item.library_id}</div>
                                            {item.review_note ? <div>{t('Review note', '审批说明')}: {item.review_note}</div> : null}
                                            {item.status === 'submitted' ? (
                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void withdrawMySubmission(item.id)}>{t('Withdraw', '撤回')}</button>
                                            ) : null}
                                        </div>
                                    ))}
                                </div>
                            ) : null}
                            {showHubShareDialog ? (
                                <div className="knowledge-share-modal-overlay" role="presentation">
                                    <section ref={hubShareDialogRef} className="knowledge-share-modal" role="dialog" aria-modal="true" aria-labelledby="knowledge-share-dialog-title" tabIndex={-1}>
                                        <div className="knowledge-share-modal__header">
                                            <div>
                                                <strong id="knowledge-share-dialog-title">{t('Hub share settings', 'Hub 分享设置')}</strong>
                                                <span className="knowledge-muted-line">{t('Set visibility, expiry, and description before publishing the Hub share.', '发布 Hub 分享前设置可见范围、有效期和描述。')}</span>
                                            </div>
                                            <button type="button" className="knowledge-modal-close" aria-label={t('Close Hub share settings', '关闭 Hub 分享设置')} disabled={busy === 'shareToHub'} onClick={() => setShowHubShareDialog(false)}>×</button>
                                        </div>
                                        <div className="knowledge-share-modal__body">
                                            <div className="knowledge-compact-grid knowledge-hub-share-grid">
                                                <input className="knowledge-input" value={hubShareForm.hubURL} onChange={event => setHubShareForm({ ...hubShareForm, hubURL: event.target.value })} placeholder={t('Hub URL (uses configured Hub if empty)', 'Hub 地址（为空则使用已配置 Hub）')} />
                                                <input className="knowledge-input" value={hubShareForm.title} onChange={event => setHubShareForm({ ...hubShareForm, title: event.target.value })} placeholder={t('Share title (optional)', '分享标题（可选）')} />
                                                <select className="knowledge-input" value={hubShareForm.visibilityScope} onChange={event => setHubShareForm({ ...hubShareForm, visibilityScope: event.target.value })} aria-describedby="knowledge-hub-share-visibility-help">
                                                    <option value="hub">{t('This Hub public', '本 Hub 公开')}</option>
                                                    <option value="public">{t('Public internet', '全网公开')}</option>
                                                    <option value="tenant">{t('Tenant public', '本租户公开')}</option>
                                                    <option value="private">{t('Only me', '仅自己')}</option>
                                                    <option value="users">{t('User list', '用户列表可见')}</option>
                                                </select>
                                                <select className="knowledge-input" value={hubShareForm.ttl} onChange={event => setHubShareForm({ ...hubShareForm, ttl: event.target.value })}>
                                                    <option value="7d">{t('7 days (default)', '7 天（默认）')}</option>
                                                    <option value="month">{t('1 month', '1 个月')}</option>
                                                    <option value="year">{t('1 year', '1 年')}</option>
                                                    <option value="permanent">{t('Permanent', '永久')}</option>
                                                </select>
                                                <input className="knowledge-input" value={hubShareForm.visibilityUsers} onChange={event => setHubShareForm({ ...hubShareForm, visibilityUsers: event.target.value })} placeholder={t('Visible users, emails or IDs', '可见用户，邮箱或 ID')} disabled={hubShareForm.visibilityScope !== 'users'} />
                                            </div>
                                            <span id="knowledge-hub-share-visibility-help" className="knowledge-field-hint">
                                                {visibilityScopeHint(hubShareForm.visibilityScope)}
                                            </span>
                                            <details className="knowledge-advanced-details">
                                                <summary className="knowledge-details-summary">{t('Advanced authentication', '高级认证')}</summary>
                                                <input className="knowledge-input" type="password" value={hubShareForm.hubToken} onChange={event => setHubShareForm({ ...hubShareForm, hubToken: event.target.value })} placeholder={t('Hub token override (optional)', 'Hub 令牌覆盖（可选）')} />
                                                <span className="knowledge-field-hint">{t('Usually not needed. Leave empty to use the configured Hub token.', '通常不需要填写；留空会使用已配置的 Hub 令牌。')}</span>
                                            </details>
                                            <textarea
                                                ref={hubShareDescriptionRef}
                                                id="knowledge-hub-share-description"
                                                className="knowledge-input knowledge-textarea knowledge-textarea--compact"
                                                value={hubShareForm.description}
                                                onChange={event => {
                                                    setHubShareForm({ ...hubShareForm, description: event.target.value });
                                                    if (error) setError('');
                                                }}
                                                placeholder={t('Required knowledge description for readers and Hub management', '必填：给读者和 Hub 管理后台看的知识描述')}
                                                required
                                                aria-invalid={hubShareDescriptionMissing}
                                                aria-describedby="knowledge-hub-share-description-help"
                                            />
                                            <span id="knowledge-hub-share-description-help" className="knowledge-field-hint" data-state={hubShareDescriptionMissing ? 'warning' : 'default'}>
                                                {hubShareDescriptionMissing
                                                    ? t('Required before Hub sharing; visible to readers and Hub knowledge managers.', '分享到 Hub 前必填；读者和 Hub 知识管理后台都会看到。')
                                                    : t('This description helps readers and agents identify the exported knowledge.', '该描述用于帮助读者和 Agent 识别这次导出的知识。')}
                                            </span>
                                            {error ? <div className="knowledge-alert knowledge-alert--error knowledge-share-modal__alert" role="alert">{error}</div> : null}
                                            <div className="knowledge-checkbox-row">
                                                <label className="knowledge-checkbox"><input type="checkbox" checked={hubShareForm.includeDisabled} onChange={event => setHubShareForm({ ...hubShareForm, includeDisabled: event.target.checked })} /> {t('Include disabled sources in Hub share', '分享到 Hub 时包含禁用来源')}</label>
                                                {selectedDisabledShareCount > 0 ? (
                                                    <span className="knowledge-muted-line">{t(`${selectedDisabledShareCount} disabled selected source(s) will be skipped unless enabled here.`, `已选择的 ${selectedDisabledShareCount} 个禁用来源会被跳过，除非在此勾选包含禁用来源。`)}</span>
                                                ) : null}
                                            </div>
                                            <span className="knowledge-muted-line">{selectedExportSourceIDs.length
                                                ? t(`Sharing ${selectedExportSourceIDs.length} selected item(s). Change the scope in the source list behind this dialog.`, `将分享已选择的 ${selectedExportSourceIDs.length} 项；如需调整范围，请关闭弹窗后在来源列表中修改。`)
                                                : t('No item is selected, so sharing will include the whole knowledge base.', '未选择条目，因此将分享整库。')}</span>
                                            <span className="knowledge-muted-line">{t('Confirmed data ontology is published with this knowledge share.', '已确认的数据本体随这份知识一起发布')}</span>
                                        </div>
                                        <div className="knowledge-share-modal__footer">
                                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={busy === 'shareToHub'} onClick={() => setShowHubShareDialog(false)}>
                                                {t('Cancel', '取消')}
                                            </button>
                                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} aria-describedby={hubShareDescriptionMissing ? 'knowledge-hub-share-description-help' : undefined} onClick={shareKnowledgeToHub}>
                                                {busy === 'shareToHub'
                                                    ? t('Sharing...', '分享中...')
                                                    : selectedExportSourceIDs.length
                                                        ? t('Publish Selected to Hub', '确认分享已选到 Hub')
                                                        : t('Publish Full to Hub', '确认分享整库到 Hub')}
                                            </button>
                                        </div>
                                    </section>
                                </div>
                            ) : null}
                            {hubShareResult ? (
                                <div className="knowledge-share-result" role="status">
                                    <div className="knowledge-export-result__head">
                                        <strong>{t('Published to Hub', '已发布到 Hub')}</strong>
                                        <button type="button" className="knowledge-modal-close" aria-label={t('Dismiss', '关闭')} onClick={() => setHubShareResult(null)}>×</button>
                                    </div>
                                    <div><strong>{t('Knowledge ID', '知识 ID')}</strong><code>{hubShareResult.knowledge_id || '-'}</code></div>
                                    <div><strong>{t('Share link', '分享链接')}</strong><button type="button" className="knowledge-inline-link-button" onClick={() => copyText(hubShareResult.share_url)}>{hubShareResult.share_url || '-'}</button></div>
                                    <div><strong>{t('Agent import', 'Agent 导入')}</strong><button type="button" className="knowledge-inline-link-button" onClick={() => copyText(hubShareResult.agent_import)}>{hubShareResult.agent_import || '-'}</button></div>
                                    <span className="knowledge-muted-line">{[hubShareResult.source_count ? `${hubShareResult.source_count} sources` : '', hubShareContentSources ? `${hubShareContentSources} importable content sources` : '', hubShareResult.expires_at ? `expires ${hubShareResult.expires_at}` : t('No expiry', '无过期时间')].filter(Boolean).join(' · ')}</span>
                                    <div className="knowledge-inline-actions knowledge-export-result__actions">
                                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!hubShareResult.knowledge_id} onClick={() => copyText(hubShareResult.knowledge_id)}>
                                            {t('Copy knowledge ID', '复制知识 ID')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!hubShareResult.share_url} onClick={() => copyText(hubShareResult.share_url)}>
                                            {t('Copy share link', '复制分享链接')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--primary" disabled={!hubShareResult.share_url} onClick={() => void openShareURL(hubShareResult.share_url)}>
                                            {t('Open share page', '打开分享页')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--secondary" onClick={() => void openHubKnowledgeShares()}>
                                            {t('View Shares', '查看分享')}
                                        </button>
                                    </div>
                                    {hubShareWarnings.length ? (
                                        <div className="knowledge-alert knowledge-alert--warning">
                                            <strong>{t('Share warnings', '分享警告')}</strong>
                                            <ul>{hubShareWarnings.slice(0, 5).map((warning, index) => <li key={`${warning}-${index}`}>{warning}</li>)}</ul>
                                        </div>
                                    ) : null}
                                </div>
                            ) : null}

                            <div className="knowledge-my-shares">
                                <div className="knowledge-export-head">
                                    <div>
                                        <strong>{t('My shares', '已分享')}</strong>
                                        <span className="knowledge-muted-line">
                                            {t(
                                                'Shares published under your Hub account. Deleting a share only revokes the link; local knowledge is kept.',
                                                '你在 Hub 上发布的知识分享。删除分享只会失效链接，不会删除本地知识库。',
                                            )}
                                        </span>
                                    </div>
                                    <div className="knowledge-inline-actions">
                                        {mySharesTotal > 0 ? (
                                            <span className="knowledge-chip knowledge-chip--badge">{mySharesTotal} {t('items', '条')}</span>
                                        ) : null}
                                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={mySharesLoading || !!busy} onClick={() => void loadMyHubShares()}>
                                            {mySharesLoading ? t('Loading...', '加载中...') : t('Refresh', '刷新')}
                                        </button>
                                        <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => void openHubKnowledgeShares()}>
                                            {t('Open on Hub', '在 Hub 打开')}
                                        </button>
                                    </div>
                                </div>
                                {mySharesError ? (
                                    <div className="knowledge-alert knowledge-alert--warning" role="status">
                                        <strong>{t('Could not load shares', '无法加载已分享列表')}</strong>
                                        <span className="knowledge-muted-line">{mySharesError}</span>
                                        <span className="knowledge-muted-line">
                                            {t('Configure Hub URL and token under Sync, or use Open on Hub.', '请在同步页配置 Hub 地址与令牌，或使用「在 Hub 打开」。')}
                                        </span>
                                    </div>
                                ) : null}
                                {mySharesLoading && !myShares ? (
                                    <div className="knowledge-empty">{t('Loading your Hub shares...', '正在加载已分享条目...')}</div>
                                ) : myShares && myShares.length === 0 ? (
                                    <div className="knowledge-empty">
                                        {t('No shared knowledge yet. Export and share to Hub first.', '还没有已分享的知识条目。先导出并发布到 Hub。')}
                                    </div>
                                ) : myShares && myShares.length > 0 ? (
                                    <div className="knowledge-my-shares-list">
                                        {myShares.map((share: any) => {
                                            const id = String(share.knowledge_id || '').trim();
                                            const shareURL = String(share.share_url || '').trim();
                                            const isEditing = editingShareID === id && id !== '';
                                            return (
                                                <div key={id || shareURL} className="knowledge-my-share-row">
                                                    {isEditing ? (
                                                        <div className="knowledge-my-share-edit">
                                                            <strong>{t('Edit share', '编辑分享')}</strong>
                                                            <input
                                                                className="knowledge-input"
                                                                value={editShareForm.title}
                                                                onChange={e => setEditShareForm(prev => ({ ...prev, title: e.target.value }))}
                                                                placeholder={t('Share title (optional)', '分享标题（可选）')}
                                                                disabled={editShareSaving}
                                                            />
                                                            <textarea
                                                                className="knowledge-input knowledge-textarea knowledge-textarea--compact"
                                                                value={editShareForm.description}
                                                                onChange={e => setEditShareForm(prev => ({ ...prev, description: e.target.value }))}
                                                                placeholder={t('Required knowledge description for readers and Hub management', '必填：给读者和 Hub 管理后台看的知识描述')}
                                                                disabled={editShareSaving}
                                                                rows={3}
                                                            />
                                                            <select
                                                                className="knowledge-input"
                                                                value={editShareForm.visibilityScope}
                                                                onChange={e => setEditShareForm(prev => ({ ...prev, visibilityScope: e.target.value }))}
                                                                disabled={editShareSaving}
                                                                aria-describedby={`knowledge-edit-share-visibility-${id}`}
                                                            >
                                                                <option value="hub">{t('This Hub public', '本 Hub 公开')}</option>
                                                                <option value="public">{t('Public internet', '全网公开')}</option>
                                                                <option value="tenant">{t('Tenant public', '本租户公开')}</option>
                                                                <option value="private">{t('Only me', '仅自己')}</option>
                                                                <option value="users">{t('User list', '用户列表可见')}</option>
                                                            </select>
                                                            <span id={`knowledge-edit-share-visibility-${id}`} className="knowledge-field-hint">
                                                                {visibilityScopeHint(editShareForm.visibilityScope)}
                                                            </span>
                                                            {editShareForm.visibilityScope === 'users' ? (
                                                                <input
                                                                    className="knowledge-input"
                                                                    value={editShareForm.visibilityUsers}
                                                                    onChange={e => setEditShareForm(prev => ({ ...prev, visibilityUsers: e.target.value }))}
                                                                    placeholder={t('Visible users, emails or IDs', '可见用户，邮箱或 ID')}
                                                                    disabled={editShareSaving}
                                                                />
                                                            ) : null}
                                                            <div className="knowledge-my-share-row__actions">
                                                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={editShareSaving || !editShareForm.description.trim()} onClick={() => void saveEditMyHubShare()}>
                                                                    {editShareSaving ? t('Saving...', '保存中...') : t('Save', '保存')}
                                                                </button>
                                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={editShareSaving} onClick={() => setEditingShareID('')}>
                                                                    {t('Cancel', '取消')}
                                                                </button>
                                                            </div>
                                                        </div>
                                                    ) : (
                                                        <>
                                                            <div className="knowledge-my-share-row__main">
                                                                <strong>{share.title || id || t('Untitled share', '未命名分享')}</strong>
                                                                {share.description ? (
                                                                    <span className="knowledge-muted-line">{truncateShareDescription(share.description)}</span>
                                                                ) : null}
                                                                <span className="knowledge-muted-line">
                                                                    {[
                                                                        id,
                                                                        visibilityLabel(share.visibility_scope),
                                                                        share.status,
                                                                        share.source_count ? `${share.source_count} ${t('sources', '来源')}` : '',
                                                                        share.import_count != null ? `${share.import_count} ${t('imports', '导入')}` : '',
                                                                        share.updated_at ? `${t('Updated', '更新')} ${share.updated_at}` : '',
                                                                        share.expires_at ? `${t('Expires', '到期')} ${share.expires_at}` : '',
                                                                    ].filter(Boolean).join(' · ')}
                                                                </span>
                                                            </div>
                                                            <div className="knowledge-my-share-row__actions">
                                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!id} onClick={() => copyText(id)}>
                                                                    {t('Copy ID', '复制 ID')}
                                                                </button>
                                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!shareURL} onClick={() => copyText(shareURL)}>
                                                                    {t('Copy link', '复制链接')}
                                                                </button>
                                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!shareURL} onClick={() => void openShareURL(shareURL)}>
                                                                    {t('Open', '打开')}
                                                                </button>
                                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!id || !!busy || editShareSaving} onClick={() => openEditMyHubShare(share)}>
                                                                    {t('Edit', '编辑')}
                                                                </button>
                                                                <button type="button" className="knowledge-button knowledge-button--danger" disabled={!id || !!busy} onClick={() => void deleteMyHubShare(id)}>
                                                                    {t('Delete', '删除')}
                                                                </button>
                                                            </div>
                                                        </>
                                                    )}
                                                </div>
                                            );
                                        })}
                                    </div>
                                ) : null}
                            </div>
                        </div>
                </PanelBlock>
                </div>
            )}

            {activeTab === 'ingest' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-ingest" aria-labelledby="knowledge-tab-ingest">
                <PanelBlock title={t('Import Documents', '导入文档')} className="knowledge-block--hero">
                    <div className="knowledge-import-card-row">
                        <div className="knowledge-import-card-copy">
                            <strong>{t('Add local documents', '添加本地文档')}</strong>
                            <span className="knowledge-muted-line">{t('Import files or directories into your knowledge base', '将文件或目录导入到知识库中')}</span>
                        </div>
                        <button type="button" className="knowledge-button knowledge-button--primary knowledge-button--prominent" onClick={() => setShowImportDialog(true)}>
                            {t('Import Documents', '导入文档')}
                        </button>
                    </div>
                    {importJob && importJobRunning && (
                        <ImportJobSummary t={t} job={importJob} />
                    )}
                </PanelBlock>
                <div className="knowledge-two-column">
                    <PanelBlock title={t('Save Text', '保存文本')}>
                        <input className="knowledge-input" value={textForm.title} onChange={event => setTextForm({ ...textForm, title: event.target.value })} placeholder={t('Title', '标题')} />
                        <textarea className="knowledge-input knowledge-textarea" value={textForm.text} onChange={event => setTextForm({ ...textForm, text: event.target.value })} placeholder={t('Paste text or notes', '粘贴文本或笔记')} />
                        <details className="knowledge-advanced-details">
                            <summary className="knowledge-details-summary">{t('More options (labels, scope, distill)', '更多选项（标签、范围与提炼方式）')}</summary>
                            <MetadataControls t={t} labels={textForm.labels} topicHint={textForm.topicHint} saveScope={textForm.saveScope} distillMode={textForm.distillMode} distillModes={distillModes} onChange={patch => setTextForm({ ...textForm, ...patch })} />
                        </details>
                        <div className="knowledge-panel-actions">
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={saveText}>{busy === 'saveText' ? t('Saving...', '保存中...') : t('Save Text', '保存文本')}</button>
                        </div>
                    </PanelBlock>
                    <PanelBlock title={t('Save URLs', '保存 URL')}>
                        <textarea className="knowledge-input knowledge-textarea" value={urlForm.urls} onChange={event => setURLForm({ ...urlForm, urls: event.target.value })} placeholder={t('One or more URLs, separated by line breaks', '一个或多个 URL，可换行分隔')} />
                        <details className="knowledge-advanced-details">
                            <summary className="knowledge-details-summary">{t('More options (labels, scope, distill)', '更多选项（标签、范围与提炼方式）')}</summary>
                            <MetadataControls t={t} labels={urlForm.labels} topicHint={urlForm.topicHint} saveScope={urlForm.saveScope} distillMode={urlForm.distillMode} distillModes={distillModes} onChange={patch => setURLForm({ ...urlForm, ...patch })} />
                            <label className="knowledge-checkbox"><input type="checkbox" checked={urlForm.autoLabels} onChange={event => setURLForm({ ...urlForm, autoLabels: event.target.checked })} /> {t('Auto labels', '自动标签')}</label>
                        </details>
                        <div className="knowledge-panel-actions">
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={saveURLs}>{busy === 'saveURLs' ? t('Saving...', '保存中...') : t('Save URLs', '保存 URL')}</button>
                        </div>
                    </PanelBlock>
                </div>
                <DeepCrawlPanel
                    lang={lang}
                    onPreview={handleDeepCrawlPreview}
                    onStartCrawl={handleDeepCrawlStart}
                    busy={deepCrawlBusy}
                />
                <details className="knowledge-advanced-panel">
                    <summary className="knowledge-advanced-panel__summary">{t('Advanced import: Snapshot restore & Hub share', '高级导入：快照恢复与 Hub 分享导入')}</summary>
                    <div className="knowledge-two-column knowledge-advanced-panel__body">
                        <div className="knowledge-exchange-box">
                            <strong>{t('Import whole knowledge base', '整库导入')}</strong>
                            <span className="knowledge-muted-line">{t('Choose a JSONL snapshot exported from Maclaw GUI. Dry run is enabled by default.', '选择从 Maclaw GUI 导出的 JSONL 快照。默认先预检查。')}</span>
                            <div className="knowledge-file-picker-row">
                                <input className="knowledge-input" value={exchangeForm.importPath} readOnly placeholder={t('No snapshot selected', '未选择快照文件')} />
                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={chooseKnowledgeSnapshotImport}>{t('Choose', '选择')}</button>
                            </div>
                            <div className="knowledge-checkbox-row">
                                <label className="knowledge-checkbox"><input type="checkbox" checked={exchangeForm.dryRun} onChange={event => setExchangeForm({ ...exchangeForm, dryRun: event.target.checked })} /> {t('Dry run first', '先预检查')}</label>
                                <label className="knowledge-checkbox"><input type="checkbox" checked={exchangeForm.overwrite} onChange={event => setExchangeForm({ ...exchangeForm, overwrite: event.target.checked })} /> {t('Overwrite conflicts', '覆盖冲突')}</label>
                                <label className="knowledge-checkbox"><input type="checkbox" checked={exchangeForm.replaceAll} onChange={event => setExchangeForm({ ...exchangeForm, replaceAll: event.target.checked })} /> {t('Replace all', '替换整库')}</label>
                            </div>
                            <div className="knowledge-panel-actions">
                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || !exchangeForm.importPath.trim()} onClick={() => importKnowledgeSnapshot(true)}>{t('Check Import', '检查导入')}</button>
                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy || !exchangeForm.importPath.trim()} onClick={() => importKnowledgeSnapshot(false)}>
                                    {busy === 'importSnapshot' ? t('Importing...', '导入中...') : t('Import Snapshot', '导入快照')}
                                </button>
                            </div>
                        </div>
                        <div className="knowledge-exchange-box knowledge-hub-import-box">
                            <strong>{t('Import from Hub share', '从 Hub 分享导入')}</strong>
                            <span className="knowledge-muted-line">{t('Paste a readable share link or a knowledge ID. Dry run checks what can be imported before writing to the local knowledge base.', '粘贴可阅读分享链接或知识 ID。默认先预检查可导入内容，再写入本机知识库。')}</span>
                            <div className="knowledge-compact-grid knowledge-hub-share-grid">
                                <input className="knowledge-input" value={hubImportForm.shareLink} onChange={event => setHubImportForm({ ...hubImportForm, shareLink: event.target.value })} placeholder={t('Share link, e.g. https://hub/hub/knowledge/shares/kn_xxx', '分享链接，例如 https://hub/hub/knowledge/shares/kn_xxx')} />
                                <input className="knowledge-input" value={hubImportForm.knowledgeID} onChange={event => setHubImportForm({ ...hubImportForm, knowledgeID: event.target.value })} placeholder={t('Knowledge ID (when share link is not provided)', '知识 ID（未提供分享链接时使用）')} />
                                <input className="knowledge-input" value={hubImportForm.hubURL} onChange={event => setHubImportForm({ ...hubImportForm, hubURL: event.target.value })} placeholder={t('Hub URL (uses configured Hub if empty)', 'Hub 地址（为空则使用已配置 Hub）')} />
                                <input className="knowledge-input" type="password" value={hubImportForm.hubToken} onChange={event => setHubImportForm({ ...hubImportForm, hubToken: event.target.value })} placeholder={t('Hub token for private/tenant shares', '私有/租户分享所需 Hub 令牌')} />
                            </div>
                            <div className="knowledge-checkbox-row">
                                <label className="knowledge-checkbox"><input type="checkbox" checked={hubImportForm.dryRun} onChange={event => setHubImportForm({ ...hubImportForm, dryRun: event.target.checked })} /> {t('Dry run first', '先预检查')}</label>
                            </div>
                            <div className="knowledge-panel-actions">
                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || (!hubImportForm.shareLink.trim() && !hubImportForm.knowledgeID.trim())} onClick={() => importHubShare(true)}>{t('Check Hub Share', '检查 Hub 分享')}</button>
                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy || (!hubImportForm.shareLink.trim() && !hubImportForm.knowledgeID.trim())} onClick={() => importHubShare(false)}>
                                    {busy === 'importHubShare' ? t('Importing...', '导入中...') : t('Import Hub Share', '导入 Hub 分享')}
                                </button>
                            </div>
                        </div>
                    </div>
                </details>
                </div>
            )}

            {activeTab === 'enterprise' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-enterprise" aria-labelledby="knowledge-tab-enterprise">
                    <PanelBlock title={t('Sync overview', '同步概览')}>
                        <span className="knowledge-muted-line">
                            {t(
                                'One-way Hub → this device sync of tenant digital assets. Disable sync to stop updates for a library on this device; local cache stays searchable when Hub access is active.',
                                '租户数字资产单向从 Hub 同步到本机。禁止同步后该库不再拉取更新；在 Hub 访问状态为可用时，本地缓存仍可检索。',
                            )}
                        </span>
                        <div className="knowledge-stats-grid">
                            <Stat label={t('Libraries', '企业数字资产库')} value={enterpriseLibraries?.length ?? enterpriseSyncStatus?.library_count ?? 0} />
                            <Stat
                                label={t('Agent', '同步代理')}
                                value={enterpriseSyncStatus?.running
                                    ? t('Running', '运行中')
                                    : enterpriseSyncStatus?.paused
                                        ? t('Paused', '已暂停')
                                        : t('Idle', '空闲')}
                            />
                            <Stat label={t('Last run', '上次运行')} value={enterpriseSyncStatus?.last_run_at || '—'} />
                            <Stat label={t('Result', '最近结果')} value={enterpriseOutcomeLabel(enterpriseSyncStatus?.last_outcome)} />
                        </div>
                        {enterpriseSyncStatus?.last_outcome === 'skipped_no_credentials' ? (
                            <div className="knowledge-alert knowledge-alert--warning">
                                <strong>{t('Hub credentials required', '需要 Hub 凭据')}</strong>
                                <span>{t('Configure the Hub URL and viewer token in the Sync tab, then run enterprise sync again.', '请先在「同步」页配置 Hub 地址和 Viewer Token，再重新同步企业数字资产。')}</span>
                            </div>
                        ) : null}
						{enterpriseSyncStatus?.last_outcome === 'skipped_tenant_sync_disabled' ? (
							<div className="knowledge-alert knowledge-alert--warning">
								<strong>{t('Tenant sync is disabled', '租户同步已关闭')}</strong>
								<span>{t('An administrator must enable digital-asset sync in Hub before this device can receive updates.', '请由管理员在 Hub 启用数字资产同步后，再在本机重新同步。')}</span>
							</div>
						) : null}
                        {enterpriseSyncStatus?.last_error ? (
                            <div className="knowledge-alert knowledge-alert--warning">
                                <strong>{t('Sync agent error', '同步代理错误')}</strong>
                                <span>{enterpriseSyncStatus.last_error}</span>
                            </div>
                        ) : null}
                        <div className="knowledge-panel-actions">
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => loadEnterpriseLibraries()}>
                                {busy === 'enterpriseList' ? t('Refreshing...', '刷新中...') : t('Refresh', '刷新')}
                            </button>
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={() => void runEnterpriseSyncNow()}>
                                <SyncIcon />
                                {busy === 'enterpriseSyncNow' ? t('Syncing...', '同步中...') : t('Sync now', '立即同步')}
                            </button>
                            <button
                                type="button"
                                className="knowledge-button knowledge-button--secondary"
                                disabled={!!busy}
                                onClick={() => void setEnterpriseSyncPaused(!enterpriseSyncStatus?.paused)}
                            >
                                {enterpriseSyncStatus?.paused
                                    ? (busy === 'enterprisePause' ? t('Resuming...', '恢复中...') : t('Resume auto-sync', '恢复自动同步'))
                                    : (busy === 'enterprisePause' ? t('Pausing...', '暂停中...') : t('Pause auto-sync', '暂停自动同步'))}
                            </button>
                        </div>
                    </PanelBlock>
                    <PanelBlock title={t('Synced digital assets', '已同步企业数字资产')}>
                        <div className="knowledge-list">
                            {enterpriseLibraries === null ? (
                                <div className="knowledge-empty">{t('Loading enterprise digital assets…', '正在加载企业数字资产…')}</div>
                            ) : enterpriseLibraries.length ? enterpriseLibraries.map(lib => {
                                const id = String(lib.library_id || '');
                                const userOn = lib.user_sync_enabled !== false;
                                const hubOff = lib.hub_sync_enabled === false || String(lib.access_state || '') === 'sync_disabled';
                                const accessLabel = String(lib.access_state || '') === 'revoked'
                                    ? t('Revoked', '已撤销')
                                    : hubOff
                                    ? t('Hub sync off', 'Hub 已停同步')
                                    : String(lib.access_state || '') === 'active'
                                        ? t('Active', '可用')
                                        : (lib.access_state || t('Unknown', '未知'));
                                const userLabel = userOn
                                    ? t('Sync on', '同步已开启')
                                    : t('Sync off', '同步已禁止');
                                return (
                                    <div key={id || lib.name} className="knowledge-row">
                                        <div className="knowledge-row-main">
                                            <strong>{lib.name || id || t('Unnamed digital asset', '未命名企业数字资产')}</strong>
                                            <span className="knowledge-muted-line">
                                                {[
                                                    id ? `ID ${id}` : '',
                                                    accessLabel,
                                                    userLabel,
                                                    lib.last_rev !== undefined && lib.last_rev !== null ? `rev ${lib.last_rev}` : '',
                                                    lib.last_sync_at ? `${t('Synced', '同步于')} ${lib.last_sync_at}` : '',
                                                ].filter(Boolean).join(' · ')}
                                            </span>
                                            {lib.last_error ? (
                                                <span className="knowledge-muted-line">{t('Error', '错误')}: {lib.last_error}</span>
                                            ) : null}
                                            {hubOff ? (
                                                <span className="knowledge-muted-line">
                                                    {t('Administrator disabled Hub sync for this library. Local cache may still be available.', '管理员已关闭该库的 Hub 同步。本地缓存可能仍可用。')}
                                                </span>
                                            ) : null}
                                        </div>
                                        <div className="knowledge-inline-actions">
                                            {String(lib.access_state || '') !== 'revoked' && (
                                            <button
                                                type="button"
                                                className={userOn ? 'knowledge-button knowledge-button--secondary' : 'knowledge-button knowledge-button--primary'}
                                                disabled={!!busy || !id}
                                                onClick={() => void toggleEnterpriseLibraryUserSync(lib, !userOn)}
                                            >
                                                {busy === `enterpriseUserSync:${id}`
                                                    ? t('Saving...', '保存中...')
                                                    : userOn
                                                        ? t('Disable sync', '禁止同步')
                                                        : t('Enable sync', '开启同步')}
                                            </button>
                                            )}
                                            <button
                                                type="button"
                                                className="knowledge-button knowledge-button--danger"
                                                disabled={!!busy || !id}
                                                onClick={() => void purgeEnterpriseLibrary(lib)}
                                            >
                                                {busy === `enterprisePurge:${id}`
                                                    ? t('Purging...', '清除中...')
                                                    : t('Purge cache', '清除缓存')}
                                            </button>
                                        </div>
                                    </div>
                                );
                            }) : (
                                <div className="knowledge-empty">
                                    {t(
                                        'No enterprise libraries yet. Connect Hub with digital assets enabled and run Sync now.',
                                        '暂无数字资产。请连接已启用数字资产的 Hub，并点击「立即同步」。',
                                    )}
                                </div>
                            )}
                        </div>
                    </PanelBlock>
                </div>
            )}

            {activeTab === 'sync' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-sync" aria-labelledby="knowledge-tab-sync">
                    <PanelBlock title={t('Hub Knowledge Sync', 'Hub 知识库同步')}>
                        <div className={`knowledge-alert ${syncReadonly ? 'knowledge-alert--warning' : 'knowledge-alert--info'}`}>
                            <strong>{syncReadonly ? t('Service expired: download only', '服务已过期：仅可下载') : t('Manual encrypted sync', '手动加密同步')}</strong>
                            <span>{syncMessage}</span>
                        </div>
                        <div className="knowledge-stats-grid">
                            <Stat label={t('Service', '服务状态')} value={syncServiceStatus === 'official_active' ? t('Official active', '官方服务有效') : syncReadonly ? t('Official expired', '官方服务过期') : t('Temporary', '临时同步')} />
                            <Stat label={t('Cloud package', '云端同步包')} value={syncStatus?.has_package ? t('Available', '可下载') : t('None', '暂无')} />
                            <Stat label={t('Used space', '已占空间')} value={formatSyncBytes(syncStatus?.stored_size_bytes)} />
                            <Stat label={t('Limit', '空间上限')} value={formatSyncBytes(syncStatus?.limit_bytes)} />
                        </div>
                        <div className="knowledge-two-column">
                            <div className="knowledge-exchange-box">
                                <strong>{t('Connection and password', '连接与密码')}</strong>
                                <span className="knowledge-muted-line">{t('The password encrypts and decrypts the package locally. Hub stores only encrypted bytes and cannot recover the password.', '密码只在本机用于加密和解密。Hub 只保存密文字节，无法找回密码。')}</span>
                                <span className="knowledge-field-hint">
                                    {syncStatus?.has_package
                                        ? t('Updating requires the existing sync password. The old cloud package is decrypted for verification before it is replaced.', '更新时请输入原同步密码。替换前会先用该密码验证旧云端同步包。')
                                        : t('First upload requires entering the sync password twice. If you forget it later, delete the cloud package and upload again.', '首次上传需要输入两次同步密码。以后如果忘记密码，可以删除云端同步包后重新上传。')}
                                </span>
                                <label className="knowledge-field">
                                    <span className="knowledge-field-label">{t('Hub URL', 'Hub 地址')}</span>
                                    <input className="knowledge-input" value={syncForm.hubURL} onChange={event => setSyncForm({ ...syncForm, hubURL: event.target.value })} placeholder={t('Uses configured Hub if empty', '为空则使用已配置 Hub')} />
                                </label>
                                <label className="knowledge-field">
                                    <span className="knowledge-field-label">{t('Sync password', '同步密码')}</span>
                                    <input className="knowledge-input" type="password" value={syncForm.password} onChange={event => setSyncForm({ ...syncForm, password: event.target.value })} placeholder={t('Encrypts and decrypts the sync package locally', '仅在本机加密和解密同步包')} />
                                </label>
                                {!syncStatus?.has_package ? (
                                    <label className="knowledge-field">
                                        <span className="knowledge-field-label">{t('Confirm sync password', '再次输入同步密码')}</span>
                                        <input className="knowledge-input" type="password" value={syncForm.passwordConfirm} onChange={event => setSyncForm({ ...syncForm, passwordConfirm: event.target.value })} placeholder={t('Repeat the sync password for first upload', '首次上传时再次输入同步密码')} />
                                    </label>
                                ) : null}
                                <details className="knowledge-advanced-details">
                                    <summary className="knowledge-details-summary">{t('Advanced authentication', '高级认证')}</summary>
                                    <label className="knowledge-field">
                                        <span className="knowledge-field-label">{t('Hub access token override', 'Hub 访问令牌覆盖')}</span>
                                        <input className="knowledge-input" type="password" value={syncForm.hubToken} onChange={event => setSyncForm({ ...syncForm, hubToken: event.target.value })} placeholder={t('Usually not needed; uses the configured token automatically', '通常不需要填写，会自动使用已配置令牌')} />
                                    </label>
                                </details>
                            </div>
                            <div className="knowledge-exchange-box">
                                <strong>{t('Current cloud state', '当前云端状态')}</strong>
                                <KeyValueList values={[
                                    syncStatus?.package_id ? `${t('Package', '同步包')}: ${syncStatus.package_id}` : '',
                                    syncStatus?.updated_at ? `${t('Updated', '更新时间')}: ${syncStatus.updated_at}` : '',
                                    syncExpiryLine,
                                    syncStatus?.readonly_reason || '',
                                ]} empty={t('Refresh sync status to view cloud state.', '刷新同步状态后查看云端状态。')} />
                            </div>
                        </div>
                        <div className="knowledge-panel-actions">
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={refreshKnowledgeSyncStatus}>
                                {busy === 'syncStatus' ? t('Refreshing...', '刷新中...') : t('Refresh Status', '刷新状态')}
                            </button>
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy || syncReadonly} onClick={syncKnowledgeNow}>
                                <SyncIcon />
                                {busy === 'syncNow' || busy === 'syncResolve'
                                    ? t('Syncing...', '同步中...')
                                    : t('Sync', '同步')}
                            </button>
                            <button type="button" className="knowledge-button knowledge-button--danger" disabled={!!busy || !syncStatus?.has_package} onClick={deleteKnowledgeSync}>
                                {busy === 'syncDelete' ? t('Deleting...', '删除中...') : t('Delete cloud package', '删除云端同步包')}
                            </button>
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || (!syncForm.hubURL.trim() && !syncForm.hubCenterURL.trim())} onClick={openKnowledgeSyncCardStore}>
                                {t('Renew maclaw official service', '续费 maclaw 官方服务')}
                            </button>
                        </div>
                        {syncConflictResult?.requires_resolution ? (
                            <div className="knowledge-alert knowledge-alert--warning">
                                <strong>{t('Local conflicts found', '发现本地冲突')}</strong>
                                <span>{t('Choose how to resolve matching local sources before importing the cloud sync package.', '导入云端同步包前，请选择如何处理与本地已有来源匹配的内容。')}</span>
                                <ul>
                                    {(syncConflictResult.conflicts || []).slice(0, 8).map((conflict: any, index: number) => (
                                        <li key={`${conflict.remote_id || conflict.title || index}`}>
                                            {[conflict.title || conflict.uri || conflict.remote_id, conflict.reason].filter(Boolean).join(' · ')}
                                        </li>
                                    ))}
                                </ul>
                                <div className="knowledge-panel-actions">
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => resolveKnowledgeSyncAndContinue('skip')}>
                                        {busy === 'syncResolve' ? t('Syncing...', '同步中...') : t('Skip conflicts and sync', '跳过冲突并同步')}
                                    </button>
                                    <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={() => resolveKnowledgeSyncAndContinue('import')}>
                                        {busy === 'syncResolve' ? t('Syncing...', '同步中...') : t('Import anyway and sync', '仍然导入并同步')}
                                    </button>
                                </div>
                            </div>
                        ) : syncConflictResult ? (
                            <div className="knowledge-alert knowledge-alert--success">
                                <strong>{t('Knowledge sync completed', '知识库同步完成')}</strong>
                                <span>{t('Cloud data and local data have been synchronized.', '云端数据与本地数据已完成同步。')}</span>
                            </div>
                        ) : null}
                    </PanelBlock>
                </div>
            )}

            {activeTab === 'cloud' && (
                <KnowledgeCloudSyncPanel t={t} />
            )}

            {activeTab === 'search' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-search" aria-labelledby="knowledge-tab-search">
                    <div className="knowledge-search-hero">
                            <div className="knowledge-search-mode-row">
                                <div className="knowledge-search-mode-toggle" role="radiogroup" aria-label={t('Search mode', '检索模式')} onKeyDown={onSearchModeKeyDown}>
                                    <button type="button" className="knowledge-mode-button" role="radio" data-mode="semantic" aria-checked={searchMode === 'semantic'} tabIndex={searchMode === 'semantic' ? 0 : -1} data-active={searchMode === 'semantic' ? 'true' : undefined} onClick={() => changeSearchMode('semantic')}>
                                        {t('Semantic Search', '语义检索')}
                                    </button>
                                    <button type="button" className="knowledge-mode-button" role="radio" data-mode="structured" aria-checked={searchMode === 'structured'} tabIndex={searchMode === 'structured' ? 0 : -1} data-active={searchMode === 'structured' ? 'true' : undefined} onClick={() => changeSearchMode('structured')}>
                                        {t('Table Filters', '表格筛选')}
                                    </button>
                                    <button type="button" className="knowledge-mode-button" role="radio" data-mode="images" aria-checked={searchMode === 'images'} tabIndex={searchMode === 'images' ? 0 : -1} data-active={searchMode === 'images' ? 'true' : undefined} onClick={() => changeSearchMode('images')}>
                                        {t('Image Search', '图片检索')}
                                    </button>
                                </div>
                                <span className="knowledge-muted-line">{searchMode === 'structured'
                                    ? t('Filter Excel/CSV rows by column values, ranges, and optional keywords.', '按列值、范围和可选关键词筛选 Excel/CSV 行。')
                                    : searchMode === 'images'
                                        ? t('Search imported standalone and document-embedded images by OCR, caption, filename, or labels.', '按 OCR、视觉描述、文件名或标签检索已导入图片和文档插图。')
                                        : t('Search cards, facts, documents, and table rows with natural language.', '用自然语言检索卡片、事实、文档和表格行。')}</span>
                            </div>
                            <div className="knowledge-search-input-wrapper">
                                <span className="knowledge-search-icon" aria-hidden="true"><SearchHeroIcon structured={searchMode === 'structured'} /></span>
                                <input
                                    className="knowledge-input knowledge-search-input--hero"
                                    value={searchForm.query}
                                    onChange={event => commitSearchForm({ query: event.target.value })}
                                    onKeyDown={onSearchEnter}
                                    placeholder={searchMode === 'structured'
                                        ? t('Optional keywords inside matched rows...', '可选：在匹配行内继续按关键词筛选...')
                                        : searchMode === 'images'
                                            ? t('Search images by text, filename, or description...', '按文字、文件名或画面描述搜索图片...')
                                            : t('Search knowledge base...', '搜索知识库...')}
                                    autoFocus={!knowledgeNavKeyboardRef.current}
                                />
                                <button type="button" className="knowledge-button knowledge-button--primary knowledge-search-button" disabled={searchFiltersLocked} onClick={runSearch}>
                                    {busy === 'search' ? t('Searching...', '检索中...') : t('Search', '检索')}
                                </button>
                            </div>
                            <div className="knowledge-search-filters" data-testid="knowledge-search-filters">
                                <label className="knowledge-search-filter knowledge-search-filter--fixed">
                                    <span>{t('Result type', '结果类型')}</span>
                                    <select className="knowledge-input knowledge-input--compact" value={normalizeKnowledgeFilterToken(searchForm.resultType) || 'all'} onChange={event => commitSearchFilters({ ...searchFormRef.current, resultType: event.target.value }, true)}>
                                        <option value="all">{t('All types', '全部类型')}</option>
                                        {knowledgeSearchResultTypeOptions(searchForm.resultType, facets?.result_types).map(type => <option key={type} value={type}>{type}</option>)}
                                    </select>
                                </label>
                                <label className="knowledge-search-filter knowledge-search-filter--fixed">
                                    <span>{t('Kind', '来源种类')}</span>
                                    <select className="knowledge-input knowledge-input--compact" value={normalizeKnowledgeFilterToken(searchForm.sourceKind) || 'all'} onChange={event => commitSearchFilters({ ...searchFormRef.current, sourceKind: event.target.value }, true)}>
                                        <option value="all">{t('All kinds', '全部种类')}</option>
                                        {knowledgeSearchKindOptions(searchForm.sourceKind, facets?.source_kinds).map(kind => <option key={kind} value={kind}>{kind}</option>)}
                                    </select>
                                </label>
                                <label className="knowledge-search-filter knowledge-search-filter--grow">
                                    <span>{t('Domain', '域名')}</span>
                                    <input className="knowledge-input knowledge-input--compact" value={searchForm.domain} onChange={event => commitSearchForm({ domain: event.target.value })} onKeyDown={onSearchEnter} placeholder={t('Any domain', '任意域名')} />
                                </label>
                                <label className="knowledge-search-filter knowledge-search-filter--grow">
                                    <span>{t('Labels', '标签')}</span>
                                    <input className="knowledge-input knowledge-input--compact" value={searchForm.labels} onChange={event => commitSearchForm({ labels: event.target.value })} onKeyDown={onSearchEnter} placeholder={t('Any labels', '任意标签')} />
                                </label>
                                <label className="knowledge-search-filter knowledge-search-filter--limit">
                                    <span>{t('Limit', '条数')}</span>
                                    <input className="knowledge-input knowledge-input--compact" type="number" min={1} max={200} value={searchForm.limit} onChange={event => {
                                        const parsed = Number(event.target.value);
                                        if (!Number.isFinite(parsed)) return;
                                        commitSearchForm({ limit: parsed });
                                    }} onKeyDown={onSearchEnter} title={t('Max results', '最大结果数')} data-testid="knowledge-search-limit" />
                                </label>
                                <label className="knowledge-checkbox knowledge-search-filter-check"><input type="checkbox" checked={searchForm.includeDisabled} onChange={event => commitSearchFilters({ ...searchFormRef.current, includeDisabled: event.target.checked }, true)} /> {t('Disabled', '含禁用')}</label>
                                {searchForm.sourceID.trim() ? (
                                    <button
                                        type="button"
                                        className="knowledge-chip knowledge-chip--active knowledge-search-source-chip"
                                        data-testid="knowledge-search-source-chip"
                                        disabled={searchFiltersLocked}
                                        title={searchForm.sourceID}
                                        aria-label={`${t('Clear source filter', '清除来源筛选')}: ${searchForm.sourceID}`}
                                        onClick={() => applySearchFacet('sources', searchForm.sourceID)}
                                    >
                                        {t('Source', '来源')} {searchForm.sourceID}
                                    </button>
                                ) : null}
                            </div>
                            {searchMode === 'structured' && (
                                <div className="knowledge-structured-filter-panel" aria-label={t('Structured table filters', '结构化表格筛选')}>
                                    <div className="knowledge-structured-filter-grid">
                                        <SuggestCombobox
                                            listboxId="knowledge-structured-column-options"
                                            inputClassName="knowledge-input"
                                            value={structuredSearchForm.columnName}
                                            options={structuredColumnSuggestions.flatMap(column => {
                                                const name = String(column.column_name || '').trim();
                                                return name ? [{ value: name, description: column.value_type || '' }] : [];
                                            })}
                                            onChange={columnName => commitStructuredForm({ columnName })}
                                            onKeyDown={onSearchEnter}
                                            placeholder={t('Column name, e.g. Department', '列名，例如：部门')}
                                            toggleLabel={t('Show column list', '显示列名列表')}
                                            emptyText={t('No matching columns', '没有匹配的列')}
                                        />
                                        <select className="knowledge-input" value={structuredSearchForm.matchMode} onChange={event => {
                                            commitStructuredForm({ matchMode: event.target.value });
                                            if (isSearchBlockingBusy(busyRef.current)) return;
                                            if (!knowledgeSearchShouldReload('structured', searchFormRef.current.query, structuredSearchFormRef.current)) return;
                                            void requestPanelSearch(searchFormRef.current);
                                        }}>
                                            <option value="equals">{t('Equals', '等于')}</option>
                                            <option value="contains">{t('Contains', '包含')}</option>
                                        </select>
                                        <input className="knowledge-input" value={structuredSearchForm.columnValue} onChange={event => commitStructuredForm({ columnValue: event.target.value })} onKeyDown={onSearchEnter} placeholder={t('Text value', '文本值')} />
                                        <SuggestCombobox
                                            listboxId="knowledge-structured-sheet-options"
                                            inputClassName="knowledge-input"
                                            value={structuredSearchForm.sheetName}
                                            options={structuredSheetSuggestions}
                                            onChange={sheetName => commitStructuredForm({ sheetName })}
                                            onKeyDown={onSearchEnter}
                                            placeholder={t('Sheet name (optional)', 'Sheet 名（可选）')}
                                            toggleLabel={t('Show sheet list', '显示 Sheet 列表')}
                                            emptyText={t('No matching sheets', '没有匹配的 Sheet')}
                                        />
                                    </div>
                                    <div className="knowledge-structured-filter-grid knowledge-structured-filter-grid--ranges">
                                        <input className="knowledge-input" type="number" value={structuredSearchForm.numberMin} onChange={event => commitStructuredForm({ numberMin: event.target.value })} onKeyDown={onSearchEnter} placeholder={t('Number min', '数字下限')} />
                                        <input className="knowledge-input" type="number" value={structuredSearchForm.numberMax} onChange={event => commitStructuredForm({ numberMax: event.target.value })} onKeyDown={onSearchEnter} placeholder={t('Number max', '数字上限')} />
                                        <input className="knowledge-input" type="date" value={structuredSearchForm.dateStart} onChange={event => commitStructuredForm({ dateStart: event.target.value })} onKeyDown={onSearchEnter} title={t('Date start', '日期起始')} />
                                        <input className="knowledge-input" type="date" value={structuredSearchForm.dateEnd} onChange={event => commitStructuredForm({ dateEnd: event.target.value })} onKeyDown={onSearchEnter} title={t('Date end', '日期结束')} />
                                    </div>
                                    <div className="knowledge-structured-filter-help">
                                        {t('Tip: use one column at a time for precise row evidence. Text and range filters can be combined on the same column.', '提示：一次使用一个列名以获得精准行证据；同一列可以组合文本值和范围条件。')}
                                        {' '}
                                        {structuredCatalog?.count ? t(`${structuredCatalog.count} table(s) indexed.`, `已索引 ${structuredCatalog.count} 张表。`) : t('No table catalog loaded yet.', '尚未加载表格目录。')}
                                        <button type="button" className="knowledge-inline-link-button" disabled={searchFiltersLocked} onClick={loadStructuredCatalog}>
                                            {busy === 'structuredCatalog' ? t('Loading catalog...', '加载目录中...') : t('Refresh catalog', '刷新目录')}
                                        </button>
                                    </div>
                                    {dataOntologyOn ? (structuredCatalog?.tables || []).map((table, index) => {
                                        const label = table.sheet_name || table.table_title || t('Table', '表');
                                        const canOpen = !!(table.id && table.source_id);
                                        const selected = canOpen && ontologyTable?.tableId === table.id && ontologyTable?.sourceId === table.source_id;
                                        return (
                                            <div key={table.id || `${label}-${index}`} className="knowledge-inline-actions">
                                                <span>{label}{typeof table.row_count === 'number' ? ` · ${table.row_count}` : ''}</span>
                                                <button
                                                    type="button"
                                                    className="knowledge-button knowledge-button--secondary"
                                                    disabled={!canOpen || searchFiltersLocked}
                                                    aria-pressed={selected}
                                                    onClick={() => {
                                                        if (!canOpen || !table.id || !table.source_id) return;
                                                        setOntologyTable({ sourceId: table.source_id, tableId: table.id });
                                                    }}
                                                >
                                                    {t('Data ontology', '数据本体')}
                                                </button>
                                            </div>
                                        );
                                    }) : null}
                                    {dataOntologyOn && ontologyTable ? (
                                        <KnowledgeDataOntologyPanel sourceId={ontologyTable.sourceId} tableId={ontologyTable.tableId} />
                                    ) : null}
                                </div>
                            )}
                    </div>
                    <div
                        className={searchMode === 'structured' ? 'knowledge-search-results-only' : 'knowledge-two-column knowledge-two-column--search'}
                        data-testid="knowledge-search-layout"
                    >
                        <PanelBlock title={`${t('Results', '结果')} (${searchResults.length})`} className="knowledge-search-results">
                            <ResultList
                                results={searchResults}
                                empty={t('No results yet.', '暂无检索结果。')}
                                query={searchForm.query}
                                t={t}
                                busy={busy}
                                onDelete={deleteSearchFragment}
                            />
                        </PanelBlock>
                        {searchMode === 'semantic' ? (
                            <PanelBlock title={t('Facets', '分面')} className="knowledge-search-facets">
                                <FacetGroups
                                    facets={facets}
                                    empty={t('Run a search to see facets.', '执行检索后显示分面。')}
                                    t={t}
                                    form={searchForm}
                                    disabled={searchFiltersLocked}
                                    onToggle={applySearchFacet}
                                />
                            </PanelBlock>
                        ) : null}
                    </div>
                </div>
            )}

            {activeTab === 'sources' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-sources" aria-labelledby="knowledge-tab-sources">
                    <SourceFilters
                        t={t}
                        filter={sourceFilter}
                        coverageOptions={coverageOptions}
                        onChange={setSourceFilter}
                        onSubmit={() => { if (!busy) void loadSources(); }}
                        action={(
                            <div className="knowledge-inline-actions">
                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={loadSources}>{busy === 'sources' ? t('Loading...', '加载中...') : t('Load Sources', '加载来源')}</button>
                                {sources !== null && <span className="knowledge-muted-line">{sources.length >= sourceFilter.limit ? `${sources.length}+ ${t('results (limit reached)', '条结果（已达上限）')}` : `${sources.length} ${t('results', '条结果')}`}</span>}
                            </div>
                        )}
                    />
                    <div className="knowledge-list">
                        {sources === null ? (
                            <div className="knowledge-empty">
                                {busy === 'sources' || sourcesAutoLoading
                                    ? t('Loading sources...', '正在加载来源...')
                                    : t('No knowledge sources yet. Adjust the filters or import content first.', '暂无知识来源。可调整筛选，或先在导入页添加内容。')}
                            </div>
                        ) : sources.length ? sources.map(source => {
                            const isImageSource = String(source.kind || '').trim().toLowerCase() === 'image' && !!source.id;
                            return (
                            <div key={source.id || source.uri || source.title} className={`knowledge-row ${isImageSource ? 'knowledge-row--image' : ''}`}>
                                {isImageSource ? <ImageResultThumbnail assetID={source.id!} title={source.title || source.relative_path || source.id!} /> : null}
                                <div className="knowledge-row-main">
                                    <strong>{source.title || source.relative_path || source.uri || source.id}</strong>
                                    <span className="knowledge-muted-line">
                                        {[
                                            source.kind ? knowledgeOptionDisplayLabel('source_kind', source.kind, t) : '',
                                            source.status ? knowledgeOptionDisplayLabel('status', source.status, t) : '',
                                            source.relative_path || source.uri,
                                            source.labels?.join(', '),
                                        ].filter(Boolean).join(' · ')}
                                    </span>
                                    <span className="knowledge-muted-line">
                                        {[
                                            `${source.node_count || 0} ${t('nodes', '段落')}`,
                                            `${source.card_count || 0} ${t('cards', '卡片')}`,
                                            `${source.fact_count || 0} ${t('facts', '事实')}`,
                                        ].join(' · ')}
                                    </span>
                                </div>
                                <div className="knowledge-inline-actions">
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => previewSourceNodes(source)}>{t('Preview', '预览')}</button>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => toggleSource(source)}>{String(source.status || '').toLowerCase() === 'disabled' ? t('Enable', '启用') : t('Disable', '禁用')}</button>
                                    <button type="button" className="knowledge-button knowledge-button--danger" disabled={!!busy} onClick={() => deleteSource(source)}>{t('Delete', '删除')}</button>
                                </div>
                            </div>
                            );
                        }) : <div className="knowledge-empty">{t('No sources match the current filters.', '当前筛选条件下没有匹配的来源。')}</div>}
                    </div>
                    {sourcePreview ? (
                        <PanelBlock title={`${t('Document Preview', '文档预览')} · ${sourcePreview.title}`}>
                            <div className="knowledge-muted-line">
                                {t('Shows up to 100 indexed nodes. Previewing does not reopen the original file or add content to chat.', '最多显示 100 个已索引节点。预览不会重新打开原文件，也不会将内容加入聊天。')}
                            </div>
                            {sourcePreview.nodes.length ? <div className="knowledge-list" data-testid="knowledge-source-preview">
                                {sourcePreview.nodes.map((node, index) => {
                                    const extractor = String(node.extractor || '').trim();
                                    const isImageNode = String(node.type || '').trim().toLowerCase() === 'image';
                                    const nodeAssetID = String(node.image_asset_id || (isImageNode && sourcePreview.sourceKind === 'image' ? sourcePreview.sourceID : '')).trim();
                                    const metadata = [
                                        node.type,
                                        node.sheet_name ? `sheet ${node.sheet_name}` : '',
                                        node.page ? `page ${node.page}` : '',
                                        extractor === 'officeread_structured_markdown' ? 'OfficeRead Markdown' : '',
                                    ].filter(Boolean).join(' · ');
                                    return <div key={node.id || `${sourcePreview.sourceID}-${index}`} className={`knowledge-row knowledge-row--preview ${isImageNode ? 'knowledge-row--image' : ''}`}>
                                        {isImageNode && nodeAssetID ? <ImageResultThumbnail assetID={nodeAssetID} title={node.title || sourcePreview.title} /> : null}
                                        <div className="knowledge-row-main">
                                            {node.title ? <strong>{node.title}</strong> : null}
                                            {metadata ? <span className="knowledge-muted-line">{metadata}</span> : null}
                                            {node.text ? <span className="knowledge-preview-text">{node.text}{node.truncated ? ` ${t('[preview truncated]', '[预览已截断]')}` : ''}</span> : null}
                                        </div>
                                    </div>;
                                })}
                            </div> : <div className="knowledge-empty">{t('No indexed nodes are available for this source.', '该来源没有可预览的已索引节点。')}</div>}
                        </PanelBlock>
                    ) : null}
                    <PanelBlock title={t('Collections', '文集')}>
                        <div className="knowledge-stack" data-testid="knowledge-collections">
                            <div className="knowledge-muted-line">{t('A collection groups sources. Removing a member keeps the source.', '文集用来组织来源。移出成员不会删除来源。')}</div>
                            <div className="knowledge-inline-actions">
                                <input className="knowledge-input" value={collectionTitle} onChange={event => setCollectionTitle(event.target.value)} placeholder={t('Collection title', '文集标题')} />
                                <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy || !collectionTitle.trim()} onClick={createManualCollection}>{t('Create', '创建')}</button>
                            </div>
                            <div className="knowledge-list">
                                {knowledgeCollections === null ? (
                                    <div className="knowledge-empty">{t('Loading collections...', '正在加载文集...')}</div>
                                ) : knowledgeCollections.length ? knowledgeCollections.map(collection => {
                                    const id = String(collection.id || '');
                                    const selected = id !== '' && id === selectedCollectionID;
                                    return (
                                        <button key={id || collection.title} type="button" className="knowledge-row" aria-pressed={selected} onClick={() => setSelectedCollectionID(id)}>
                                            <div className="knowledge-row-main">
                                                <strong>{collection.title || id}</strong>
                                                <span className="knowledge-muted-line">{[knowledgeCollectionKindLabel(collection.kind, t), collection.folder_path, collection.member_count !== undefined ? `${collection.member_count}` : ''].filter(Boolean).join(' · ')}</span>
                                            </div>
                                        </button>
                                    );
                                }) : <div className="knowledge-empty">{t('No collections yet.', '还没有文集。')}</div>}
                            </div>
                            {selectedCollectionID ? (
                                <div className="knowledge-list">
                                    {collectionMembers.length ? collectionMembers.map(member => {
                                        const sourceID = String(member.source_id || member.source?.id || '');
                                        const title = member.source?.title || member.source?.relative_path || sourceID;
                                        return (
                                            <div key={sourceID || title} className="knowledge-row">
                                                <div className="knowledge-row-main">
                                                    <strong>{title}</strong>
                                                    <span className="knowledge-muted-line">{member.added_by || ''}</span>
                                                </div>
                                                <div className="knowledge-inline-actions">
                                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || !sourceID} onClick={() => removeCollectionMember(sourceID)}>{t('Remove', '移出')}</button>
                                                </div>
                                            </div>
                                        );
                                    }) : <div className="knowledge-empty">{t('This collection has no sources.', '这个文集还没有来源。')}</div>}
                                </div>
                            ) : null}
                            <div className="knowledge-muted-line">{t('Sources not in a collection', '未归属来源')}</div>
                            <div className="knowledge-list">
                                {unassignedCollectionSources.length ? unassignedCollectionSources.map(source => {
                                    const sourceID = String(source.id || '');
                                    return (
                                        <div key={sourceID || source.title} className="knowledge-row">
                                            <div className="knowledge-row-main">
                                                <strong>{source.title || source.relative_path || source.uri || sourceID}</strong>
                                            </div>
                                            <div className="knowledge-inline-actions">
                                                <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || !selectedCollectionID || !sourceID} onClick={() => addCollectionMember(sourceID)}>{t('Add', '加入')}</button>
                                            </div>
                                        </div>
                                    );
                                }) : <div className="knowledge-empty">{t('Every listed source is already in a collection.', '列出的来源都已在文集中。')}</div>}
                            </div>
                        </div>
                    </PanelBlock>
                    <details className="knowledge-danger-details">
                        <summary className="knowledge-danger-details__summary">{t('Danger zone: Clear whole knowledge base', '危险操作：清空整个知识库')}</summary>
                        <div className="knowledge-danger-row">
                            <span className="knowledge-muted-line">{t('Clear the whole knowledge base: imported documents, URLs, cards, and facts are permanently deleted. This requires double confirmation.', '清空整个知识库：所有已导入的文档、URL、卡片与事实将被永久删除，需要二次确认。')}</span>
                            <button type="button" className="knowledge-button knowledge-button--danger" disabled={!!busy} onClick={handleClearAll}>{t('Clear All', '清空')}</button>
                        </div>
                    </details>
                </div>
            )}

            {activeTab === 'watch' && (
                <FolderWatchPanel t={t} />
            )}

            {activeTab === 'quality' && (
                <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-quality" aria-labelledby="knowledge-tab-quality">
                    <PanelBlock title={t('Run Quality Check', '质量检查与维护')}>
                        <p className="knowledge-muted-line">
                            {t(
                                'Scan your knowledge base for missing indexes, duplicate cards, or sensitive content, then preview or run recommended fixes.',
                                '自动检查知识库中的缺失索引、重复卡片或敏感内容，并生成可预览的维护计划。',
                            )}
                        </p>
                        <div className="knowledge-inline-actions">
                            <button type="button" className="knowledge-button knowledge-button--primary" disabled={!!busy} onClick={loadQuality}>{busy === 'quality' ? t('Loading...', '加载中...') : t('Build Report + Plan', '生成报告和计划')}</button>
                            <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy || !(qualityPlan?.actions || []).length} onClick={() => executeQualityAction()}>{qualityOptions.dryRun ? t('Preview Plan', '预览计划') : t('Run Plan', '执行计划')}</button>
                            <label className="knowledge-checkbox"><input type="checkbox" checked={qualityOptions.dryRun} onChange={event => setQualityOptions({ ...qualityOptions, dryRun: event.target.checked })} /> {t('Preview only', '仅预览')}</label>
                        </div>
                        <details className="knowledge-advanced-details">
                            <summary className="knowledge-details-summary">{t('Advanced scope & maintenance policy', '高级检查范围与维护策略')}</summary>
                            <SourceFilters t={t} filter={qualityFilter} coverageOptions={qualityCoverageOptions} onChange={setQualityFilter} compact />
                            <div className="knowledge-compact-grid">
                                <label className="knowledge-field">
                                    <span className="knowledge-field-label">{t('Maintenance policy', '维护策略')}</span>
                                    <select className="knowledge-input" value={qualityOptions.policy} onChange={event => setQualityOptions({ ...qualityOptions, policy: event.target.value })}>
                                        <option value="balanced">{t('Balanced', '均衡')}</option>
                                        <option value="conservative">{t('Conservative', '保守')}</option>
                                        <option value="aggressive">{t('Aggressive', '进取')}</option>
                                    </select>
                                </label>
                                <label className="knowledge-field">
                                    <span className="knowledge-field-label">{t('Distill mode for rebuilds', '重建时提炼方式')}</span>
                                    <select className="knowledge-input" value={qualityOptions.distillMode} onChange={event => setQualityOptions({ ...qualityOptions, distillMode: event.target.value })}>
                                        <option value="">{t('Default distill mode', '默认提炼模式')}</option>
                                        {distillModes.map(mode => <option key={mode} value={mode}>{knowledgeOptionDisplayLabel('distill_mode', mode, t)}</option>)}
                                    </select>
                                </label>
                                <label className="knowledge-field">
                                    <span className="knowledge-field-label">{t('Max sources per action', '单次动作来源上限')}</span>
                                    <input className="knowledge-input" type="number" min={1} value={qualityOptions.maxSourcesPerAction} onChange={event => setQualityOptions({ ...qualityOptions, maxSourcesPerAction: Number(event.target.value) })} />
                                </label>
                            </div>
                            <div className="knowledge-inline-actions">
                                <label className="knowledge-checkbox"><input type="checkbox" checked={qualityOptions.allowSensitiveDisable} onChange={event => setQualityOptions({ ...qualityOptions, allowSensitiveDisable: event.target.checked })} /> {t('Allow sensitive isolation', '允许敏感隔离')}</label>
                                <label className="knowledge-checkbox"><input type="checkbox" checked={qualityOptions.allowDuplicateSuppression} onChange={event => setQualityOptions({ ...qualityOptions, allowDuplicateSuppression: event.target.checked })} /> {t('Allow duplicate suppression', '允许重复抑制')}</label>
                            </div>
                        </details>
                    </PanelBlock>
                    <div className="knowledge-two-column">
                        <PanelBlock title={t('Quality Report', '质量报告')}>
                            <div className="knowledge-stats-grid">
                                <Stat label={t('Sources', '来源')} value={qualityReport?.count || 0} />
                                <Stat label={t('Average', '平均分')} value={qualityReport?.average_score || 0} />
                                <Stat label={t('Actions', '动作')} value={qualityPlan?.actions?.length || 0} />
                            </div>
                            <KeyValueList values={[...topCounts(qualityReport?.grades, 4), ...topCounts(qualityReport?.signals, 6), ...topCounts(qualityReport?.actions, 6)]} empty={t('No report yet.', '暂无报告。')} />
                        </PanelBlock>
                        <PanelBlock title={t('Maintenance Plan', '维护计划')}>
                            {(qualityPlan?.actions || []).length ? <div className="knowledge-list">{(qualityPlan?.actions || []).map((action, index) => (
                                <div key={`${action.kind || index}`} className="knowledge-row">
                                    <div className="knowledge-row-main">
                                        <strong>{action.title || action.kind}</strong>
                                        <span className="knowledge-muted-line">{[action.description, action.severity, action.count ? `${action.count} sources` : '', action.signals?.join(', ')].filter(Boolean).join(' · ')}</span>
                                    </div>
                                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={!!busy} onClick={() => executeQualityAction(action)}>{qualityOptions.dryRun ? t('Preview', '预览') : t('Run', '执行')}</button>
                                </div>
                            ))}</div> : <div className="knowledge-empty">{t('No plan has been built.', '尚未生成维护计划。')}</div>}
                        </PanelBlock>
                    </div>
                </div>
            )}

            {operationResult && (lastOperationIsQuality || lastOperationIsJob || operationSummaryModel?.hasContent) ? (
                <PanelBlock title={t('Last Operation', '最近操作')}>
                    {lastOperationIsQuality ? (
                        <ExecutionSummary t={t} result={executionResult} context={executionContext} />
                    ) : lastOperationIsJob ? (
                        <ImportJobSummary t={t} job={importJob} />
                    ) : operationSummaryModel ? (
                        <OperationResultSummary t={t} model={operationSummaryModel} />
                    ) : null}
                </PanelBlock>
            ) : null}
                </div>
            </div>
        </section>
        <KnowledgeImportDialog
            key={importDialogKey}
            open={showImportDialog}
            onClose={() => {
                setShowImportDialog(false);
                knowledgeImportGlobal?.setDialogOpen(false);
            }}
            onJobUpdate={job => {
                if (job) setImportJob(prev => mergeKnowledgeImportJobSnapshot(prev, job) || job);
                else if (!knowledgeImportGlobal) setImportJob(null);
                knowledgeImportGlobal?.publishJob(job);
            }}
            restoreJob={knowledgeImportGlobal ? knowledgeImportGlobal.job : importJob}
            supportedExts={capabilities?.default_include_exts}
            t={t}
            lang={lang || 'en'}
        />
        {confirmDialog.show && (
            <ConfirmDialog
                title={confirmDialog.title}
                message={confirmDialog.message}
                t={confirmT}
                confirmPending={enterprisePurgePending}
                onCancel={() => {
                    if (enterprisePurgePending) return;
                    setConfirmDialog(prev => ({ ...prev, show: false }));
                }}
                onConfirm={confirmDialog.onConfirm}
            />
        )}
        </>
    );
}

function PanelBlock({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
    return <div className={['knowledge-block', className].filter(Boolean).join(' ')}><h3 className="knowledge-block-title">{title}</h3><div className="knowledge-block-body">{children}</div></div>;
}

function facetFilterValue(item: SearchFacetBucket, group: KnowledgeSearchFacetGroup): string {
    if (group === 'sources') return String(item.source_id || item.label || '').trim();
    if (group === 'domains') return String(item.domain || item.label || '').trim();
    if (group === 'collections') return String(item.collection_id || '').trim();
    return String(item.label || item.kind || '').trim();
}

function FacetGroups({
    facets,
    empty,
    t,
    form,
    disabled,
    onToggle,
}: {
    facets: SearchFacetsResult | null;
    empty: string;
    t: (en: string, zhHans: string, zhHant?: string) => string;
    form: KnowledgeSearchFormFilters;
    disabled?: boolean;
    onToggle: (group: KnowledgeSearchFacetGroup, value: string) => void;
}) {
    const groups = ([
        { key: 'result_types' as const, title: t('Result type', '结果类型'), items: facets?.result_types || [] },
        { key: 'source_kinds' as const, title: t('Source kind', '来源种类'), items: facets?.source_kinds || [] },
        { key: 'domains' as const, title: t('Domain', '域名'), items: facets?.domains || [] },
        { key: 'labels' as const, title: t('Labels', '标签'), items: facets?.labels || [] },
        { key: 'collections' as const, title: t('Collections', '文集'), items: facets?.collections || [] },
        { key: 'sources' as const, title: t('Sources', '来源'), items: facets?.sources || [] },
    ]).map(group => ({
        ...group,
        chips: group.items.flatMap(item => {
            if (group.key === 'sources' && !String(item.source_id || '').trim()) return [];
            if (group.key === 'collections' && !String(item.collection_id || '').trim()) return [];
            const value = facetFilterValue(item, group.key);
            const label = String(item.label || item.kind || item.domain || '').trim();
            if (!value || !label) return [];
            const count = Number(item.count || 0);
            return [{ value, label: count ? `${label} ${count}` : label, ...splitKnowledgeFacetChip(label, count) }];
        }),
    })).filter(group => group.chips.length);
    if (!groups.length) return <div className="knowledge-empty">{empty}</div>;
    return (
        <div className="knowledge-facet-groups" data-testid="knowledge-search-facet-groups">
            {groups.map(group => {
                const clusters = clusterKnowledgeFacetChips(group.chips);
                const namedClusters = clusters.filter(cluster => cluster.kicker).length;
                const splitClusters = namedClusters > 1 || (namedClusters >= 1 && clusters.length > namedClusters);
                return (
                    <div key={group.key} className="knowledge-facet-group" data-facet={group.key}>
                        <div className="knowledge-facet-group-title">{group.title}</div>
                        {(splitClusters ? clusters : [{ kicker: '', chips: group.chips }]).map(cluster => (
                            <div key={cluster.kicker || group.key} className={splitClusters ? 'knowledge-facet-subgroup' : undefined}>
                                {splitClusters && cluster.kicker ? <div className="knowledge-facet-subgroup-title">{cluster.kicker}</div> : null}
                                <div className="knowledge-chip-list knowledge-facet-chip-list">
                                    {cluster.chips.map(chip => {
                                        const active = knowledgeSearchFacetActive(form, group.key, chip.value);
                                        const showKicker = !splitClusters && !!chip.kicker;
                                        return (
                                            <button
                                                key={`${group.key}-${chip.value}`}
                                                type="button"
                                                className={['knowledge-chip', 'knowledge-facet-chip', active ? 'knowledge-chip--active' : ''].filter(Boolean).join(' ')}
                                                aria-pressed={active}
                                                aria-label={chip.label}
                                                disabled={disabled}
                                                title={chip.label}
                                                data-testid={`knowledge-search-facet-${group.key}-${chip.value}`}
                                                onClick={() => onToggle(group.key, chip.value)}
                                            >
                                                {showKicker ? <span className="knowledge-facet-chip-kicker">{chip.kicker}</span> : null}
                                                <span className="knowledge-facet-chip-name">{chip.name}</span>
                                                {chip.count ? <span className="knowledge-facet-chip-count">{chip.count}</span> : null}
                                            </button>
                                        );
                                    })}
                                </div>
                            </div>
                        ))}
                    </div>
                );
            })}
        </div>
    );
}

function KeyValueList({ values, empty }: { values: string[]; empty: string }) {
    const cleanValues = values.map(value => String(value || '').trim()).filter(Boolean);
    if (!cleanValues.length) return <div className="knowledge-empty">{empty}</div>;
    return <div className="knowledge-chip-list">{cleanValues.map(value => <span key={value} className="knowledge-chip">{value}</span>)}</div>;
}

function buildHighlightRegex(query: string): RegExp | null {
    if (!query) return null;
    const keywords = query.split(/\s+/).filter(k => k.length > 0);
    if (!keywords.length) return null;
    const escaped = keywords.map(k => k.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'));
    return new RegExp(`(${escaped.join('|')})`, 'gi');
}

function highlightText(text: string, regex: RegExp | null): React.ReactNode {
    if (!regex || !text) return text;
    const parts = text.split(regex);
    if (parts.length <= 1) return text;
    return <>{parts.map((part, i) => {
        if (!part) return null;
        // split with capturing group: odd indices are matches
        return i % 2 === 1 ? <mark key={i} className="knowledge-highlight-mark">{part}</mark> : part;
    })}</>;
}

function ImageResultThumbnail({ assetID, title }: { assetID: string; title: string }) {
    const [thumbPath, setThumbPath] = useState('');
    const [lightboxOpen, setLightboxOpen] = useState(false);
    const [previewSrc, setPreviewSrc] = useState('');
    const [loadingPreview, setLoadingPreview] = useState(false);

    useEffect(() => {
        if (!assetID) return;
        let cancelled = false;
        (async () => {
            try {
                const paths = await KnowledgeGetImageAssetPaths(assetID);
                if (!cancelled) setThumbPath(paths?.thumb_data_url || '');
            } catch {
                if (!cancelled) setThumbPath('');
            }
        })();
        return () => { cancelled = true; };
    }, [assetID]);

    useEffect(() => {
        if (!lightboxOpen) return;
        const onKey = (e: KeyboardEvent) => {
            if (e.key === 'Escape') setLightboxOpen(false);
        };
        window.addEventListener('keydown', onKey);
        return () => window.removeEventListener('keydown', onKey);
    }, [lightboxOpen]);

    const handleOpenLightbox = async () => {
        setLightboxOpen(true);
        if (previewSrc) return;
        setLoadingPreview(true);
        try {
            const preview = typeof KnowledgeGetImagePreview === 'function'
                ? await KnowledgeGetImagePreview(assetID)
                : null;
            setPreviewSrc(preview?.preview_data_url || thumbPath || '');
        } catch {
            setPreviewSrc(thumbPath || '');
        } finally {
            setLoadingPreview(false);
        }
    };

    const handleOpenExternal = async () => {
        try {
            await KnowledgeOpenImageAsset(assetID);
        } catch (e) {
            console.warn('[knowledge-image] open failed:', e);
        }
    };

    return (
        <>
            <button
                type="button"
                className="knowledge-image-thumb"
                onClick={handleOpenLightbox}
                title={`${title} (click to preview)`}
            >
                {thumbPath ? (
                    <img src={thumbPath} alt={title} loading="lazy" />
                ) : (
                    <span className="knowledge-chip knowledge-chip--image" aria-label={title}>IMG</span>
                )}
            </button>
            {lightboxOpen ? (
                <div
                    role="dialog"
                    aria-modal="true"
                    aria-label={title}
                    onClick={() => setLightboxOpen(false)}
                    style={{
                        position: 'fixed',
                        inset: 0,
                        zIndex: 9999,
                        background: 'var(--theme-overlay)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        padding: '24px',
                    }}
                >
                    <div
                        onClick={event => event.stopPropagation()}
                        style={{
                            background: 'var(--theme-surface)',
                            color: 'var(--theme-text-primary)',
                            border: '1px solid var(--theme-border)',
                            borderRadius: 'var(--radius-lg)',
                            padding: '16px',
                            maxWidth: '90vw',
                            maxHeight: '88vh',
                            display: 'flex',
                            flexDirection: 'column',
                            gap: '12px',
                            boxShadow: 'var(--shadow-xl)',
                        }}
                    >
                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '16px' }}>
                            <strong style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', maxWidth: '60vw' }}>{title}</strong>
                            <div style={{ display: 'flex', gap: '8px' }}>
                                <button type="button" className="knowledge-button knowledge-button--secondary" onClick={handleOpenExternal}>
                                    Open original
                                </button>
                                <button type="button" className="knowledge-button knowledge-button--secondary" onClick={() => setLightboxOpen(false)}>
                                    Close
                                </button>
                            </div>
                        </div>
                        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'center', minWidth: '240px', minHeight: '160px', overflow: 'auto' }}>
                            {loadingPreview ? (
                                <span className="knowledge-muted-line">Loading preview...</span>
                            ) : (previewSrc || thumbPath) ? (
                                <img
                                    src={previewSrc || thumbPath}
                                    alt={title}
                                    style={{ maxWidth: '80vw', maxHeight: '72vh', objectFit: 'contain', borderRadius: '6px' }}
                                />
                            ) : (
                                <span className="knowledge-muted-line">Preview unavailable</span>
                            )}
                        </div>
                    </div>
                </div>
            ) : null}
        </>
    );
}

function ResultList({ results, empty, query, t, busy, onDelete }: {
    results: SearchResult[];
    empty: string;
    query?: string;
    t: (en: string, zhHans: string, zhHant?: string) => string;
    busy?: string;
    onDelete: (result: SearchResult) => void;
}) {
    if (!results.length) return <div className="knowledge-empty">{empty}</div>;
    const regex = buildHighlightRegex((query || '').trim());
    return <div className="knowledge-list">{results.map((result, index) => {
        const isImage = result.node_type === 'image' || result.source?.kind === 'image';
        const imageAssetID = String(result.media?.asset_id || (result.source?.kind === 'image' ? result.source?.id : '') || '').trim();
        const isTableRow = result.result_type === 'table_row';
        const canDelete = knowledgeSearchFragmentDeletable(result);
        const plainLabel = isTableRow
            ? (result.claim || result.source?.title || result.source?.relative_path || 'Table row')
            : result.result_type === 'fact'
                ? (knowledgeHitTitle(result) || result.card_title || result.source?.title || 'Result')
                : (result.card_title || result.node_title || result.subject || result.source?.title || result.source?.relative_path || 'Result');
        const sourceLabel = result.result_type === 'fact'
            ? plainLabel
            : (knowledgeEnterpriseLabel(plainLabel, result.source?.title, result.library_id) || plainLabel);
        const meta = [
            result.result_type,
            result.source?.kind,
            isTableRow && result.sheet_name ? `sheet ${result.sheet_name}` : '',
            isTableRow && result.row_index ? `row ${result.row_index}` : '',
            result.column_name ? `column ${result.column_name}` : '',
            result.source?.relative_path || result.source?.uri,
            result.score ? `score ${result.score.toFixed(3)}` : '',
        ].filter(Boolean).join(' · ');
        const snippet = result.result_type === 'fact'
            ? knowledgeHitPreview(result)
            : (result.summary || result.claim || result.snippet || [result.subject, result.predicate, result.object].filter(Boolean).join(' '));
        const rowKey = knowledgeResultKey(result, index);
        return (
            <div key={rowKey} className={`knowledge-row ${isImage ? 'knowledge-row--image' : ''}`}>
                {isImage && imageAssetID ? <ImageResultThumbnail assetID={imageAssetID} title={sourceLabel} /> : null}
                <div className="knowledge-row-main">
                    <strong>
                        {isImage && <span className="knowledge-chip knowledge-chip--image">IMG</span>}
                        {isTableRow && <span className="knowledge-chip knowledge-chip--badge">ROW</span>}
                        {highlightText(sourceLabel, regex)}
                    </strong>
                    <span className="knowledge-muted-line">{meta}</span>
                    <span className="knowledge-result-snippet" title={snippet}>{highlightText(snippet, regex)}</span>
                </div>
                {canDelete ? (
                    <button
                        type="button"
                        className="knowledge-button knowledge-button--danger knowledge-row-delete"
                        disabled={!!busy}
                        data-testid={`knowledge-search-delete-${rowKey}`}
                        aria-label={t('Delete fragment', '删除片段')}
                        title={t('Delete fragment', '删除片段')}
                        onClick={event => {
                            event.preventDefault();
                            event.stopPropagation();
                            onDelete(result);
                        }}
                    >
                        {t('Delete', '删除')}
                    </button>
                ) : null}
            </div>
        );
    })}</div>;
}

function ExecutionSummary({ t, result, context }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    result: SourceQualityMaintenanceExecuteResult;
    context: { source?: string; action?: string; dryRun?: boolean } | null;
}) {
    const sourceIDs = knowledgeExecutionResultSourceIDs(result, 12);
    const failures = knowledgeExecutionFailureDetails(result, 8);
    const label = knowledgeQualityExecutionContextLabel(context);
    return (
        <div className="knowledge-stack">
            <div className="knowledge-stats-grid">
                <Stat label={t('Mode', '模式')} value={result.dry_run ? t('Preview', '预览') : t('Run', '执行')} />
                <Stat label={t('Actions', '动作')} value={result.results?.length || 0} />
                <Stat label={t('Sources', '来源')} value={result.count || sourceIDs.length || 0} />
                <Stat label={t('Failures', '失败')} value={failures.length} />
            </div>
            {label ? <div className="knowledge-muted-line">{label}</div> : null}
            {sourceIDs.length ? <div className="knowledge-muted-line">{knowledgeExecutionSourceFilterLabel(label, sourceIDs.length)}</div> : null}
            <KeyValueList values={sourceIDs} empty={t('No affected sources reported.', '未报告受影响来源。')} />
            {failures.length ? (
                <div className="knowledge-list">
                    {failures.map((failure, index) => (
                        <div key={`${failure.action}-${failure.sourceID}-${index}`} className="knowledge-failure-row">
                            <strong>{failure.action || t('Execution', '执行')}</strong>
                            <span className="knowledge-muted-line">{failure.sourceID}</span>
                            <span>{failure.error}</span>
                        </div>
                    ))}
                </div>
            ) : null}
        </div>
    );
}

function ImportJobSummary({ t, job }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    job: ImportJob;
}) {
    return (
        <div className="knowledge-job-status">
            <strong>{t('Directory Import', '目录导入')} {job.id}</strong>
            <span className="knowledge-muted-line">{[job.status, job.result?.root_path, job.result?.current_file, job.error].filter(Boolean).join(' · ')}</span>
            <div className="knowledge-stats-grid">
                <Stat label={t('Processed', '已处理')} value={job.result?.processed_files || 0} />
                <Stat label={t('Imported', '已导入')} value={job.result?.imported_files || 0} />
                <Stat label={t('Skipped', '已跳过')} value={job.result?.skipped_files || 0} />
                <Stat label={t('Failed', '失败')} value={job.result?.failed_files || 0} />
            </div>
        </div>
    );
}

function knowledgeFolderWatchError(t: (en: string, zhHans: string, zhHant?: string) => string, err: any) {
    const message = String(err?.message || err || '');
    const covered = message.match(/already covered by\s+(.+)$/);
    if (covered) {
        return t(`That folder is already covered by ${covered[1]}.`, `该文件夹已在监控范围内：${covered[1]}`);
    }
    if (message.includes('application data directory')) {
        return t('Choose a folder outside the application data directory.', '请选择应用数据目录以外的文件夹。');
    }
    if (message.includes('too many watched folders')) {
        return t('You can watch up to 16 folders. Remove one to add another.', '最多监控 16 个文件夹。请先移除一个再添加。');
    }
    if (message.includes('does not exist')) {
        return t('That folder does not exist.', '文件夹不存在。');
    }
    if (message.includes('not a folder')) {
        return t('Choose a folder.', '请选择文件夹。');
    }
    return message;
}

function knowledgeFolderWatchStatusLabel(t: (en: string, zhHans: string, zhHant?: string) => string, status?: string) {
    switch (status) {
        case 'importing':
            return t('Importing', '导入中');
        case 'error':
            return t('Failed', '失败');
        case 'missing':
            return t('Folder missing', '文件夹不存在');
        default:
            return t('Watching', '监控中');
    }
}

function knowledgeFolderWatchNotice(t: (en: string, zhHans: string, zhHant?: string) => string, watch: KnowledgeFolderWatch) {
    const message = String(watch.last_error || '');
    if (!message) return '';
    if (watch.status === 'missing' && message === 'folder does not exist') return '';
    const limited = message.match(/^stopped watching new directories after (\d+)$/);
    if (limited) {
        return t(
            `Stopped watching new directories after ${limited[1]}.`,
            `已停止监控新的子目录（上限 ${limited[1]}）。`,
        );
    }
    if (message === 'folder does not exist') {
        return t('That folder does not exist.', '文件夹不存在。');
    }
    const failed = message.match(/^failed (\d+) file\(s\)$/);
    if (failed) {
        return t(`Failed to import ${failed[1]} file(s).`, `${failed[1]} 个文件导入失败。`);
    }
    return message;
}

const knowledgeFolderWatchDateFormatter = new Intl.DateTimeFormat(undefined, {
    year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: '2-digit', second: '2-digit',
});

function knowledgeFolderWatchTime(value?: string) {
    if (!value) return '';
    const date = new Date(value);
    if (Number.isNaN(date.getTime()) || date.getFullYear() < 2000) return '';
    return knowledgeFolderWatchDateFormatter.format(date);
}

function knowledgeFolderWatchFileParts(path?: string) {
    const value = String(path || '').trim().replace(/\\/g, '/');
    const parts = value.split('/').filter(Boolean);
    if (!parts.length) return { dir: '', name: '' };
    return {
        dir: parts.length > 1 ? parts.slice(0, -1).join('/') : '',
        name: parts[parts.length - 1],
    };
}

function knowledgeFolderWatchStepLabel(t: (en: string, zhHans: string, zhHant?: string) => string, step?: string) {
    switch (step) {
        case 'scanning':
            return t('Scanning...', '正在扫描...');
        case 'hashing':
            return t('Checking files...', '正在校验...');
        case 'preparing':
            return t('Preparing...', '准备中...');
        case 'saving':
            return t('Saving source...', '保存来源...');
        case 'parsing':
            return t('Parsing document...', '解析文档...');
        case 'indexing':
            return t('Indexing content...', '索引内容...');
        case 'indexing_rows':
            return t('Indexing rows...', '索引行数据...');
        case 'distilling':
            return t('Generating cards...', '生成知识卡片...');
        case 'embedding':
            return t('Building vector index...', '构建向量索引...');
        case 'linking':
            return t('Linking topics...', '关联主题...');
        case 'post_index':
            return t('Background indexing...', '后台索引中...');
        case 'processing image':
            return t('Processing image...', '处理图片...');
        default:
            return '';
    }
}

function knowledgeFolderWatchPhase(step?: string) {
    if (step === 'scanning') return 'scanning';
    if (step === 'hashing') return 'hashing';
    if (step === 'linking' || step === 'embedding' || step === 'post_index') return 'post';
    return 'files';
}

// File progress plus the current file's step, so one long document still moves the bar.
// Scanning, hashing, and post-import linking stay indeterminate: a filled bar there
// either jumps backward when file import starts, or sits at 100% while linking continues.
function knowledgeFolderWatchPercent(watch: KnowledgeFolderWatch): number | null {
    if (watch.status !== 'importing') return null;
    if (knowledgeFolderWatchPhase(watch.current_step) !== 'files') return null;
    const total = Number(watch.total_files) || 0;
    if (total <= 0) return null;
    const processed = Math.min(Math.max(Number(watch.processed_files) || 0, 0), total);
    let fraction = processed / total;
    const step = Math.max(0, Math.min(100, Number(watch.step_progress) || 0)) / 100;
    if (watch.current_file && processed < total && step > 0) {
        fraction += step / total;
    }
    return Math.max(0, Math.min(100, Math.round(fraction * 100)));
}

function FolderWatchImportProgress({ t, watch }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    watch: KnowledgeFolderWatch;
}) {
    const percent = knowledgeFolderWatchPercent(watch);
    const file = knowledgeFolderWatchFileParts(watch.current_file);
    const step = knowledgeFolderWatchStepLabel(t, watch.current_step);
    const total = Number(watch.total_files) || 0;
    const processed = Number(watch.processed_files) || 0;
    const indeterminate = percent == null;
    const action = step || t('Importing', '导入中');
    const label = file.name ? `${action} ${file.name}` : action;
    const failed = Number(watch.failed_files) || 0;
    const phase = knowledgeFolderWatchPhase(watch.current_step);
    const meta = (phase === 'hashing' || phase === 'post') && total > 0
        ? `${processed}/${total}`
        : indeterminate
            ? (processed > 0 ? t(`${processed} found`, `已发现 ${processed}`) : t('Importing', '导入中'))
            : `${percent}% · ${processed}/${total}`;
    return (
        <div className="knowledge-watch-progress" data-testid="knowledge-watch-progress">
            <div className="knowledge-watch-progress-header">
                <div
                    className="knowledge-watch-progress-track"
                    role="progressbar"
                    aria-label={label}
                    aria-valuemin={indeterminate ? undefined : 0}
                    aria-valuemax={indeterminate ? undefined : 100}
                    aria-valuenow={indeterminate ? undefined : percent}
                    aria-valuetext={indeterminate ? (step || t('Importing', '导入中')) : `${percent}%`}
                >
                    <div
                        className="knowledge-watch-progress-fill"
                        data-indeterminate={indeterminate ? 'true' : 'false'}
                        style={indeterminate ? undefined : { width: `${percent}%` }}
                    />
                </div>
                <span className="knowledge-watch-progress-meta">
                    {meta}{failed > 0 ? ` · ${t(`${failed} failed`, `失败 ${failed}`)}` : ''}
                </span>
            </div>
            {(file.name || step) ? (
                <div className="knowledge-watch-progress-line">
                    {file.name ? (
                        <span className="knowledge-watch-progress-file" title={watch.current_file || file.name}>
                            {file.dir ? <span className="knowledge-watch-progress-dir">{file.dir}/</span> : null}
                            <span className="knowledge-watch-progress-name" data-testid="knowledge-watch-current-file">{file.name}</span>
                        </span>
                    ) : null}
                    {step ? <span className="knowledge-watch-progress-step">{step}</span> : null}
                </div>
            ) : null}
        </div>
    );
}

// KnowledgeCloudSyncPanel shows the automatic local→cloud library sync:
// what MBot reads while this computer is offline. The backend emits
// knowledge:cloud-sync-status after every reconcile, so the panel only
// refreshes on events and on mount.
function KnowledgeCloudSyncPanel({ t }: { t: (en: string, zhHans: string, zhHant?: string) => string }) {
    const [status, setStatus] = useState<any>(null);
    const [busy, setBusy] = useState('');
    const [error, setError] = useState('');

    const refresh = useCallback(async () => {
        try {
            setStatus(await KnowledgeCloudSyncStatus());
        } catch {
            // A status read failing is rare and self-heals on the next event.
        }
    }, []);

    useEffect(() => {
        void refresh();
        const off = EventsOn('knowledge:cloud-sync-status', () => {
            void refresh();
        });
        return () => {
            if (typeof off === 'function') off();
        };
    }, [refresh]);

    const toggle = async (enabled: boolean) => {
        setBusy('toggle');
        setError('');
        try {
            await KnowledgeCloudSyncSetEnabled(enabled);
            await refresh();
        } catch (err: any) {
            setError(String(err?.message || err || ''));
        } finally {
            setBusy('');
        }
    };

    const syncNow = async () => {
        setBusy('now');
        setError('');
        try {
            await KnowledgeCloudSyncNow();
            await refresh();
        } catch (err: any) {
            setError(String(err?.message || err || ''));
        } finally {
            setBusy('');
        }
    };

    const enabled = !!status?.enabled;
    const lines = [
        status?.last_sync_at ? `${t('Last sync', '上次同步')} ${knowledgeFolderWatchTime(status.last_sync_at)}` : '',
        typeof status?.mapped === 'number' ? `${t('Synced sources', '已同步来源')} ${status.mapped}` : '',
        typeof status?.pending_push === 'number' && status.pending_push > 0 ? `${t('Waiting to push', '待推送')} ${status.pending_push}` : '',
        status?.running ? t('Syncing now...', '同步中...') : '',
        status?.last_error || '',
    ].filter(Boolean);

    return (
        <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-cloud" aria-labelledby="knowledge-tab-cloud" data-testid="knowledge-cloud-panel">
            <PanelBlock title={t('MBot cloud library sync', 'MBot 云端知识库同步')}>
                <p className="knowledge-muted-line">
                    {t(
                        'New, changed, and deleted knowledge on this computer is pushed to the account cloud library automatically, so MBot can answer from it even while this computer is offline. The live search on this computer keeps working as before.',
                        '本机知识库的新增、修改和删除会自动推送到账号云端库，MBot 在这台电脑离线时也能查到。本机的实时检索不受影响。',
                    )}
                </p>
                <div className="knowledge-inline-actions">
                    <label className="knowledge-checkbox">
                        <input
                            type="checkbox"
                            checked={enabled}
                            disabled={busy === 'toggle'}
                            onChange={event => void toggle(event.target.checked)}
                            data-testid="knowledge-cloud-toggle"
                        />
                        {t('Sync local updates to the cloud library', '把本机更新同步到云端库')}
                    </label>
                    <button type="button" className="knowledge-button knowledge-button--secondary" disabled={busy === 'now' || !enabled} onClick={() => void syncNow()}>
                        {busy === 'now' ? t('Syncing...', '同步中...') : t('Sync now', '立即同步')}
                    </button>
                </div>
                {!enabled ? (
                    <div className="knowledge-alert knowledge-alert--info">
                        <span>{t('Sync is off: MBot can only read this computer\'s knowledge live, while the computer is online.', '同步已关闭：MBot 只能在本机在线时实时读到这台电脑的知识。')}</span>
                    </div>
                ) : null}
                {error ? <div className="knowledge-alert knowledge-alert--error">{error}</div> : null}
                {lines.length ? <KeyValueList values={lines} empty="" /> : null}
            </PanelBlock>
        </div>
    );
}

function FolderWatchPanel({ t }: { t: (en: string, zhHans: string, zhHant?: string) => string }) {
    const [watches, setWatches] = useState<KnowledgeFolderWatch[]>([]);
    const [error, setError] = useState('');
    const [busy, setBusy] = useState('');
    const watchLoadGen = useRef(0);

    const loadWatches = useCallback(async () => {
        const gen = ++watchLoadGen.current;
        const items = await KnowledgeListFolderWatches();
        if (gen !== watchLoadGen.current) return;
        setWatches(Array.isArray(items) ? items as KnowledgeFolderWatch[] : []);
    }, []);

    useEffect(() => {
        let cancelled = false;
        void loadWatches().catch((err: any) => {
            if (!cancelled) setError(knowledgeFolderWatchError(t, err));
        });
        const off = EventsOn('knowledge:folder-watch', (items: KnowledgeFolderWatch[]) => {
            watchLoadGen.current += 1;
            if (Array.isArray(items)) setWatches(items);
        });
        return () => {
            cancelled = true;
            watchLoadGen.current += 1;
            if (typeof off === 'function') off();
        };
    }, [loadWatches, t]);

    const addFolder = async () => {
        setBusy('add');
        setError('');
        try {
            const added = await KnowledgeBrowseAddFolderWatch();
            if (added && (added as KnowledgeFolderWatch).path) {
                await loadWatches();
            }
        } catch (err: any) {
            setError(knowledgeFolderWatchError(t, err));
        } finally {
            setBusy('');
        }
    };

    const removeFolder = async (watch: KnowledgeFolderWatch) => {
        const id = String(watch.id || '').trim();
        if (!id) return;
        setBusy(id);
        setError('');
        try {
            await KnowledgeRemoveFolderWatch(id);
            await loadWatches();
        } catch (err: any) {
            setError(knowledgeFolderWatchError(t, err));
        } finally {
            setBusy('');
        }
    };

    return (
        <div className="knowledge-stack" role="tabpanel" id="knowledge-panel-watch" aria-labelledby="knowledge-tab-watch" data-testid="knowledge-watch-panel">
            <PanelBlock title={t('Watched folders', '监控文件夹')}>
                <p className="knowledge-muted-line">
                    {t(
                        'Add folders to import their documents into the knowledge base. Existing files are imported when a folder is added, and new or changed files are imported afterwards. Removing a folder stops watching it and keeps documents that were already imported.',
                        '添加文件夹后，现有文档会导入知识库，之后的新增和修改也会导入。从列表移除文件夹只会停止监控，已导入的内容会保留。',
                    )}
                </p>
                <div className="knowledge-inline-actions">
                    <button type="button" className="knowledge-button knowledge-button--primary" disabled={busy === 'add'} onClick={() => void addFolder()}>
                        {busy === 'add' ? t('Choosing...', '选择中...') : t('Add folder', '添加文件夹')}
                    </button>
                </div>
                {error ? <div className="knowledge-alert knowledge-alert--error">{error}</div> : null}
                {watches.length ? (
                    <div className="knowledge-list" data-testid="knowledge-watch-list">
                        {watches.map(watch => {
                            const id = String(watch.id || watch.path || '');
                            const importedAt = knowledgeFolderWatchTime(watch.last_import_at);
                            const detail = [
                                knowledgeFolderWatchStatusLabel(t, watch.status),
                                importedAt ? `${t('Last import', '上次导入')} ${importedAt}` : '',
                                importedAt ? t(
                                    `${watch.imported_files || 0} imported, ${watch.skipped_files || 0} skipped, ${watch.failed_files || 0} failed`,
                                    `导入 ${watch.imported_files || 0}，跳过 ${watch.skipped_files || 0}，失败 ${watch.failed_files || 0}`,
                                ) : '',
                                watch.last_file || '',
                                knowledgeFolderWatchNotice(t, watch),
                            ].filter(Boolean).join(' · ');
                            const importing = watch.status === 'importing';
                            return (
                                <div key={id} className="knowledge-row">
                                    <div className="knowledge-row-main knowledge-watch-row-main">
                                        <strong>{watch.path}</strong>
                                        {importing ? (
                                            <FolderWatchImportProgress t={t} watch={watch} />
                                        ) : (
                                            <span className="knowledge-muted-line">{detail}</span>
                                        )}
                                    </div>
                                    <button
                                        type="button"
                                        className="knowledge-button knowledge-button--secondary knowledge-row-delete"
                                        disabled={!!busy}
                                        aria-label={t(`Remove watch ${watch.path}`, `移除监控 ${watch.path}`)}
                                        onClick={() => void removeFolder(watch)}
                                    >
                                        {t('Remove', '移除')}
                                    </button>
                                </div>
                            );
                        })}
                    </div>
                ) : (
                    <div className="knowledge-empty">{t('No folders are being watched.', '还没有监控文件夹。')}</div>
                )}
            </PanelBlock>
        </div>
    );
}

function MetadataControls({ t, labels, topicHint, saveScope, distillMode, distillModes, onChange }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    labels: string;
    topicHint: string;
    saveScope: string;
    distillMode: string;
    distillModes: string[];
    onChange: (patch: any) => void;
}) {
    return (
        <div className="knowledge-compact-grid">
            <input className="knowledge-input" value={labels} onChange={event => onChange({ labels: event.target.value })} placeholder={t('Labels', '标签')} />
            <input className="knowledge-input" value={topicHint} onChange={event => onChange({ topicHint: event.target.value })} placeholder={t('Topic hint', '主题提示')} />
            <select className="knowledge-input" value={saveScope} onChange={event => onChange({ saveScope: event.target.value })}>
                <option value="project">{t('Project', '项目')}</option>
                <option value="personal">{t('Personal', '个人')}</option>
                <option value="local_only">{t('Local only', '仅本地')}</option>
            </select>
            <select className="knowledge-input" value={distillMode} onChange={event => onChange({ distillMode: event.target.value })} aria-label={t('Distill mode', '提炼模式')}>
                <option value="">{t('Default distill mode', '默认提炼模式')}</option>
                {distillModes.map(mode => <option key={mode} value={mode}>{knowledgeOptionDisplayLabel('distill_mode', mode, t)}</option>)}
            </select>
        </div>
    );
}

function SourceFilters({ t, filter, coverageOptions, onChange, onSubmit, action, compact }: {
    t: (en: string, zhHans: string, zhHant?: string) => string;
    filter: { query: string; kind: string; status: string; coverage: string; domain: string; labels: string; limit: number };
    coverageOptions: string[];
    onChange: (filter: any) => void;
    onSubmit?: () => void;
    action?: ReactNode;
    compact?: boolean;
}) {
    const onInputKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
        if (event.key !== 'Enter' || event.nativeEvent.isComposing || !onSubmit) return;
        event.preventDefault();
        onSubmit();
    };
    const content = (
        <div className="knowledge-source-filter-bar">
            <div className="knowledge-source-filter-primary">
                <input className="knowledge-input" value={filter.query} onChange={event => onChange({ ...filter, query: event.target.value })} onKeyDown={onInputKeyDown} placeholder={t('Query', '按标题或路径筛选...')} />
                <select className="knowledge-input" value={filter.kind || 'all'} onChange={event => onChange({ ...filter, kind: event.target.value })} aria-label={t('Kind filter', '类型筛选')}>
                    <option value="all">{t('All kinds', '全部种类')}</option>
                    {sourceKindOptions.map(option => <option key={option} value={option}>{knowledgeOptionDisplayLabel('source_kind', option, t)}</option>)}
                    {filter.kind && filter.kind !== 'all' && !sourceKindOptions.includes(filter.kind) ? <option value={filter.kind}>{filter.kind}</option> : null}
                </select>
                <select className="knowledge-input" value={filter.status} onChange={event => onChange({ ...filter, status: event.target.value })} aria-label={t('Status filter', '状态筛选')}>
                    <option value="all">{t('All statuses', '全部状态')}</option>
                    <option value="active">{t('Active (non-disabled)', '启用中（非禁用）')}</option>
                    {sourceStatusOptions.map(option => <option key={option} value={option}>{knowledgeOptionDisplayLabel('status', option, t)}</option>)}
                </select>
                {action}
            </div>
            <details className="knowledge-advanced-details">
                <summary className="knowledge-details-summary">{t('More filters (coverage, domain, labels, limit)', '更多筛选（索引状态、域名、标签与条数）')}</summary>
                <div className="knowledge-compact-grid">
                    <select className="knowledge-input" value={filter.coverage} onChange={event => onChange({ ...filter, coverage: event.target.value })} aria-label={t('Coverage filter', '覆盖筛选')}>
                        {coverageOptions.map(option => <option key={option} value={option}>{knowledgeOptionDisplayLabel('coverage', option, t)}</option>)}
                    </select>
                    <input className="knowledge-input" value={filter.domain} onChange={event => onChange({ ...filter, domain: event.target.value })} onKeyDown={onInputKeyDown} placeholder={t('Domain', '域名')} />
                    <input className="knowledge-input" value={filter.labels} onChange={event => onChange({ ...filter, labels: event.target.value })} onKeyDown={onInputKeyDown} placeholder={t('Labels', '标签')} />
                    <label className="knowledge-field">
                        <span className="knowledge-field-label">{t('Limit', '条数上限')}</span>
                        <input
                            className="knowledge-input"
                            type="number"
                            min={1}
                            max={5000}
                            value={filter.limit}
                            onChange={event => onChange({ ...filter, limit: Number(event.target.value) })}
                            data-testid="knowledge-source-filter-limit"
                        />
                    </label>
                </div>
            </details>
        </div>
    );
    if (compact) return content;
    return <PanelBlock title={t('Filters', '筛选')}>{content}</PanelBlock>;
}

function Stat({ label, value, tone }: { label: string; value: string | number; tone?: 'ok' | 'warning' | 'error' | 'neutral' }) {
    return (
        <div className="knowledge-stat" data-tone={tone}>
            <div className="knowledge-stat-label">{label}</div>
            <div className="knowledge-stat-value">
                {tone ? <span className="knowledge-status-dot" aria-hidden="true" /> : null}
                <span>{value}</span>
            </div>
        </div>
    );
}

export function parseURLBatch(value: string): string[] {
    return uniqueNormalizedParts(String(value || '').split(/[\s,;，；、]+/), item => item.trim());
}

export function parseDomainList(value: string): string[] {
    return uniqueNormalizedParts(String(value || '').split(/[\s,;，；、]+/), normalizeKnowledgeDomainFilter);
}

export function parseLabelList(value: string) {
    return uniqueNormalizedParts(
        String(value || '').split(/[\r\n\t,;，；、]+/),
        item => item.replace(/\s+/g, ' ').trim().toLowerCase(),
    );
}

function uniqueNormalizedParts(parts: string[], normalize: (value: string) => string): string[] {
    const seen = new Set<string>();
    const result: string[] = [];
    for (const part of parts) {
        const normalized = normalize(part);
        if (!normalized || seen.has(normalized)) continue;
        seen.add(normalized);
        result.push(normalized);
    }
    return result;
}
