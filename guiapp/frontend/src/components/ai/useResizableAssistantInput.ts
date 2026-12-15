import { useCallback, useEffect, useRef, useState } from "react";

const INPUT_STACK_MIN_HEIGHT = 72;
const INPUT_STACK_MAX_HEIGHT = 420;
const INPUT_TEXTAREA_DEFAULT_MAX_HEIGHT = 120;

export function useResizableAssistantInput(
    inputRef: React.MutableRefObject<HTMLTextAreaElement | null>,
    onResizeEnd?: () => void,
) {
    const [inputAreaHeight, setInputAreaHeight] = useState<number | null>(null);
    // Length of the text the box was last measured for. A shorter text is the
    // only case where the box can be taller than its content.
    const measuredLengthRef = useRef(-1);

    const resizeInput = useCallback((target?: HTMLTextAreaElement) => {
        const input = target ?? inputRef.current;
        if (!input) return;
        if (inputAreaHeight) {
            setBoxHeight(input, "100%");
            return;
        }
        const length = input.value.length;
        // scrollHeight never reports less than the current box, so a box that
        // is taller than its content only shows up after the reset to "auto".
        // Reading it forces a layout of the whole document, and the reset
        // invalidates it, so the reset runs only when the text did not grow.
        // A keystroke grows the text, and that is the case that must stay
        // cheap: it is the one that runs between two keypresses.
        let contentHeight: number;
        if (measuredLengthRef.current < 0 || length <= measuredLengthRef.current) {
            input.style.height = "auto";
            contentHeight = input.scrollHeight;
        } else {
            contentHeight = input.scrollHeight;
        }
        measuredLengthRef.current = length;
        setBoxHeight(input, Math.min(contentHeight, INPUT_TEXTAREA_DEFAULT_MAX_HEIGHT) + "px");
    }, [inputAreaHeight, inputRef]);

    useEffect(() => {
        resizeInput();
    }, [inputAreaHeight, resizeInput]);

    const activeCleanupRef = useRef<(() => void) | null>(null);

    useEffect(() => () => {
        activeCleanupRef.current?.();
        activeCleanupRef.current = null;
    }, []);

    const startInputResize = useCallback((e: React.MouseEvent<HTMLDivElement>) => {
        e.preventDefault();
        activeCleanupRef.current?.();
        const stack = e.currentTarget.nextElementSibling as HTMLElement | null;
        const startY = e.clientY;
        const startHeight = inputAreaHeight ?? stack?.getBoundingClientRect().height ?? 150;
        let lastHeight: number | null = null;
        const onMouseMove = (moveEvent: MouseEvent) => {
            const next = Math.max(INPUT_STACK_MIN_HEIGHT, Math.min(INPUT_STACK_MAX_HEIGHT, startHeight - (moveEvent.clientY - startY)));
            if (next === lastHeight) return;
            lastHeight = next;
            setInputAreaHeight(next);
        };
        const teardown = (notifyEnd: boolean) => {
            document.removeEventListener("mousemove", onMouseMove);
            document.removeEventListener("mouseup", onMouseUp);
            document.body.style.cursor = "";
            document.body.style.userSelect = "";
            if (activeCleanupRef.current === cancelDrag) {
                activeCleanupRef.current = null;
            }
            if (notifyEnd) onResizeEnd?.();
        };
        const onMouseUp = () => teardown(true);
        const cancelDrag = () => teardown(false);
        activeCleanupRef.current = cancelDrag;
        document.body.style.cursor = "ns-resize";
        document.body.style.userSelect = "none";
        document.addEventListener("mousemove", onMouseMove);
        document.addEventListener("mouseup", onMouseUp);
    }, [inputAreaHeight, onResizeEnd]);

    return { inputAreaHeight, resizeInput, startInputResize };
}

/**
 * Write the box height only when it changed.
 *
 * An unchanged height still invalidates the layout, and the browser then
 * lays the document out a second time before it paints.
 */
function setBoxHeight(input: HTMLTextAreaElement, height: string) {
    if (input.style.height === height) return;
    input.style.height = height;
}
