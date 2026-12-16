import { describe, expect, it, vi } from "vitest";

vi.mock("../../../../wailsjs/go/main/App", () => ({}));

import {
    bubaoIntakeShadowBindingAvailable,
    recordBubaoIntakeShadow,
} from "../bubaoIntakeShadow";

describe("bubaoIntakeShadow missing binding", () => {
    it("reports unavailable and does nothing without the binding", () => {
        expect(bubaoIntakeShadowBindingAvailable()).toBe(false);
        expect(() => recordBubaoIntakeShadow({ text: "看下进度", kind: "status_query" })).not.toThrow();
    });
});
