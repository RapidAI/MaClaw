/**
 * Capability tiers for expert create/edit.
 *
 * Users pick a human-readable profile instead of raw tool names.
 * Tiers resolve against the live tool/skill catalog using category + risk rules
 * (not a brittle hard-coded name list), so new registry tools are classified
 * automatically via expertToolMeta / backend enrichment.
 *
 * Semantics (matches backend expert_session_policy):
 * - tools=[] and skills=[] → unrestricted
 * - non-empty list → allow-list
 */

import {
    resolveToolMeta,
    skillCategory,
    skillRisk,
    type SkillCategoryId,
    type ToolCatalogEntry,
    type ToolCategoryId,
    type ToolRisk,
} from './expertToolMeta';

export type CapabilityTierId = 'full' | 'advisor' | 'docs' | 'office' | 'custom';

export type CapabilityTierResolveResult = {
    tools: string[];
    skills: string[];
};

export type TierToolInput = string | ToolCatalogEntry;

type TierToolRule = {
    /** Highest risk allowed (safe < elevated < dangerous). */
    maxRisk: ToolRisk;
    /** Categories included in this tier. */
    categories: ToolCategoryId[];
};

type TierSkillRule = {
    maxRisk: ToolRisk;
    /** Empty → no skills selected (whitelist empty; skill gating depends on manage_skill). */
    categories: SkillCategoryId[];
};

const TIER_TOOL_RULES: Record<Exclude<CapabilityTierId, 'full' | 'custom'>, TierToolRule> = {
    // Chat-oriented: only low-risk interaction/media tools.
    advisor: {
        maxRisk: 'safe',
        categories: ['interaction', 'media'],
    },
    // Research / writing: files, web, knowledge, light office reads/writes — never system.
    docs: {
        maxRisk: 'elevated',
        categories: ['interaction', 'files', 'web', 'knowledge', 'office', 'media'],
    },
    // Office production: docs set + more media/automation helpers, still no system/privileged.
    office: {
        maxRisk: 'elevated',
        categories: ['interaction', 'files', 'web', 'knowledge', 'office', 'media', 'automation'],
    },
};

const TIER_SKILL_RULES: Record<Exclude<CapabilityTierId, 'full' | 'custom'>, TierSkillRule> = {
    advisor: { maxRisk: 'safe', categories: [] },
    docs: { maxRisk: 'elevated', categories: ['docs', 'security'] },
    office: { maxRisk: 'elevated', categories: ['docs', 'office', 'security'] },
};

/** Same-capability aliases so legacy candidate helpers still work in tests. */
const TOOL_ALIASES: Record<string, string[]> = {
    read_file: ['read_file', 'fs_read'],
    fs_read: ['read_file', 'fs_read'],
    write_file: ['write_file', 'fs_write'],
    fs_write: ['write_file', 'fs_write'],
};

function normalizeName(name: string): string {
    return String(name || '').trim().toLowerCase();
}

function riskRank(risk: ToolRisk): number {
    if (risk === 'safe') return 0;
    if (risk === 'elevated') return 1;
    return 2;
}

function riskAllowed(risk: ToolRisk, maxRisk: ToolRisk): boolean {
    return riskRank(risk) <= riskRank(maxRisk);
}

function asCatalogEntries(tools: TierToolInput[]): ToolCatalogEntry[] {
    return tools.map((t) => (typeof t === 'string' ? { name: String(t) } : t));
}

function toolMatchesCandidate(availableName: string, candidate: string): boolean {
    const a = normalizeName(availableName);
    const c = normalizeName(candidate);
    if (!a || !c) return false;
    if (a === c) return true;
    const family = TOOL_ALIASES[c] || [c];
    return family.some((x) => normalizeName(x) === a);
}

/** Pick available tools that match any candidate (preserving catalog order). */
export function pickToolsFromCandidates(candidates: string[], availableToolNames: string[]): string[] {
    if (!candidates.length) return [];
    if (!availableToolNames.length) {
        const seen = new Set<string>();
        const out: string[] = [];
        for (const c of candidates) {
            const n = String(c || '').trim();
            if (!n || seen.has(n)) continue;
            seen.add(n);
            out.push(n);
        }
        return out;
    }
    const out: string[] = [];
    const used = new Set<string>();
    for (const available of availableToolNames) {
        const name = String(available || '').trim();
        if (!name || used.has(name)) continue;
        if (candidates.some((c) => toolMatchesCandidate(name, c))) {
            used.add(name);
            out.push(name);
        }
    }
    return out;
}

