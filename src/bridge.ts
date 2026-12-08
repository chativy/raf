// The bridge owns all agent runtimes in one process and routes tool work through short-lived helpers.
import { access, chmod, mkdir, open, readFile, stat, unlink } from "node:fs/promises";
import { createServer, type Server } from "node:net";
import { join } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { createModels } from "@earendil-works/pi-ai/models";
import { fauxAssistantMessage, fauxProvider } from "@earendil-works/pi-ai/providers/faux";
import { CronScheduler } from "./cron-scheduler.ts";
import { DurableAgent } from "./durable-agent.ts";
import { createHelperCodingTools } from "./helper-tools.ts";
import { readIdentity } from "./identity.ts";
import { JournalTail } from "./journal.ts";
import { createProductionModels, resolveModelConfig } from "./models.ts";
import { helperNodePath } from "./node-runtime.ts";
import { backingAgentDir, inquiryDataPath, mountedAgentDir, sessionDir } from "./paths.ts";
import type { AgentConfig, AgentIdentity, JournalEvent } from "./protocol.ts";
import { ProcessRegistry } from "./process-registry.ts";
import { ensureSessionAccess } from "./session-access.ts";
import { StateFiles } from "./state-files.ts";

const INSTALLED_HELPER = "/usr/local/libexec/raf-exec";

export type BridgeOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly execPath?: string;
  readonly pollMs?: number;
  readonly useInstalledHelper?: boolean;
  readonly workerNodePath?: string;
  readonly skillsRoot?: string;
};

type AgentDirectoryIdentity = {
  readonly dev: number;
  readonly ino: number;
};

type AgentRuntime = {
  readonly agent: DurableAgent;
  readonly directory: AgentDirectoryIdentity;
};

export class Bridge {
  readonly #options: BridgeOptions;
  readonly #tail: JournalTail;
  readonly #agents = new Map<string, AgentRuntime>();
  readonly #opening = new Map<string, Promise<AgentRuntime>>();
  readonly #operations = new Set<Promise<void>>();
  readonly #identities = new Map<string, AgentIdentity>();
  readonly #lockPath: string;
  readonly #controlPath: string;
  #processes: ProcessRegistry | undefined;
  #cron: CronScheduler | undefined;
  #controlServer: Server | undefined;
  #monitor: NodeJS.Timeout | undefined;
  #stopped = false;

