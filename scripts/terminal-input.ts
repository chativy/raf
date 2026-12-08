// Decodes raw terminal data into chat input events, including bracketed paste.
export type TerminalInputEvent =
  | { readonly type: "text"; readonly text: string }
  | { readonly type: "newline" }
  | { readonly type: "submit" }
  | { readonly type: "backspace" }
  | { readonly type: "agents" }
  | { readonly type: "exit" };

const PASTE_START = "\x1b[200~";
const PASTE_END = "\x1b[201~";
const KEY_SEQUENCES: ReadonlyArray<{
  readonly sequence: string;
  readonly event: TerminalInputEvent;
}> = [
  { sequence: "\x1b[13;2u", event: { type: "newline" } },
  { sequence: "\x1b[13;2:1u", event: { type: "newline" } },
  { sequence: "\x1b[13;2:2u", event: { type: "newline" } },
  { sequence: "\x1b[27;2;13~", event: { type: "newline" } },
  { sequence: "\x1b[13;2~", event: { type: "newline" } },
  { sequence: "\x1b\r", event: { type: "newline" } },
];

export class TerminalInputDecoder {
  #buffer = "";
  #paste: string | undefined;

  push(data: string): TerminalInputEvent[] {
    this.#buffer += data;
    const events: TerminalInputEvent[] = [];
    while (this.#buffer !== "") {
      if (this.#paste !== undefined) {
        const end = this.#buffer.indexOf(PASTE_END);
        if (end < 0) {
          const retained = PASTE_END.length - 1;
          const consumed = Math.max(0, this.#buffer.length - retained);
          this.#paste += this.#buffer.slice(0, consumed);
          this.#buffer = this.#buffer.slice(consumed);
          break;
        }
        this.#paste += this.#buffer.slice(0, end);
        this.#buffer = this.#buffer.slice(end + PASTE_END.length);
        const text = this.#paste.replace(/\r\n?/g, "\n");
        this.#paste = undefined;
        if (text !== "") events.push({ type: "text", text });
        continue;
      }

      if (this.#buffer.startsWith(PASTE_START)) {
        this.#buffer = this.#buffer.slice(PASTE_START.length);
        this.#paste = "";
        continue;
      }
      if (PASTE_START.startsWith(this.#buffer)) break;

      const kittyKey = /^\x1b\[(\d+)(?::\d+)?;(\d+)(?::(\d+))?(?:;[0-9:]+)*u/.exec(this.#buffer);
      if (kittyKey !== null) {
        this.#buffer = this.#buffer.slice(kittyKey[0].length);
        const event = kittyKeyEvent(
          Number(kittyKey[1]),
          Number(kittyKey[2]),
          kittyKey[3] === undefined ? 1 : Number(kittyKey[3]),
        );
        if (event !== undefined) events.push(event);
        continue;
      }

      const key = KEY_SEQUENCES.find((value) => this.#buffer.startsWith(value.sequence));
      if (key !== undefined) {
        this.#buffer = this.#buffer.slice(key.sequence.length);
        events.push(key.event);
        continue;
      }
      if (KEY_SEQUENCES.some((value) => value.sequence.startsWith(this.#buffer))) break;

      const character = Array.from(this.#buffer)[0];
      if (character === undefined) break;
      if (character === "\x1b") {
        const length = escapeSequenceLength(this.#buffer);
        if (length === 0) break;
        this.#buffer = this.#buffer.slice(length);
        continue;
      }

      this.#buffer = this.#buffer.slice(character.length);
      if (character === "\r") {
        events.push({ type: "submit" });
      } else if (character === "\n") {
        events.push({ type: "newline" });
      } else if (character === "\x7f" || character === "\b") {
        events.push({ type: "backspace" });
      } else if (character === "\x07") {
        events.push({ type: "agents" });
      } else if (character === "\x03" || character === "\x04") {
        events.push({ type: "exit" });
      } else if (character >= " ") {
        events.push({ type: "text", text: character });
      }
    }
    return events;
  }
}

export function terminalModeResetSequence(): string {
  return `${"\x1b[<u".repeat(8)}\x1b[>4;0m\x1b[?2004l`;
}

function kittyKeyEvent(code: number, encodedModifiers: number, eventType: number): TerminalInputEvent | undefined {
  if (eventType === 3) return undefined;
  const modifiers = encodedModifiers - 1;
  const shift = modifiers & 1;
  const control = modifiers & 4;
  if (code === 13 && shift) return { type: "newline" };
  if (code === 99 && control) return { type: "exit" };
  if (code === 100 && control) return { type: "exit" };
  if (code === 103 && control) return { type: "agents" };
  return undefined;
}

function escapeSequenceLength(value: string): number {
  if (value === "\x1b") return 0;
  if (value.startsWith("\x1b[")) {
    const match = /^\x1b\[[0-?]*[ -/]*[@-~]/.exec(value);
    return match?.[0].length ?? 0;
  }
  if (value.startsWith("\x1bO")) return value.length >= 3 ? 3 : 0;
  return 2;
}
