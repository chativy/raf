import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import test from "node:test";
import { getSystemMessageText, type SystemMessage } from "@earendil-works/pi-ai";
import { createModels } from "@earendil-works/pi-ai/models";
import { fauxAssistantMessage, fauxProvider, fauxToolCall } from "@earendil-works/pi-ai/providers/faux";
import { DurableAgent } from "../src/durable-agent.ts";
import {
  contextSnapshotPath,
  inquiryDataPath,
  mountSystemPromptPath,
  sessionDir,
} from "../src/paths.ts";

test("a prompt runs through Durable and writes response, done, and status", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-durable-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "actual/child";
  const agentDir = join(mountRoot, "agents", "actual", "agents", "child");
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });
  await mkdir(join(stateRoot, ".raf"), { recursive: true });
  await writeFile(
    join(agentDir, "done-hook.sh"),
    `#!/bin/sh\nprintf '%s\\n' "$PWD|$RAF_AGENT|$RAF_STATE|$RAF_PREVIOUS_STATE|$RAF_REASON|$*" > hook-result\n`,
    { mode: 0o755 },
  );

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([fauxAssistantMessage("Durable answer.")]);

  const identity = {
    path: agentId,
    uid: 45001,
    gid: 45001,
    creatorUid: 501,
    creatorAgent: "actual",
  };
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity,
    config: {
      model: { provider: "faux", modelId: "faux-1" },
      stateCommands: {
        done: ["./done-hook.sh", "--custom"],
      },
    },
    models,
  });
  agent.startLiveUpdates();

  const settled = await agent.submit({
    id: "event-1",
    kind: "prompt",
    agentId,
    creatorUid: 501,
    principalUid: 45001,
    principalGid: 45001,
    text: "Answer the test",
    createdAt: new Date().toISOString(),
  });
  await agent.close();

  assert.equal(settled, "done");
  const response = await readFile(join(agentDir, "response.md"), "utf8");
  assert.match(response, /Durable answer/);
  const done = JSON.parse(await readFile(join(agentDir, "done"), "utf8")) as {
    readonly agentId: string;
  };
  assert.equal(done.agentId, agentId);
  const history = await responseHistory(agentDir);
  assert(!history.some((value) => value.type === "assistant.partial"));
  const status = JSON.parse(await readFile(join(agentDir, "status.json"), "utf8")) as {
    readonly status: string;
    readonly ownerUid: number;
  };
  assert.equal(status.status, "done");
  assert.equal(status.ownerUid, 45001);
  const hookResult = await readFile(join(agentDir, "hook-result"), "utf8");
  const realAgentDir = await realpath(agentDir);
  assert.equal(
    hookResult,
    `${realAgentDir}|${agentId}|done|running|all submissions settled|--custom --agent ${agentId} --state done --previous-state running --reason all submissions settled --agent-dir ${agentDir}\n`,
  );
});

