import { fireEvent, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { Keypad } from "./Keypad";

const NAMES = ["1", "2", "3", "4", "5", "6", "7", "8", "9", "star", "0", "pound"];

describe("Keypad", () => {
  it("is a labelled group of twelve native buttons in keypad order", () => {
    render(<Keypad digits="" onSend={() => true} />);
    const group = screen.getByRole("group", { name: "Keypad" });
    const buttons = within(group).getAllByRole("button");
    expect(buttons.map((b) => b.getAttribute("aria-label") ?? b.textContent)).toEqual(NAMES);
    expect(buttons.map((b) => b.textContent)).toEqual(["1", "2", "3", "4", "5", "6", "7", "8", "9", "*", "0", "#"]);
    for (const b of buttons) expect(b).toHaveAttribute("type", "button");
    expect(screen.getByRole("button", { name: "star" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "pound" })).toBeInTheDocument();
  });

  it("a press calls onSend once with that digit", async () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => true);
    render(<Keypad digits="" onSend={onSend} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "5" }));
    expect(onSend).toHaveBeenCalledExactlyOnceWith("5");
  });

  it("Enter and Space press the focused button natively", async () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => true);
    const user = userEvent.setup();
    render(<Keypad digits="" onSend={onSend} />);
    screen.getByRole("button", { name: "1" }).focus();
    await user.keyboard("{Enter}");
    await user.keyboard(" ");
    expect(onSend.mock.calls).toEqual([["1"], ["1"]]);
  });

  it("typing 7, star or pound with focus in the group sends once; a held key sends once", async () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => true);
    render(<Keypad digits="" onSend={onSend} />);
    const target = screen.getByRole("button", { name: "2" });
    target.focus();
    fireEvent.keyDown(target, { key: "7" });
    fireEvent.keyDown(target, { key: "*" });
    fireEvent.keyDown(target, { key: "#" });
    fireEvent.keyDown(target, { key: "9" });
    fireEvent.keyDown(target, { key: "9", repeat: true });
    fireEvent.keyDown(target, { key: "9", repeat: true });
    expect(onSend.mock.calls).toEqual([["7"], ["*"], ["#"], ["9"]]);
  });

  it("ignores other keys and modified keys", () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => true);
    render(<Keypad digits="" onSend={onSend} />);
    const target = screen.getByRole("button", { name: "2" });
    for (const key of ["a", "Tab", "Enter", " ", "ArrowDown", "10"]) fireEvent.keyDown(target, { key });
    fireEvent.keyDown(target, { key: "5", ctrlKey: true });
    fireEvent.keyDown(target, { key: "5", metaKey: true });
    fireEvent.keyDown(target, { key: "5", altKey: true });
    expect(onSend).not.toHaveBeenCalled();
  });

  it("does not send for keys typed outside the group", async () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => true);
    render(
      <div>
        <input aria-label="Elsewhere" />
        <Keypad digits="" onSend={onSend} />
      </div>,
    );
    await userEvent.setup().type(screen.getByLabelText("Elsewhere"), "123*#");
    fireEvent.keyDown(document.body, { key: "5" });
    expect(onSend).not.toHaveBeenCalled();
  });

  it("shows the digits sent in a quiet readout, not a live region, described by the group", () => {
    const { container } = render(<Keypad digits="12*" onSend={() => true} />);
    const group = screen.getByRole("group", { name: "Keypad" });
    const readout = screen.getByText("12*");
    expect(group.getAttribute("aria-describedby")).toBe(readout.id);
    expect(readout.closest("[aria-live]")).toBeNull();
    expect(readout.closest("[role=status],[role=alert],[role=log]")).toBeNull();
    expect(container.querySelector("[aria-live],[role=status],[role=alert],[role=log],[aria-pressed]")).toBeNull();
    expect(screen.getByText(/Digits sent/)).toBeInTheDocument();
  });

  it("shows at most the last 32 digits", () => {
    const digits = "1".repeat(10) + "2".repeat(32);
    render(<Keypad digits={digits} onSend={() => true} />);
    expect(screen.getByText("2".repeat(32))).toBeInTheDocument();
    expect(screen.queryByText(digits)).toBeNull();
  });

  it("disables the buttons once a send is refused", async () => {
    const onSend = vi.fn<(digit: string) => boolean>(() => false);
    const user = userEvent.setup();
    render(<Keypad digits="" onSend={onSend} />);
    await user.click(screen.getByRole("button", { name: "5" }));
    for (const b of within(screen.getByRole("group", { name: "Keypad" })).getAllByRole("button")) expect(b).toBeDisabled();
  });
});
