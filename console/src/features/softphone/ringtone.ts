// The incoming-call ringtone, synthesised with the Web Audio API: no asset
// and no dependency (softphone-keypad-ringtone, design D3). A 440 Hz and a
// 480 Hz oscillator are gated by one gain node on the audio clock: 1 s on,
// 3 s off, with 20 ms ramps so the edges do not click. The whole cadence is
// scheduled ahead on the context's clock, so a hidden tab, whose timers are
// throttled, keeps ringing. Nothing here throws: audio is a courtesy and
// the call must stay answerable whatever the browser allows.

interface RingParam {
  value: number;
  setValueAtTime(value: number, at: number): unknown;
  linearRampToValueAtTime(value: number, at: number): unknown;
  cancelScheduledValues(at: number): unknown;
}
interface RingNode {
  connect(to: unknown): unknown;
  disconnect(): void;
}
interface RingOscillator extends RingNode {
  type: string;
  frequency: RingParam;
  start(at?: number): void;
  stop(at?: number): void;
}
interface RingGain extends RingNode {
  gain: RingParam;
}

// RingContext is the part of AudioContext the ringtone uses; tests fake it.
export interface RingContext {
  readonly state: string;
  readonly currentTime: number;
  readonly destination: unknown;
  resume(): Promise<void>;
  createOscillator(): RingOscillator;
  createGain(): RingGain;
}

// "unavailable": no AudioContext. "locked": none running yet (no gesture).
// "ready": able to ring. "ringing": the graph is playing.
export type RingState = "unavailable" | "locked" | "ready" | "ringing";

export interface Ringtone {
  start(): void;
  stop(): void;
  // unlock creates the context if absent and resumes it; call it from a
  // user gesture. A ring wanted in the meantime starts when it resumes.
  unlock(): void;
  setMuted(muted: boolean): void;
  state(): RingState;
}

const FREQUENCIES = [440, 480];
const PEAK = 0.15;
const RAMP = 0.02;
const ON = 1;
const PERIOD = 4;
// Cycles scheduled up front: two minutes, far beyond any ring timeout.
const CYCLES = 30;
const FADE = 0.02;

function browserContext(): RingContext | null {
  const Ctor: unknown = Reflect.get(window, "AudioContext");
  if (typeof Ctor !== "function") return null;
  const made: RingContext = Reflect.construct(Ctor, []);
  return made;
}

export function createRingtone(factory: () => RingContext | null = browserContext): Ringtone {
  let ctx: RingContext | null = null;
  let unavailable = false;
  let muted = false;
  // wanted is a ring asked for and not yet stopped, whether or not audio
  // was allowed to play it.
  let wanted = false;
  let playing: { oscillators: RingOscillator[]; gain: RingGain } | null = null;

  function context(): RingContext | null {
    if (ctx) return ctx;
    if (unavailable) return null;
    try {
      ctx = factory();
    } catch {
      ctx = null;
    }
    if (!ctx) unavailable = true;
    return ctx;
  }

  function halt() {
    const graph = playing;
    playing = null;
    if (!graph || !ctx) return;
    try {
      const now = ctx.currentTime;
      graph.gain.gain.cancelScheduledValues(now);
      graph.gain.gain.setValueAtTime(0, now);
      graph.gain.gain.linearRampToValueAtTime(0, now + FADE);
      for (const o of graph.oscillators) {
        o.stop(now + FADE);
        o.disconnect();
      }
      graph.gain.disconnect();
    } catch {
      // Already stopped or torn down: nothing to undo.
    }
  }

  function begin() {
    if (playing || !wanted || muted || !ctx || ctx.state !== "running") return;
    try {
      const at = ctx.currentTime;
      const gain = ctx.createGain();
      gain.connect(ctx.destination);
      gain.gain.setValueAtTime(0, at);
      for (let i = 0; i < CYCLES; i++) {
        const t = at + i * PERIOD;
        gain.gain.linearRampToValueAtTime(PEAK, t + RAMP);
        gain.gain.setValueAtTime(PEAK, t + ON - RAMP);
        gain.gain.linearRampToValueAtTime(0, t + ON);
        gain.gain.setValueAtTime(0, t + PERIOD);
      }
      const oscillators = FREQUENCIES.map((hz) => {
        const o = ctx!.createOscillator();
        o.type = "sine";
        o.frequency.value = hz;
        o.connect(gain);
        o.start(at);
        o.stop(at + CYCLES * PERIOD);
        return o;
      });
      playing = { oscillators, gain };
    } catch {
      playing = null;
    }
  }

  return {
    start() {
      wanted = true;
      // Only an existing, running context rings: creating one needs a
      // gesture, which unlock() takes.
      begin();
    },
    stop() {
      wanted = false;
      halt();
    },
    unlock() {
      const c = context();
      if (!c) return;
      try {
        void c.resume().then(begin, () => undefined);
      } catch {
        // A context that cannot resume stays silent.
      }
    },
    setMuted(m) {
      muted = m;
      if (m) halt();
      else begin();
    },
    state() {
      if (unavailable) return "unavailable";
      if (playing) return "ringing";
      return ctx && ctx.state === "running" ? "ready" : "locked";
    },
  };
}
