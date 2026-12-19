import { describe, expect, it } from 'vitest';
import { defaultTaskDraft, withMachine, withTaskCodingModel, withTaskModel, withTaskType } from '../taskDraft';
import {
    assignmentForTaskType,
    codingUsesAssignment,
    effectiveCodingAssignment,
    codingChipSuffix,
    newTaskModelChipValue,
    withCodingAssignment,
    taskModelCatalogFromPanel,
    listedModelsWithCurrent,
    taskModelPairEqual,
    taskModelPairIdentical,
    taskModelSamePair,
} from '../taskModelChoice';

describe('taskModelChoice', () => {
    it('treats official capability bands as the same model', () => {
        expect(taskModelPairEqual('hub', 'mid', 'hub', 'official-mid')).toBe(true);
        expect(taskModelPairEqual('hub', 'mid', 'other', 'official-mid')).toBe(false);
        expect(taskModelPairEqual('local', 'coder', 'local', 'other')).toBe(false);
        expect(listedModelsWithCurrent(['auto', 'low', 'mid', 'high'], 'official-mid')).toEqual(['auto', 'low', 'mid', 'high']);
        expect(listedModelsWithCurrent(['auto', 'low', 'mid', 'high'], 'custom-x')[0]).toBe('custom-x');
    });

    it('treats only a case-folded exact pair as the identical pair the advisor needs', () => {
        // The backend compares the materialized pair with strings.EqualFold,
        // so a pair that differs only in case IS the same model to it.
        expect(taskModelPairIdentical('local', 'GPT-4o', 'local', 'gpt-4o')).toBe(true);
        expect(taskModelPairIdentical('local', 'gpt-4o', 'local', 'gpt-4o')).toBe(true);
        // No band tolerance: two models of one family are two models.
        expect(taskModelPairIdentical('hub', 'mid', 'hub', 'official-mid')).toBe(false);
        expect(taskModelPairIdentical('hub', 'official-mid', 'hub', 'official-mid')).toBe(true);
        // A different provider profile is a different pair, even on one brand.
        expect(taskModelPairIdentical('other', 'gpt-4o', 'local', 'gpt-4o')).toBe(false);
        // An empty side is never a match.
        expect(taskModelPairIdentical('local', '', 'local', 'gpt-4o')).toBe(false);
        expect(taskModelPairIdentical('', 'gpt-4o', 'local', 'gpt-4o')).toBe(false);
    });

    it('compares the endpoint first, the way the backend compares the materialized pair', () => {
        // Two different provider profiles can point at the same endpoint.
        // Only the endpoint tells the backend they are one model, so the menu
        // must not call them different models.
        expect(taskModelSamePair('https://api.x/v1', 'profile-a', 'gpt-4o', 'https://api.x/v1', 'profile-b', 'gpt-4o')).toBe(true);
        // The same profile id with a different endpoint is a different pair.
        expect(taskModelSamePair('https://api.x/v1', 'profile-a', 'gpt-4o', 'https://api.y/v1', 'profile-a', 'gpt-4o')).toBe(false);
        // The same endpoint with a different model is a different pair.
        expect(taskModelSamePair('https://api.x/v1', 'profile-a', 'gpt-4o', 'https://api.x/v1', 'profile-a', 'gpt-4o-mini')).toBe(false);
        // Without an endpoint the provider profile id is the identity.
        expect(taskModelSamePair('', 'profile-a', 'gpt-4o', '', 'profile-a', 'gpt-4o')).toBe(true);
        expect(taskModelSamePair('', 'profile-a', 'gpt-4o', '', 'profile-b', 'gpt-4o')).toBe(false);
        // A profile with no URL falls back to the profile id on BOTH sides,
        // so the comparison stays on one identity instead of mixing an
        // endpoint with an id.
        expect(taskModelSamePair('', 'profile-a', 'gpt-4o', 'https://api.x/v1', 'profile-a', 'gpt-4o')).toBe(true);
    });

    it('reads the panel snapshot and follows the row for the task type', () => {
        const catalog = taskModelCatalogFromPanel({
            providers: [{ id: 'devin', name: 'Devin', model: 'swe-2-max', is_hub_service: true }],
            assistant: { provider_id: 'devin', provider_name: 'Devin', model: 'swe-2-max' },
            coding: { provider_id: 'local', provider_name: 'Local', model: 'coder' },
        });
        expect(assignmentForTaskType(catalog, 'chat')?.model).toBe('swe-2-max');
        expect(assignmentForTaskType(catalog, 'coding')?.providerName).toBe('Local');
        expect(catalog.providers[0]?.isHubService).toBe(true);
    });

    it('labels a follow, a pin, and a remote lock', () => {
        const providers = [{ id: 'devin', name: 'Devin' }];
        const assignment = { providerId: 'devin', providerName: 'Devin', model: 'swe-2-max' };
        expect(newTaskModelChipValue(defaultTaskDraft(), providers, assignment)).toEqual({
            text: 'Devin · swe-2-max',
            pinned: false,
            remote: false,
        });
        expect(newTaskModelChipValue(withTaskModel(defaultTaskDraft(), 'devin', 'other'), providers, assignment).pinned).toBe(true);
        expect(newTaskModelChipValue(withMachine(defaultTaskDraft(), { grantId: 'g', machineName: 'office' }), providers, assignment).remote).toBe(true);
    });

    it('reads an explicit coding assignment and keeps a follow on one chip', () => {
        const catalog = taskModelCatalogFromPanel({
            providers: [
                { id: 'local', name: 'Local' },
                { id: 'devin', name: 'Devin' },
            ],
            assistant: { provider_id: 'devin', provider_name: 'Devin', model: 'swe-2-max' },
            // 编码 is the implement summary; 审查 is the pinned coding row.
            coding: { provider_id: 'devin', provider_name: 'Devin', model: 'coder-model' },
            profiles: {
                coding: { provider_id: 'local', model: 'review-model' },
                coding_implement: { provider_id: 'devin', model: 'coder-model' },
            },
        });
        expect(catalog.codingImplement).toEqual({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'coder-model',
        });
        expect(taskModelCatalogFromPanel({
            providers: [{ id: 'local', name: 'Local' }],
            profiles: { coding_implement: { provider_id: 'local' } },
        }).codingImplement).toBeNull();

        const codingDraft = withTaskType(defaultTaskDraft(), 'coding');
        // 使用模型分配 is checked while the coding pin is empty, whatever the
        // review slot does.
        expect(codingUsesAssignment(codingDraft)).toBe(true);
        expect(codingUsesAssignment(withTaskCodingModel(codingDraft, 'local', 'other-coder'))).toBe(false);
        // The coding base ignores the review pin: upgrading review cannot
        // drag the coding model.
        expect(effectiveCodingAssignment(catalog)).toEqual({
            providerId: 'devin',
            providerName: 'Devin',
            model: 'coder-model',
        });
        const followed = newTaskModelChipValue(codingDraft, catalog.providers, catalog.coding, effectiveCodingAssignment(catalog));
        // Coding leads the chip (2026-12-20): the task's own turns run on it.
        expect(followed).toEqual({
            text: 'Devin · coder-model · Local · review-model',
            pinned: false,
            remote: false,
        });
        expect(withCodingAssignment(codingDraft)).toEqual(withTaskCodingModel(codingDraft, '', ''));

        const samePin = withTaskCodingModel(codingDraft, 'devin', 'coder-model');
        const collapsed = newTaskModelChipValue(samePin, catalog.providers, catalog.coding, effectiveCodingAssignment(catalog));
        expect(collapsed.pinned).toBe(true);
        expect(collapsed.text).toBe('Devin · coder-model · Local · review-model');

        const distinct = withTaskCodingModel(codingDraft, 'local', 'other-coder');
        const both = newTaskModelChipValue(distinct, catalog.providers, catalog.coding, effectiveCodingAssignment(catalog));
        expect(both.pinned).toBe(true);
        expect(both.text).toBe('other-coder · Local · review-model');
        expect(codingChipSuffix('devin', '', 'coder-model', 'local')).toBe('devin · coder-model');
        expect(codingChipSuffix('local', '', 'other-coder', 'local')).toBe('other-coder');
    });
});
