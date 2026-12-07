// The IVR menu's text form: comma-separated `digit=extensionNumber`.
// Rules mirror the server's FlowConfig validation (D-90): one digit 0–9 per
// entry, no digit twice, and an extension of this tenant. Nothing typed is
// dropped: the first bad entry is named and nothing is returned for sending.
//
// `retired` holds the ids of extensions a saved menu still points at but the
// directory no longer lists; the dialog shows them as their raw id, so such an
// entry is named as deleted rather than as unknown.

export type MenuParse = { menu: Record<string, string> } | { error: string };

const ENTRY = /^([0-9])\s*=\s*(\S+)$/;

export function parseMenu(
  text: string,
  extensions: { id: string; number: string }[],
  retired: ReadonlySet<string> = new Set(),
): MenuParse {
  if (text.trim() === "") return { menu: {} };
  const menu: Record<string, string> = {};
  for (const raw of text.split(",")) {
    const entry = raw.trim();
    if (entry === "") return { error: "The menu has an empty entry; remove the extra comma." };
    const match = ENTRY.exec(entry);
    const digit = match?.[1];
    const extensionNumber = match?.[2];
    if (digit === undefined || extensionNumber === undefined || extensionNumber.includes("=")) {
      return { error: `Menu entry "${entry}" must be a digit 0–9, then =, then an extension number.` };
    }
    if (digit in menu) return { error: `Digit ${digit} is used more than once in the menu.` };
    const ext = extensions.find((x) => x.number === extensionNumber);
    if (!ext && retired.has(extensionNumber)) {
      return { error: `Menu entry "${entry}" names an extension that no longer exists; choose another.` };
    }
    if (!ext) return { error: `Menu entry "${entry}" names no extension of this tenant.` };
    menu[digit] = ext.id;
  }
  return { menu };
}
