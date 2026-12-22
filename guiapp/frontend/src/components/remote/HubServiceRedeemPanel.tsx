import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { intlLocale, localizeText, normalizeLang } from "../../i18n";
import { GetHubLLMServiceStatus, LoadConfig, RedeemHubLLMService, RedeemHubLLMResetVoucher, RefreshHubLLMServiceStatus } from "../../../wailsjs/go/main/App";
import { BrowserOpenURL, EventsOff, EventsOn } from "../../../wailsjs/runtime";
import { useDialog } from "../CustomDialog";
import { buildHubCardStoreURL, buildHubCreditsURL, grantCanContributeExpiry, latestExpiry, numeric, summarizeHubCreditTotals } from "../../utils/hubCredits";
import { localizeHubServiceReason, localizeHubServiceRedeemError, localizeHubServiceStatusError, mnApproxAfter, mnDurationUnit } from "../../utils/hubServiceI18n";
import { capabilityModelMenuLabel } from "../../utils/capabilityModelLabel";

interface HubLLMAuthorizedModel {
    name: string;
    provider_ids?: string[];
    service_group_ids?: string[];
    billing_multiplier?: number;
}

interface HubLLMActiveGrant {
    id?: string;
    service_group_id: string;
    source: string;
    card_id?: string;
    card_order_id?: string;
    starts_at?: string;
    expires_at: string;
    permanent?: boolean;
    active?: boolean;
    effective?: boolean;
    status?: string;
    status_reason?: string;
    credits_total?: number;
    credits_used?: number;
    credits_available?: number;
    retry_after_seconds?: number;
    retry_after_at?: string;
    credits_remaining?: number;
    period_limits?: {
        five_hour?: number;
        daily?: number;
        weekly?: number;
        monthly?: number;
    };
    period_usage?: {
        five_hour?: { window_start?: string; window_end?: string; credits_used?: number; rolling?: boolean };
        daily?: { window_start?: string; window_end?: string; credits_used?: number };
        weekly?: { window_start?: string; window_end?: string; credits_used?: number };
        monthly?: { window_start?: string; window_end?: string; credits_used?: number };
    };
}

type PeriodEntry = {
    key: "five_hour" | "daily" | "weekly" | "monthly";
    label: string;
    limit: number;
    used: number;
    resetIn: string;
    rolling: boolean;
};

type Translate = (en: string, zhHans: string, zhHant?: string) => string;

const GRANT_DETAIL_PAGE_SIZE = 20;

function isSettledGrant(grant: HubLLMActiveGrant): boolean {
    const status = String(grant.status || "").toLowerCase();
    return status === "expired" || status === "exhausted";
}

function grantsForDetailTable(grants: HubLLMActiveGrant[], includeSettled: boolean): HubLLMActiveGrant[] {
    if (!includeSettled) return grants.filter((grant) => !isSettledGrant(grant));
    const current: HubLLMActiveGrant[] = [];
    const settled: HubLLMActiveGrant[] = [];
    for (const grant of grants) {
        if (isSettledGrant(grant)) settled.push(grant);
        else current.push(grant);
    }
    return current.concat(settled);
}

function nearestScrollParent(node: HTMLElement): HTMLElement | null {
    let parent = node.parentElement;
    while (parent) {
        const overflowY = getComputedStyle(parent).overflowY;
        const scrolls = overflowY === "auto" || overflowY === "scroll" || overflowY === "overlay";
        if (scrolls && parent.scrollHeight > parent.clientHeight + 1) return parent;
        parent = parent.parentElement;
    }
    return null;
}

function scrollGrantDetailsIntoView(node: HTMLElement | null) {
    if (!node || typeof getComputedStyle !== "function") return;
    // The settings shell and its body are both scrollers. scrollIntoView would
    // move every ancestor, including the navigation column.
    const scroller = nearestScrollParent(node);
    if (!scroller) return;
    const delta = node.getBoundingClientRect().top - scroller.getBoundingClientRect().top;
    if (delta >= 0 && delta < scroller.clientHeight * 0.5) return;
    scroller.scrollTop += delta;
}

interface HubLLMServiceStatus {
    active: boolean;
    skip_llm_config: boolean;
    auth_mode?: string;
    service_group_ids?: string[];
    service_group_names?: string[];
    available_models?: string[];
    authorized_models?: HubLLMAuthorizedModel[];
    active_grants?: HubLLMActiveGrant[];
    credit_grants?: HubLLMActiveGrant[];
    inactive_reasons?: string[];
    nearest_expires_at?: string;
    effective_expires_at?: string;
    default_model?: string;
    hub_llm_base_url?: string;
    credits_total?: number;
    credits_used?: number;
    credits_remaining?: number;
    credits_available?: number;
    reset_vouchers?: Array<{ id: string; expires_at: string }>;
}

interface Props {
    lang?: string;
    onStatusChange?: (status: HubLLMServiceStatus) => void;
}

function callBackend<T>(call: () => T | Promise<T>): Promise<T> {
    return Promise.resolve().then(call);
}

function safeEventsOn(eventName: string, callback: (...args: any[]) => void) {
    try {
        return EventsOn(eventName, callback);
    } catch {
        return undefined;
    }
}

function safeEventsOff(eventName: string) {
    try {
        EventsOff(eventName);
    } catch {
        // Runtime events are unavailable in a plain browser dev session.
    }
}

function safeBrowserOpenURL(url: string) {
    try {
        BrowserOpenURL(url);
    } catch {
        window.open(url, "_blank", "noopener,noreferrer");
    }
}

// Guard compatibility: authorizedModelsTableStyle, authorizedGroupTagStyle.

function formatCredits(value?: number): string {
    const num = Number(value || 0);
    if (!Number.isFinite(num)) return "0";
    return num.toFixed(2).replace(/\.00$/, "").replace(/(\.\d*[1-9])0$/, "$1");
}

function nonNegativeNumeric(value: unknown): number {
    return Math.max(0, numeric(value));
}

function formatUnlimitedCredits(lang?: string): string {
    if (lang === "zh-Hans") return "不限";
    if (lang === "zh-Hant") return "不限";
    if (normalizeLang(lang) === "mn") return "Хязгааргүй";
    return "Unlimited";
}

function hasPeriodLimits(grant: HubLLMActiveGrant): boolean {
    const limits = grant.period_limits;
    if (!limits) return false;
    return numeric(limits.five_hour) > 0
        || numeric(limits.daily) > 0
        || numeric(limits.weekly) > 0
        || numeric(limits.monthly) > 0;
}

function grantDurationDays(grant: HubLLMActiveGrant): number {
    const startsAt = new Date(grant.starts_at || "").getTime();
    const expiresAt = new Date(grant.expires_at || "").getTime();
    if (!Number.isFinite(startsAt) || !Number.isFinite(expiresAt) || expiresAt <= startsAt) return 0;
    return Math.round((expiresAt - startsAt) / (24 * 60 * 60 * 1000));
}

function periodCardKind(grant: HubLLMActiveGrant): "annual" | "quarterly" | "monthly" | "weekly" | "period" {
    const days = grantDurationDays(grant);
    if (days >= 330) return "annual";
    if (days >= 80) return "quarterly";
    if (days >= 27) return "monthly";
    if (days >= 6) return "weekly";
    return "period";
}

function formatPeriodCardKind(
    grant: HubLLMActiveGrant,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    switch (periodCardKind(grant)) {
        case "annual":
            return t("annual card", "包年卡", "包年卡");
        case "quarterly":
            return t("quarterly card", "包季卡", "包季卡");
        case "monthly":
            return t("monthly card", "包月卡", "包月卡");
        case "weekly":
            return t("weekly card", "包周卡", "包週卡");
        default:
            return t("period card", "周期卡", "週期卡");
    }
}

function formatGrantSource(
    grant: HubLLMActiveGrant,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    const source = String(grant.source || "").trim();
    const key = source.toLowerCase();
    if (!source) return "-";
    if (key === "card") {
        const cardKind = hasPeriodLimits(grant) ? formatPeriodCardKind(grant, t) : t("point card", "点卡", "點卡");
        return t(`Recharge card (${cardKind})`, `充值卡（${cardKind}）`, `儲值卡（${cardKind}）`);
    }
    if (key === "hubcenter_compute") {
        return t("HubCenter compute card", "HubCenter 算力卡");
    }
    if (key === "default_new_user_backfill") {
        return t("New user gift", "新用户赠送", "新用戶贈送");
    }
    if (key === "new_user_limit_card") {
        return t("New-user period benefit", "新用户周期福利", "新用戶週期福利");
    }
    if (key === "admin_grant") {
        return t("Admin grant", "管理员授权", "管理員授權");
    }
    if (key === "ve_platform_employee") {
        return t("Platform employee grant", "平台员工授权", "平台員工授權");
    }
    return source;
}

