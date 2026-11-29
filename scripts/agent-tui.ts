// Minimal line-oriented chat client for one filesystem agent.
import { appendFile, open, readFile, stat } from "node:fs/promises";
import { join } from "node:path";
import { createInterface } from "node:readline/promises";

export type ChatLine = {
  readonly role: "you" | "agent" | "tool" | "error";
  readonly text: string;
};

export async function readChatHistory(agentDir: string): Promise<ChatLine[]> {
  const responsePath = join(agentDir, "response.jsonl");
  let data: string;
  try {
    data = await readFile(responsePath, "utf8");
  } catch (error) {
    if (!isMissing(error)) throw error;
    data = "";
  }
  const lines = data
    .split("\n")
    .filter((line) => line !== "")
    .flatMap((line) => chatLines(parseJson(line)));
  if (lines.length > 0) return lines;

  const prompt = await readOptional(join(agentDir, "prompt"));
  if (prompt.trim() !== "") lines.push({ role: "you", text: prompt.trim() });
  const response = await readOptional(join(agentDir, "response.md"));
  if (response.trim() !== "") lines.push({ role: "agent", text: response.trim() });
  return lines;
}

export async function runAgentChat(agentDir: string, printOnly: boolean): Promise<void> {
  await requireAgentDirectory(agentDir);
  const history = await readChatHistory(agentDir);
  for (const line of history) printLine(line);
  if (printOnly || !process.stdin.isTTY || !process.stdout.isTTY) return;

  const tail = new ChatTail(join(agentDir, "response.jsonl"));
  await tail.initialize();
  const input = createInterface({ input: process.stdin, output: process.stdout });
  try {
    while (true) {
      const message = await input.question(`\n[${await readStatus(agentDir)}] you> `);
      if (message.trim() === "" || message.trim() === "/exit") return;
      if (message.trim() === "/history") {
        for (const line of await readChatHistory(agentDir)) printLine(line);
        continue;
      }
      if (message.trim() === "/status") {
        process.stdout.write(`${await statusText(agentDir)}\n`);
        continue;
      }
      try {
        await submitMessage(agentDir, message);
        if ((await waitForTurn(agentDir, tail, input)) === "terminal") return;
      } catch (error) {
        printLine({ role: "error", text: errorText(error) });
      }
    }
  } finally {
    input.close();
  }
}

async function submitMessage(agentDir: string, text: string): Promise<void> {
  const status = await readStatus(agentDir);
  if (status === "setup") {
    throw new Error("agent is not bootstrapped; write prompt before starting chat");
  }
  if (status === "failed" || status === "canceled") {
    throw new Error(`agent is ${status}; write a new prompt to retry`);
  }
  await appendFile(join(agentDir, "input"), `${text}\n`);
}

async function waitForTurn(
  agentDir: string,
  tail: ChatTail,
  input: ReturnType<typeof createInterface>,
): Promise<"done" | "terminal"> {
  process.stdout.write(`agent is working... [${await readStatus(agentDir)}]\n`);
  let lastInquiry = "";
  let observedActivity = false;
  let lastStatus = "";
  while (true) {
    const lines = await tail.readNew();
    for (const line of lines) printLine(line);
    if (lines.length > 0) observedActivity = true;
    const status = await readStatus(agentDir);
    if (status !== lastStatus) {
      lastStatus = status;
      process.stdout.write(`[${status}]\n`);
    }
    if (status === "queued" || status === "running" || status === "waiting") {
      observedActivity = true;
    }
    if (status === "waiting") {
      const inquiry = await readInquiry(agentDir);
      if (inquiry !== undefined && inquiry !== lastInquiry) {
        lastInquiry = inquiry;
        const answer = await input.question(`\nagent asks: ${inquiry}\nanswer> `);
        if (answer.trim() === "/exit") return "terminal";
        await appendFile(join(agentDir, "input"), `${answer}\n`);
      }
    }
    if (status === "done" && observedActivity) {
      for (const line of await tail.readNew()) printLine(line);
      return "done";
    }
    if (status === "failed" || status === "canceled") {
      process.stdout.write(`agent ${status}: ${await statusReason(agentDir)}\n`);
      return "terminal";
    }
    await new Promise((resolveWait) => setTimeout(resolveWait, 200));
  }
}

function printLine(line: ChatLine): void {
  const prefix =
    line.role === "you"
      ? "you> "
      : line.role === "agent"
        ? "agent> "
        : line.role === "tool"
          ? "tool> "
          : "error> ";
  process.stdout.write(`${prefix}${line.text.replace(/\n/g, `\n${prefix}`)}\n`);
}

