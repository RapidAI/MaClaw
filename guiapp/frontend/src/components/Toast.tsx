import React, { createContext, useContext, useState, useCallback, useEffect, useMemo, useRef } from 'react';
import { EventsOn } from '../../wailsjs/runtime';

// ── Types ──

export type ToastType = 'success' | 'error' | 'info' | 'warning';

interface ToastItem {
    id: number;
    message: string;
    type: ToastType;
    duration: number;
}

interface ToastContextValue {
    showToast: (message: string, type?: ToastType, duration?: number) => number;
    dismissToast: (id: number) => void;
}

const ToastContext = createContext<ToastContextValue | null>(null);

export function useToast(): ToastContextValue {
    const ctx = useContext(ToastContext);
    if (!ctx) throw new Error('useToast must be used within ToastProvider');
    return ctx;
}

/**
 * Toast access for components that may render without a ToastProvider (the
 * assistant panel is also mounted in tests and embedded views). Callers fall
 * back to their own local affordance when this returns null.
 */
export function useOptionalToast(): ToastContextValue | null {
    return useContext(ToastContext);
}

// ── Styles ──

const TYPE_STYLES: Record<ToastType, { bg: string; color: string; border: string; icon: string }> = {
    success: {
        bg: 'var(--theme-success-bg, rgba(79, 127, 111, 0.10))',
        color: 'var(--theme-success, #11813a)',
        border: 'var(--theme-success, #11813a)',
        icon: 'OK',
    },
    error: {
        bg: 'var(--theme-danger-bg, #fbf1f0)',
        color: 'var(--theme-danger, #dc1f25)',
        border: 'var(--theme-danger, #dc1f25)',
        icon: 'ERR',
    },
    warning: {
        bg: 'var(--theme-warning-bg, rgba(217, 119, 6, 0.07))',
        color: 'var(--theme-warning, #aa5d05)',
        border: 'var(--theme-warning, #aa5d05)',
        icon: 'WARN',
    },
    info: {
        bg: 'var(--theme-info-bg, #f3f7fb)',
        color: 'var(--theme-primary, #2f5f98)',
        border: 'var(--theme-primary, #2f5f98)',
        icon: 'INFO',
    },
};

const MAX_TOASTS = 5;
let nextId = 0;

// ── Single Toast Item ──

function ToastItemView({ item, onDismiss }: { item: ToastItem; onDismiss: (id: number) => void }) {
    const style = TYPE_STYLES[item.type];
    return (
        <div
            role="alert"
            onClick={() => onDismiss(item.id)}
            style={{
                display: 'flex',
                alignItems: 'center',
                gap: '8px',
                padding: '8px 14px',
                borderRadius: 'var(--radius-sm, 6px)',
                fontSize: '0.8rem',
                fontWeight: 500,
                background: style.bg,
                color: style.color,
                border: `1px solid color-mix(in srgb, ${style.border} 30%, transparent)`,
                boxShadow: 'var(--shadow-md, 0 1px 2px rgba(30,58,95,0.05), 0 4px 12px -2px rgba(30,58,95,0.10))',
                cursor: 'pointer',
                maxWidth: '420px',
                wordBreak: 'break-word',
                animation: 'toast-slide-in 0.25s ease-out',
                backdropFilter: 'blur(6px)',
            }}
        >
            <span style={{ fontSize: '0.9rem', flexShrink: 0 }}>{style.icon}</span>
            <span style={{ flex: 1 }}>{item.message}</span>
        </div>
    );
}

// ── Provider ──

export function ToastProvider({ children }: { children: React.ReactNode }) {
    const [toasts, setToasts] = useState<ToastItem[]>([]);
    const timersRef = useRef<Map<number, ReturnType<typeof setTimeout>>>(new Map());

    const dismiss = useCallback((id: number) => {
        setToasts(prev => prev.filter(t => t.id !== id));
        const timer = timersRef.current.get(id);
        if (timer) { clearTimeout(timer); timersRef.current.delete(id); }
    }, []);

    const showToast = useCallback((message: string, type: ToastType = 'info', duration: number = 3000): number => {
        const id = ++nextId;
        setToasts(prev => [...prev.slice(-(MAX_TOASTS - 1)), { id, message, type, duration }]);
        if (duration > 0) {
            const timer = setTimeout(() => dismiss(id), duration);
            timersRef.current.set(id, timer);
        }
        return id;
    }, [dismiss]);

    // Listen for Go backend "show-toast" events
    useEffect(() => {
        const handler = (data: { message: string; type?: string; duration?: number }) => {
            const t = (data.type as ToastType) || 'info';
            showToast(data.message, t, data.duration ?? 3000);
        };
        const off = EventsOn('show-toast', handler);
        return () => { off?.(); };
    }, [showToast]);

    // Cleanup timers on unmount
    useEffect(() => {
        return () => {
            timersRef.current.forEach(t => clearTimeout(t));
        };
    }, []);

    // The context value is consumed by every toast caller in the app. A new
    // object literal on each render made every consumer re-render whenever
    // the provider did, even when neither callback had changed.
    const contextValue = useMemo(() => ({ showToast, dismissToast: dismiss }), [showToast, dismiss]);

    return (
        <ToastContext.Provider value={contextValue}>
            {children}
            {/* Toast container — fixed bottom-center */}
            {toasts.length > 0 && (
                <div
                    style={{
                        position: 'fixed',
                        bottom: '24px',
                        left: '50%',
                        transform: 'translateX(-50%)',
                        zIndex: 6000,
                        display: 'flex',
                        flexDirection: 'column',
                        gap: '6px',
                        alignItems: 'center',
                        pointerEvents: 'auto',
                    }}
                >
                    {toasts.map(item => (
                        <ToastItemView key={item.id} item={item} onDismiss={dismiss} />
                    ))}
                </div>
            )}
        </ToastContext.Provider>
    );
}
