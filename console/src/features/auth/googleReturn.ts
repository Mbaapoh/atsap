// The page a Google sign-in started from survives the round trip to
// Google in sessionStorage (this tab only), read once on the callback
// (console-review-fixes design decision 9). Storage that throws never
// stops a sign-in: the person lands on "/" instead.

import { isLocalPath } from "./routerState";

const RETURN_TO_KEY = "atsapbx.google.returnTo";

// rememberGoogleReturn keeps the local path to come back to after Google.
export function rememberGoogleReturn(path: string): void {
  try {
    sessionStorage.setItem(RETURN_TO_KEY, path);
  } catch {
    // Storage disabled: the callback falls back to "/".
  }
}

// takeGoogleReturn reads and deletes the stored path. Only a path on this
// site is honoured (isLocalPath) — never "//elsewhere", "/\elsewhere" or
// an absolute URL. Every exit from the callback calls it, so the stored
// path is read once whatever happens.
export function takeGoogleReturn(): string {
  let stored: string | null = null;
  try {
    stored = sessionStorage.getItem(RETURN_TO_KEY);
  } catch {
    stored = null;
  }
  try {
    sessionStorage.removeItem(RETURN_TO_KEY);
  } catch {
    // Nothing more to do: it could not have been stored either.
  }
  return stored !== null && isLocalPath(stored) ? stored : "/";
}

const SIGNUP_KEY = "atsapbx.google.signUp";

// rememberSignUp marks that this tab went to Google to sign up, so the
// callback can word a failure as one (it carries nothing but "1").
export function rememberSignUp(): void {
  try {
    sessionStorage.setItem(SIGNUP_KEY, "1");
  } catch {
    // Storage disabled: a failure reads as a sign-in failure.
  }
}

// takeSignUp reads and deletes the mark.
export function takeSignUp(): boolean {
  let marked = false;
  try {
    marked = sessionStorage.getItem(SIGNUP_KEY) === "1";
    sessionStorage.removeItem(SIGNUP_KEY);
  } catch {
    marked = false;
  }
  return marked;
}