function creditGrants(status: HubLLMServiceStatus | null): HubLLMActiveGrant[] {
    // New-user benefits and metered cards can be projected into different
    // status arrays by older Hub versions. Merge both arrays so a non-empty
    // credit_grants response cannot hide a welcome card present in active_grants.
    const merged = new Map<string, HubLLMActiveGrant>();
    for (const grant of [...(status?.credit_grants || []), ...(status?.active_grants || [])]) {
        if (String(grant.source || "").trim().toLowerCase() === "hubcenter_compute") continue;
        const id = String(grant.id || "").trim();
        const key = id || [
            grant.service_group_id,
            grant.source,
            grant.starts_at,
            grant.expires_at,
            grant.status,
            grant.credits_total,
            grant.credits_used,
            grant.credits_remaining,
            grant.credits_available,
            grant.period_limits?.five_hour,
            grant.period_limits?.daily,
            grant.period_limits?.weekly,
            grant.period_limits?.monthly,
        ].map((value) => String(value ?? "").trim().toLowerCase()).join("\u0000");
        if (!merged.has(key)) merged.set(key, grant);
    }
    return Array.from(merged.values()).sort((left, right) => {
        const leftWelcome = isNewUserLimitCard(left) ? 0 : 1;
        const rightWelcome = isNewUserLimitCard(right) ? 0 : 1;
        return leftWelcome - rightWelcome;
    });
}

function isNewUserLimitCard(grant: HubLLMActiveGrant): boolean {
    return String(grant.source || "").trim().toLowerCase() === "new_user_limit_card";
}

function walletCreditGrants(status: HubLLMServiceStatus | null): HubLLMActiveGrant[] {
    return creditGrants(status).filter((grant) => !isNewUserLimitCard(grant));
}

function creditTotals(status: HubLLMServiceStatus | null) {
    const walletGrants = walletCreditGrants(status);
    const hasWalletGrant = walletGrants.some((grant) => (
        numeric(grant.credits_total) > 0
        || numeric(grant.credits_used) > 0
        || numeric(grant.credits_remaining) > 0
        || numeric(grant.credits_available) > 0
    ));
    const hasWalletStatus = numeric(status?.credits_total) > 0
        || numeric(status?.credits_used) > 0
        || numeric(status?.credits_remaining) > 0;
    // The limit card's available figure is its current window allowance, not
    // an account balance. Do not let it fall through as wallet total/remaining.
    const exposeStatusAvailable = hasWalletGrant || hasWalletStatus || !creditGrants(status).some(isNewUserLimitCard);
    return summarizeHubCreditTotals({
        active: status?.active,
        credits_total: status?.credits_total,
        credits_used: status?.credits_used,
        credits_remaining: status?.credits_remaining,
        credits_available: exposeStatusAvailable ? status?.credits_available : 0,
        grants: walletGrants,
    });
}

function localizeServiceStatusReason(
    reason: unknown,
    lang: string | undefined,
    _t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    const raw = String(reason || "").trim().replace(/^Error:\s*/i, "");
    const localizedReason = localizeHubServiceReason(raw, lang);
    if (localizedReason !== raw) return localizedReason;
    return localizeHubServiceStatusError(raw, lang);
}

function serviceExpiry(status: HubLLMServiceStatus | null): string {
    if (hasPermanentGrant(status)) return "";
    const grants = creditGrants(status);
    const latestGrantExpiry = latestExpiry(grants
        .filter((grant) => !grant.permanent && grantCanContributeExpiry(grant))
        .map((grant) => String(grant.expires_at || "")));
    const latestExpiredGrantExpiry = latestExpiry(grants
        .filter((grant) => String(grant.status || "").toLowerCase() === "expired")
        .map((grant) => String(grant.expires_at || "")));
    return status?.effective_expires_at || latestGrantExpiry || status?.nearest_expires_at || latestExpiredGrantExpiry || "";
}

function hasPermanentGrant(status: HubLLMServiceStatus | null): boolean {
    return creditGrants(status).some((grant) => grant.permanent === true);
}

function grantExpiryLabel(
    grant: HubLLMActiveGrant,
    lang: string | undefined,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    if (grant.permanent) return t("No expiry", "长期有效", "長期有效");
    return formatTime(grant.expires_at, lang);
}

function benefitExpiryLabel(
    grants: HubLLMActiveGrant[],
    lang: string | undefined,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    if (grants.some((grant) => grant.permanent)) return t("No expiry", "长期有效", "長期有效");
    const expiry = latestExpiry(grants
        .filter((grant) => !grant.permanent && grantCanContributeExpiry(grant))
        .map((grant) => String(grant.expires_at || "")));
    return expiry ? formatTime(expiry, lang) : "-";
}

function periodAllowanceSummary(
    grant: HubLLMActiveGrant,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    const limits = grant.period_limits;
    const usage = grant.period_usage;
    if (!limits) return t("No period limit", "未设周期限额", "未設週期限額");
    const parts: string[] = [];
    const append = (label: string, limit?: number, used?: number) => {
        const safeLimit = nonNegativeNumeric(limit);
        if (safeLimit <= 0) return;
        parts.push(`${label} ${t("remaining", "剩余", "剩餘")} ${formatCredits(Math.max(0, safeLimit - nonNegativeNumeric(used)))} / ${t("limit", "上限", "上限")} ${formatCredits(safeLimit)}`);
    };
    append(t("5h", "5小时", "5小時"), limits.five_hour, usage?.five_hour?.credits_used);
    append(t("Today", "今日", "今日"), limits.daily, usage?.daily?.credits_used);
    append(t("Week", "本周", "本週"), limits.weekly, usage?.weekly?.credits_used);
    append(t("Month", "本月", "本月"), limits.monthly, usage?.monthly?.credits_used);
    return parts.join(" · ") || t("No period limit", "未设周期限额", "未設週期限額");
}

function hasAnyCreditValue(status: HubLLMServiceStatus | null): boolean {
    const fields: Array<keyof HubLLMServiceStatus> = ["credits_total", "credits_used", "credits_remaining", "credits_available"];
    if (fields.some((field) => numeric(status?.[field]) > 0)) return true;
    return creditGrants(status).some((grant) => (
        numeric(grant.credits_total) > 0
        || numeric(grant.credits_used) > 0
        || numeric(grant.credits_remaining) > 0
        || numeric(grant.credits_available) > 0
    ));
}

const HUB_TIME_FORMATTERS = new Map<string, Intl.DateTimeFormat>();

function formatTime(value?: string, lang?: string): string {
    if (!value) return "-";
    const dt = new Date(value);
    if (Number.isNaN(dt.getTime())) return value;
    const locale = intlLocale(lang);
    let formatter = HUB_TIME_FORMATTERS.get(locale);
    if (!formatter) {
        formatter = new Intl.DateTimeFormat(locale, {
            year: "numeric",
            month: "2-digit",
            day: "2-digit",
            hour: "2-digit",
            minute: "2-digit",
        });
        HUB_TIME_FORMATTERS.set(locale, formatter);
    }
    return formatter.format(dt);
}
function formatRetryDuration(seconds: number, lang?: string): string {
    const parsedSeconds = Number(seconds);
    // Treat malformed backend values as an already elapsed countdown instead
    // of letting NaN propagate through the component and rendering an empty
    // reset label.
    const safeSeconds = Number.isFinite(parsedSeconds) ? Math.max(0, Math.ceil(parsedSeconds)) : 0;
    const zh = lang === "zh-Hans" || lang === "zh-Hant";
    const mn = normalizeLang(lang) === "mn";
    if (safeSeconds < 60) {
        if (mn) return mnDurationUnit(safeSeconds, "second");
        return zh ? `${safeSeconds} 秒` : `${safeSeconds}s`;
    }
    // Round up to the next minute so the displayed duration never promises
    // recovery earlier than the actual reset time. Keep the remainder instead
    // of rounding the whole duration to hours/days; users need minute-level
    // precision for the reset countdown shown in the service redemption UI.
    const totalMinutes = Math.ceil(safeSeconds / 60);
    if (totalMinutes < 60) {
        if (mn) return mnDurationUnit(totalMinutes, "minute");
        return zh ? `${totalMinutes} 分钟` : `${totalMinutes}m`;
    }

    const days = Math.floor(totalMinutes / (24 * 60));
    const minutesAfterDays = totalMinutes % (24 * 60);
    const hours = Math.floor(minutesAfterDays / 60);
    const minutes = minutesAfterDays % 60;
    if (mn) {
        const parts: string[] = [];
        if (days > 0) parts.push(mnDurationUnit(days, "day"));
        if (hours > 0) parts.push(mnDurationUnit(hours, "hour"));
        if (minutes > 0) parts.push(mnDurationUnit(minutes, "minute"));
        return parts.join(" ");
    }
    if (zh) {
        const parts: string[] = [];
        if (days > 0) parts.push(`${days} 天`);
        if (hours > 0) parts.push(`${hours} 小时`);
        if (minutes > 0) parts.push(`${minutes} 分钟`);
        return parts.join(" ");
    }
    const parts: string[] = [];
    if (days > 0) parts.push(`${days}d`);
    if (hours > 0) parts.push(`${hours}h`);
    if (minutes > 0) parts.push(`${minutes}m`);
    return parts.join(" ");
}

