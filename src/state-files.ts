// Agent output files are replaced atomically or appended one complete record at a time.
import { appendFile, mkdir, readFile, readdir, rename, unlink, writeFile } from "node:fs/promises";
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

export class StateFiles {
  readonly #agentDir: string;
  readonly #identity: AgentIdentity;
  readonly #config: AgentConfig | undefined;
  #queue: Promise<unknown> = Promise.resolve();

  constructor(agentDir: string, identity: AgentIdentity, config?: AgentConfig) {
    this.#agentDir = agentDir;
    this.#identity = identity;
    this.#config = config;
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
        await runStateCommand({
          agentId: this.#identity.path,
          agentDir: this.#agentDir,
          config: this.#config,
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

  removeDone(): Promise<void> {
    return this.#serialize(async () => {
      try {
        await unlink(join(this.#agentDir, "done"));
      } catch (error) {
        if (!isMissing(error)) throw error;
      }
    });
  }

  restoreInquiry(value: InquiryValue): Promise<void> {
    return this.#serialize(async () => {
      await replaceFile(join(this.#agentDir, "inquiry"), inquiryText(value));
    });
  }

  writeInquiry(value: InquiryValue): Promise<boolean> {
    return this.#serialize(async () => {
      const path = join(this.#agentDir, "inquiry");
      const existing = await readFile(path, "utf8").catch((error: unknown) => {
        if (isMissing(error)) return undefined;
        throw error;
      });
      if (existing !== undefined && existing !== "") {
        const current = asInquiry(parseJson(existing));
        if (current?.id === value.id) return false;
        if (current === undefined && (await this.#lastInquiryId()) === value.id) {
          if (await this.#hasInquiryAnswer(value.id)) {
            await replaceFile(path, inquiryText(value));
          }
          return false;
        }
      }
      await replaceFile(path, inquiryText(value));
      return true;
    });
  }

  async readLatestInquiry(): Promise<InquiryValue | undefined> {
    const candidates: InquiryValue[] = [];
    const current = parseJson(await readFile(join(this.#agentDir, "inquiry"), "utf8").catch(() => ""));
    const currentInquiry = asInquiry(current);
    if (currentInquiry !== undefined) candidates.push(currentInquiry);

    const responseValue = await this.#lastInquiry();
    if (responseValue !== undefined) candidates.push(responseValue);

    try {
      const entries = await readdir(join(this.#agentDir, "inquiries"));
      for (const entry of entries) {
        if (!entry.endsWith(".json")) continue;
        const value = asInquiry(parseJson(await readFile(join(this.#agentDir, "inquiries", entry), "utf8")));
        if (value !== undefined) candidates.push(value);
      }
    } catch (error) {
      if (!isMissing(error)) throw error;
    }
    candidates.sort((left, right) => right.createdAt.localeCompare(left.createdAt));
    return candidates[0];
  }

  readStatus(): Promise<AgentStatus | undefined> {
    return readStatus(join(this.#agentDir, "status.json"));
  }

  async #lastInquiryId(): Promise<string | undefined> {
    return (await this.#lastInquiry())?.id;
  }

  async #hasInquiryAnswer(inquiryId: string): Promise<boolean> {
    let contents: string;
    try {
      contents = await readFile(join(this.#agentDir, "response.jsonl"), "utf8");
    } catch (error) {
      if (isMissing(error)) return false;
      throw error;
    }
    return contents.split("\n").some((line) => {
      const value = parseJson(line);
      return (
        typeof value === "object" &&
        value !== null &&
        "type" in value &&
        value.type === "inquiry.answer" &&
        "inquiryId" in value &&
        value.inquiryId === inquiryId
      );
    });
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
  await mkdir(dirname(path), { recursive: true });
  const temporary = `${path}.${process.pid}.tmp`;
  await writeFile(temporary, value, { mode: 0o600 });
  await rename(temporary, path);
}

export function inquiryText(value: InquiryValue): string {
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
