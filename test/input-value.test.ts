import assert from "node:assert/strict";
import test from "node:test";
import { parseInputValue, serializeInputValue } from "../src/input-value.ts";

test("plain input text is wrapped and valid JSON is preserved", () => {
  assert.deepEqual(parseInputValue("continue with option b"), {
    text: "continue with option b",
  });
  assert.equal(
    serializeInputValue("continue with option b"),
    '{"text":"continue with option b"}',
  );
});

test("JSON objects and scalar values are preserved", () => {
  assert.deepEqual(parseInputValue('{"selected":"b"}'), { selected: "b" });
  assert.equal(serializeInputValue('{"selected":"b"}'), '{"selected":"b"}');
  assert.equal(serializeInputValue("42"), "42");
  assert.equal(serializeInputValue("true"), "true");
  assert.equal(serializeInputValue('"already a string"'), '"already a string"');
});

test("invalid JSON syntax is treated as text", () => {
  assert.deepEqual(parseInputValue('{"selected":'), {
    text: '{"selected":',
  });
});
