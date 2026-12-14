// Dev-only preview of the app update notice floating card. Never loaded by
// the product build; open `update-float-preview.html` via vite dev. Mirrors
// console-preview's ?theme=dark|light switch. The card is portalled to
// <body> and pinned to the physical bottom-left corner, so the backdrop
// mocks the sidebar column it overlays in the product (bottom user row
// included) to judge separation and crowding against the real chrome.

import { createRoot } from 'react-dom/client';
import '../App.css';
import { AssistantUpdateNotice } from '../components/ai/AssistantUpdateNotice';
import { lightTheme, darkTheme } from '../components/ai/aiAssistantPanelTheme';

const params = new URLSearchParams(window.location.search);
const themeMode = params.get('theme') === 'dark' ? 'dark' : 'light';
document.documentElement.setAttribute('data-ai-theme', themeMode);
// ?v= overrides the offered version so long pre-release tags can be checked
// against the card's ellipsis guard without a rebuild.
const version = (params.get('v') || 'V5.13.1').trim();

const backdropStyle: Record<string, string> = {
    position: 'fixed',
    inset: '0',
    display: 'flex',
    flexDirection: 'column',
    justifyContent: 'flex-end',
    width: '280px',
    padding: '0 12px 10px',
    boxSizing: 'border-box',
    borderRight: '1px solid var(--theme-border, #d5e0ef)',
    background: 'linear-gradient(180deg, var(--theme-surface, #ffffff) 0%, var(--theme-page-bg, #f7f9fc) 100%)',
    color: 'var(--theme-text-primary, #24364e)',
    fontSize: '12px',
};

const userRowStyle: Record<string, string> = {
    display: 'flex',
    alignItems: 'center',
    gap: '8px',
    padding: '10px 8px',
    borderTop: '1px solid var(--theme-border-subtle, #e2e9f3)',
    color: 'var(--theme-text-muted, #5b6b80)',
};

const avatarStyle: Record<string, string> = {
    width: '26px',
    height: '26px',
    flexShrink: '0',
    borderRadius: '50%',
    background: 'var(--theme-primary, #2e75cb)',
};

const nameRowStyle: Record<string, string> = {
    flex: '1 1 auto',
    minWidth: '0',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    whiteSpace: 'nowrap',
};

createRoot(document.getElementById('root')!).render(
    <>
        <div style={backdropStyle} aria-hidden="true">
            <div style={userRowStyle}>
                <span style={avatarStyle} />
                <span style={nameRowStyle}>Dr. Daniel(马勇)@RapidAI</span>
            </div>
        </div>
        <AssistantUpdateNotice
            inline={true}
            variant="floating"
            lang="zh-Hans"
            onDismissAppUpdate={() => {}}
            onOpenAppReleaseNotes={() => {}}
            onOpenAppUpdate={() => {}}
            theme={themeMode === 'dark' ? darkTheme : lightTheme}
            themeMode={themeMode}
            updateAvailable={{ has_update: true, latest_version: version }}
        />
    </>,
);
