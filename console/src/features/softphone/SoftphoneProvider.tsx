import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useSession } from "../auth/adapter";
import { createRingtone, type Ringtone } from "./ringtone";
import type { CallState, RegistrationState, Softphone, SoftphoneConnection } from "./client";

// The browser phone lives above the route tree so its registration and an
// incoming call survive navigation (D-81), including the sign-in and
// tenant-choice screens. The SIP password never enters React state here:
// it is passed to the client and held only by SIP.js for this page.
//
// The phone follows the session (identity/sessions, design 7): when the
// session leaves signed-in or the tenant changes, the provider hangs up,
// unregisters and forgets the number and password, and does not
// reconnect until the person connects again.

export interface SoftphoneApi {
  registration: RegistrationState;
  call: CallState;
  remote: string | null;
  // answeredAt is when the call in progress was answered (ms since the
  // epoch), set on its first in-call and null otherwise, so a timer shown
  // anywhere in the shell survives navigation.
  answeredAt: number | null;
  number: string | null;
  muted: boolean;
  // digits are the DTMF digits sent in the call in progress, cleared when
  // it ends, so the keypad's readout survives navigation.
  digits: string;
  // ringtoneMuted is the per-browser Mute ringtone preference.
  ringtoneMuted: boolean;
  setRingtoneMuted: (muted: boolean) => void;
  error: string | null;
  connect: (connection: SoftphoneConnection) => Promise<void>;
  disconnect: () => Promise<void>;
  callNumber: (destination: string) => Promise<void>;
  answer: () => Promise<void>;
  reject: () => Promise<void>;
  hangup: () => Promise<void>;
  toggleMute: () => void;
  // sendDigits sends DTMF in the established call; false when it could not.
  sendDigits: (digits: string) => boolean;
  dismiss: () => void;
}

const SoftphoneContext = createContext<SoftphoneApi | null>(null);

// callInProgress is true while ending the session would end a call.
export function callInProgress(call: CallState): boolean {
  return call === "calling" || call === "incoming" || call === "in-call";
}

const MUTED_KEY = "atsap.phone.ringtoneMuted";

// Storage may be absent or throw (private modes, policy): the preference
// then lives in memory for this page only, unmuted by default.
function readMuted(): boolean {
  try {
    return localStorage.getItem(MUTED_KEY) === "true";
  } catch {
    return false;
  }
}
function writeMuted(muted: boolean) {
  try {
    localStorage.setItem(MUTED_KEY, String(muted));
  } catch {
    // Not remembered across a reload; still applied now.
  }
}

// detached is the delegate a client gets once the provider has let it go:
// its late events (an unregister finishing after a tenant switch) must not
// overwrite the state of the connection that replaced it.
const detached: Softphone["delegate"] = { onRegistration() {}, onCall() {} };

// loadSipSoftphone loads SIP.js only when someone actually connects.
async function loadSipSoftphone(): Promise<Softphone> {
  const { SipSoftphone } = await import("./client");
  return new SipSoftphone();
}

