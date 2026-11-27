// Run a configured command after one job status transition.
import { spawn } from "node:child_process";
import type { JobConfig } from "./protocol.ts";
import type { JobStatus } from "./state-files.ts";

type StateCommandOptions = {
  readonly jobId: string;
  readonly jobDir: string;
  readonly config: JobConfig | undefined;
  readonly previous: JobStatus | undefined;
  readonly status: JobStatus;
  readonly reason: string;
};

export async function runStateCommand(options: StateCommandOptions): Promise<void> {
  const command = options.config?.stateCommands?.[options.status];
  if (command === undefined) return;
  if (!Array.isArray(command) || command.length === 0 || command.some((value) => typeof value !== "string")) {
    process.stderr.write(`[state ${options.jobId}] ${options.status} command must be a string array\n`);
    return;
  }
  if (command[0] === "") {
    process.stderr.write(`[state ${options.jobId}] ${options.status} command has no executable\n`);
    return;
  }
  const executable = command[0];
  const args = [
    ...command.slice(1),
    "--job",
    options.jobId,
    "--state",
    options.status,
    "--previous-state",
    options.previous ?? "",
    "--reason",
    options.reason,
    "--job-dir",
    options.jobDir,
  ];
  await new Promise<void>((resolve) => {
    const child = spawn(executable, args, {
      cwd: options.jobDir,
      env: {
        ...process.env,
        REACTIVEFUSE_JOB: options.jobId,
        REACTIVEFUSE_STATE: options.status,
        REACTIVEFUSE_PREVIOUS_STATE: options.previous ?? "",
        REACTIVEFUSE_REASON: options.reason,
        REACTIVEFUSE_JOB_DIR: options.jobDir,
      },
      stdio: "inherit",
    });
    child.once("error", (error) => {
      process.stderr.write(`[state ${options.jobId}] ${options.status} command: ${error.message}\n`);
      resolve();
    });
    child.once("exit", (code, signal) => {
      if (code !== 0) {
        process.stderr.write(
          `[state ${options.jobId}] ${options.status} command exited (${code ?? signal ?? "unknown"})\n`,
        );
      }
      resolve();
    });
  });
}
