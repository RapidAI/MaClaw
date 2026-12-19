// @vitest-environment jsdom
import { act, fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { useModalEscapeClose } from "../useModalEscapeClose";

function Probe({ name, active, disabled, onClose }: {
    name: string;
    active: boolean;
    disabled?: boolean;
    onClose: () => void;
}) {
    useModalEscapeClose(active, onClose, disabled);
    return <div data-testid={name} />;
}

const pressEscape = () => {
    act(() => { fireEvent.keyDown(window, { key: "Escape" }); });
};

describe("useModalEscapeClose", () => {
    it("closes the open modal on Escape and stops listening once it is closed", () => {
        const onClose = vi.fn();
        const { rerender } = render(<Probe name="a" active onClose={onClose} />);
        pressEscape();
        expect(onClose).toHaveBeenCalledTimes(1);

        rerender(<Probe name="a" active={false} onClose={onClose} />);
        pressEscape();
        expect(onClose).toHaveBeenCalledTimes(1);
    });

    it("ignores Escape while disabled and ignores other keys", () => {
        const onClose = vi.fn();
        const { rerender } = render(<Probe name="a" active disabled onClose={onClose} />);
        pressEscape();
        act(() => { fireEvent.keyDown(window, { key: "Enter" }); });
        expect(onClose).not.toHaveBeenCalled();

        rerender(<Probe name="a" active onClose={onClose} />);
        pressEscape();
        expect(onClose).toHaveBeenCalledTimes(1);
    });

    it("closes only the most recently opened of two stacked modals per keypress", () => {
        const closeBottom = vi.fn();
        const closeTop = vi.fn();
        const { rerender } = render(
            <>
                <Probe name="bottom" active onClose={closeBottom} />
                <Probe name="top" active={false} onClose={closeTop} />
            </>,
        );
        // The top modal opens later, the way a real stack does.
        rerender(
            <>
                <Probe name="bottom" active onClose={closeBottom} />
                <Probe name="top" active onClose={closeTop} />
            </>,
        );
        pressEscape();
        expect(closeTop).toHaveBeenCalledTimes(1);
        expect(closeBottom).not.toHaveBeenCalled();

        // The top modal is gone; the next Escape reaches the one beneath.
        rerender(<Probe name="bottom" active onClose={closeBottom} />);
        pressEscape();
        expect(closeBottom).toHaveBeenCalledTimes(1);
        expect(closeTop).toHaveBeenCalledTimes(1);
    });

    it("does not re-subscribe when the close callback or disabled flag changes", () => {
        const { rerender } = render(<Probe name="a" active onClose={() => undefined} />);
        const spy = vi.spyOn(window, "addEventListener");
        rerender(<Probe name="a" active onClose={() => undefined} />);
        rerender(<Probe name="a" active disabled onClose={() => undefined} />);
        rerender(<Probe name="a" active onClose={() => undefined} />);
        expect(spy.mock.calls.filter(([type]) => type === "keydown")).toHaveLength(0);
        spy.mockRestore();
    });
});
