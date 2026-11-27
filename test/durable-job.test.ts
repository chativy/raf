import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { createModels } from "@earendil-works/pi-ai/models";
import { fauxAssistantMessage, fauxProvider, fauxToolCall } from "@earendil-works/pi-ai/providers/faux";
import { DurableJob } from "../src/durable-job.ts";
import { sessionDir } from "../src/paths.ts";

test("a prompt runs through Durable and writes response, done, and status", async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-durable-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "actual/child";
  const jobDir = join(mountRoot, "jobs", "actual", "jobs", "child");
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(sessionDir(stateRoot, jobId), { recursive: true });
  await mkdir(join(stateRoot, ".reactivefuse"), { recursive: true });
  await writeFile(
    join(jobDir, "done-hook.sh"),
    `#!/bin/sh\nprintf '%s\\n' "$PWD|$REACTIVEFUSE_JOB|$REACTIVEFUSE_STATE|$REACTIVEFUSE_PREVIOUS_STATE|$REACTIVEFUSE_REASON|$*" > hook-result\n`,
    { mode: 0o755 },
  );

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([fauxAssistantMessage("Durable answer.")]);

  const identity = {
    path: jobId,
    uid: 45001,
    gid: 45001,
    creatorUid: 501,
    creatorJob: "actual",
  };
  const job = await DurableJob.open({
    stateRoot,
    mountRoot,
    jobId,
    identity,
    config: {
      model: { provider: "faux", modelId: "faux-1" },
      stateCommands: {
        done: ["./done-hook.sh", "--custom"],
      },
    },
    models,
  });
  job.startLiveUpdates();

  const settled = await job.submit({
    id: "event-1",
    kind: "prompt",
    jobId,
    creatorUid: 501,
    principalUid: 45001,
    principalGid: 45001,
    text: "Answer the test",
    createdAt: new Date().toISOString(),
  });
  await job.close();

  assert.equal(settled, "done");
  const response = await readFile(join(jobDir, "response.md"), "utf8");
  assert.match(response, /Durable answer/);
  const done = JSON.parse(await readFile(join(jobDir, "done"), "utf8")) as {
    readonly jobId: string;
  };
  assert.equal(done.jobId, jobId);
  const history = await responseHistory(jobDir);
  assert(!history.some((value) => value.type === "assistant.partial"));
  const status = JSON.parse(await readFile(join(jobDir, "status.json"), "utf8")) as {
    readonly status: string;
    readonly ownerUid: number;
  };
  assert.equal(status.status, "done");
  assert.equal(status.ownerUid, 45001);
  const hookResult = await readFile(join(jobDir, "hook-result"), "utf8");
  const realJobDir = await realpath(jobDir);
  assert.equal(
    hookResult,
    `${realJobDir}|${jobId}|done|running|all submissions settled|--custom --job ${jobId} --state done --previous-state running --reason all submissions settled --job-dir ${jobDir}\n`,
  );
});

