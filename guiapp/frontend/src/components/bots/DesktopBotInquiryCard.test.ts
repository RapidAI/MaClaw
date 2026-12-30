import { describe, expect, it } from 'vitest';
import { extractHostAskOptions } from './DesktopBotInquiryCard';

describe('extractHostAskOptions', () => {
    it('extracts standard host-formatted A/B options and strips the terminal footer', () => {
        const text = [
            'v1.0.1 的 Release 要现在发吗？我可以直接打 v1.0.1 tag 并把已构建的 Android APK 传上去。',
            'A. 发 v1.0.1 Release（上传 Android APK）',
            'B. 先别发，等改完 CI 再一起发',
            '请输入：选项字母或内容',
        ].join('\n');
        const res = extractHostAskOptions(text);
        expect(res).toEqual({
            bodyBefore: 'v1.0.1 的 Release 要现在发吗？我可以直接打 v1.0.1 tag 并把已构建的 Android APK 传上去。',
            question: '',
            options: ['发 v1.0.1 Release（上传 Android APK）', '先别发，等改完 CI 再一起发'],
            allowMultiple: false,
        });
    });

    it('extracts reminder outbox inline options', () => {
        const text = '这一步需要你在当前桌面的浏览器里完成登录或验证。\n可回复的选项：A. 我已完成这一步，请继续 / B. 这一步我过不去，请帮我换个方式';
        const res = extractHostAskOptions(text);
        expect(res).toEqual({
            bodyBefore: '这一步需要你在当前桌面的浏览器里完成登录或验证。',
            question: '',
            options: ['我已完成这一步，请继续', '这一步我过不去，请帮我换个方式'],
            allowMultiple: false,
        });
    });

    it('does not match ordinary numbered prose without host option footer', () => {
        expect(extractHostAskOptions('A. 第一点\nB. 第二点\n以上就是总结。')).toBeNull();
    });
});
