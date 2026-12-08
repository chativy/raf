// Minimal line-oriented chat client for one filesystem agent.
import { execFile } from "node:child_process";
import { appendFile, open, readdir, readFile, stat } from "node:fs/promises";
import { basename, dirname, join, resolve, sep } from "node:path";
import { promisify } from "node:util";
import { macFuseMountpoints } from "./raf-mounts.ts";
import { TerminalInputDecoder } from "./terminal-input.ts";

export type ChatLine = {
  readonly role: "you" | "agent" | "tool" | "error";
  readonly text: string;
};

type PromptResult =
  | { readonly type: "line"; readonly text: string }
  | { readonly type: "agents" }
  | { readonly type: "exit" };

type AgentChoice = {
  readonly directory: string;
  readonly label: string;
  readonly status: string;
};

export function chatInputRecord(text: string): string {
  return text.includes("\n") ? JSON.stringify({ text }) : text;
}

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
  const direct = await isAgentDirectory(agentDir);
  let selected = direct ? agentDir : (await discoverAgentDirectories(agentDir))[0]?.directory;
  if (selected === undefined) throw new Error(`${agentDir} contains no RAF agents`);
  if (printOnly) {
    for (const line of await readChatHistory(selected)) printLine(line);
    return;
  }
  if (!process.stdin.isTTY || !process.stdout.isTTY) {
    for (const line of await readChatHistory(selected)) printLine(line);
    return;
  }
  const terminal = new TerminalInput();
  if (!direct) {
    const choice = await chooseAgent(await discoverAgentDirectories(agentDir));
    if (choice === undefined) return;
    selected = choice.directory;
  }
  while (true) {
    if (!(await isAgentDirectory(selected))) {
      const choice = await chooseAgent(await discoverAgentDirectories(dirname(selected)));
      if (choice === undefined) return;
      selected = choice.directory;
    }
    const result = await runChat(selected, terminal);
    if (result === "exit") return;
    const choice = await chooseAgent(await discoverAgentDirectories(dirname(selected)));
    if (choice === undefined) return;
    selected = choice.directory;
  }
}

async function runChat(agentDir: string, terminal: TerminalInput): Promise<"switch" | "exit"> {
  for (const line of await readChatHistory(agentDir)) printLine(line);
  const tail = new ChatTail(join(agentDir, "response.jsonl"));
  await tail.initialize();
  while (true) {
    const prompt = await terminal.readLine(`\n[${await readStatus(agentDir)}] you> `);
    if (prompt.type === "agents") return "switch";
    if (prompt.type === "exit") return "exit";
    const message = prompt.text;
    if (message.trim() === "") continue;
    if (message.trim() === "/exit") return "exit";
    if (message.trim() === "/agents" || message.trim() === "/switch") return "switch";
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
      const turn = await waitForTurn(agentDir, tail, terminal);
      if (turn === "terminal") return "exit";
      if (turn === "switch") return "switch";
    } catch (error) {
      printLine({ role: "error", text: errorText(error) });
    }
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
  await appendChatInput(agentDir, text);
}

