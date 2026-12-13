// 布宝动手之前先读「家里有什么」。
//
// 「帮我把QmStampRegV26项目的各个任务都优化下性能」—— 这句话里的「各个任务」
// 指的是家里**已经存在**的那几件，不是要另起一件新的。认得出来（话里有复数说
// 法，又点了项目名或某件活的名字），那几件就是这次要动的范围；认不出来就照旧：
// 还是一件新活。
//
// 口径：范围由**宿主**认 —— 行名与目录是事实。模型看不见家里有哪几件，也认不
// 出「项目」这种范围；它只在拆解措辞时出力（见 BubaoBreakdown）。

import { stewardListHit } from './bubaoSteward';

/** 家里的一件事：行名与目录。 */
export interface BubaoScopeRow {
    /** 行名（「提升龙芯平台推理性能」）。 */
    name: string;
    /** 这一行的目录（项目路径）。范围常常是目录里的那一段。 */
    projectPath: string;
}

/** 认出来的一次范围。 */
export interface BubaoScope {
    /** 范围词（「QmStampRegV26」「龙芯开发」）。 */
    word: string;
    /** 话里的范围短语（「QmStampRegV26项目的各个任务」）。 */
    phrase: string;
    /** 那句短语在话里的起止。 */
    start: number;
    end: number;
    /** 话本身（换范围短语时要用）。 */
    text: string;
    /** 家里对得上的那几件。 */
    rows: BubaoScopeRow[];
}

/** 一次最多拆几件。
 *
 * 多于这个数就不拆 —— 一次交待开出十几件活不是安排，是失控。认不出就照旧做
 * 一件，绝不瞎猜一批。 */
export const BUBBAO_SCOPE_MAX_PIECES = 12;

/** 复数说法：各个、所有、全部、每个…… */
const EACH_WORDS = '各个|所有|全部|每一个|每个|每件|每项|每一件|每一项|逐个';
/** 复数说法后面跟的那个名词（「各个**任务**」）。 */
const EACH_NOUN = '(?:任务|工作项|活儿|活|件|东西)';
/** 复数说法的三种样子：「各个任务」「任务都」「都任务」。
 *
 * 三种都要认 —— 「把项目的任务都优化一下」和「把项目的各个任务都优化一下」
 * 说的是同一件事，只是语序不同。 */
const SCOPE_EACH_RE = new RegExp(
    `(?:(?:${EACH_WORDS})\\s*${EACH_NOUN})|(?:${EACH_NOUN}\\s*都)|(?:都\\s*${EACH_NOUN})`,
    'u',
);
/** 范围短语里剥掉的壳：这些词说的是范围本身，不是范围里那一类事。 */
const SCOPE_SHELL = /(的|项目|工程|仓库|代码库|任务|工作项|活儿|东西)$/u;

/** 话里说的是不是「家里那几件」。 */
export function stewardScopeAsksEach(text: string): boolean {
    return scopeMarker((text || '').trim()) !== null;
}

/** 话里那个复数说法的位置：范围短语到这儿为止。 */
function scopeMarker(text: string): { index: number; end: number } | null {
    const match = SCOPE_EACH_RE.exec(text);
    if (!match) return null;
    const end = match.index + match[0].length;
    // 「任务都写完了」是**陈述**（说活做完了），不是交待（要布宝去做）。
    // 陈述句不该被读成「把家里那几件都做一遍」。
    if (/都$/.test(match[0])) {
        const clause = text.slice(end).split(/[，,。；;！!？?]/)[0].trim();
        if (/了$/.test(clause)) return null;
    }
    return { index: match.index, end };
}

/** 范围词的尾巴：去掉「的」「项目」「工程」这类壳。 */
function normalizeScopeWord(word: string): string {
    let out = (word || '').trim();
    for (;;) {
        const next = out.replace(SCOPE_SHELL, '');
        if (next === out) break;
        out = next;
    }
    return out.trim();
}

/** 范围短语里的候选：拉丁词（项目名、目录名）+ 中文那一段的尾巴。 */
function scopeCandidates(prefix: string): string[] {
    const out: string[] = [];
    for (const token of prefix.match(/[A-Za-z][A-Za-z0-9_+.-]{2,}/g) || []) {
        out.push(token);
    }
    const run = (prefix.match(/[\u4e00-\u9fff]+$/)?.[0]) || '';
    for (let len = Math.min(run.length, 12); len >= 2; len -= 1) {
        const candidate = normalizeScopeWord(run.slice(run.length - len));
        if (candidate) out.push(candidate);
    }
    return out;
}

/** 目录里的每一段（项目名、目录名）。 */
function pathSegments(path: string): string[] {
    return (path || '')
        .split(/[\\/]+/)
        .map((part) => part.trim())
        .filter((part) => !!part);
}

/** 这一段目录是不是那个范围词（词边界要对：「work」不算「workprj」）。 */
function segmentMatches(segment: string, needle: string): boolean {
    const hay = (segment || '').toLowerCase();
    const at = hay.indexOf(needle);
    if (at < 0) return false;
    const wordish = (ch: string): boolean => !!ch && /[a-z0-9]/i.test(ch);
    const before = at > 0 ? hay.charAt(at - 1) : '';
    const after = at + needle.length < hay.length ? hay.charAt(at + needle.length) : '';
    return !wordish(before) && !wordish(after);
}

