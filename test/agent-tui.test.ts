import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { readChatHistory } from "../scripts/agent-tui.ts";

test("readChatHistory renders user, agent, tool, and error records", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-agent-chat-"));
  const agent = join(root, "agent");
  await mkdir(agent);
  await writeFile(
    join(agent, "response.jsonl"),
    [
      { type: "start", kind: "prompt", text: "hello" },
      {
        type: "tool.start",
        name: "bash",
        arguments: { command: "date" },
      },
      { type: "tool.status", name: "bash", status: "running" },
      { type: "tool.end", name: "bash", status: "done", output: "now\n" },
      {
        type: "tool.start",
        name: "read",
        arguments: { path: "README.md" },
      },
      { type: "tool.end", name: "read", status: "error", output: "denied\n" },
      { type: "answer", text: "world" },
      { type: "error", detail: "failed" },
    ].map((value) => JSON.stringify(value)).join("\n") + "\n",
  );
  assert.deepEqual(await readChatHistory(agent), [
    { role: "you", text: "hello" },
    { role: "tool", text: "bash command: date" },
    { role: "tool", text: "bash result: now" },
    { role: "tool", text: 'read arguments: {"path":"README.md"}' },
    { role: "tool", text: "read error: denied" },
    { role: "agent", text: "world" },
    { role: "error", text: "failed" },
  ]);
});

test("readChatHistory falls back to prompt and response files", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-agent-chat-"));
  const agent = join(root, "agent");
  await mkdir(agent);
  await writeFile(join(agent, "prompt"), "initial request\n");
  await writeFile(join(agent, "response.md"), "latest response\n");
  assert.deepEqual(await readChatHistory(agent), [
    { role: "you", text: "initial request" },
    { role: "agent", text: "latest response" },
  ]);
});
