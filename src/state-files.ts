// Agent output files are replaced atomically or appended one complete record at a time.
import { randomUUID } from "node:crypto";
import { appendFile, mkdir, readFile, rename, unlink, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import type { AgentConfig, AgentIdentity } from "./protocol.ts";
import { runStateCommand } from "./state-commands.ts";

export type AgentStatus = "setup" | "queued" | "running" | "waiting" | "done" | "failed" | "canceled";

export type InquiryValue = {
  readonly type: "inquiry";
  readonly id: string;
  readonly taskId: number;
  readonly question: string;
  readonly createdAt: string;
};

const replacementQueues = new Map<string, Promise<void>>();

export class StateFiles {
  readonly #agentDir: string;
  readonly #inquiryPath: string;
  readonly #identity: AgentIdentity;
  readonly #workerConfig: AgentConfig | undefined;
  #queue: Promise<unknown> = Promise.resolve();

  constructor(agentDir: string, inquiryPath: string, identity: AgentIdentity, config?: AgentConfig) {
    this.#agentDir = agentDir;
    this.#inquiryPath = inquiryPath;
    this.#identity = identity;
    this.#workerConfig = config;
  }

  appendResponse(value: unknown): Promise<void> {
    return this.#serialize(async () => {
      await appendFile(join(this.#agentDir, "response.jsonl"), `${JSON.stringify(value)}\n`);
    });
  }

  writeResponse(text: string): Promise<void> {
    return this.#serialize(async () => {
      await replaceFile(join(this.#agentDir, "response.md"), text);
    });
  }

  writeStatus(status: AgentStatus, reason: string): Promise<void> {
    return this.#serialize(async () => {
      const previous = await readStatus(join(this.#agentDir, "status.json"));
      const value = {
        status,
        reason,
        ownerUid: this.#identity.uid,
        ownerGid: this.#identity.gid,
        creatorUid: this.#identity.creatorUid,
        updatedAt: new Date().toISOString(),
      };
      await replaceFile(join(this.#agentDir, "status.json"), `${JSON.stringify(value, null, 2)}\n`);
      if (previous !== status) {
        const config = await readCurrentConfig(
          join(this.#agentDir, "config.json"),
          this.#workerConfig,
          this.#identity.path,
        );
        await runStateCommand({
          agentId: this.#identity.path,
          agentDir: this.#agentDir,
          config,
          previous,
          status,
          reason,
        });
      }
    });
  }

  writeDone(value: unknown): Promise<void> {
    return this.#serialize(async () => {
      await replaceFile(join(this.#agentDir, "done"), `${JSON.stringify(value, null, 2)}\n`);
    });
  }

  writeInquiry(value: InquiryValue): Promise<boolean> {
    return this.#serialize(async () => {
      const existing = await readFile(this.#inquiryPath, "utf8").catch((error: unknown) => {
        if (isMissing(error)) return undefined;
        throw error;
      });
      if (existing !== undefined && existing !== "") {
        const current = asInquiry(parseJson(existing));
        if (current?.id === value.id) return false;
      }
      await replaceFile(this.#inquiryPath, inquiryText(value));
      return true;
    });
  }

  async readLatestInquiry(): Promise<InquiryValue | undefined> {
    const candidates: InquiryValue[] = [];
    const current = parseJson(await readFile(this.#inquiryPath, "utf8").catch(() => ""));
    const currentInquiry = asInquiry(current);
    if (currentInquiry !== undefined) candidates.push(currentInquiry);

    const responseValue = await this.#lastInquiry();
    if (responseValue !== undefined) candidates.push(responseValue);

    candidates.sort((left, right) => right.createdAt.localeCompare(left.createdAt));
    return candidates[0];
  }

  readStatus(): Promise<AgentStatus | undefined> {
    return readStatus(join(this.#agentDir, "status.json"));
  }

  async #lastInquiry(): Promise<InquiryValue | undefined> {
    let lines: string[];
    try {
      lines = (await readFile(join(this.#agentDir, "response.jsonl"), "utf8")).split("\n");
    } catch (error) {
      if (isMissing(error)) return undefined;
      throw error;
    }
    for (let index = lines.length - 1; index >= 0; index -= 1) {
      const line = lines[index];
      if (line === undefined) continue;
      const value = asInquiry(parseJson(line));
      if (value !== undefined) return value;
    }
    return undefined;
  }

  #serialize<T>(operation: () => Promise<T>): Promise<T> {
    const next = this.#queue.then(operation, operation);
    this.#queue = next.catch(() => {});
    return next;
  }
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

async function readCurrentConfig(
  path: string,
  fallback: AgentConfig | undefined,
  agentId: string,
): Promise<AgentConfig | undefined> {
  try {
    return JSON.parse(await readFile(path, "utf8")) as AgentConfig;
  } catch (error) {
    if (isMissing(error)) return fallback;
    process.stderr.write(
      `[state ${agentId}] unable to read current config for hook: ${errorText(error)}\n`,
    );
    return fallback;
  }
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

async function readStatus(path: string): Promise<AgentStatus | undefined> {
  let contents: string;
  try {
    contents = await readFile(path, "utf8");
  } catch (error) {
    if (isMissing(error)) return undefined;
    throw error;
  }
  try {
    const value = JSON.parse(contents) as { readonly status?: unknown };
    return typeof value.status === "string" ? (value.status as AgentStatus) : undefined;
  } catch {
    return undefined;
  }
}

async function replaceFile(path: string, value: string): Promise<void> {
  const previous = replacementQueues.get(path) ?? Promise.resolve();
  const replacement = previous.catch(() => {}).then(() => replaceFileOnce(path, value));
  let tracked: Promise<void>;
  tracked = replacement.finally(() => {
    if (replacementQueues.get(path) === tracked) replacementQueues.delete(path);
  });
  replacementQueues.set(path, tracked);
  return replacement;
}

async function replaceFileOnce(path: string, value: string): Promise<void> {
  await mkdir(dirname(path), { recursive: true });
  const temporary = `${path}.${process.pid}.${randomUUID()}.tmp`;
  let renamed = false;
  try {
    await writeFile(temporary, value, { mode: 0o600 });
    for (let attempt = 0; attempt < 5; attempt += 1) {
      try {
        await rename(temporary, path);
        renamed = true;
        return;
      } catch (error) {
        if (isMissing(error)) {
          await writeFile(path, value, { mode: 0o600 });
          return;
        }
        if (!isBusy(error) || attempt === 4) throw error;
        await new Promise((resolve) => setTimeout(resolve, 10 * (attempt + 1)));
      }
    }
  } finally {
    if (!renamed) await unlink(temporary).catch(() => {});
  }
}

function isBusy(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "EBUSY";
}

function inquiryText(value: InquiryValue): string {
  return `${JSON.stringify(value, null, 2)}\n`;
}

function parseJson(value: string): unknown {
  try {
    return JSON.parse(value) as unknown;
  } catch {
    return undefined;
  }
}

function asInquiry(value: unknown): InquiryValue | undefined {
  if (
    typeof value === "object" &&
    value !== null &&
    "id" in value &&
    typeof value.id === "string" &&
    "taskId" in value &&
    typeof value.taskId === "number" &&
    "question" in value &&
    typeof value.question === "string" &&
    "createdAt" in value &&
    typeof value.createdAt === "string"
  ) {
    return {
      type: "inquiry",
      id: value.id,
      taskId: value.taskId,
      question: value.question,
      createdAt: value.createdAt,
    };
  }
  return undefined;
}
