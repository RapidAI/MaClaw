import { useEffect, useState, type CSSProperties } from "react";
import { FetchMaclawLLMProfileModels } from "../../../../wailsjs/go/main/App";
import { hubOfficialModelAliases } from "../../../utils/capabilityModelLabel";
import { tailText } from "../../../i18n/mnTail";
import { presetProviderDisplayName } from "../../remote/presetProviderLabel";
import type { Theme } from "../aiAssistantPanelTheme";
import { popoverItemKeyDown, TaskConfigPopoverShell } from "./TaskConfigPopoverShell";
import { popoverItemStyle, popoverListStyle, popoverSepStyle } from "./taskConfigPopoverStyles";
import {
    listedModelsWithCurrent,
    taskModelPairEqual,
    type TaskModelAssignment,
    type TaskModelProvider,
} from "./taskModelChoice";

export function TaskModelPickerPopover({
    anchor,
    theme: t,
    lang,
    providers,
    assignment,
    providerId,
    model,
    pinned,
    onFollow,
    onPick,
    onClose,
    coding,
}: {
    anchor: HTMLElement | null;
    theme: Theme;
    lang?: string;
    providers: TaskModelProvider[];
    assignment: TaskModelAssignment | null;
    providerId: string;
    model: string;
    pinned: boolean;
    onFollow: () => void;
    onPick: (providerId: string, model: string) => void;
    onClose: () => void;
    /** Coding tasks only. Chat leaves this unset, so the menu stays one list. */
    coding?: {
        follows: boolean;
        providerId: string;
        model: string;
        assignment: TaskModelAssignment | null;
        onFollow: () => void;
        onPick: (providerId: string, model: string) => void;
    };
}) {
    const initial = String(providerId || assignment?.providerId || providers[0]?.id || "").trim();
    const [browseId, setBrowseId] = useState(initial);
    const [models, setModels] = useState<string[]>([]);
    const [loading, setLoading] = useState(false);
    const browse = providers.find((item) => item.id === browseId) || null;
    const followSelected = !pinned;
    const browseKey = browse ? `${browse.id}\0${browse.isHubService ? 1 : 0}\0${browse.model || ""}\0${(browse.models || []).join("\0")}` : "";
    const currentOnBrowse = browse && browse.id === providerId ? model : "";
    const codingInitial = coding
        ? String((coding.follows ? coding.assignment?.providerId || coding.providerId : coding.providerId || coding.assignment?.providerId) || providers[0]?.id || "").trim()
        : "";
    const [codingBrowseId, setCodingBrowseId] = useState(codingInitial);
    const [codingModels, setCodingModels] = useState<string[]>([]);
    const [codingLoading, setCodingLoading] = useState(false);
    const codingBrowse = coding ? (providers.find((item) => item.id === codingBrowseId) || null) : null;
    const codingBrowseKey = codingBrowse ? `${codingBrowse.id}\0${codingBrowse.isHubService ? 1 : 0}\0${codingBrowse.model || ""}\0${(codingBrowse.models || []).join("\0")}` : "";
    const codingCurrentOnBrowse = codingBrowse && coding && codingBrowse.id === coding.providerId ? coding.model : "";

    useEffect(() => {
        if (!browse) {
            setModels([]);
            setLoading(false);
            return;
        }
        const current = browse.id === providerId ? model : "";
        if (browse.isHubService) {
            setModels(listedModelsWithCurrent(hubOfficialModelAliases(), current));
            setLoading(false);
            return;
        }
        const seeded = listedModelsWithCurrent([browse.model || "", ...(browse.models || [])], current);
        setModels(seeded);
        if (typeof FetchMaclawLLMProfileModels !== "function") return;
        let cancelled = false;
        setLoading(true);
        const providerToFetch = browse.id;
        void Promise.resolve(FetchMaclawLLMProfileModels(providerToFetch)).then((items: any) => {
            if (cancelled) return;
            const fetched = Array.isArray(items)
                ? items.map((item) => String(item?.id ?? item?.ID ?? item?.name ?? item?.Name ?? "").trim()).filter(Boolean)
                : [];
            setModels(listedModelsWithCurrent([...seeded, ...fetched], current));
        }).catch(() => {
            if (!cancelled) setModels(seeded);
        }).finally(() => {
            if (!cancelled) setLoading(false);
        });
        return () => { cancelled = true; };
    }, [browseKey, currentOnBrowse, model, providerId]);

    const codingProviderId = coding?.providerId || "";
    const codingModelValue = coding?.model || "";
    useEffect(() => {
        if (!codingBrowse) {
            setCodingModels([]);
            setCodingLoading(false);
            return;
        }
        const current = codingBrowse.id === codingProviderId ? codingModelValue : "";
        if (codingBrowse.isHubService) {
            setCodingModels(listedModelsWithCurrent(hubOfficialModelAliases(), current));
            setCodingLoading(false);
            return;
        }
        const seeded = listedModelsWithCurrent([codingBrowse.model || "", ...(codingBrowse.models || [])], current);
        setCodingModels(seeded);
        if (typeof FetchMaclawLLMProfileModels !== "function") return;
        let cancelled = false;
        setCodingLoading(true);
        const providerToFetch = codingBrowse.id;
        void Promise.resolve(FetchMaclawLLMProfileModels(providerToFetch)).then((items: any) => {
            if (cancelled) return;
            const fetched = Array.isArray(items)
                ? items.map((item) => String(item?.id ?? item?.ID ?? item?.name ?? item?.Name ?? "").trim()).filter(Boolean)
                : [];
            setCodingModels(listedModelsWithCurrent([...seeded, ...fetched], current));
        }).catch(() => {
            if (!cancelled) setCodingModels(seeded);
        }).finally(() => {
            if (!cancelled) setCodingLoading(false);
        });
        return () => { cancelled = true; };
    }, [codingBrowseKey, codingCurrentOnBrowse, codingModelValue, codingProviderId]);

    const pick = (nextProviderId: string, nextModel: string) => {
        if (taskModelPairEqual(nextProviderId, nextModel, assignment?.providerId, assignment?.model)) {
            onFollow();
        } else {
            onPick(nextProviderId, nextModel);
        }
        onClose();
    };
    const pickCoding = (nextProviderId: string, nextModel: string) => {
        if (!coding) return;
        if (taskModelPairEqual(nextProviderId, nextModel, coding.assignment?.providerId, coding.assignment?.model)) {
            coding.onPick("", "");
        } else {
            coding.onPick(nextProviderId, nextModel);
        }
        onClose();
    };
    // Section head: tag pill + hairline, so 审查/编码 read as two separate panels
    // instead of one flat list where provider names repeat.
    const sectionHeadStyle: CSSProperties = { display: "flex", alignItems: "center", gap: 8, padding: "2px 4px 6px" };
    const sectionTagStyle: CSSProperties = {
        display: "inline-flex",
        alignItems: "center",
        gap: 6,
        padding: "2px 9px",
        borderRadius: 999,
        background: `color-mix(in srgb, ${t.btnColor} 10%, ${t.bg})`,
        color: t.btnColor,
        fontSize: 11,
        fontWeight: 700,
        letterSpacing: "0.02em",
        flexShrink: 0,
    };
    const sectionRuleStyle: CSSProperties = { flex: 1, height: 1, background: t.fieldBorder, opacity: 0.7, minWidth: 0 };
    const miniLabelStyle: CSSProperties = {
        padding: "5px 10px 2px",
        fontSize: 10,
        fontWeight: 700,
        letterSpacing: "0.05em",
        color: t.textMuted,
    };
    const browseMarkStyle: CSSProperties = { flexShrink: 0, color: t.textMuted, fontSize: 12, lineHeight: 1 };

    return (
        <TaskConfigPopoverShell anchor={anchor} theme={t} onClose={onClose} width={344} data-testid="task-model-popover">
            <div style={popoverListStyle()}>
                {coding && (
                    <div aria-hidden="true" style={sectionHeadStyle}>
                        <span style={sectionTagStyle}>{tailText(lang ?? "", "Review", "审查")}</span>
                        <span style={sectionRuleStyle} />
                    </div>
                )}
                <div
                    role="button"
                    tabIndex={0}
                    data-testid="task-model-follow"
                    onClick={() => { onFollow(); onClose(); }}
                    onKeyDown={popoverItemKeyDown(() => { onFollow(); onClose(); })}
                    style={popoverItemStyle(t, { selected: followSelected }).item}
                >
                    <span style={{ flex: 1, minWidth: 0 }}>
                        <span style={popoverItemStyle(t, { selected: followSelected }).meta}>
                            {coding
                                ? tailText(lang ?? "", "Same as coding", "与编码相同")
                                : tailText(lang ?? "", "Use model assignment", "使用模型分配")}
                        </span>
                        {(coding
                            ? [coding.assignment?.providerName, coding.assignment?.model]
                            : [assignment?.providerName, assignment?.model]
                        ).filter(Boolean).length > 0 && (
                            <span style={popoverItemStyle(t, { selected: followSelected }).desc}>
                                {(coding
                                    ? [coding.assignment?.providerName, coding.assignment?.model]
                                    : [assignment?.providerName, assignment?.model]
                                ).filter(Boolean).join(" · ")}
                            </span>
                        )}
                    </span>
                </div>
                {providers.length > 1 && (
                    <div aria-hidden="true" style={miniLabelStyle}>{tailText(lang ?? "", "Providers", "服务商")}</div>
                )}
                {providers.map((provider) => {
                    const selected = provider.id === browseId;
                    const visual = popoverItemStyle(t, { selected });
                    return (
                        <div
                            key={provider.id}
                            role="button"
                            tabIndex={0}
                            data-testid={`task-model-provider-${provider.id}`}
                            onClick={() => setBrowseId(provider.id)}
                            onKeyDown={popoverItemKeyDown(() => setBrowseId(provider.id))}
                            style={visual.item}
                        >
                            <span style={visual.meta}>{presetProviderDisplayName(lang, provider.name)}</span>
                            {selected && <span aria-hidden="true" style={browseMarkStyle}>›</span>}
                        </div>
                    );
                })}
                {browse && models.length > 0 && (
                    <div aria-hidden="true" style={miniLabelStyle}>{tailText(lang ?? "", "Models", "模型")}</div>
                )}
                {browse && models.map((item) => {
                    const selected = pinned && browse.id === providerId && taskModelPairEqual(browse.id, item, providerId, model);
                    const visual = popoverItemStyle(t, { selected });
                    return (
                        <div
                            key={item}
                            role="button"
                            tabIndex={0}
                            data-testid={`task-model-option-${item}`}
                            onClick={() => pick(browse.id, item)}
                            onKeyDown={popoverItemKeyDown(() => pick(browse.id, item))}
                            style={{ ...visual.item, paddingLeft: 22 }}
                        >
                            <span style={visual.meta}>{item}</span>
                        </div>
                    );
                })}
                {browse && loading && models.length === 0 && (
                    <div style={popoverItemStyle(t, { disabled: true }).item}>
                        {tailText(lang ?? "", "Loading models…", "正在加载模型…")}
                    </div>
                )}
                {coding && (
                    <>
                        <div aria-hidden="true" style={popoverSepStyle(t)} />
                        <div aria-hidden="true" style={sectionHeadStyle}>
                            <span style={sectionTagStyle}>{tailText(lang ?? "", "Coding", "编码")}</span>
                            <span style={sectionRuleStyle} />
                        </div>
                        <div
                            role="button"
                            tabIndex={0}
                            data-testid="task-model-coding-follow"
                            onClick={() => { coding.onFollow(); onClose(); }}
                            onKeyDown={popoverItemKeyDown(() => { coding.onFollow(); onClose(); })}
                            style={popoverItemStyle(t, { selected: coding.follows }).item}
                        >
                            <span style={{ flex: 1, minWidth: 0 }}>
                                <span style={popoverItemStyle(t, { selected: coding.follows }).meta}>
                                    {tailText(lang ?? "", "Use model assignment", "使用模型分配")}
                                </span>
                                {(coding.assignment?.providerName || coding.assignment?.model) && (
                                    <span style={popoverItemStyle(t, { selected: coding.follows }).desc}>
                                        {[coding.assignment?.providerName, coding.assignment?.model].filter(Boolean).join(" · ")}
                                    </span>
                                )}
                            </span>
                        </div>
                        {providers.length > 1 && (
                            <div aria-hidden="true" style={miniLabelStyle}>{tailText(lang ?? "", "Providers", "服务商")}</div>
                        )}
                        {providers.map((provider) => {
                            const selected = provider.id === codingBrowseId;
                            const visual = popoverItemStyle(t, { selected });
                            return (
                                <div
                                    key={`coding-${provider.id}`}
                                    role="button"
                                    tabIndex={0}
                                    data-testid={`task-model-coding-provider-${provider.id}`}
                                    onClick={() => setCodingBrowseId(provider.id)}
                                    onKeyDown={popoverItemKeyDown(() => setCodingBrowseId(provider.id))}
                                    style={visual.item}
                                >
                                    <span style={visual.meta}>{presetProviderDisplayName(lang, provider.name)}</span>
                                    {selected && <span aria-hidden="true" style={browseMarkStyle}>›</span>}
                                </div>
                            );
                        })}
                        {codingBrowse && codingModels.length > 0 && (
                            <div aria-hidden="true" style={miniLabelStyle}>{tailText(lang ?? "", "Models", "模型")}</div>
                        )}
                        {codingBrowse && codingModels.map((item) => {
                            const selected = !coding.follows && codingBrowse.id === coding.providerId && taskModelPairEqual(codingBrowse.id, item, coding.providerId, coding.model);
                            const visual = popoverItemStyle(t, { selected });
                            return (
                                <div
                                    key={`coding-model-${item}`}
                                    role="button"
                                    tabIndex={0}
                                    data-testid={`task-model-coding-option-${item}`}
                                    onClick={() => pickCoding(codingBrowse.id, item)}
                                    onKeyDown={popoverItemKeyDown(() => pickCoding(codingBrowse.id, item))}
                                    style={{ ...visual.item, paddingLeft: 22 }}
                                >
                                    <span style={visual.meta}>{item}</span>
                                </div>
                            );
                        })}
                        {codingBrowse && codingLoading && codingModels.length === 0 && (
                            <div style={popoverItemStyle(t, { disabled: true }).item}>
                                {tailText(lang ?? "", "Loading models…", "正在加载模型…")}
                            </div>
                        )}
                    </>
                )}
            </div>
        </TaskConfigPopoverShell>
    );
}


