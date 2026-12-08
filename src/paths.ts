// Canonical paths shared by the bridge, helper processes, and mounted agent views.
import { join } from "node:path";

export function storageRelative(agentId: string): string {
  const parts = agentId.split("/");
  return parts.flatMap((part, index) => (index === 0 ? [part] : ["agents", part])).join("/");
}

export function mountedAgentDir(mountRoot: string, agentId: string): string {
  return join(mountRoot, "agents", storageRelative(agentId));
}

export function backingAgentDir(stateRoot: string, agentId: string): string {
  return join(stateRoot, "agents", storageRelative(agentId));
}

export function inquiryDataPath(stateRoot: string, agentId: string): string {
  return join(backingAgentDir(stateRoot, agentId), "inquiries", "current.json");
}

export function sessionDir(stateRoot: string, agentId: string): string {
  return join(stateRoot, ".raf", "sessions", storageRelative(agentId));
}

export function contextSnapshotPath(stateRoot: string, agentId: string): string {
  return join(stateRoot, ".raf", "contexts", `${storageRelative(agentId)}.json`);
}

export function mountSystemPromptPath(stateRoot: string): string {
  return join(stateRoot, ".raf", "system.md");
}