function chatLines(value: unknown): ChatLine[] {
  if (!isRecord(value) || typeof value.type !== "string") return [];
  if (value.type === "start" && typeof value.text === "string" && value.text.trim() !== "") {
    return [{ role: "you", text: value.text.trim() }];
  }
  if (value.type === "answer" && typeof value.text === "string" && value.text.trim() !== "") {
    return [{ role: "agent", text: value.text.trim() }];
  }
  if (value.type === "inquiry" && typeof value.question === "string") {
    return [{ role: "agent", text: value.question }];
  }
  if (value.type === "inquiry.answer" && "value" in value) {
    return [{ role: "you", text: JSON.stringify(value.value) }];
  }
  if (value.type === "tool.start" && typeof value.name === "string") {
    return [{ role: "tool", text: toolInvocation(value.name, value.arguments) }];
  }
  if (value.type === "tool.arguments" && typeof value.name === "string") {
    return [{ role: "tool", text: toolInvocation(value.name, value.arguments) }];
  }
  if (value.type === "tool.end" && typeof value.name === "string") {
    return [{ role: "tool", text: toolResult(value.name, value) }];
  }
  if (value.type === "error") {
    const text =
      typeof value.detail === "string"
        ? value.detail
        : typeof value.reason === "string"
          ? value.reason
          : "unknown error";
    return [{ role: "error", text }];
  }
  return [];
}

function toolInvocation(name: string, argumentsValue: unknown): string {
  if (isRecord(argumentsValue) && typeof argumentsValue.command === "string") {
    return `${name} command: ${argumentsValue.command}`;
  }
  if (argumentsValue === undefined) return `calling ${name}`;
  return `${name} arguments: ${JSON.stringify(argumentsValue) ?? String(argumentsValue)}`;
}

function toolResult(name: string, value: Readonly<Record<string, unknown>>): string {
  const status = typeof value.status === "string" ? value.status : "done";
  const label = status === "done" ? "result" : status;
  const output =
    typeof value.output === "string" && value.output.trim() !== ""
      ? value.output.replace(/\n$/, "")
      : "(no output)";
  return `${name} ${label}: ${output}`;
}

class ChatTail {
  readonly #path: string;
  #offset = 0;
  #pending = "";

  constructor(path: string) {
    this.#path = path;
  }

  async initialize(): Promise<void> {
    try {
      this.#offset = (await stat(this.#path)).size;
    } catch (error) {
      if (!isMissing(error)) throw error;
    }
  }

  async readNew(): Promise<ChatLine[]> {
    let file;
    try {
      file = await open(this.#path, "r");
    } catch (error) {
      if (isMissing(error)) return [];
      throw error;
    }
    try {
      const { size } = await file.stat();
      if (size <= this.#offset) return [];
      const buffer = Buffer.allocUnsafe(size - this.#offset);
      const { bytesRead } = await file.read(buffer, 0, buffer.length, this.#offset);
      this.#offset += bytesRead;
      this.#pending += buffer.subarray(0, bytesRead).toString("utf8");
      const end = this.#pending.lastIndexOf("\n");
      if (end < 0) return [];
      const complete = this.#pending.slice(0, end);
      this.#pending = this.#pending.slice(end + 1);
      return complete.split("\n").flatMap((line) => chatLines(parseJson(line)));
    } finally {
      await file.close();
    }
  }
}

async function requireAgentDirectory(agentDir: string): Promise<void> {
  for (const name of [".template", "status.json", "prompt"]) {
    if (await exists(join(agentDir, name))) return;
  }
  throw new Error(`${agentDir} is not a RAF agent directory`);
}

async function readInquiry(agentDir: string): Promise<string | undefined> {
  const value = parseJson(await readOptional(join(agentDir, "inquiry")));
  return isRecord(value) && typeof value.question === "string" ? value.question : undefined;
}

async function readStatus(agentDir: string): Promise<string> {
  const value = parseJson(await readOptional(join(agentDir, "status.json")));
  return isRecord(value) && typeof value.status === "string" ? value.status : "setup";
}

async function statusReason(agentDir: string): Promise<string> {
  const value = parseJson(await readOptional(join(agentDir, "status.json")));
  return isRecord(value) && typeof value.reason === "string" ? value.reason : "";
}

async function statusText(agentDir: string): Promise<string> {
  const reason = await statusReason(agentDir);
  return `${await readStatus(agentDir)}${reason === "" ? "" : ` (${reason})`}`;
}

async function readOptional(path: string): Promise<string> {
  try {
    return await readFile(path, "utf8");
  } catch (error) {
    if (isMissing(error)) return "";
    throw error;
  }
}

async function exists(path: string): Promise<boolean> {
  try {
    await stat(path);
    return true;
  } catch {
    return false;
  }
}

function parseJson(value: string): unknown {
  try {
    return JSON.parse(value) as unknown;
  } catch {
    return undefined;
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null;
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