test("tool calls are recorded with arguments and output", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-tools-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  await mkdir(jobDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, jobId), { recursive: true });

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    fauxAssistantMessage(
      [fauxToolCall("bash", { command: "printf tool-output" }, { id: "tool-1" })],
      { stopReason: "toolUse" },
    ),
    fauxAssistantMessage("Tool finished."),
  ]);
  const job = await DurableJob.open({
    stateRoot,
    mountRoot,
    jobId,
    identity: { path: jobId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
  });
  job.startLiveUpdates();
  assert.equal(
    await job.submit({
      id: "event-tool",
      kind: "prompt",
      jobId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Run a tool",
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  await job.close();

  const history = await responseHistory(jobDir);
  const start = history.find((value) => value.type === "tool.start" && value.callId === "tool-1");
  assert.deepEqual(start?.arguments, { command: "printf tool-output" });
  const end = history.find((value) => value.type === "tool.end" && value.callId === "tool-1");
  assert.equal(end?.status, "done");
  assert.match(String(end?.output), /tool-output/);
});

test("an inquiry answer wakes the parked Durable tool", async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-inquiry-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(sessionDir(stateRoot, jobId), { recursive: true });

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    fauxAssistantMessage(
      [fauxToolCall("ask_user", { question: "Continue?" }, { id: "ask-1" })],
      { stopReason: "toolUse" },
    ),
    fauxAssistantMessage("Continued."),
  ]);
  const job = await DurableJob.open({
    stateRoot,
    mountRoot,
    jobId,
    identity: { path: jobId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
    answerPollMs: 10,
  });
  job.startLiveUpdates();
  const running = job.submit({
    id: "event-2",
    kind: "prompt",
    jobId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Ask before continuing",
    createdAt: new Date().toISOString(),
  });
  const inquiryPath = join(jobDir, "inquiry");
  const inquiry = await waitForInquiry(inquiryPath);
  const inquiryRecord = inquiry as {
    readonly id: string;
    readonly taskId: number;
  };
  await writeFile(inquiryPath, "yes\n");
  assert.equal(await running, "done");
  await job.close();
  assert.match(await readFile(join(jobDir, "response.md"), "utf8"), /Continued/);
  assert.equal((await waitForInquiry(inquiryPath)).id, inquiry.id);
  const history = await responseHistory(jobDir);
  assert(inquiryRecord.taskId > 0);
  assert(history.some((value) => value.type === "inquiry" && value.id === inquiry.id));
  assert(
    history.some(
      (value) =>
        value.type === "inquiry.answer" &&
        value.inquiryId === inquiry.id &&
        JSON.stringify(value.value) === JSON.stringify({ text: "yes" }),
    ),
  );
});

test("a JSON inquiry answer reaches the tool as structured JSON", async () => {
  const root = await mkdtemp(join(tmpdir(), "reactivefuse-inquiry-json-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const jobId = "job-1";
  const jobDir = join(mountRoot, "jobs", jobId);
  await mkdir(join(jobDir, "work"), { recursive: true });
  await mkdir(sessionDir(stateRoot, jobId), { recursive: true });

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    fauxAssistantMessage(
      [fauxToolCall("ask_user", { question: "Select an option" }, { id: "ask-json" })],
      { stopReason: "toolUse" },
    ),
    fauxAssistantMessage("Selected."),
  ]);
  const job = await DurableJob.open({
    stateRoot,
    mountRoot,
    jobId,
    identity: { path: jobId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
    answerPollMs: 10,
  });
  job.startLiveUpdates();
  const running = job.submit({
    id: "event-json",
    kind: "prompt",
    jobId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Ask for a choice",
    createdAt: new Date().toISOString(),
  });
  const inquiryPath = join(jobDir, "inquiry");
  const inquiry = await waitForInquiry(inquiryPath);
  await writeFile(inquiryPath, JSON.stringify({ selected: "b", approved: true }));
  assert.equal(await running, "done");
  await job.close();
  assert.equal((await waitForInquiry(inquiryPath)).id, inquiry.id);
  const history = await responseHistory(jobDir);
  assert(
    history.some(
      (value) =>
        value.type === "inquiry.answer" &&
        value.inquiryId === inquiry.id &&
        JSON.stringify(value.value) === JSON.stringify({ selected: "b", approved: true }),
    ),
  );
});

async function waitForInquiry(path: string): Promise<{ readonly id: string; readonly taskId: number }> {
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    try {
      const value = JSON.parse(await readFile(path, "utf8")) as {
        readonly type?: unknown;
        readonly id?: unknown;
        readonly taskId?: unknown;
      };
      if (value.type === "inquiry" && typeof value.id === "string" && typeof value.taskId === "number") {
        return { id: value.id, taskId: value.taskId };
      }
    } catch {
      // Inquiry is not created yet.
    }
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
  throw new Error("Timed out waiting for inquiry");
}

async function responseHistory(jobDir: string): Promise<Record<string, unknown>[]> {
  return (await readFile(join(jobDir, "response.jsonl"), "utf8"))
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => JSON.parse(line) as Record<string, unknown>);
}
