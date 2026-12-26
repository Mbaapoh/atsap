import { useId, useState, type KeyboardEvent } from "react";

// The in-call DTMF keypad (softphone-keypad-ringtone, design D2): a
// labelled group of twelve native buttons. It is deliberately quiet: the
// digits sent are a plain readout referenced by aria-describedby, not a
// live region, so a screen reader hears the pressed button and no more.

const KEYS = [
  { digit: "1" },
  { digit: "2" },
  { digit: "3" },
  { digit: "4" },
  { digit: "5" },
  { digit: "6" },
  { digit: "7" },
  { digit: "8" },
  { digit: "9" },
  { digit: "*", name: "star" },
  { digit: "0" },
  { digit: "#", name: "pound" },
];

const SHOWN = 32;
const DIGIT_KEY = /^[0-9*#]$/;

export function Keypad({ digits, onSend }: { digits: string; onSend: (digit: string) => boolean }) {
  const readoutId = useId();
  const [refused, setRefused] = useState(false);

  function press(digit: string) {
    if (!onSend(digit)) setRefused(true);
  }

  // The handler is on the keypad's own buttons, not the document, so typing
  // elsewhere (the number field, another control) is never taken for DTMF.
  function onKeyDown(ev: KeyboardEvent<HTMLButtonElement>) {
    if (ev.repeat || ev.ctrlKey || ev.metaKey || ev.altKey || !DIGIT_KEY.test(ev.key)) return;
    ev.preventDefault();
    press(ev.key);
  }

  return (
    <div className="phone-keypad">
      <div role="group" aria-label="Keypad" aria-describedby={readoutId} className="keypad">
        {KEYS.map(({ digit, name }) => (
          <button key={digit} type="button" className="button keypad-key" aria-label={name} disabled={refused} onClick={() => press(digit)} onKeyDown={onKeyDown}>
            {digit}
          </button>
        ))}
      </div>
      <p className="field-hint">
        Digits sent:{" "}
        <span id={readoutId} className="keypad-digits">
          {digits.slice(-SHOWN)}
        </span>
      </p>
    </div>
  );
}
