import { describe, expect, it } from 'vitest';
import {
    bubaoDispatchCandidates,
    bubaoDispatchNamedRows,
    bubaoDispatchPointsAtExistingWork,
    bubaoDispatchRowProject,
    type BubaoDispatchRow,
} from '../bubaoDispatch';
import {
    stewardDispatchQuestion,
    stewardDispatchReply,
    stewardDispatchStartedReply,
    stewardDispatchTaskPrompt,
    type StewardDispatchPlan,
} from '../bubaoSteward';

// 一行活：行名、任务自己的目录、它实际跑在哪个目录（项目名从那儿来）。
const rows: BubaoDispatchRow[] = [
    { name: 'Q4 规划', projectPath: 'D:/data/tasks/q4-规划-1', workingDir: 'D:/work/projects/Q4', status: '进行中', recency: 20 },
    { name: '龙芯开发', projectPath: 'D:/data/tasks/龙芯开发-2', workingDir: 'D:/work/projects/龙芯', status: '待处理', recency: 10 },
];

/** 项目名和行名对不上的那几件：项目才是用户嘴里说的那个词。 */
const latinRows: BubaoDispatchRow[] = [
    { name: '性能优化', projectPath: 'D:/data/tasks/perf-3', workingDir: 'D:/work/projects/QmStampRegV26' },
    { name: '别的活', projectPath: 'D:/data/tasks/other-4', workingDir: 'D:/work/work' },
];

describe('调度回合的识别', () => {
    it('话里点了活的名字，指着家里那一件', () => {
        expect(bubaoDispatchPointsAtExistingWork('看看Q4规划还有什么要安排的', rows)).toBe(true);
        const hit = bubaoDispatchNamedRows('看看Q4规划还有什么要安排的', rows);
        expect(hit.map((row) => row.name)).toEqual(['Q4 规划']);
    });

    it('行名里的空格不算数：用户未必照着板面的写法打', () => {
        expect(bubaoDispatchNamedRows('Q4规划项目', rows).map((row) => row.name)).toEqual(['Q4 规划']);
    });

    it('话里点了项目的目录名，指着那个项目下的活', () => {
        expect(bubaoDispatchPointsAtExistingWork('看看 QmStampRegV26 那个项目', latinRows)).toBe(true);
        expect(bubaoDispatchNamedRows('看看 QmStampRegV26 那个项目', latinRows).map((row) => row.name)).toEqual(['性能优化']);
    });

    it('拉丁项目名按整词比：workprj 不算 work', () => {
        expect(bubaoDispatchNamedRows('在workprj里做点什么', latinRows)).toEqual([]);
        expect(bubaoDispatchNamedRows('在work里做点什么', latinRows).map((row) => row.name)).toEqual(['别的活']);
    });

    it('项目名是它实际跑在的那个目录：任务自己的目录不算', () => {
        expect(bubaoDispatchRowProject(rows[0])).toBe('Q4');
        // 没有工作目录就不知道项目 —— 不知道就说不知道。
        expect(bubaoDispatchRowProject({ name: '不知道', projectPath: 'D:/data/tasks/x-1' })).toBe('');
    });

    it('拉丁行名按整词比：短名字不误命中无关的话', () => {
        const short: BubaoDispatchRow[] = [{ name: 'AI', projectPath: 'D:/data/tasks/ai-1' }];
        expect(bubaoDispatchNamedRows('这个 AIData 的接口对齐了', short)).toEqual([]);
        expect(bubaoDispatchNamedRows('帮我把 AI 那部分理一理', short).map((row) => row.name)).toEqual(['AI']);
    });

    it('纯问候或单字中文短名不误命中日常寒暄，除非明确指代任务', () => {
        const noisy: BubaoDispatchRow[] = [
            { name: '你好', projectPath: 'D:/data/tasks/hi-1' },
            { name: 'hi', projectPath: 'D:/data/tasks/hi-en' },
            { name: '天', projectPath: 'D:/data/tasks/day-2' },
        ];
        expect(bubaoDispatchPointsAtExistingWork('你好呀，北京最近怎样？', noisy)).toBe(false);
        expect(bubaoDispatchPointsAtExistingWork('hi, how is Beijing?', noisy)).toBe(false);
        expect(bubaoDispatchPointsAtExistingWork('今天天气真好', noisy)).toBe(false);
        expect(bubaoDispatchNamedRows('看看刚才你好那个任务', noisy).map((row) => row.name)).toEqual(['你好']);
        expect(bubaoDispatchNamedRows('check the hi task', noisy).map((row) => row.name)).toEqual(['hi']);
    });

    it('说的是「那一堆」也算指着家里已有的那几件', () => {
        expect(bubaoDispatchPointsAtExistingWork('我这几个项目的情况怎么样', rows)).toBe(true);
        expect(bubaoDispatchPointsAtExistingWork('手上这些活理一理', rows)).toBe(true);
        expect(bubaoDispatchPointsAtExistingWork('把这些任务都理一理', rows)).toBe(true);
    });

    it('疑问量词不算：那问的是数，件数问句自己管', () => {
        expect(bubaoDispatchPointsAtExistingWork('现在有几个任务在跑', rows)).toBe(false);
        expect(bubaoDispatchPointsAtExistingWork('最近有几个任务', rows)).toBe(false);
    });

    it('跟已有的活无关的新活不算', () => {
        expect(bubaoDispatchPointsAtExistingWork('北京天气，生成pdf', rows)).toBe(false);
        expect(bubaoDispatchPointsAtExistingWork('写一份周报', rows)).toBe(false);
    });

    it('点了名就只把点的那几件拿去问后端', () => {
        const { candidates, named } = bubaoDispatchCandidates('看看龙芯开发', rows);
        expect(named).toBe(true);
        expect(candidates.map((row) => row.name)).toEqual(['龙芯开发']);
    });

    it('说的是「那一堆」，就把板上那几件都拿去问后端', () => {
        const { candidates, named } = bubaoDispatchCandidates('我这几个项目理一理', rows);
        expect(named).toBe(false);
        expect(candidates.length).toBe(2);
    });

    it('工作目录一起交给后端：项目名得由宿主从那儿认', () => {
        const { candidates } = bubaoDispatchCandidates('看看龙芯开发', rows);
        expect(candidates[0].working_dir).toBe('D:/work/projects/龙芯');
    });
});

