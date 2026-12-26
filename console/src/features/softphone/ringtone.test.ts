import { describe, expect, it } from "vitest";
import { FakeAudioContext } from "../../test/audio";
import { createRingtone } from "./ringtone";

// unlocked is a first gesture: the context exists and has resumed.
async function unlocked(ring: ReturnType<typeof createRingtone>) {
  ring.unlock();
  await Promise.resolve();
  await Promise.resolve();
}

function make(state: "suspended" | "running" = "running") {
  const ctx = new FakeAudioContext(state);
  let made = 0;
  const ring = createRingtone(() => {
    made++;
    return ctx;
  });
  return { ctx, ring, made: () => made };
}

describe("ringtone", () => {
  it("rings 440 Hz and 480 Hz on the audio clock, 1 s on and 3 s off, with ramped edges", async () => {
    const { ctx, ring } = make();
    await unlocked(ring);
    ring.start();
    expect(ring.state()).toBe("ringing");
    expect(ctx.oscillators.map((o) => o.frequency.value).toSorted((a, b) => a - b)).toEqual([440, 480]);
    expect(ctx.oscillators.every((o) => o.started !== null && o.connected.includes(ctx.gains[0]!))).toBe(true);
    const gain = ctx.gains[0]!;
    expect(gain.connected).toContain(ctx.destination);
    const ramps = gain.gain.events.filter((e) => e.kind === "ramp");
    // Peak 0.15, reached in 20 ms; the second cycle starts 4 s after the first.
    expect(Math.max(...ramps.map((e) => e.value))).toBeCloseTo(0.15);
    const rises = ramps.filter((e) => e.value > 0).map((e) => e.at);
    expect(rises[0]).toBeCloseTo(ctx.currentTime + 0.02);
    expect(rises[1]! - rises[0]!).toBeCloseTo(4);
    // Scheduled well ahead, with no timer to keep it going.
    expect(Math.max(...rises)).toBeGreaterThan(ctx.currentTime + 30);
  });

  it("stop ramps to zero, stops and disconnects the oscillators, and is idempotent", async () => {
    const { ctx, ring } = make();
    await unlocked(ring);
    ring.start();
    ring.stop();
    expect(ring.state()).toBe("ready");
    expect(ctx.oscillators.every((o) => o.stopped !== null && o.stopped < ctx.currentTime + 0.1 && o.disconnected)).toBe(true);
    expect(ctx.gains[0]!.gain.events.at(-1)).toMatchObject({ kind: "ramp", value: 0 });
    expect(() => ring.stop()).not.toThrow();
  });

  it("start twice makes one graph", async () => {
    const { ctx, ring } = make();
    await unlocked(ring);
    ring.start();
    ring.start();
    expect(ctx.oscillators).toHaveLength(2);
  });

  it("muted: start creates no oscillator, and muting while ringing stops it", async () => {
    const { ctx, ring } = make();
    await unlocked(ring);
    ring.setMuted(true);
    ring.start();
    expect(ctx.oscillators).toHaveLength(0);
    ring.setMuted(false);
    ring.start();
    expect(ctx.oscillators).toHaveLength(2);
    ring.setMuted(true);
    expect(ctx.oscillators.every((o) => o.stopped !== null)).toBe(true);
    expect(ring.state()).toBe("ready");
  });

  it("before a gesture the ring is skipped, and it starts when the gesture unlocks audio", async () => {
    const { ctx, ring, made } = make("suspended");
    ring.start();
    expect(made()).toBe(0);
    expect(ctx.oscillators).toHaveLength(0);
    expect(ring.state()).toBe("locked");
    ring.unlock();
    await Promise.resolve();
    await Promise.resolve();
    expect(ctx.resumes).toBe(1);
    expect(ctx.oscillators).toHaveLength(2);
    expect(ring.state()).toBe("ringing");
  });

  it("a gesture after the ring was stopped does not start it", async () => {
    const { ctx, ring } = make("suspended");
    ring.start();
    ring.stop();
    ring.unlock();
    await Promise.resolve();
    await Promise.resolve();
    expect(ctx.oscillators).toHaveLength(0);
  });

  it("a suspended context that cannot resume never throws", async () => {
    const { ctx, ring } = make("suspended");
    ctx.failResume = true;
    expect(() => {
      ring.start();
      ring.unlock();
      ring.stop();
    }).not.toThrow();
    await Promise.resolve();
    await Promise.resolve();
    expect(ctx.oscillators).toHaveLength(0);
  });

  it("no AudioContext, or a factory that throws, never throws", () => {
    for (const factory of [() => null, () => { throw new Error("no audio"); }]) {
      const ring = createRingtone(factory);
      expect(() => {
        ring.unlock();
        ring.start();
        ring.setMuted(true);
        ring.setMuted(false);
        ring.stop();
      }).not.toThrow();
      expect(ring.state()).toBe("unavailable");
    }
  });

  it("a graph that throws while building is swallowed", async () => {
    const ctx = new FakeAudioContext("running");
    ctx.createOscillator = () => {
      throw new Error("boom");
    };
    const ring = createRingtone(() => ctx);
    await unlocked(ring);
    expect(() => ring.start()).not.toThrow();
    expect(ring.state()).toBe("ready");
  });

  it("the default factory is window.AudioContext, absent in jsdom", () => {
    const ring = createRingtone();
    expect(() => {
      ring.unlock();
      ring.start();
    }).not.toThrow();
    expect(ring.state()).toBe("unavailable");
  });
});
