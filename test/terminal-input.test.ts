import assert from "node:assert/strict";
import test from "node:test";
import { TerminalInputDecoder, terminalModeResetSequence } from "../scripts/terminal-input.ts";

test("shift-enter inserts a newline and enter submits", () => {
  const decoder = new TerminalInputDecoder();
  assert.deepEqual(decoder.push("\x1b[13;2u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\x1b[13;2:1u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\x1b[13;2:2u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\x1b[13;66u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\n"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\r"), [{ type: "submit" }]);
});

test("kitty control-key sequences exit and open agents", () => {
  const decoder = new TerminalInputDecoder();
  assert.deepEqual(decoder.push("\x1b[99;5u"), [{ type: "exit" }]);
  assert.deepEqual(decoder.push("\x1b[100;5:1u"), [{ type: "exit" }]);
  assert.deepEqual(decoder.push("\x1b[103;5u"), [{ type: "agents" }]);
  assert.deepEqual(decoder.push("\x1b[99;5:3u"), []);
});

test("bracketed paste keeps multiple lines in one text event", () => {
  const decoder = new TerminalInputDecoder();
  assert.deepEqual(decoder.push("\x1b[200~first\r\nsecond\x1b[20"), []);
  assert.deepEqual(decoder.push("1~"), [
    { type: "text", text: "first\nsecond" },
  ]);
  assert.deepEqual(decoder.push("\r"), [{ type: "submit" }]);
});

test("cursor-control sequences are ignored", () => {
  const decoder = new TerminalInputDecoder();
  assert.deepEqual(decoder.push("\x1b[A"), []);
  assert.deepEqual(decoder.push("\x1b[1;5C"), []);
});

test("terminal reset clears residual keyboard and paste modes", () => {
  const sequence = terminalModeResetSequence();
  assert(sequence.includes("\x1b[<u"));
  assert(sequence.includes("\x1b[>4;0m"));
  assert(sequence.includes("\x1b[?2004l"));
});
