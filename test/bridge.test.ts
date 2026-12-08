import assert from "node:assert/strict";
import { access, mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { connect } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createInterface } from "node:readline";
import test from "node:test";
import { Bridge } from "../src/bridge.ts";
import { contextSnapshotPath } from "../src/paths.ts";

test("bridge routes a journal prompt to an agent runtime", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-bridge-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "actual/child";
  const mountedAgent = join(mountRoot, "agents", "actual", "agents", "child");
  await mkdir(mountedAgent, { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(mountedAgent, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "agent-only",
    }),
  );
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: agentId, uid: 45001, gid: 45001, creatorUid: 501 }],
    }),
  );
  const event = {
    id: "prompt-1",
    kind: "prompt",
    agentId,
    creatorUid: 501,
    principalUid: 45001,
    principalGid: 45001,
    text: "Run the bridge test",
    createdAt: new Date().toISOString(),
  };
  await writeFile(
    join(stateRoot, ".raf", "events.jsonl"),
    `${JSON.stringify(event)}\n`,
  );

  const previous = process.env.RAF_TEST_RESPONSE;
  process.env.RAF_TEST_RESPONSE = "Bridge answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 20, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitFor(join(mountedAgent, "done"));
    await waitForContent(join(mountedAgent, "response.md"), "Bridge answer.");
    const snapshot = JSON.parse(
      await readFile(contextSnapshotPath(stateRoot, agentId), "utf8"),
    ) as readonly Record<string, unknown>[];
    assert(snapshot.some((message) => message.role === "assistant"));
    const messages = await readBridgeContext(stateRoot, agentId);
    assert(messages.some((message) => message.role === "system"));
    assert(
      messages.some(
        (message) =>
          message.role === "user" &&
          JSON.stringify(message.content).includes("Run the bridge test"),
      ),
    );
    assert(
      messages.some(
        (message) =>
          message.role === "assistant" &&
          JSON.stringify(message.content).includes("Bridge answer."),
      ),
    );
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.RAF_TEST_RESPONSE;
    else process.env.RAF_TEST_RESPONSE = previous;
  }
});

test("bridge waits when the state root has no agents yet", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-empty-bridge-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 10, useInstalledHelper: false });
  const running = bridge.run();
  await new Promise((resolve) => setTimeout(resolve, 50));
  await bridge.stop();
  await running;
});

test("bridge runs agent orchestration when the tool helper is unavailable", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-worker-failure-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await writeFile(
    join(agentDir, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "agent-only",
    }),
  );
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: agentId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  await writeFile(
    join(stateRoot, ".raf", "events.jsonl"),
    `${JSON.stringify({
      id: "prompt-1",
      kind: "prompt",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Do not crash the bridge",
      createdAt: new Date().toISOString(),
    })}\n`,
  );

  const previous = process.env.RAF_TEST_RESPONSE;
  process.env.RAF_TEST_RESPONSE = "Local answer.";
  const bridge = new Bridge({
    stateRoot,
    mountRoot,
    pollMs: 10,
    execPath: join(root, "missing-helper"),
  });
  const running = bridge.run();
  try {
    await waitForContent(join(agentDir, "response.md"), "Local answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.RAF_TEST_RESPONSE;
    else process.env.RAF_TEST_RESPONSE = previous;
  }
});

test("bridge recovers a queued input that was already committed", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-queued-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  const backingAgent = join(stateRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(backingAgent, { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(agentDir, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "agent-only",
    }),
  );
  await writeFile(
    join(backingAgent, "status.json"),
    JSON.stringify({ status: "queued", reason: "prompt committed" }),
  );
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: agentId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  const event = {
    id: "input-1",
    kind: "input",
    agentId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Recover this input",
    createdAt: new Date().toISOString(),
  };
  const journal = `${JSON.stringify(event)}\n`;
  await writeFile(join(stateRoot, ".raf", "events.jsonl"), journal);
  await writeFile(
    join(stateRoot, ".raf", "bridge-cursor.json"),
    JSON.stringify({ offset: Buffer.byteLength(journal) }),
  );

  const previous = process.env.RAF_TEST_RESPONSE;
  process.env.RAF_TEST_RESPONSE = "Recovered answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 10, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitForContent(join(agentDir, "response.md"), "Recovered answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.RAF_TEST_RESPONSE;
    else process.env.RAF_TEST_RESPONSE = previous;
  }
});

test("an input event reactivates a done agent", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-input-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(agentDir, "config.json"),
    JSON.stringify({
      version: 1,
      mode: "one-shot",
      model: { provider: "faux", modelId: "faux-1" },
      skills: "agent-only",
    }),
  );
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: agentId, uid: 45000, gid: 45000, creatorUid: 501 }],
    }),
  );
  const journal = join(stateRoot, ".raf", "events.jsonl");
  await writeFile(
    journal,
    `${JSON.stringify({
      id: "prompt-1",
      kind: "prompt",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "First run",
      createdAt: new Date().toISOString(),
    })}\n`,
  );

  const previous = process.env.RAF_TEST_RESPONSE;
  process.env.RAF_TEST_RESPONSE = "First answer.||Follow-up answer.";
  const bridge = new Bridge({ stateRoot, mountRoot, pollMs: 20, useInstalledHelper: false });
  const running = bridge.run();
  try {
    await waitFor(join(agentDir, "done"));
    await writeFile(
      journal,
      `${JSON.stringify({
        id: "input-1",
        kind: "input",
        agentId,
        creatorUid: 501,
        principalUid: 45000,
        principalGid: 45000,
        text: "Change direction",
        createdAt: new Date().toISOString(),
      })}\n`,
      { flag: "a" },
    );
    await waitForContent(join(agentDir, "response.md"), "Follow-up answer.");
  } finally {
    await bridge.stop();
    await running;
    if (previous === undefined) delete process.env.RAF_TEST_RESPONSE;
    else process.env.RAF_TEST_RESPONSE = previous;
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

async function readBridgeContext(
  stateRoot: string,
  agentId: string,
): Promise<readonly Record<string, unknown>[]> {
  const socket = connect(join(stateRoot, ".raf", "bridge.sock"));
  const lines = createInterface({ input: socket });
  return new Promise((resolveResponse, reject) => {
    socket.once("error", reject);
    socket.once("connect", () => {
      socket.write(`${JSON.stringify({ action: "context", agentId })}\n`);
    });
    lines.once("line", (line) => {
      socket.end();
      const response = JSON.parse(line) as { readonly context?: unknown; readonly error?: unknown };
      if (typeof response.error === "string") {
        reject(new Error(response.error));
        return;
      }
      if (typeof response.context !== "string") {
        reject(new Error("bridge context response is missing context"));
        return;
      }
      resolveResponse(JSON.parse(response.context) as readonly Record<string, unknown>[]);
    });
  });
}
