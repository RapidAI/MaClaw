import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { AIAssistantErrorBoundary } from '../AIAssistantErrorBoundary';

function Boom({ shouldThrow }: { shouldThrow: boolean }) {
    if (shouldThrow) {
        const err = new Error('Minified React error #185');
        err.stack = 'Error: Minified React error #185\n    at ot (http://wails.localhost/react-vendor.js:40:1)\n    at scheduleUpdate (http://wails.localhost/app.js:12:3)';
        throw err;
    }
    return <div data-testid="panel-ok">ok</div>;
}

describe('AIAssistantErrorBoundary', () => {
    const logMock = vi.fn().mockResolvedValue(undefined);
    let errorSpy: ReturnType<typeof vi.spyOn>;

    beforeEach(() => {
        logMock.mockClear();
        errorSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined);
        (window as unknown as { go?: unknown }).go = {
            main: { App: { LogFrontendDiagnostic: logMock } },
        };
    });

    afterEach(() => {
        errorSpy.mockRestore();
        delete (window as unknown as { go?: unknown }).go;
    });

    it('renders children when healthy', () => {
        render(
            <AIAssistantErrorBoundary lang="zh">
                <Boom shouldThrow={false} />
            </AIAssistantErrorBoundary>,
        );
        expect(screen.getByTestId('panel-ok').textContent).toBe('ok');
        expect(logMock).not.toHaveBeenCalled();
    });

    it('catches render errors, logs componentStack and filtered js frames, and supports retry', () => {
        let shouldThrow = true;
        function Controlled() {
            return <Boom shouldThrow={shouldThrow} />;
        }

        render(
            <AIAssistantErrorBoundary lang="zh">
                <Controlled />
            </AIAssistantErrorBoundary>,
        );

        expect(screen.getByTestId('ai-assistant-crash')).toBeTruthy();
        expect(screen.getByTestId('ai-assistant-crash').textContent).toContain('Minified React error #185');
        expect(logMock).toHaveBeenCalledTimes(1);
        const payload = logMock.mock.calls[0][0] as Record<string, unknown>;
        expect(payload.tag).toBe('frontend-issue');
        expect(payload.area).toBe('ai-assistant-crash');
        expect(String(payload.componentStack || '')).toContain('Boom');
        expect(String(payload.stack || '')).toBe('at ot (http://wails.localhost/react-vendor.js:40:1) | at scheduleUpdate (http://wails.localhost/app.js:12:3)');

        shouldThrow = false;
        fireEvent.click(screen.getByTestId('ai-assistant-crash-retry'));
        expect(screen.getByTestId('panel-ok').textContent).toBe('ok');
    });
});
