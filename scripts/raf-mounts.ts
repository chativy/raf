// Discover RAF mounts by checking for the sibling .rafstate directory.
import { basename, dirname, join } from "node:path";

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

export function stateRootForMount(mountRoot: string): string {
  return join(dirname(mountRoot), ".rafstate", basename(mountRoot));
}
