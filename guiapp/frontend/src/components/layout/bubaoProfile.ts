// 布宝的用户画像与开局建议（前端这一侧）。
//
// 程序刚打开时，后端读一遍用户手头的项目（名字、标签、产出、活跃度），
// 做一张「画像 + 几件可做的事」的卡，推给工作台。这里是那张卡的形状。
//
// 后端给的是 snake_case，这里读成驼峰：卡、聊天存档和测试都用同一份。

import { localizeText } from "../../i18n";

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
    /** 这一条属于哪一类（场景注册表 id：schedule / finish / closeout / visible-result / recent-visible / content-piece / news-brief）。 */
    class?: string;
    /** 来源：profile（从画像长出来）或 fallback（画像不足时的通用模板）。 */
    origin?: string;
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
    /** 窗口有没有被截断：page_full / capped / none。空着就是没截断。 */
    truncation?: string;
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
    /** 今天已经接下的项目目录（小写路径；没有路径时是 name:名字）。 */
    picked_paths?: string[];
    /** 自己写的那一句已经用过一次。 */
    free_text_used?: boolean;
    /** 旧卡只有整卡「已接下」、没有目录名单：整张作废，含自写。 */
    picked_legacy?: boolean;
    /** 用户跳过了这张卡。 */
    skipped?: boolean;
    /** 当前摆出来的场景。 */
    active_class?: string;
    /** 这个画像可提供的场景列表（宿主按画像事实预筛）。 */
    scenarios?: string[];
    /** 按 class 缓存的候选：切场景只换 suggestions，不换卡。 */
    alternatives?: Record<string, BubaoProfileSuggestion[]>;
    /** 画像不足时的通用模板卡：点选只填草稿，不直接建任务。 */
    fallback?: boolean;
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
    active_class?: string;
    ActiveClass?: string;
    scenarios?: unknown;
    Scenarios?: unknown;
    alternatives?: unknown;
    Alternatives?: unknown;
    fallback?: boolean;
    Fallback?: boolean;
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
            class: wireString(source, "class", "Class") || undefined,
            origin: wireString(source, "origin", "Origin") || undefined,
        });
    }
    return out;
}

/**
 * 把后端那张卡读成前端用的样子。
 *
 * 读不懂就是没有：这张卡是布宝主动说的话，宁可不出，也不出一张半张的卡。
 */
function normalizeProfileAlternatives(raw: unknown): Record<string, BubaoProfileSuggestion[]> | undefined {
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return undefined;
    const out: Record<string, BubaoProfileSuggestion[]> = {};
    for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
        const classId = key.trim();
        if (!classId) continue;
        out[classId] = normalizeProfileSuggestions(value);
    }
    return Object.keys(out).length > 0 ? out : undefined;
}

export function normalizeBubaoProfileBriefing(raw: unknown): BubaoProfileBriefing | null {
    const source = normalizeWireObject(raw);
    const key = wireString(source, "key", "Key");
    if (!key) return null;
    const suggestions = normalizeProfileSuggestions(source.suggestions ?? source.Suggestions);
    const activeClass = wireString(source, "active_class", "ActiveClass") || undefined;
    const fallback = source.fallback === true || source.Fallback === true;
    // 普通卡没有建议就算读不懂；切到没有合格项目的场景时，卡片仍保留
    // （active_class 在）并展示「这一类眼下没有合格项目」。
    if (suggestions.length === 0 && !activeClass && !fallback) return null;
    const profileSource = normalizeWireObject(source.profile ?? source.Profile);
    const projects = normalizeProfileProjects(profileSource.projects ?? profileSource.Projects);
    const scenarios = wireList(source, "scenarios", "Scenarios");
    const alternatives = normalizeProfileAlternatives(source.alternatives ?? source.Alternatives);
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
            truncation: wireString(profileSource, "truncation", "Truncation") || undefined,
        },
        suggestions,
        picked: wireString(source, "picked", "Picked") || undefined,
        picked_paths: wireList(source, "picked_paths", "PickedPaths"),
        free_text_used: source.free_text_used === true || source.FreeTextUsed === true,
        picked_legacy: source.picked_legacy === true || source.PickedLegacy === true,
        skipped: source.skipped === true || source.Skipped === true,
        active_class: activeClass,
        scenarios: scenarios.length > 0 ? scenarios : undefined,
        alternatives,
        fallback: fallback || undefined,
    };
}

/** 建议落在哪个目录上。与后端同一把钥匙：有路径就用小写路径，否则 name:名字。 */
export function bubaoProfileProjectId(path?: string, name?: string): string {
    const trimmed = (path || "").trim();
    if (trimmed) return trimmed.toLowerCase();
    return "name:" + (name || "");
}

