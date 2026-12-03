import { PluginManagementPanel } from '../plugins/PluginManagementPanel';
import type { PluginCatalogRow } from '../plugins/pluginCatalog';

export function PluginsPage({
    projectDir = '',
    catalogRows,
    onOpenPluginUI,
    onNewPluginTask,
}: {
    projectDir?: string;
    catalogRows?: PluginCatalogRow[];
    onOpenPluginUI?: (name: string) => void;
    onNewPluginTask?: () => void;
}) {
    return (
        <div className="secondary-page-shell plugins-page">
            <PluginManagementPanel
                projectDir={projectDir}
                catalogRows={catalogRows}
                onOpenPluginUI={onOpenPluginUI}
                onNewPluginTask={onNewPluginTask}
            />
        </div>
    );
}
