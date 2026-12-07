// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';

import { promptCallerName } from '../botLocalAccess';

describe('the local access question names the caller', () => {
    it('names the cloud agent and its instance', () => {
        const zh = promptCallerName({ bot_name: '夜间巡检', caller: 'cloud-agent' }, 'zh-Hans');
        expect(zh).toContain('云端 Agent');
        expect(zh).toContain('夜间巡检');
    });

    it('keeps the MBot name for the MBot', () => {
        expect(promptCallerName({ bot_name: '研究助手', caller: 'mbot' }, 'zh-Hans')).toBe('研究助手');
        expect(promptCallerName({ bot_name: '研究助手' }, 'zh-Hans')).toBe('研究助手');
        expect(promptCallerName(null, 'zh-Hans')).toBe('MBot');
    });

    it('names the cloud agent even without an instance name', () => {
        expect(promptCallerName({ caller: 'cloud-agent' }, 'zh-Hans')).toContain('云端 Agent');
    });
});
