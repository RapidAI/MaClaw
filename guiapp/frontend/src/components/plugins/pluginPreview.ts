import { useEffect, useState } from 'react';
import { ListGoPlugins } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';

// PluginPreviewPage is one loopback page the assistant preview may show.
// The host builds the URL from the port. A plugin-supplied URL is not used.
export interface PluginPreviewPage {
    name: string;
    title: string;
    port: number;
    // pid changes when a new process mounts the same port, so the frame remounts.
    pid: number;
}

interface PluginPreviewInput {
    name?: string;
    status?: string;
    ui_enabled?: boolean;
    ui_title?: string;
    ui_port?: number;
    pid?: number;
}

// pluginPreviewPages keeps a page only while that plugin is running and its
// manifest declared a UI. An untrusted, disabled, or port-less row is omitted.
export function pluginPreviewPages(rows: PluginPreviewInput[] | null | undefined): PluginPreviewPage[] {
    const out: PluginPreviewPage[] = [];
    for (const row of rows || []) {
        const port = Number(row?.ui_port || 0);
        const name = String(row?.name || '').trim();
        if (!name || row?.status !== 'running' || !row?.ui_enabled) continue;
        if (!Number.isInteger(port) || port < 1 || port > 65535) continue;
        const title = String(row?.ui_title || '').trim() || name;
        const pid = Number(row?.pid || 0);
        out.push({ name, title, port, pid: Number.isInteger(pid) && pid > 0 ? pid : 0 });
    }
    return out;
}

export function pluginPreviewURL(port: number): string {
    return `http://127.0.0.1:${port}/`;
}

export function pluginPreviewOrigin(port: number): string {
    return `http://127.0.0.1:${port}`;
}

export const OPEN_PLUGIN_PREVIEW_EVENT = 'maclaw:open-plugin-preview';
export const PLUGIN_DRAFT_PROMPT_EVENT = 'maclaw:plugin-draft-prompt';

export type PluginBridgeAction =
    | { type: 'maclaw:copy'; text: string }
    | { type: 'maclaw:draft'; text: string };

const MAX_PLUGIN_BRIDGE_TEXT = 64 * 1024;

// parsePluginBridgeMessage validates a postMessage event from a loopback plugin iframe.
// Sandboxed iframes without allow-same-origin report origin "null"; callers MUST also
// verify event.source === iframe.contentWindow. Any other origin is rejected.
export function parsePluginBridgeMessage(
    origin: string,
    port: number,
    data: unknown,
): PluginBridgeAction | null {
    if (!Number.isInteger(port) || port < 1 || port > 65535) return null;
    if (origin !== pluginPreviewOrigin(port) && origin !== 'null') return null;
    if (!data || typeof data !== 'object') return null;
    const rec = data as Record<string, unknown>;
    const type = rec.type;
    const text = typeof rec.text === 'string' ? rec.text : '';
    if (!text || text.length > MAX_PLUGIN_BRIDGE_TEXT) return null;
    if (type === 'maclaw:copy' || type === 'maclaw:draft') {
        return { type, text };
    }
    return null;
}

// useRunningPluginPreviews reads the installed list. No installs means no
// preview pages, so the preview mode stays absent.
export function useRunningPluginPreviews(projectDir: string): PluginPreviewPage[] {
    const [pages, setPages] = useState<PluginPreviewPage[]>([]);
    useEffect(() => {
        let gone = false;
        // Crash restart emits unload and then the new port. The two list
        // reads can finish out of order. Only the newest read may paint.
        let generation = 0;
        const load = () => {
            const gen = ++generation;
            if (typeof ListGoPlugins !== 'function') return;
            void Promise.resolve(ListGoPlugins(projectDir || '')).then(rows => {
                if (gone || gen !== generation) return;
                setPages(pluginPreviewPages(rows as PluginPreviewInput[]));
            }).catch(() => {
                if (gone || gen !== generation) return;
                setPages([]);
            });
        };
        load();
        const off = typeof EventsOn === 'function' ? EventsOn('go-plugin-state', load) : undefined;
        return () => {
            gone = true;
            generation += 1;
            if (typeof off === 'function') off();
        };
    }, [projectDir]);
    return pages;
}
