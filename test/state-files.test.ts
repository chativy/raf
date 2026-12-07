import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, readdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { StateFiles } from "../src/state-files.ts";

test("status hooks use the current config without restarting the worker", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-state-files-"));
  const agentDir = join(root, "agent");
  await mkdir(agentDir, { recursive: true });
  await writeFile(
    join(agentDir, "old-hook.sh"),
    "#!/bin/sh\nprintf old >> hook-result\n",
    { mode: 0o755 },
  );
  await writeFile(
    join(agentDir, "new-hook.sh"),
    "#!/bin/sh\nprintf new >> hook-result\n",
    { mode: 0o755 },
  );
  await writeFile(
    join(agentDir, "status.json"),
    `${JSON.stringify({ status: "running" })}\n`,
  );
  await writeFile(
    join(agentDir, "config.json"),
    `${JSON.stringify({
      model: { provider: "faux", modelId: "new-model" },
      stateCommands: { done: ["./new-hook.sh"] },
    })}\n`,
  );
  const stateFiles = new StateFiles(
    agentDir,
    join(agentDir, "inquiries", "current.json"),
    { path: "agent-1", uid: 45000, gid: 45000, creatorUid: 501 },
    {
      model: { provider: "faux", modelId: "startup-model" },
      stateCommands: { done: ["./old-hook.sh"] },
    },
  );

  await stateFiles.writeStatus("done", "finished");

  assert.equal(await readFile(join(agentDir, "hook-result"), "utf8"), "new");
});

test("concurrent state writers use independent temporary files", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-state-concurrent-"));
  const agentDir = join(root, "agent");
  await mkdir(agentDir, { recursive: true });
  const writers = Array.from({ length: 32 }, () =>
    new StateFiles(
      agentDir,
      join(agentDir, "inquiries", "current.json"),
      { path: "agent-1", uid: 45000, gid: 45000, creatorUid: 501 },
    )
  );

  const results = await Promise.allSettled(
    writers.map((writer, index) =>
      writer.writeStatus(index % 2 === 0 ? "running" : "done", `concurrent ${index}`)
    ),
  );
  const failures = results.filter((result) => result.status === "rejected");
  assert.deepEqual(failures, []);

  const status = JSON.parse(await readFile(join(agentDir, "status.json"), "utf8")) as {
    readonly status?: unknown;
  };
  assert.ok(status.status === "running" || status.status === "done");
  assert.deepEqual(
    (await readdir(agentDir)).filter((name) => name.endsWith(".tmp")),
    [],
  );
});
