// Journal tailing advances only after complete JSONL records are committed.
import { mkdir, open, readFile, rename, writeFile } from "node:fs/promises";
import { dirname } from "node:path";
import type { JournalEvent } from "./protocol.ts";

type Cursor = { readonly offset: number };
export type JournalBatch = {
  readonly events: readonly JournalEvent[];
  commit(): Promise<void>;
};

export class JournalTail {
  readonly #journalPath: string;
  readonly #cursorPath: string;
  #offset = 0;
  #initialized = false;

  constructor(journalPath: string, cursorPath: string) {
    this.#journalPath = journalPath;
    this.#cursorPath = cursorPath;
  }

  async read(): Promise<JournalBatch> {
    if (!this.#initialized) await this.#loadCursor();
    let handle;
    try {
      handle = await open(this.#journalPath, "r");
    } catch (error) {
      if (isMissing(error)) return emptyBatch();
      throw error;
    }
    try {
      const { size } = await handle.stat();
      if (size < this.#offset) this.#offset = 0;
      if (size === this.#offset) return emptyBatch();
      const length = size - this.#offset;
      const buffer = Buffer.allocUnsafe(length);
      const { bytesRead } = await handle.read(buffer, 0, length, this.#offset);
      const end = buffer.subarray(0, bytesRead).lastIndexOf(0x0a);
      if (end < 0) return emptyBatch();
      const complete = buffer.subarray(0, end + 1);
      const events = complete
        .toString("utf8")
        .split("\n")
        .filter((line) => line.length > 0)
        .map(parseEvent);
      const nextOffset = this.#offset + Buffer.byteLength(complete);
      return {
        events,
        commit: async () => {
          this.#offset = nextOffset;
          await this.#saveCursor();
        },
      };
    } finally {
      await handle.close();
    }
  }

  async #loadCursor(): Promise<void> {
    this.#initialized = true;
    try {
      const parsed = JSON.parse(await readFile(this.#cursorPath, "utf8")) as Cursor;
      this.#offset = Number.isSafeInteger(parsed.offset) && parsed.offset >= 0 ? parsed.offset : 0;
    } catch (error) {
      if (!isMissing(error) && !(error instanceof SyntaxError)) throw error;
      this.#offset = 0;
    }
  }

  async #saveCursor(): Promise<void> {
    await mkdir(dirname(this.#cursorPath), { recursive: true });
    const temporary = `${this.#cursorPath}.${process.pid}.tmp`;
    await writeFile(temporary, `${JSON.stringify({ offset: this.#offset })}\n`, { mode: 0o600 });
    await rename(temporary, this.#cursorPath);
  }
}

function emptyBatch(): JournalBatch {
  return { events: [], commit: async () => {} };
}

function parseEvent(line: string): JournalEvent {
  const value = JSON.parse(line) as Partial<JournalEvent> & { readonly jobId?: string };
  const agentId = value.agentId ?? value.jobId;
  if (
    typeof value.id !== "string" ||
    (value.kind !== "prompt" &&
      value.kind !== "steer" &&
      value.kind !== "answer" &&
      value.kind !== "cancel") ||
    typeof agentId !== "string" ||
    typeof value.creatorUid !== "number" ||
    typeof value.principalUid !== "number" ||
    typeof value.principalGid !== "number" ||
    typeof value.createdAt !== "string"
  ) {
    throw new Error("Invalid journal event");
  }
  return { ...value, agentId } as JournalEvent;
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}