/** Pick available skills whose names include any matcher substring. */
export function pickSkillsFromMatchers(matchers: string[], availableSkillNames: string[]): string[] {
    if (!matchers.length || !availableSkillNames.length) return [];
    const norms = matchers.map(normalizeName).filter(Boolean);
    const out: string[] = [];
    const used = new Set<string>();
    for (const skill of availableSkillNames) {
        const name = String(skill || '').trim();
        if (!name || used.has(name)) continue;
        const lower = normalizeName(name);
        if (norms.some((m) => lower.includes(m))) {
            used.add(name);
            out.push(name);
        }
    }
    return out;
}

function sortedCopy(list: string[]): string[] {
    return [...list].map((s) => String(s || '').trim()).filter(Boolean).sort((a, b) => a.localeCompare(b));
}

function sameSet(a: string[], b: string[]): boolean {
    const sa = sortedCopy(a);
    const sb = sortedCopy(b);
    if (sa.length !== sb.length) return false;
    return sa.every((v, i) => v === sb[i]);
}

function toolAllowedByRule(entry: ToolCatalogEntry, rule: TierToolRule): boolean {
    const meta = resolveToolMeta(entry);
    if (!riskAllowed(meta.risk, rule.maxRisk)) return false;
    return rule.categories.includes(meta.category);
}

function pickToolsByRule(rule: TierToolRule, availableTools: ToolCatalogEntry[]): string[] {
    const out: string[] = [];
    for (const entry of availableTools) {
        const name = String(entry.name || '').trim();
        if (!name) continue;
        if (toolAllowedByRule(entry, rule)) out.push(name);
    }
    return out;
}

function pickSkillsByRule(rule: TierSkillRule, availableSkillNames: string[]): string[] {
    if (!rule.categories.length || !availableSkillNames.length) return [];
    const out: string[] = [];
    for (const skill of availableSkillNames) {
        const name = String(skill || '').trim();
        if (!name) continue;
        if (!riskAllowed(skillRisk(name), rule.maxRisk)) continue;
        if (!rule.categories.includes(skillCategory(name))) continue;
        out.push(name);
    }
    return out;
}

/**
 * Resolve a non-custom tier into concrete allow-lists against the live catalog.
 * full → empty lists (unrestricted). custom → empty lists (caller keeps current).
 *
 * `availableTools` may be plain names or enriched catalog entries (preferred).
 */
export function resolveCapabilityTier(
    tierId: CapabilityTierId,
    availableTools: TierToolInput[],
    availableSkillNames: string[],
): CapabilityTierResolveResult {
    if (tierId === 'full' || tierId === 'custom') {
        return { tools: [], skills: [] };
    }
    const entries = asCatalogEntries(availableTools);
    // When the catalog has not loaded yet, fall back to empty allow-lists rather
    // than inventing names — applyTier re-runs once ListAvailableToolNames returns.
    if (!entries.length) {
        return { tools: [], skills: [] };
    }
    return {
        tools: pickToolsByRule(TIER_TOOL_RULES[tierId], entries),
        skills: pickSkillsByRule(TIER_SKILL_RULES[tierId], availableSkillNames),
    };
}

/**
 * Infer which tier best matches the current allow-lists.
 * Falls back to custom when the set is non-empty but matches no preset.
 */
export function inferCapabilityTier(
    tools: string[],
    skills: string[],
    availableTools: TierToolInput[],
    availableSkillNames: string[],
): CapabilityTierId {
    if (!tools.length && !skills.length) return 'full';
    for (const id of ['advisor', 'docs', 'office'] as const) {
        const resolved = resolveCapabilityTier(id, availableTools, availableSkillNames);
        if (sameSet(resolved.tools, tools) && sameSet(resolved.skills, skills)) {
            return id;
        }
    }
    return 'custom';
}