  constructor(options: BridgeOptions) {
    this.#options = options;
    this.#tail = new JournalTail(
      join(options.stateRoot, ".raf", "events.jsonl"),
      join(options.stateRoot, ".raf", "bridge-cursor.json"),
    );
    this.#lockPath = join(options.stateRoot, ".raf", "bridge.lock");
    this.#controlPath = join(options.stateRoot, ".raf", "bridge.sock");
  }

  async run(): Promise<void> {
    await this.#acquireLock();
    try {
      for (const identity of await loadIdentities(this.#options.stateRoot)) {
        this.#identities.set(identity.path, identity);
      }
      const execPath = await this.#helperPath();
      const nodePath = helperNodePath();
      const extension = import.meta.url.endsWith(".ts") ? ".ts" : ".js";
      this.#processes = new ProcessRegistry({
        stateRoot: this.#options.stateRoot,
        mountRoot: this.#options.mountRoot,
        ...(execPath === undefined ? {} : { execPath }),
        ...(execPath === undefined ? {} : { nodePath }),
        processControlPath: fileURLToPath(new URL(`./process-control${extension}`, import.meta.url)),
        toolRunnerPath: fileURLToPath(new URL(`./tool-runner${extension}`, import.meta.url)),
      });
      await this.#processes.load();
      await this.#processes.restore(this.#identities);
      await this.#startControlServer();
      const warming = this.#warmContexts();
      this.#operations.add(warming);
      void warming.finally(() => this.#operations.delete(warming));
      this.#cron = new CronScheduler({
        stateRoot: this.#options.stateRoot,
        mountRoot: this.#options.mountRoot,
        ...(execPath === undefined ? {} : { execPath }),
        ...(execPath === undefined ? {} : { nodePath }),
        ...(execPath === undefined
          ? {}
          : {
              workerPath: fileURLToPath(
                new URL(`./tool-runner${extension}`, import.meta.url),
              ),
            }),
        ...(this.#processes === undefined
          ? {}
          : {
              onCommandCompleted: async (
                identity: AgentIdentity,
                command: string,
                cwd: string,
                output: string,
              ) => {
                await this.#processes?.registerBash(identity, command, cwd, output);
              },
            }),
      });
      this.#cron.start();
      this.#monitor = setInterval(() => {
        void this.#processes?.monitor(this.#identities).catch((error: unknown) => {
          process.stderr.write(`[bridge] process monitor: ${errorText(error)}\n`);
        });
      }, 1_000);
      await this.#recoverActiveAgents();
      while (!this.#stopped) {
        const batch = await this.#tail.read();
        for (const event of batch.events) this.#enqueue(event);
        await batch.commit();
        await new Promise((resolveWait) => setTimeout(resolveWait, this.#options.pollMs ?? 200));
      }
    } finally {
      await this.stop();
      await unlink(this.#lockPath).catch(() => {});
    }
  }

  async stop(): Promise<void> {
    this.#stopped = true;
    if (this.#monitor !== undefined) clearInterval(this.#monitor);
    await this.#cron?.stop();
    if (this.#controlServer !== undefined) {
      this.#controlServer.close();
      await unlink(this.#controlPath).catch(() => {});
    }
    await Promise.allSettled([...this.#operations]);
    await this.#processes?.stopAll(this.#identities).catch(() => {});
    await Promise.allSettled([...this.#agents.values()].map((runtime) => runtime.agent.close()));
    this.#agents.clear();
  }

  #enqueue(event: JournalEvent): void {
    const operation = this.#handle(event)
      .catch((error: unknown) => this.#markWorkerFailure(event.agentId, error))
      .finally(() => this.#operations.delete(operation));
    this.#operations.add(operation);
  }

  async #handle(event: JournalEvent): Promise<void> {
    if (event.kind === "cancel") {
      const runtime = this.#agents.get(event.agentId);
      if (runtime !== undefined) {
        await runtime.agent.cancel();
        await runtime.agent.close();
        this.#agents.delete(event.agentId);
      }
      return;
    }
    const runtime = await this.#agentFor(event.agentId);
    if (event.kind === "answer") {
      await runtime.agent.answer(event);
      return;
    }
    const status = await runtime.agent.submit(event);
    process.stdout.write(`[${event.agentId}] ${event.id}: ${status}\n`);
  }

  async #agentFor(agentId: string): Promise<AgentRuntime> {
    const existing = this.#agents.get(agentId);
    if (
      existing !== undefined &&
      (await matchesDirectory(mountedAgentDir(this.#options.mountRoot, agentId), existing.directory))
    ) {
      return existing;
    }
    if (existing !== undefined) {
      await existing.agent.close();
      this.#agents.delete(agentId);
    }
    const opening = this.#opening.get(agentId);
    if (opening !== undefined) return opening;
    const operation = this.#openAgent(agentId).finally(() => this.#opening.delete(agentId));
    this.#opening.set(agentId, operation);
    return operation;
  }

  async #openAgent(agentId: string): Promise<AgentRuntime> {
    const identity = await readIdentity(this.#options.stateRoot, agentId);
    this.#identities.set(agentId, identity);
    const agentDir = mountedAgentDir(this.#options.mountRoot, agentId);
    const directory = await directoryIdentity(agentDir);
    const execPath = await this.#helperPath();
    const sessionHelperAvailable = execPath !== undefined && await executable(execPath);
    if (!sessionHelperAvailable) await prepareSession(this.#options.stateRoot, agentId);
    await ensureSessionAccess({
      stateRoot: this.#options.stateRoot,
      mountRoot: this.#options.mountRoot,
      agentId,
      ...(execPath === undefined ? {} : { execPath }),
      ...(execPath === undefined ? {} : { nodePath: helperNodePath() }),
    });
    if (sessionHelperAvailable) await prepareSession(this.#options.stateRoot, agentId);
    const config = await readConfig(agentDir);
    const model = resolveModelConfig(config);
    const models =
      process.env.RAF_TEST_RESPONSE === undefined
        ? createProductionModels(model.provider, model)
        : createTestModels(process.env.RAF_TEST_RESPONSE);
    const agent = await DurableAgent.open({
      stateRoot: this.#options.stateRoot,
      mountRoot: this.#options.mountRoot,
      agentId,
      identity,
      config,
      models,
      codingTools: createHelperCodingTools({
        stateRoot: this.#options.stateRoot,
        mountRoot: this.#options.mountRoot,
        agentId,
        cwd: join(agentDir, "work"),
        ...(execPath === undefined ? {} : { execPath }),
        ...(execPath === undefined ? {} : { nodePath: helperNodePath() }),
        ...(execPath === undefined
          ? {}
          : {
              workerPath: fileURLToPath(
                new URL(`./tool-runner${import.meta.url.endsWith(".ts") ? ".ts" : ".js"}`, import.meta.url),
              ),
            }),
        ...(this.#processes === undefined
          ? {}
          : {
              onBashCompleted: async (command: string, output: string) => {
                await this.#processes?.registerBash(identity, command, join(agentDir, "work"), output);
              },
            }),
      }),
      envFactory: () => undefined,
      ...(this.#options.skillsRoot === undefined ? {} : { extraSystemSkillRoots: [this.#options.skillsRoot] }),
    });
    agent.startLiveUpdates();
    const runtime = { agent, directory };
    this.#agents.set(agentId, runtime);
    return runtime;
  }

  async #helperPath(): Promise<string | undefined> {
    if (this.#options.execPath !== undefined) return this.#options.execPath;
    if (this.#options.useInstalledHelper === false) {
      return undefined;
    }
    if (process.env.RAF_DISABLE_HELPER === "1") {
      process.stderr.write("[bridge] execution helper disabled; tools run under the bridge UID\n");
      return undefined;
    }
    if (await helperAvailable()) return INSTALLED_HELPER;
    throw new Error("RAF execution helper is missing or is not a root-owned setuid executable");
  }

  async #startControlServer(): Promise<void> {
    await unlink(this.#controlPath).catch(() => {});
    const server = createServer((socket) => {
      createInterface({ input: socket }).on("line", (line) => {
        void this.#controlRequest(line)
          .then((response) => socket.write(`${JSON.stringify(response)}\n`))
          .catch((error: unknown) => socket.write(`${JSON.stringify({ error: errorText(error) })}\n`))
          .finally(() => socket.end());
      });
    });
    await new Promise<void>((resolveListen, reject) => {
      server.once("error", reject);
      server.listen(this.#controlPath, resolveListen);
    });
    await chmod(this.#controlPath, 0o600);
    this.#controlServer = server;
  }

  async #controlRequest(line: string): Promise<unknown> {
    const request = JSON.parse(line) as {
      readonly action?: unknown;
      readonly agentId?: unknown;
      readonly jobId?: unknown;
    };
    if (request.action === "ps") {
      return { processes: this.#processes?.list() ?? [] };
    }
    if (request.action === "context" && typeof request.agentId === "string") {
      const runtime = await this.#agentFor(request.agentId);
      return { context: await runtime.agent.contextJson() };
    }
    if (
      request.action === "kill" &&
      typeof request.agentId === "string" &&
      typeof request.jobId === "string" &&
      this.#processes !== undefined
    ) {
      const killed = await this.#processes.kill(request.agentId, request.jobId, this.#identities);
      return { killed };
    }
    throw new Error("invalid bridge control request");
  }

  async #warmContexts(): Promise<void> {
    await Promise.all(
      [...this.#identities.values()].map(async (identity) => {
        try {
          await this.#agentFor(identity.path);
        } catch (error) {
          process.stderr.write(`[bridge] ${identity.path}: context warmup: ${errorText(error)}\n`);
        }
      }),
    );
  }

  async #recoverActiveAgents(): Promise<void> {
    let identities: { readonly records: readonly AgentIdentity[] };
    try {
      identities = JSON.parse(
        await readFile(join(this.#options.stateRoot, ".raf", "identities.json"), "utf8"),
      ) as { readonly records: readonly AgentIdentity[] };
    } catch (error) {
      if (isMissing(error)) return;
      throw error;
    }
    for (const identity of identities.records) {
      try {
        const status = JSON.parse(
          await readFile(join(backingAgentDir(this.#options.stateRoot, identity.path), "status.json"), "utf8"),
        ) as { readonly status?: unknown };
        if (status.status !== "queued" && status.status !== "running" && status.status !== "waiting") {
          continue;
        }
        const runtime = await this.#agentFor(identity.path);
        if (status.status === "queued") {
          const event = await this.#committedInput(identity.path);
          if (event === undefined) {
            process.stderr.write(`[bridge] ${identity.path}: queued input was not found in the committed journal\n`);
          } else {
            await runtime.agent.submit(event);
          }
        }
      } catch (error) {
        if (!isMissing(error)) await this.#markWorkerFailure(identity.path, error);
      }
    }
  }

  async #committedInput(agentId: string): Promise<JournalEvent | undefined> {
    const journal = join(this.#options.stateRoot, ".raf", "events.jsonl");
    const cursorPath = join(this.#options.stateRoot, ".raf", "bridge-cursor.json");
    let offset = 0;
    try {
      offset = Number(JSON.parse(await readFile(cursorPath, "utf8")).offset);
    } catch (error) {
      if (!isMissing(error)) throw error;
    }
    if (!Number.isSafeInteger(offset) || offset <= 0) return undefined;
    const committed = (await readFile(journal)).subarray(0, offset).toString("utf8");
    let latest: JournalEvent | undefined;
    for (const line of committed.split("\n")) {
      if (line === "") continue;
      let event: JournalEvent;
      try {
        event = JSON.parse(line) as JournalEvent;
      } catch {
        continue;
      }
      if (event.kind === "input" && event.agentId === agentId) {
        latest = event;
      }
    }
    return latest;
  }

  async #markWorkerFailure(agentId: string, error: unknown): Promise<void> {
    const message = `unable to process agent event: ${errorText(error)}`;
    process.stderr.write(`[bridge] ${agentId}: ${message}\n`);
    try {
      const identity = await readIdentity(this.#options.stateRoot, agentId);
      const agentDir = mountedAgentDir(this.#options.mountRoot, agentId);
      const stateFiles = new StateFiles(
        agentDir,
        inquiryDataPath(this.#options.stateRoot, agentId),
        identity,
        await readConfig(agentDir),
      );
      await stateFiles.writeStatus("failed", message);
    } catch (statusError) {
      process.stderr.write(`[bridge] ${agentId}: unable to write failure status: ${errorText(statusError)}\n`);
    }
  }

  async #acquireLock(): Promise<void> {
    await mkdir(join(this.#options.stateRoot, ".raf"), { recursive: true });
    for (let attempt = 0; attempt < 2; attempt += 1) {
      try {
        const handle = await open(this.#lockPath, "wx", 0o600);
        await handle.writeFile(`${process.pid}\n`);
        await handle.close();
        return;
      } catch (error) {
        if (!isAlreadyExists(error)) throw error;
        const pid = Number((await readFile(this.#lockPath, "utf8")).trim());
        if (Number.isSafeInteger(pid) && processExists(pid)) {
          throw new Error(`Another RAF bridge is running as pid ${pid}`);
        }
        await unlink(this.#lockPath).catch(() => {});
      }
    }
    throw new Error("Unable to acquire bridge lock");
  }
}

async function prepareSession(stateRoot: string, agentId: string): Promise<void> {
  const root = join(stateRoot, ".raf", "sessions");
  await mkdir(join(stateRoot, ".raf"), { recursive: true, mode: 0o711 });
  await mkdir(root, { recursive: true, mode: 0o711 });
  await mkdir(sessionDir(stateRoot, agentId), { recursive: true, mode: 0o700 });
}

async function readConfig(agentDir: string): Promise<AgentConfig> {
  const text = await readFile(join(agentDir, "config.json"), "utf8").catch((error: unknown) => {
    if (isMissing(error)) return "{}";
    throw error;
  });
  return JSON.parse(text) as AgentConfig;
}

async function loadIdentities(stateRoot: string): Promise<readonly AgentIdentity[]> {
  try {
    const value = JSON.parse(
      await readFile(join(stateRoot, ".raf", "identities.json"), "utf8"),
    ) as { readonly records?: readonly AgentIdentity[] };
    return value.records ?? [];
  } catch (error) {
    if (isMissing(error)) return [];
    throw error;
  }
}

async function directoryIdentity(path: string): Promise<AgentDirectoryIdentity> {
  const info = await stat(path);
  return { dev: info.dev, ino: info.ino };
}

async function matchesDirectory(path: string, expected: AgentDirectoryIdentity): Promise<boolean> {
  try {
    const current = await directoryIdentity(path);
    return current.dev === expected.dev && current.ino === expected.ino;
  } catch {
    return false;
  }
}

function createTestModels(response: string) {
  const faux = fauxProvider();
  const models = createModels();
  models.setProvider(faux.provider);
  faux.setResponses(response.split("||").map((text) => fauxAssistantMessage(text)));
  return models;
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

function isAlreadyExists(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "EEXIST";
}

function processExists(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

async function helperAvailable(): Promise<boolean> {
  try {
    const info = await stat(INSTALLED_HELPER);
    return info.uid === 0 && (info.mode & 0o4000) !== 0 && (info.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}

async function executable(path: string): Promise<boolean> {
  try {
    await access(path);
    return true;
  } catch {
    return false;
  }
}
