// Run a configured command after one agent status transition.
import { spawn } from "node:child_process";
import type { AgentConfig } from "./protocol.ts";
import type { AgentStatus } from "./state-files.ts";

type StateCommandOptions = {
  readonly agentId: string;
  readonly agentDir: string;
  readonly config: AgentConfig | undefined;
  readonly previous: AgentStatus | undefined;
  readonly status: AgentStatus;
  readonly reason: string;
};

export async function runStateCommand(options: StateCommandOptions): Promise<void> {
  const command = options.config?.stateCommands?.[options.status];
  if (command === undefined) return;
  if (!Array.isArray(command) || command.length === 0 || command.some((value) => typeof value !== "string")) {
    process.stderr.write(`[state ${options.agentId}] ${options.status} command must be a string array\n`);
    return;
  }
  if (command[0] === "") {
    process.stderr.write(`[state ${options.agentId}] ${options.status} command has no executable\n`);
    return;
  }
  const executable = command[0];
  const args = [
    ...command.slice(1),
    "--agent",
    options.agentId,
    "--state",
    options.status,
    "--previous-state",
    options.previous ?? "",
    "--reason",
    options.reason,
    "--agent-dir",
    options.agentDir,
  ];
  await new Promise<void>((resolve) => {
    const child = spawn(executable, args, {
      cwd: options.agentDir,
      env: {
        ...process.env,
        REACTIVEFUSE_AGENT: options.agentId,
        REACTIVEFUSE_STATE: options.status,
        REACTIVEFUSE_PREVIOUS_STATE: options.previous ?? "",
        REACTIVEFUSE_REASON: options.reason,
        REACTIVEFUSE_AGENT_DIR: options.agentDir,
      },
      stdio: "inherit",
    });
    child.once("error", (error) => {
      process.stderr.write(`[state ${options.agentId}] ${options.status} command: ${error.message}\n`);
      resolve();
    });
    child.once("exit", (code, signal) => {
      if (code !== 0) {
        process.stderr.write(
          `[state ${options.agentId}] ${options.status} command exited (${code ?? signal ?? "unknown"})\n`,
        );
      }
      resolve();
    });
  });
}
