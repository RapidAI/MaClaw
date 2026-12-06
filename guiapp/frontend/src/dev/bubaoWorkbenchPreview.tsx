// Dev-only preview for the 布宝 toolbar control and workbench. Never loaded
// by the product app. Open bubao-workbench-preview.html via vite dev.
import { useEffect } from 'react'
import { createRoot } from 'react-dom/client'
import '../style.css'
import '../App.css'
import { DialogProvider } from '../components/CustomDialog'
import { SidebarTaskManagement } from '../components/layout/SidebarTaskManagement'
import { BubaoWorkbenchHost } from '../components/layout/BubaoWorkbenchHost'
import { EVENT_OPEN_BUBAO_WORKBENCH } from '../constants/events'

const keptTask = {
    id: 'task-kept',
    name: 'Kept task',
    project_path: 'D:/work/tasks/kept',
    last_activity: '2026-01-02T03:04:05Z',
}

const resumeCatalog = new URLSearchParams(window.location.search).get('resume') === '1'
    ? [
        { name: '知识库找不到', project_path: 'D:/work/tasks/kb', active_workflow: { status: 'running', phase: '需求确认' }, last_activity: '2026-12-06T08:00:00Z' },
        { name: '已经做完', project_path: 'D:/work/tasks/done', active_workflow: { status: 'completed' }, last_activity: '2026-12-07T08:00:00Z' },
        { name: 'GUI 样式', project_path: 'D:/work/tasks/gui', status: '已暂停', last_activity: '2026-12-05T08:00:00Z' },
        { name: '更早的进行中', project_path: 'D:/work/tasks/old', active_workflow: { status: 'running' }, last_activity: '2026-01-01T08:00:00Z' },
        { name: '更老的进行中', project_path: 'D:/work/tasks/older', active_workflow: { status: 'running' }, last_activity: '2025-01-01T08:00:00Z' },
        keptTask,
    ]
    : [keptTask]

// ?lang= overrides the preview's interface language (zh default) so the
// steward replies can be checked in en without the product app.
const previewLang = new URLSearchParams(window.location.search).get('lang') || 'zh'

function Preview() {
    useEffect(() => {
        const timer = window.setTimeout(() => {
            window.dispatchEvent(new CustomEvent(EVENT_OPEN_BUBAO_WORKBENCH))
        }, 50)
        return () => window.clearTimeout(timer)
    }, [])
    return (
        <div id="App" data-ai-theme="light" data-nav-tab="ai">
            <div className="bwp-page">
                <div className="bwp-stage">
                    <div className="bwp-side">
                        <SidebarTaskManagement
                            lang={previewLang}
                            tasks={[keptTask]}
                            renamingTaskPath={null}
                            setRenamingTaskPath={() => {}}
                            renameValue=""
                            setRenameValue={() => {}}
                            resumeTask={() => true}
                            createTask={() => {}}
                            refreshTasks={() => {}}
                            taskContextMenu={null}
                            setTaskContextMenu={() => {}}
                            renameTask={async () => undefined}
                            pinTask={async () => undefined}
                            hideTask={async () => undefined}
                            showCloudWorkspaceManagement
                        />
                    </div>
                    <div className="bwp-main">
                        <BubaoWorkbenchHost
                            lang={previewLang}
                            underlyingTabId={keptTask.project_path}
                            tasks={resumeCatalog}
                            savedPet={{ skin: 'penguin', enabled: false }}
                            onOpenTask={() => {}}
                        />
                    </div>
                </div>
            </div>
        </div>
    )
}

const rootEl = document.getElementById('root')
if (rootEl) createRoot(rootEl).render(
    <DialogProvider>
        <Preview />
    </DialogProvider>,
)
