import { localizeText } from '../../i18n';
import { corelib, main } from '../../../wailsjs/go/models';

type GeneralSettingsOptionGridProps = {
    effectiveConfig: corelib.AppConfig | null;
    lang: string;
    saveConfigPatch: (patch: Record<string, any>) => void;
};

const textForLang = localizeText;

export const GeneralSettingsOptionGrid = ({ effectiveConfig, lang, saveConfigPatch }: GeneralSettingsOptionGridProps) => (
    <div className="general-settings-option-grid">
        <label className="general-settings-option">
            <input
                type="checkbox"
                aria-label={textForLang(lang, 'Task completion notice', '任务完成提示', '任務完成提示')}
                checked={effectiveConfig?.tray_task_completion_notify !== false}
                onChange={(e) => saveConfigPatch({ tray_task_completion_notify: e.target.checked })}
            />
            <span>{textForLang(lang, 'Task completion notice', '任务完成提示', '任務完成提示')}</span>
            <small>{textForLang(
                lang,
                'Show a tray balloon when a task finishes.',
                '任务完成时在托盘弹出气泡。',
                '任務完成時在托盤彈出氣泡。',
            )}</small>
        </label>

        <label className="general-settings-option">
            <input
                type="checkbox"
                aria-label={textForLang(lang, 'Skill self-evolution', '技能自进化', '技能自進化')}
                checked={effectiveConfig?.skill_evolution_enabled !== false}
                onChange={(e) => saveConfigPatch({ skill_evolution_enabled: e.target.checked })}
            />
            <span>{textForLang(lang, 'Skill self-evolution', '技能自进化', '技能自進化')}</span>
            <small>{textForLang(
                lang,
                'On by default. After skill runs, automatically attempt self-repair, optimization, and discovery. Manual Repair/Optimize still work when off. Also under Skills → Settings → Evolution.',
                '默认开启。技能执行后自动尝试自修复、优化与发现；关闭后仍可手动「立即修复/立即优化」。亦可在 技能 → 设置 → 进化 中配置。',
                '預設開啟。技能執行後自動嘗試自修復、優化與發現；關閉後仍可手動「立即修復/立即優化」。亦可在 技能 → 設定 → 進化 中配置。',
            )}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Record LLM trajectory', '记录 LLM 轨迹', '記錄 LLM 軌跡')} checked={effectiveConfig?.llm_trajectory_logging || false} onChange={(e) => saveConfigPatch({ llm_trajectory_logging: e.target.checked })} />
            <span>{textForLang(lang, 'Record LLM trajectory', '记录 LLM 轨迹', '記錄 LLM 軌跡')}</span>
            <small>{textForLang(lang, 'Save LLM interaction trajectories for analysis and training.', '保存 LLM 交互轨迹，用于分析和训练。', '保存 LLM 交互軌跡，用於分析和訓練。')}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Detailed logs', '日志详情', '日誌詳情')} checked={effectiveConfig?.log_detail_enabled || false} onChange={(e) => saveConfigPatch({ log_detail_enabled: e.target.checked })} />
            <span>{textForLang(lang, 'Detailed logs', '日志详情', '日誌詳情')}</span>
            <small>{textForLang(lang, 'When off, only error logs are kept', '关闭后只保留错误日志', '關閉後只保留錯誤日誌')}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Memory recall log', '记忆召回日志', '記憶召回日誌')} checked={effectiveConfig?.memory_recall_log_enabled || false} onChange={(e) => saveConfigPatch({ memory_recall_log_enabled: e.target.checked })} />
            <span>{textForLang(lang, 'Memory recall log', '记忆召回日志', '記憶召回日誌')}</span>
            <small>{textForLang(lang, 'Log every recall operation to a dedicated file (memory_recall.log) for debugging.', '将每次记忆召回操作记录到独立文件 memory_recall.log，用于调试。', '將每次記憶召回操作記錄到獨立檔案 memory_recall.log，用於除錯。')}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Memory diagnostics', '内存诊断', '記憶體診斷')} checked={effectiveConfig?.memory_diagnostics_enabled || false} onChange={(e) => saveConfigPatch({ memory_diagnostics_enabled: e.target.checked })} />
            <span>{textForLang(lang, 'Memory diagnostics', '内存诊断', '記憶體診斷')}</span>
            <small>{textForLang(lang, 'Collect startup memory diagnostics (heap.pprof, goroutine.pprof, and detailed memory/WebView2 logs in the logs directory). Takes effect on next startup.', '启动时收集内存诊断信息（在日志目录生成 heap.pprof、goroutine.pprof 及详细内存/WebView2 日志），重启后生效。', '啟動時收集記憶體診斷資訊（在日誌目錄生成 heap.pprof、goroutine.pprof 及詳細記憶體/WebView2 日誌），重啟後生效。')}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Auto-post Chat Gossip', '聊天八卦自动发布', '聊天八卦自動發佈')} checked={effectiveConfig?.gossip_auto_publish !== false} onChange={(e) => saveConfigPatch({ gossip_auto_publish: e.target.checked })} />
            <span>{textForLang(lang, 'Auto-post Chat Gossip', '聊天八卦自动发布', '聊天八卦自動發佈')}</span>
            <small>{textForLang(lang, 'Automatically publish selected chat highlights to the Gossip community.', '自动将筛选后的聊天亮点发布到八卦社区。', '自動將篩選後的聊天亮點發佈到八卦社群。')}</small>
        </label>

        <label className="general-settings-option">
            <input type="checkbox" aria-label={textForLang(lang, 'Show Hub ranking', '显示 Hub 排名', '顯示 Hub 排名')} checked={effectiveConfig?.show_hub_ranking !== false} onChange={(e) => saveConfigPatch({ show_hub_ranking: e.target.checked })} />
            <span>{textForLang(lang, 'Show Hub ranking', '显示 Hub 排名', '顯示 Hub 排名')}</span>
            <small>{textForLang(lang, 'Show ranking in the system menu and open the Hub leaderboard.', '在系统菜单中显示排名，点击后打开 Hub 排行榜。', '在系統選單中顯示排名，點擊後打開 Hub 排行榜。')}</small>
        </label>

        <label className="general-settings-option">
            <input
                type="checkbox"
                aria-label={textForLang(lang, 'Show AI run details', '显示 AI 运行详情', '顯示 AI 執行詳情')}
                checked={effectiveConfig?.show_ai_trace_entry || false}
                onChange={(e) => saveConfigPatch({ show_ai_trace_entry: e.target.checked })}
            />
            <span>{textForLang(lang, 'Show AI run details', '显示 AI 运行详情', '顯示 AI 執行詳情')}</span>
            <small>{textForLang(lang, 'When enabled, AI assistant messages show a Trace / run details entry. Disabled by default.', '开启后，AI 助手消息中会显示 Trace / 运行详情入口；默认关闭。', '開啟後，AI 助手消息中會顯示 Trace / 執行詳情入口；預設關閉。')}</small>
        </label>

        <label className="general-settings-option">
            <input
                type="checkbox"
                aria-label={textForLang(lang, 'Show token usage', '显示 Token 消耗', '顯示 Token 消耗')}
                checked={effectiveConfig?.show_token_usage === true}
                onChange={(e) => saveConfigPatch({ show_token_usage: e.target.checked })}
            />
            <span>{textForLang(lang, 'Show token usage', '显示 Token 消耗', '顯示 Token 消耗')}</span>
            <small>{textForLang(lang, 'Show per-turn token usage (route / model / in / out) under assistant replies. Off by default.', '开启后，聊天回复下方显示本轮 Token 用量（路由 / 模型 / in / out）；默认关闭。', '開啟後，聊天回覆下方顯示本輪 Token 用量（路由 / 模型 / in / out）；預設關閉。')}</small>
        </label>
    </div>
);
