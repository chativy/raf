import assert from "node:assert/strict";
import test from "node:test";
import { TerminalInputDecoder } from "../scripts/terminal-input.ts";

test("shift-enter inserts a newline and enter submits", () => {
  const decoder = new TerminalInputDecoder();
  assert.deepEqual(decoder.push("\x1b[13;2u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\x1b[13;2:1u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\x1b[13;2:2u"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\n"), [{ type: "newline" }]);
  assert.deepEqual(decoder.push("\r"), [{ type: "submit" }]);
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
