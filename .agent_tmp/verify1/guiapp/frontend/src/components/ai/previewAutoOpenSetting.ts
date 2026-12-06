import { filePreviewKindFromName } from "../preview/filePreviewKind";
import { webPreviewTargetFromFile } from "../preview/webPreviewAddress";
import {
    claimSerialAttempt,
    createSerialQueue,
    enqueueSerial,
    markSerialAttemptStarted,
    resetSerialQueue,
} from "./assistantFonts";

/**
 * One in-flight patch. Overlapping saves of this flag can commit in either
 * order, so a fast older click must not be written after the value now shown.
 */
export const previewAutoOpenSaveQueue = createSerialQueue();

export function resetPreviewAutoOpenSaveQueue() {
    resetSerialQueue(previewAutoOpenSaveQueue);
}

/**
 * A config snapshot applies only when it does not fight the value the switch
 * has already shown. A matching draft is the save echoing back. Any other
 * snapshot while a draft is set is older and is ignored. A missing key is not
 * "turn it back on": the stored default is on, and an omitted field must not
 * flip a switch the user just turned off.
 */
export function applyPreviewAutoOpenSnapshot(
    incoming: unknown,
    draft: boolean | null,
): { enabled: boolean; clearDraft: boolean } | null {
    if (typeof incoming !== "boolean") return null;
    if (draft != null && draft !== incoming) return null;
    return { enabled: incoming, clearDraft: draft === incoming };
}

/**
 * A config read is tagged with the switch epoch from the moment it was issued.
 * A choice or a newer echo moves that epoch. The read must not move the switch
 * after that, even once its draft has been cleared.
 * A live event payload is not a read: pass the current epoch for both sides.
 */
export function previewAutoOpenFromRead(
    incoming: unknown,
    draft: boolean | null,
    epochAtRead: number,
    epochNow: number,
): { enabled: boolean; clearDraft: boolean } | null {
    if (epochAtRead !== epochNow) return null;
    return applyPreviewAutoOpenSnapshot(incoming, draft);
}

/**
 * Drop the draft only for the echo of a save that has already been sent.
 * A matching snapshot that arrives before that send is still the previous value.
 */
export function previewAutoOpenEchoClearsDraft(enabled: boolean, draft: boolean | null, newestHasStarted: boolean): boolean {
    return draft === enabled && newestHasStarted;
}

/**
 * Show the choice immediately and persist it after any save already in flight.
 * A queued attempt whose value is no longer the one on screen does not write.
 * The draft stays until the config echo of the save that was actually sent.
 */
export function publishPreviewAutoOpen(
    enabled: boolean,
    draftRef: { current: boolean | null } | undefined,
    setEnabled: ((enabled: boolean) => void) | undefined,
    save: (enabled: boolean) => Promise<void>,
    readStored: () => Promise<boolean>,
): void {
    if (draftRef) draftRef.current = enabled;
    setEnabled?.(enabled);
    notePreviewAutoOpenGate(enabled);
    const queue = previewAutoOpenSaveQueue;
    const attempt = claimSerialAttempt(queue);
    enqueueSerial(queue, () => {
        if (queue.attempt !== attempt) return;
        markSerialAttemptStarted(queue, attempt);
        return save(enabled).then(() => {
            if (queue.attempt !== attempt) return;
        }, () => {
            if (queue.attempt !== attempt) return;
            return readStored().then((stored) => {
                if (queue.attempt !== attempt) return;
                const on = stored !== false;
                if (draftRef && draftRef.current === enabled) draftRef.current = null;
                if (on !== enabled) {
                    setEnabled?.(on);
                    notePreviewAutoOpenGate(on);
                }
            }, () => {
                if (queue.attempt !== attempt) return;
                if (draftRef?.current === enabled) draftRef.current = null;
            });
        });
    });
}

/**
 * The gate the code-preview event handler reads at event time. It is a module
 * flag rather than hook state: a `code:file_update` can land on any mounted
 * task tab while the settings page has already committed the new value, and
 * every hook instance must observe the same answer without re-subscribing.
 * Default on — matches the pre-setting behavior and the persisted default, so
 * the only exposure is the sub-second boot window before the first config
 * read lands (a task writing a file that early does not reach a painted
 * window); the persisted off choice still wins for every real turn.
 */
let previewAutoOpenGateEnabled = true;

export function notePreviewAutoOpenGate(enabled: boolean) {
    previewAutoOpenGateEnabled = enabled !== false;
}

export function resetPreviewAutoOpenGateForTests() {
    previewAutoOpenGateEnabled = true;
}

/** True when a task's create/modify may pop the preview pane open. */
export function previewAutoOpenGateOpen(): boolean {
    return previewAutoOpenGateEnabled;
}

type PreviewSurfaceFile = {
    fileName?: string;
    filePath?: string;
    absPath?: string;
    language?: string;
} | null | undefined;

function previewSurfaceName(file: PreviewSurfaceFile): string {
    return [file?.absPath, file?.filePath, file?.fileName].map((value) => String(value || "").trim()).find(Boolean) || "";
}

/**
 * A rendered web page still opens the pane when diff auto-open is off.
 * Content is ignored: a text file that merely quotes a URL is not a page.
 */
export function previewAutoOpenKeepsWebSurface(file: PreviewSurfaceFile): boolean {
    const target = webPreviewTargetFromFile({
        fileName: file?.fileName,
        filePath: file?.filePath,
        absPath: file?.absPath,
        language: file?.language,
    });
    return target?.kind === "file";
}

/** png/jpg/gif/webp/bmp/svg/ico/tif/heic. The extension list is filePreviewKind. */
export function previewAutoOpenKeepsImage(file: PreviewSurfaceFile): boolean {
    return filePreviewKindFromName(previewSurfaceName(file), file?.language) === "image";
}

/**
 * The switch only gates diff auto-preview. A web page or an image still
 * opens and takes the view, on a local task and on a cloud task.
 */
export function previewAutoOpenKeepsShownSurface(file: PreviewSurfaceFile): boolean {
    return previewAutoOpenKeepsWebSurface(file) || previewAutoOpenKeepsImage(file);
}

/**
 * A raster image is shown from a local file, not as a web document.
 * SVG stays a web page: it is text and the browser frames it.
 */
export function previewAutoOpenRasterImage(file: PreviewSurfaceFile): boolean {
    return previewAutoOpenKeepsImage(file) && !previewAutoOpenKeepsWebSurface(file);
}

/**
 * With the switch off, a diff must not take the view.
 * An incoming web page or image still does. A page or image already
 * selected stays up, including after the pane was closed, so the next
 * open shows that result. A closed pane that is on a source file records
 * the latest source path for the next manual open. The switch on follows
 * every edit.
 */
export function previewAutoOpenHoldsSelection(input: {
    paneOpen: boolean;
    selectedPath?: string;
    selected: PreviewSurfaceFile;
    incoming: PreviewSurfaceFile;
}): boolean {
    if (previewAutoOpenGateOpen()) return false;
    if (previewAutoOpenKeepsShownSurface(input.incoming)) return false;
    if (previewAutoOpenKeepsShownSurface(input.selected)) return true;
    const incomingPath = input.incoming?.filePath || "";
    return input.paneOpen && incomingPath !== "" && incomingPath !== (input.selectedPath || "");
}
