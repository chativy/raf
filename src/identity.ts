// Identity lookup shares the allocator state owned by the Go daemon.
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import type { AgentIdentity } from "./protocol.ts";

type PersistedAgentIdentity = AgentIdentity & { readonly creatorJob?: string };
type PersistedIdentityState = { readonly records: readonly PersistedAgentIdentity[] };

export async function readIdentity(stateRoot: string, agentId: string): Promise<AgentIdentity> {
  let encoded: string;
  try {
    encoded = await readFile(join(stateRoot, ".reactivefuse", "identities.json"), "utf8");
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      throw new Error(
        `State root ${stateRoot} is not initialized. Start reactivefused mount and create the agent before using the bridge.`,
      );
    }
    throw error;
  }
  const value = JSON.parse(encoded) as PersistedIdentityState;
  const records: AgentIdentity[] = value.records.map((record) => ({
    ...record,
    ...(record.creatorAgent === undefined && record.creatorJob !== undefined
      ? { creatorAgent: record.creatorJob }
      : {}),
  }));
  const record = records.find((candidate) => candidate.path === agentId);
  if (record === undefined) throw new Error(`No identity for agent ${agentId}`);
  return record;
}
