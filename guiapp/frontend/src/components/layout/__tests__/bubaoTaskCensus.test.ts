// 管理类问句：布宝自己数板面回答，不建任务。
//
// 用户在布宝工作台问「现在有几个运行中的任务?」，板面上不该多出一条名字
// 就是这句问话的任务；答复里的数字得来自任务清单本身，而不是布宝猜的。

import { describe, expect, it, vi } from 'vitest';

const { listTasksMock } = vi.hoisted(() => ({
    listTasksMock: vi.fn(),
}));

// 后端的任务清单绑定：普查现读这一份。
vi.mock('../../../../wailsjs/go/main/App', () => ({
    ListTasks: (...args: unknown[]) => listTasksMock(...args),
}));
import {
    commitStewardPlan,
    isStewardCensusUtterance,
    planStewardTurn,
    stewardCensusAsk,
    stewardCensusQuestion,
    stewardCensusReply,
    stewardCensusRowHit,
    stewardCensusTopic,
    stewardReplyIsComposable,
    type StewardTask,
} from '../bubaoSteward';
import { bubaoTaskCensus, bubaoTaskCensusFromBackend } from '../bubaoTaskCensus';
import { countRunningTaskRows, type TaskManagementItem } from '../SidebarTaskManagement';

const runningTask: TaskManagementItem = {
    id: 'r1',
    name: '写周报',
    project_path: 'D:/tasks/r1',
    active_workflow: { status: 'running' },
};
const waitingTask: TaskManagementItem = {
    id: 'w1',
    name: '北京天气',
    project_path: 'D:/tasks/w1',
    active_workflow: { status: 'pending_review' },
};
const doneTask: TaskManagementItem = {
    id: 'c1',
    name: '游戏开发',
    project_path: 'D:/tasks/c1',
    active_workflow: { status: 'completed' },
};

