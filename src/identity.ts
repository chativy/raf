// Identity lookup shares the allocator state owned by the Go daemon.
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import type { JobIdentity } from "./protocol.ts";

type IdentityState = { readonly records: readonly JobIdentity[] };

export async function readIdentity(stateRoot: string, jobId: string): Promise<JobIdentity> {
  let encoded: string;
  try {
    encoded = await readFile(join(stateRoot, ".reactivefuse", "identities.json"), "utf8");
  } catch (error) {
    if (error instanceof Error && "code" in error && error.code === "ENOENT") {
      throw new Error(
        `State root ${stateRoot} is not initialized. Start reactivefused mount and create the job before using the bridge.`,
      );
    }
    throw error;
  }
  const value = JSON.parse(encoded) as IdentityState;
  const record = value.records.find((candidate) => candidate.path === jobId);
  if (record === undefined) throw new Error(`No identity for job ${jobId}`);
  return record;
}
