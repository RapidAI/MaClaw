import type { CSSProperties } from "react";
import { colors } from "./styles";
import { getSkillSourceLabel } from "./SkillSourceBadge";
import { isMaclawAppSearchResult } from "./SkillProductBadge";

/** Pill modifier for a trust level; unknown levels read as community. */
export function trustPillClass(level: string): string {
    switch (level) {
        case "official":
        case "builtin":
        case "trusted":
        case "enterprise":
            return "sk-pill--trust-official";
        case "agent-created":
            return "sk-pill--disabled";
        default:
            return "sk-pill--trust-community";
    }
}

export function trustLevelLabel(level: string, localizeText: (en: string, zhHans: string, zhHant: string) => string): string {
    switch (level) {
        case "official":
        case "builtin":
            return localizeText("Official", "官方", "官方");
        case "trusted":
        case "enterprise":
            return localizeText("Trusted", "可信", "可信");
        case "community":
            return localizeText("Community", "社区", "社區");
        case "agent-created":
            return localizeText("Agent", "Agent生成", "Agent生成");
        default:
            return localizeText("3rd-party", "第三方", "第三方");
    }
}

export function shouldShowTrustBadge(level: string | undefined): boolean {
    return !!level && level !== "unknown";
}

export function formatDownloads(n: number): string {
    if (!Number.isFinite(n) || n < 0) return "0";
    if (n >= 10000) return (n / 10000).toFixed(1).replace(/\.0$/, "") + "w";
    if (n >= 1000) return (n / 1000).toFixed(1).replace(/\.0$/, "") + "k";
    return String(Math.floor(n));
}

let skillDateFormatter: Intl.DateTimeFormat | null = null;

export function formatDate(dateStr: string): string {
    if (!dateStr) return "";
    try {
        const d = new Date(dateStr);
        if (isNaN(d.getTime())) return "";
        if (!skillDateFormatter) {
            skillDateFormatter = new Intl.DateTimeFormat(undefined, { year: "numeric", month: "short", day: "numeric" });
        }
        return skillDateFormatter.format(d);
    } catch {
        return "";
    }
}

const HUB_VERSION_PATTERN = /^[vV0-9][A-Za-z0-9._+-]*$/;

export function displayHubVersion(version?: string): string {
    const value = String(version || "").trim();
    if (!value || value.length > 32 || !HUB_VERSION_PATTERN.test(value)) {
        return "";
    }
    return value;
}

export function renderStars(avg: number): string {
    if (!Number.isFinite(avg) || avg <= 0) return "Rating -";
    return `Rating ${avg.toFixed(1)}`;
}

export const hubCatalogGithubStyle: CSSProperties = {
    display: "flex",
    gap: "8px",
    minWidth: 0,
    marginTop: "2px",
    overflow: "hidden",
    fontSize: "0.66rem",
    color: colors.textMuted,
};

export const hubCatalogLinkStyle: CSSProperties = {
    padding: 0,
    border: "none",
    background: "transparent",
    color: colors.link,
    cursor: "pointer",
    fontSize: "0.66rem",
    textAlign: "left",
    textDecoration: "underline",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
    minWidth: 0,
    flex: "1 1 auto",
    maxWidth: "100%",
};

export const hubCatalogPathStyle: CSSProperties = {
    minWidth: 0,
    flex: "1 1 auto",
    overflow: "hidden",
    textOverflow: "ellipsis",
    whiteSpace: "nowrap",
};

export const hubCatalogActionStyle: CSSProperties = {
    fontSize: "0.72rem",
    padding: "2px 10px",
    flexShrink: 0,
    alignSelf: "center",
};

export const settingsControlStyle: CSSProperties = {
    display: "inline-flex",
    alignItems: "center",
    gap: "6px",
    minWidth: 0,
};

export const settingsNumberStyle: CSSProperties = {
    width: "88px",
    fontSize: "0.74rem",
    padding: "2px 6px",
    fontVariantNumeric: "tabular-nums",
};

export const settingsSaveBtnStyle: CSSProperties = {
    fontSize: "0.7rem",
    padding: "2px 8px",
};

