import { describe, expect, it } from "vitest";
import { GUI_NAV_IDS, guiNavAction, isExternalBannerLink, parseGuiNavLink } from "./guiNavLink";

describe("parseGuiNavLink", () => {
    it("accepts a canonical feature link and its case variants", () => {
        expect(parseGuiNavLink("maclaw://nav/knowledge")).toBe("knowledge");
        expect(parseGuiNavLink("  MACLAW://NAV/Knowledge/ ")).toBe("knowledge");
    });

    it("rejects external, unknown, and decorated links", () => {
        expect(parseGuiNavLink("https://example.com/launch")).toBeNull();
        expect(parseGuiNavLink("javascript:alert(1)")).toBeNull();
        expect(parseGuiNavLink("maclaw://nav/not-a-page")).toBeNull();
        expect(parseGuiNavLink("maclaw://nav/knowledge?x=1")).toBeNull();
        expect(parseGuiNavLink("maclaw://nav/knowledge#top")).toBeNull();
        expect(parseGuiNavLink("maclaw://nav/knowledge/../bots")).toBeNull();
        expect(parseGuiNavLink("maclaw://nav/../bots")).toBeNull();
        expect(parseGuiNavLink("maclaw://credit/ABCDEF2345")).toBeNull();
        expect(parseGuiNavLink("")).toBeNull();
    });
});

describe("isExternalBannerLink", () => {
    it("accepts an http(s) URL with a host and rejects everything else", () => {
        expect(isExternalBannerLink(" HTTPS://Example.com/a ")).toBe(true);
        expect(isExternalBannerLink("https://")).toBe(false);
        expect(isExternalBannerLink("javascript:alert(1)")).toBe(false);
        expect(isExternalBannerLink("maclaw://nav/knowledge")).toBe(false);
    });
});

describe("guiNavAction", () => {
    it("maps every rail page onto the same navigation the rail uses", () => {
        expect(GUI_NAV_IDS).toHaveLength(19);
        expect(guiNavAction("workbench")).toEqual({ kind: "assistant", focus: "tasks" });
        expect(guiNavAction("employees")).toEqual({ kind: "assistant", focus: "employees" });
        expect(guiNavAction("tasks")).toEqual({ kind: "tasks" });
        expect(guiNavAction("experts")).toEqual({ kind: "tool", tool: "utilities" });
        expect(guiNavAction("files")).toEqual({ kind: "tool", tool: "files" });
        expect(guiNavAction("latex-templates")).toEqual({ kind: "tool", tool: "latex-templates" });
        expect(guiNavAction("knowledge")).toEqual({ kind: "settings", tab: "knowledge", solo: false });
        expect(guiNavAction("email")).toEqual({ kind: "settings", tab: "email", solo: true });
        expect(guiNavAction("bots")).toEqual({ kind: "tool", tool: "bots" });
        expect(guiNavAction("nope")).toBeNull();
        for (const id of GUI_NAV_IDS) {
            expect(guiNavAction(id), id).not.toBeNull();
        }
    });
});