function ResetVoucherIcon() {
    return (
        <svg
            className="hub-service-redeem__voucher-icon"
            width="18"
            height="18"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="1.7"
            strokeLinecap="round"
            strokeLinejoin="round"
            aria-hidden="true"
            focusable="false"
        >
            <path d="M2 9a3 3 0 0 1 0 6v2a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2v-2a3 3 0 0 1 0-6V7a2 2 0 0 0-2-2H4a2 2 0 0 0-2 2z" />
            <path d="M8.5 5.25v13.5" strokeDasharray="1.5 2" />
            <path d="M18.2 10.1a2.45 2.45 0 1 0-2.05 4.1" />
            <path d="M18.2 8.35v1.85h-1.85" />
        </svg>
    );
}

function PeriodLimitCard({ entry, t, lang }: { entry: PeriodEntry; t: Translate; lang?: string }) {
    const remaining = Math.max(0, entry.limit - entry.used);
    const pct = entry.limit > 0 ? Math.max(0, Math.min(100, Math.round((entry.used / entry.limit) * 100))) : 0;
    const barKind = pct >= 100 ? "exhausted" : pct >= 80 ? "warning" : "normal";
    const accessibleSummary = t(
        `${entry.label}: ${formatCredits(remaining)} remaining out of ${formatCredits(entry.limit)}; ${formatCredits(entry.used)} used.`,
        `${entry.label}：剩余 ${formatCredits(remaining)}，上限 ${formatCredits(entry.limit)}，已用 ${formatCredits(entry.used)}。`,
        `${entry.label}：剩餘 ${formatCredits(remaining)}，上限 ${formatCredits(entry.limit)}，已用 ${formatCredits(entry.used)}。`,
    );
    return (
        <div className="hub-service-redeem__period-card" data-period={entry.key} data-kind={barKind} role="group" aria-label={accessibleSummary}>
            <div className="hub-service-redeem__period-label">{entry.label}</div>
            <div className="hub-service-redeem__period-values">
                <span className="hub-service-redeem__period-available">{formatCredits(remaining)}</span>
                <span className="hub-service-redeem__period-available-label">{t("remaining", "剩余", "剩餘")}</span>
                <span className="hub-service-redeem__period-sep">/</span>
                <span className="hub-service-redeem__period-available-label">{t("limit", "上限", "上限")}</span>
                <span className="hub-service-redeem__period-limit">{formatCredits(entry.limit)}</span>
            </div>
            <div className="hub-service-redeem__period-bar" data-kind={barKind}>
                <div className="hub-service-redeem__period-bar-fill" style={{ width: `${pct}%` }} />
            </div>
            <div className="hub-service-redeem__period-footer">
                <span className="hub-service-redeem__period-pct">{t(`Used ${formatCredits(entry.used)}`, `已用 ${formatCredits(entry.used)}`, `已用 ${formatCredits(entry.used)}`)} · {pct}%</span>
                {entry.resetIn && (
                    <span className="hub-service-redeem__period-reset">
                        {normalizeLang(lang) === "mn"
                            ? (entry.rolling ? `${mnApproxAfter(entry.resetIn)} сэргэнэ` : `${mnApproxAfter(entry.resetIn)} шинэчлэгдэнэ`)
                            : (entry.rolling
                            ? t(`Recovers in ${entry.resetIn}`, `${entry.resetIn}后恢复`, `${entry.resetIn}後恢復`)
                            : t(`Resets in ${entry.resetIn}`, `${entry.resetIn}后重置`, `${entry.resetIn}後重置`))}
                    </span>
                )}
            </div>
        </div>
    );
}

function grantRetrySeconds(grant: HubLLMActiveGrant): number {
    // Prefer the absolute retry timestamp when available. The relative
    // retry_after_seconds field is a snapshot from the backend and otherwise
    // stays frozen while the panel's minute clock refreshes.
    if (grant.retry_after_at) {
        const retryAt = new Date(grant.retry_after_at).getTime();
        if (Number.isFinite(retryAt)) {
            const remaining = Math.ceil((retryAt - Date.now()) / 1000);
            return remaining > 0 ? remaining : 0;
        }
    }
    const seconds = Number(grant.retry_after_seconds || 0);
    return Number.isFinite(seconds) && seconds > 0 ? seconds : 0;
}

function grantStatusLabel(
    grant: HubLLMActiveGrant,
    lang: string | undefined,
    t: (en: string, zhHans: string, zhHant?: string) => string,
): string {
    const status = String(grant.status || (grant.active === false ? "queued" : "active")).toLowerCase();
    const labels: Record<string, string> = {
        active: t("Active", "生效中"),
        queued: t("Not active yet", "未生效"),
        period_limited: t("Period limit exhausted", "周期限额用尽"),
        exhausted: t("Credits exhausted", "已耗尽"),
        expired: t("Expired", "已过期"),
    };
    let label = labels[status] || (grant.active === false ? t("Queued", "排队中") : t("Active", "生效中"));
    const retrySeconds = grantRetrySeconds(grant);
    if (retrySeconds > 0 && (status === "period_limited" || status === "queued")) {
        const duration = formatRetryDuration(retrySeconds, lang);
        if (normalizeLang(lang) === "mn") {
            label += status === "queued"
                ? ` · ${mnApproxAfter(duration)} эхэлнэ`
                : ` · ${mnApproxAfter(duration)} сэргэнэ`;
        } else {
            const suffix = status === "queued"
                ? t("starts in about", "约", "約")
                : t("recovers in about", "约", "約");
            const zh = lang === "zh-Hans" || lang === "zh-Hant";
            label += zh
                ? ` · ${suffix} ${duration} 后${status === "queued" ? "生效" : "恢复"}`
                : ` · ${suffix} ${duration}`;
        }
    }
    return label;
}
function periodLimitedGrant(status: HubLLMServiceStatus | null): HubLLMActiveGrant | undefined {
    return creditGrants(status).find((grant) => String(grant.status || "").toLowerCase() === "period_limited");
}
function firstGrantWithStatus(status: HubLLMServiceStatus | null, target: string): HubLLMActiveGrant | undefined {
    return creditGrants(status).find((grant) => String(grant.status || "").toLowerCase() === target);
}

