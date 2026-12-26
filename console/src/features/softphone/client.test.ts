import { SessionState } from "sip.js";
import { describe, expect, it, vi } from "vitest";
import { SipSoftphone } from "./client";

// A fake SIP.js session with a fake session description handler: the
// keypad's DTMF path without an engine or a browser (RFC 4733 via sendDtmf,
// not SIP INFO).
function phoneWith(state: SessionState, sendDtmf: (tones: string, options?: unknown) => boolean) {
  const phone = new SipSoftphone();
  const info = vi.fn<() => void>();
  (phone as unknown as { session: unknown }).session = {
    state,
    info,
    sessionDescriptionHandler: { sendDtmf },
  };
  return { phone, info };
}

describe("SipSoftphone.sendDigits", () => {
  it("sends one digit through sendDtmf, with a duration and a gap, never SIP INFO", () => {
    const sendDtmf = vi.fn<(tones: string, options?: unknown) => boolean>(() => true);
    const { phone, info } = phoneWith(SessionState.Established, sendDtmf);
    expect(phone.sendDigits("5")).toBe(true);
    expect(sendDtmf).toHaveBeenCalledExactlyOnceWith("5", {
      duration: 100,
      interToneGap: 70,
    });
    expect(info).not.toHaveBeenCalled();
  });

  it("accepts star and pound and sends one digit per call, in order", () => {
    const sendDtmf = vi.fn<(tones: string, options?: unknown) => boolean>(() => true);
    const { phone } = phoneWith(SessionState.Established, sendDtmf);
    expect(phone.sendDigits("*#")).toBe(true);
    expect(sendDtmf.mock.calls.map((c) => c[0])).toEqual(["*", "#"]);
  });

  it.each(["", "a", "5a", "12 3", "+1", "\n"])("rejects %j without sending", (digits) => {
    const sendDtmf = vi.fn<(tones: string, options?: unknown) => boolean>(() => true);
    const { phone } = phoneWith(SessionState.Established, sendDtmf);
    expect(phone.sendDigits(digits)).toBe(false);
    expect(sendDtmf).not.toHaveBeenCalled();
  });

  it.each([SessionState.Initial, SessionState.Establishing, SessionState.Terminating, SessionState.Terminated])("returns false before or after an established call (%s)", (state) => {
    const sendDtmf = vi.fn<(tones: string, options?: unknown) => boolean>(() => true);
    const { phone } = phoneWith(state, sendDtmf);
    expect(phone.sendDigits("1")).toBe(false);
    expect(sendDtmf).not.toHaveBeenCalled();
  });

  it("returns false with no session", () => {
    expect(new SipSoftphone().sendDigits("1")).toBe(false);
  });

  it("returns false when the send is refused or throws", () => {
    expect(phoneWith(SessionState.Established, () => false).phone.sendDigits("1")).toBe(false);
    const throwing = phoneWith(SessionState.Established, () => {
      throw new Error("no sender");
    }).phone;
    expect(throwing.sendDigits("1")).toBe(false);
  });

  it("returns false when the handler cannot send DTMF", () => {
    const phone = new SipSoftphone();
    (phone as unknown as { session: unknown }).session = {
      state: SessionState.Established,
      sessionDescriptionHandler: {},
    };
    expect(phone.sendDigits("1")).toBe(false);
  });
});
