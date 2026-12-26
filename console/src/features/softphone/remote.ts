import type { ExtensionEntry } from "../extensions/adapter";

// extensionLabel names an extension as "number · name".
export function extensionLabel(e: ExtensionEntry): string {
  return e.name ? `${e.number} · ${e.name}` : e.number;
}

// remoteLabel never shows an engine endpoint id: the browser sees the
// caller as sip:e_…, and only the extension directory can turn that into a
// number. An unknown remote is "Unknown caller".
export function remoteLabel(remote: string | null, extensions: ExtensionEntry[]): string {
  if (!remote) return "Unknown caller";
  const match = extensions.find((e) => e.sipUsername === remote || e.number === remote);
  if (match) return extensionLabel(match);
  if (/^\+?[0-9]{1,32}$/.test(remote)) return remote;
  return "Unknown caller";
}
