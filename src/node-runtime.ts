// The privileged helper installation pins the Node runtime selected during helper setup.
import { stat } from "node:fs/promises";

export const HELPER_NODE_PATH = "/usr/local/libexec/raf-node";

export function helperNodePath(): string {
  return HELPER_NODE_PATH;
}

export async function helperNodeAvailable(): Promise<boolean> {
  try {
    const info = await stat(HELPER_NODE_PATH);
    return info.uid === 0 && (info.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}
