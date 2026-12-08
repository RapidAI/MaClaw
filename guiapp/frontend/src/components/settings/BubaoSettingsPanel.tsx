import { useEffect, useState } from 'react';
import { corelib } from '../../../wailsjs/go/models';
import { localizeText } from '../../i18n';

type BubaoSettingsPanelProps = {
    config: corelib.AppConfig | null;
    lang: string;
    saveRemoteConfigField: (patch: Record<string, any>) => void;
};

/** 没设置时用几次：两轮够修掉一次手滑，不至于把时间全烧在同一个坑上。 */
const DEFAULT_RETRY_LIMIT = 2;
/** 上限：每一轮都是任务真跑一遍，次数得小。 */
const MAX_RETRY_LIMIT = 10;

/** 布宝设置。
 *
 * 两张卡：外观（标题栏宠物动画）和任务照看（异常失败后的自动重试）。
 * 开关直接读写 config 里对应的键，保存走 saveRemoteConfigField（乐观更新
 * + PatchConfigFields），输入框保留本地 draft 以免逐字保存。
 */
export const BubaoSettingsPanel = ({ config, lang, saveRemoteConfigField }: BubaoSettingsPanelProps) => {
    const stored = (config as any)?.bubao_retry_limit;
    // 0 是有意义的答案（不自动重试），null 才是没设置。
    const limit = typeof stored === 'number' && Number.isFinite(stored) ? stored : DEFAULT_RETRY_LIMIT;
    const [draft, setDraft] = useState<string>(String(limit));

    // 配置从别处改回来时（同步、切换面板），输入框跟着走。
    useEffect(() => {
        setDraft(String(limit));
    }, [limit]);

    // 标题栏宠物动画：null（没设置）与 true 都是动，显式 false 才是静止。
    const titlePetAnimated = (config as any)?.bubao_title_pet_animated !== false;

    const commit = (raw: string) => {
        const parsed = Number(raw);
        const next = Number.isFinite(parsed)
            ? Math.max(0, Math.min(MAX_RETRY_LIMIT, Math.round(parsed)))
            : DEFAULT_RETRY_LIMIT;
        setDraft(String(next));
        saveRemoteConfigField({ bubao_retry_limit: next });
    };

    return (
        <div className="settings-panel bubao-settings-panel">
            <header className="settings-panel-header">
                <div>
                    <h3 className="settings-panel-title">{localizeText(lang, 'Bubao', '布宝', '布寶')}</h3>
                    <p className="settings-panel-desc">
                        {localizeText(
                            lang,
                            'Hand a task out, and Bubao watches it for you: appearance and how it reacts to a failure live here.',
                            '把活交待出去，布宝替你盯着；它的外观和失败后的处置都在这里设置。',
                            '把活交待出去，布寶替你盯著；它的外觀和失敗後的處置都在這裡設定。',
                        )}
                    </p>
                </div>
            </header>
            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Appearance', '外观', '外觀')}</h4>
                    <p>{localizeText(lang, 'The mascot on the Bubao workbench title bar.', '布宝工作台标题栏上的形象。', '布寶工作臺標題欄上的形象。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-title-pet-animated">{localizeText(lang, 'Pet Animation', '宠物动画', '寵物動畫')}</label></h5>
                        <p>{localizeText(lang, 'When on, the title-bar pet walks along the bar; when off it stays a still portrait.', '开启时，标题栏的宠物会在标题栏里走动；关闭后只显示一个静止的宠物形象。', '開啟時，標題欄的寵物會在標題欄裡走動；關閉後只顯示一個靜止的寵物形象。')}</p>
                    </div>
                    <label className="proxy-settings-switch">
                        <input
                            id="bubao-title-pet-animated"
                            type="checkbox"
                            role="switch"
                            data-testid="bubao-title-pet-animated"
                            checked={titlePetAnimated}
                            onChange={(event) => saveRemoteConfigField({ bubao_title_pet_animated: event.target.checked })}
                        />
                        <span aria-hidden="true" />
                    </label>
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'The global pet motion switches in Settings → Pet also apply: with motion disabled there, every pet surface stays still.',
                            '同时遵循 设置 → 宠物 的动作动画总开关：那里关闭后，任何位置的宠物都不会动。',
                            '同時遵循 設定 → 寵物 的動作動畫總開關：那裡關閉後，任何位置的寵物都不會動。',
                        )}
                    </span>
                </div>
            </section>

            <section className="bubao-settings-card">
                <header className="bubao-settings-card-head">
                    <h4>{localizeText(lang, 'Task Care', '任务照看', '任務照看')}</h4>
                    <p>{localizeText(lang, 'What Bubao does when a task it handed out fails or stalls.', '布宝交待出去的任务失败或停滞时的处理方式。', '布寶交待出去的任務失敗或停滯時的處理方式。')}</p>
                </header>
                <div className="bubao-setting-row">
                    <div className="bubao-setting-copy">
                        <h5><label htmlFor="bubao-retry-limit">{localizeText(lang, 'Automatic Retries', '自动重试次数', '自動重試次數')}</label></h5>
                        <p>{localizeText(lang, 'Each retry is a real run of the task; 0 turns the automatic retry off.', '每一轮重试都是任务真跑一遍；0 表示不自动重试。', '每一輪重試都是任務真跑一遍；0 表示不自動重試。')}</p>
                    </div>
                    <input
                        id="bubao-retry-limit"
                        className="form-input bubao-settings-number"
                        data-testid="bubao-retry-limit"
                        type="number"
                        min={0}
                        max={MAX_RETRY_LIMIT}
                        step={1}
                        value={draft}
                        onChange={(e) => setDraft(e.target.value)}
                        onBlur={(e) => commit(e.target.value)}
                        title={localizeText(
                            lang,
                            'How many times Bubao retries a task that failed or stalled. 0 turns the automatic retry off: the failure is reported straight away.',
                            '任务失败或停滞后，布宝自动重试几次。设为 0 表示不自动重试，失败直接报告。',
                            '任務失敗或停滯後，布寶自動重試幾次。設為 0 表示不自動重試，失敗直接報告。',
                        )}
                    />
                </div>
                <div className="bubao-settings-help-row">
                    <span>
                        {localizeText(
                            lang,
                            'Bubao watches the tasks it handed out. When one fails or stalls it retries on its own; once the retries are used up it reports the problem and asks you to take over the task yourself. The intermediate retries are not reported.',
                            '布宝会盯着自己交待出去的任务。任务失败或停滞时它自己重试；次数用完后，它会报告问题并请你亲自接管这个任务。中间的重试不会打扰你。',
                            '布寶會盯著自己交待出去的任務。任務失敗或停滯時它自己重試；次數用完後，它會報告問題並請你親自接管這個任務。中間的重試不會打擾你。',
                        )}
                    </span>
                </div>
            </section>
        </div>
    );
};