function bubaoProfileActivityMillis(value?: string): number | null {
    const text = (value || "").trim();
    if (!text) return null;
    const at = Date.parse(text);
    return Number.isFinite(at) ? at : null;
}

/** 开场白说的那个「最近还在动」的项目。能解析的时间胜过不能解析的。 */
export function bubaoProfileNewestProject(projects?: BubaoProfileProject[]): BubaoProfileProject | undefined {
    let best: BubaoProfileProject | undefined;
    for (const project of projects || []) {
        if (!best) {
            best = project;
            continue;
        }
        const next = bubaoProfileActivityMillis(project.last_activity);
        const current = bubaoProfileActivityMillis(best.last_activity);
        if (next != null && current == null) {
            best = project;
            continue;
        }
        if (next != null && current != null && next > current) best = project;
    }
    return best;
}

/** 旧卡：只有整卡标题，没有目录名单，也不是自写那一次。整张作废。 */
export function bubaoProfileLegacyPick(briefing?: BubaoProfileBriefing | null): boolean {
    if (!briefing) return false;
    if (briefing.picked_legacy) return true;
    if ((briefing.picked_paths || []).length > 0) return false;
    if (briefing.free_text_used) return false;
    return !!(briefing.picked || "").trim();
}

/** 跳过，或旧的整卡已接下：编号和自写都不再可用。 */
export function bubaoProfileCardRetired(briefing?: BubaoProfileBriefing | null): boolean {
    return !!briefing?.skipped || bubaoProfileLegacyPick(briefing);
}

/** 这个目录今天是不是已经接下过。 */
export function bubaoProfilePathTaken(briefing: BubaoProfileBriefing | null | undefined, projectId: string): boolean {
    if (!briefing) return false;
    if (bubaoProfileCardRetired(briefing)) return true;
    const want = (projectId || "").trim().toLowerCase();
    if (!want) return false;
    return (briefing.picked_paths || []).some((item) => item.trim().toLowerCase() === want);
}

/** 自写那一次还在不在。整张作废时也不在。 */
export function bubaoProfileFreeTextOpen(briefing?: BubaoProfileBriefing | null): boolean {
    if (!briefing || bubaoProfileCardRetired(briefing)) return false;
    return !briefing.free_text_used;
}

export interface BubaoProfileUseMark {
    picked?: string;
    skipped?: boolean;
    picked_paths?: string[];
    free_text_used?: boolean;
}

export interface BubaoProfileUseDecision {
    /** 要不要真的把这句话发出去。跳过和拒绝都不发。 */
    send: boolean;
    prompt: string;
    workingDir: string;
    /** 兜底模板点选：只把这段文本填进输入草稿，由用户改完再发。 */
    draft?: string;
    /** 这一轮真的开出去之后才该落上去的标记。拒绝时没有标记。 */
    mark?: BubaoProfileUseMark;
}

/**
 * 点编号、自写、跳过，各自怎么落。
 *
 * 拒绝发生在发送之前，这里不带标记：同目录的自写不消耗那一次，也不再标编号。
 * 标记由调用方在这一轮真的开出去之后再写。
 */
export function bubaoProfileUseDecision(
    briefing: BubaoProfileBriefing,
    action:
        | { kind: "skip" }
        | { kind: "suggestion"; suggestion: BubaoProfileSuggestion }
        | { kind: "free_text"; text: string },
): BubaoProfileUseDecision {
    if (action.kind === "skip") {
        return { send: false, prompt: "", workingDir: "", mark: { skipped: true } };
    }
    if (bubaoProfileCardRetired(briefing)) {
        return { send: false, prompt: "", workingDir: "" };
    }
    // 兜底模板卡：不伪造项目、不直接建任务，只把模板文本交给草稿。
    if (briefing.fallback || (action.kind === "suggestion" && action.suggestion.origin === "fallback")) {
        const text = action.kind === "suggestion" ? (action.suggestion.prompt || "").trim() : (action.text || "").trim();
        if (!text) return { send: false, prompt: "", workingDir: "" };
        return { send: false, prompt: "", workingDir: "", draft: text };
    }
    if (action.kind === "suggestion") {
        const id = bubaoProfileProjectId(action.suggestion.project_path, action.suggestion.project_name);
        if (bubaoProfilePathTaken(briefing, id)) {
            return { send: false, prompt: "", workingDir: "" };
        }
        const prompt = (action.suggestion.prompt || "").trim();
        if (!prompt) return { send: false, prompt: "", workingDir: "" };
        return {
            send: true,
            prompt,
            workingDir: action.suggestion.project_path || "",
            mark: { picked: action.suggestion.title, picked_paths: id ? [id] : undefined },
        };
    }
    const body = (action.text || "").trim();
    if (!body || briefing.free_text_used) {
        return { send: false, prompt: "", workingDir: "" };
    }
    const newest = bubaoProfileNewestProject(briefing.profile?.projects);
    const id = bubaoProfileProjectId(newest?.path, newest?.name);
    if (bubaoProfilePathTaken(briefing, id)) {
        return { send: false, prompt: "", workingDir: "" };
    }
    return {
        send: true,
        prompt: body,
        workingDir: newest?.path || "",
        mark: { free_text_used: true, picked: body },
    };
}

