// Run each agent's five-field crontab in its work directory and execution identity.
import { appendFile, mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import type { ToolExecutionResult } from "@earendil-works/pi-durable";
import { cronMatches, parseCrontab, type CrontabEntry } from "./crontab.ts";
import { runAgentHelper } from "./helper-runner.ts";
import { mountedAgentDir } from "./paths.ts";
import type { AgentIdentity } from "./protocol.ts";
import { executeToolRequest } from "./tool-runner.ts";

export type CronCommandRequest = {
  readonly identity: AgentIdentity;
  readonly command: string;
  readonly cwd: string;
  readonly environment: Readonly<Record<string, string>>;
  readonly shellPath: string | undefined;
  readonly signal: AbortSignal;
};

export type CronCommandResult = {
  readonly output: string;
  readonly exitCode: number | undefined;
  readonly failed: boolean;
};

export type CronSchedulerOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly execPath?: string;
  readonly nodePath?: string;
  readonly workerPath?: string;
  readonly pollMs?: number;
  readonly runCommand?: (request: CronCommandRequest) => Promise<CronCommandResult>;
  readonly onCommandCompleted?: (
    identity: AgentIdentity,
    command: string,
    cwd: string,
    output: string,
  ) => Promise<void>;
};

type IdentityState = { readonly records?: readonly AgentIdentity[] };

export class CronScheduler {
  readonly #options: CronSchedulerOptions;
  readonly #running = new Set<Promise<void>>();
  readonly #controllers = new Set<AbortController>();
  readonly #rebootSeen = new Set<string>();
  #timer: NodeJS.Timeout | undefined;
  #lastMinute: number | undefined;
  #stopped = false;

  constructor(options: CronSchedulerOptions) {
    this.#options = options;
  }