/**
 * 这一段目录名在话里出现过吗？
 *
 * 跟 segmentMatches 是同一把尺子，只是反过来找：那边问「目录里有没有这个词」，
 * 这边问「话里有没有这个目录名」。词边界一样：「workprj」里没有「work」。
 * 同一件事不许有两套认法 —— 范围那条路和调度那条路共用它。
 */
export function textHasSegment(text: string, segment: string): boolean {
    const hay = (text || '').toLowerCase();
    const needle = (segment || '').trim().toLowerCase();
    if (!hay || !needle) return false;
    const wordish = (ch: string): boolean => !!ch && /[a-z0-9]/i.test(ch);
    let at = hay.indexOf(needle);
    while (at >= 0) {
        const before = at > 0 ? hay.charAt(at - 1) : '';
        const after = at + needle.length < hay.length ? hay.charAt(at + needle.length) : '';
        if (!wordish(before) && !wordish(after)) return true;
        at = hay.indexOf(needle, at + 1);
    }
    return false;
}

/** 这一行对不对得上那个范围词。 */
function rowMatchesWord(row: BubaoScopeRow, needle: string, mode: 'path' | 'name'): boolean {
    if (mode === 'path') {
        // 目录里的那一段就是范围（「QmStampRegV26」在项目路径里）。
        for (const segment of pathSegments(row.projectPath)) {
            if (segmentMatches(segment, needle)) return true;
        }
        return false;
    }
    // 行名按字面认：跟清单问句同一把尺子。
    return stewardListHit(needle, row.name);
}

/** 家里哪几件对得上这个范围词（同一件事按目录只算一件）。 */
function rowsInScope(rows: readonly BubaoScopeRow[], word: string, mode: 'path' | 'name'): BubaoScopeRow[] {
    const needle = (word || '').trim().toLowerCase();
    if (!needle) return [];
    const hit: BubaoScopeRow[] = [];
    const seen = new Set<string>();
    for (const row of rows || []) {
        const name = (row?.name || '').trim();
        if (!name) continue;
        if (!rowMatchesWord(row, needle, mode)) continue;
        const key = ((row.projectPath || '').trim() || name).toLowerCase();
        if (seen.has(key)) continue;
        seen.add(key);
        hit.push({ name, projectPath: row.projectPath || '' });
    }
    return hit;
}

/**
 * 这一句指的是家里哪几件。认不出来返回 null —— 那还是一件新活。
 *
 * 只认「说得出范围」的话（「各个任务都…」+ 项目名或某件活的名字）。范围对不
 * 上任何一行、或者只对上一行，都当没说 —— 宁可做成一件新活，也不要瞎猜一批。
 */
export function bubaoScope(text: string, rows: readonly BubaoScopeRow[]): BubaoScope | null {
    const trimmed = (text || '').trim();
    if (!trimmed) return null;
    if (!stewardScopeAsksEach(trimmed)) return null;
    const marker = scopeMarker(trimmed);
    if (!marker) return null;
    const prefix = trimmed.slice(0, marker.index);
    const candidates = scopeCandidates(prefix);
    // 先按目录认，再按行名认。
    //
    // 「QmStampRegV26」说的是那个目录下的那几件 —— 名字里恰好也带这个词的
    // 另一件事不在范围里。按目录认不出来，才轮到按行名认（「龙芯开发」这一类
    // 事，项目目录未必叫这个名）。
    for (const mode of ['path', 'name'] as const) {
        for (const word of candidates) {
            const hit = rowsInScope(rows, word, mode);
            if (hit.length < 2 || hit.length > BUBBAO_SCOPE_MAX_PIECES) continue;
            const start = prefix.lastIndexOf(word);
            if (start < 0) continue;
            return {
                word,
                phrase: trimmed.slice(start, marker.end),
                start,
                end: marker.end,
                text: trimmed,
                rows: hit,
            };
        }
    }
    return null;
}

/** 这一件要做什么：把范围短语换成这一行的名字（「帮我把「X」这一件优化下性能」）。 */
export function stewardScopePieceGoal(scope: BubaoScope, rowName: string): string {
    const name = (rowName || '').trim();
    if (!name || !scope) return scope?.text || '';
    const before = scope.text.slice(0, scope.start);
    const after = scope.text.slice(scope.end).replace(/^\s*都/u, '');
    return `${before}「${name}」这一件${after}`;
}

/** 这一件叫什么：行名 + 用户那句话里的那个动作（「… · 优化下性能」）。 */
export function stewardScopePieceName(scope: BubaoScope, rowName: string): string {
    const name = (rowName || '').trim();
    if (!name || !scope) return name;
    // 动作只取第一个短句：后面那句多半是给布宝的交代（「做完告诉我」），
    // 不该进任务名。
    const action = scope.text
        .slice(scope.end)
        .replace(/^\s*都/u, '')
        .split(/[，,。；;！!？?]/)[0]
        .trim();
    if (!action || action.length > 24) return name;
    return `${name} · ${action}`;
}