/** 两份目录名单取并集。比较时忽略大小写，留下先看到的写法。 */
export function bubaoProfileUnionPaths(left?: string[], right?: string[]): string[] {
    const out: string[] = [];
    const seen = new Set<string>();
    for (const item of [...(left || []), ...(right || [])]) {
        const trimmed = item.trim();
        const key = trimmed.toLowerCase();
        if (!key || seen.has(key)) continue;
        seen.add(key);
        out.push(trimmed);
    }
    return out;
}

/**
 * 画像的一句话摘要：卡上要让用户看见建议是从哪儿来的。
 *
 * 「12 projects · mostly side quests」
 *
 * 摘要只说主线：习惯那栏已经把「反复做哪一类活」摆开了，摘要再说一遍
 * 就是同一句话说两遍。lang 是界面语言 —— 后端画像的 focus 是模型按事实
 * 语言写的，粘到摘要里时这几句框架话得跟界面走。
 */
export function bubaoProfileSummary(briefing: BubaoProfileBriefing, lang?: string): string {
    const profile = briefing.profile || {};
    const parts: string[] = [];
    const count = Number(profile.project_count || profile.projects?.length || 0);
    if (count > 0) {
        parts.push(
            localizeText(
                lang,
                count === 1 ? "1 project" : `${count} projects`,
                `${count} 个项目`,
                `${count} 個專案`,
            ),
        );
    }
    if (profile.focus) {
        parts.push(
            localizeText(
                lang,
                `mostly ${profile.focus}`,
                `多数是${profile.focus}`,
                `多數是${profile.focus}`,
            ),
        );
    }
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

/**
 * 这张卡是不是整张都不可用了。
 *
 * 跳过、以及旧的整卡「已接下」（只有标题、没有目录名单）才是整张。
 * 只锁了一个目录时，别的编号和自写都还在。
 */
export function bubaoProfileBriefingIsSpent(briefing: BubaoProfileBriefing): boolean {
    return bubaoProfileCardRetired(briefing);
}

/**
 * 这张卡可切换的场景（注册表 id 的有序列表）。
 *
 * 宿主预筛的结果在前；再并上当前建议的 class 与已有缓存（alternatives）
 * 的键，保证已生成的场景始终切得回去。兜底模板卡没有场景切换。
 */
export function bubaoProfileScenarios(briefing?: BubaoProfileBriefing | null): string[] {
    if (!briefing || briefing.fallback) return [];
    const out: string[] = [];
    const seen = new Set<string>();
    const add = (value?: string) => {
        const trimmed = (value || "").trim();
        if (!trimmed || seen.has(trimmed)) return;
        seen.add(trimmed);
        out.push(trimmed);
    };
    for (const id of briefing.scenarios || []) add(id);
    for (const suggestion of briefing.suggestions || []) add(suggestion.class);
    for (const key of Object.keys(briefing.alternatives || {})) add(key);
    return out;
}

/** 场景 id 的界面短名。 */
export function bubaoProfileScenarioLabel(id: string, lang?: string): string {
    switch ((id || "").trim()) {
        case "schedule":
            return localizeText(lang, "Schedule", "定时", "定時");
        case "finish":
            return localizeText(lang, "Finish", "收尾", "收尾");
        case "closeout":
            return localizeText(lang, "Handoff", "交接", "交接");
        case "visible-result":
            return localizeText(lang, "Show result", "看产出", "看產出");
        case "recent-visible":
            return localizeText(lang, "Continue", "接着做", "接著做");
        case "content-piece":
            return localizeText(lang, "Content", "内容创作", "內容創作");
        case "news-brief":
            return localizeText(lang, "News brief", "新闻简报", "新聞簡報");
        default:
            return (id || "").trim();
    }
}
