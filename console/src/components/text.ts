// codePoints counts a string's Unicode code points, which is how the
// server measures every length it limits (Go's utf8.RuneCountInString):
// the console must refuse exactly what the server would. Not graphemes —
// "é" typed as e + a combining accent is two, here and on the server.
export function codePoints(s: string): number {
  return Array.from(s).length;
}

// inUseNames is the tail of a delete refusal naming what still uses the
// target: its call flows, its queues, or both (pbx-queues design D3), and
// what to change first. Names are shown as given, never as markup.
export function inUseNames(flows: readonly string[], queues: readonly string[]): string {
  const parts: string[] = [];
  if (flows.length > 0) parts.push(`${flows.length === 1 ? "the call flow" : "the call flows"} ${flows.join(", ")}`);
  if (queues.length > 0) parts.push(`${queues.length === 1 ? "the queue" : "the queues"} ${queues.join(", ")}`);
  let those = "those";
  if (queues.length === 0) those = flows.length === 1 ? "that flow" : "those flows";
  else if (flows.length === 0) those = queues.length === 1 ? "that queue" : "those queues";
  return `${parts.join(" and ")}. Change ${those} first, then delete it.`;
}