  start(): void {
    if (this.#timer !== undefined) return;
    void this.runDue(new Date()).catch((error: unknown) => this.#report(error));
    this.#timer = setInterval(() => {
      void this.runDue(new Date()).catch((error: unknown) => this.#report(error));
    }, this.#options.pollMs ?? 1_000);
  }

  async stop(): Promise<void> {
    this.#stopped = true;
    if (this.#timer !== undefined) clearInterval(this.#timer);
    for (const controller of this.#controllers) controller.abort();
    await Promise.allSettled([...this.#running]);
  }

  async runDue(now: Date): Promise<void> {
    if (this.#stopped) return;
    const minute = Math.floor(now.getTime() / 60_000);
    if (this.#lastMinute === minute) return;
    this.#lastMinute = minute;

    const identities = await loadIdentities(this.#options.stateRoot);
    const operations: Promise<void>[] = [];
    for (const identity of identities) {
      if (this.#stopped) break;
      const agentDir = mountedAgentDir(this.#options.mountRoot, identity.path);
      let text: string;
      try {
        text = await readFile(join(agentDir, "crontab"), "utf8");
      } catch (error) {
        if (isMissing(error)) continue;
        this.#report(`[cron ${identity.path}] unable to read crontab: ${errorText(error)}`);
        continue;
      }
      let entries: readonly CrontabEntry[];
      try {
        entries = parseCrontab(text);
      } catch (error) {
        this.#report(`[cron ${identity.path}] ${errorText(error)}`);
        continue;
      }
      for (const entry of entries) {
        if (this.#stopped) break;
        if (entry.reboot) {
          const key = `${identity.path}\0${entry.line}\0${entry.schedule}\0${entry.command}`;
          if (this.#rebootSeen.has(key)) continue;
          this.#rebootSeen.add(key);
        } else if (!cronMatches(entry, now)) {
          continue;
        }
        operations.push(this.#launch(identity, agentDir, entry));
      }
    }
    await Promise.allSettled(operations);
  }

  #launch(identity: AgentIdentity, agentDir: string, entry: CrontabEntry): Promise<void> {
    const controller = new AbortController();
    this.#controllers.add(controller);
    const operation = this.#execute(identity, agentDir, entry, controller.signal)
      .catch((error: unknown) => {
        this.#report(`[cron ${identity.path}] ${errorText(error)}`);
      })
      .finally(() => {
        this.#controllers.delete(controller);
        this.#running.delete(operation);
      });
    this.#running.add(operation);
    return operation;
  }

  async #execute(
    identity: AgentIdentity,
    agentDir: string,
    entry: CrontabEntry,
    signal: AbortSignal,
  ): Promise<void> {
    const cwd = join(agentDir, "work");
    await mkdir(cwd, { recursive: true });
    const startedAt = new Date().toISOString();
    await this.#append(agentDir, {
      type: "cron.start",
      line: entry.line,
      schedule: entry.schedule,
      command: entry.command,
      agentId: identity.path,
      cwd,
      at: startedAt,
    });

    let result: CronCommandResult;
    try {
      result = await this.#runCommand({
        identity,
        command: entry.command,
        cwd,
        environment: {
          RAF_AGENT: identity.path,
          RAF_AGENT_DIR: agentDir,
          ...entry.environment,
        },
        shellPath: entry.environment.SHELL,
        signal,
      });
    } catch (error) {
      result = {
        output: "",
        exitCode: undefined,
        failed: true,
      };
      await this.#append(agentDir, {
        type: "cron.end",
        line: entry.line,
        schedule: entry.schedule,
        command: entry.command,
        agentId: identity.path,
        status: signal.aborted ? "canceled" : "failed",
        error: errorText(error),
        at: new Date().toISOString(),
      });
      return;
    }

    await this.#append(agentDir, {
      type: "cron.end",
      line: entry.line,
      schedule: entry.schedule,
      command: entry.command,
      agentId: identity.path,
      status: result.failed ? "failed" : "done",
      ...(result.exitCode === undefined ? {} : { exitCode: result.exitCode }),
      ...(result.output === "" ? {} : { output: result.output }),
      at: new Date().toISOString(),
    });
    const completed = this.#options.onCommandCompleted;
    if (completed !== undefined) {
      await completed(identity, entry.command, cwd, result.output)
        .catch((error: unknown) => this.#report(error));
    }
  }

  #runCommand(request: CronCommandRequest): Promise<CronCommandResult> {
    if (this.#options.runCommand !== undefined) return this.#options.runCommand(request);
    if (
      this.#options.execPath !== undefined &&
      this.#options.nodePath !== undefined &&
      this.#options.workerPath !== undefined
    ) {
      return runAgentHelper<ToolExecutionResult>(
        {
          stateRoot: this.#options.stateRoot,
          mountRoot: this.#options.mountRoot,
          agentId: request.identity.path,
          execPath: this.#options.execPath,
          nodePath: this.#options.nodePath,
          workerPath: this.#options.workerPath,
          cwd: request.cwd,
          env: request.environment,
        },
        {
          tool: "bash",
          arguments: { command: request.command },
          cwd: request.cwd,
          env: request.environment,
          ...(request.shellPath === undefined ? {} : { shellPath: request.shellPath }),
        },
        request.signal,
      ).then(commandResult);
    }
    return executeToolRequest(
      {
        tool: "bash",
        arguments: { command: request.command },
        cwd: request.cwd,
        env: request.environment,
        ...(request.shellPath === undefined ? {} : { shellPath: request.shellPath }),
      },
      request.signal,
    ).then(commandResult);
  }

  async #append(agentDir: string, value: unknown): Promise<void> {
    try {
      await appendFile(join(agentDir, "cron.jsonl"), `${JSON.stringify(value)}\n`);
    } catch (error) {
      this.#report(`[cron] unable to append cron.jsonl: ${errorText(error)}`);
    }
  }

  #report(error: unknown): void {
    process.stderr.write(`[bridge] ${errorText(error)}\n`);
  }
}

function commandResult(result: ToolExecutionResult): CronCommandResult {
  const structured = typeof result.structuredOutput === "object" && result.structuredOutput !== null
    ? result.structuredOutput
    : undefined;
  const structuredOutput = structured !== undefined && "output" in structured &&
      typeof structured.output === "string"
    ? structured.output
    : undefined;
  const exitCode = structured !== undefined && "exitCode" in structured &&
      typeof structured.exitCode === "number"
    ? structured.exitCode
    : undefined;
  const output = structuredOutput ?? result.output
    ?.flatMap((part) => part.type === "text" ? [part.text] : [])
    .join("") ?? "";
  return {
    output,
    exitCode,
    failed: result.isError === true || (exitCode !== undefined && exitCode !== 0),
  };
}

async function loadIdentities(stateRoot: string): Promise<readonly AgentIdentity[]> {
  try {
    const value = JSON.parse(
      await readFile(join(stateRoot, ".raf", "identities.json"), "utf8"),
    ) as IdentityState;
    return value.records ?? [];
  } catch (error) {
    if (isMissing(error)) return [];
    throw error;
  }
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
