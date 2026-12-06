import { describe, expect, it } from 'vitest';
import { render } from '@testing-library/react';
import { BotSaidInline } from './BotSaidInline';
import type { SaidItem } from './botCollab';

const bots = [
    { id: 'b1', title: '小模型训练' },
    { id: 'b2', title: '小助手' },
];
const lookOf = () => ({ color: '#000', shape: 'circle' as const });

function say(partial: Partial<SaidItem>): SaidItem {
    return { id: 'n1', kind: 'say', target: 'human', from: 'b1', text: '你好', created_at: '2026-12-05T08:16:00Z', ...partial } as SaidItem;
}

describe('BotSaidInline attribution', () => {
    it('hides the name/avatar header for the chat’s own bot', () => {
        // One-on-one: the whole window already says who is speaking.
        const view = render(<BotSaidInline items={[say({})]} bots={bots} lookOf={lookOf} selfId="b1" />);
        expect(view.container.querySelector('.bot-said__who')).toBeNull();
        expect(view.container.textContent).toContain('你好');
    });
    it('keeps the header for a teammate speaking in the primary bot’s chat', () => {
        const view = render(<BotSaidInline items={[say({ from: 'b2' })]} bots={bots} lookOf={lookOf} selfId="b1" />);
        expect(view.container.querySelector('.bot-said__who')).not.toBeNull();
        expect(view.container.querySelector('.bot-said__who')?.textContent).toContain('小助手');
    });
    it('keeps the header when no selfId is given', () => {
        const view = render(<BotSaidInline items={[say({})]} bots={bots} lookOf={lookOf} />);
        expect(view.container.querySelector('.bot-said__who')).not.toBeNull();
    });
});

describe('BotSaidInline file label', () => {
    it('drops the 「文件：…」 label bubble when the document renders as a card', () => {
        // 2026-12-05: 「文件：ensemble.py（5 KB）」 repeated the artifact card
        // right under it. A document is always visible in the card, so its
        // label is noise from the start.
        const view = render(
            <BotSaidInline
                items={[say({ text: '文件：ensemble.py（5 KB）', files: [{ name: 'ensemble.py', mime: 'text/x-python' }] as never })]}
                bots={bots}
                lookOf={lookOf}
                selfId="b1"
            />,
        );
        expect(view.container.textContent).not.toContain('文件：ensemble.py');
    });
    it('keeps real text that is more than the file label', () => {
        const view = render(
            <BotSaidInline
                items={[say({ text: '这是合并脚本，直接跑就行。\n文件：ensemble.py（5 KB）', files: [{ name: 'ensemble.py' }] as never })]}
                bots={bots}
                lookOf={lookOf}
                selfId="b1"
            />,
        );
        expect(view.container.textContent).toContain('这是合并脚本');
    });
});
