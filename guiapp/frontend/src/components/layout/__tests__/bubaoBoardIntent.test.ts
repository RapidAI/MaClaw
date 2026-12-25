// 板面问句的意图：模型判读和宿主判断怎么合。
//
// 模型只出意图，不出数字。它只许收窄，不许放宽：宿主认出了哪一面、哪一
// 类事，模型就不许把它放宽回板面总数；模型没读出来时，宿主自己的判断
// 照用 —— 板面永远答得出来。

import { describe, expect, it } from 'vitest';

import { stewardCensusAsk, stewardCensusAskWithIntent, stewardTopicIsFragment } from '../bubaoSteward';
import { bubaoCensusCount, bubaoCensusMatches, bubaoCensusTopic, bubaoListMatches, bubaoListTopic, bubaoPickRows, type CensusEntry, type BubaoTaskRecord } from '../bubaoTaskCensus';

const rows: CensusEntry[] = [
    { bucket: 'running', title: '写周报' },
    { bucket: 'done', title: '游戏开发' },
];

/** 两件开发活：模型说「开发」时它认领的会比宿主那一类多。 */
const devRows: CensusEntry[] = [
    { bucket: 'done', title: '龙芯开发' },
    { bucket: 'done', title: '游戏开发' },
];

/** 两件天气活。 */
const weatherRows: CensusEntry[] = [
    { bucket: 'done', title: '成都天气' },
    { bucket: 'done', title: '北京天气' },
];

const records: BubaoTaskRecord[] = [
    { name: '成都天气', status: '已完成', projectPath: 'D:/t/1', recency: 1, workingDir: '', tags: [] },
    { name: '写周报', status: '进行中', projectPath: 'D:/t/2', recency: 2, workingDir: '', tags: [] },
];

