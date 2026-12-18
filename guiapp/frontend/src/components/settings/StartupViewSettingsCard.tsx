import { GetStartupView, SetStartupView } from '../../../wailsjs/go/main/App';
import { localizeText } from '../../i18n';
import { STARTUP_VIEW_BUBAO_WORKBENCH, STARTUP_VIEW_NEW_TASK, publishStartupView } from '../startup/startupViewSetting';

type StartupViewSettingsCardProps = {
    lang: string;
    /** 启动界面选择：新任务创建页（默认）或布宝工作台。 */
    view: string;
    /** Unsaved choice. A config echo must not move the radio back. */
    draftRef?: { current: string | null };
    /** The App-level choice setter the publish path moves. */
    onChanged?: (view: string) => void;
};

/**
 * 设置 → UI 设置 →「启动界面」.
 * The radio pair lives in its own card because UISettingsPanel sits at its
 * file-size guard — grow this file instead of the panel. The publish wiring
 * (serial queue + draft) lives in startupViewSetting.ts for the same reason.
 */
export function StartupViewSettingsCard({ lang, view, draftRef, onChanged }: StartupViewSettingsCardProps) {
    const legend = localizeText(lang, 'Startup View', '启动界面', '啟動介面');
    const options: Array<{ id: string; label: string; description: string }> = [
        {
            id: STARTUP_VIEW_NEW_TASK,
            label: localizeText(lang, 'New Task', '新任务', '新任務'),
            description: localizeText(
                lang,
                'Open on the new-task creation page. A restored conversation stays reachable from its task tab.',
                '启动时显示新任务创建页。恢复的会话仍在它的任务页签里，点开即可回去。',
                '啟動時顯示新任務建立頁。恢復的會話仍在它的任務頁簽裡，點開即可回去。',
            ),
        },
        {
            id: STARTUP_VIEW_BUBAO_WORKBENCH,
            label: localizeText(lang, 'Bubao Workbench', '布宝工作台', '布寶工作台'),
            description: localizeText(
                lang,
                'Open on the Bubao workbench, with the assistant panel underneath.',
                '启动时显示布宝工作台，助手面板在工作台底下。',
                '啟動時顯示布寶工作台，助手面板在工作台底下。',
            ),
        },
    ];
    return (
        <section className="ui-settings-card">
            <h4>{legend}</h4>
            <div className="ui-font-grid" role="radiogroup" aria-label={legend}>
                {options.map((option) => {
                    const selected = view === option.id;
                    return (
                        <label
                            key={option.id}
                            className="ui-font-card"
                            data-selected={selected ? "true" : undefined}
                            data-testid={`startup-view-option-${option.id}`}
                        >
                            <input
                                type="radio"
                                name="startup-view"
                                checked={selected}
                                onChange={() => {
                                    publishStartupView(
                                        option.id,
                                        draftRef,
                                        onChanged,
                                        SetStartupView,
                                        () => GetStartupView(),
                                    );
                                }}
                                onClick={() => {
                                    // change does not fire when this card is
                                    // already selected. A failed save leaves it
                                    // selected, so the same choice must retry.
                                    if (selected) {
                                        publishStartupView(
                                            option.id,
                                            draftRef,
                                            onChanged,
                                            SetStartupView,
                                            () => GetStartupView(),
                                        );
                                    }
                                }}
                            />
                            <span className="ui-font-card__title">{option.label}</span>
                            <span className="ui-font-card__desc">{option.description}</span>
                        </label>
                    );
                })}
            </div>
            <p>
                {localizeText(
                    lang,
                    'Choose the surface the app opens on. The default is the new-task creation page. The change takes effect the next time the app starts.',
                    '选择应用启动时先显示的界面，默认是新任务创建页。更改在下次启动应用时生效。',
                    '選擇應用啟動時先顯示的介面，預設是新任務建立頁。變更在下次啟動應用時生效。',
                )}
            </p>
        </section>
    );
}
