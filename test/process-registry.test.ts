import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import type { AgentIdentity } from "../src/protocol.ts";
import { ProcessRegistry } from "../src/process-registry.ts";

const identity: AgentIdentity = {
  path: "agent-1",
  uid: 45_000,
  gid: 45_000,
  creatorUid: 501,
};

test("background process exit notifies the agent with output", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-process-registry-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", identity.path);
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await mkdir(agentDir, { recursive: true });
  await writeFile(join(agentDir, "input"), "");
  let alive = true;
  const registry = new ProcessRegistry({
    stateRoot,
    mountRoot,
    processControlPath: "",
    toolRunnerPath: "",
    settleMs: 0,
    scanProcesses: async () => alive
      ? [{ pid: 1001, parentPid: 1, state: "S", command: "python worker.py" }]
      : [],
  });
  await registry.registerBash(identity, "python worker.py &", agentDir, "started\n");
  alive = false;
  await registry.monitor(new Map([[identity.path, identity]]));

  const input = await readFile(join(agentDir, "input"), "utf8");
  const lines = input.trim().split("\n");
  assert.equal(lines.length, 1);
  const notice = JSON.parse(lines[0] ?? "") as {
    readonly type?: string;
    readonly processId?: string;
    readonly command?: string;
    readonly pids?: readonly number[];
    readonly status?: string;
    readonly lastOutput?: string;
  };
  assert.equal(notice.type, "background_process_exit");
  assert.equal(notice.command, "python worker.py &");
  assert.deepEqual(notice.pids, [1001]);
  assert.equal(notice.status, "exited");
  assert.equal(notice.lastOutput, "started\n");
  assert.equal(notice.processId, registry.list(identity.path)[0]?.id);
  assert.equal(registry.list(identity.path)[0]?.status, "exited");
  assert.equal(registry.list(identity.path)[0]?.desired, "stopped");
});

test("user kill records a stopped desired state and signals its pids", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-process-kill-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", identity.path);
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await mkdir(agentDir, { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "processes.json"),
    JSON.stringify({
      records: [{
        id: "job-1",
        agentId: identity.path,
        command: "sleep 60",
        cwd: agentDir,
        desired: "running",
        status: "running",
        pids: [1002],
        startedAt: new Date().toISOString(),
        notified: false,
        lastOutput: "",
      }],
    }),
  );
  const requests: unknown[] = [];
  const registry = new ProcessRegistry({
    stateRoot,
    mountRoot,
    processControlPath: "",
    toolRunnerPath: "",
    controlProcesses: async (_identity, request) => {
      requests.push(request);
    },
  });
  await registry.load();
  assert.equal(await registry.kill(identity.path, "job", new Map([[identity.path, identity]])), true);
  assert.deepEqual(requests, [{ action: "kill", pids: [1002] }]);
  assert.equal(registry.list(identity.path)[0]?.desired, "stopped");
});

test("restore restarts desired-running jobs after mount", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-process-restore-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", identity.path);
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await mkdir(agentDir, { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "processes.json"),
    JSON.stringify({
      records: [{
        id: "job-restore",
        agentId: identity.path,
        command: "python worker.py",
        cwd: agentDir,
        desired: "running",
        status: "running",
        pids: [],
        startedAt: new Date().toISOString(),
        notified: false,
        lastOutput: "",
      }],
    }),
  );
  let restarted = "";
  const registry = new ProcessRegistry({
    stateRoot,
    mountRoot,
    processControlPath: "",
    toolRunnerPath: "",
    restartBash: async (_identity, command) => {
      restarted = command;
    },
    settleMs: 0,
    scanProcesses: async () => [
      { pid: 1004, parentPid: 1, state: "S", command: "python worker.py" },
    ],
  });
  await registry.load();
  await registry.restore(new Map([[identity.path, identity]]));
  assert.equal(restarted, "python worker.py");
  assert.deepEqual(registry.list(identity.path)[0]?.pids, [1004]);
});

test("registration ignores toolcall processes and zombies", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-process-filter-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", identity.path);
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await mkdir(agentDir, { recursive: true });
  const registry = new ProcessRegistry({
    stateRoot,
    mountRoot,
    processControlPath: "",
    toolRunnerPath: "",
    settleMs: 0,
    scanProcesses: async () => [
      { pid: 1005, parentPid: 900, state: "S", command: "bash toolcall.sh" },
      { pid: 1006, parentPid: 1, state: "Z", command: "bash exited.sh" },
      { pid: 1007, parentPid: 1, state: "S", command: "python worker.py" },
    ],
  });

  await registry.registerBash(identity, "python worker.py &", agentDir, "started\n");

  assert.deepEqual(registry.list(identity.path)[0]?.pids, [1007]);
});
