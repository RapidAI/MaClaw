// 布宝的用户画像与开局建议（前端这一侧）。
//
// 程序刚打开时，后端读一遍用户手头的项目（名字、标签、产出、活跃度），
// 做一张「画像 + 几件可做的事」的卡，推给工作台。这里是那张卡的形状。
//
// 后端给的是 snake_case，这里读成驼峰：卡、聊天存档和测试都用同一份。

/** 画像里的一个项目。 */
export interface BubaoProfileProject {
    /** 用户叫它的名字。 */
    name: string;
    /** 项目目录：建议落地的干活目录。 */
    path: string;
    /** 活儿类型（coding_dev、product_design ...）。 */
    kind?: string;
    /** 项目自己的标签。 */
    tags?: string[];
    /** 已经产出的文件。 */
    artifacts?: string[];
    /** 最近一次动它是什么时候（RFC3339）。 */
    last_activity?: string;
    /** 记了多少条。 */
    entry_count?: number;
    /** 有没有产出。 */
    has_output?: boolean;
    /** 冷了没有。 */
    stale?: boolean;
}

/** 布宝提出的一件可做的事。 */
export interface BubaoProfileSuggestion {
    /** 做什么，一句话。 */
    title: string;
    /** 为什么是现在：依据画像里的哪一条。 */
    why: string;
    /** 用户点下之后布宝发给任务的那句原话。 */
    prompt: string;
    /** 这件事在哪个项目里做。 */
    project_path?: string;
    /** 那个项目的名字。 */
    project_name?: string;
    /** 任务的活儿类型。 */
    mode?: string;
}

/** 用户画像。 */
export interface BubaoProfile {
    project_count?: number;
    projects?: BubaoProfileProject[];
    /** 主线：多数项目是哪一类。 */
    focus?: string;
    /** 反复出现的主题。 */
    threads?: string[];
    /** 冷掉的项目。 */
    stalled?: string[];
    /** 工作习惯：这些项目显示出来的模式（同一类活反复出现、开工比收尾多…）。 */
    habits?: string[];
    /** 办事倾向：从习惯推断出的下一步方向。 */
    tendency?: string;
    /** 事实清单：建议从这里长出来。 */
    facts?: string[];
}

/** 整张卡：画像 + 几件可做的事。 */
export interface BubaoProfileBriefing {
    /** 这张卡的身份：同一天、同一批项目就是同一张卡。 */
    key: string;
    /** 这张卡的文案版本：后端换了说法，这张卡就重做一遍。 */
    text_version?: string;
    /** 这张卡是哪一天的：一天只留一张卡，重做的那张原地换掉。 */
    day?: string;
    /** 布宝自己那句开场。 */
    greeting: string;
    /** 建议是谁写的：model 还是 rules。 */
    source?: string;
    /** 什么时候做的（RFC3339）。 */
    generated_at?: string;
    /** 画像。 */
    profile: BubaoProfile;
    /** 值得做的事。 */
    suggestions: BubaoProfileSuggestion[];
    /** 用户接下了哪一条（标题）。 */
    picked?: string;
    /** 用户跳过了这张卡。 */
    skipped?: boolean;
}

/** 后端给的线形（snake_case，事件与绑定都是它）。 */
interface BubaoProfileBriefingWire {
    key?: string;
    Key?: string;
    text_version?: string;
    TextVersion?: string;
    day?: string;
    Day?: string;
    greeting?: string;
    Greeting?: string;
    source?: string;
    Source?: string;
    generated_at?: string;
    GeneratedAt?: string;
    profile?: unknown;
    Profile?: unknown;
    suggestions?: unknown;
    Suggestions?: unknown;
    picked?: string;
    Picked?: string;
    skipped?: boolean;
    Skipped?: boolean;
}

function wireString(source: Record<string, unknown>, ...keys: string[]): string {
    for (const key of keys) {
        const value = source[key];
        if (typeof value === "string" && value.trim()) return value.trim();
    }
    return "";
}

function wireList(source: Record<string, unknown>, ...keys: string[]): string[] {
    for (const key of keys) {
        const value = source[key];
        if (Array.isArray(value)) {
            return value
                .map((item) => (typeof item === "string" ? item.trim() : ""))
                .filter((item) => item !== "");
        }
    }
    return [];
}

function normalizeWireObject(value: unknown): Record<string, unknown> {
    if (!value || typeof value !== "object") return {};
    return value as Record<string, unknown>;
}

/** 画像里的项目。 */
function normalizeProfileProjects(raw: unknown): BubaoProfileProject[] {
    if (!Array.isArray(raw)) return [];
    const out: BubaoProfileProject[] = [];
    for (const item of raw) {
        const source = normalizeWireObject(item);
        const name = wireString(source, "name", "Name");
        const path = wireString(source, "path", "Path");
        if (!name && !path) continue;
        const artifacts = wireList(source, "artifacts", "Artifacts");
        out.push({
            name,
            path,
            kind: wireString(source, "kind", "Kind") || undefined,
            tags: wireList(source, "tags", "Tags"),
            artifacts,
            last_activity: wireString(source, "last_activity", "LastActivity") || undefined,
            entry_count: Number.isFinite(Number(source.entry_count ?? source.EntryCount))
                ? Number(source.entry_count ?? source.EntryCount)
                : undefined,
            has_output: source.has_output === true || source.HasOutput === true,
            stale: source.stale === true || source.Stale === true,
        });
    }
    return out;
}

