// @vitest-environment jsdom
import { beforeAll, beforeEach, describe, expect, it, vi } from 'vitest';
import React from 'react';
import { createRoot } from 'react-dom/client';
import { act } from 'react-dom/test-utils';

(globalThis as any).IS_REACT_ACT_ENVIRONMENT = true;

const eventHandlers = new Map<string, Set<(...args: any[]) => any>>();

vi.mock('../../wailsjs/runtime', async (importOriginal) => {
  const actual = await importOriginal<Record<string, any>>();
  return {
    ...actual,
    EventsOn: (name: string, cb: (...args: any[]) => any) => {
      if (!eventHandlers.has(name)) eventHandlers.set(name, new Set());
      eventHandlers.get(name)!.add(cb);
      return () => eventHandlers.get(name)?.delete(cb);
    },
    EventsOnMultiple: (names: string[], cb: (...args: any[]) => any) => {
      for (const n of names) {
        if (!eventHandlers.has(n)) eventHandlers.set(n, new Set());
        eventHandlers.get(n)!.add(cb);
      }
      return () => { for (const n of names) eventHandlers.get(n)?.delete(cb); };
    },
    EventsOff: () => undefined,
    EventsOffMultiple: () => undefined,
    EventsEmit: () => undefined,
    Quit: () => undefined,
    BrowserOpenURL: () => undefined,
    WindowGetPosition: async () => ({ X: 0, Y: 0 }),
    WindowGetSize: async () => ({ Width: 1280, Height: 800 }),
    WindowHide: async () => undefined,
    WindowIsFullscreen: async () => false,
    WindowIsMaximised: async () => false,
    WindowSetSize: async () => undefined,
    WindowToggleMaximise: async () => undefined,
    WindowUnmaximise: async () => undefined,
  };
});

function stubCall(name: string): any {
  switch (name) {
    case 'LoadConfigForUI':
      return { projects: [] };
    case 'ShouldCheckEnvironment':
      return true;
    case 'GetSystemInfo':
      return { os: 'windows', os_version: '10', arch: 'amd64' };
    case 'GetBrandInfo':
      return { displayName: 'MaClaw' };
    case 'GetAdaptiveWindowSize':
      return { width: 1280, height: 800 };
    case 'GetUIZoomFactor':
      return 1;
    case 'GetEnvCheckInterval':
      return 3600;
    default:
      return undefined;
  }
}

function installWindowGoStub() {
  const app = new Proxy({} as any, {
    get(_t, prop) {
      if (typeof prop !== 'string' || prop === 'then') return undefined;
      return (..._args: any[]) => Promise.resolve(stubCall(prop));
    },
  });
  (window as any).go = { main: { App: app } };
}

function installDomStubs() {
  // jsdom ships matchMedia as a non-callable placeholder in some versions.
  (window as any).matchMedia = (query: string) => ({
    matches: false, media: query, onchange: null,
    addListener: () => {}, removeListener: () => {},
    addEventListener: () => {}, removeEventListener: () => {}, dispatchEvent: () => false,
  });
  (globalThis as any).ResizeObserver = class { observe() {} unobserve() {} disconnect() {} };
  (globalThis as any).IntersectionObserver = class {
    observe() {} unobserve() {} disconnect() {} takeRecords() { return []; }
  };
  (window as any).scrollTo = () => {};
  (window as any).requestAnimationFrame = ((cb: FrameRequestCallback) =>
    setTimeout(() => cb(Date.now()), 0) as unknown as number) as any;
  (window as any).cancelAnimationFrame = ((id: number) => clearTimeout(id)) as any;
  if (typeof HTMLMediaElement !== 'undefined') {
    HTMLMediaElement.prototype.play = () => Promise.resolve();
    HTMLMediaElement.prototype.pause = () => {};
    HTMLMediaElement.prototype.load = () => {};
  }
}

describe('App startup renders the main workbench without a React hook-order error', () => {
  let consoleErrors: string[] = [];

  beforeAll(() => {
    installDomStubs();
  });

  beforeEach(() => {
    installWindowGoStub();
    eventHandlers.clear();
    consoleErrors = [];
    vi.spyOn(console, 'error').mockImplementation((...args: any[]) => {
      consoleErrors.push(args.map((a) => (a && a.message) ? a.message : String(a)).join(' '));
    });
    vi.spyOn(console, 'warn').mockImplementation(() => {});
  });

  it('survives the env-check -> main transition', async () => {
    const { noteIntroUnavailable } = await import('../components/startup/hideBootSplash');
    const { default: App } = await import('../App');
    const { ToastProvider } = await import('../components/Toast');
    const { KnowledgeImportProvider } = await import('../components/settings/KnowledgeImportContext');
    const { DialogProvider } = await import('../components/CustomDialog');

    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);

    let thrown: any = null;
    try {
      // Same provider tree as src/main.tsx.
      const tree = (
        <React.StrictMode>
          <ToastProvider>
            <KnowledgeImportProvider>
              <DialogProvider>
                <React.Suspense fallback={<div className="app-loading-shell" />}>
                  <App />
                </React.Suspense>
              </DialogProvider>
            </KnowledgeImportProvider>
          </ToastProvider>
        </React.StrictMode>
      );
      await act(async () => {
        root.render(tree);
      });
      await act(async () => {
        await new Promise((r) => setTimeout(r, 0));
      });

      // The loading gate is active: the main workbench is not mounted yet.
      // #App is the main-UI root, so its absence is the implementation-
      // independent signal that the gate still holds — the splash markup
      // itself is free to change.
      expect(document.querySelector('#App')).toBeNull();

      // The brand clip cannot play in jsdom, so the startup hold releases at once.
      noteIntroUnavailable();

      await act(async () => {
        for (const cb of Array.from(eventHandlers.get('env-check-done') ?? [])) {
          await cb();
        }
        await new Promise((r) => setTimeout(r, 50));
      });
    } catch (err: any) {
      thrown = err;
    }

    const hookOrderErrors = consoleErrors.filter((m) =>
      /Rendered (more|fewer) hooks than/i.test(m) || /Minified React error #(300|310)/.test(m));

    expect(hookOrderErrors, hookOrderErrors.join('\n')).toEqual([]);
    expect(thrown, thrown ? String(thrown?.stack ?? thrown) : '').toBeNull();
    expect(document.querySelector('#App')).not.toBeNull();

    await act(async () => { root.unmount(); });
  }, 180000);
});
