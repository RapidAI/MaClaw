/** 欢迎页那两张固定表 + 画像驱动的排序助手（阶段四）。
 *
 * 固定表是**第三层兜底**：它不需要画像、不需要模型、离线可用 —— 画像还没
 * 长出来的时候，用户看到的仍然是它（§14.5 / D26）。一条都不删。
 */

/** Four task starters shown on the reference workbench home. Keep these as
 * plain composer fills so a click never opens the legacy template wizard. */
export const REFERENCE_QUICK_TASKS = [
    {
        id: "meeting-notes",
        label: "整理会议纪要",
        labelEn: "Meeting notes",
        prompt: "整理本周会议纪要，提炼关键决策、行动项、负责人和截止时间。",
        promptEn: "Summarize this week's meeting notes, extracting decisions, action items, owners, and due dates.",
        icon: "meeting",
    },
    {
        id: "client-email",
        label: "回复客户邮件",
        labelEn: "Reply to client email",
        prompt: "回复客户邮件：根据附件或上下文拟定礼貌、清晰的回复。",
        promptEn: "Draft a polite, clear reply to the client email using the attached context.",
        icon: "mail",
    },
    {
        id: "weekly-report",
        label: "制作周报",
        labelEn: "Weekly report",
        prompt: "制作本周工作周报，包含进展、风险和下周计划。",
        promptEn: "Create this week's work update with progress, risks, and next week's plan.",
        icon: "chart",
    },
    {
        id: "schedule-meeting",
        label: "安排会议",
        labelEn: "Schedule a meeting",
        prompt: "安排会议：根据参与人、时间偏好和议题给出会议安排建议。",
        promptEn: "Schedule a meeting from the participants, preferred times, and agenda.",
        icon: "schedule",
    },
] as const;

/** Secondary task starters from the workbench reference. They stay local to
 * the welcome surface and only fill the composer when selected. */