describe('管理类问句（板面普查）', () => {
    it('件数问句是 status_census，不是新活', () => {
        expect(planStewardTurn('现在有几个运行中的任务?').kind).toBe('status_census');
        expect(planStewardTurn('现在有几个任务在运行？').kind).toBe('status_census');
        expect(planStewardTurn('有几个任务在跑').kind).toBe('status_census');
        expect(planStewardTurn('运行中的任务有几个？').kind).toBe('status_census');
        expect(planStewardTurn('how many tasks are running').kind).toBe('status_census');
    });

    it('件数问句不落套话：等结果时屏幕上只有工作指示', () => {
        // 「我数一下板面上有几件在跑」是套话 —— 用户问的是件数，不是过程。
        const plan = planStewardTurn('现在有几个运行中的任务?', [], [], 'zh');
        expect(plan.kind).toBe('status_census');
        expect(plan.reply).toBe('');
    });

    it('件数问句不再被状态问句抢走', () => {
        // 「有几个任务还没做完」问的是件数，不是那一件活干到哪了 —— 数字得从
        // 板面上数，拿一件活的进度去答就是把话说歪。
        expect(planStewardTurn('有几个任务还没做完?').kind).toBe('status_census');
        expect(planStewardTurn('几个任务还没结束?').kind).toBe('status_census');
        expect(planStewardTurn('有几个任务完成了?').kind).toBe('status_census');
        expect(planStewardTurn('还有几个任务没做完').kind).toBe('status_census');
        // 问的是几件，不是那一件活干到哪了。
        expect(planStewardTurn('几个任务怎么样了').kind).toBe('status_census');
        // 指名道姓指的那几件，问的还是某几件活。
        expect(planStewardTurn('刚才那几个任务怎么样了').kind).toBe('status_query');
        expect(planStewardTurn('那几个任务完成了没').kind).toBe('status_query');
        expect(planStewardTurn('刚才的北京天气任务怎么样了').kind).toBe('status_query');
    });

    it('真正的新活不被件数问句吃掉', () => {
        expect(planStewardTurn('帮我建3个任务').kind).toBe('create_task');
        expect(planStewardTurn('帮我建几个任务').kind).toBe('create_task');
        expect(planStewardTurn('这几个任务先跑一下').kind).toBe('create_task');
        expect(planStewardTurn('这几个任务先做一下').kind).toBe('create_task');
        expect(planStewardTurn('这几个任务写一下').kind).toBe('create_task');
        expect(planStewardTurn('先跑一下这几个任务').kind).toBe('create_task');
        expect(planStewardTurn('跑几个任务').kind).toBe('create_task');
        expect(planStewardTurn('整理几个任务的材料').kind).toBe('create_task');
        expect(planStewardTurn('现在有几个运行中的任务，顺便把北京天气查一下').kind).toBe('create_task');
    });

    it('一句话只问一件事：状态问句仍然是 status_query', () => {
        expect(planStewardTurn('刚才的北京天气任务怎么样了').kind).toBe('status_query');
        expect(planStewardTurn('任务进展如何').kind).toBe('status_query');
    });

    it('普查不建任务、不落板面行', () => {
        const plan = planStewardTurn('现在有几个运行中的任务?');
        const committed = commitStewardPlan(plan, { confirmed: false });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
    });

    it('数字不进改写模型：改写只会把件数说丢', () => {
        const plan = planStewardTurn('现在有几个运行中的任务?');
        expect(stewardReplyIsComposable(plan)).toBe(false);
    });

    it('普查的口径和侧边栏一致', () => {
        const tasks = [runningTask, waitingTask, doneTask];
        const census = bubaoTaskCensus(tasks, [], []);
        expect(census.running).toBe(countRunningTaskRows(tasks));
        expect(census.running).toBe(1);
        expect(census.waiting).toBe(1);
        expect(census.done).toBe(1);
        expect(census.total).toBe(3);
    });

    it('刚派出去、状态还没落下的那一件也算在跑', () => {
        // 持久状态还写着上一轮，活的路径才是现在的事实。
        const stale: TaskManagementItem = {
            id: 's1',
            name: '刚派的活',
            project_path: 'D:/tasks/s1',
            active_workflow: { status: 'pending' },
        };
        expect(bubaoTaskCensus([stale], [], []).running).toBe(0);
        expect(bubaoTaskCensus([stale], ['D:/tasks/s1'], []).running).toBe(1);
    });

    it('刚派出去的那一件：任务清单还没落下状态，板面知道它在跑', () => {
        // 任务清单里这一行还没有输出，也没有状态快照 —— 清单自己没有
        // 意见。板面知道自己交待出去的活还在跑。
        const fresh: TaskManagementItem = {
            id: 'n1',
            name: '刚派的活',
            project_path: 'D:/tasks/n1',
        };
        const boardRow: StewardTask = {
            id: 'bubao-1',
            name: '刚派的活',
            goal: '刚派的活',
            status: '进行中',
            recency: 0,
            hostAuthored: false,
            referenceFiles: [],
            projectPath: 'D:/tasks/n1',
        };
        const census = bubaoTaskCensus([fresh], [], [boardRow]);
        expect(census.running).toBe(1);
        expect(census.names.running).toEqual(['刚派的活']);
        // 同一件事只数一次。
        expect(census.total).toBe(1);
    });

    it('任务清单自己有话时，以它为准', () => {
        const done: TaskManagementItem = {
            id: 'd1',
            name: '跑完的活',
            project_path: 'D:/tasks/d1',
            active_workflow: { status: 'completed' },
        };
        const boardRow: StewardTask = {
            id: 'bubao-2',
            name: '跑完的活',
            goal: '跑完的活',
            status: '进行中',
            recency: 0,
            hostAuthored: false,
            referenceFiles: [],
            projectPath: 'D:/tasks/d1',
        };
        const census = bubaoTaskCensus([done], [], [boardRow]);
        expect(census.running).toBe(0);
        expect(census.done).toBe(1);
    });

    it('答复说出件数，也点名在跑的那件事', () => {
        const census = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], []);
        const reply = stewardCensusReply(census, stewardCensusQuestion('现在有几个运行中的任务?'), 'zh');
        expect(reply).toContain('1 个任务在跑');
        expect(reply).toContain('写周报');
        // 别的几面也说清楚，用户知道自己看的是整个板面。
        expect(reply).toContain('在等确认');
    });

    it('一个都没有的时候说实话', () => {
        const census = bubaoTaskCensus([doneTask], [], []);
        const reply = stewardCensusReply(census, 'running', 'zh');
        expect(reply).toContain('现在没有任务在跑');
        expect(reply).not.toContain('0 个任务在跑');
    });

    it('问的是哪一面，就答哪一面', () => {
        expect(stewardCensusQuestion('现在有几个运行中的任务?')).toBe('running');
        expect(stewardCensusQuestion('有几个任务在等确认')).toBe('waiting');
        expect(stewardCensusQuestion('有几个任务已经结束')).toBe('done');
        expect(stewardCensusQuestion('现在有几个任务')).toBe('total');
    });

    it('刚建的任务行（还没输出）也在板面里', () => {
        const fresh: TaskManagementItem = {
            id: 't1',
            name: '新建的任务',
            project_path: 'D:/tasks/t1',
            has_output: false,
            tags: ['task_management'],
        };
        expect(bubaoTaskCensus([fresh], [], []).total).toBe(1);
    });

    it('还没开始的那几件落在「异常」格里，不算需要处理', () => {
        // 侧边栏的兜底格（设备那边叫「异常」）：失败、取消、阻塞，还有
        // 从没开始过的那几件。布宝不能把它们说成要人管。
        const idle: TaskManagementItem = {
            id: 'i1',
            name: '还没开始的活',
            project_path: 'D:/tasks/i1',
        };
        const census = bubaoTaskCensus([idle], [], []);
        expect(census.flagged).toBe(1);
        expect(census.running).toBe(0);
        const reply = stewardCensusReply(census, 'total', 'zh');
        expect(reply).toContain('1 个异常');
        expect(reply).not.toContain('需要处理');
    });

    it('后端这一份读空了而快照还有任务时，不报 0', async () => {
        listTasksMock.mockResolvedValue([]);
        // 快照里明明有任务，后端这一份却是空的：这一次读没有读全。
        await expect(
            bubaoTaskCensusFromBackend([], [{ project_path: 'D:/tasks/r1' }]),
        ).rejects.toThrow();
    });

    it('两处都空：板面真的没有任务', async () => {
        listTasksMock.mockResolvedValue([]);
        const census = await bubaoTaskCensusFromBackend([], []);
        expect(census.total).toBe(0);
    });

    it('件数问句带话题：「有几个开发任务」问的是开发那一类', () => {
        expect(stewardCensusAsk('有几个开发任务?')).toEqual({ question: 'total', topic: '开发', negated: false });
        // 剥不出话题就是问板面整体。
        expect(stewardCensusAsk('几个任务?')).toEqual({ question: 'total', topic: '', negated: false });
        // 限定词问的是哪一面，话题问的是哪一类：两样都要剥。
        expect(stewardCensusAsk('有几个在跑的开发任务?')).toEqual({ question: 'running', topic: '开发', negated: false });
        expect(stewardCensusAsk('有几个开发任务在跑?')).toEqual({ question: 'running', topic: '开发', negated: false });
        expect(stewardCensusAsk('有几个任务已经结束?')).toEqual({ question: 'done', topic: '', negated: false });
        expect(stewardCensusAsk('现在有几个运行中的任务?')).toEqual({ question: 'running', topic: '', negated: false });
        expect(stewardCensusTopic('有几个开发任务?')).toBe('开发');
        expect(stewardCensusTopic('几个任务?')).toBe('');
    });

    it('限定词没有「的」也要剥：「在跑开发任务」问的是跑着的开发活', () => {
        // 状态短语像「的」一样修饰后面的名词，没有「的」也得剥下来 ——
        // 剥错了话题就是「在跑开发」，数出来是「一件都没有」。
        expect(stewardCensusAsk('有几个在跑开发任务?')).toEqual({ question: 'running', topic: '开发', negated: false });
    });

    it('数量词在句尾也是问法：「任务有几个」问的是板面整体', () => {
        // 只剥开头的话，这一句会被剥成话题「几个」，答复变成「一件都没有」。
        expect(stewardCensusAsk('任务有几个?')).toEqual({ question: 'total', topic: '', negated: false });
        expect(stewardCensusAsk('运行中的任务有几个?')).toEqual({ question: 'running', topic: '', negated: false });
        expect(stewardCensusAsk('开发有几个任务?')).toEqual({ question: 'total', topic: '开发', negated: false });
    });

    it('否定问的是那一面之外：「还没做完」不是在数做完的', () => {
        expect(stewardCensusAsk('还没做完的任务有几个?')).toEqual({ question: 'done', topic: '', negated: true });
        expect(stewardCensusAsk('有几个任务还没做完?')).toEqual({ question: 'done', topic: '', negated: true });
        expect(stewardCensusAsk('几个任务还没结束?')).toEqual({ question: 'done', topic: '', negated: true });
        expect(stewardCensusAsk('有多少任务没在跑?')).toEqual({ question: 'running', topic: '', negated: true });
        expect(stewardCensusAsk('没做完的开发任务有几个?')).toEqual({ question: 'done', topic: '开发', negated: true });
    });

    it('否定没落在状态面上时，它不是话题的一部分', () => {
        // 「异常排查」是一类活的名字；否定没贴在状态词上，它就是问句的零碎字
        // —— 留在话题里，那句话永远对不上任何一行。
        expect(stewardCensusAsk('没异常排查的任务有几个?')).toEqual({ question: 'total', topic: '异常排查', negated: false });
    });

    it('否定问句的答复数的是补集，不是那一面', () => {
        // 三件：1 在跑、1 在等、1 已经结束。「还没做完」= 3 − 1 = 2。
        const census = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], []);
        expect(stewardCensusReply(census, 'done', 'zh', '', true)).toBe('板面上有 2 个任务还没做完。');
        expect(stewardCensusReply(census, 'running', 'zh', '', true)).toBe('板面上有 2 个任务不在跑。');
        expect(stewardCensusReply(census, 'waiting', 'zh', '', true)).toBe('板面上有 2 个任务不在等确认。');
        expect(stewardCensusReply(census, 'done', 'en', '', true)).toBe('2 tasks on the board are not finished yet.');
    });

    it('补集是 0 时说「都在那一边」', () => {
        const census = bubaoTaskCensus([doneTask], [], []);
        expect(stewardCensusReply(census, 'done', 'zh', '', true)).toBe('板面上的任务都已经做完了。');
    });

    it('否定问句的补集按桶算：异常格里连没开始的活也在', () => {
        // 「异常」格里除了失败、取消，还有从没开始过的那几件（既有口径）。
        const idle: TaskManagementItem = {
            id: 'i2',
            name: '还没开始的活',
            project_path: 'D:/tasks/i2',
        };
        const census = bubaoTaskCensus([doneTask, idle], [], []);
        // 两件：1 已经结束、1 在异常格。「没异常」= 2 − 1 = 1。
        expect(stewardCensusReply(census, 'flagged', 'zh', '', true)).toBe('板面上有 1 个任务没有异常。');
        // 补集是 0 = 每一件都落在异常格里 —— 说的是「都有异常」，不是「都没
        // 有异常」（那正好说反）。
        const allBad = bubaoTaskCensus([idle], [], []);
        expect(stewardCensusReply(allBad, 'flagged', 'zh', '', true)).toBe('板面上的任务都有异常。');
    });

    it('否定问句：一件都没有时说「没有」，不说「都做完了」', () => {
        // 那一类压根没有时，说「都已经做完了」是在骗用户 —— 板面上一件都没
        // 有，更不能说「都做完了」。
        const none = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], [], '龙芯');
        expect(stewardCensusReply(none, 'done', 'zh', '龙芯', true)).toBe('我这边没有跟「龙芯」对得上的任务。');
        const empty = bubaoTaskCensus([], [], []);
        expect(stewardCensusReply(empty, 'done', 'zh', '', true)).toBe('板面上现在一个任务都没有。');
    });

    it('问件数的句子不会被动作词抢成命令', () => {
        // 问的是数，不能因为句子里有「暂停」就去停活、有「删除」就去删活。
        expect(planStewardTurn('有几个任务没暂停?').kind).toBe('status_census');
        expect(planStewardTurn('有几个任务暂停了?').kind).toBe('status_census');
        expect(planStewardTurn('有几个要删除的任务?').kind).toBe('status_census');
        expect(planStewardTurn('有几个定时任务?').kind).toBe('status_census');
        expect(planStewardTurn('how many tasks are paused').kind).toBe('status_census');
        // 命令还是命令。
        expect(planStewardTurn('删除几个任务').kind).toBe('delete');
        expect(planStewardTurn('把那几个任务暂停').kind).toBe('pause');
        expect(planStewardTurn('几个任务暂停一下').kind).toBe('pause');
        expect(planStewardTurn('帮我建几个任务').kind).toBe('create_task');
        expect(planStewardTurn('这几个任务先跑一下').kind).toBe('create_task');
    });

    it('话题里的「要」字是修饰，不是任务名字的一部分', () => {
        // 「要测试的任务」问的是要测的那些；「要」留着，这一类永远对不上任何
        // 一行，答复就成了「没有跟「要测试」对得上的任务」。
        expect(stewardCensusAsk('有几个要测试的任务?').topic).toBe('测试');
    });

    it('带话题的否定问句数的是那一类里的补集', () => {
        const census = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], [], '开发');
        expect(stewardCensusReply(census, 'done', 'zh', '开发', true)).toBe('跟「开发」对得上的任务都已经做完了。');
    });

    it('问句垃圾行不算一件活：它不进件数', () => {
        // 老版本把「游戏开发得怎么样了？」当新活开出来的一条。它不是一件活，
        // 不能被「有几个开发任务」数进去。
        const questionRow: TaskManagementItem = {
            id: 'q1',
            name: '游戏开发得怎么样了？',
            project_path: 'D:/tasks/q1',
        };
        expect(stewardCensusRowHit('开发', '游戏开发得怎么样了？')).toBe(false);
        expect(stewardCensusRowHit('开发', '开发一个c++')).toBe(true);
        expect(bubaoTaskCensus([doneTask, questionRow], [], [], '开发').total).toBe(1);
    });

    it('状态不对那一面也算异常', () => {
        expect(stewardCensusQuestion('有几个状态不对的任务?')).toBe('flagged');
        expect(stewardCensusAsk('有几个任务出异常了?')).toEqual({ question: 'flagged', topic: '', negated: false });
        expect(stewardCensusAsk('有几个任务停了?')).toEqual({ question: 'paused', topic: '', negated: false });
        expect(stewardCensusAsk('跟天气有关的任务还没做完的有几件?')).toEqual({ question: 'done', topic: '天气', negated: true });
    });

    it('话题自己带着状态词：那是话题，不是问哪一面', () => {
        // 「异常排查」是一件事的名字，不是「异常」那一面 —— 把它当限定词
        // 就把话题咬掉了一半，答出来的数也不是用户问的那一类。
        expect(stewardCensusAsk('有几个异常排查的任务?')).toEqual({ question: 'total', topic: '异常排查', negated: false });
    });

    it('话题剥得干净：数量词、壳、连词都不留在话题里', () => {
        // 「跟天气有关的任务还有几件」剥出来的是「天气有关的任务还」—— 那一
        // 类认不出任何一件事，答复会变成「一件都没有」。
        expect(stewardCensusAsk('跟天气有关的任务还有几件?')).toEqual({ question: 'total', topic: '天气', negated: false });
        expect(stewardCensusAsk('有关天气的任务有几件?')).toEqual({ question: 'total', topic: '天气', negated: false });
        expect(stewardCensusAsk('天气的任务还有几件?')).toEqual({ question: 'total', topic: '天气', negated: false });
        // 数量词在面后面（「任务有几件在跑」）：剥掉面之后还要再剥一次。
        expect(stewardCensusAsk('跟天气有关的任务有几件在跑?')).toEqual({ question: 'running', topic: '天气', negated: false });
    });

    it('剥完只剩一个字就不剥：那个字是词的一部分', () => {
        // 「跟踪」剥掉「跟」就只剩「踪」—— 那一类永远对不上任何一行。
        expect(stewardCensusAsk('有几个跟踪的任务?').topic).toBe('跟踪');
        expect(stewardCensusAsk('有几个和谐的任务?').topic).toBe('和谐');
    });
    it('带话题的件数问句仍然是件数问句，不开新活', () => {
        expect(planStewardTurn('有几个开发任务?').kind).toBe('status_census');
    });

    it('带话题的件数：只数对得上的那几件', () => {
        // 板面上三件：写周报 / 北京天气 / 游戏开发。问开发，只数开发。
        const census = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], [], '开发');
        expect(census.total).toBe(1);
        expect(census.done).toBe(1);
        expect(census.running).toBe(0);
        const reply = stewardCensusReply(census, 'total', 'zh', '开发');
        // 答复里得点名那一类，也要说清是几件 —— 不能是板面总数。
        expect(reply).toContain('开发');
        expect(reply).toContain('1 个');
        expect(reply).not.toContain('3 个');
    });

    it('带话题的件数：名字有上限，念不完要说「等 N 个」', () => {
        const many = Array.from({ length: 9 }, (_, i) => ({
            id: `m${i}`,
            name: `天气任务${i}`,
            project_path: `D:/tasks/m${i}`,
            active_workflow: { status: 'completed' },
        }));
        const census = bubaoTaskCensus(many, [], [], '天气');
        expect(census.total).toBe(9);
        const reply = stewardCensusReply(census, 'total', 'zh', '天气');
        expect(reply).toContain('9 个');
        expect(reply).toContain('等 4 个');
    });
    it('带话题的件数：一件都对不上时说实话', () => {
        const census = bubaoTaskCensus([runningTask], [], [], '龙芯');
        expect(census.total).toBe(0);
        expect(stewardCensusReply(census, 'total', 'zh', '龙芯')).toContain('龙芯');
    });

    it('没话题的件数答复一个字都不改', () => {
        const census = bubaoTaskCensus([runningTask, waitingTask, doneTask], [], []);
        expect(stewardCensusReply(census, 'total', 'zh')).toBe('板面上现在一共有 3 个任务：1 个在跑，1 个在等确认，1 个已经结束。');
        expect(stewardCensusReply(census, 'running', 'zh')).toContain('现在有 1 个任务在跑');
    });

    it('带话题的读空了：那是「没有对得上的」，不是「读不到」', async () => {
        listTasksMock.mockResolvedValue([runningTask, waitingTask, doneTask]);
        // 那一类一件都没有，但板面明明有任务：这是答案，不是读失败。
        const census = await bubaoTaskCensusFromBackend([], [], '龙芯');
        expect(census.total).toBe(0);
    });

    it('判定器只认问件数的句子', () => {
        expect(isStewardCensusUtterance('现在有几个运行中的任务?')).toBe(true);
        expect(isStewardCensusUtterance('今天天气怎么样')).toBe(false);
        expect(isStewardCensusUtterance('写一份周报')).toBe(false);
    });
});