describe('板面问句的模型判读', () => {
    it('模型没回话：宿主自己的判断照用', () => {
        const host = stewardCensusAsk('有几个开发任务?');
        expect(host).toEqual({ question: 'total', topic: '开发', negated: false });
        expect(stewardCensusAskWithIntent(host, null)).toEqual(host);
        expect(stewardCensusAskWithIntent(host, { used: false, facet: 'total', topic: '别的' })).toEqual(host);
    });

    it('模型读出的话题盖过宿主剥剩下的壳', () => {
        // 宿主剥出的是「天气方面」（多一个壳）；模型读的是「天气」。
        const host = stewardCensusAsk('天气方面的任务有几个');
        expect(host.topic).toBe('天气方面');
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'total', topic: '天气', negated: false });
        expect(merged.topic).toBe('天气');
    });

    it('模型没读出话题：宿主的话题留着（话题是收窄的方向）', () => {
        const host = stewardCensusAsk('有几个开发任务?');
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'total', topic: '', negated: false });
        expect(merged.topic).toBe('开发');
    });

    it('宿主没认出状态面、模型用 facet 收窄且 topic 为空：不再把宿主的残留词复活成话题', () => {
        // 宿主词表不认「卡死」，把它残留在 topic 里；模型认出这是 flagged 状态面、
        // 并非话题，合并后 topic 必须为空，不能再拿「卡死」去字面硬匹。
        const host = stewardCensusAsk('有几个卡死的任务?');
        expect(host).toEqual({ question: 'total', topic: '卡死', negated: false });
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'flagged', topic: '', negated: false });
        expect(merged).toEqual({ question: 'flagged', topic: '', negated: false });
    });

    it('宿主已经认出状态面和话题、模型只回同一面而未回话题：保留宿主的话题', () => {
        const host = stewardCensusAsk('跟天气有关的任务有几件在跑?');
        expect(host).toEqual({ question: 'running', topic: '天气', negated: false });
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'running', topic: '', negated: false });
        expect(merged).toEqual({ question: 'running', topic: '天气', negated: false });
    });

    it('宿主认出哪一面，模型就不许放宽回总数', () => {
        const host = stewardCensusAsk('跟天气有关的任务有几件在跑?');
        expect(host.question).toBe('running');
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'total', topic: '天气', negated: false });
        expect(merged.question).toBe('running');
    });

    it('宿主什么也没认出来时，模型把总数收窄成某一面', () => {
        // 「跟天气有关的任务还没落地的有几件」：宿主词表不认「落地」，
        // 模型读得出是哪一面、哪一类、还是补集。
        const host = stewardCensusAsk('跟天气有关的任务还没落地的有几件?');
        expect(host.question).toBe('total');
        expect(host.negated).toBe(false);
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'done', topic: '天气', negated: true });
        expect(merged.question).toBe('done');
        expect(merged.negated).toBe(true);
        expect(merged.topic).toBe('天气');
    });

    it('宿主认出来的否定，模型翻不动', () => {
        const host = stewardCensusAsk('还没跑完的任务有几件?');
        expect(host.negated).toBe(true);
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'done', topic: '', negated: false });
        expect(merged.negated).toBe(true);
    });

    it('模型说的面不在板面上：不采信', () => {
        const host = stewardCensusAsk('有几个任务?');
        const merged = stewardCensusAskWithIntent(host, { used: true, facet: 'whatever' as never, topic: '', negated: true });
        expect(merged.question).toBe('total');
        expect(merged.negated).toBe(false);
    });

    it('模型的话题认不出一件活、宿主那一类认得出：退回宿主的话题', () => {
        expect(bubaoCensusTopic(rows, '天气', '开发')).toBe('开发');
    });

    it('模型的话题认得出活：用它', () => {
        expect(bubaoCensusTopic(rows, '游戏', '开发')).toBe('游戏');
    });

    it('两边都认不出一件活：留模型的那一类（用户自己说的那一类）', () => {
        expect(bubaoCensusTopic(rows, '龙芯', '天气')).toBe('龙芯');
    });

    it('模型不许把范围放宽：它认领的比宿主那一类多时留宿主的', () => {
        // 模型说「开发」＝龙芯开发 + 游戏开发；宿主说的是「龙芯开发」。
        expect(bubaoCensusTopic(devRows, '开发', '龙芯开发')).toBe('龙芯开发');
    });

    it('宿主那一类是剥剩的碎片：模型的判读才作数', () => {
        expect(bubaoCensusTopic(devRows, '开发', '龙芯开发的任务还有')).toBe('开发');
    });

    it('两边认领到同一批活：用模型那个（说法更准）', () => {
        expect(bubaoCensusTopic(weatherRows, '天气', '天气方面')).toBe('天气');
    });

    it('模型读出的那一类一件都没有：还是那一类，不是板面总数', () => {
        // 宿主没剥出话题（空话题在计数那边认领得到全部行），模型读出「龙芯」
        // —— 一件都没有。答复要说「没有跟「龙芯」对得上的任务」，不是板面总数。
        expect(bubaoCensusTopic(rows, '龙芯', '')).toBe('龙芯');
    });

    it('话题里带壳的才算碎片：「任务管理」是一类活', () => {
        expect(stewardTopicIsFragment('天气有关的任务还')).toBe(true);
        expect(stewardTopicIsFragment('任务管理')).toBe(false);
        expect(stewardTopicIsFragment('龙芯开发')).toBe(false);
    });

    it('模型没读出话题：留宿主的话题', () => {
        expect(bubaoCensusTopic(rows, '', '开发')).toBe('开发');
    });

    it('清单问句的话题按同一把尺子取', () => {
        expect(bubaoListTopic(records, '天气', '天气方面')).toBe('天气');
        expect(bubaoListTopic(records, '龙芯', '写周报')).toBe('写周报');
        expect(bubaoListTopic(records, '', '写周报')).toBe('写周报');
    });

    it('模型看着板面挑出来的那几件：认得出词认不出的那一类', () => {
        // 「有几个编程任务?」：板面上是「开发一个贪吃蛇游戏，c++」—— 名字里
        // 没有「编程」，按字面认一件都认不出。模型看着清单挑出来的那几件
        // 才是答案 —— 数字仍然是本机数出来的。
        const snake: CensusEntry[] = [
            { bucket: 'done', title: '开发一个贪吃蛇游戏，c++' },
            { bucket: 'done', title: '北京天气' },
        ];
        expect(bubaoCensusTopic(snake, '编程', '编程', ['开发一个贪吃蛇游戏，c++'])).toBe('编程');
        const rows = bubaoPickRows(bubaoCensusMatches(snake, '编程'), [], ['开发一个贪吃蛇游戏，c++'], true);
        const census = bubaoCensusCount(snake, '编程', rows);
        expect(census.total).toBe(1);
        expect(census.titles).toEqual(['开发一个贪吃蛇游戏，c++']);
    });

    it('模型认不出字面命中、但它看着板面挑出了活：以模型为准', () => {
        // 宿主剥出来的是「开发」，模型读的是「编程」。「编程」按字面一件都
        // 对不上（名字里没有这两个字），但模型确实从板面上挑出了那几件 ——
        // 那就以模型为准，否则用户问的那一类永远认不出来。
        const snake: CensusEntry[] = [
            { bucket: 'done', title: '开发一个贪吃蛇游戏，c++' },
            { bucket: 'done', title: '北京天气' },
        ];
        expect(bubaoCensusTopic(snake, '编程', '开发', ['开发一个贪吃蛇游戏，c++'])).toBe('编程');
        const rows = bubaoPickRows(
            bubaoCensusMatches(snake, '编程'),
            bubaoCensusMatches(snake, '开发'),
            ['开发一个贪吃蛇游戏，c++'],
            true,
        );
        expect(bubaoCensusCount(snake, '编程', rows).total).toBe(1);
    });

    it('模型读成了另一件事（跟宿主那一类没有交集）：留宿主那一类', () => {
        // 用户问的是「写周报」，模型却读成了「编程」：两类不是一回事，
        // 留用户自己那句话里的那一类。
        expect(bubaoCensusTopic(rows, '编程', '写周报', ['北京天气'])).toBe('写周报');
    });

    it('模型只许加不许减：它漏看的那几件照旧算数', () => {
        // 模型少挑了两件 —— 板上明摆着的活不能因为模型漏看就少报。
        const many: CensusEntry[] = [
            { bucket: 'done', title: '编程一' },
            { bucket: 'done', title: '编程二' },
            { bucket: 'done', title: '写周报' },
        ];
        const rows = bubaoPickRows(bubaoCensusMatches(many, '编程'), bubaoCensusMatches(many, '编程'), ['编程一'], true);
        expect(rows).toEqual(['编程一', '编程二']);
        expect(bubaoCensusCount(many, '编程', rows).total).toBe(2);
    });

    it('模型排除的那几件，宿主按字面认到的照旧算数', () => {
        // 「北京天气」按字面认的是头一个两字组（「北京」）——「北京地铁」也
        // 算那一类。模型把它排除了，字面认到的那几件照旧算数（模型只许加、
        // 不许减）：数字不许比模型不参与时更小，答复里还会点名，用户看得见。
        const wide: CensusEntry[] = [
            { bucket: 'done', title: '北京天气' },
            { bucket: 'done', title: '北京地铁' },
        ];
        const literal = bubaoCensusMatches(wide, '北京天气');
        expect(literal).toEqual(['北京天气', '北京地铁']);
        const picked = bubaoPickRows(literal, literal, ['北京天气'], true);
        expect(picked).toEqual(['北京天气', '北京地铁']);
        expect(bubaoCensusCount(wide, '北京天气', picked).total).toBe(2);
    });

    it('模型读成另一类、且收窄了同一类：宿主认出的那几件照旧算数', () => {
        // 用户问「开发任务」，模型读成「编程」并只挑了其中两件 —— 它挑的那
        // 两件在宿主按字面认出的那几件里：两类讲的是同一件事，宿主认出的
        // 那几件也属于这一类。同一类里，数字不许比模型不参与时更小。
        const dev: CensusEntry[] = [
            { bucket: 'done', title: '开发一个贪吃蛇游戏' },
            { bucket: 'done', title: '开发一个俄罗斯方块' },
            { bucket: 'done', title: '开发文档整理' },
        ];
        const hostLiteral = bubaoCensusMatches(dev, '开发');
        expect(hostLiteral).toHaveLength(3);
        expect(bubaoCensusTopic(dev, '编程', '开发', ['开发一个贪吃蛇游戏', '开发一个俄罗斯方块'])).toBe('编程');
        const rows = bubaoPickRows(
            bubaoCensusMatches(dev, '编程'),
            hostLiteral,
            ['开发一个贪吃蛇游戏', '开发一个俄罗斯方块'],
            true,
        );
        expect(bubaoCensusCount(dev, '编程', rows).total).toBe(3);
    });

    it('行名带空格也不漏算', () => {
        const padded: CensusEntry[] = [{ bucket: 'done', title: ' 写周报 ' }];
        const rows = bubaoPickRows(bubaoCensusMatches(padded, '写周报'), [], [], true);
        expect(bubaoCensusCount(padded, '写周报', rows).total).toBe(1);
    });

    it('模型把范围放宽的时候，它挑的那几件不算数', () => {
        expect(bubaoPickRows(['北京天气'], [], ['成都天气', '北京天气'], false)).toEqual(['北京天气']);
    });

    it('模型没挑出几件：还是按话题的字面认', () => {
        expect(bubaoPickRows(bubaoCensusMatches(weatherRows, '天气'), [], [], true)).toEqual(['成都天气', '北京天气']);
    });

    it('模型没读出话题时，它挑的那几件不算数', () => {
        // 模型没读出话题 = 那一类没赢：它挑的行不进答案（空话题不赢）。
        expect(bubaoPickRows(['写周报'], [], ['北京天气'], false)).toEqual(['写周报']);
    });

    it('模型读的话题跟宿主的不一样，但认到的是同一类：还是模型的判读作数', () => {
        const snake: CensusEntry[] = [
            { bucket: 'done', title: '开发一个贪吃蛇游戏，c++' },
            { bucket: 'done', title: '北京天气' },
        ];
        expect(bubaoCensusTopic(snake, '编程', '编程类任务', ['开发一个贪吃蛇游戏，c++'])).toBe('编程');
    });

    it('模型挑的那几件比宿主那一类宽：留宿主的（不许放宽）', () => {
        // 宿主问「北京天气」，模型看着清单挑了所有天气活 —— 那就宽了。
        expect(bubaoCensusTopic(weatherRows, '天气', '北京天气', ['成都天气', '北京天气'])).toBe('北京天气');
    });

    it('模型没挑出几件：还是按话题的字面认', () => {
        expect(bubaoCensusCount(weatherRows, '天气').total).toBe(2);
        expect(bubaoListMatches(records, '天气').length).toBe(1);
    });

    it('清单问句也按模型挑的那几件念', () => {
        const snake: BubaoTaskRecord[] = [
            { name: '开发一个贪吃蛇游戏，c++', status: '已完成', projectPath: 'D:/t/9', recency: 3, workingDir: '', tags: [] },
        ];
        expect(bubaoListTopic(snake, '编程', '编程', ['开发一个贪吃蛇游戏，c++'])).toBe('编程');
        expect(bubaoListMatches(snake, '编程', ['开发一个贪吃蛇游戏，c++']).length).toBe(1);
    });
});