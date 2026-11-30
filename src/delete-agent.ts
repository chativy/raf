// Clear one agent workspace and its durable session under the agent execution identity.
import { readdir, rm } from "node:fs/promises";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { parseArgs } from "node:util";
import { backingAgentDir, sessionDir } from "./paths.ts";
import { killAgentProcesses } from "./process-control.ts";

export async function clearAgentFiles(stateRoot: string, agentId: string): Promise<void> {
  const uid = process.getuid?.();
  if (uid !== undefined && uid >= 45_000 && uid <= 45_999) await killAgentProcesses();
  try {
    await clearDirectory(sessionDir(stateRoot, agentId));
  } catch (error) {
    if (!isPermissionDenied(error)) throw error;
  }
  try {
    await clearDirectory(backingAgentDir(stateRoot, agentId));
  } catch (error) {
    if (!isPermissionDenied(error)) throw error;
  }
}

async function clearDirectory(path: string): Promise<void> {
  let names: string[];
  try {
    names = await readdir(path);
  } catch (error) {
    if (isMissing(error)) return;
    throw error;
  }
  await Promise.all(names.map((name) => rm(join(path, name), { recursive: true, force: true })));
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const { values } = parseArgs({
    options: {
      "state-root": { type: "string" },
      "mount-root": { type: "string" },
      agent: { type: "string" },
      uid: { type: "string" },
      gid: { type: "string" },
      "creator-uid": { type: "string" },
      "creator-agent": { type: "string" },
    },
  });
  if (values["state-root"] === undefined || values.agent === undefined) {
    throw new Error("--state-root and --agent are required");
  }
  await clearAgentFiles(resolve(values["state-root"]), values.agent);
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}

function isPermissionDenied(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "EACCES";
}