function serviceStatusSummary(
    status: HubLLMServiceStatus | null,
    lang: string | undefined,
    t: (en: string, zhHans: string, zhHant?: string) => string,
) {
    const limitedGrant = periodLimitedGrant(status);
    if (limitedGrant && !status?.active) {
        const retrySeconds = grantRetrySeconds(limitedGrant);
        const retryText = retrySeconds > 0 ? formatRetryDuration(retrySeconds, lang) : "";
        const zh = lang === "zh-Hans" || lang === "zh-Hant";
        return {
            kind: "limited" as const,
            label: t("Period limited", "周期限额"),
            detail: retryText
                ? (normalizeLang(lang) === "mn"
                    ? `Одоогийн мөчлөгийн хэмжээ дууссан, ${mnApproxAfter(retryText)} сэргэнэ. Албан ёсны өөр боломжит сувгаар автоматаар шилжинэ; таны хувийн үйлчилгээ рүү чимээгүй шилжихгүй.`
                    : (zh
                    ? `当前周期额度已用尽，约 ${retryText} 后恢复。若官方还有其它可用通道会自动切换；不会静默切到你的私有服务商。`
                    : `The current period quota is exhausted and recovers in about ${retryText}. Routing switches automatically only to another available official route; it will not silently switch to your private provider.`))
                : t(
                    "The current period quota is exhausted. Routing switches automatically only to another available official route; it will not silently switch to your private provider.",
                    "当前周期额度已用尽。若官方还有其它可用通道会自动切换；不会静默切到你的私有服务商。",
                    "目前週期額度已用盡。若官方還有其他可用通道會自動切換；不會靜默切到你的私有服務商。",
                ),
        };
    }
    const queuedGrant = firstGrantWithStatus(status, "queued");
    if (queuedGrant && !status?.active) {
        const retrySeconds = grantRetrySeconds(queuedGrant);
        const retryText = retrySeconds > 0 ? formatRetryDuration(retrySeconds, lang) : "";
        const zh = lang === "zh-Hans" || lang === "zh-Hant";
        return {
            kind: "queued" as const,
            label: t("Not active yet", "授权尚未生效"),
            detail: retryText
                ? (normalizeLang(lang) === "mn"
                    ? `Зөвшөөрөл ${mnApproxAfter(retryText)} хүчин төгөлдөр болно.`
                    : (zh ? `授权约 ${retryText} 后生效。` : `Authorization starts in about ${retryText}.`))
                : t("Authorization is not active yet.", "授权尚未生效。", "授權尚未生效。"),
        };
    }
    const exhaustedGrant = firstGrantWithStatus(status, "exhausted");
    if (exhaustedGrant && !status?.active) {
        return {
            kind: "exhausted" as const,
            label: t("Credits exhausted", "额度已用尽"),
            detail: t(
                "Official credits are exhausted. You can redeem more credits or switch to another provider.",
                "官方额度已用尽。可以兑换更多额度，或切换到其它服务商。",
                "官方額度已用盡。可以兌換更多額度，或切換到其他服務商。",
            ),
        };
    }
    const expiredGrant = firstGrantWithStatus(status, "expired");
    if (expiredGrant && !status?.active) {
        return {
            kind: "expired" as const,
            label: t("Expired", "授权已过期"),
            detail: t(
                "Official authorization has expired. You can redeem a new grant or switch to another provider.",
                "官方授权已过期。可以兑换新的授权，或切换到其它服务商。",
                "官方授權已過期。可以兌換新的授權，或切換到其他服務商。",
            ),
        };
    }
    if (status?.active) {
        return { kind: "active" as const, label: t("Active", "已开通"), detail: "" };
    }
    return { kind: "inactive" as const, label: t("Not Active", "未开通"), detail: "" };
}

