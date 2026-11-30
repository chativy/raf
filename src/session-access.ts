// Grant the central bridge process read/write access to one agent-owned session directory.
import { access, constants } from "node:fs";
import { userInfo } from "node:os";
import { fileURLToPath } from "node:url";
import { runAgentHelper } from "./helper-runner.ts";
import { mountedAgentDir, sessionDir } from "./paths.ts";

export type SessionAccessOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly agentId: string;
  readonly execPath?: string;
  readonly nodePath?: string;
};

export async function ensureSessionAccess(options: SessionAccessOptions): Promise<void> {
  const directory = sessionDir(options.stateRoot, options.agentId);
  if (await canAccess(directory)) return;
  if (options.execPath === undefined || options.nodePath === undefined) {
    throw new Error(`session directory is not accessible: ${directory}`);
  }
  const extension = import.meta.url.endsWith(".ts") ? ".ts" : ".js";
  await runAgentHelper(
    {
      stateRoot: options.stateRoot,
      mountRoot: options.mountRoot,
      agentId: options.agentId,
      execPath: options.execPath,
      nodePath: options.nodePath,
      workerPath: fileURLToPath(new URL(`./session-acl${extension}`, import.meta.url)),
      cwd: mountedAgentDir(options.mountRoot, options.agentId),
    },
    { directory, userName: userInfo().username },
    undefined,
  );
  if (!(await canAccess(directory))) {
    throw new Error(`session access grant failed: ${directory}`);
  }
}

function canAccess(path: string): Promise<boolean> {
  return new Promise((resolve) => {
    access(path, constants.R_OK | constants.W_OK | constants.X_OK, (error) => resolve(error === null));
  });
}