export const REFERENCE_TASK_CATEGORIES = [
    { id: "business", label: "经营分析", labelEn: "Business" },
    { id: "ops", label: "运营排障", labelEn: "Operations" },
    { id: "research", label: "科研资料", labelEn: "Research" },
    { id: "grant", label: "科研申报", labelEn: "Grant writing" },
    { id: "writing", label: "写作/沟通", labelEn: "Writing" },
    { id: "knowledge", label: "知识文档", labelEn: "Knowledge" },
    { id: "workflow", label: "自动化流程", labelEn: "Automation" },
    { id: "data", label: "数据表格", labelEn: "Data" },
] as const;
export type ReferenceTaskCategory = typeof REFERENCE_TASK_CATEGORIES[number]["id"];
export const REFERENCE_TASK_SUGGESTIONS: Record<ReferenceTaskCategory, readonly { id: string; title: string; titleEn: string; detail: string; detailEn: string; prompt: string; promptEn: string; icon: string }[]> = {
    business: [
        { id: "competitor", title: "做一份可汇报的竞品分析", titleEn: "Create a presentation-ready competitor analysis", detail: "结论、对比表、机会与下一步", detailEn: "Conclusions, comparison table, opportunities", prompt: "做一份可汇报的竞品分析，给出结论、对比表、机会和下一步。", promptEn: "Create a presentation-ready competitor analysis with conclusions, comparisons, opportunities, and next steps.", icon: "chart" },
        { id: "project-plan", title: "把零散想法整理成项目方案", titleEn: "Turn scattered ideas into a project plan", detail: "目标、范围、里程碑、风险", detailEn: "Goals, scope, milestones, and risks", prompt: "把这些零散想法整理成项目方案，明确目标、范围、里程碑和风险。", promptEn: "Turn these scattered ideas into a project plan with goals, scope, milestones, and risks.", icon: "strategy" },
        { id: "contract-review", title: "审查合同并列出谈判要点", titleEn: "Review a contract and list negotiation points", detail: "按风险等级给可改条款", detailEn: "Suggested changes grouped by risk", prompt: "审查这份合同，按风险等级列出谈判要点和可修改条款。", promptEn: "Review this contract and list negotiation points and suggested changes by risk level.", icon: "contract" },
        { id: "quarter-review", title: "制定季度经营复盘", titleEn: "Plan a quarterly business review", detail: "指标、原因、下步动作", detailEn: "Metrics, causes, and next actions", prompt: "制定季度经营复盘，梳理指标、原因和下一步动作。", promptEn: "Plan a quarterly business review covering metrics, causes, and next actions.", icon: "target" },
    ],
    ops: [
        { id: "incident", title: "整理线上故障复盘", titleEn: "Summarize an incident review", detail: "影响、时间线、根因、改进", detailEn: "Impact, timeline, root cause, fixes", prompt: "整理这次线上故障复盘，输出影响、时间线、根因和改进项。", promptEn: "Summarize this production incident with impact, timeline, root cause, and fixes.", icon: "bug" },
        { id: "runbook", title: "生成一份运维排障手册", titleEn: "Generate an operations runbook", detail: "现象、检查、回滚、值班交接", detailEn: "Symptoms, checks, rollback, handoff", prompt: "根据现有资料生成运维排障手册，包含检查、回滚和交接步骤。", promptEn: "Generate an operations runbook with checks, rollback, and handoff steps.", icon: "server" },
    ],
    research: [
        { id: "literature", title: "整理文献并提炼研究空白", titleEn: "Organize literature and identify gaps", detail: "主题、方法、结论、空白", detailEn: "Themes, methods, findings, gaps", prompt: "整理这些文献，按主题、方法和结论提炼研究空白。", promptEn: "Organize these papers by theme, method, findings, and gaps.", icon: "knowledge" },
        { id: "experiment", title: "设计一份实验方案", titleEn: "Design an experiment plan", detail: "变量、样本、步骤、评价指标", detailEn: "Variables, samples, steps, metrics", prompt: "设计一份可执行的实验方案，明确变量、样本、步骤和评价指标。", promptEn: "Design an executable experiment plan with variables, samples, steps, and metrics.", icon: "diagram" },
    ],
    grant: [
        { id: "proposal", title: "搭建科研申报书框架", titleEn: "Build a research proposal outline", detail: "立项依据、目标、方法、预算", detailEn: "Rationale, goals, methods, budget", prompt: "搭建科研申报书框架，覆盖立项依据、目标、方法和预算。", promptEn: "Build a research proposal outline covering rationale, goals, methods, and budget.", icon: "form" },
        { id: "abstract", title: "润色项目摘要", titleEn: "Polish a project abstract", detail: "突出创新点与可行性", detailEn: "Highlight novelty and feasibility", prompt: "润色项目摘要，突出创新点、可行性和预期成果。", promptEn: "Polish this project abstract to highlight novelty, feasibility, and outcomes.", icon: "write" },
    ],
    writing: [
        { id: "email", title: "把要点写成一封清晰邮件", titleEn: "Turn notes into a clear email", detail: "语气、结构、行动请求", detailEn: "Tone, structure, and call to action", prompt: "把这些要点写成一封清晰、礼貌并带有行动请求的邮件。", promptEn: "Turn these notes into a clear, polite email with a call to action.", icon: "mail" },
        { id: "brief", title: "整理一页汇报提纲", titleEn: "Draft a one-page briefing", detail: "背景、结论、建议", detailEn: "Context, conclusions, recommendations", prompt: "整理一页汇报提纲，包含背景、结论和建议。", promptEn: "Draft a one-page briefing with context, conclusions, and recommendations.", icon: "write" },
    ],
    knowledge: [
        { id: "faq", title: "把资料整理成知识库问答", titleEn: "Turn materials into a knowledge FAQ", detail: "概念、步骤、常见问题", detailEn: "Concepts, steps, FAQs", prompt: "把这些资料整理成知识库问答，覆盖概念、步骤和常见问题。", promptEn: "Turn these materials into a knowledge FAQ covering concepts, steps, and FAQs.", icon: "qa" },
        { id: "checklist", title: "生成一份可执行检查清单", titleEn: "Generate an actionable checklist", detail: "按阶段拆分并标注负责人", detailEn: "Stages with owners", prompt: "生成一份可执行检查清单，按阶段拆分并标注负责人。", promptEn: "Generate an actionable checklist split by stage with owners.", icon: "checklist" },
    ],
    workflow: [
        { id: "workflow", title: "把重复工作做成自动化流程", titleEn: "Turn repetitive work into a workflow", detail: "触发器、步骤、异常处理", detailEn: "Triggers, steps, exception handling", prompt: "把这项重复工作设计成自动化流程，包含触发器、步骤和异常处理。", promptEn: "Design an automation workflow with triggers, steps, and exception handling.", icon: "workflow" },
        { id: "schedule", title: "安排一组周期性任务", titleEn: "Schedule recurring tasks", detail: "频率、提醒、交付物", detailEn: "Frequency, reminders, deliverables", prompt: "安排一组周期性任务，明确频率、提醒和交付物。", promptEn: "Schedule recurring tasks with frequency, reminders, and deliverables.", icon: "schedule" },
    ],
    data: [
        { id: "table", title: "把数据整理成可读表格", titleEn: "Turn data into a readable table", detail: "字段、口径、异常、结论", detailEn: "Fields, definitions, outliers, findings", prompt: "把这些数据整理成可读表格，统一字段口径并标出异常和结论。", promptEn: "Turn this data into a readable table with consistent fields, outliers, and findings.", icon: "chart" },
        { id: "dashboard", title: "设计一页管理看板", titleEn: "Design a one-page management dashboard", detail: "核心指标、趋势、预警", detailEn: "KPIs, trends, alerts", prompt: "设计一页管理看板，突出核心指标、趋势和预警。", promptEn: "Design a one-page management dashboard with KPIs, trends, and alerts.", icon: "monitor" },
    ],
};

