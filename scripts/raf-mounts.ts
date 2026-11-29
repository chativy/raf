// Discover RAF mounts by probing macFUSE mountpoints for the RAF marker.
import { readFile } from "node:fs/promises";
import { join } from "node:path";

export type RafMount = {
  readonly instance: string;
  readonly stateRoot: string;
  readonly mountRoot: string;
};

export function macFuseMountpoints(mountOutput: string): string[] {
  const mounts: string[] = [];
  for (const line of mountOutput.split("\n")) {
    const match = / on (.+) \(([^)]*)\)$/.exec(line);
    if (match === null || !match[2]?.split(",").map((value) => value.trim()).includes("macfuse")) {
      continue;
    }
    mounts.push(match[1]!);
  }
  return mounts;
}

export async function readRafMount(mountRoot: string): Promise<RafMount | undefined> {
  try {
    const value = JSON.parse(
      await readFile(join(mountRoot, ".raf"), "utf8"),
    ) as Partial<RafMount>;
    if (
      typeof value.instance !== "string" ||
      typeof value.stateRoot !== "string" ||
      typeof value.mountRoot !== "string"
    ) {
      return undefined;
    }
    return {
      instance: value.instance,
      stateRoot: value.stateRoot,
      mountRoot: value.mountRoot,
    };
  } catch {
    return undefined;
  }
}