async function waitForTurn(
  agentDir: string,
  tail: ChatTail,
  terminal: TerminalInput,
): Promise<"done" | "terminal" | "switch"> {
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
        const answer = await terminal.readLine(`\nagent asks: ${inquiry}\nanswer> `);
        if (answer.type === "agents" || (answer.type === "line" && answer.text.trim() === "/agents")) return "switch";
        if (answer.type === "exit" || answer.text.trim() === "/exit") return "terminal";
        await appendChatInput(agentDir, answer.text);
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
  if (value.type === "start" && typeof value.text === "string") {
    const text = startInputText(value.text);
    if (text !== "") return [{ role: "you", text }];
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

function startInputText(value: string): string {
  const parsed = parseJson(value);
  if (
    isRecord(parsed) &&
    typeof parsed.text === "string" &&
    Object.keys(parsed).length === 1
  ) {
    return parsed.text.trim();
  }
  return value.trim();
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

async function isAgentDirectory(agentDir: string): Promise<boolean> {
  for (const name of [".template", "status.json", "prompt"]) {
    if (await exists(join(agentDir, name))) return true;
  }
  return false;
}

async function discoverAgentDirectories(startDir: string): Promise<AgentChoice[]> {
  const start = resolve(startDir);
  if (await isAgentDirectory(start)) {
    return [{ directory: start, label: basename(start), status: await readStatus(start) }];
  }
  const candidates = macFuseMountpoints((await promisify(execFile)("/sbin/mount")).stdout);
  const roots: string[] = [];
  for (const root of candidates) {
    const metadataPath = join(dirname(root), ".rafstate", basename(root), ".raf", "mount.json");
    try {
      const metadata = JSON.parse(await readFile(metadataPath, "utf8")) as { readonly mountRoot?: unknown };
      if (metadata.mountRoot === root) roots.push(root);
    } catch {
      // Ignore non-RAF macFUSE mounts.
    }
  }
  const containing = roots
    .filter((root) => start === root || start.startsWith(`${root}${sep}`))
    .sort((left, right) => right.length - left.length);
  const nearest = containing[0];
  const selectedRoots = nearest === undefined ? roots : [nearest];
  const choices: AgentChoice[] = [];
  for (const mountRoot of selectedRoots) {
    const agentsRoot = join(mountRoot, "agents");
    await scanAgentChoices(mountRoot, agentsRoot, [], roots.length > 1, choices);
  }
  return choices.sort((left, right) => left.label.localeCompare(right.label));
}

async function scanAgentChoices(
  mountRoot: string,
  directory: string,
  parts: string[],
  includeMountName: boolean,
  choices: AgentChoice[],
): Promise<void> {
  let entries;
  try {
    entries = await readdir(directory, { withFileTypes: true });
  } catch (error) {
    if (isMissing(error)) return;
    throw error;
  }
  for (const entry of entries) {
    if (!entry.isDirectory() || entry.name.startsWith(".")) continue;
    const agentParts = [...parts, entry.name];
    const agentDir = join(directory, entry.name);
    if (await isAgentDirectory(agentDir)) {
      const agentId = agentParts.join("/");
      choices.push({
        directory: agentDir,
        label: includeMountName ? `${basename(mountRoot)}:${agentId}` : agentId,
        status: await readStatus(agentDir),
      });
    }
    await scanAgentChoices(mountRoot, join(agentDir, "agents"), agentParts, includeMountName, choices);
  }
}

async function chooseAgent(choices: readonly AgentChoice[]): Promise<AgentChoice | undefined> {
  if (choices.length === 0) return undefined;
  let selected = 0;
  const render = () => {
    process.stdout.write("\x1b[2J\x1b[H");
    process.stdout.write("Select an agent (↑/↓, enter; q to quit)\n\n");
    choices.forEach((choice, index) => {
      process.stdout.write(`${index === selected ? ">" : " "} ${choice.label} [${choice.status}]\n`);
    });
  };
  process.stdout.write("\x1b[?25l");
  process.stdin.setRawMode(true);
  process.stdin.resume();
  process.stdin.setEncoding("utf8");
  render();
  return new Promise((resolveChoice) => {
    const finish = (choice: AgentChoice | undefined) => {
      process.stdin.off("data", onData);
      process.stdin.setRawMode(false);
      process.stdin.pause();
      process.stdout.write("\x1b[?25h\x1b[2J\x1b[H");
      resolveChoice(choice);
    };
    const onData = (data: string) => {
      for (const key of data.match(/\x1b\[[A-Za-z]|[\s\S]/gu) ?? []) {
        if (key === "\x1b[A" || key === "k") {
          selected = (selected - 1 + choices.length) % choices.length;
          render();
        } else if (key === "\x1b[B" || key === "j") {
          selected = (selected + 1) % choices.length;
          render();
        } else if (key === "\r" || key === "\n") {
          finish(choices[selected]);
          return;
        } else if (key === "q" || key === "\x1b" || key === "\x03") {
          finish(undefined);
          return;
        }
      }
    };
    process.stdin.on("data", onData);
  });
}

class TerminalInput {
  readonly #input: NodeJS.ReadStream;
  readonly #output: NodeJS.WriteStream;

  constructor(input: NodeJS.ReadStream = process.stdin, output: NodeJS.WriteStream = process.stdout) {
    this.#input = input;
    this.#output = output;
  }

  async readLine(prompt: string): Promise<PromptResult> {
    this.#output.write("\x1b[?2004h\x1b[>4;2m");
    this.#output.write(prompt);
    this.#input.setRawMode(true);
    this.#input.resume();
    this.#input.setEncoding("utf8");
    const decoder = new TerminalInputDecoder();
    const promptColumn = lastLineLength(prompt);
    let value = "";
    let renderedLines = 0;
    let finished = false;
    return new Promise((resolvePrompt) => {
      const render = () => {
        if (renderedLines > 0) this.#output.write(`\x1b[${renderedLines}A`);
        this.#output.write("\r");
        if (promptColumn > 0) this.#output.write(`\x1b[${promptColumn}C`);
        this.#output.write(`\x1b[J${value}`);
        renderedLines = value.split("\n").length - 1;
      };
      const finish = (result: PromptResult) => {
        if (finished) return;
        finished = true;
        this.#input.off("data", onData);
        this.#input.setRawMode(false);
        this.#input.pause();
        this.#output.write("\x1b[>4;0m\x1b[?2004l");
        if (!value.endsWith("\n")) this.#output.write("\n");
        resolvePrompt(result);
      };
      const onData = (data: string) => {
        for (const event of decoder.push(data)) {
          if (finished) break;
          if (event.type === "submit") {
            if (hasLineContinuation(value)) {
              value = `${value.slice(0, -1)}\n`;
              render();
              continue;
            }
            finish({ type: "line", text: value });
            return;
          }
          if (event.type === "newline") {
            value += "\n";
            render();
            continue;
          }
          if (event.type === "backspace") {
            const characters = Array.from(value);
            characters.pop();
            value = characters.join("");
            render();
            continue;
          }
          if (event.type === "text") {
            value += event.text;
            render();
            continue;
          }
          if (event.type === "agents") {
            finish({ type: "agents" });
            return;
          }
          if (event.type === "exit") finish({ type: "exit" });
        }
      };
      this.#input.on("data", onData);
    });
  }
}

export function hasLineContinuation(value: string): boolean {
  let backslashes = 0;
  for (let index = value.length - 1; index >= 0 && value[index] === "\\"; index -= 1) {
    backslashes += 1;
  }
  return backslashes % 2 === 1;
}

function lastLineLength(value: string): number {
  return Array.from(value.slice(value.lastIndexOf("\n") + 1)).length;
}

async function appendChatInput(agentDir: string, text: string): Promise<void> {
  await appendFile(join(agentDir, "input"), `${chatInputRecord(text)}\n`);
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
