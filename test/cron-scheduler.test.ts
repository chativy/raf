import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  CronScheduler,
  type CronCommandRequest,
  type CronCommandResult,
} from "../src/cron-scheduler.ts";

test("cron scheduler reloads crontab, runs once per matching minute, and records output", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-cron-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(join(agentDir, "work"), { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: agentId, uid: 45_000, gid: 45_000, creatorUid: 501 }],
    }),
  );
  await writeFile(join(agentDir, "crontab"), "*/5 * * * * echo first\n");

  const requests: CronCommandRequest[] = [];
  const scheduler = new CronScheduler({
    stateRoot,
    mountRoot,
    runCommand: async (request): Promise<CronCommandResult> => {
      requests.push(request);
      return { output: "first output\n", exitCode: 0, failed: false };
    },
  });

  await scheduler.runDue(new Date(2026, 0, 5, 9, 5, 1));
  await scheduler.runDue(new Date(2026, 0, 5, 9, 5, 30));
  assert.equal(requests.length, 1);
  assert.equal(requests[0]?.identity.path, agentId);
  assert.equal(requests[0]?.command, "echo first");
  assert.equal(requests[0]?.cwd, join(agentDir, "work"));
  assert.equal(requests[0]?.environment.RAF_AGENT, agentId);

  await writeFile(
    join(agentDir, "crontab"),
    "6 * * * * WORKER_MODE=once echo second\n",
  );
  await scheduler.runDue(new Date(2026, 0, 5, 9, 6, 1));
  assert.equal(requests.length, 2);
  assert.equal(requests[1]?.command, "WORKER_MODE=once echo second");
  await scheduler.stop();

  const records = (await readFile(join(agentDir, "cron.jsonl"), "utf8"))
    .trim()
    .split("\n")
    .map((line) => JSON.parse(line) as Record<string, unknown>);
  assert.equal(records.filter((record) => record.type === "cron.start").length, 2);
  assert.equal(records.filter((record) => record.type === "cron.end").length, 2);
  assert.match(JSON.stringify(records), /first output/);
});

test("cron aliases run on scheduler start", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-cron-reboot-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", "agent-1");
  await mkdir(agentDir, { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: "agent-1", uid: 45_000, gid: 45_000, creatorUid: 501 }],
    }),
  );
  await writeFile(join(agentDir, "crontab"), "@reboot echo boot\n");
  const commands: string[] = [];
  const scheduler = new CronScheduler({
    stateRoot,
    mountRoot,
    runCommand: async (request) => {
      commands.push(request.command);
      return { output: "", exitCode: 0, failed: false };
    },
  });

  await scheduler.runDue(new Date(2026, 0, 5, 9, 5, 1));
  await scheduler.runDue(new Date(2026, 0, 5, 9, 6, 1));
  await scheduler.stop();
  assert.deepEqual(commands, ["echo boot"]);
});

test("the default runner executes in work with cron environment variables", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-cron-run-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentDir = join(mountRoot, "agents", "agent-1");
  await mkdir(agentDir, { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(stateRoot, ".raf", "identities.json"),
    JSON.stringify({
      records: [{ path: "agent-1", uid: 45_000, gid: 45_000, creatorUid: 501 }],
    }),
  );
  await writeFile(
    join(agentDir, "crontab"),
    `WORKER_MODE=inside
* * * * * printf '%s|%s' "$RAF_AGENT" "$WORKER_MODE" > result.txt
`,
  );
  const scheduler = new CronScheduler({ stateRoot, mountRoot });

  await scheduler.runDue(new Date(2026, 0, 5, 9, 5, 1));
  await scheduler.stop();
  assert.equal(
    await readFile(join(agentDir, "work", "result.txt"), "utf8"),
    "agent-1|inside",
  );
});
