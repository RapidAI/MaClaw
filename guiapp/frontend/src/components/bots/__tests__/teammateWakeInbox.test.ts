import { beforeEach, describe, expect, it } from 'vitest';
import { createTeammateWakeRequestID, isTeammateWakeRequestID, publishTeammateWakeReply, takeTeammateWakeReplies } from '../teammateWakeInbox';

describe('teammateWakeInbox', () => {
    beforeEach(() => {
        localStorage.clear();
    });

    it('recognizes only teammate wake request ids', () => {
        expect(isTeammateWakeRequestID(createTeammateWakeRequestID())).toBe(true);
        expect(isTeammateWakeRequestID('teammate-wake-abc')).toBe(true);
        expect(isTeammateWakeRequestID('desktop-ai-1')).toBe(false);
        expect(isTeammateWakeRequestID('')).toBe(false);
        expect(isTeammateWakeRequestID(undefined)).toBe(false);
    });

    it('keeps one reply per request and drains it once', () => {
        publishTeammateWakeReply({ requestId: 'teammate-wake-1', text: '京东这组有重复任务' });
        publishTeammateWakeReply({ requestId: 'teammate-wake-1', text: '京东这组有重复任务' });
        publishTeammateWakeReply({ requestId: 'teammate-wake-2', text: '' });
        const taken = takeTeammateWakeReplies();
        expect(taken).toEqual([{ requestId: 'teammate-wake-1', text: '京东这组有重复任务' }]);
        expect(takeTeammateWakeReplies()).toEqual([]);
    });
});
