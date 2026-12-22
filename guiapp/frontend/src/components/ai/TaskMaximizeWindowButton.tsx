import { memo } from "react";
import { stopWindowControlEvent, toggleWindowOnce, windowMaximizeLabel } from "./aiAssistantControls";
import { WindowMaximizeIcon, WindowRestoreIcon } from "../layout/WindowControlIcons";

const stopMouseDown = (event: { stopPropagation: () => void }) => {
    event.stopPropagation();
};

export const TaskMaximizeWindowButton = memo(function TaskMaximizeWindowButton({
    lang,
    maximized,
    onToggleMaximize,
}: {
    lang: string;
    maximized: boolean;
    onToggleMaximize: () => void;
}) {
    const label = windowMaximizeLabel(lang, maximized);
    return (
        <button
            type="button"
            className="task-window-btn"
            data-testid="task-maximize-toggle"
            aria-pressed={maximized}
            onMouseDown={stopMouseDown}
            onClick={(event) => toggleWindowOnce(event, onToggleMaximize)}
            onDoubleClick={stopWindowControlEvent}
            aria-label={label}
            title={label}
        >
            {maximized ? <WindowRestoreIcon /> : <WindowMaximizeIcon />}
        </button>
    );
});
