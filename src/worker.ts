// A worker owns one agent identity and pumps one Durable conversation.
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { parseArgs } from "node:util";
import { createModels } from "@earendil-works/pi-ai/models";
import { fauxAssistantMessage, fauxProvider } from "@earendil-works/pi-ai/providers/faux";
import { DurableAgent } from "./durable-agent.ts";
import { createProductionModels, resolveModelConfig } from "./models.ts";
import type { AgentConfig, AgentIdentity, WorkerCommand, WorkerMessage } from "./protocol.ts";
import { mountedAgentDir } from "./paths.ts";

const { values } = parseArgs({
  options: {
    "state-root": { type: "string" },
    "mount-root": { type: "string" },
    agent: { type: "string" },
    uid: { type: "string" },
    gid: { type: "string" },
    "creator-uid": { type: "string" },
    "creator-agent": { type: "string" },
  },
});
const stateRoot = required(values["state-root"], "state root");
const mountRoot = required(values["mount-root"], "mount root");
const agentId = required(values.agent, "agent id");
const identity: AgentIdentity = {
  path: agentId,
  uid: integer(values.uid, "uid"),
  gid: integer(values.gid, "gid"),
  creatorUid: integer(values["creator-uid"], "creator uid"),
  ...(values["creator-agent"] === undefined ? {} : { creatorAgent: values["creator-agent"] }),
};
const configText = await readFile(join(mountedAgentDir(mountRoot, agentId), "config.json"), "utf8").catch(
  (error: unknown) => {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") return "{}";
    throw error;
  },
);
const config = JSON.parse(configText) as AgentConfig;
const model = resolveModelConfig(config);
const models =
  process.env.RAF_TEST_RESPONSE === undefined
    ? createProductionModels(model.provider, model)
    : createTestModels(process.env.RAF_TEST_RESPONSE);
const agent = await DurableAgent.open({
  stateRoot,
  mountRoot,
  agentId,
  identity,
  config,
  models,
});
agent.startLiveUpdates();

const pending = new Set<Promise<void>>();
let stopping = false;
const input = createInterface({ input: process.stdin, crlfDelay: Number.POSITIVE_INFINITY });
send({ type: "ready", agentId });

input.on("line", (line) => {
  let command: WorkerCommand;
  try {
    command = JSON.parse(line) as WorkerCommand;
  } catch {
    send({ type: "log", level: "error", message: "invalid worker command" });
    return;
  }
  if (command.type === "stop") {
    void shutdown();
    return;
  }
  if (command.type === "cancel") {
    void shutdown(true);
    return;
  }
  if (command.type === "answer") {
    const operation = agent
      .answer(command.event)
      .catch((error: unknown) => {
        send({
          type: "log",
          level: "error",
          message: error instanceof Error ? error.message : String(error),
        });
      })
      .finally(() => {
        pending.delete(operation);
      });
    pending.add(operation);
    return;
  }
  const operation = agent
    .submit(command.event)
    .then((status) => {
      send({ type: "settled", eventId: command.event.id, status });
    })
    .catch((error: unknown) => {
      send({
        type: "log",
        level: "error",
        message: error instanceof Error ? error.message : String(error),
      });
    })
    .finally(() => {
      pending.delete(operation);
    });
  pending.add(operation);
});

process.once("SIGTERM", () => void shutdown());
process.once("SIGINT", () => void shutdown());

async function shutdown(cancel = false): Promise<void> {
  if (stopping) return;
  stopping = true;
  input.close();
  if (cancel) await agent.cancel();
  await Promise.allSettled(pending);
  await agent.close();
  send({ type: "stopped" });
  process.exit(0);
}

function send(message: WorkerMessage): void {
  process.stdout.write(`${JSON.stringify(message)}\n`);
}

function required(value: string | undefined, name: string): string {
  if (value === undefined || value === "") throw new Error(`${name} is required`);
  return value;
}

function integer(value: string | undefined, name: string): number {
  const parsed = Number(required(value, name));
  if (!Number.isSafeInteger(parsed) || parsed < 0) throw new Error(`${name} must be a non-negative integer`);
  return parsed;
}

function createTestModels(response: string) {
  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses(response.split("||").map((text) => fauxAssistantMessage(text)));
  return models;
}