test("tool calls are recorded with arguments and output", { timeout: 15_000 }, async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-tools-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });

  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    fauxAssistantMessage(
      [fauxToolCall("bash", { command: "pwd" }, { id: "tool-1" })],
      { stopReason: "toolUse" },
    ),
    fauxAssistantMessage("Tool finished."),
  ]);
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity: { path: agentId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
  });
  agent.startLiveUpdates();
  const workDir = await realpath(join(agentDir, "work"));
  assert.equal(
    await agent.submit({
      id: "event-tool",
      kind: "prompt",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Run a tool",
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  await agent.close();

  const history = await responseHistory(agentDir);
  const start = history.find((value) => value.type === "tool.start" && value.callId === "tool-1");
  assert.deepEqual(start?.arguments, { command: "pwd" });
  const end = history.find((value) => value.type === "tool.end" && value.callId === "tool-1");
  assert.equal(end?.status, "done");
  assert.equal(String(end?.output).trim(), workDir);
});

test("follow-up input normalizes text and preserves JSON", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-input-values-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });

  const seen: string[] = [];
  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    fauxAssistantMessage("First."),
    (context) => {
      seen.push(lastUserContent(context.messages));
      return fauxAssistantMessage("Second.");
    },
    (context) => {
      seen.push(lastUserContent(context.messages));
      return fauxAssistantMessage("Third.");
    },
  ]);
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity: { path: agentId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
  });

  assert.equal(
    await agent.submit({
      id: "input-1",
      kind: "input",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Start",
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  const beforeFollowUp = JSON.parse(
    await readFile(contextSnapshotPath(stateRoot, agentId), "utf8"),
  ) as readonly unknown[];
  assert.equal(
    await agent.submit({
      id: "input-text",
      kind: "input",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "continue with b",
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  const afterFollowUp = JSON.parse(
    await readFile(contextSnapshotPath(stateRoot, agentId), "utf8"),
  ) as readonly unknown[];
  assert(afterFollowUp.length >= beforeFollowUp.length);
  assert.equal(
    await agent.submit({
      id: "input-json",
      kind: "input",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: '{"selected":"b"}',
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  await agent.close();

  assert.deepEqual(seen, ['{"text":"continue with b"}', '{"selected":"b"}']);
});

test("user and mount system prompts are composed after the RAF instructions", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-system-prompts-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  const userPromptPath = join(root, "home", ".raf", "system.md");
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });
  await mkdir(dirname(userPromptPath), { recursive: true });
  await mkdir(dirname(mountSystemPromptPath(stateRoot)), { recursive: true });
  await mkdir(join(mountRoot, "skills", "mount-helper"), { recursive: true });
  await writeFile(userPromptPath, "User-level instruction.\n");
  await writeFile(mountSystemPromptPath(stateRoot), "Mount-level instruction.\n");
  await writeFile(join(agentDir, "prompt"), "Agent-level instruction.\n");
  await writeFile(
    join(mountRoot, "skills", "mount-helper", "SKILL.md"),
    "---\nname: mount-helper\ndescription: Mount-specific workflow.\n---\n",
  );

  let systemPrompt = "";
  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses([
    (context) => {
      systemPrompt = context.messages
        .filter((message): message is SystemMessage => message.role === "system")
        .map(getSystemMessageText)
        .join("\n");
      return fauxAssistantMessage("Prompt recorded.");
    },
  ]);
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity: { path: agentId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
    userSystemPromptPath: userPromptPath,
  });

  assert.equal(
    await agent.submit({
      id: "system-input",
      kind: "input",
      agentId,
      creatorUid: 501,
      principalUid: 45000,
      principalGid: 45000,
      text: "Run",
      createdAt: new Date().toISOString(),
    }),
    "done",
  );
  await agent.close();

  const builtIn = systemPrompt.indexOf(`filesystem agent ${agentId}`);
  const user = systemPrompt.indexOf("User-level instruction.");
  const mount = systemPrompt.indexOf("Mount-level instruction.");
  const agentInstruction = systemPrompt.indexOf("Agent-level instruction.");
  const skill = systemPrompt.indexOf("[mount] mount-helper");
  assert(builtIn >= 0);
  assert(user > builtIn);
  assert(mount > user);
  assert(agentInstruction > mount);
  assert(skill > agentInstruction);
});

test("an inquiry answer wakes the parked Durable tool", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-inquiry-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });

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
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity: { path: agentId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
  });
  agent.startLiveUpdates();
  const running = agent.submit({
    id: "event-2",
    kind: "prompt",
    agentId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Ask before continuing",
    createdAt: new Date().toISOString(),
  });
  const inquiryPath = inquiryDataPath(stateRoot, agentId);
  const inquiry = await waitForInquiry(inquiryPath);
  const inquiryRecord = inquiry as {
    readonly id: string;
    readonly taskId: number;
  };
  await agent.answer({
    id: "answer-1",
    kind: "answer",
    agentId,
    inquiryId: inquiry.id,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "yes",
    createdAt: new Date().toISOString(),
  });
  assert.equal(await running, "done");
  await agent.close();
  assert.match(await readFile(join(agentDir, "response.md"), "utf8"), /Continued/);
  assert.equal((await waitForInquiry(inquiryPath)).id, inquiry.id);
  const history = await responseHistory(agentDir);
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
  const root = await mkdtemp(join(tmpdir(), "raf-inquiry-json-"));
  const stateRoot = join(root, "state");
  const mountRoot = join(root, "mount");
  const agentId = "agent-1";
  const agentDir = join(mountRoot, "agents", agentId);
  await mkdir(agentDir, { recursive: true });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true });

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
  const agent = await DurableAgent.open({
    stateRoot,
    mountRoot,
    agentId,
    identity: { path: agentId, uid: 45000, gid: 45000, creatorUid: 501 },
    config: {
      model: { provider: "faux", modelId: "faux-1" },
    },
    models,
  });
  agent.startLiveUpdates();
  const running = agent.submit({
    id: "event-json",
    kind: "prompt",
    agentId,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: "Ask for a choice",
    createdAt: new Date().toISOString(),
  });
  const inquiryPath = inquiryDataPath(stateRoot, agentId);
  const inquiry = await waitForInquiry(inquiryPath);
  await agent.answer({
    id: "answer-json",
    kind: "answer",
    agentId,
    inquiryId: inquiry.id,
    creatorUid: 501,
    principalUid: 45000,
    principalGid: 45000,
    text: JSON.stringify({ selected: "b", approved: true }),
    createdAt: new Date().toISOString(),
  });
  assert.equal(await running, "done");
  await agent.close();
  assert.equal((await waitForInquiry(inquiryPath)).id, inquiry.id);
  const history = await responseHistory(agentDir);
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

async function responseHistory(agentDir: string): Promise<Record<string, unknown>[]> {
  return (await readFile(join(agentDir, "response.jsonl"), "utf8"))
    .split("\n")
    .filter((line) => line !== "")
    .map((line) => JSON.parse(line) as Record<string, unknown>);
}

function lastUserContent(messages: readonly { readonly role: string; readonly content: unknown }[]): string {
  const message = messages.findLast((value) => value.role === "user");
  if (message === undefined || typeof message.content !== "string") {
    throw new Error("user message content is not text");
  }
  return message.content;
}
