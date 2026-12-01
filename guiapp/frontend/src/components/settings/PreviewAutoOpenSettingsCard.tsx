import { localizeText } from '../../i18n';

type PreviewAutoOpenSettingsCardProps = {
    lang: string;
    /** 任务写文件后预览窗格自动弹出。Omitted stays on. */
    enabled: boolean;
    onToggle: (enabled: boolean) => void;
};

/**
 * 设置 → UI 设置 →「预览窗口自动弹出」.
 * The switch itself lives in UISettingsPanel's toggle row pattern; this card is
 * extracted because UISettingsPanel sits at its file-size guard — grow this
 * file instead of the panel.
 */
export function PreviewAutoOpenSettingsCard({ lang, enabled, onToggle }: PreviewAutoOpenSettingsCardProps) {
    const label = localizeText(lang, 'Preview Auto-Open', '预览窗口自动弹出', '預覽視窗自動彈出');
    return (
        <section className="ui-settings-card">
            <label className="ui-settings-toggle">
                <h4>{label}</h4>
                <span className="proxy-settings-switch">
                    <input
                        type="checkbox"
                        role="switch"
                        data-testid="preview-auto-open-toggle"
                        aria-label={label}
                        checked={enabled}
                        onChange={(event) => onToggle(event.target.checked)}
                    />
                    <span aria-hidden="true" />
                </span>
            </label>
            <p>
                {localizeText(
                    lang,
                    'This switch only controls automatic diff preview. Turn it off and source or other file diffs no longer open the pane; they stay as tabs for the next manual open. Web pages and images still open and stay on screen. A later diff does not replace the page or image you are looking at, and an open pane does not jump to another source file.',
                    '这个开关只控制差异对比的自动预览。关闭后，源代码和其它文件的 diff 不再自动弹出，仍会记成标签，下次手动打开时可见。网页和图片不受影响，仍会打开并显示。之后的 diff 不会把正在看的网页或图片换掉，预览已经打开时也不会自动切到别的源文件。',
                    '這個開關只控制差異對比的自動預覽。關閉後，原始碼和其它檔案的 diff 不再自動彈出，仍會記成索引標籤，下次手動開啟時可見。網頁和圖片不受影響，仍會開啟並顯示。之後的 diff 不會把正在看的網頁或圖片換掉，預覽已經開啟時也不會自動切到別的原始檔。',
                )}
            </p>
        </section>
    );
}