/** 一件可做的事。 */
function normalizeProfileSuggestions(raw: unknown): BubaoProfileSuggestion[] {
    if (!Array.isArray(raw)) return [];
    const out: BubaoProfileSuggestion[] = [];
    for (const item of raw) {
        const source = normalizeWireObject(item);
        const title = wireString(source, "title", "Title");
        const prompt = wireString(source, "prompt", "Prompt");
        if (!title || !prompt) continue;
        out.push({
            title,
            why: wireString(source, "why", "Why"),
            prompt,
            project_path: wireString(source, "project_path", "ProjectPath") || undefined,
            project_name: wireString(source, "project_name", "ProjectName") || undefined,
            mode: wireString(source, "mode", "Mode") || undefined,
        });
    }
    return out;
}

/**
 * 把后端那张卡读成前端用的样子。
 *
 * 读不懂就是没有：这张卡是布宝主动说的话，宁可不出，也不出一张半张的卡。
 */
export function normalizeBubaoProfileBriefing(raw: unknown): BubaoProfileBriefing | null {
    const source = normalizeWireObject(raw);
    const key = wireString(source, "key", "Key");
    if (!key) return null;
    const suggestions = normalizeProfileSuggestions(source.suggestions ?? source.Suggestions);
    if (suggestions.length === 0) return null;
    const profileSource = normalizeWireObject(source.profile ?? source.Profile);
    const projects = normalizeProfileProjects(profileSource.projects ?? profileSource.Projects);
    return {
        key,
        text_version: wireString(source, "text_version", "TextVersion") || undefined,
        day: wireString(source, "day", "Day") || undefined,
        greeting: wireString(source, "greeting", "Greeting"),
        source: wireString(source, "source", "Source") || undefined,
        generated_at: wireString(source, "generated_at", "GeneratedAt") || undefined,
        profile: {
            project_count: Number(profileSource.project_count ?? profileSource.ProjectCount ?? projects.length) || projects.length,
            projects,
            focus: wireString(profileSource, "focus", "Focus") || undefined,
            threads: wireList(profileSource, "threads", "Threads"),
            stalled: wireList(profileSource, "stalled", "Stalled"),
            habits: wireList(profileSource, "habits", "Habits"),
            tendency: wireString(profileSource, "tendency", "Tendency") || undefined,
            facts: wireList(profileSource, "facts", "Facts"),
        },
        suggestions,
        picked: wireString(source, "picked", "Picked") || undefined,
        skipped: source.skipped === true || source.Skipped === true,
    };
}

/**
 * 画像的一句话摘要：卡上要让用户看见建议是从哪儿来的。
 *
 * 「12 个项目 · 多数是自己手动发起的小活儿」
 *
 * 摘要只说主线：习惯那栏已经把「反复做哪一类活」摆开了，摘要再说一遍
 * 就是同一句话说两遍。
 */
export function bubaoProfileSummary(briefing: BubaoProfileBriefing): string {
    const profile = briefing.profile || {};
    const parts: string[] = [];
    const count = Number(profile.project_count || profile.projects?.length || 0);
    if (count > 0) parts.push(`${count} 个项目`);
    if (profile.focus) parts.push(`多数是${profile.focus}`);
    return parts.join(" · ");
}

/**
 * 卡片的文案版本：数字越大越新，认不出的当最旧。
 *
 * 后端换了说法就会重做这张卡（版本号跟着变）。前端靠它认出来：这一张
 * 是新做的那张，不是早上摆过的那张 —— 该原地换掉，不该再摆一张。
 */
export function bubaoProfileTextVersionRank(briefing?: BubaoProfileBriefing | null): number {
    const raw = (briefing?.text_version || "").trim();
    if (!raw) return 0;
    const match = /(\d+)\s*$/.exec(raw);
    if (!match) return 1;
    const value = Number(match[1]);
    return Number.isFinite(value) ? value : 1;
}

/**
 * 这张卡是哪一天的。
 *
 * 后端把日期写进了 key（profile-2026-12-10-…），老卡没有 day 字段也从
 * key 里读 —— 一天只留一张卡，前端靠它把重做的那张原地换掉。
 */
export function bubaoProfileBriefingDay(briefing?: BubaoProfileBriefing | null): string {
    const explicit = (briefing?.day || "").trim();
    if (explicit) return explicit;
    const match = /^profile-(\d{4}-\d{2}-\d{2})-/.exec((briefing?.key || "").trim());
    return match ? match[1] : "";
}

/** 画像里的工作习惯（卡片上逐条列出来用）。 */
export function bubaoProfileHabits(briefing: BubaoProfileBriefing): string[] {
    return (briefing.profile?.habits || []).filter((habit) => habit.trim() !== "");
}

/** 画像里的项目名字（卡片上列出来用）。 */
export function bubaoProfileProjectNames(briefing: BubaoProfileBriefing): string[] {
    const projects = briefing.profile?.projects || [];
    return projects.map((project) => project.name).filter((name) => name !== "");
}

/** 这张卡是不是已经用过了：接下了哪一条，或者跳过了。 */
export function bubaoProfileBriefingIsSpent(briefing: BubaoProfileBriefing): boolean {
    return !!briefing.picked || !!briefing.skipped;
}
