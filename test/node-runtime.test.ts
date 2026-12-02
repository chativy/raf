import assert from "node:assert/strict";
import test from "node:test";
import {
  HELPER_NODE_BINARY_PATH,
  HELPER_NODE_PATH,
  helperNodePath,
} from "../src/node-runtime.ts";

test("helper node path is the installation-owned runtime", () => {
  assert.equal(HELPER_NODE_PATH, "/usr/local/libexec/raf-node");
  assert.equal(HELPER_NODE_BINARY_PATH, "/usr/local/libexec/raf-node-bin");
  assert.equal(helperNodePath(), HELPER_NODE_PATH);
});