export function SoftphoneProvider({
  children,
  client,
  load = loadSipSoftphone,
  ringtone,
}: {
  children: ReactNode;
  client?: Softphone;
  // load creates the SIP client; tests replace it to hold the lazy import.
  load?: () => Promise<Softphone>;
  // ringtone plays the incoming-call ring; tests replace it.
  ringtone?: Ringtone;
}) {
  const session = useSession();
  const fixed = useRef(client);
  const loader = useRef(load);
  const current = useRef<Softphone | null>(client ?? null);
  // active is the client holding a connection (and so a password); null
  // once disconnect has started, so a second disconnect is a no-op.
  const active = useRef<Softphone | null>(null);
  // generation changes whenever the phone is disconnected or its scope
  // changes; a connect that started under an older generation is stale
  // and must neither publish state nor stay connected.
  const generation = useRef(0);
  const [registration, setRegistration] = useState<RegistrationState>("idle");
  const [call, setCall] = useState<CallState>("idle");
  const [remote, setRemote] = useState<string | null>(null);
  const [answeredAt, setAnsweredAt] = useState<number | null>(null);
  const [number, setNumber] = useState<string | null>(null);
  const [muted, setMuted] = useState(false);
  const [digits, setDigits] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [ring] = useState<Ringtone>(() => ringtone ?? createRingtone());
  const [ringtoneMuted, setMutedState] = useState(readMuted);

  // The ringtone follows the preference, and the call: it rings while the
  // call is incoming and stops on any other state and on unmount.
  useEffect(() => ring.setMuted(ringtoneMuted), [ring, ringtoneMuted]);
  useEffect(() => {
    if (call === "incoming") ring.start();
    else ring.stop();
  }, [ring, call]);
  useEffect(() => () => ring.stop(), [ring]);

  // Browsers allow audio only after a gesture: the first one unlocks it,
  // never blocks it (capture, passive) and removes the listeners.
  useEffect(() => {
    const events = ["pointerdown", "keydown"] as const;
    const unlock = () => {
      for (const e of events) window.removeEventListener(e, unlock, true);
      ring.unlock();
    };
    for (const e of events) window.addEventListener(e, unlock, { capture: true, passive: true });
    return () => {
      for (const e of events) window.removeEventListener(e, unlock, true);
    };
  }, [ring]);

  const setRingtoneMuted = useCallback((choice: boolean) => {
    setMutedState(choice);
    writeMuted(choice);
  }, []);

  const bind = useCallback((phone: Softphone) => {
    phone.delegate = {
      onRegistration(state, message) {
        setRegistration(state);
        if (state === "error") setError(message ?? "The browser phone could not register.");
      },
      onCall(state, who, message) {
        setCall(state);
        if (who !== undefined) setRemote(who);
        // A repeated in-call (a re-INVITE) keeps the moment of answer.
        if (state === "in-call") setAnsweredAt((at) => at ?? Date.now());
        else setAnsweredAt(null);
        if (state === "idle" || state === "ended") setMuted(false);
        if (state !== "in-call") setDigits("");
        if (message) setError(message);
      },
    };
  }, []);

  const getClient = useCallback(async (): Promise<Softphone> => {
    if (current.current) return current.current;
    const phone = await loader.current();
    current.current = phone;
    return phone;
  }, []);

  // release lets a client go: it stops reporting to this provider, then
  // hangs up and unregisters.
  const release = useCallback(async (phone: Softphone) => {
    phone.delegate = detached;
    if (!fixed.current && current.current === phone) current.current = null;
    await phone.disconnect();
  }, []);

  const connect = useCallback(
    async (connection: SoftphoneConnection) => {
      const started = generation.current;
      const stale = () => generation.current !== started;
      // abandon ends a stale connect's client, unless a newer connect has
      // since taken the same client (a fixed one) as its own.
      const abandon = async (phone: Softphone) => {
        if (active.current !== phone) await release(phone);
      };
      setError(null);
      setRemote(null);
      let phone: Softphone | null = null;
      try {
        phone = await getClient();
        // The session ended or the tenant changed while SIP.js loaded.
        if (stale()) {
          await abandon(phone);
          return;
        }
        bind(phone);
        active.current = phone;
        setNumber(connection.number ?? null);
        await phone.connect(connection);
        // The scope changed while registering: the disconnect that ran
        // then may have raced the registration, so end it again.
        if (stale()) await abandon(phone);
      } catch {
        if (stale()) {
          if (phone) await abandon(phone).catch(() => undefined);
          return;
        }
        setRegistration("error");
        setError("The browser phone could not connect. Check the extension password and signalling address.");
      }
    },
    [bind, getClient, release],
  );

  const disconnect = useCallback(async () => {
    generation.current++;
    const phone = active.current;
    active.current = null;
    if (!fixed.current) current.current = null;
    // The page forgets the connection at once, even if the unregister is
    // slow to finish; release detaches the old client before awaiting it,
    // so its late events cannot overwrite a newer connection.
    setRegistration("idle");
    setCall("idle");
    setRemote(null);
    setAnsweredAt(null);
    setNumber(null);
    setMuted(false);
    setDigits("");
    setError(null);
    if (phone) await release(phone);
  }, [release]);

  // scope is the session the phone belongs to: the tenant while signed
  // in, nothing otherwise. Any change ends the phone, without asking: an
  // expiry or withdrawal has nobody to ask, and Sign out and Switch tenant
  // asked already. A connect still loading SIP.js is made stale too.
  const scope = session.status === "signed-in" ? (session.access?.tenantId ?? null) : null;
  const previous = useRef(scope);
  useEffect(() => {
    if (previous.current === scope) return;
    previous.current = scope;
    generation.current++;
    if (active.current) void disconnect().catch(() => undefined);
  }, [scope, disconnect]);

  // Leaving the page (close, reload, navigating away, bfcache) ends a call
  // in progress best-effort, so the far end gets a BYE instead of silence
  // (OQ-2). The hang-up is only started, never awaited, and nothing is
  // asked. The listeners exist only while a call does.
  const calling = callInProgress(call);
  useEffect(() => {
    if (!calling) return undefined;
    let ended = false;
    const leave = () => {
      if (ended) return;
      ended = true;
      void current.current?.hangup().catch(() => undefined);
    };
    window.addEventListener("pagehide", leave);
    window.addEventListener("beforeunload", leave);
    return () => {
      window.removeEventListener("pagehide", leave);
      window.removeEventListener("beforeunload", leave);
    };
  }, [calling]);

  const callNumber = useCallback(
    async (destination: string) => {
      setError(null);
      await current.current?.call(destination);
    },
    [],
  );
  const answer = useCallback(async () => {
    await current.current?.answer();
  }, []);
  const reject = useCallback(async () => {
    await current.current?.reject();
  }, []);
  const hangup = useCallback(async () => {
    await current.current?.hangup();
  }, []);
  const toggleMute = useCallback(() => {
    setMuted((m) => {
      current.current?.mute(!m);
      return !m;
    });
  }, []);
  const sendDigits = useCallback((sent: string) => {
    if (!current.current?.sendDigits(sent)) return false;
    setDigits((d) => d + sent);
    return true;
  }, []);
  const dismiss = useCallback(() => {
    setCall("idle");
    setDigits("");
    setRemote(null);
    setAnsweredAt(null);
    setError(null);
  }, []);

  const value = useMemo<SoftphoneApi>(
    () => ({ registration, call, remote, answeredAt, number, muted, digits, ringtoneMuted, setRingtoneMuted, error, connect, disconnect, callNumber, answer, reject, hangup, toggleMute, sendDigits, dismiss }),
    [registration, call, remote, answeredAt, number, muted, digits, ringtoneMuted, setRingtoneMuted, error, connect, disconnect, callNumber, answer, reject, hangup, toggleMute, sendDigits, dismiss],
  );
  return <SoftphoneContext.Provider value={value}>{children}</SoftphoneContext.Provider>;
}

// useOptionalSoftphone is the phone when one is provided, else null, for
// screens (Account, the tenant switch) that also render without it.
export function useOptionalSoftphone(): SoftphoneApi | null {
  return useContext(SoftphoneContext);
}

export function useSoftphone(): SoftphoneApi {
  const api = useContext(SoftphoneContext);
  if (!api) throw new Error("useSoftphone must be used inside SoftphoneProvider");
  return api;
}
