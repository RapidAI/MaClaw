export function isDigitalEmployeeAuthorizationUsable(auth: any, nowMs = Date.now()): boolean {
    if (auth?.active !== true) return false;
    if (Number(auth?.quota || 0) <= 0) return false;
    const expiresAt = String(auth?.expires_at || '').trim();
    if (!expiresAt) return false;
    const expiresAtMs = new Date(expiresAt).getTime();
    if (!Number.isFinite(expiresAtMs) || expiresAtMs <= nowMs) return false;
    return true;
}

function digitalEmployeeRecordId(employee: any): string {
    return String(employee?.id ?? employee?.ID ?? "").trim().toLowerCase();
}

function listIncludesOnlineHelp(list: unknown): boolean {
    return Array.isArray(list) && list.some((employee) => digitalEmployeeRecordId(employee) === "maclaw-help");
}

export function shouldShowDigitalEmployeeFeatureTabs(status: any, nowMs = Date.now(), employees?: unknown): boolean {
    if (listIncludesOnlineHelp(employees) || listIncludesOnlineHelp(status?.employees)) return true;
    if (!status?.visible) return false;
    if (!isDigitalEmployeeAuthorizationUsable(status?.authorization, nowMs)) return false;
    if (Number(status?.actual_count || 0) <= 0) return false;
    return true;
}
