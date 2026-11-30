import assert from "node:assert/strict";
import { access, mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { clearAgentFiles } from "../src/delete-agent.ts";
import { backingAgentDir, sessionDir } from "../src/paths.ts";

test("clearAgentFiles removes workspace and session records", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-delete-agent-"));
  const agentId = "actual/child";
  const workspace = backingAgentDir(root, agentId);
  const session = sessionDir(root, agentId);
  await mkdir(workspace, { recursive: true });
  await mkdir(session, { recursive: true });
  await writeFile(join(workspace, "prompt"), "task\n");
  await writeFile(join(session, "main.jsonl"), "{}\n");

  await clearAgentFiles(root, agentId);

  await assert.rejects(access(join(workspace, "prompt")));
  await assert.rejects(access(join(session, "main.jsonl")));
});
