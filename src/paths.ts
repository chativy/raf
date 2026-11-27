// Canonical paths shared by bridge, workers, and mounted job views.
import { join } from "node:path";

export function storageRelative(jobId: string): string {
  const parts = jobId.split("/");
  return parts.flatMap((part, index) => (index === 0 ? [part] : ["jobs", part])).join("/");
}

export function mountedJobDir(mountRoot: string, jobId: string): string {
  return join(mountRoot, "jobs", storageRelative(jobId));
}

export function backingJobDir(stateRoot: string, jobId: string): string {
  return join(stateRoot, "jobs", storageRelative(jobId));
}

export function sessionDir(stateRoot: string, jobId: string): string {
  return join(stateRoot, ".reactivefuse", "sessions", storageRelative(jobId));
}
