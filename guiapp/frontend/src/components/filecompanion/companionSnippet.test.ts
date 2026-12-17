import { describe, expect, it } from "vitest";
import { companionSnippetText } from "./companionSnippet";

describe("companionSnippetText", () => {
    it("keeps delimited math untouched in both formats", () => {
        expect(companionSnippetText(" 段首 $x_i = y$ 段尾 ", "markdown")).toBe("段首 $x_i = y$ 段尾");
        expect(companionSnippetText("段首 $x_i = y$ 段尾", "latex")).toBe("段首 $x_i = y$ 段尾");
    });

    it("wraps a bare formula for Markdown and for LaTeX", () => {
        expect(companionSnippetText("x^2 = y", "markdown")).toBe("$x^2 = y$");
        expect(companionSnippetText("x^2 = y", "latex")).toBe("\\[\nx^2 = y\n\\]");
        expect(companionSnippetText("a = b\nc = d", "markdown")).toBe("$$\na = b\nc = d\n$$");
    });

    it("escapes ordinary prose for LaTeX but not Markdown", () => {
        expect(companionSnippetText("50% 的 A_B", "markdown")).toBe("50% 的 A_B");
        expect(companionSnippetText("50% 的 A_B", "latex")).toBe("50\\% 的 A\\_B");
    });
});
