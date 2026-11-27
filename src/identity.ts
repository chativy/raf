// Identity lookup shares the allocator state owned by the Go daemon.
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import type { AgentIdentity } from "./protocol.ts";

type IdentityState = { readonly records: readonly AgentIdentity[] };

export async function readIdentity(stateRoot: string, agentId: string): Promise<AgentIdentity> {
  let encoded: string;
  try {
    encoded = await readFile(join(stateRoot, ".raf", "identities.json"), "utf8");
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      throw new Error(
        `State root ${stateRoot} is not initialized. Start rafd mount and create the agent before using the bridge.`,
      );
    }
    throw error;
  }
  const value = JSON.parse(encoded) as IdentityState;
  const record = value.records.find((candidate) => candidate.path === agentId);
  if (record === undefined) throw new Error(`No identity for agent ${agentId}`);
  return record;
}
