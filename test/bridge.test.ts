import assert from "node:assert/strict";
import { access, mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { Bridge } from "../src/bridge.ts";

test("bridge routes a journal prompt to a Durable worker", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-bridge-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "actual/child";
  const mountedJob = join(mountRoot, "jobs", "actual", "jobs", "child");
  await mkdir(join(mountedJob, "work"), { recursive: true });
  await mkdir(join(stateRoot, ".reactivefuse"), { recursive: true });
  await writeFile(
    join(mountedJob, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "job-only",
      overlay: true,
    }),
  );
  await writeFile(
    join(stateRoot, ".reactivefuse", "identities.json"),
    JSON.stringify({
      records: [{ path: jobId, uid: 45001, gid: 45001, creatorUid: 501 }],
    }),
  );
  const event = {
    id: "prompt-1",
    kind: "prompt",
    jobId,
    creatorUid: 501,
    principalUid: 45001,
    principalGid: 45001,
    text: "Run the bridge test",
    createdAt: new Date().toISOString(),
  };
  await writeFile(
    join(stateRoot, ".reactivefuse", "events.jsonl"),
    `${JSON.stringify(event)}\n`,
  );

  const previous = process.env.REACTIVEFUSE_TEST_RESPONSE;
  process.env.REACTIVEFUSE_TEST_RESPONSE = "Bridge answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 20, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitFor(join(mountedJob, "done"));
    await waitForContent(join(mountedJob, "response.md"), "Bridge answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.REACTIVEFUSE_TEST_RESPONSE;
    else process.env.REACTIVEFUSE_TEST_RESPONSE = previous;
  }
});

test("bridge waits when the state root has no jobs yet", async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-empty-bridge-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 10, useInstalledHelper: false });
  const running = bridge.run();
  await new Promise((resolve) => setTimeout(resolve, 50));
  await bridge.stop();
  await running;
});

test("bridge keeps running when a worker cannot start", async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-worker-failure-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(join(stateRoot, ".reactivefuse"), { recursive: true });
  await writeFile(
    join(stateRoot, ".reactivefuse", "identities.json"),
    JSON.stringify({
      records: [{ path: jobId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  await writeFile(
    join(stateRoot, ".reactivefuse", "events.jsonl"),
    `${JSON.stringify({
      id: "prompt-1",
      kind: "prompt",
      jobId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Do not crash the bridge",
      createdAt: new Date().toISOString(),
    })}\n`,
  );

  const bridge = new Bridge({
    stateRoot,
    mountRoot,
    pollMs: 10,
    execPath: join(root, "missing-helper"),
  });
  const running = bridge.run();
  try {
    await waitForContent(join(jobDir, "status.json"), '"status": "failed"');
  } finally {
    await bridge.stop();
    await running;
  }
});

test("bridge recovers a queued prompt that was already committed", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-queued-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  const backingJob = join(stateRoot, "jobs", jobId);
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(backingJob, { recursive: true });
  await mkdir(join(stateRoot, ".reactivefuse"), { recursive: true });
  await writeFile(
    join(jobDir, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "job-only",
      overlay: true,
    }),
  );
  await writeFile(
    join(backingJob, "status.json"),
    JSON.stringify({ status: "queued", reason: "prompt committed" }),
  );
  await writeFile(
    join(stateRoot, ".reactivefuse", "identities.json"),
    JSON.stringify({
      records: [{ path: jobId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  const event = {
    id: "prompt-1",
    kind: "prompt",
    jobId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Recover this prompt",
    createdAt: new Date().toISOString(),
  };
  const journal = `${JSON.stringify(event)}\n`;
  await writeFile(join(stateRoot, ".reactivefuse", "events.jsonl"), journal);
  await writeFile(
    join(stateRoot, ".reactivefuse", "bridge-cursor.json"),
    JSON.stringify({ offset: Buffer.byteLength(journal) }),
  );

  const previous = process.env.REACTIVEFUSE_TEST_RESPONSE;
  process.env.REACTIVEFUSE_TEST_RESPONSE = "Recovered answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 10, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitForContent(join(jobDir, "response.md"), "Recovered answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.REACTIVEFUSE_TEST_RESPONSE;
    else process.env.REACTIVEFUSE_TEST_RESPONSE = previous;
  }
});

test("a steer event reactivates a done job", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-steer-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(join(stateRoot, ".reactivefuse"), { recursive: true });
  await writeFile(
    join(jobDir, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "job-only",
      overlay: true,
    }),
  );
  await writeFile(
    join(stateRoot, ".reactivefuse", "identities.json"),
    JSON.stringify({
      records: [{ path: jobId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  const journal = join(stateRoot, ".reactivefuse", "events.jsonl");
  await writeFile(
    journal,
    `${JSON.stringify({
      id: "prompt-1",
      kind: "prompt",
      jobId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "First run",
      createdAt: new Date().toISOString(),
    })}\n`,
  );

  const previous = process.env.REACTIVEFUSE_TEST_RESPONSE;
  process.env.REACTIVEFUSE_TEST_RESPONSE = "First answer.||Steered answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 20, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitFor(join(jobDir, "done"));
    await writeFile(
      journal,
      `${JSON.stringify({
        id: "steer-1",
        kind: "steer",
        jobId,
        creatorUid: 501,
        principalUid: 45000,
        principalGid: 45000,
        text: "Change direction",
        createdAt: new Date().toISOString(),
      })}\n`,
      { flag: "a" },
    );
    await waitForContent(join(jobDir, "response.md"), "Steered answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.REACTIVEFUSE_TEST_RESPONSE;
    else process.env.REACTIVEFUSE_TEST_RESPONSE = previous;
  }
});

async function waitFor(path: string): Promise<void> {
  const deadline = Date.now() + 10_000;
  while (Date.now() < deadline) {
    try {
      await access(path);
      return;
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 50));
    }
  }
  throw new Error(`Timed out waiting for ${path}`);
}

async function waitForContent(path: string, expected: string): Promise<void> {
  const deadline = Date.now() + 10_000;
  while (Date.now() < deadline) {
    try {
      if ((await readFile(path, "utf8")).includes(expected)) return;
    } catch {
      // Wait for the atomic replacement.
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error(`Timed out waiting for ${expected} in ${path}`);
}
