import { useEffect, useRef, useState } from "react";
import type { ReactNode } from "react";
import {
    SKILL_CARD_PAGE_SIZE,
    hubCatalogRowBits,
    type MixedSkillSearchResult,
} from "./skillsManagementUtils";
import { MaclawAppMarketPreview } from "./MaclawAppMarketPreview";

type LocalizeText = (en: string, zhHans: string, zhHant: string) => string;

interface HubRecommendationCatalogProps {
    skills: MixedSkillSearchResult[];
    localizeText: LocalizeText;
    /** Source / product / trust badge line rendered by the parent panel. */
    renderBadges: (skill: MixedSkillSearchResult) => ReactNode;
    /** Install / Update / Installed action button rendered by the parent panel. */
    renderAction: (skill: MixedSkillSearchResult) => ReactNode;
}

// Recommendation catalog of the Capability Market: card grid — four cards
// across on desktop, twenty cards per page (SKILL_CARD_PAGE_SIZE), mirroring
// the installed-skill catalog geometry. Owns its pagination state; resets back
// to page 1 whenever the recommendations list is refreshed.
export function HubRecommendationCatalog({ skills, localizeText, renderBadges, renderAction }: HubRecommendationCatalogProps) {
    const [page, setPage] = useState(1);
    const rootRef = useRef<HTMLDivElement>(null);

    useEffect(() => {
        setPage((prev) => Math.min(
            Math.max(1, prev),
            Math.max(1, Math.ceil(skills.length / SKILL_CARD_PAGE_SIZE)),
        ));
    }, [skills]);

    const pageCount = Math.max(1, Math.ceil(skills.length / SKILL_CARD_PAGE_SIZE));
    const pageSafe = Math.min(Math.max(1, page), pageCount);

    useEffect(() => {
        const node = rootRef.current;
        if (node && typeof node.scrollIntoView === "function") {
            node.scrollIntoView({ block: "start" });
        }
    }, [pageSafe]);

    const rangeStart = skills.length === 0 ? 0 : (pageSafe - 1) * SKILL_CARD_PAGE_SIZE + 1;
    const rangeEnd = Math.min(pageSafe * SKILL_CARD_PAGE_SIZE, skills.length);
    const paged = skills.slice((pageSafe - 1) * SKILL_CARD_PAGE_SIZE, pageSafe * SKILL_CARD_PAGE_SIZE);

    return (
        <div ref={rootRef} data-testid="hub-recommendation-catalog">
            <div className="sk-hub-grid">
                {paged.map((skill, index) => (
                    <HubRecommendationCard
                        key={`${skill.source || "skill"}-${skill.id || skill.name}-${(pageSafe - 1) * SKILL_CARD_PAGE_SIZE + index}`}
                        skill={skill}
                        localizeText={localizeText}
                        renderBadges={renderBadges}
                        renderAction={renderAction}
                    />
                ))}
            </div>
            {pageCount > 1 && (
                <div className="sk-pager">
                    <span className="sk-pager__meta">
                        {localizeText(
                            `${rangeStart}–${rangeEnd} of ${skills.length}`,
                            `第 ${rangeStart}–${rangeEnd} 个，共 ${skills.length} 个`,
                            `第 ${rangeStart}–${rangeEnd} 個，共 ${skills.length} 個`,
                        )}
                    </span>
                    <div className="sk-pager__controls">
                        <button
                            type="button"
                            className="btn-secondary sk-pager__btn"
                            disabled={pageSafe <= 1}
                            onClick={() => setPage(pageSafe - 1)}
                        >
                            {localizeText("Previous", "上一页", "上一頁")}
                        </button>
                        <span className="sk-pager__meta">
                            {localizeText(
                                `Page ${pageSafe} / ${pageCount}`,
                                `第 ${pageSafe} / ${pageCount} 页`,
                                `第 ${pageSafe} / ${pageCount} 頁`,
                            )}
                        </span>
                        <button
                            type="button"
                            className="btn-secondary sk-pager__btn"
                            disabled={pageSafe >= pageCount}
                            onClick={() => setPage(pageSafe + 1)}
                        >
                            {localizeText("Next", "下一页", "下一頁")}
                        </button>
                    </div>
                </div>
            )}
        </div>
    );
}

function HubRecommendationCard({ skill, localizeText, renderBadges, renderAction }: {
    skill: MixedSkillSearchResult;
    localizeText: LocalizeText;
    renderBadges: (skill: MixedSkillSearchResult) => ReactNode;
    renderAction: (skill: MixedSkillSearchResult) => ReactNode;
}) {
    const { descTitle, metaParts, showSourceBadges } = hubCatalogRowBits(skill, localizeText);
    return (
        <div className="sk-hub-card">
            <div className="sk-hub-card__head">
                <span className="sk-hub-card__name" title={skill.name}>{skill.name}</span>
                {skill.version && <span className="sk-hub-card__version">{/^v/i.test(skill.version) ? skill.version : `v${skill.version}`}</span>}
            </div>
            {showSourceBadges && (
                <div className="sk-hub-card__badges">
                    {renderBadges(skill)}
                </div>
            )}
            <div className="sk-hub-card__desc" title={descTitle || undefined}>
                {skill.description || localizeText("No description", "暂无描述", "暫無描述")}
            </div>
            {metaParts.length > 0 && (
                <div className="sk-hub-card__meta" title={metaParts.join(" · ")}>{metaParts.join(" · ")}</div>
            )}
            <MaclawAppMarketPreview skill={skill} localizeText={localizeText} />
            <div className="sk-hub-card__foot">
                {renderAction(skill)}
            </div>
        </div>
    );
}
