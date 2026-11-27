// The bridge tails committed filesystem events and routes them to one durable worker per job.
import { spawn, type ChildProcessWithoutNullStreams } from "node:child_process";
import { access, chmod, chown, mkdir, open, readFile, unlink } from "node:fs/promises";
import { join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { JournalTail } from "./journal.ts";
import { readIdentity } from "./identity.ts";
import { backingJobDir, mountedJobDir, sessionDir } from "./paths.ts";
import type { JobConfig, JobIdentity, JournalEvent, WorkerCommand, WorkerMessage } from "./protocol.ts";
import { StateFiles } from "./state-files.ts";

const INSTALLED_HELPER = "/usr/local/libexec/reactivefuse-exec";

export type BridgeOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly execPath?: string;
  readonly pollMs?: number;
  readonly workerPath?: string;
  readonly useInstalledHelper?: boolean;
  readonly workerNodePath?: string;
};

export class Bridge {
  readonly #options: BridgeOptions;
  readonly #tail: JournalTail;
  readonly #workers = new Map<string, JobWorker>();
  readonly #lockPath: string;
  #stopped = false;

  constructor(options: BridgeOptions) {
    this.#options = options;
    this.#tail = new JournalTail(
      join(options.stateRoot, ".reactivefuse", "events.jsonl"),
      join(options.stateRoot, ".reactivefuse", "bridge-cursor.json"),
    );
    this.#lockPath = join(options.stateRoot, ".reactivefuse", "bridge.lock");
  }

  async run(): Promise<void> {
    await this.#acquireLock();
    try {
      await this.#recoverActiveJobs();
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
    if (event.kind !== "prompt" && event.kind !== "steer") return;
    try {
      const existing = this.#workers.get(event.jobId);
      const worker = existing ?? (await this.#workerFor(event.jobId));
      await worker.send({ type: event.kind, event });
    } catch (error) {
      await this.#markWorkerFailure(event.jobId, error);
    }
  }

  async #workerFor(jobId: string): Promise<JobWorker> {
    const existing = this.#workers.get(jobId);
    if (existing?.alive) return existing;
    const identity = await readIdentity(this.#options.stateRoot, jobId);
    const workerPath =
      this.#options.workerPath ?? fileURLToPath(new URL("./worker.ts", import.meta.url));
    const execPath =
      this.#options.execPath ??
      (this.#options.useInstalledHelper !== false &&
      process.env.REACTIVEFUSE_DISABLE_HELPER !== "1" &&
      (await helperAvailable())
        ? INSTALLED_HELPER
        : undefined);
    if (execPath === undefined) {
      await prepareSession(this.#options.stateRoot, jobId, identity, process.geteuid?.() === 0);
    }
    const worker = new JobWorker(
      jobId,
      identity,
      {
        ...this.#options,
        ...(execPath === undefined ? {} : { execPath }),
        ...(execPath === undefined ? {} : { workerNodePath: await helperNodePath() }),
      },
      workerPath,
    );
    this.#workers.set(jobId, worker);
    worker.onExit(() => {
      if (this.#workers.get(jobId) === worker) this.#workers.delete(jobId);
    });
    try {
      await worker.ready();
    } catch (error) {
      if (this.#workers.get(jobId) === worker) this.#workers.delete(jobId);
      throw error;
    }
    return worker;
  }

  async #recoverActiveJobs(): Promise<void> {
    let identities: { readonly records: readonly JobIdentity[] };
    try {
      identities = JSON.parse(
        await readFile(join(this.#options.stateRoot, ".reactivefuse", "identities.json"), "utf8"),
      ) as { readonly records: readonly JobIdentity[] };
    } catch (error) {
      if (isMissing(error)) return;
      throw error;
    }
    for (const identity of identities.records) {
      try {
        const status = JSON.parse(
          await readFile(join(backingJobDir(this.#options.stateRoot, identity.path), "status.json"), "utf8"),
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

  async #committedPrompt(jobId: string): Promise<JournalEvent | undefined> {
    const journal = join(this.#options.stateRoot, ".reactivefuse", "events.jsonl");
    const cursorPath = join(this.#options.stateRoot, ".reactivefuse", "bridge-cursor.json");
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
      if (event.kind === "prompt" && event.jobId === jobId) latest = event;
    }
    return latest;
  }

  async #markWorkerFailure(jobId: string, error: unknown): Promise<void> {
    const message = `unable to start job worker: ${errorText(error)}`;
    process.stderr.write(`[bridge] ${jobId}: ${message}\n`);
    try {
      const identity = await readIdentity(this.#options.stateRoot, jobId);
      const jobDir = mountedJobDir(this.#options.mountRoot, jobId);
      const config = await readFile(join(jobDir, "config.json"), "utf8").then(
        (data) => JSON.parse(data) as JobConfig,
        () => undefined,
      );
      const stateFiles = new StateFiles(jobDir, identity, config);
      await stateFiles.writeStatus("failed", message);
    } catch (statusError) {
      process.stderr.write(`[bridge] ${jobId}: unable to write failure status: ${errorText(statusError)}\n`);
    }
  }

  async #acquireLock(): Promise<void> {
    await mkdir(join(this.#options.stateRoot, ".reactivefuse"), { recursive: true });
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
          throw new Error(`Another ReactiveFuse bridge is running as pid ${pid}`);
        }
        await unlink(this.#lockPath).catch(() => {});
      }
    }
    throw new Error("Unable to acquire bridge lock");
  }
}

class JobWorker {
  readonly #jobId: string;
  readonly #process: ChildProcessWithoutNullStreams;
  readonly #ready: Promise<void>;
  #resolveReady!: () => void;
  #rejectReady!: (error: Error) => void;
  #seenReady = false;
  #stopped = false;
  #exitHandlers: readonly (() => void)[] = [];

  constructor(jobId: string, identity: JobIdentity, options: BridgeOptions, workerPath: string) {
    this.#jobId = jobId;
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
      "--job",
      jobId,
      "--uid",
      String(identity.uid),
      "--gid",
      String(identity.gid),
      "--creator-uid",
      String(identity.creatorUid),
      ...(identity.creatorJob === undefined ? [] : ["--creator-job", identity.creatorJob]),
    ];
    const command = options.execPath;
    const child =
      command === undefined
        ? spawn(process.execPath, workerArgs, {
            cwd: mountedJobDir(options.mountRoot, jobId),
            stdio: "pipe",
          })
        : spawn(
            command,
            [
              "--state-root",
              options.stateRoot,
              "--mount-root",
              options.mountRoot,
              "--job",
              jobId,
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
      process.stderr.write(`[${jobId}] ${line}\n`);
    });
    child.once("error", (error) => this.#rejectReady(error));
    child.once("exit", (code, signal) => {
      if (!this.#seenReady) {
        this.#rejectReady(new Error(`worker exited before ready (${code ?? signal ?? "unknown"})`));
      }
      if (!this.#stopped && code !== 0) {
        process.stderr.write(`[bridge] worker ${jobId} exited (${code ?? signal ?? "unknown"})\n`);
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

  onExit(handler: () => void): void {
    this.#exitHandlers = [...this.#exitHandlers, handler];
  }

  async send(command: WorkerCommand): Promise<void> {
    await this.#ready;
    if (!this.running) throw new Error(`worker ${this.#jobId} is not running`);
    if (!this.#process.stdin.writable) throw new Error(`worker ${this.#jobId} stdin is closed`);
    this.#process.stdin.write(`${JSON.stringify(command)}\n`);
  }

  async stop(): Promise<void> {
    if (!this.alive) return;
    this.#stopped = true;
    if (this.#process.stdin.writable) {
      this.#process.stdin.write(`${JSON.stringify({ type: "stop" })}\n`);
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
      process.stderr.write(`[${this.#jobId}] ${line}\n`);
      return;
    }
    if (message.type === "ready") {
      this.#seenReady = true;
      this.#resolveReady();
      return;
    }
    if (message.type === "log") {
      const write = message.level === "error" ? process.stderr : process.stdout;
      write.write(`[${this.#jobId}] ${message.message}\n`);
      return;
    }
    if (message.type === "settled") {
      process.stdout.write(`[${this.#jobId}] ${message.eventId}: ${message.status}\n`);
    }
  }
}

async function prepareSession(
  stateRoot: string,
  jobId: string,
  identity: JobIdentity,
  privileged: boolean,
): Promise<void> {
  const root = join(stateRoot, ".reactivefuse", "sessions");
  const controlRoot = join(stateRoot, ".reactivefuse");
  const directory = sessionDir(stateRoot, jobId);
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
  const configured = process.env.REACTIVEFUSE_NODE;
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
