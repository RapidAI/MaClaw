// Typed Wails binding wrappers for Agent Share (works across both generated bindings and runtime window.go).

export interface AgentShareExposedModel {
    share_id?: string;
    exposed_model_id: string;
    display_name?: string;
    is_default: boolean;
    sort_order: number;
    supports_vision: boolean;
    context_length: number;
    max_output_tokens?: number;
    enabled: boolean;
}

export interface AgentShareRelation {
    id: string;
    consumer_user_id: string;
    consumer_contact: string;
    consumer_name: string;
    consumer_machine_id?: string;
    provider_user_id: string;
    provider_contact: string;
    provider_name: string;
    provider_machine_id?: string;
    note?: string;
    status: 'pending' | 'active' | 'paused' | 'rejected' | 'ignored' | 'revoked' | string;
    created_at: number;
    updated_at: number;
    responded_at?: number;
    paused_at?: number;
    revoked_at?: number;
    revoked_by?: string;
    models?: AgentShareExposedModel[];
}

export interface AgentShareModelRule {
    id: string;
    share_id: string;
    local_provider_id: string;
    local_model: string;
    exposed_model_id: string;
    is_default: boolean;
    limit_5h_tokens: number;
    limit_daily_tokens: number;
    limit_monthly_tokens: number;
    enabled: boolean;
    sort_order: number;
}

export interface AgentShareUsageSnapshot {
    model_rule_id: string;
    exposed_model_id: string;
    used_5h_tokens: number;
    used_daily_tokens: number;
    used_monthly_tokens: number;
    limit_5h_tokens: number;
    limit_daily_tokens: number;
    limit_monthly_tokens: number;
    quota_exhausted: boolean;
    exhausted_window?: string;
}

export interface AgentShareProviderItem {
    relation: AgentShareRelation;
    rules: AgentShareModelRule[];
    usage: AgentShareUsageSnapshot[];
}

export interface AgentShareUsageLedgerEntry {
    id: number;
    share_id: string;
    model_rule_id: string;
    exposed_model_id: string;
    request_id: string;
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
    estimated: boolean;
    status: string;
    created_at: number;
}

function callAppBinding<T>(name: string, ...args: unknown[]): Promise<T> {
    const app = (window as unknown as { go?: { main?: { App?: Record<string, unknown> } } }).go?.main?.App;
    const fn = app?.[name];
    if (typeof fn !== 'function') {
        return Promise.reject(new Error(`Wails binding ${name} is not available`));
    }
    return (fn as (...a: unknown[]) => Promise<T>)(...args);
}

export function requestAgentShare(contact: string, note = ''): Promise<AgentShareRelation> {
    return callAppBinding<AgentShareRelation>('RequestAgentShare', contact, note);
}

export function createSelfAgentShare(note = ''): Promise<AgentShareRelation> {
    return callAppBinding<AgentShareRelation>('CreateSelfAgentShare', note);
}

export function cancelOrRemoveAgentShareConsumer(shareID: string): Promise<void> {
    return callAppBinding<void>('CancelOrRemoveAgentShareConsumer', shareID);
}

export function syncAgentShareConsumers(): Promise<void> {
    return callAppBinding<void>('SyncAgentShareConsumers');
}

export function listAgentShareProviderItems(statusFilter = 'all'): Promise<AgentShareProviderItem[]> {
    return callAppBinding<AgentShareProviderItem[]>('ListAgentShareProviderItems', statusFilter);
}

export function respondAgentShareRequest(shareID: string, action: 'accept' | 'reject' | 'ignore'): Promise<void> {
    return callAppBinding<void>('RespondAgentShareRequest', shareID, action);
}

export function saveAgentShareGrantModels(shareID: string, rules: AgentShareModelRule[]): Promise<void> {
    return callAppBinding<void>('SaveAgentShareGrantModels', shareID, rules);
}

export function pauseAgentShareGrant(shareID: string): Promise<void> {
    return callAppBinding<void>('PauseAgentShareGrant', shareID);
}

export function resumeAgentShareGrant(shareID: string): Promise<void> {
    return callAppBinding<void>('ResumeAgentShareGrant', shareID);
}

export function deleteAgentShareGrant(shareID: string): Promise<void> {
    return callAppBinding<void>('DeleteAgentShareGrant', shareID);
}

export function getAgentShareModelUsage(shareID: string): Promise<AgentShareUsageSnapshot[]> {
    return callAppBinding<AgentShareUsageSnapshot[]>('GetAgentShareModelUsage', shareID);
}

export interface AgentShareUsageHistoryPage {
    items: AgentShareUsageLedgerEntry[];
    total: number;
    page: number;
    page_size: number;
}

export function getAgentShareUsageHistory(shareID: string, limit = 50): Promise<AgentShareUsageLedgerEntry[]> {
    return callAppBinding<AgentShareUsageLedgerEntry[]>('GetAgentShareUsageHistory', shareID, limit);
}

export function getAgentShareUsageHistoryPage(shareID: string, page = 1, pageSize = 50): Promise<AgentShareUsageHistoryPage> {
    return callAppBinding<AgentShareUsageHistoryPage>('GetAgentShareUsageHistoryPage', shareID, page, pageSize);
}

export function clearAgentShareUsageHistory(shareID: string): Promise<number> {
    return callAppBinding<number>('ClearAgentShareUsageHistory', shareID);
}

export interface AgentShareUsagePeriodBucket {
    bucket: string;
    requests: number;
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
}

export type AgentShareUsageGranularity = 'day' | 'week' | 'month' | 'year';

export function getAgentShareUsageByPeriod(shareID: string, granularity: AgentShareUsageGranularity, limit = 0): Promise<AgentShareUsagePeriodBucket[]> {
    return callAppBinding<AgentShareUsagePeriodBucket[]>('GetAgentShareUsageByPeriod', shareID, granularity, limit);
}

export function exportAgentShareUsageHistoryCSV(shareID: string): Promise<string> {
    return callAppBinding<string>('ExportAgentShareUsageHistoryCSV', shareID);
}
