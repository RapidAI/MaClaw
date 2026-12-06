import { describe, expect, it } from 'vitest';
import { pluginCatalogControls, pluginCatalogHashMessage, pluginTrustMessage } from './pluginCatalog';

describe('pluginCatalogControls', () => {
    it('shows buy only for an unowned row that is not free, and install for free, owned, or enterprise rows', () => {
        expect(pluginCatalogControls({ id: 'paid', name: 'Paid', pricing: 'paid', owned: false })).toEqual({ buy: true, install: false });
        expect(pluginCatalogControls({ id: 'sub', name: 'Sub', pricing: 'subscription', owned: false })).toEqual({ buy: true, install: false });
        expect(pluginCatalogControls({ id: 'free', name: 'Free', pricing: 'free', owned: false })).toEqual({ buy: false, install: true });
        expect(pluginCatalogControls({ id: 'owned', name: 'Owned', pricing: 'paid', owned: true })).toEqual({ buy: false, install: true });
        expect(pluginCatalogControls({ id: 'ent', name: 'Ent', pricing: 'freemium', owned: false, enterpriseAuthorized: true })).toEqual({ buy: false, install: true });
    });
});

describe('pluginTrustMessage', () => {
    it('lists basic and advanced permissions and says the person accepts the risk', () => {
        const text = pluginTrustMessage('abc123', ['tool.deny', 'prompt.append']);
        expect(text).toContain('将编译并运行这份源码');
        expect(text).toContain('这台电脑上的人接受风险');
        expect(text).toContain('源码哈希：abc123');
        expect(text).toContain('注册工具');
        expect(text).toContain('观察者 hook');
        expect(text).toContain('可选预览界面');
        expect(text).toContain('tool.deny');
        expect(text).toContain('prompt.append');
    });
});

describe('pluginCatalogHashMessage', () => {
    it('names the hash and does not ask the person to accept local risk', () => {
        const text = pluginCatalogHashMessage('abc123hash');
        expect(text).toContain('abc123hash');
        expect(text).not.toContain('将编译并运行这份源码');
        expect(text).not.toContain('这台电脑上的人接受风险');
    });
});