/** Profile-driven task cards (stage four). The backend returns the cards it
 * wants first; the fixed table above stays as the third layer. */
export type ProfileTaskSuggestionCard = {
    id?: string;
    kind?: string;
    class?: string;
    category?: string;
    title?: string;
    detail?: string;
    prompt?: string;
    project_path?: string;
    project_name?: string;
    source?: string;
};

export type ProfileTaskSuggestionsPayload = {
    suggestions?: ProfileTaskSuggestionCard[];
    categories?: string[];
    excluded?: string[];
    blocked?: string[];
    /** Per-category keywords the profile matched (`"grant": ["科研申报"]`).
     * The fixed entries live here, so the matching happens where the copy
     * is — the backend only says which keyword it hit. */
    highlights?: Record<string, string[]>;
    source?: string;
    mode?: string;
};

/** A fixed-table card is hidden when the profile says the user never wants
 * that again (a taboo). The keyword matches the card text, or the taboo
 * wording covers the card title ("no competitor analysis" hides that card). */
export function welcomeSuggestionBlocked(
    suggestion: { title?: string; detail?: string; prompt?: string },
    blocked: string[],
): boolean {
    if (!blocked.length) return false;
    const title = (suggestion.title || "").trim().toLowerCase();
    const haystack = `${suggestion.title || ""} ${suggestion.detail || ""} ${suggestion.prompt || ""}`.toLowerCase();
    return blocked.some((raw) => {
        const keyword = (raw || "").trim().toLowerCase();
        if (!keyword) return false;
        if (haystack.includes(keyword)) return true;
        return !!title && keyword.includes(title);
    });
}

/** The fixed-table entries the profile hit, first.
 *
 * The backend sends the keywords it matched per category; the entries live
 * here, so the matching happens where the copy is. An entry is promoted
 * when its own title/detail/prompt contains one of those keywords — a
 * longer hit is a stronger hit. Nothing is dropped: the rest keep their
 * order (the fixed table is the third layer, all 18 entries stay).
 */
export function orderWelcomeTaskSuggestions<T extends { title: string; detail: string; prompt: string }>(
    suggestions: readonly T[],
    highlights: readonly string[] | undefined,
): T[] {
    const keys = (highlights || [])
        .map((raw) => (raw || "").trim().toLowerCase())
        .filter((key) => key.length > 0);
    if (!keys.length) return [...suggestions];
    const rank = (item: T): number => {
        const haystack = `${item.title || ""} ${item.detail || ""} ${item.prompt || ""}`.toLowerCase();
        let best = -1;
        for (const key of keys) {
            if (!haystack.includes(key)) continue;
            best = best < 0 ? key.length : Math.max(best, key.length);
        }
        return best;
    };
    return suggestions
        .map((item, index) => ({ item, index, rank: rank(item) }))
        .sort((a, b) => (b.rank - a.rank) || (a.index - b.index))
        .map((entry) => entry.item);
}

/** Which category the welcome page should show.
 *
 * The profile's order wins until the user picks a tab themselves: a
 * welcome page that still opens on the default tab shows the fixed table
 * and hides everything the profile drove behind one click. A pinned tab
 * is the user's own choice and is never overridden.
 *
 * `withCards` is the categories that actually carry a profile-driven card.
 * The rail order scores **every** profile value, a card belongs to the
 * category its own value matched, and only the first three cards ship -- so
 * the profile's first category and the category the cards live in can be
 * different ones. Opening on a category with no card shows the fixed table
 * and none of the profile layer, which is exactly what this function exists
 * to prevent.
 */
export function welcomeSelectedCategory(
    current: ReferenceTaskCategory,
    visible: readonly ReferenceTaskCategory[],
    pinned: boolean,
    withCards: readonly ReferenceTaskCategory[] = [],
): ReferenceTaskCategory {
    if (!visible.length) return current;
    // The first visible category that carries a card; the profile's first
    // category when there is no card anywhere.
    const preferred = visible.find((id) => withCards.includes(id)) ?? visible[0];
    if (!visible.includes(current)) return preferred;
    if (pinned) return current;
    return preferred;
}

/** The category order the profile asked for, with the rest after it.
 * Excluded categories never show: the profile said that whole kind of task
 * is off the table. */
export function orderWelcomeCategories(
    defaultOrder: readonly ReferenceTaskCategory[],
    wanted: readonly string[] | undefined,
    excluded: readonly string[] | undefined,
): ReferenceTaskCategory[] {
    const known = new Set<string>(defaultOrder);
    const excludedSet = new Set(excluded || []);
    const preferred = (wanted || []).filter((id): id is ReferenceTaskCategory => known.has(id));
    const rest = defaultOrder.filter((id) => !preferred.includes(id));
    return [...preferred, ...rest].filter((id) => !excludedSet.has(id));
}
