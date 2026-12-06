import { describe, expect, it } from 'vitest';
import { deliveryAnswering } from './desktopBotResultStore';

describe('deliveryAnswering', () => {
    it('names the run request in the person own words when it is an earlier message', () => {
        const out = deliveryAnswering('泡一杯绿茶，水温80度。', '怎么泡茶', [
            { role: 'user', content: '怎么泡茶', requestId: 'req-1' },
            { role: 'assistant', content: '' },
            { role: 'user', content: '今天天气怎样？', requestId: 'req-2' },
        ], 'req-1');
        expect(out).toBe('「怎么泡茶」\n泡一杯绿茶，水温80度。');
    });
    it('stays plain when the result answers the latest message', () => {
        expect(deliveryAnswering('晴，25度。', '今天天气怎样？', [
            { role: 'user', content: '今天天气怎样？', requestId: 'req-2' },
            { role: 'assistant', content: '' },
        ], 'req-2')).toBe('晴，25度。');
    });
    it('never shows the host rewording of the request', () => {
        // 2026-12-06, Bot 4 的 CSDN 综述：结果由别处发起，聊天里只留下宿主改写
        // 过的任务说明（「从 Hugging Face 的热门论文中挑选一篇…」），本人从未写过
        // 这句话，不该出现在他的气泡里。
        const hostTask = '从 Hugging Face 的热门论文中挑选一篇（选当下最热门的一篇），围绕它写一篇带插图的图文综述，并发布到 CSDN。';
        const out = deliveryAnswering('做成了。\n已发布《综述》 https://blog.csdn.net/znsoft/article/details/171927537', hostTask, [
            { role: 'user', content: '从hugging face 找一篇热门论文，做成图文综述后，发到csdn', requestId: 'req-gui' },
        ], 'retry-other-client');
        expect(out).toBe('做成了。\n已发布《综述》 https://blog.csdn.net/znsoft/article/details/171927537');
        expect(out).not.toContain('Hugging Face');
    });
    it('stays plain without a task', () => {
        expect(deliveryAnswering('done', '', [{ role: 'user', content: 'x' }])).toBe('done');
    });
    it('does not quote the hand-back control instruction as the request', () => {
        const handBack = '我已经在桌面上完成了需要我做的操作（登录/验证），桌面交还给你，请继续刚才的任务。';
        expect(deliveryAnswering('做成了。\n已发布《真实世界，一键变仿真》', handBack, [
            { role: 'user', content: '我按这个做。' },
        ])).toBe('做成了。\n已发布《真实世界，一键变仿真》');
    });
    it('does not quote an automatic hand-back resume instruction', () => {
        const resume = '页面已显示登录成功，桌面已自动交还给你，请沿用这个登录状态继续刚才的任务；不要重新打开或刷新页面。做完后用你自己的话给用户一句结果。';
        expect(deliveryAnswering('做成了。', resume, [
            { role: 'user', content: '发小红书' },
        ])).toBe('做成了。');
    });
    it('does not quote the confirm protocol sentence', () => {
        const confirm = '安排已确认。请按你上一条安排执行。做完、失败或需要我时，在对话里告诉我。';
        expect(deliveryAnswering('已经买好。', confirm, [
            { role: 'user', content: '帮我买一杯咖啡' },
        ])).toBe('已经买好。');
    });
    it('does not quote a saved-secret resume or a typed continue label', () => {
        expect(deliveryAnswering('登录好了。', '已在本机保存 XIAOHONGSHU_PASSWORD。', [
            { role: 'user', content: '发小红书' },
        ])).toBe('登录好了。');
        expect(deliveryAnswering('发好了。', '验证完成，继续', [
            { role: 'user', content: '发小红书' },
        ])).toBe('发好了。');
    });
    it('never quotes a machine-injected instruction brief', () => {
        // The long-job outcome brief leaked into the chat as a 「…」 quote
        // above the bot's answer (2026-12-05, 小模型训练). It is control
        // text no person ever typed.
        const brief = '这一轮是后台任务的完成汇报，不是新任务。不要把日志原文贴给这个人。 用一条消息说明：成没成、关键结果';
        expect(deliveryAnswering('要不要把 COLD 的训练集也混进训练数据？', brief, [
            { role: 'user', content: '任务还在跑吗？' },
        ])).toBe('要不要把 COLD 的训练集也混进训练数据？');
        const sweep = '这一轮是后台长任务的定时巡查，没有人在等一句套话。';
        expect(deliveryAnswering('还在传，进度 45%。', sweep, [
            { role: 'user', content: '怎么样了' },
        ])).toBe('还在传，进度 45%。');
        const cont = '这不是新任务。上一步已经做成。继续做下一步改进：补测试。';
        expect(deliveryAnswering('补完了。', cont, [
            { role: 'user', content: '写个游戏' },
        ])).toBe('补完了。');
    });
    it('never quotes a command as the request', () => {
        // A timer's own round carries the action it was set up with, and
        // that action holds the ssh line, the key path and the working
        // directory (2026-12-06, 小模型训练). Quoting it put all of it in the
        // chat, above the sentence the model wrote.
        const action = '检查 macmini 上的硬负样本重训实验：ssh -o StrictHostKeyChecking=no -i ~/.ssh/id_ed25519 -p 99 znsoft@home.rapidai.tech';
        expect(deliveryAnswering('我看了下，还在跑。', action, [
            { role: 'user', content: '训练怎么样了？' },
        ])).toBe('我看了下，还在跑。');
    });
    it('still quotes a real request the person wrote in this chat', () => {
        expect(deliveryAnswering('做完了。', '帮我整理桌面上的文件', [
            { role: 'user', content: '帮我整理桌面上的文件', requestId: 'req-files' },
            { role: 'user', content: '今天天气怎样？', requestId: 'req-weather' },
        ], 'req-files')).toBe('「帮我整理桌面上的文件」\n做完了。');
    });
    // The production transcript keeps the durable client message id on the
    // run's bubble - it is the idempotency key Hub and MaClawSrv use - and
    // not on the person's own row, so the request is the user line that
    // bubble answers (2026-12-06).
    it('names the request in the person own words from the turn bubble', () => {
        const out = deliveryAnswering('泡一杯绿茶，水温80度。', '怎么泡茶', [
            { id: 'u1', role: 'user', content: '怎么泡茶' },
            { id: 'a1', role: 'assistant', content: '', requestId: 'req-1' },
            { id: 'u2', role: 'user', content: '今天天气怎样？' },
        ], 'req-1');
        expect(out).toBe('「怎么泡茶」\n泡一杯绿茶，水温80度。');
    });
    it('stays plain when the turn bubble answers the latest message', () => {
        const out = deliveryAnswering('晴，25度。', '今天天气怎样？', [
            { id: 'u1', role: 'user', content: '今天天气怎样？' },
            { id: 'a1', role: 'assistant', content: '', requestId: 'req-2' },
        ], 'req-2');
        expect(out).toBe('晴，25度。');
    });
    it('does not borrow another turn words for a request without its own line', () => {
        // A request the person queued has no line of its own in this chat
        // yet; the earlier words are not theirs for this turn.
        const out = deliveryAnswering('做完了。', '发小红书', [
            { id: 'u1', role: 'user', content: '帮我整理文件' },
            { id: 'a1', role: 'assistant', content: '', requestId: 'req-1' },
            { id: 'a2', role: 'assistant', content: '', requestId: 'req-2' },
        ], 'req-2');
        expect(out).toBe('做完了。');
    });
    it('reads the request past the turn own ack bubble', () => {
        const out = deliveryAnswering('做完了。', '帮我整理文件', [
            { id: 'u1', role: 'user', content: '帮我整理文件' },
            { id: 'a1', role: 'assistant', content: '我先看一下。', ack: true },
            { id: 'a2', role: 'assistant', content: '', requestId: 'req-1' },
            { id: 'u2', role: 'user', content: '今天天气怎样？' },
        ], 'req-1');
        expect(out).toBe('「帮我整理文件」\n做完了。');
    });
});
