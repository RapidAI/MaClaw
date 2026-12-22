import { memo, type CSSProperties } from 'react';

type MiddleTab = 'tasks' | 'employees' | 'history';

type SidebarMiddleTabsProps = {
    active: MiddleTab;
    labels: Record<MiddleTab, string>;
    onChange: (tab: MiddleTab) => void;
    visibleTabs?: MiddleTab[];
};

const DEFAULT_VISIBLE_TABS: MiddleTab[] = ['tasks', 'employees', 'history'];

const TAB_BTN_BASE_STYLE: CSSProperties = {
    flex: 1,
    border: 'none',
    marginBottom: '-1px',
    background: 'transparent',
    cursor: 'pointer',
    fontSize: '0.72rem',
    padding: '8px 4px 6px',
    whiteSpace: 'nowrap',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    transition: 'color 140ms cubic-bezier(0.22, 1, 0.36, 1), border-color 140ms cubic-bezier(0.22, 1, 0.36, 1)',
};

const TAB_BTN_ACTIVE_STYLE: CSSProperties = {
    ...TAB_BTN_BASE_STYLE,
    borderBottom: '2px solid var(--theme-primary)',
    color: 'var(--theme-primary)',
    fontWeight: 700,
};

const TAB_BTN_IDLE_STYLE: CSSProperties = {
    ...TAB_BTN_BASE_STYLE,
    borderBottom: '2px solid transparent',
    color: 'var(--theme-text-secondary)',
    fontWeight: 500,
};

export const SidebarMiddleTabs = memo(({ active, labels, onChange, visibleTabs = DEFAULT_VISIBLE_TABS }: SidebarMiddleTabsProps) => (
    <div className="mc-sidebar-middle-tabs smt-bar" data-testid="sidebar-middle-tabs">
        {visibleTabs.map(tab => (
            <button key={tab} type="button" onClick={() => onChange(tab)} title={labels[tab]} style={active === tab ? TAB_BTN_ACTIVE_STYLE : TAB_BTN_IDLE_STYLE}>
                {labels[tab]}
            </button>
        ))}
    </div>
));
