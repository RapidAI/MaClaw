import { memo } from "react";
import { TitleBarToolIcon } from "./AssistantTitleBarIcons";
import { localizeText } from "./aiAssistantI18n";

type Props = {
    lang: string;
    enabled: boolean;
    playing?: boolean;
    onToggle: () => void;
};

const keepHeader = (event: { stopPropagation: () => void }) => {
    event.stopPropagation();
};

export const AgentVoiceToggle = memo(function AgentVoiceToggle({ lang, enabled, playing = false, onToggle }: Props) {
    const label = enabled
        ? localizeText(lang, "Voice summary on. Click to turn off", "语音摘要已开启，点击关闭", "語音摘要已開啟，點擊關閉")
        : localizeText(lang, "Voice summary off. Click to speak agent reply summaries", "语音摘要已关闭，点击开启", "語音摘要已關閉，點擊開啟");
    return (
        <button
            type="button"
            className={`task-icon-btn task-voice-btn${enabled ? " is-on" : ""}`}
            data-testid="agent-voice-toggle"
            data-playing={playing ? "true" : "false"}
            role="switch"
            aria-checked={enabled}
            title={label}
            aria-label={label}
            onMouseDown={keepHeader}
            onDoubleClick={keepHeader}
            onClick={onToggle}
        >
            <TitleBarToolIcon name={enabled ? "volumeOn" : "volumeOff"} />
        </button>
    );
});
