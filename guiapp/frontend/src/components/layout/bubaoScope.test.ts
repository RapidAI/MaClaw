// 布宝动手之前先读「家里有什么」：一句话指的是家里已经存在的那几件，还是一件新活。

import { describe, expect, it } from 'vitest';
import {
    bubaoScope,
    stewardScopeAsksEach,
    stewardScopePieceGoal,
    stewardScopePieceName,
} from './bubaoScope';

const rows = [
    { name: '优化 neon以及metal GPU上的推理性能', projectPath: 'D:/work/QmStampRegV26/neon' },
    { name: '提升龙芯平台推理性能', projectPath: 'D:/work/QmStampRegV26/loongson' },
    { name: '提升mips平台推理性能', projectPath: 'D:/work/QmStampRegV26/mips' },
    { name: '北京天气', projectPath: 'D:/work/weather' },
];

describe('布宝动手之前先读家里', () => {
    it('「各个任务都…」指的是家里那几件，不是另起一件新活', () => {
        const scope = bubaoScope('帮我把QmStampRegV26项目的各个任务都优化下性能', rows);
        expect(scope?.word).toBe('QmStampRegV26');
        expect(scope?.rows.map((row) => row.name)).toEqual([
            '优化 neon以及metal GPU上的推理性能',
            '提升龙芯平台推理性能',
            '提升mips平台推理性能',
        ]);
        expect(scope?.phrase).toBe('QmStampRegV26项目的各个任务');
    });

    it('每一件的做法：把范围短语换成它自己', () => {
        const scope = bubaoScope('帮我把QmStampRegV26项目的各个任务都优化下性能', rows);
        expect(scope).toBeTruthy();
        expect(stewardScopePieceGoal(scope!, '提升龙芯平台推理性能'))
            .toBe('帮我把「提升龙芯平台推理性能」这一件优化下性能');
        expect(stewardScopePieceName(scope!, '提升龙芯平台推理性能'))
            .toBe('提升龙芯平台推理性能 · 优化下性能');
    });

    it('中文范围按字面认：跟清单问句同一把尺子', () => {
        const cnRows = [
            { name: '龙芯开发板子调研', projectPath: 'D:/work/loongson/board' },
            { name: '龙芯开发环境搭建', projectPath: 'D:/work/loongson/env' },
            { name: '北京天气', projectPath: 'D:/work/weather' },
        ];
        const scope = bubaoScope('把龙芯开发项目的各个任务都优化一下', cnRows);
        expect(scope?.rows.map((row) => row.name)).toEqual(['龙芯开发板子调研', '龙芯开发环境搭建']);
    });

    it('「任务都」也是复数说法：语序不同，说的是同一件事', () => {
        const scope = bubaoScope('把QmStampRegV26项目的任务都优化一下', rows);
        expect(scope?.rows.map((row) => row.name)).toEqual([
            '优化 neon以及metal GPU上的推理性能',
            '提升龙芯平台推理性能',
            '提升mips平台推理性能',
        ]);
        // 每一件的做法照样点着自己。
        expect(stewardScopePieceGoal(scope!, '提升龙芯平台推理性能'))
            .toBe('把「提升龙芯平台推理性能」这一件优化一下');
    });

    it('先按目录认：名字里带这个词、却不在那个项目里的，不算范围', () => {
        const mixed = [
            { name: '提升龙芯平台推理性能', projectPath: 'D:/work/QmStampRegV26/loongson' },
            { name: '提升mips平台推理性能', projectPath: 'D:/work/QmStampRegV26/mips' },
            { name: 'QmStampRegV26 的部署脚本', projectPath: 'D:/work/other/deploy' },
        ];
        const scope = bubaoScope('把QmStampRegV26项目的各个任务都优化一下', mixed);
        // 那个目录下的两件；名字里带这个词、但在别的目录里的那件不算。
        expect(scope?.rows.map((row) => row.name)).toEqual([
            '提升龙芯平台推理性能',
            '提升mips平台推理性能',
        ]);
    });
    it('没提范围、或者只对上一件 → 还是一件新活', () => {
        expect(stewardScopeAsksEach('把材料整理成周报')).toBe(false);
        expect(bubaoScope('把材料整理成周报', rows)).toBeNull();
        // 只对上一件：那是「那一件」，不是「家里那几件」。
        expect(bubaoScope('帮我把北京天气的各个任务都优化一下', rows)).toBeNull();
    });

    it('陈述句不是交待：「任务都写完了」不是在要布宝去做', () => {
        expect(stewardScopeAsksEach('我把任务都写完了')).toBe(false);
        // 说活做完了 —— 不是「把家里那几件都做一遍」。
        expect(bubaoScope('我把周报任务都写完了', rows)).toBeNull();
    });

    it('任务名里只留那个动作，后面的交代不进名字', () => {
        const scope = bubaoScope('帮我把QmStampRegV26项目的各个任务都优化一下，做完告诉我', rows);
        expect(scope).toBeTruthy();
        expect(stewardScopePieceName(scope!, '提升龙芯平台推理性能'))
            .toBe('提升龙芯平台推理性能 · 优化一下');
    });
    it('范围太多就不拆：一次交待开出十几件活不是安排', () => {
        const many = Array.from({ length: 20 }, (_, index) => ({
            name: `任务 ${index}`,
            projectPath: `D:/work/QmStampRegV26/t${index}`,
        }));
        expect(bubaoScope('把QmStampRegV26项目的各个任务都优化一下', many)).toBeNull();
    });
});
