import { describe, expect, it } from 'vitest';
import { extractDesktopBotAuthRequest } from './desktopBotAuthCard';

describe('extractDesktopBotAuthRequest', () => {
    it('extracts GitHub device URL and code without https scheme', () => {
        const msg = 'GitHub 仓库还没建，授权也没有：装上后再走 push 这一步，需要你在 github.com/login/device?user_code=2AD9-F059 确认授权（权限 read:user repo workflow read:org），完事回我一声。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=2AD9-F059',
            code: '2AD9-F059',
        });
    });

    it('extracts GitHub device authorization code when URL is omitted', () => {
        const msg = '另外 GitHub 仓库还没建，授权也没完成，推上去之前需要你在 GitHub 的设备授权页面上用验证码 2AD9-F059 确认授权，确认好了跟我说一声。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=2AD9-F059',
            code: '2AD9-F059',
        });
    });

    it('returns null for ordinary messages without device authorization', () => {
        expect(extractDesktopBotAuthRequest('新版已经装到这条消息里了（钻石迷情-v4.apk）。')).toBeNull();
    });

    it('returns null when authorization is already completed even if URL is echoed', () => {
        expect(
            extractDesktopBotAuthRequest('GitHub 授权已完成（github.com/login/device?user_code=2AD9-F059），现在继续推送代码。'),
        ).toBeNull();
    });

    it('still shows auth card when re-authorization is explicitly required', () => {
        expect(
            extractDesktopBotAuthRequest('之前的授权已经恢复失败，需要重新授权 github.com/login/device?user_code=ABCD-1234。'),
        ).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=ABCD-1234',
            code: 'ABCD-1234',
        });
    });
});
