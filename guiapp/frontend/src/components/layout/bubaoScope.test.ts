// 布宝范围 helper 测试：范围识别本身已移至后端 BubaoScopeMatch（模型语义判断 + 宿主白名单），
// 前端这里只保留廉价门控、目录词边界与子任务文案拼装。

import { describe, expect, it } from 'vitest';
import {
    stewardScopeAsksEach,
    stewardScopePieceGoal,
    stewardScopePieceName,
    textHasSegment,
    type BubaoScope,
} from './bubaoScope';

describe('布宝范围 helper', () => {
    it('廉价门控：只在可能涉及多件任务时放行去问后端模型', () => {
        expect(stewardScopeAsksEach('帮我把QmStampRegV26项目的各个任务都优化下性能')).toBe(true);
        expect(stewardScopeAsksEach('把QmStampRegV26项目的任务都优化一下')).toBe(true);
        expect(stewardScopeAsksEach('把材料整理成周报')).toBe(false);
        expect(stewardScopeAsksEach('我把周报任务都写完了')).toBe(false);
    });

    it('拉丁目录名按整词边界匹配', () => {
        expect(textHasSegment('把QmStampRegV26项目优化一下', 'QmStampRegV26')).toBe(true);
        expect(textHasSegment('把workprj项目优化一下', 'work')).toBe(false);
    });

    it('每一件的名字和目标直接由行名 + 动作拼装，不劈原句', () => {
        const scope: BubaoScope = {
            phrase: 'QmStampRegV26项目的各个任务',
            action: '优化下性能',
            rows: [
                { name: '提升龙芯平台推理性能', projectPath: 'D:/work/QmStampRegV26/loongson' },
                { name: '提升mips平台推理性能', projectPath: 'D:/work/QmStampRegV26/mips' },
            ],
        };
        expect(stewardScopePieceGoal(scope, '提升龙芯平台推理性能'))
            .toBe('把「提升龙芯平台推理性能」这一件优化下性能');
        expect(stewardScopePieceName(scope, '提升龙芯平台推理性能'))
            .toBe('提升龙芯平台推理性能 · 优化下性能');
    });

    it('动作过长时任务名只保留行名', () => {
        const scope: BubaoScope = {
            phrase: '这些任务',
            action: '重新检查全部依赖版本并补齐单元测试以及性能基准报告然后再汇总',
            rows: [],
        };
        expect(stewardScopePieceName(scope, '提升龙芯平台推理性能'))
            .toBe('提升龙芯平台推理性能');
    });
});
