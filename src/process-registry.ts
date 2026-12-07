// Track and restore bash-created background processes per agent.
import { execFile } from "node:child_process";
import { randomUUID } from "node:crypto";
import { appendFile, mkdir, readFile, rename, writeFile } from "node:fs/promises";
import { join } from "node:path";
import { promisify } from "node:util";
import type { AgentIdentity } from "./protocol.ts";
import { mountedAgentDir } from "./paths.ts";
import { runAgentHelper } from "./helper-runner.ts";

type ProcessRecord = {
  id: string;
  agentId: string;
  command: string;
  cwd: string;
  desired: "running" | "stopped";
  status: "running" | "exited" | "failed";
  pids: number[];
  startedAt: string;
  notified: boolean;
  lastOutput: string;
};

type ProcessState = { records: ProcessRecord[] };

type ScannedProcess = {
  readonly pid: number;
  readonly parentPid: number;
  readonly state: string;
  readonly command: string;
};

export type ProcessRegistryOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly execPath?: string;
  readonly nodePath?: string;
  readonly processControlPath: string;
  readonly toolRunnerPath: string;
  readonly settleMs?: number;
  readonly scanProcesses?: (identity: AgentIdentity) => Promise<readonly ScannedProcess[]>;
  readonly controlProcesses?: (identity: AgentIdentity, request: unknown) => Promise<void>;
  readonly restartBash?: (identity: AgentIdentity, command: string, cwd: string) => Promise<void>;
};

export class ProcessRegistry {
  readonly #options: ProcessRegistryOptions;
  readonly #path: string;
  #records: ProcessRecord[] = [];
  #writing = Promise.resolve();

  constructor(options: ProcessRegistryOptions) {
    this.#options = options;
    this.#path = join(options.stateRoot, ".raf", "processes.json");
  }

  async load(): Promise<void> {
    try {
      this.#records = (JSON.parse(await readFile(this.#path, "utf8")) as ProcessState).records;
    } catch (error) {
      if (!isMissing(error)) throw error;
    }
  }

  list(agentId?: string): readonly ProcessRecord[] {
    return this.#records.filter((record) => agentId === undefined || record.agentId === agentId);
  }

