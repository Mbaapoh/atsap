import type { RingContext } from "../features/softphone/ringtone";

// A fake AudioContext for the ringtone tests: it records the oscillators
// and gain automation instead of making sound.
export class FakeParam {
  events: { kind: string; value: number; at: number }[] = [];
  value = 0;
  setValueAtTime(value: number, at: number) {
    this.events.push({ kind: "set", value, at });
    return this;
  }
  linearRampToValueAtTime(value: number, at: number) {
    this.events.push({ kind: "ramp", value, at });
    return this;
  }
  cancelScheduledValues(at: number) {
    this.events.push({ kind: "cancel", value: 0, at });
    return this;
  }
}

export class FakeNode {
  connected: FakeNode[] = [];
  disconnected = false;
  connect(to: FakeNode) {
    this.connected.push(to);
    return to;
  }
  disconnect() {
    this.disconnected = true;
  }
}

export class FakeOscillator extends FakeNode {
  frequency = new FakeParam();
  type = "sine";
  started: number | null = null;
  stopped: number | null = null;
  start(at = 0) {
    this.started = at;
  }
  stop(at = 0) {
    this.stopped = at;
  }
}

export class FakeGain extends FakeNode {
  gain = new FakeParam();
}

export class FakeAudioContext implements RingContext {
  state: "suspended" | "running" | "closed" = "suspended";
  currentTime = 10;
  destination = new FakeNode();
  oscillators: FakeOscillator[] = [];
  gains: FakeGain[] = [];
  resumes = 0;
  failResume = false;
  constructor(state: "suspended" | "running" = "suspended") {
    this.state = state;
  }
  resume() {
    this.resumes++;
    if (this.failResume) return Promise.reject(new Error("blocked"));
    this.state = "running";
    return Promise.resolve();
  }
  createOscillator() {
    const o = new FakeOscillator();
    this.oscillators.push(o);
    return o;
  }
  createGain() {
    const g = new FakeGain();
    this.gains.push(g);
    return g;
  }
}
