import { afterEach, describe, expect, it, vi } from 'vitest';
import { logBubaoWorkbench } from '../bubaoWorkbenchDiag';

// 布宝工作台诊断日志。
//
// 钉住两条契约：桥在的时候 payload 带 tag/stage/level，字段是操作性的
// （用户正文只发长度）；桥不在（预览页、测试）时只留 console，绝不抛错。

type Payload = Record<string, unknown>;

describe('布宝工作台诊断日志', () => {
    const originalGo = (window as any).go;

    afterEach(() => {
        (window as any).go = originalGo;
        vi.restoreAllMocks();
    });

    it('payload 带 tag/stage/level，操作字段原样保留', () => {
        const received: Payload[] = [];
        (window as any).go = {
            main: {
                App: {
                    LogFrontendDiagnostic: (payload: Payload) => {
                        received.push(payload);
                    },
                },
            },
        };
        const info = vi.spyOn(console, "info").mockImplementation(() => {});
        logBubaoWorkbench("turn", { kind: "create_task", reply_len: 18 });
        expect(received).toHaveLength(1);
        expect(received[0].tag).toBe("bubao-workbench");
        expect(received[0].stage).toBe("turn");
        expect(received[0].level).toBe("info");
        expect(received[0].kind).toBe("create_task");
        expect(received[0].reply_len).toBe(18);
        expect(typeof received[0].ts).toBe("number");
        expect(info).toHaveBeenCalled();
    });

    it('error/warn 级别走对应的 console 通道', () => {
        (window as any).go = { main: { App: { LogFrontendDiagnostic: () => {} } } };
        const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
        const error = vi.spyOn(console, "error").mockImplementation(() => {});
        logBubaoWorkbench("compose", { ok: false }, "warn");
        logBubaoWorkbench("compose", { error: true }, "error");
        expect(warn).toHaveBeenCalledTimes(1);
        expect(error).toHaveBeenCalledTimes(1);
    });

    it('桥缺失时不抛错，只留 console', () => {
        delete (window as any).go;
        const info = vi.spyOn(console, "info").mockImplementation(() => {});
        expect(() => logBubaoWorkbench("turn", { kind: "status_query" })).not.toThrow();
        expect(info).toHaveBeenCalled();
    });

    it('桥抛错时被吞掉', () => {
        (window as any).go = {
            main: {
                App: {
                    LogFrontendDiagnostic: () => {
                        throw new Error("bridge down");
                    },
                },
            },
        };
        vi.spyOn(console, "info").mockImplementation(() => {});
        expect(() => logBubaoWorkbench("turn", {})).not.toThrow();
    });
});
