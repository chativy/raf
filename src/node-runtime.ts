// The privileged helper installation pins the Node runtime selected during helper setup.
import { stat } from "node:fs/promises";

export const HELPER_NODE_PATH = "/usr/local/libexec/raf-node";
export const HELPER_NODE_BINARY_PATH = "/usr/local/libexec/raf-node-bin";

export function helperNodePath(): string {
  return HELPER_NODE_PATH;
}

export async function helperNodeAvailable(): Promise<boolean> {
  try {
    const wrapper = await stat(HELPER_NODE_PATH);
    const binary = await stat(HELPER_NODE_BINARY_PATH);
    return wrapper.uid === 0 &&
      binary.uid === 0 &&
      (wrapper.mode & 0o111) !== 0 &&
      (binary.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}
