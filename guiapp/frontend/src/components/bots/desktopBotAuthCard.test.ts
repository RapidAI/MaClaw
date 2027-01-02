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

    it('extracts bare device code after github.com/login/device and prefills user_code query', () => {
        const msg = '代码和测试都已经在 GitHub 上了，就差自动构建那一份配置。GitHub 那边还差你点一下：打开 github.com/login/device，输入 A32E-19D0 确认授权（约 15 分钟内有效），授权范围是 repo 和 workflow。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=A32E-19D0',
            code: 'A32E-19D0',
        });
    });

    it('supports all-digit GitHub device codes while ignoring dates and uppercase prose', () => {
        const msg = '2027-0102 AUTO-TEST 检查结果：打开 `github.com/login/device`，输入 3829-4017 确认授权。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=3829-4017',
            code: '3829-4017',
        });
    });

    it('strips trailing Markdown backticks from device URLs', () => {
        const msg = '请打开 `https://github.com/login/device?user_code=0B97-5981` 完成授权。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=0B97-5981',
            code: '0B97-5981',
        });
    });

    it('prefers the latest code/URL when an expired code is quoted before the new one', () => {
        const msg = '之前的授权码 2C6B-CF65 已过期，请打开 github.com/login/device 输入 A32E-19D0 确认授权。';
        expect(extractDesktopBotAuthRequest(msg)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=A32E-19D0',
            code: 'A32E-19D0',
        });
        const msg2 = '旧链接 github.com/login/device?user_code=2C6B-CF65 已失效，请用新链接 github.com/login/device?user_code=3F51-03C4。';
        expect(extractDesktopBotAuthRequest(msg2)).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device?user_code=3F51-03C4',
            code: '3F51-03C4',
        });
    });

    it('does not misread middle segments of an uppercase UUID as a device code', () => {
        const req = extractDesktopBotAuthRequest(
            '请打开 https://github.com/login/device 完成授权（追踪单号 F47AC10B-58CC-4372-A567-0E02B2C3D479）',
        );
        expect(req).toEqual({
            service: 'GitHub',
            url: 'https://github.com/login/device',
            code: '',
        });
    });
});
