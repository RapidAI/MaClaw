import { GetBootIntroSoundEnabled, SetBootIntroSoundEnabled } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { publishBootIntroSound } from '../startup/bootIntroSoundSetting';

type BootIntroSoundSettingsCardProps = {
    lang: string;
    /** 开机品牌视频带声音播放。Omitted stays on. */
    enabled: boolean;
    /** Unsaved sound choice. A config echo must not flip the switch back. */
    draftRef?: { current: boolean | null };
    /** The App-level switch setter the publish path moves. */
    onChanged?: (enabled: boolean) => void;
};

/**
 * 设置 → UI 设置 →「开机视频声音」.
 * The switch itself lives in UISettingsPanel's toggle row pattern; this card is
 * extracted because UISettingsPanel sits at its file-size guard — grow this
 * file instead of the panel. The publish wiring (serial queue + draft +
 * localStorage mirror) also lives here for the same reason.
 */
export function BootIntroSoundSettingsCard({ lang, enabled, draftRef, onChanged }: BootIntroSoundSettingsCardProps) {
    const label = localizeText(lang, 'Boot Video Sound', '开机视频声音', '開機影片聲音');
    return (
        <section className="ui-settings-card">
            <label className="ui-settings-toggle">
                <h4>{label}</h4>
                <span className="proxy-settings-switch">
                    <input
                        type="checkbox"
                        role="switch"
                        data-testid="boot-intro-sound-toggle"
                        aria-label={label}
                        checked={enabled}
                        onChange={(event) => {
                            publishBootIntroSound(
                                event.target.checked,
                                draftRef,
                                onChanged,
                                SetBootIntroSoundEnabled,
                                () => GetBootIntroSoundEnabled(),
                            );
                        }}
                    />
                    <span aria-hidden="true" />
                </span>
            </label>
            <p>
                {localizeText(
                    lang,
                    'The startup brand clip plays with its sound. Turn it off to start every pass muted; clicking the clip still turns the sound on for that session.',
                    '开机品牌视频带声音播放。关闭后每次播放都是静音的；点击视频仍可在本次启动时打开声音。',
                    '開機品牌影片帶聲音播放。關閉後每次播放都是靜音的；點擊影片仍可在本次啟動時開啟聲音。',
                )}
            </p>
        </section>
    );
}
