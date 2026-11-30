// The bridge tails committed filesystem events and routes them to one durable worker per agent.
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { access, chmod, chown, mkdir, open, readFile, stat, unlink } from "node:fs/promises";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { JournalTail } from "./journal.ts";
import { readIdentity } from "./identity.ts";
import { backingAgentDir, inquiryDataPath, mountedAgentDir, sessionDir } from "./paths.ts";
import type { AgentConfig, AgentIdentity, JournalEvent, WorkerCommand, WorkerMessage } from "./protocol.ts";
import { StateFiles } from "./state-files.ts";

const INSTALLED_HELPER = "/usr/local/libexec/raf-exec";

export type BridgeOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly execPath?: string;
  readonly pollMs?: number;
  readonly workerPath?: string;
  readonly useInstalledHelper?: boolean;
  readonly workerNodePath?: string;
};

type AgentDirectoryIdentity = {
  readonly dev: number;
  readonly ino: number;
};

export class Bridge {
  readonly #options: BridgeOptions;
  readonly #tail: JournalTail;
  readonly #workers = new Map<string, AgentWorker>();
  readonly #lockPath: string;
  #stopped = false;

  constructor(options: BridgeOptions) {
    this.#options = options;
    this.#tail = new JournalTail(
      join(options.stateRoot, ".raf", "events.jsonl"),
      join(options.stateRoot, ".raf", "bridge-cursor.json"),
    );
    this.#lockPath = join(options.stateRoot, ".raf", "bridge.lock");
  }

  async run(): Promise<void> {
    await this.#acquireLock();
    try {
      await this.#recoverActiveAgents();
      while (!this.#stopped) {
        const batch = await this.#tail.read();
        for (const event of batch.events) await this.#handle(event);
        await batch.commit();
        await new Promise((resolve) => setTimeout(resolve, this.#options.pollMs ?? 200));
      }
    } finally {
      await this.stop();
      await unlink(this.#lockPath).catch(() => {});
    }
  }

  async stop(): Promise<void> {
    this.#stopped = true;
    await Promise.allSettled([...this.#workers.values()].map((worker) => worker.stop()));
    this.#workers.clear();
  }

  async #handle(event: JournalEvent): Promise<void> {
    if (event.kind === "cancel") {
      await this.#workers.get(event.agentId)?.cancel();
      return;
    }
    try {
      const existing = this.#workers.get(event.agentId);
      const worker = existing ?? (await this.#workerFor(event.agentId));
      if (event.kind === "answer") {
        await worker.answer(event);
      } else {
        await worker.send({ type: event.kind, event });
      }
    } catch (error) {
      await this.#markWorkerFailure(event.agentId, error);
    }
  }

  async #workerFor(agentId: string): Promise<AgentWorker> {
    const existing = this.#workers.get(agentId);
    if (existing?.alive && (await existing.matchesAgentDirectory())) return existing;
    if (existing !== undefined) {
      await existing.stop();
      if (this.#workers.get(agentId) === existing) this.#workers.delete(agentId);
    }
    const identity = await readIdentity(this.#options.stateRoot, agentId);
    const agentDirectory = await directoryIdentity(mountedAgentDir(this.#options.mountRoot, agentId));
    const workerPath =
      this.#options.workerPath ?? fileURLToPath(new URL("./worker.ts", import.meta.url));
    const execPath =
      this.#options.execPath ??
      (this.#options.useInstalledHelper !== false &&
      process.env.RAF_DISABLE_HELPER !== "1" &&
      (await helperAvailable())
        ? INSTALLED_HELPER
        : undefined);
    if (execPath === undefined) {
      await prepareSession(this.#options.stateRoot, agentId, identity, process.geteuid?.() === 0);
    }
    const worker = new AgentWorker(
      agentId,
      identity,
      {
        ...this.#options,
        ...(execPath === undefined ? {} : { execPath }),
        ...(execPath === undefined ? {} : { workerNodePath: await helperNodePath() }),
      },
      workerPath,
      agentDirectory,
    );
    this.#workers.set(agentId, worker);
    worker.onExit(() => {
      if (this.#workers.get(agentId) === worker) this.#workers.delete(agentId);
    });
    try {
      await worker.ready();
    } catch (error) {
      if (this.#workers.get(agentId) === worker) this.#workers.delete(agentId);
      throw error;
    }
    return worker;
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
        try {
          const worker = await this.#workerFor(identity.path);
          if (status.status === "queued") {
            const event = await this.#committedPrompt(identity.path);
            if (event === undefined) {
              process.stderr.write(`[bridge] ${identity.path}: queued prompt was not found in the committed journal\n`);
            } else {
              await worker.send({ type: "prompt", event });
            }
          }
        } catch (error) {
          await this.#markWorkerFailure(identity.path, error);
        }
      } catch (error) {
        if (!isMissing(error)) throw error;
      }
    }
  }

  async #committedPrompt(agentId: string): Promise<JournalEvent | undefined> {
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
      if (event.kind === "prompt" && event.agentId === agentId) latest = event;
    }
    return latest;
  }

  async #markWorkerFailure(agentId: string, error: unknown): Promise<void> {
    const message = `unable to start agent worker: ${errorText(error)}`;
    process.stderr.write(`[bridge] ${agentId}: ${message}\n`);
    try {
      const identity = await readIdentity(this.#options.stateRoot, agentId);
      const agentDir = mountedAgentDir(this.#options.mountRoot, agentId);
      const config = await readFile(join(agentDir, "config.json"), "utf8").then(
        (data) => JSON.parse(data) as AgentConfig,
        () => undefined,
      );
      const stateFiles = new StateFiles(
        agentDir,
        inquiryDataPath(this.#options.stateRoot, agentId),
        identity,
        config,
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

class AgentWorker {
  readonly #agentId: string;
  readonly #process: ChildProcessWithoutNullStreams;
  readonly #agentDirectoryPath: string;
  readonly #agentDirectory: AgentDirectoryIdentity;
  readonly #ready: Promise<void>;
  #resolveReady!: () => void;
  #rejectReady!: (error: Error) => void;
  #seenReady = false;
  #stopped = false;
  #exitHandlers: readonly (() => void)[] = [];

  constructor(
    agentId: string,
    identity: AgentIdentity,
    options: BridgeOptions,
    workerPath: string,
    agentDirectory: AgentDirectoryIdentity,
  ) {
    this.#agentId = agentId;
    this.#agentDirectoryPath = mountedAgentDir(options.mountRoot, agentId);
    this.#agentDirectory = agentDirectory;
    this.#ready = new Promise((resolve, reject) => {
      this.#resolveReady = resolve;
      this.#rejectReady = reject;
    });
    const workerArgs = [
      "--experimental-strip-types",
      workerPath,
      "--state-root",
      options.stateRoot,
      "--mount-root",
      options.mountRoot,
      "--agent",
      agentId,
      "--uid",
      String(identity.uid),
      "--gid",
      String(identity.gid),
      "--creator-uid",
      String(identity.creatorUid),
      ...(identity.creatorAgent === undefined ? [] : ["--creator-agent", identity.creatorAgent]),
    ];
    const command = options.execPath;
    const child =
      command === undefined
        ? spawn(process.execPath, workerArgs, {
            cwd: mountedAgentDir(options.mountRoot, agentId),
            stdio: "pipe",
          })
        : spawn(
            command,
            [
              "--state-root",
              options.stateRoot,
              "--mount-root",
              options.mountRoot,
              "--agent",
              agentId,
              "--node",
              options.workerNodePath ?? process.execPath,
              "--worker",
              workerPath,
            ],
            { stdio: "pipe" },
          );
    this.#process = child;
    child.stdin.on("error", () => {});
    createInterface({ input: child.stdout }).on("line", (line) => this.#message(line));
    createInterface({ input: child.stderr }).on("line", (line) => {
      process.stderr.write(`[${agentId}] ${line}\n`);
    });
    child.once("error", (error) => this.#rejectReady(error));
    child.once("exit", (code, signal) => {
      if (!this.#seenReady) {
        this.#rejectReady(new Error(`worker exited before ready (${code ?? signal ?? "unknown"})`));
      }
      if (!this.#stopped && code !== 0) {
        process.stderr.write(`[bridge] worker ${agentId} exited (${code ?? signal ?? "unknown"})\n`);
      }
      for (const handler of this.#exitHandlers) handler();
    });
  }

  get running(): boolean {
    return this.alive && !this.#stopped;
  }

  get alive(): boolean {
    return this.#process.exitCode === null && !this.#process.killed;
  }

  ready(): Promise<void> {
    return this.#ready;
  }

  async matchesAgentDirectory(): Promise<boolean> {
    try {
      const current = await directoryIdentity(this.#agentDirectoryPath);
      return current.dev === this.#agentDirectory.dev && current.ino === this.#agentDirectory.ino;
    } catch {
      return false;
    }
  }

  onExit(handler: () => void): void {
    this.#exitHandlers = [...this.#exitHandlers, handler];
  }

  async send(command: WorkerCommand): Promise<void> {
    await this.#ready;
    if (!this.running) throw new Error(`worker ${this.#agentId} is not running`);
    if (!this.#process.stdin.writable) throw new Error(`worker ${this.#agentId} stdin is closed`);
    this.#process.stdin.write(`${JSON.stringify(command)}\n`);
  }

  async answer(event: JournalEvent): Promise<void> {
    await this.send({ type: "answer", event });
  }

  async stop(): Promise<void> {
    await this.#terminate({ type: "stop" });
  }

  async cancel(): Promise<void> {
    await this.#terminate({ type: "cancel" });
  }

  async #terminate(command: WorkerCommand): Promise<void> {
    if (!this.alive) return;
    this.#stopped = true;
    if (this.#process.stdin.writable) {
      this.#process.stdin.write(`${JSON.stringify(command)}\n`);
    }
    let timer: ReturnType<typeof setTimeout> | undefined;
    try {
      await Promise.race([
        new Promise<void>((resolve) => this.#process.once("exit", () => resolve())),
        new Promise<void>((resolve) => {
          timer = setTimeout(() => {
            this.#process.kill("SIGKILL");
            resolve();
          }, 5000);
        }),
      ]);
    } finally {
      if (timer !== undefined) clearTimeout(timer);
    }
  }

  #message(line: string): void {
    let message: WorkerMessage;
    try {
      message = JSON.parse(line) as WorkerMessage;
    } catch {
      process.stderr.write(`[${this.#agentId}] ${line}\n`);
      return;
    }
    if (message.type === "ready") {
      this.#seenReady = true;
      this.#resolveReady();
      return;
    }
    if (message.type === "log") {
      const write = message.level === "error" ? process.stderr : process.stdout;
      write.write(`[${this.#agentId}] ${message.message}\n`);
      return;
    }
    if (message.type === "settled") {
      process.stdout.write(`[${this.#agentId}] ${message.eventId}: ${message.status}\n`);
    }
  }
}

async function directoryIdentity(path: string): Promise<AgentDirectoryIdentity> {
  const info = await stat(path);
  return { dev: info.dev, ino: info.ino };
}

async function prepareSession(
  stateRoot: string,
  agentId: string,
  identity: AgentIdentity,
  privileged: boolean,
): Promise<void> {
  const root = join(stateRoot, ".raf", "sessions");
  const controlRoot = join(stateRoot, ".raf");
  const directory = sessionDir(stateRoot, agentId);
  await mkdir(controlRoot, { recursive: true, mode: 0o711 });
  await mkdir(root, { recursive: true, mode: 0o711 });
  await mkdir(directory, { recursive: true, mode: 0o700 });
  if (privileged) {
    await chmod(controlRoot, 0o711);
    await chmod(root, 0o711);
    await chown(directory, identity.uid, identity.gid);
  }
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
    await access(INSTALLED_HELPER);
    return true;
  } catch {
    return false;
  }
}

async function helperNodePath(): Promise<string> {
  const configured = process.env.RAF_NODE;
  if (configured !== undefined && configured !== "") return resolve(configured);
  for (const candidate of ["/opt/homebrew/bin/node", "/usr/local/bin/node"]) {
    try {
      await access(candidate);
      return candidate;
    } catch {
      // Try the next stable Node location.
    }
  }
  return process.execPath;
}
