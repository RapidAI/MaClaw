// 布宝动手之前先读「家里有什么」：
//
// 范围认领（这句话是不是指家里已有的某几件任务、要对每件做同一个新动作）
// 交给后端模型判断（BubaoScopeMatch），宿主只负责提供真实清单、校验白名单、
// 组装每件的名字与目标。这里不再做任何中文后缀切片、剥壳或关键字子串匹配。

/** 家里的一件事：行名、目录与可选的工作目录。 */
export interface BubaoScopeRow {
    /** 行名（「提升龙芯平台推理性能」）。 */
    name: string;
    /** 这一行的目录（任务自己的路径）。 */
    projectPath: string;
    /** 这一件实际跑在的目录（项目名从这里来）。 */
    workingDir?: string;
    /** 可选的项目名（后端未从 workingDir 推导时可用）。 */
    project?: string;
    /** 最后一次动静，epoch 毫秒；后端超窗时优先保留最近的。 */
    recency?: number;
}

/** 后端确认过的一次范围匹配。 */
export interface BubaoScope {
    /** 用户话里的范围短语（「QmStampRegV26项目的各个任务」）。 */
    phrase: string;
    /** 要对每件任务做的那个动作（「优化下性能」）。 */
    action: string;
    /** 经宿主白名单校验后的真实行。 */
    rows: BubaoScopeRow[];
}

/** 一次最多拆几件：超过这个数就不拆，绝不失控开出一堆活。 */
export const BUBBAO_SCOPE_MAX_PIECES = 12;

/** 复数说法：各个、所有、全部、每个…… */
const EACH_WORDS = '各个|所有|全部|每一个|每个|每件|每项|每一件|每一项|逐个';
/** 复数说法后面跟的那个名词（「各个**任务**」）。 */
const EACH_NOUN = '(?:任务|工作项|活儿|活|件|东西)';
/** 复数说法的三种样子：「各个任务」「任务都」「都任务」。
 *
 * 这里只做「要不要把任务清单交给后端模型判读」的廉价门控，**不**用它切范围词，
 * 也不做任何关键字匹配。 */
const SCOPE_EACH_RE = new RegExp(
    `(?:(?:${EACH_WORDS})\\s*${EACH_NOUN})|(?:${EACH_NOUN}\\s*都)|(?:都\\s*${EACH_NOUN})`,
    'u',
);

/** 话里是不是可能在说「家里那几件」（廉价门控：决定要不要问后端模型）。 */
export function stewardScopeAsksEach(text: string): boolean {
    const trimmed = (text || '').trim();
    if (!trimmed) return false;
    const match = SCOPE_EACH_RE.exec(trimmed);
    if (!match) return false;
    const end = match.index + match[0].length;
    // 「任务都写完了」是陈述，不是交待。
    if (/都$/.test(match[0])) {
        const clause = trimmed.slice(end).split(/[，,。；;！!？?]/)[0].trim();
        if (/了$/.test(clause)) return false;
    }
    return true;
}

/**
 * 这一段目录名在话里出现过吗？（拉丁词/目录名整词边界检查，供调度路径复用。）
 *
 * 「workprj」里没有「work」。同一件事不许有两套认法。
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

/** 这一件要做什么：干净地合成「把「X」这一件<动作>」，不再从原句硬劈残片。 */
export function stewardScopePieceGoal(scope: BubaoScope, rowName: string): string {
    const name = (rowName || '').trim();
    const action = (scope?.action || '').trim();
    if (!name || !action) return action || name;
    return `把「${name}」这一件${action}`;
}

/** 这一件叫什么：行名 + 要做的那个动作（「… · 优化下性能」）。 */
export function stewardScopePieceName(scope: BubaoScope, rowName: string): string {
    const name = (rowName || '').trim();
    if (!name || !scope) return name;
    const action = (scope.action || '').split(/[，,。；;！!？?]/)[0].trim();
    if (!action || action.length > 24) return name;
    return `${name} · ${action}`;
}