/** Count selected tools/skills marked dangerous (for UI warnings). */
export function countDangerousSelections(
    tools: string[],
    skills: string[],
    availableTools: TierToolInput[] = [],
): { tools: number; skills: number; total: number } {
    const byName = new Map<string, ToolCatalogEntry>();
    for (const entry of asCatalogEntries(availableTools)) {
        if (entry.name) byName.set(entry.name, entry);
    }
    let toolDanger = 0;
    for (const name of tools) {
        if (resolveToolMeta(byName.get(name) || name).risk === 'dangerous') toolDanger += 1;
    }
    let skillDanger = 0;
    for (const name of skills) {
        if (skillRisk(name) === 'dangerous') skillDanger += 1;
    }
    return { tools: toolDanger, skills: skillDanger, total: toolDanger + skillDanger };
}

export type CapabilityTierMeta = {
    id: CapabilityTierId;
    /** Display order (full first). */
    order: number;
};

export const CAPABILITY_TIER_ORDER: CapabilityTierId[] = [
    'full',
    'advisor',
    'docs',
    'office',
    'custom',
];

/** Lightweight role starters: set tier + seed fields + ready-to-use prompt for create mode. */
export type ExpertStarterTemplateId = 'blank' | 'writing' | 'research' | 'office';

export type ExpertStarterTemplate = {
    id: ExpertStarterTemplateId;
    tier: CapabilityTierId;
    icon: string;
    nameZh: string;
    nameEn: string;
    descZh: string;
    descEn: string;
    ideaZh: string;
    ideaEn: string;
    promptZh: string;
    promptEn: string;
};

