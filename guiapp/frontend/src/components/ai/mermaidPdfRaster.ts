import { eventsOnMultiple } from "../../../wailsjs/runtime/v3bridge";

// The PDF renderer asks the window to draw one fence, then waits for the PNG.
// Keep AssistantMermaidDiagram and aiAssistantPanelTheme out of top-level
// imports so installing this listener during app startup does not pull KaTeX,
// its CSS, or theme modules before a PDF raster request actually arrives.
export const MERMAID_PDF_RASTER_EVENT = "maclaw:mermaid-raster";

export type MermaidPdfRasterRequest = {
    id?: string;
    ID?: string;
    source?: string;
    Source?: string;
};

type GoApp = {
    MermaidRasterReady?: () => Promise<void> | void;
    SubmitMermaidRaster?: (id: string, dataURL: string) => Promise<void> | void;
};

function goApp(): GoApp | null {
    const w = window as unknown as { go?: { main?: { App?: GoApp }; guiapp?: { App?: GoApp } } };
    return w.go?.main?.App || w.go?.guiapp?.App || null;
}

export function mermaidPdfRasterRequest(payload: MermaidPdfRasterRequest | null | undefined): { id: string; source: string } | null {
    const id = String(payload?.id ?? payload?.ID ?? "").trim();
    if (!id) return null;
    return { id, source: String(payload?.source ?? payload?.Source ?? "") };
}

/**
 * Draw one fence and hand the PNG back to the PDF renderer.
 *
 * A failure is an empty picture. The renderer then keeps the fence as source,
 * which is what the page would have shown when the diagram itself would not draw.
 */
export async function deliverMermaidPdfRaster(
    payload: MermaidPdfRasterRequest | null | undefined,
    render: (source: string) => Promise<string | null>,
    submit: (id: string, dataURL: string) => void,
): Promise<void> {
    const request = mermaidPdfRasterRequest(payload);
    if (!request) return;
    let dataURL = "";
    try {
        dataURL = (await render(request.source)) || "";
    } catch {
        dataURL = "";
    }
    submit(request.id, dataURL);
}

function runtimeEventsOn(): ((eventName: string, callback: (...data: unknown[]) => void) => void) | null {
    const runtime = (window as unknown as { runtime?: { EventsOn?: (eventName: string, callback: (...data: unknown[]) => void) => void } }).runtime;
    return typeof runtime?.EventsOn === "function" ? runtime.EventsOn.bind(runtime) : null;
}

function handleMermaidPdfRaster(payload: unknown): void {
    void deliverMermaidPdfRaster(
        payload as MermaidPdfRasterRequest,
        async (source) => {
            const [{ renderMermaidFenceToPNGDataURL }, { lightTheme }] = await Promise.all([
                import("./AssistantMermaidDiagram"),
                import("./aiAssistantPanelTheme"),
            ]);
            return renderMermaidFenceToPNGDataURL(source, lightTheme);
        },
        (id, dataURL) => {
            void goApp()?.SubmitMermaidRaster?.(id, dataURL);
        },
    );
}

const MERMAID_RASTER_SUBSCRIBE_MAX_RETRIES = 20;
const MERMAID_RASTER_SUBSCRIBE_RETRY_MS = 250;

/**
 * Listen for PDF diagram requests for the life of the window.
 *
 * The PDF is built in Go, which cannot run mermaid. The same drawer the chat
 * uses paints the fence onto a white page and returns the PNG. Installed once,
 * supporting both the legacy injected window.runtime (Wails v2 / tests) and
 * the Wails v3 runtime bridge.
 */
export function installMermaidPdfRaster(): void {
    const flag = window as unknown as { __maclawMermaidPdfRaster?: boolean; __maclawMermaidPdfRasterWait?: boolean };
    if (flag.__maclawMermaidPdfRaster) return;
    const eventsOn = runtimeEventsOn();
    if (eventsOn) {
        flag.__maclawMermaidPdfRaster = true;
        try {
            eventsOn(MERMAID_PDF_RASTER_EVENT, handleMermaidPdfRaster);
        } catch {
            flag.__maclawMermaidPdfRaster = false;
            return;
        }
        announceMermaidPdfRasterReady();
        return;
    }
    if (flag.__maclawMermaidPdfRasterWait) return;
    flag.__maclawMermaidPdfRasterWait = true;
    subscribeV3MermaidPdfRaster(0);
}

function subscribeV3MermaidPdfRaster(tries: number): void {
    const flag = window as unknown as { __maclawMermaidPdfRaster?: boolean; __maclawMermaidPdfRasterWait?: boolean };
    eventsOnMultiple(MERMAID_PDF_RASTER_EVENT, handleMermaidPdfRaster, -1)
        .then(() => {
            flag.__maclawMermaidPdfRasterWait = false;
            flag.__maclawMermaidPdfRaster = true;
            announceMermaidPdfRasterReady();
        })
        .catch(() => {
            if (tries >= MERMAID_RASTER_SUBSCRIBE_MAX_RETRIES) {
                flag.__maclawMermaidPdfRasterWait = false;
                return;
            }
            window.setTimeout(() => subscribeV3MermaidPdfRaster(tries + 1), MERMAID_RASTER_SUBSCRIBE_RETRY_MS);
        });
}

function announceMermaidPdfRasterReady(tries = 0): void {
    const ready = goApp()?.MermaidRasterReady;
    if (typeof ready === "function") {
        // The binding returns a promise. A rejection means the call never
        // reached the PDF renderer, so dropping it would leave every later
        // diagram as source for this page.
        Promise.resolve()
            .then(() => ready())
            .catch(() => scheduleMermaidRasterReady(tries));
        return;
    }
    scheduleMermaidRasterReady(tries);
}

function scheduleMermaidRasterReady(tries: number): void {
    // A restored task can ask for a PDF while the page is still starting.
    // Keep announcing until the binding answers, then stop.
    if (tries >= 120) return;
    window.setTimeout(() => announceMermaidPdfRasterReady(tries + 1), 250);
}