function dispatchPlan(overrides: Partial<StewardDispatchPlan> = {}): StewardDispatchPlan {
    return {
        survey: [
            {
                project_path: 'D:/work/projects/Q4',
                name: 'Q4 规划',
                project: 'Q4',
                status: 'running',
                location: 'local',
                working_dir: 'D:/work/projects/Q4',
                mode: 'chat',
                round: 2,
                started_at: '',
                finished_at: '',
                output: '在等接口',
                error: '',
                end_reason: '',
                end_detail: '',
                goal: '',
                read_error: '',
            },
        ],
        findings: [{ scope: '', note: '两个项目卡在同一个接口上' }],
        newTasks: [],
        adjustments: [],
        source: 'model',
        ...overrides,
    };
}

describe('调度这一轮宿主说的话', () => {
    it('点名调查到了什么、要开什么、要改什么', () => {
        const reply = stewardDispatchReply(
            dispatchPlan({
                newTasks: [{ name: '抽出公共接口', goal: '抽一个公共模块', project: 'Q4', why: '' }],
                adjustments: [
                    { task: '龙芯开发', command: '改成调用公共接口', why: '', project_path: 'D:/work/projects/龙芯', status: 'waiting' },
                ],
            }),
            'zh-Hans',
        );
        expect(reply).toContain('两个项目卡在同一个接口上');
        expect(reply).toContain('抽出公共接口');
        expect(reply).toContain('龙芯开发');
    });

    it('只调查不安排也是答案：把实情说清楚，不装懂', () => {
        const reply = stewardDispatchReply(dispatchPlan({ findings: [] }), 'zh-Hans');
        expect(reply).toContain('Q4 规划');
        expect(reply).not.toContain('undefined');
    });

    it('确认门问的那一句说的是要开什么、要改什么', () => {
        const question = stewardDispatchQuestion(
            dispatchPlan({
                newTasks: [{ name: '抽出公共接口', goal: '抽一个公共模块', project: 'Q4', why: '' }],
                adjustments: [
                    { task: '龙芯开发', command: '改成调用公共接口', why: '', project_path: 'D:/work/projects/龙芯', status: 'waiting' },
                ],
            }),
            'zh-Hans',
        );
        expect(question).toContain('抽出公共接口');
        expect(question).toContain('龙芯开发');
        expect(question).toContain('？');
    });

    it('派完活报数：新开几件、调整几件', () => {
        expect(stewardDispatchStartedReply(2, 1, 'zh-Hans')).toContain('2');
        expect(stewardDispatchStartedReply(2, 1, 'zh-Hans')).toContain('1');
    });

    it('没送进去的那几件必须明说：用户点的是头，这件事却没送进去', () => {
        const reply = stewardDispatchStartedReply(1, 1, 'zh-Hans', ['龙芯开发']);
        expect(reply).toContain('没送进去');
        expect(reply).toContain('龙芯开发');
    });

    it('新活带着用户当初那句话：只给模型写的那一句，它不知道用户要什么', () => {
        const prompt = stewardDispatchTaskPrompt('抽一个公共模块', '看看这两个项目有什么要调整的', 'zh-Hans');
        expect(prompt).toContain('看看这两个项目有什么要调整的');
        expect(prompt).toContain('抽一个公共模块');
    });
});
