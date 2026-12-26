import { beforeEach, describe, expect, it } from 'vitest';
import {
    acceptStewardReport,
    applyStewardTaskStatus,
    attachStewardProjectPath,
    commitStewardPlan,
    getStewardTasks,
    isStewardDeicticStatusAsk,
    noteResumedTasks,
    noteStewardCatalog,
    planStewardTurn,
    resetStewardForTests,
    resolveStewardContextTarget,
    stewardClarifyTargetReply,
    stewardReplyIsComposable,
    stewardStatusReplyFromView,
    stewardProgressReplyFromView,
} from '../bubaoSteward';

// 布宝的状态问句。
//
// 「刚才的北京天气任务怎样了？」是在问已经在跑的事，不是又一件新活。
// 钉住三件事：这类问句不再落进 create_task 的模板套话（好，这件事我交给
// 一个任务去做……），更不能另开一个「调查任务」跑半天再答错；应答来自
// 布宝已经知道的状态 —— 板面是进程内的，重启后回落到持久任务列表；不追加
// 任何板面行，也不交给改写模型。

describe('布宝的状态问句', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('状态问句是 status_query，不是新活', () => {
        expect(planStewardTurn('刚才的北京天气任务怎么样了').kind).toBe('status_query');
        // 截图原句：怎样了 + 全角问号。
        expect(planStewardTurn('刚才的北京天气任务怎样了？').kind).toBe('status_query');
        expect(planStewardTurn('任务进展如何').kind).toBe('status_query');
        expect(planStewardTurn('北京天气任务做完了吗').kind).toBe('status_query');
        expect(planStewardTurn('how is the weather task going').kind).toBe('status_query');
    });

    it('「这个事呢？」是指代问句，不是新活', () => {
        expect(isStewardDeicticStatusAsk('这个事呢？')).toBe(true);
        expect(isStewardDeicticStatusAsk('那个呢？')).toBe(true);
        expect(isStewardDeicticStatusAsk('它呢？')).toBe(true);
        expect(isStewardDeicticStatusAsk('这件事怎么样了？')).toBe(true);
        expect(isStewardDeicticStatusAsk('那个任务做完了吗？')).toBe(true);
        // 指代后面还说了别的：那是别的意图。
        expect(isStewardDeicticStatusAsk('这个事顺手删掉')).toBe(false);
        expect(isStewardDeicticStatusAsk('帮我写个周报')).toBe(false);
        // 光秃秃一个指代不是问句。
        expect(isStewardDeicticStatusAsk('这个事')).toBe(false);
        // 它是状态问句：板上不建同名新行。
        expect(planStewardTurn('这个事呢？').kind).toBe('status_query');
    });

    it('「这个事呢？」按上下文指代到那件事', () => {
        const created = commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        expect(created.task).toBeTruthy();
        // 任务建出来才有目录：目录是查真实状态要用的。
        attachStewardProjectPath(created.task!.id, 'D:/tasks/weather');
        const target = resolveStewardContextTarget(['「查北京天气」交给任务去做了。']);
        expect(target?.resolution.name).toContain('北京天气');
        expect(target?.resolution.projectPath).toBe('D:/tasks/weather');
    });

    it('板上只有一件事时，「这个事呢？」就是它', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        const target = resolveStewardContextTarget([]);
        expect(target?.resolution.name).toContain('北京天气');
    });

    it('上下文指代不到就追问，不自己猜一件', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        commitStewardPlan(planStewardTurn('写周报'), { confirmed: false });
        // 两件事、上下文又没点到哪一件：说不准。
        expect(resolveStewardContextTarget([])).toBeNull();
        expect(stewardClarifyTargetReply('zh-Hans')).toContain('哪一件');
    });

    it('真正的新活不被状态词吃掉', () => {
        expect(planStewardTurn('帮我做个任务查上海天气').kind).toBe('create_task');
        expect(planStewardTurn('查一下北京天气').kind).toBe('create_task');
        expect(planStewardTurn('暂停这个任务').kind).toBe('pause');
    });

    it('应答来自板面：说出任务名和真实状态', () => {
        const created = commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        expect(created.task).toBeTruthy();
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('北京天气');
        expect(turn.reply).toContain('还在做');
    });

    it('已完成的任务说已完成', () => {
        const created = commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        applyStewardTaskStatus(created.task!.id, '已完成');
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('已经完成');
    });

    it('重启后板面为空：回落到持久任务列表', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('北京天气');
        expect(turn.reply).toContain('已经完成');
    });

    it('任务列表里还在跑的任务说还在做', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'running' },
        ], ['D:/tasks/weather']);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('还在做');
    });

    it('没有指代词与进度句尾时，不靠模糊命中劫持历史任务（交给后台轻通道）', () => {
        noteStewardCatalog([
            { name: '你好呀，北京最近怎样？', project_path: 'D:/tasks/hi-bj', status: 'completed' },
        ]);
        expect(planStewardTurn('最近怎样呀？', [], [], 'zh-Hans').kind).not.toBe('status_query');
        expect(planStewardTurn('最近怎么样？', [], [], 'zh-Hans').kind).not.toBe('status_query');
        expect(planStewardTurn('过得咋样？', [], [], 'zh-Hans').kind).not.toBe('status_query');
        expect(planStewardTurn('忙不忙？', [], [], 'zh-Hans').kind).not.toBe('status_query');
    });

    it('任务列表里的取消行说已取消', () => {
        noteStewardCatalog([
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'cancelled' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('已经取消');
    });

    it('没有点名时回落到最近活动的任务', () => {
        noteStewardCatalog([
            { name: '查上海天气', project_path: 'D:/tasks/sh', status: 'completed', last_activity: '2026-12-08T03:00:00+08:00' },
            { name: '写周报', project_path: 'D:/tasks/report', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('写周报');
    });

    it('状态问句不追加板面行、不建任务', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        const before = getStewardTasks().length;
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        const committed = commitStewardPlan(turn, { confirmed: true });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
        expect(getStewardTasks().length).toBe(before);
    });

    it('板面和任务列表里都没有时，实话实说', () => {
        const turn = planStewardTurn('刚才的PPT任务怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('PPT');
        expect(turn.reply).toContain('我这边没有');
    });

    it('状态应答保持宿主原句，不交给改写模型', () => {
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(stewardReplyIsComposable(turn)).toBe(false);
    });

    it('反查取名字最贴近问话的任务：调查任务抢不走', () => {
        // 旧路径会把问题本身开成一个任务（名字就是整句问话）。它也包含
        // 「北京天气」，但最贴近「北京天气」的是真正的天气任务。
        noteStewardCatalog([
            { name: '刚才的北京天气任务怎样了？', project_path: 'D:/tasks/investigate', status: 'completed', last_activity: '2026-12-08T05:00:00+08:00' },
            { name: '查北京天气', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才的北京天气任务怎样了？', [], [], 'zh');
        expect(turn.reply).toContain('查北京天气');
        expect(turn.reply).not.toContain('任务怎样了？」');
    });

    it('英文问句剥不出垃圾名：回落到最近的任务', () => {
        noteStewardCatalog([
            { name: 'weather check', project_path: 'D:/tasks/weather', status: 'completed', last_activity: '2026-12-08T04:30:00+08:00' },
        ]);
        const turn = planStewardTurn("what's the status of the weather task", [], [], 'en');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).not.toContain('what');
        expect(turn.reply).toContain('weather check');
    });

    it('剥名残余的句子语法不当名字：回落到最近的任务', () => {
        noteStewardCatalog([
            { name: '查上海天气', project_path: 'D:/tasks/sh', status: 'completed', last_activity: '2026-12-08T03:00:00+08:00' },
        ]);
        const turn = planStewardTurn('刚才交代的任务怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        // 「交代的」是语法残余，不能写进答复。
        expect(turn.reply).not.toContain('交代的');
        expect(turn.reply).toContain('查上海天气');
    });

    it('英文问句剥不出垃圾名：回落到最近的任务', () => {
        commitStewardPlan(planStewardTurn('查北京天气'), { confirmed: false });
        const turn = planStewardTurn('北京天气任务怎么样了，顺便把上海也查了');
        expect(turn.kind).toBe('create_task');
    });
});

// 「游戏开发得怎么样了？」—— 截图里那句。
//
// 它没有「任务」「刚才」这类指代词，问的却是已经在跑的那件游戏。老逻辑
// 认不出来，把它当新活开出去，于是布宝套用「好，这个交给任务去做了」
// 的模板，板面上还多出一条同名的进行中任务。问进度不用指代词：它在问
// 那件游戏的进度。
describe('布宝认领「得怎么样了」这类问句', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('问进度、只说事情本身：也是状态问句', () => {
        commitStewardPlan(planStewardTurn('在云端开发一个 c++的偷金子游戏，成功后发我。'), { confirmed: false });
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('偷金子游戏');
    });

    it('问进度也不会另开一个任务', () => {
        const before = getStewardTasks().length;
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        const committed = commitStewardPlan(turn, { confirmed: true });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
        expect(getStewardTasks().length).toBe(before);
    });

    it('布宝手上没有这件事：说实话，不把问句变成新活', () => {
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('游戏开发');
        expect(turn.reply).toContain('我这边没有');
    });

    it('问句自己开出来的那一行不算被问的那件事', () => {
        noteStewardCatalog([
            { name: '游戏开发得怎么样了？', project_path: 'D:/tasks/junk', status: 'running', last_activity: '2026-12-08T06:00:00+08:00' },
            { name: '在云端开发一个 c++的偷金子游戏，成功后发我。', project_path: 'D:/tasks/game', status: 'running', last_activity: '2026-12-08T05:00:00+08:00' },
        ]);
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('偷金子游戏');
        expect(turn.reply).not.toContain('怎么样了？');
    });

    it('真活不会被问句吃掉', () => {
        commitStewardPlan(planStewardTurn('在云端开发一个 c++的偷金子游戏，成功后发我。'), { confirmed: false });
        expect(planStewardTurn('帮我开发一个游戏，做好了告诉我').kind).toBe('create_task');
        expect(planStewardTurn('再写一个贪吃蛇').kind).toBe('create_task');
    });

    it('要活的句子不是问进度', () => {
        // 句尾那个「吗」不算数：前面这句才是它真正的身份。
        expect(planStewardTurn('帮我把报告写完了吗').kind).toBe('create_task');
        expect(planStewardTurn('帮我看看报告写完了吗').kind).toBe('status_query');
        expect(planStewardTurn('这个 bug 改完了吗').kind).toBe('status_query');
    });

    it('英文句子不是随口一问：问进度才是状态问句', () => {
        expect(planStewardTurn('is there a way to check the status of the game').kind).toBe('create_task');
        expect(planStewardTurn('how is the weather task going').kind).toBe('status_query');
        expect(planStewardTurn('is it done yet').kind).toBe('status_query');
    });

    it('板面上那行问句也不算数', () => {
        // 老版本把问句当新活开出来的一条，就躺在板面上。
        noteResumedTasks([{ name: '游戏开发得怎么样了？', projectPath: 'D:/tasks/junk', status: '进行中' }]);
        commitStewardPlan(planStewardTurn('在云端开发一个 c++的偷金子游戏，成功后发我。'), { confirmed: false });
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('偷金子游戏');
        expect(turn.reply).not.toContain('怎么样了？');
    });

    it('答得带结果：结论和交付的文件', () => {
        const created = commitStewardPlan(planStewardTurn('在云端开发一个 c++的偷金子游戏，成功后发我。'), { confirmed: false });
        attachStewardProjectPath(created.task!.id, 'D:/tasks/game');
        acceptStewardReport({
            projectPath: 'D:/tasks/game',
            name: '在云端开发一个 c++的偷金子游戏，成功后发我。',
            reason: 'completed',
            mcpStatus: 'completed',
            text: '游戏跑通了',
            conclusion: '贪吃蛇能跑了，编译也过了。',
            attachments: [{ name: 'main.cpp', path: 'D:/tasks/game/main.cpp' }],
            attachmentsTotal: 2,
            runId: 'run-1',
            at: Date.now(),
            key: '',
        });
        const turn = planStewardTurn('游戏开发得怎么样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('已经完成');
        expect(turn.reply).toContain('贪吃蛇能跑了');
        expect(turn.reply).toContain('main.cpp');
    });

    it('查过任务之后的答复：真实状态 + 任务自己那一段话', () => {
        const reply = stewardStatusReplyFromView(
            { status: 'running', round: 2, location: 'cloud', text: '正在改编译错误' },
            '在云端开发一个 c++的偷金子游戏',
            'zh',
        );
        expect(reply).toContain('还在跑');
        expect(reply).toContain('正在改编译错误');
        expect(reply).toContain('云端');
    });
});

describe('任务进度答复（P0-4）', () => {
    it('跑到第 2/4 步：说步骤、已运行多久、最近活动', () => {
        const reply = stewardProgressReplyFromView({
            project_path: 'D:/tasks/chart',
            name: '生成图表',
            status: 'running',
            elapsed_seconds: 300,
            last_activity_age_seconds: 20,
            step_counts: { total: 4, done: 1, running: 1, pending: 2 },
            current: { kind: 'step_running', text: '第 2/4 步：生成图表' },
        }, '生成图表', 'zh', '生成图表做到哪了');
        expect(reply).toContain('第 2/4 步 · 生成图表');
        expect(reply).toContain('已运行 5 分钟');
        expect(reply).toContain('最近活动');
    });

    it('停在确认门：说明停在什么确认、需要用户做什么', () => {
        const reply = stewardProgressReplyFromView({
            name: '装依赖',
            status: 'waiting',
            waiting: { confirmation_kind: 'scope', confirmation_id: 'cf-1', commands_summary: 'npm install' },
            current: { kind: 'waiting_confirmation', text: '停在确认：scope，需要你点确认' },
        }, '装依赖', 'zh');
        expect(reply).toContain('确认');
        expect(reply).toContain('scope');
        expect(reply).toContain('点个确认');
    });

    it('15 分钟没新活动：明说没有新活动，不说正在做', () => {
        const reply = stewardProgressReplyFromView({
            name: '生成图表',
            status: 'running',
            elapsed_seconds: 1200,
            last_activity_age_seconds: 900,
            current: { kind: 'stalled', text: '约 15 分钟没有新活动' },
        }, '生成图表', 'zh');
        expect(reply).toContain('约 15 分钟没有新活动');
        expect(reply).not.toContain('正在做');
        expect(reply).not.toContain('顺利推进');
    });

    it('没有 steps：只报已运行时长与最后输出，并标明不是当前步骤', () => {
        const reply = stewardProgressReplyFromView({
            name: '写报告',
            status: 'running',
            elapsed_seconds: 180,
            current: { kind: 'last_output', text: '最后一段输出：开始写了第一段（这不是当前步骤；已运行 3 分钟）' },
        }, '写报告', 'zh');
        expect(reply).toContain('最后一段输出');
        expect(reply).toContain('不是当前步骤');
        expect(reply).toContain('已运行 3 分钟');
        expect(reply).not.toContain('%');
    });

    it('同名两件先列候选；已删除如实说读不到', () => {
        const ambiguous = stewardProgressReplyFromView({
            name: '同名任务',
            status: 'unknown',
            current: { kind: 'ambiguous', text: '有多件同名任务' },
            candidates: [
                { project_path: 'D:/tasks/a', name: '同名任务' },
                { project_path: 'D:/tasks/b', name: '同名任务' },
            ],
        }, '同名任务', 'zh');
        expect(ambiguous).toContain('2 件');
        expect(ambiguous).toContain('D:/tasks/a');
        expect(ambiguous).toContain('哪一件');

        const missing = stewardProgressReplyFromView({
            status: 'unknown',
            current: { kind: 'unknown', text: '读不到这个任务的状态' },
        }, '已删除的任务', 'zh');
        expect(missing).toContain('读不到');
    });

    it('问「还要多久」：不给 ETA，只报已用时与步骤进度', () => {
        const reply = stewardProgressReplyFromView({
            name: '生成图表',
            status: 'running',
            elapsed_seconds: 300,
            current: { kind: 'step_running', text: '第 2/4 步：生成图表' },
        }, '生成图表', 'zh', '还要多久才能做完？');
        expect(reply).toContain('没法估算');
        expect(reply).toContain('已运行 5 分钟');
        expect(reply).toContain('第 2/4 步 · 生成图表');
    });

    it('blocked_unknown：说出后端原词，不猜卡在哪', () => {
        const reply = stewardProgressReplyFromView({
            name: '同步',
            status: 'unknown',
            status_raw: 'mystery',
            current: { kind: 'blocked_unknown', text: '状态不明：后端报的是 mystery' },
        }, '同步', 'zh');
        expect(reply).toContain('mystery');
        expect(reply).toContain('状态不明');
    });

    it('未结异常带标题与次数', () => {
        const reply = stewardProgressReplyFromView({
            name: '生成图表',
            status: 'failed',
            error: '编译失败',
            incidents: [{ kind: 'task_failed', title: '任务反复失败', attempts: 3 }],
            current: { kind: 'failed', text: '失败：编译失败' },
        }, '生成图表', 'zh');
        expect(reply).toContain('编译失败');
        expect(reply).toContain('任务反复失败（出现 3 次）');
    });
});

// 「deepseek部署怎样了？」—— 2026-12-16 的事故。
//
// 问的是已有的部署任务的状态，句子里带「部署」二字。老逻辑先按动作关键词把它
// 判成 deploy 命令：弹确认门，一点确认就按 create_task 把问句本身开成一个新
// 任务。动作词在问句里只是被问那件事的名字，不是命令；命令句（「把xx部署
// 上去」）没有问进度的话形，仍然要过确认门。
describe('布宝：问句里的动作词不是命令', () => {
    beforeEach(() => {
        resetStewardForTests();
    });

    it('「deepseek部署怎样了？」是状态问句，不是部署指令', () => {
        noteStewardCatalog([
            { name: '部署DeepSeek 4.1 Flash', project_path: 'D:/tasks/deploy-deepseek', status: 'completed', last_activity: '2026-12-16T06:00:00+08:00' },
        ]);
        const turn = planStewardTurn('deepseek部署怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.needsConfirm).toBe(false);
        expect(turn.reply).toContain('部署DeepSeek 4.1 Flash');
        expect(turn.reply).toContain('已经完成');
        const committed = commitStewardPlan(turn, { confirmed: true });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
        expect(getStewardTasks()).toHaveLength(0);
    });

    it('没有同名部署任务时也只回答「我这边没有」，不开垃圾任务', () => {
        const turn = planStewardTurn('deepseek部署怎样了？', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('我这边没有');
        const committed = commitStewardPlan(turn, { confirmed: true });
        expect(committed.effects).toEqual([]);
        expect(committed.task).toBeNull();
    });

    it('真正的部署命令仍然是 deploy，且保留确认门', () => {
        for (const text of ['部署到生产环境', '把服务部署到生产环境', '帮我把报告部署上去', '把部署的任务完成一下']) {
            const plan = planStewardTurn(text, [], [], 'zh');
            expect(plan.kind).toBe('deploy');
            expect(plan.needsConfirm).toBe(true);
            const unconfirmed = commitStewardPlan(plan, { confirmed: false });
            expect(unconfirmed.task).toBeNull();
        }
    });

    it('其它动作词被问进度时也归状态问句，命令句照旧', () => {
        expect(planStewardTurn('删除的任务完成了吗？').kind).toBe('status_query');
        expect(planStewardTurn('暂停的任务进度如何').kind).toBe('status_query');
        expect(planStewardTurn('那个花钱的任务做完了吗').kind).toBe('status_query');
        expect(planStewardTurn('部署任务进度如何').kind).toBe('status_query');
        // 「到哪了」「进度呢」同样是问进度，不能被 /部署/ 抢成命令。
        expect(planStewardTurn('deepseek部署进度呢？').kind).toBe('status_query');
        expect(planStewardTurn('deepseek部署到哪了？').kind).toBe('status_query');
        expect(planStewardTurn('deepseek部署做到哪一步了').kind).toBe('status_query');
        expect(planStewardTurn('how far along is the deploy').kind).toBe('status_query');
        expect(planStewardTurn('暂停这个任务').kind).toBe('pause');
        expect(planStewardTurn('删掉那个任务').kind).toBe('delete');
        expect(planStewardTurn('每天整理周报').kind).toBe('schedule');
        expect(planStewardTurn('花钱买一杯咖啡').kind).toBe('spend');
    });

    it('明说新建任务的派活句不被「部署/进度」抢走', () => {
        expect(planStewardTurn('帮我做个任务查一下部署状态').kind).toBe('create_task');
        expect(planStewardTurn('建个任务盯着 deepseek 部署进度').kind).toBe('create_task');
        expect(planStewardTurn('帮我做个任务查包裹到哪了').kind).toBe('create_task');
        // 陈述「我建了任务，完成了吗」问的还是那几件活的进度。
        expect(planStewardTurn('我建了两个任务完成了吗').kind).toBe('status_query');
    });

    it('动作词作话题修饰时问的是那一类任务（清单/件数），不是动作', () => {
        expect(planStewardTurn('部署的任务有哪些？').kind).toBe('status_list');
        expect(planStewardTurn('删除的任务有哪些？').kind).toBe('status_list');
        expect(planStewardTurn('暂停的任务有哪些').kind).toBe('status_list');
        expect(planStewardTurn('部署的任务有几个？').kind).toBe('status_census');
        // 真正的命令句照旧按动作走。
        expect(planStewardTurn('把几个任务删掉').kind).toBe('delete');
        expect(planStewardTurn('把几个任务暂停一下').kind).toBe('pause');
        expect(planStewardTurn('把服务部署到生产环境').kind).toBe('deploy');
    });

    it('问句指向已知那件部署活时按话题命中（不带进度句尾也算）', () => {
        noteStewardCatalog([
            { name: '部署DeepSeek 4.1 Flash', project_path: 'D:/tasks/deploy-deepseek', status: 'running' },
        ]);
        const turn = planStewardTurn('部署的任务怎么样', [], [], 'zh');
        expect(turn.kind).toBe('status_query');
        expect(turn.reply).toContain('部署DeepSeek 4.1 Flash');
        expect(turn.reply).toContain('还在做');
    });
});
