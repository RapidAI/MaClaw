// 布宝的任务状态管理：问状态不许变成任务，任务清单要念得出来。
//
// 2026-12-09 的三张截图是同一条链上的三段：
//   - 「天气任务的结果呢？」被判成新活，磁盘上多出一条垃圾任务；
//   - 「龙芯开发相关的任务有哪些？」也被判成新活，板面上多出第二条；
//   - 板面只列布宝交待出去的那几件，用户看不到完整的任务记录。
// 钉住：状态问句与清单问句都不建任务；清单问句答的是任务清单本身；
// 板面的任务记录段列的是清单里的每一件事。

import { beforeEach, describe, expect, it } from 'vitest';
import {
    commitStewardPlan,
    getStewardTasks,
    planStewardTurn,
    resetStewardForTests,
    statusListTopic,
    stewardListAsk,
    stewardListHit,
    stewardReplyIsComposable,
    stewardTaskListReply,
} from '../bubaoSteward';
import { bubaoCatalogStatus, bubaoListMatches, bubaoTaskRecords } from '../bubaoTaskCensus';

const loongson = {
    name: '龙芯开发板子调研',
    project_path: 'D:/tasks/loongson',
    active_workflow: { status: 'completed' },
};
const backend = {
    name: '后端开发',
    project_path: 'D:/tasks/backend',
    active_workflow: { status: 'running' },
};
const weather = {
    name: '北京天气生成pdf',
    project_path: 'D:/tasks/weather',
    has_output: true,
};