  async registerBash(
    identity: AgentIdentity,
    command: string,
    cwd: string,
    output: string,
  ): Promise<void> {
    await new Promise((resolve) => setTimeout(resolve, this.#options.settleMs ?? 100));
    const known = new Set(
      this.#records.filter((record) => record.status === "running").flatMap((record) => record.pids),
    );
    const processes = (await this.#scan(identity))
      .filter(isBackgroundCandidate)
      .filter((value) => !known.has(value.pid));
    if (processes.length === 0) return;
    this.#records.push({
      id: randomUUID(),
      agentId: identity.path,
      command,
      cwd,
      desired: "running",
      status: "running",
      pids: processes.map((value) => value.pid),
      startedAt: new Date().toISOString(),
      notified: false,
      lastOutput: output.slice(-8_192),
    });
    await this.#save();
  }

  async monitor(identities: ReadonlyMap<string, AgentIdentity>): Promise<void> {
    let changed = false;
    for (const record of this.#records) {
      if (record.status !== "running") continue;
      const identity = identities.get(record.agentId);
      if (identity === undefined) {
        record.desired = "stopped";
        record.status = "exited";
        record.notified = true;
        changed = true;
        continue;
      }
      const live = new Set((await this.#scan(identity)).map((value) => value.pid));
      if (record.pids.some((pid) => live.has(pid))) continue;
      record.desired = "stopped";
      record.status = "exited";
      changed = true;
      if (!record.notified) {
        record.notified = true;
        await this.#notify(record);
      }
    }
    if (changed) await this.#save();
  }

  async restore(identities: ReadonlyMap<string, AgentIdentity>): Promise<void> {
    for (const record of this.#records) {
      if (record.desired !== "running" || record.status === "exited") continue;
      const identity = identities.get(record.agentId);
      if (identity === undefined) continue;
      try {
        await this.#runBash(identity, record.command, record.cwd);
        record.status = "running";
        const known = new Set(
          this.#records
            .filter((candidate) => candidate !== record && candidate.status === "running")
            .flatMap((candidate) => candidate.pids),
        );
        record.pids = (await this.#scan(identity))
          .filter(isBackgroundCandidate)
          .filter((value) => !known.has(value.pid))
          .map((value) => value.pid);
      } catch (error) {
        record.status = "failed";
        record.lastOutput = error instanceof Error ? error.message : String(error);
      }
    }
    await this.#save();
  }

  async stopAll(identities: ReadonlyMap<string, AgentIdentity>): Promise<void> {
    for (const agentId of new Set(this.#records.filter((record) => record.status === "running").map((record) => record.agentId))) {
      const identity = identities.get(agentId);
      if (identity === undefined) continue;
      await this.#control(identity, { action: "kill-all" });
    }
  }

  async kill(agentId: string, jobId: string, identities: ReadonlyMap<string, AgentIdentity>): Promise<boolean> {
    const exact = this.#records.find((value) => value.agentId === agentId && value.id === jobId);
    const matches = exact === undefined
      ? this.#records.filter((value) => value.agentId === agentId && value.id.startsWith(jobId))
      : [exact];
    const identity = identities.get(agentId);
    if (matches.length !== 1 || identity === undefined) return false;
    const record = matches[0];
    if (record === undefined) return false;
    record.desired = "stopped";
    record.status = "exited";
    record.notified = true;
    await this.#control(identity, { action: "kill", pids: record.pids });
    await this.#save();
    return true;
  }

  async #notify(record: ProcessRecord): Promise<void> {
    const message = JSON.stringify({
      type: "background_process_exit",
      processId: record.id,
      agentId: record.agentId,
      command: record.command,
      cwd: record.cwd,
      pids: record.pids,
      startedAt: record.startedAt,
      detectedAt: new Date().toISOString(),
      status: record.status,
      lastOutput: record.lastOutput,
    });
    await appendFile(join(mountedAgentDir(this.#options.mountRoot, record.agentId), "input"), `${message}\n`).catch(() => {});
  }

  async #runBash(identity: AgentIdentity, command: string, cwd: string): Promise<void> {
    if (this.#options.restartBash !== undefined) {
      await this.#options.restartBash(identity, command, cwd);
      return;
    }
    if (this.#options.execPath === undefined || this.#options.nodePath === undefined) {
      throw new Error("agent helper is unavailable");
    }
    await runAgentHelper(
      {
        stateRoot: this.#options.stateRoot,
        mountRoot: this.#options.mountRoot,
        agentId: identity.path,
        execPath: this.#options.execPath,
        nodePath: this.#options.nodePath,
        workerPath: this.#options.toolRunnerPath,
        cwd,
      },
      { tool: "bash", arguments: { command }, cwd },
      undefined,
    );
  }

  async #control(identity: AgentIdentity, request: unknown): Promise<void> {
    if (this.#options.controlProcesses !== undefined) {
      await this.#options.controlProcesses(identity, request);
      return;
    }
    if (this.#options.execPath === undefined || this.#options.nodePath === undefined) return;
    await runAgentHelper(
      {
        stateRoot: this.#options.stateRoot,
        mountRoot: this.#options.mountRoot,
        agentId: identity.path,
        execPath: this.#options.execPath,
        nodePath: this.#options.nodePath,
        workerPath: this.#options.processControlPath,
        cwd: mountedAgentDir(this.#options.mountRoot, identity.path),
      },
      request,
      undefined,
    );
  }

  async #scan(identity: AgentIdentity): Promise<readonly ScannedProcess[]> {
    if (this.#options.scanProcesses !== undefined) return this.#options.scanProcesses(identity);
    const output = await promisify(execFile)("ps", ["-axo", "uid=,ppid=,pid=,stat=,command="]);
    return output.stdout.trim().split("\n").flatMap((line) => {
      const match = /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/.exec(line);
      if (match === null || Number(match[1]) !== identity.uid) return [];
      const parentPid = Number(match[2]);
      const pid = Number(match[3]);
      if (!Number.isSafeInteger(pid) || pid <= 0) return [];
      return [{
        pid,
        parentPid,
        state: match[4] ?? "",
        command: match[5] ?? "",
      }];
    });
  }

  async #save(): Promise<void> {
    const data = `${JSON.stringify({ records: this.#records }, null, 2)}\n`;
    this.#writing = this.#writing.then(async () => {
      await mkdir(join(this.#options.stateRoot, ".raf"), { recursive: true });
      const temporary = `${this.#path}.${process.pid}.tmp`;
      await writeFile(temporary, data, { mode: 0o600 });
      await rename(temporary, this.#path);
    });
    await this.#writing;
  }
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

function isBackgroundCandidate(process: ScannedProcess): boolean {
  return process.parentPid === 1 && !process.state.toUpperCase().includes("Z");
}
