import { useEffect, useState } from 'react';
import { ListGoPlugins } from '../../../wailsjs/go/main/App';
import { EventsOn } from '../../../wailsjs/runtime';

// PluginPreviewPage is one loopback page the assistant preview may show.
// The host builds the URL from the port. A plugin-supplied URL is not used.
export interface PluginPreviewPage {
    name: string;
    title: string;
    port: number;
}

interface PluginPreviewInput {
    name?: string;
    status?: string;
    ui_enabled?: boolean;
    ui_title?: string;
    ui_port?: number;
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
        out.push({ name, title, port });
    }
    return out;
}

export function pluginPreviewURL(port: number): string {
    return `http://127.0.0.1:${port}/`;
}

export const OPEN_PLUGIN_PREVIEW_EVENT = 'maclaw:open-plugin-preview';

// useRunningPluginPreviews reads the installed list. A closed feature flag
// returns no rows, so the preview mode stays absent.
export function useRunningPluginPreviews(projectDir: string): PluginPreviewPage[] {
    const [pages, setPages] = useState<PluginPreviewPage[]>([]);
    useEffect(() => {
        let gone = false;
        const load = () => {
            if (typeof ListGoPlugins !== 'function') return;
            void Promise.resolve(ListGoPlugins(projectDir || '')).then(rows => {
                if (!gone) setPages(pluginPreviewPages(rows as PluginPreviewInput[]));
            }).catch(() => {
                if (!gone) setPages([]);
            });
        };
        load();
        const off = typeof EventsOn === 'function' ? EventsOn('go-plugin-state', load) : undefined;
        return () => {
            gone = true;
            if (typeof off === 'function') off();
        };
    }, [projectDir]);
    return pages;
}
