import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { executeToolRequest } from "../src/tool-runner.ts";

test("tool runner executes read and bash in its working directory", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-tool-runner-"));
  await mkdir(root, { recursive: true });
  await writeFile(join(root, "note.txt"), "hello\n");

  const read = await executeToolRequest({
    tool: "read",
    arguments: { path: "note.txt" },
    cwd: root,
  });
  assert.match(JSON.stringify(read.output), /hello/);

  const bash = await executeToolRequest({
    tool: "bash",
    arguments: { command: "pwd" },
    cwd: root,
  });
  assert.match(JSON.stringify(bash.structuredOutput), new RegExp(root.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")));
});
