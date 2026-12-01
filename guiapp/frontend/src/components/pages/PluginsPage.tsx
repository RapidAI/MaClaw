import { PluginManagementPanel } from '../plugins/PluginManagementPanel';
import type { PluginCatalogRow } from '../plugins/pluginCatalog';

export function PluginsPage({
    projectDir = '',
    catalogRows,
    onOpenPluginUI,
}: {
    projectDir?: string;
    catalogRows?: PluginCatalogRow[];
    onOpenPluginUI?: (name: string) => void;
}) {
    return (
        <div className="secondary-page-shell plugins-page" style={{ display: 'flex', flex: '1 1 auto', flexDirection: 'column', minHeight: 0, overflow: 'auto', textAlign: 'left', padding: 12 }}>
            <PluginManagementPanel projectDir={projectDir} catalogRows={catalogRows} onOpenPluginUI={onOpenPluginUI} />
        </div>
    );
}