export const settingsFootStyle: CSSProperties = {
    padding: "6px 10px",
    borderTop: `1px solid ${colors.borderLight}`,
    fontSize: "0.68rem",
    color: colors.textMuted,
    lineHeight: 1.4,
};

// ===== Shared capability-market catalog bits (row + card renderers) =====

/** Card-catalog geometry: four cards across, twenty cards on a page. */
export const SKILL_CARD_COLUMNS = 4;
export const SKILL_CARD_PAGE_SIZE = 20;

export interface MixedSkillSearchResult {
    id: string;
    name: string;
    description: string;
    tags: string[];
    source: string;
    source_label: string;
    install_ref?: string;
    file_path?: string;
    version?: string;
    author?: string;
    permissions?: string[];
    created_at?: string;
    trust_level?: string;
    avg_rating: number;
    rating_count: number;
    downloads: number;
    score: number;
    price: number;
    repo_url?: string;
    installed: boolean;
    installed_name?: string;
    can_update: boolean;
    has_update: boolean;
    product_kind?: string;
    is_maclaw_app?: boolean;
    maclaw_app_id?: string;
    maclaw_app_name?: string;
    maclaw_app_description?: string;
    maclaw_app_category?: string;
    maclaw_app_icon?: string;
    maclaw_app_input_mode?: string;
    maclaw_app_output_modes?: string[];
    maclaw_app_definition_sha256?: string;
    maclaw_app_test_evidence?: {
        run_id?: string;
        verified_at?: string;
        definition_fingerprint?: string;
        artifact_present?: boolean;
        artifact_name?: string;
        output_count?: number;
        primary_result?: string;
        result_payload?: Record<string, unknown>;
    };
    artifact_contract_required?: boolean;
    artifact_contract_output_modes?: string[];
    artifact_contract_presentation?: string;
}

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

/** Single source of truth for the source/product/trust badge visibility. */
export function hasHubSourceBadges(skill: MixedSkillSearchResult): boolean {
    return Boolean(
        getSkillSourceLabel(skill)
        || isMaclawAppSearchResult(skill)
        || shouldShowTrustBadge(skill.trust_level),
    );
}

/** Derived display bits shared by the catalog row and card renderers. */
export function hubCatalogRowBits(skill: MixedSkillSearchResult, localizeText: LocalizeText): {
    descTitle: string;
    metaParts: string[];
    showSourceBadges: boolean;
} {
    const descTitle = [skill.description, ...(skill.tags || [])].filter(Boolean).join(" · ");
    const priceLabel = skill.price > 0
        ? localizeText(`Price ${skill.price}`, `价格 ${skill.price}`, `價格 ${skill.price}`)
        : "";
    const ratingValue = Number(skill.avg_rating);
    const ratingLabel = skill.rating_count > 0 && Number.isFinite(ratingValue)
        ? ratingValue.toFixed(1) + " (" + skill.rating_count + ")"
        : "";
    const metaParts = [
        skill.author,
        skill.downloads > 0 ? formatDownloads(skill.downloads) : "",
        ratingLabel,
        priceLabel,
    ].filter((part): part is string => Boolean(part));
    return { descTitle, metaParts, showSourceBadges: hasHubSourceBadges(skill) };
}

export const LEARNED_DESCRIPTION_PREVIEW_CHARS = 20;

function previewSkillDescription(description: string | undefined | null, maxChars = LEARNED_DESCRIPTION_PREVIEW_CHARS, emptyText = "-"): { preview: string; tooltip?: string } {
    const normalized = (description || "").trim().replace(/\s+/g, " ");
    if (!normalized) return { preview: emptyText };
    const chars = Array.from(normalized);
    return chars.length <= maxChars ? { preview: normalized } : { preview: chars.slice(0, maxChars).join("") + "...", tooltip: normalized };
}

export function getLearnedSkillDescriptionPreview(description: string, maxChars = LEARNED_DESCRIPTION_PREVIEW_CHARS, emptyText = "-"): string {
    return previewSkillDescription(description, maxChars, emptyText).preview;
}

export function skillDescriptionTooltip(description: string, maxChars = LEARNED_DESCRIPTION_PREVIEW_CHARS): string | undefined {
    return previewSkillDescription(description, maxChars, "").tooltip;
}

