// Router state is whatever was passed to navigate(): unknown until read.
// These read it without trusting its shape.

// stateString reads one string field of router state, if there is one.
export function stateString(state: unknown, key: string): string | undefined {
  if (typeof state !== "object" || state === null) return undefined;
  const value: unknown = Reflect.get(state, key);
  return typeof value === "string" ? value : undefined;
}

// CONTROL_CHAR matches C0 controls and DEL. The URL parser strips tab and
// newline and treats "\" as "/", so "/\t/evil" and "/\evil" resolve off
// this site.
// eslint-disable-next-line no-control-regex
const CONTROL_CHAR = /[\u0000-\u001f\u007f]/;

// isLocalPath reports whether p is a path on this site: it starts with one
// "/", the next character is neither "/" nor "\", and it holds no
// backslash or control character anywhere. Percent-encoded slashes
// ("/%2F%2Fevil") stay local and are allowed.
export function isLocalPath(p: string): boolean {
  return (
    p.startsWith("/") &&
    p[1] !== "/" &&
    !p.includes("\\") &&
    !CONTROL_CHAR.test(p)
  );
}

// returnPath is where to go after signing in or choosing a tenant: the
// page the guard sent the person away from, kept in router memory only,
// and only ever a path on this site (isLocalPath).
export function returnPath(state: unknown): string {
  const from = stateString(state, "from");
  return from !== undefined && isLocalPath(from) ? from : "/";
}