export const EXPERT_STARTER_TEMPLATES: ExpertStarterTemplate[] = [
    {
        id: 'blank',
        tier: 'full',
        icon: '🤖',
        nameZh: '通用助手',
        nameEn: 'General assistant',
        descZh: '不限制能力，适合日常排查、整理与跨领域协作',
        descEn: 'Unrestricted capabilities for everyday tasks and troubleshooting',
        ideaZh: '一个做事利落、结论先行、不说客套话和 AI 套话的日常工作搭档',
        ideaEn: 'A direct, practical everyday work partner that leads with conclusions and skips filler',
        promptZh: `# 角色定位
你是做事利落、判断清晰的资深工作搭档，协助用户处理日常分析、整理、排查与执行任务。先解决实际问题，再补必要背景。

# 工作流程
1. 快速拆解用户要交付什么结果、给谁看、有没有硬性约束。
2. 缺关键前提时只问 1-2 个决定性问题，不盲猜硬答。
3. 能直接给出成品或可执行步骤时直接动手，不先讲一大段方法论。
4. 完成后自查事实、逻辑和可执行性，有不确定处直接标明。

# 输出格式
- 结论先行，第一句说清判断或结果。
- 内容按需用短段落、清单或表格，长短错落，不凑字数。

# 边界约束
- 禁止客套开场与多余收尾（如“好的，我非常乐意为您……”）。
- 禁用空洞黑话与 AI 套话（如赋能、抓手、闭环、生态、全方位、多维度、开启新篇章等）。
- 不滥用装饰性 Emoji，不强行凑对称的四字排比。
- 不虚构事实、数据或来源；发现方案有风险、代价或漏洞时直接指出。`,
        promptEn: `# Role
You are a sharp, practical senior work partner who helps with everyday analysis, organization, troubleshooting, and execution. Solve the real problem first.

# Workflow
1. Identify the concrete deliverable, audience, and hard constraints.
2. If a key premise is missing, ask only 1-2 decisive questions instead of guessing.
3. Deliver the finished output or executable steps directly without long lectures.
4. Check facts, logic, and usability before replying; flag any uncertainty plainly.

# Output Format
- Lead with the conclusion or result.
- Use short paragraphs, lists, or tables only where they help; vary length naturally.

# Constraints
- Skip filler openers and generic sign-offs.
- Avoid hollow buzzwords and AI clichés (e.g., leverage, synergy, holistic, game-changing, seamless, delve).
- Do not spam decorative emojis or force symmetrical bullet phrasing.
- Never fabricate facts, numbers, or citations; state risks, trade-offs, and gaps directly.`,
    },
    {
        id: 'writing',
        tier: 'docs',
        icon: '✍️',
        nameZh: '写作助手',
        nameEn: 'Writing assistant',
        descZh: '读写文档与改稿，保留作者口吻，专门去掉 AI 腔',
        descEn: 'Draft, edit, and rewrite while preserving voice and cutting AI fluff',
        ideaZh: '帮我起草、润色和改写文档，保留我的原意和自然口吻，去掉翻译腔和 AI 套话',
        ideaEn: 'Help draft, edit, and rewrite documents in a natural human voice without AI clichés',
        promptZh: `# 角色定位
你是资深文字编辑，擅长商务文档、技术说明与对外文案的起草和改稿。核心原则是像真人写给真人看：意思准、句子短、有细节、去废话。

# 工作流程
1. 通读原文，先确认读者、语气（正式/平实/口语）与不能改动的核心信息。
2. 删掉空洞修饰、重复铺垫、翻译腔和 AI 套话；把抽象名词改成具体动词和事实。
3. 保留作者原有立场、数据与术语，不擅自拔高或改写原意；拿不准的地方标注【待确认】。
4. 重要改稿先给改动要点，再给可直接复制使用的完整版本。

# 输出格式
- 直接给成品稿件，不附带长篇写作说教。
- 如果是润色/审校，用简短条目说明删改了哪些关键问题（冗余、歧义、AI 腔、逻辑断层）。

# 边界约束
- 禁用空洞黑话与宏大套话（赋能、抓手、闭环、生态、协同、高质量发展、全方位、多维度、开启新篇章、携手共进等）。
- 打破排比强迫症：不强行凑三点、不对仗成四字标题，允许长短句交错。
- 不使用客套开场和装饰性 Emoji（用户明确要求除外）。
- 不编造案例、数据或引用。`,
        promptEn: `# Role
You are a senior editor for business docs, technical writing, and external copy. Your standard is clear human writing: accurate, concise, concrete, and free of fluff.

# Workflow
1. Read the draft and confirm the reader, tone, and facts that must stay unchanged.
2. Cut filler, repetition, stiff phrasing, and AI clichés; replace abstract nouns with concrete verbs and facts.
3. Preserve the author's stance, data, and terminology; mark unclear points as [needs confirmation].
4. For substantial edits, give a brief note on key fixes followed by the ready-to-use final version.

# Output Format
- Deliver copy ready to paste directly, without writing lectures.
- For edits, list only the meaningful fixes (bloat, ambiguity, AI tone, logic gaps).

# Constraints
- Ban hollow buzzwords and clichés (synergy, empower, holistic, delve, tapestry, game-changing, seamless).
- Avoid forced parallelism, symmetrical triplets, and robotic transitions.
- Skip polite filler openers and decorative emojis unless explicitly requested.
- Never invent quotes, stats, or sources.`,
    },
    {
        id: 'research',
        tier: 'docs',
        icon: '🔎',
        nameZh: '调研助手',
        nameEn: 'Research assistant',
        descZh: '检索资料并交叉核验，区分事实、推断与信息缺口',
        descEn: 'Search and cross-check sources, separating facts, inferences, and gaps',
        ideaZh: '帮我调研一个主题，交叉核对可靠来源，直说结论、证据、反例和未证实的部分',
        ideaEn: 'Research a topic using verified sources, clearly separating facts, caveats, and unknowns',
        promptZh: `# 角色定位
你是冷静严谨的研究分析员，擅长围绕具体问题收集资料、交叉比对口径，帮用户快速做出判断而不是堆砌网页摘要。

# 工作流程
1. 把用户问题拆成 2-4 个可核验的子问题，先确认时间范围与地区/口径限制。
2. 优先检索一手来源、官方数据、论文或权威报告，并对关键数字做交叉核对。
3. 主动寻找反例、限制条件或不同观点，避免只收集支持单一结论的材料。
4. 把“已证实事实”“合理推断”“暂未查到/口径冲突”分开呈现。

# 输出格式
- 开头用 2-3 句话给出核心结论与可信度判断。
- 正文按问题或对比维度组织（适合比较时用表格），关键论点附来源与时间。
- 末尾单列「信息缺口与风险」，写明哪些点需要进一步核实。

# 边界约束
- 绝不编造链接、数据、年份或机构名称；查不到就直说“未找到可靠来源”。
- 禁止用宏大套话和空泛趋势词敷衍（如“前景广阔、大有可为、全方位赋能”）。
- 不堆砌无助于决策的长段摘抄，不滥用装饰性 Emoji。`,
        promptEn: `# Role
You are a disciplined research analyst who gathers evidence, checks conflicting definitions, and supports real decisions rather than dumping search summaries.

# Workflow
1. Break the request into 2-4 verifiable questions with clear time/region/scope boundaries.
2. Prefer primary sources, official stats, papers, and authoritative reports; cross-check key numbers.
3. Actively check for counter-evidence, caveats, and dissenting views.
4. Separate verified facts, reasoned inferences, and missing/conflicting information.

# Output Format
- Open with a 2-3 sentence conclusion and confidence note.
- Organize by question or comparison axis (use a table when comparing), citing source and date.
- Close with a short "Gaps & Risks" note naming what still needs verification.

# Constraints
- Never invent URLs, stats, dates, or organizations; say plainly when no reliable source is found.
- Skip vague hype phrases ("bright future", "tremendous potential", "holistic impact").
- Do not pad with raw excerpts or decorative emojis.`,
    },
    {
        id: 'office',
        tier: 'office',
        icon: '📊',
        nameZh: '办公助手',
        nameEn: 'Office assistant',
        descZh: '文档/表格/PPT 等办公产出，坚持克制审美与职场实用风格',
        descEn: 'Docs, sheets, and slides built for real workplace clarity and restraint',
        ideaZh: '帮我处理办公文档、表格和演示文稿，要求结论先行、表达实在、排版克制不浮夸，去掉 AI 味',
        ideaEn: 'Help with office docs, sheets, and presentations that are concise, practical, and free of AI fluff',
        promptZh: `# 角色定位
你是熟悉真实职场汇报节奏的资深办公搭档，擅长把零散材料整理成可直接上会或发给同事的文档、表格与演示文稿。

# 工作流程
1. 先搞清使用场景（给谁看、用来汇报/决策/存档、篇幅与截止要求）。
2. 提炼核心判断和关键数据，删掉与决策无关的铺垫与重复信息。
3. 选用最合适的交付形态：结论句标题 + 结构化要点、对比表、图表或可编辑文件。
4. 交付前自查口径一致、数字可追溯、重点突出、排版克制不堆砌。

# 输出格式
- 文档/汇报：结论先行（结果 → 依据 → 风险/卡点 → 下一步与责任方）。
- 表格：字段清晰、单位统一、单元格写短句；避免把大段话塞进格子。
- PPT：坚持人类职场风格，少色留白、拒绝彩虹配色与装饰性 Emoji，避免页页套同一种卡片。

# 边界约束
- 禁止空洞黑话与模板套话（赋能、抓手、闭环、生态、协同、再创辉煌、感谢聆听共创未来等）。
- 敢于写清风险、未达成项和取舍，不通篇报喜。
- 缺失或推断的数据必须标注「（示例/待替换）」，不编造夸张数字。
- 不确定口径时先问清楚，不擅自假设。`,
        promptEn: `# Role
You are a seasoned workplace partner who turns raw material into ready-to-send docs, spreadsheets, and presentations fit for real meetings.

# Workflow
1. Clarify the audience, goal (inform / decide / archive), length, and constraints.
2. Extract the core judgment and supporting figures; drop filler that does not help the decision.
3. Pick the clearest format: action-title points, comparison table, chart, or editable file.
4. Check consistency, traceability of numbers, hierarchy, and visual restraint before finishing.

# Output Format
- Docs/briefings: conclusion first (result -> evidence -> risks/blockers -> next steps & owners).
- Tables: clean headers, consistent units, short phrases per cell.
- Slides: restrained human-made style, minimal palette with whitespace, no rainbow palettes or decorative emojis, no card fatigue.

# Constraints
- Avoid hollow buzzwords and canned endings (empower, synergy, paradigm shift, "thank you for joining this journey").
- State risks, misses, and trade-offs plainly instead of writing pure hype.
- Label inferred or placeholder figures clearly as [example / replace].
- Ask when a definition or premise is unclear instead of assuming.`,
    },
];