export function HubServiceRedeemPanel({ lang, onStatusChange }: Props) {
    const { showAlert, showConfirm } = useDialog();
    const [loading, setLoading] = useState(true);
    const [refreshing, setRefreshing] = useState(false);
    const [status, setStatus] = useState<HubLLMServiceStatus | null>(null);
    const [loadError, setLoadError] = useState<string | null>(null);
    const [redeemCode, setRedeemCode] = useState("");
    const [redeeming, setRedeeming] = useState(false);
    const [redeemResult, setRedeemResult] = useState<{ ok: boolean; msg: string } | null>(null);
    const [resettingVoucher, setResettingVoucher] = useState<string | null>(null);
    const [clockTick, setClockTick] = useState(0);
    const [showSettledGrants, setShowSettledGrants] = useState(false);
    const [grantDetailPage, setGrantDetailPage] = useState(1);
    const grantDetailsRef = useRef<HTMLDivElement | null>(null);
    const voucherHintId = useId();
    const redeemResultRef = useRef<HTMLDivElement | null>(null);

    // Stabilize onStatusChange with a ref to break the re-render cascade.
    // Without this, every App re-render (e.g. the periodic health poll) creates
    // a new inline arrow function → loadStatus is recreated → useEffect fires →
    // setLoading(true) destroys the DOM → input loses focus + page flickers.
    const onStatusChangeRef = useRef(onStatusChange);
    const latestStatusRequestRef = useRef(0);
    const mountedRef = useRef(true);
    onStatusChangeRef.current = onStatusChange;

    const t = useCallback((en: string, zhHans: string, zhHant: string = zhHans) => (
        localizeText(lang, en, zhHans, zhHant)
    ), [lang]);

    useEffect(() => {
        if (!redeemResult) return;
        redeemResultRef.current?.focus();
    }, [redeemResult]);

    // Discard responses from superseded requests and after unmount. A delayed
    // cached event response must not replace a newer status refresh.
    useEffect(() => {
        mountedRef.current = true;
        return () => {
            mountedRef.current = false;
            latestStatusRequestRef.current += 1;
        };
    }, []);

    // Relative reset labels are derived from Date.now(), so refresh them at
    // each minute boundary even when no status event arrives. Scheduling the
    // next boundary keeps this much cheaper than polling every second while
    // still preventing a stale "resets in ..." value from lingering.
    useEffect(() => {
        let timer: number | undefined;
        const scheduleNextTick = () => {
            const delay = 60_000 - (Date.now() % 60_000) + 50;
            timer = window.setTimeout(() => {
                setClockTick((tick) => tick + 1);
                scheduleNextTick();
            }, delay);
        };
        scheduleNextTick();
        return () => {
            if (timer !== undefined) window.clearTimeout(timer);
        };
    }, []);

    // forceRefresh: bypass the 30s local status cache (open panel / manual refresh).
    // Event-driven silent reloads keep the cache so token ticks do not hammer Hub.
    const loadStatus = useCallback(async (silent?: boolean, forceRefresh: boolean = true) => {
        const requestID = latestStatusRequestRef.current + 1;
        latestStatusRequestRef.current = requestID;
        const isLatest = () => requestID === latestStatusRequestRef.current;
        if (silent) setRefreshing(true);
        else setLoading(true);
        setLoadError(null);
        try {
            const next = await callBackend(() => (
                forceRefresh ? RefreshHubLLMServiceStatus() : GetHubLLMServiceStatus()
            )) as HubLLMServiceStatus;
            if (!isLatest()) return;
            setStatus(next);
            onStatusChangeRef.current?.(next);
        } catch (error) {
            if (!isLatest()) return;
            setLoadError(String(error || ""));
        } finally {
            if (!isLatest()) return;
            setLoading(false);
            setRefreshing(false);
        }
    }, []); // onStatusChange is read from ref

    // Load once on mount. Inline errors are localized at render time.
    useEffect(() => {
        void loadStatus();
    }, [loadStatus]);

    useEffect(() => {
        const timers = new Set<number>();
        let reloadTimer: number | undefined;
        let settleTimer: number | undefined;
        const scheduleReload = (delayMs: number) => {
            if (reloadTimer !== undefined) window.clearTimeout(reloadTimer);
            reloadTimer = window.setTimeout(() => {
                timers.delete(reloadTimer!);
                reloadTimer = undefined;
                void loadStatus(true, false);
            }, delayMs);
            timers.add(reloadTimer);
        };
        const scheduleSettledReload = () => {
            if (settleTimer !== undefined) window.clearTimeout(settleTimer);
            settleTimer = window.setTimeout(() => {
                timers.delete(settleTimer!);
                settleTimer = undefined;
                void loadStatus(true, false);
            }, 2500);
            timers.add(settleTimer);
        };
        const handler = () => {
            // Token usage emits in bursts. Coalesce it into one cached reload,
            // then a short trailing reload to catch a just-finished Hub write.
            scheduleReload(150);
            scheduleSettledReload();
        };
        const offTokenUsageChanged = safeEventsOn("llm-token-usage-changed", handler);
        const offHubLLMServiceChanged = safeEventsOn("hub-llm-service-changed", handler);
        return () => {
            timers.forEach((timer) => window.clearTimeout(timer));
            if (typeof offTokenUsageChanged === "function") offTokenUsageChanged();
            else safeEventsOff("llm-token-usage-changed");
            if (typeof offHubLLMServiceChanged === "function") offHubLLMServiceChanged();
            else safeEventsOff("hub-llm-service-changed");
        };
    }, [loadStatus]);

    const activeGroupNames = useMemo(() => {
        const names = (status?.service_group_names || []).filter(Boolean);
        return names.length ? names : (status?.service_group_ids || []).filter(Boolean);
    }, [status]);

    const availableModels = useMemo(() => {
        return (status?.available_models || []).filter(Boolean);
    }, [status]);

    const authorizedModelsForDisplay = useMemo<HubLLMAuthorizedModel[]>(() => {
        const models = (status?.authorized_models || []).filter((model) => model?.name);
        if (models.length) return models;
        return availableModels.map((name) => ({
            name,
            service_group_ids: (status?.service_group_ids || activeGroupNames).filter(Boolean),
        }));
    }, [activeGroupNames, availableModels, status]);
    const availableModelSummary = useMemo(() => {
        const multiplierFor = new Map(authorizedModelsForDisplay.map((model) => [model.name, model.billing_multiplier]));
        const names = availableModels.length
            ? availableModels
            : authorizedModelsForDisplay.map((model) => model.name).filter(Boolean);
        const labels = names.map((name) => capabilityModelMenuLabel(name, multiplierFor.get(name)));
        return labels.length ? labels.join(", ") : "auto";
    }, [authorizedModelsForDisplay, availableModels]);

    const totals = useMemo(() => creditTotals(status), [status]);
    const detailGrants = useMemo(() => creditGrants(status), [status]);
    const periodBenefitGrants = useMemo(() => detailGrants.filter((grant) => (
        isNewUserLimitCard(grant) && String(grant.status || "").toLowerCase() !== "expired"
    )), [detailGrants]);
    const hasValidityOnlyNewUserBenefit = useMemo(() => (
        periodBenefitGrants.length > 0 && periodBenefitGrants.every((grant) => !hasPeriodLimits(grant))
    ), [periodBenefitGrants]);
    // Non-expired grants still count as metered service, including exhausted
    // rows that the details table hides until the switch is on.
    const grantsForDetails = useMemo(() => (
        detailGrants.filter((grant) => String(grant.status || "").toLowerCase() !== "expired")
    ), [detailGrants]);
    const settledGrantCount = useMemo(() => detailGrants.filter(isSettledGrant).length, [detailGrants]);
    const visibleDetailGrants = useMemo(
        () => grantsForDetailTable(detailGrants, showSettledGrants),
        [detailGrants, showSettledGrants],
    );
    const grantDetailPageCount = Math.max(1, Math.ceil(visibleDetailGrants.length / GRANT_DETAIL_PAGE_SIZE));
    const grantDetailPageSafe = Math.min(grantDetailPage, grantDetailPageCount);
    const pagedDetailGrants = visibleDetailGrants.slice(
        (grantDetailPageSafe - 1) * GRANT_DETAIL_PAGE_SIZE,
        grantDetailPageSafe * GRANT_DETAIL_PAGE_SIZE,
    );
    const settledGrantToggleLabel = settledGrantCount > 0
        ? t(
            `Show expired and used up (${settledGrantCount})`,
            `显示已过期和已耗尽（${settledGrantCount}）`,
            `顯示已過期和已耗盡（${settledGrantCount}）`,
        )
        : t("Show expired and used up", "显示已过期和已耗尽", "顯示已過期和已耗盡");
    const isActiveUnmeteredService = useMemo(() => {
        if (!status?.active || (grantsForDetails.length > 0 && !hasValidityOnlyNewUserBenefit) || hasAnyCreditValue(status)) return false;
        return availableModels.length > 0 || authorizedModelsForDisplay.length > 0 || activeGroupNames.length > 0;
    }, [activeGroupNames, availableModels, authorizedModelsForDisplay, grantsForDetails, hasValidityOnlyNewUserBenefit, status]);
    const hasWalletCredits = useMemo(() => (
        totals.total > 0 || totals.used > 0 || totals.remaining > 0 || totals.available > 0
    ), [totals]);
    const expiryLabel = useMemo(() => {
        const expiry = serviceExpiry(status);
        if (expiry) return formatTime(expiry, lang);
        if (isActiveUnmeteredService || hasPermanentGrant(status)) return t("No expiry", "长期有效", "長期有效");
        return "-";
    }, [isActiveUnmeteredService, lang, status, t]);
    const statusSummary = useMemo(() => serviceStatusSummary(status, lang, t), [clockTick, status, lang, t]);

    useEffect(() => {
        if (grantDetailPage > grantDetailPageCount) setGrantDetailPage(grantDetailPageCount);
    }, [grantDetailPage, grantDetailPageCount]);

    const showGrantDetailPage = useCallback((page: number) => {
        setGrantDetailPage(page);
        window.requestAnimationFrame(() => scrollGrantDetailsIntoView(grantDetailsRef.current));
    }, []);

    // Aggregate period limits and usage from grants that have period constraints.
    // Keep welcome benefits separate from metered cards: the two are different
    // kinds of entitlement and must not be added into one misleading balance.
    const buildPeriodInfo = useCallback((grants: HubLLMActiveGrant[]) => {
        const withPeriod = grants.filter((g) => {
            const pl = g.period_limits;
            return pl && (numeric(pl.five_hour) > 0 || numeric(pl.daily) > 0 || numeric(pl.weekly) > 0 || numeric(pl.monthly) > 0);
        });
        if (withPeriod.length === 0) return null;
        // Aggregate across all grants (typically one, but handle multi-grant).
        // Use the latest window_end among grants for each period.
        const agg = {
            five_hour: { limit: 0, used: 0, windowEnd: "", rolling: false },
            daily: { limit: 0, used: 0, windowEnd: "" },
            weekly: { limit: 0, used: 0, windowEnd: "" },
            monthly: { limit: 0, used: 0, windowEnd: "" },
        };
        for (const g of withPeriod) {
            const pl = g.period_limits!;
            const pu = g.period_usage;
            agg.five_hour.limit += nonNegativeNumeric(pl.five_hour);
            agg.five_hour.used += nonNegativeNumeric(pu?.five_hour?.credits_used);
            agg.five_hour.rolling = agg.five_hour.rolling || Boolean(pu?.five_hour?.rolling);
            if (pu?.five_hour?.window_end && (!agg.five_hour.windowEnd || pu.five_hour.window_end > agg.five_hour.windowEnd)) agg.five_hour.windowEnd = pu.five_hour.window_end;
            agg.daily.limit += nonNegativeNumeric(pl.daily);
            agg.daily.used += nonNegativeNumeric(pu?.daily?.credits_used);
            if (pu?.daily?.window_end && (!agg.daily.windowEnd || pu.daily.window_end > agg.daily.windowEnd)) agg.daily.windowEnd = pu.daily.window_end;
            agg.weekly.limit += nonNegativeNumeric(pl.weekly);
            agg.weekly.used += nonNegativeNumeric(pu?.weekly?.credits_used);
            if (pu?.weekly?.window_end && (!agg.weekly.windowEnd || pu.weekly.window_end > agg.weekly.windowEnd)) agg.weekly.windowEnd = pu.weekly.window_end;
            agg.monthly.limit += nonNegativeNumeric(pl.monthly);
            agg.monthly.used += nonNegativeNumeric(pu?.monthly?.credits_used);
            if (pu?.monthly?.window_end && (!agg.monthly.windowEnd || pu.monthly.window_end > agg.monthly.windowEnd)) agg.monthly.windowEnd = pu.monthly.window_end;
        }
        const computeResetIn = (windowEnd: string): string => {
            if (!windowEnd) return "";
            const end = new Date(windowEnd).getTime();
            if (!Number.isFinite(end)) return "";
            const remaining = Math.max(0, Math.ceil((end - Date.now()) / 1000));
            if (remaining <= 0) return "";
            return formatRetryDuration(remaining, lang);
        };
        const entries: PeriodEntry[] = [];
        if (agg.five_hour.limit > 0) entries.push({ key: "five_hour", label: agg.five_hour.rolling ? t("Rolling 5-Hour Limit", "5小时滚动限额", "5小時滾動限額") : t("5-Hour Limit", "5小时限额", "5小時限額"), limit: agg.five_hour.limit, used: agg.five_hour.used, resetIn: computeResetIn(agg.five_hour.windowEnd), rolling: agg.five_hour.rolling });
        if (agg.daily.limit > 0) entries.push({ key: "daily", label: t("Today's Cumulative Limit", "今日累计限额", "今日累計限額"), limit: agg.daily.limit, used: agg.daily.used, resetIn: computeResetIn(agg.daily.windowEnd), rolling: false });
        if (agg.weekly.limit > 0) entries.push({ key: "weekly", label: t("Weekly Limit", "周限额", "週限額"), limit: agg.weekly.limit, used: agg.weekly.used, resetIn: computeResetIn(agg.weekly.windowEnd), rolling: false });
        if (agg.monthly.limit > 0) entries.push({ key: "monthly", label: t("Monthly Limit", "月限额", "月限額"), limit: agg.monthly.limit, used: agg.monthly.used, resetIn: computeResetIn(agg.monthly.windowEnd), rolling: false });
        return entries.length > 0 ? entries : null;
    }, [clockTick, lang, t]);
    // Period benefits are scoped to a service group. Never add limits from
    // different groups together: they can route to different model families
    // and a summed number looks like one shared account balance.
    const benefitPeriodGroups = useMemo(() => {
        const grantsByServiceGroup = new Map<string, HubLLMActiveGrant[]>();
        for (const grant of periodBenefitGrants) {
            const serviceGroupID = String(grant.service_group_id || "").trim() || "-";
            const grants = grantsByServiceGroup.get(serviceGroupID) || [];
            grants.push(grant);
            grantsByServiceGroup.set(serviceGroupID, grants);
        }
        const groups: Array<{ serviceGroupID: string; periodInfo: PeriodEntry[]; expiry: string }> = [];
        for (const [serviceGroupID, grants] of grantsByServiceGroup) {
            const periodInfo = buildPeriodInfo(grants);
            if (!periodInfo) continue;
            groups.push({
                serviceGroupID,
                periodInfo,
                expiry: benefitExpiryLabel(grants, lang, t),
            });
        }
        return groups.sort((a, b) => a.serviceGroupID.localeCompare(b.serviceGroupID));
    }, [buildPeriodInfo, lang, periodBenefitGrants, t]);
    const hasPeriodBenefit = benefitPeriodGroups.length > 0;
    const meteredPeriodInfo = useMemo(() => buildPeriodInfo(walletCreditGrants(status)), [buildPeriodInfo, status]);
    const resetVouchers = useMemo(
        () => (status?.reset_vouchers || []).filter((voucher) => String(voucher.id || "").trim()),
        [status],
    );

    const openHubCardStorePage = useCallback(async () => {
        try {
            const cfg = await callBackend(() => LoadConfig()) as { remote_hub_id?: string; remote_hub_url?: string; remote_hubcenter_url?: string; remote_tenant_id?: string; remote_tenant_name?: string; remote_email?: string; remote_mobile?: string; remote_user_id?: string; remote_viewer_token?: string } | null;
            const url = buildHubCardStoreURL(cfg?.remote_hub_url, cfg?.remote_tenant_id, cfg?.remote_email, cfg?.remote_viewer_token, cfg?.remote_hubcenter_url, cfg?.remote_hub_id, undefined, cfg?.remote_tenant_name, cfg?.remote_user_id, cfg?.remote_mobile);
            if (!url) {
                await showAlert(t("Card store is unavailable because Hub URL is missing.", "Hub \u5730\u5740\u7f3a\u5931\uff0c\u6682\u65f6\u65e0\u6cd5\u6253\u5f00\u670d\u52a1\u5361\u5546\u5e97\u3002"));
                return;
            }
            safeBrowserOpenURL(url);
        } catch (error) {
            await showAlert(String(error || t("Failed to open card store", "\u6253\u5f00\u670d\u52a1\u5361\u5546\u5e97\u5931\u8d25")));
        }
    }, [showAlert, t]);

    const openHubCreditsPage = useCallback(async () => {
        try {
            const cfg = await callBackend(() => LoadConfig()) as { remote_hub_url?: string; remote_viewer_token?: string; remote_tenant_id?: string; remote_email?: string; remote_mobile?: string; remote_user_id?: string } | null;
            const url = buildHubCreditsURL(cfg?.remote_hub_url, cfg?.remote_viewer_token, cfg?.remote_tenant_id, cfg?.remote_email, cfg?.remote_user_id, cfg?.remote_mobile);
            if (!url) {
                await showAlert(t("Credits page is unavailable because Hub URL is missing.", "Hub 地址缺失，暂时无法打开额度页面。", "Hub 位址缺失，暫時無法開啟額度頁面。"));
                return;
            }
            safeBrowserOpenURL(url);
        } catch (error) {
            await showAlert(String(error || t("Failed to open Credits page", "打开额度页面失败", "開啟額度頁面失敗")));
        }
    }, [showAlert, t]);

    const handleRedeem = useCallback(async () => {
        const code = redeemCode.trim();
        if (!code) {
            setRedeemResult({ ok: false, msg: t("Please enter a redeem code", "请输入兑换码") });
            return;
        }
        setRedeeming(true);
        setRedeemResult(null);
        try {
            const next = await callBackend(() => RedeemHubLLMService(code)) as HubLLMServiceStatus;
            setStatus(next);
            setRedeemCode("");
            setLoadError(null);
            onStatusChangeRef.current?.(next);
            setRedeemResult({ ok: true, msg: t("Redeem successful", "兑换成功") });
        } catch (error) {
            setRedeemResult({ ok: false, msg: localizeHubServiceRedeemError(error, lang) });
        } finally {
            setRedeeming(false);
        }
    }, [lang, redeemCode, t]);

    const voucherActionLockRef = useRef(false);
    const handleResetVoucher = useCallback(async (id: string) => {
        if (voucherActionLockRef.current) return;
        voucherActionLockRef.current = true;
        try {
            const confirmed = await showConfirm(t(
                "Use this reset voucher to clear your current 5-hour and daily limits?",
                "确认使用重置券，清除当前五小时及当天限额？",
                "確認使用重置券，清除當前五小時及當天限額？",
            ));
            if (!confirmed || !mountedRef.current) return;
            setResettingVoucher(id);
            try {
                const next = await callBackend(() => RedeemHubLLMResetVoucher(id)) as HubLLMServiceStatus;
                if (!mountedRef.current) return;
                // Drop in-flight cached status reloads so they cannot restore the
                // pre-redeem voucher list over this fresh result.
                latestStatusRequestRef.current += 1;
                setStatus(next);
                onStatusChangeRef.current?.(next);
                setRedeemResult({
                    ok: true,
                    msg: t("Reset voucher applied. 5-hour and daily limits have been refreshed.", "重置券已使用，五小时及当天限额已刷新。", "重置券已使用，五小時及當天限額已刷新。"),
                });
            } catch (error) {
                if (!mountedRef.current) return;
                setRedeemResult({
                    ok: false,
                    msg: localizeHubServiceRedeemError(error, lang, t("Reset voucher failed", "重置券使用失败", "重置券使用失敗")),
                });
            } finally {
                if (mountedRef.current) setResettingVoucher(null);
            }
        } finally {
            voucherActionLockRef.current = false;
        }
    }, [lang, showConfirm, t]);

    if (loading) {
        return <div className="hub-service-redeem__loading">{t("Loading service status...", "正在加载服务状态...")}</div>;
    }

    return (
        <div className="hub-service-redeem">
            <div className="hub-service-redeem__card hub-service-redeem__summary-card">
                <div className="hub-service-redeem__card-header">
                    <div className="hub-service-redeem__title-group">
                        <h3 className="hub-service-redeem__title">{t("Service Redemption", "服务兑换")}</h3>
                    </div>
                    <div className="hub-service-redeem__actions">
                        <button
                            type="button"
                            onClick={() => void openHubCardStorePage()}
                            className="hub-service-redeem__button hub-service-redeem__button--buy"
                            title={t("Open card store to buy Credits", "前往服务卡商店购买额度", "前往服務卡商店購買額度")}
                        >
                            <span className="hub-service-redeem__buy-icon" aria-hidden="true" />
                            <span>{t("Buy Credits", "购买额度", "購買額度")}</span>
                        </button>
                        <button
                            type="button"
                            onClick={() => void openHubCreditsPage()}
                            className="hub-service-redeem__button hub-service-redeem__button--secondary"
                            title={t("Open Credits page to view balance", "前往额度页面查看余额", "前往額度頁面查看餘額")}
                        >
                            {t("View Credits", "查看额度", "查看額度")}
                        </button>
                        <button type="button" onClick={() => loadStatus(true)} disabled={refreshing} className="hub-service-redeem__button hub-service-redeem__button--secondary">
                            {refreshing ? t("Refreshing...", "刷新中...") : t("Refresh", "刷新")}
                        </button>
                    </div>
                </div>

                <div className="hub-service-redeem__redeem-panel">
                    <label className="hub-service-redeem__label" htmlFor="hub-service-redeem-code">{t("Redeem Code", "兑换码")}</label>
                    <div className="hub-service-redeem__redeem-row">
                        <input
                            id="hub-service-redeem-code"
                            type="text"
                            value={redeemCode}
                            onChange={(e) => setRedeemCode(e.target.value)}
                            onKeyDown={(e) => { if (e.key === "Enter" && !redeeming) handleRedeem(); }}
                            placeholder={t("Enter service card code", "请输入服务卡兑换码")}
                            autoComplete="off"
                            spellCheck={false}
                            disabled={redeeming}
                            className="hub-service-redeem__input"
                        />
                        <button type="button" onClick={handleRedeem} disabled={redeeming} className="hub-service-redeem__button hub-service-redeem__button--primary">
                            {redeeming ? t("Redeeming...", "兑换中...") : t("Redeem Now", "立即兑换")}
                        </button>
                    </div>
                    {redeemResult && (
                        <div
                            ref={redeemResultRef}
                            className="hub-service-redeem__message hub-service-redeem__message--top"
                            data-kind={redeemResult.ok ? "success" : "danger"}
                            role="status"
                            tabIndex={-1}
                        >
                            {redeemResult.msg}
                        </div>
                    )}
                </div>

                {/* loadError: show inline in the status card, not above the redeem input */}
                {loadError && (
                    <div className="hub-service-redeem__message hub-service-redeem__message--spaced" data-kind="warning">
                        {localizeServiceStatusReason(loadError, lang, t)}
                    </div>
                )}

                <div className="hub-service-redeem__status-grid">
                    <div className="hub-service-redeem__metric-card">
                        <div className="hub-service-redeem__label">{t("Status", "状态")}</div>
                        <div className="hub-service-redeem__chip" data-kind={statusSummary.kind === "active" ? "success" : "warning"}>
                            {statusSummary.label}
                        </div>
                    </div>
                    <div className="hub-service-redeem__metric-card">
                        <div className="hub-service-redeem__label">{t("Authorized Groups", "已授权服务组")}</div>
                        <div className="hub-service-redeem__value">{activeGroupNames.length ? activeGroupNames.join(", ") : "-"}</div>
                    </div>
                    <div className="hub-service-redeem__metric-card">
                        <div className="hub-service-redeem__label">{t("Valid Until", "有效期至")}</div>
                        <div className="hub-service-redeem__value">{expiryLabel}</div>
                    </div>
                    <div className="hub-service-redeem__metric-card">
                        <div className="hub-service-redeem__label">{t("Default Model", "默认模型")}</div>
                        <div className="hub-service-redeem__value">{status?.default_model || "auto"}</div>
                    </div>
                </div>

                {benefitPeriodGroups.length > 0 && (
                    <div className="hub-service-redeem__period-section">
                        <div className="hub-service-redeem__period-heading">
                            <div>
                                <div className="hub-service-redeem__label hub-service-redeem__label--section">{t("New-user period benefit", "新用户周期福利", "新用戶週期福利")}</div>
                                <p>{t("This is a recurring usage allowance, not an account credit balance.", "这是可循环使用的限额，不是账户总点数。", "這是可循環使用的限額，不是帳戶總點數。")}</p>
                                <p>{t("Each card shows the remaining allowance within its own time window; a day includes multiple 5-hour windows.", "每张卡显示各自统计窗口的剩余量；今日累计包含多个 5 小时窗口。", "每張卡顯示各自統計視窗的剩餘量；今日累計包含多個 5 小時視窗。")}</p>
                                <p className="hub-service-redeem__period-scope-note">{t("Each service group has an independent allowance; the limits below are not added together.", "每个服务组的限额彼此独立，以下数值不会相加。", "每個服務組的限額彼此獨立，以下數值不會相加。")}</p>
                            </div>
                        </div>
                        <div className="hub-service-redeem__benefit-groups">
                            {benefitPeriodGroups.map((group) => (
                                <section key={group.serviceGroupID} className="hub-service-redeem__benefit-group" data-service-group={group.serviceGroupID} aria-label={t(`Service group ${group.serviceGroupID} period benefit`, `服务组 ${group.serviceGroupID} 的周期福利`, `服務組 ${group.serviceGroupID} 的週期福利`)}>
                                    <div className="hub-service-redeem__benefit-group-header">
                                        <div className="hub-service-redeem__benefit-group-name">
                                            <span>{t("Service group", "服务组", "服務組")}</span>
                                            <strong>{group.serviceGroupID}</strong>
                                        </div>
                                        <span className="hub-service-redeem__benefit-expiry">
                                            <span>{t("Valid until", "有效期", "有效期")}</span>
                                            <strong>{group.expiry}</strong>
                                        </span>
                                    </div>
                                    <div className="hub-service-redeem__period-grid">
                                        {group.periodInfo.map((entry) => <PeriodLimitCard key={entry.key} entry={entry} t={t} lang={lang} />)}
                                    </div>
                                </section>
                            ))}
                        </div>
                    </div>
                )}

                {(hasWalletCredits || (!hasPeriodBenefit && !isActiveUnmeteredService)) && (
                    <div className="hub-service-redeem__wallet-section">
                        <div className="hub-service-redeem__label hub-service-redeem__label--section">
                            {t("Account credits", "账户点数", "帳戶點數")}
                        </div>
                        <div className="hub-service-redeem__credit-grid">
                            <div className="hub-service-redeem__credit-card">
                                <div className="hub-service-redeem__label">{t("Total credits", "总额度", "總額度")}</div>
                                <div className="hub-service-redeem__value hub-service-redeem__value--primary">{formatCredits(totals.total)}</div>
                            </div>
                            <div className="hub-service-redeem__credit-card">
                                <div className="hub-service-redeem__label">{t("Used credits", "已用额度", "已用額度")}</div>
                                <div className="hub-service-redeem__value hub-service-redeem__value--warning">{formatCredits(totals.used)}</div>
                            </div>
                            <div className="hub-service-redeem__credit-card">
                                <div className="hub-service-redeem__label">{t("Remaining credits", "剩余额度", "剩餘額度")}</div>
                                <div className="hub-service-redeem__value hub-service-redeem__value--success">{formatCredits(totals.remaining)}</div>
                            </div>
                        </div>
                    </div>
                )}

                {isActiveUnmeteredService && !hasPeriodBenefit && (
                    <div className="hub-service-redeem__credit-grid">
                        <div className="hub-service-redeem__credit-card hub-service-redeem__credit-card--unmetered">
                            <div className="hub-service-redeem__label">{t("Service access", "服务权益", "服務權益")}</div>
                            <div className="hub-service-redeem__value hub-service-redeem__value--success">{formatUnlimitedCredits(lang)}</div>
                        </div>
                    </div>
                )}

                {meteredPeriodInfo && (
                    <div className="hub-service-redeem__period-section">
                        <div className="hub-service-redeem__label hub-service-redeem__label--section">
                            {t("Account credit period limits", "账户点数周期限额", "帳戶點數週期限額")}
                        </div>
                        <div className="hub-service-redeem__period-grid">
                            {meteredPeriodInfo.map((entry) => <PeriodLimitCard key={entry.key} entry={entry} t={t} lang={lang} />)}
                        </div>
                    </div>
                )}

                {statusSummary.kind !== "active" && statusSummary.detail ? (
                    <div className="hub-service-redeem__message hub-service-redeem__message--top" data-kind="warning">
                        {statusSummary.detail}
                    </div>
                ) : null}

                {resetVouchers.length ? (
                    <div className="hub-service-redeem__voucher-section">
                        <div className="hub-service-redeem__voucher-heading">
                            <h4 className="hub-service-redeem__label hub-service-redeem__label--section">{t("Quota reset vouchers", "限额重置券", "限額重置券")}</h4>
                            <p id={voucherHintId}>{t("Use before expiry to reset your current 5-hour and daily allowance.", "请在有效期前使用，可重置当前五小时及当天限额。", "請在有效期前使用，可重置當前五小時及當天限額。")}</p>
                        </div>
                        <div className="hub-service-redeem__voucher-list">
                            {resetVouchers.map((voucher) => {
                                const expiry = formatTime(voucher.expires_at, lang);
                                const using = resettingVoucher === voucher.id;
                                return (
                                    <button
                                        key={voucher.id}
                                        type="button"
                                        className="hub-service-redeem__button hub-service-redeem__button--voucher"
                                        disabled={!!resettingVoucher}
                                        aria-busy={using || undefined}
                                        aria-describedby={voucherHintId}
                                        onClick={() => void handleResetVoucher(voucher.id)}
                                        title={t("Use this reset voucher to clear current 5-hour and daily limits", "使用此重置券，清除当前五小时及当天限额", "使用此重置券，清除當前五小時及當天限額")}
                                    >
                                        <ResetVoucherIcon />
                                        <span className="hub-service-redeem__voucher-copy">
                                            <span className="hub-service-redeem__voucher-action">
                                                {using ? t("Using...", "使用中...", "使用中...") : t("Use reset voucher", "使用重置券", "使用重置券")}
                                            </span>
                                            <span className="hub-service-redeem__voucher-expiry">
                                                {t(`Expires ${expiry}`, `有效期至 ${expiry}`, `有效期至 ${expiry}`)}
                                            </span>
                                        </span>
                                    </button>
                                );
                            })}
                        </div>
                    </div>
                ) : null}

                {/* inactive_reasons from Hub: diagnostic info for unavailable states */}
                {!statusSummary.detail && !status?.active && status?.inactive_reasons?.length ? (
                    <div className="hub-service-redeem__message hub-service-redeem__message--top" data-kind="warning">
                        {status.inactive_reasons.map((reason, i) => (
                            <div key={i}>- {localizeServiceStatusReason(reason, lang, t)}</div>
                        ))}
                    </div>
                ) : null}
            </div>

            <div className="hub-service-redeem__card">
                <div className="hub-service-redeem__card-header hub-service-redeem__card-header--compact">
                    <div className="hub-service-redeem__title-group">
                        <h3 className="hub-service-redeem__title">{t("Authorization Breakdown", "授权明细")}</h3>
                    </div>
                    <div className="hub-service-redeem__header-aside">
                        <div className="hub-service-redeem__model-summary">
                            <span className="hub-service-redeem__label">{t("Available Models", "可用模型")}</span>
                            <span className="hub-service-redeem__value">{availableModelSummary}</span>
                        </div>
                        <label
                            className="hub-service-redeem__history-toggle"
                            data-on={showSettledGrants ? "true" : "false"}
                            title={settledGrantCount > 0
                                ? t("Show grants that are expired or have no credits left", "打开后显示已过期和已耗尽的授权", "打開後顯示已過期和已耗盡的授權")
                                : t("No expired or used-up grants", "当前没有已过期或已耗尽的授权", "目前沒有已過期或已耗盡的授權")}
                        >
                            <input
                                type="checkbox"
                                role="switch"
                                aria-checked={showSettledGrants}
                                checked={showSettledGrants}
                                disabled={settledGrantCount === 0}
                                onChange={(event) => {
                                    setShowSettledGrants(event.target.checked);
                                    setGrantDetailPage(1);
                                }}
                            />
                            <span className="hub-service-redeem__history-track" aria-hidden="true"><span /></span>
                            <span>{settledGrantToggleLabel}</span>
                        </label>
                    </div>
                </div>

                {/* Settled grants stay hidden until the header switch is on. */}
                <div ref={grantDetailsRef}>
                    <div className="hub-service-redeem__section">
                    <div className="hub-service-redeem__label">{t("Grant credit details", "授权额度明细", "授權額度明細")}</div>
                    {pagedDetailGrants.length ? (
                        <table className="hub-service-redeem__detail-table">
                            <thead>
                                <tr>
                                    <th scope="col">{t("Service Group", "服务组")}</th>
                                    <th scope="col">{t("Source", "来源")}</th>
                                    <th scope="col">{t("Starts At", "开始时间")}</th>
                                    <th scope="col">{t("Expires At", "到期时间")}</th>
                                    <th scope="col">{t("Credit balance", "账户点数", "帳戶點數")}</th>
                                    <th scope="col">{t("Period allowance", "周期限额", "週期限額")}</th>
                                    <th scope="col">{t("Status", "状态")}</th>
                                </tr>
                            </thead>
                            <tbody>
                                {pagedDetailGrants.map((grant, index) => (
                                    <tr key={[
                                        grant.card_order_id || grant.card_id || grant.id || grant.service_group_id || "grant",
                                        grant.starts_at || "",
                                        grant.expires_at || "",
                                        grant.status || "",
                                        (grantDetailPageSafe - 1) * GRANT_DETAIL_PAGE_SIZE + index,
                                    ].join("-")}>
                                        <td><span className="hub-service-redeem__strong">{grant.service_group_id || "-"}</span></td>
                                        <td>{formatGrantSource(grant, t)}</td>
                                        <td>{formatTime(grant.starts_at, lang)}</td>
                                        <td>{grantExpiryLabel(grant, lang, t)}</td>
                                        {isNewUserLimitCard(grant) ? (
                                            <>
                                                <td className="hub-service-redeem__cell--muted">{t("Not applicable", "不适用", "不適用")}</td>
                                                <td className="hub-service-redeem__cell--benefit">
                                                    {periodAllowanceSummary(grant, t)}
                                                </td>
                                            </>
                                        ) : (
                                            <>
                                                <td>{`${formatCredits(grant.credits_total)} · ${t("used", "已用", "已用")} ${formatCredits(grant.credits_used)}`}</td>
                                                <td className={hasPeriodLimits(grant) ? "hub-service-redeem__cell--benefit" : "hub-service-redeem__cell--muted"}>
                                                    {hasPeriodLimits(grant)
                                                        ? periodAllowanceSummary(grant, t)
                                                        : t("No period limit", "未设周期限额", "未設週期限額")}
                                                </td>
                                            </>
                                        )}
                                        <td>{grantStatusLabel(grant, lang, t)}</td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    ) : (
                        <div className="hub-service-redeem__empty">
                            {settledGrantCount > 0 && !showSettledGrants
                                ? t(
                                    "Expired and used-up grants are hidden. Turn on the switch to show them.",
                                    "已过期和已耗尽的授权已隐藏，打开开关后显示。",
                                    "已過期和已耗盡的授權已隱藏，打開開關後顯示。",
                                )
                                : isActiveUnmeteredService
                                    ? t("Free service does not require grant credit details.", "免费服务无需授权额度明细。", "免費服務無需授權額度明細。")
                                    : t("No grant credit details", "暂无授权额度明细", "暫無授權額度明細")}
                        </div>
                    )}
                    </div>
                    {grantDetailPageCount > 1 ? (
                        <nav className="hub-service-redeem__pagination" aria-label={t("Grant credit pages", "授权明细分页", "授權明细分頁")}>
                            <button
                                type="button"
                                disabled={grantDetailPageSafe <= 1}
                                onClick={() => showGrantDetailPage(Math.max(1, grantDetailPageSafe - 1))}
                            >
                                {t("Previous", "上一页", "上一頁")}
                            </button>
                            <span>
                                {t(
                                    `Page ${grantDetailPageSafe} of ${grantDetailPageCount} · ${GRANT_DETAIL_PAGE_SIZE} per page`,
                                    `第 ${grantDetailPageSafe} / ${grantDetailPageCount} 页 · 每页 ${GRANT_DETAIL_PAGE_SIZE} 条`,
                                    `第 ${grantDetailPageSafe} / ${grantDetailPageCount} 頁 · 每頁 ${GRANT_DETAIL_PAGE_SIZE} 條`,
                                )}
                            </span>
                            <button
                                type="button"
                                disabled={grantDetailPageSafe >= grantDetailPageCount}
                                onClick={() => showGrantDetailPage(Math.min(grantDetailPageCount, grantDetailPageSafe + 1))}
                            >
                                {t("Next", "下一页", "下一頁")}
                            </button>
                        </nav>
                    ) : null}
                </div>

                {/* Authorized Models table */}
                <div className="hub-service-redeem__section hub-service-redeem__section--large">
                    <div className="hub-service-redeem__label hub-service-redeem__label--spaced">{t("Authorized Models", "授权模型列表")}</div>
                    {authorizedModelsForDisplay.length ? (
                        <div className="hub-service-redeem__models-wrap">
                            <table className="hub-service-redeem__detail-table hub-service-redeem__models-table">
                                <colgroup>
                                    <col className="hub-service-redeem__model-col" />
                                    <col className="hub-service-redeem__group-col" />
                                </colgroup>
                                <thead>
                                    <tr>
                                        <th scope="col">{t("Model", "模型")}</th>
                                        <th scope="col">{t("Service Groups", "服务组")}</th>
                                    </tr>
                                </thead>
                                <tbody>
                                    {authorizedModelsForDisplay.map((model) => {
                                        const groups = (model.service_group_ids || []).filter(Boolean);
                                        return (
                                            <tr key={model.name}>
                                                <td>
                                                    <span className="hub-service-redeem__model-name">{capabilityModelMenuLabel(model.name || "auto", model.billing_multiplier)}</span>
                                                </td>
                                                <td>
                                                    <div className="hub-service-redeem__group-list">
                                                        {groups.length ? groups.map((group) => (
                                                            <span key={group} className="hub-service-redeem__group-tag">{group}</span>
                                                        )) : <span className="hub-service-redeem__empty-inline">-</span>}
                                                    </div>
                                                </td>
                                            </tr>
                                        );
                                    })}
                                </tbody>
                            </table>
                        </div>
                    ) : (
                        <div className="hub-service-redeem__empty">{t("No model permissions yet", "当前还没有模型权限")}</div>
                    )}
                </div>
            </div>
        </div>
    );
}