describe('布宝的任务状态管理', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('问结果不是要新活', () => {
        // 截图原句：问已经跑过的那件活的结果。
        expect(planStewardTurn('天气任务的结果呢？').kind).toBe('status_query');
        expect(planStewardTurn('天气任务的结果呢').kind).toBe('status_query');
        expect(planStewardTurn('任务的结果出来了吗').kind).toBe('status_query');
    });

    it('问清单不是要新活', () => {
        // 截图原句：问一类任务，不是一件新活。
        expect(planStewardTurn('龙芯开发相关的任务有哪些？').kind).toBe('status_list');
        expect(planStewardTurn('有哪些任务在运行').kind).toBe('status_list');
        expect(planStewardTurn('我交代的任务有哪些').kind).toBe('status_list');
        expect(planStewardTurn('列出所有任务').kind).toBe('status_list');
    });

    it('问原因、问进度也不是要新活', () => {
        // 问的是那件活出了什么事：布宝去查那件活，把它的报错说给用户听。
        expect(planStewardTurn('为什么这个任务失败了').kind).toBe('status_query');
        expect(planStewardTurn('任务什么进度').kind).toBe('status_query');
        expect(planStewardTurn('任务有什么要注意的').kind).toBe('status_list');
    });

    it('真正的新活不被问句吃掉', () => {
        expect(planStewardTurn('帮我做个任务查上海天气').kind).toBe('create_task');
        expect(planStewardTurn('查一下北京天气').kind).toBe('create_task');
        expect(planStewardTurn('北京天气，生成pdf').kind).toBe('create_task');
        expect(planStewardTurn('暂停这个任务').kind).toBe('pause');
        expect(planStewardTurn('现在有几个任务在运行？').kind).toBe('status_census');
        expect(planStewardTurn('刚才的北京天气任务怎样了？').kind).toBe('status_query');
        expect(planStewardTurn('任务清单给我整理一下').kind).toBe('create_task');
    });

    it('状态问句与清单问句都不建任务、不落板面行', () => {
        for (const text of ['天气任务的结果呢？', '龙芯开发相关的任务有哪些？']) {
            const plan = planStewardTurn(text);
            const committed = commitStewardPlan(plan, { confirmed: false });
            expect(committed.effects).toEqual([]);
            expect(committed.task).toBeNull();
        }
        expect(getStewardTasks()).toEqual([]);
    });

    it('清单不进改写模型：模型只会把名字说丢', () => {
        expect(stewardReplyIsComposable(planStewardTurn('龙芯开发相关的任务有哪些？'))).toBe(false);
    });

    it('清单还没翻完时不落套话：屏幕上只有工作指示', () => {
        // 「我去翻一下任务清单」是套话 —— 用户问的是清单，不是过程。
        // 等结果的时候，屏幕上放的是「在工作中」的动态指示。
        const plan = planStewardTurn('龙芯开发相关的任务有哪些？', [], [], 'zh');
        expect(plan.reply).toBe('');
    });

    it('剥出清单问句的话题', () => {
        expect(statusListTopic('龙芯开发相关的任务有哪些？')).toBe('龙芯开发');
        expect(statusListTopic('我交代的任务有哪些')).toBe('');
        expect(statusListTopic('有哪些任务在运行')).toBe('');
        // 「所有」是一个集合，不是一类事：剥掉它，答的就是全部任务。
        expect(statusListTopic('列出所有任务')).toBe('');
        // 「有没有出异常的任务？」问的是 flagged 状态面，不能把「有没有」切半留下「没有出异常」。
        expect(statusListTopic('有没有出异常的任务？')).toBe('');
    });

    it('清单问句与件数问句共用状态面判读', () => {
        expect(stewardListAsk('有没有出异常的任务？')).toEqual({
            question: 'flagged',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('有没有出了异常的任务？')).toEqual({
            question: 'flagged',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('有没有出现异常的任务？')).toEqual({
            question: 'flagged',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('有哪些任务在运行')).toEqual({
            question: 'running',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('龙芯相关的任务有没有出异常的？')).toEqual({
            question: 'flagged',
            topic: '龙芯',
            negated: false,
            pending: false,
        });
        // 复合词话题不被形容词状态词咬碎：「异常排查」仍是话题。
        expect(stewardListAsk('有没有异常排查的任务？')).toEqual({
            question: 'total',
            topic: '异常排查',
            negated: false,
            pending: false,
        });
        // 时间/范围副词开头不抢走后半句话题或状态面。
        expect(stewardListAsk('现在有没有出异常的任务？')).toEqual({
            question: 'flagged',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('目前有哪些天气相关的任务？')).toEqual({
            question: 'total',
            topic: '天气',
            negated: false,
            pending: false,
        });
        // 「跟/和」开头的两字词不被剥成单字。
        expect(stewardListAsk('跟踪的任务有哪些？')).toEqual({
            question: 'total',
            topic: '跟踪',
            negated: false,
            pending: false,
        });
        // 句尾助词「了」不阻断状态面识别，同时保住「停了」等自带「了」的词。
        expect(stewardListAsk('有没有任务出异常了？')).toEqual({
            question: 'flagged',
            topic: '',
            negated: false,
            pending: false,
        });
        expect(stewardListAsk('有哪些任务停了？')).toEqual({
            question: 'paused',
            topic: '',
            negated: false,
            pending: false,
        });
    });

    it('话题认领任务：认头一个词，不认只沾边的', () => {
        expect(stewardListHit('龙芯开发', '龙芯开发板子调研')).toBe(true);
        expect(stewardListHit('龙芯开发', '后端开发')).toBe(false);
        // 语法停用词「没有」不能把「有没有」硬匹成命中。
        expect(stewardListHit('没有出异常', '检查确认本机的NPU有没有被用于嵌入模型推理')).toBe(false);
    });

    it('清单答复点名任务和状态', () => {
        const reply = stewardTaskListReply([
            { name: '龙芯开发板子调研', status: '已完成' },
            { name: '龙芯开发环境搭建', status: '进行中' },
        ], '龙芯开发', 'zh');
        expect(reply).toContain('龙芯开发板子调研');
        expect(reply).toContain('已完成');
        expect(reply).toContain('2 件');
    });

    it('清单里没有就说实话', () => {
        const reply = stewardTaskListReply([], '龙芯开发', 'zh');
        expect(reply).toContain('没有跟');
        expect(reply).toContain('龙芯开发');
    });

    it('任务记录列的是清单里的每一件事', () => {
        const records = bubaoTaskRecords([loongson, backend, weather], []);
        expect(records.length).toBe(3);
        expect(records.map((record) => record.name)).toContain('后端开发');
    });

    it('清单问句只答对得上的那几件', () => {
        const records = bubaoTaskRecords([loongson, backend, weather], []);
        const matched = bubaoListMatches(records, '龙芯开发');
        expect(matched.length).toBe(1);
        expect(matched[0].name).toContain('龙芯开发');
    });

    it('问原因但手上没有那件活：说实话，不开新活', () => {
        const turn = planStewardTurn('为什么这个任务失败了', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        // 没有事实就不装懂：说实话手上没有那件活。
        expect(turn.reply).toContain('对得上的任务');
    });

    it('记录跟着任务列表的可见性走', () => {
        // 侧边栏任务列表同一套口径：没产出、又不是任务标记的行不算任务
        // （那是项目行，不是任务）。
        const fresh = { name: '刚建的任务', project_path: 'D:/tasks/fresh', has_output: false };
        expect(bubaoTaskRecords([fresh], []).length).toBe(0);
        expect(bubaoTaskRecords([{ ...fresh, tags: ['task_management'] }], []).length).toBe(1);
    });

    it('记录里存的是任务自己的原始目录：点开才对得上', () => {
        // 归一化会把反斜杠换成斜杠（比较用），但打开任务要的是原始目录。
        const records = bubaoTaskRecords([
            { name: '北京天气', project_path: 'C:\\Users\\ma139\\.maclaw\\data\\tasks\\weather' },
        ], []);
        expect(records.length).toBe(1);
        expect(records[0].projectPath).toBe('C:\\Users\\ma139\\.maclaw\\data\\tasks\\weather');
    });

    it('记录里的状态跟侧边栏同一套口径', () => {
        expect(bubaoCatalogStatus({ active_workflow: { status: 'running' } })).toBe('进行中');
        expect(bubaoCatalogStatus({ active_workflow: { status: 'completed' } })).toBe('已完成');
        expect(bubaoCatalogStatus({ active_workflow: { status: 'pending_review' } })).toBe('待处理');
        expect(bubaoCatalogStatus({ active_workflow: { status: 'cancelled' } })).toBe('已取消');
        expect(bubaoCatalogStatus({ active_workflow: { status: 'failed' } })).toBe('需要处理');
        // 还没开始的：它在等，不是在跑。
        expect(bubaoCatalogStatus({})).toBe('待处理');
        // 刚派出去、清单还没落下状态的：活的路径说了算。
        expect(bubaoCatalogStatus({ project_path: 'D:/tasks/live' }, ['D:/tasks/live'])).toBe('进行中');
    });
});
