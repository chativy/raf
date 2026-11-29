// Mount instances derive isolated state roots from their canonical mount paths.
import { mkdir, readFile, readdir, realpath, rename, writeFile } from "node:fs/promises";
import { basename, dirname, join } from "node:path";

type MountMetadata = {
  readonly instance: string;
  readonly mountRoot: string;
};

export type DaemonMetadata = {
  readonly instance: string;
  readonly mountRoot: string;
  readonly stateRoot: string;
  readonly pid: number;
  readonly logPath: string;
  readonly startedAt: string;
};

const reservedNames = new Set([".raf", "agents", "templates", "mounts", "instances"]);

export async function prepareMountInstanceState(
  stateBase: string,
  mountRoot: string,
): Promise<string> {
  const instance = mountInstanceName(mountRoot);
  await mkdir(stateBase, { recursive: true });
  const base = await realpath(stateBase);
  const stateRoot = join(base, instance);
  const metadataPath = join(stateRoot, ".raf", "mount.json");
  const existing = await readMetadata(metadataPath);
  if (existing !== undefined) {
    if (existing.instance !== instance || existing.mountRoot !== mountRoot) {
      throw new Error(
        `State instance ${instance} belongs to ${existing.mountRoot}, not ${mountRoot}`,
      );
    }
    return stateRoot;
  }
  await mkdir(stateRoot, { recursive: true });
  const entries = await readdir(stateRoot);
  if (entries.length !== 0) {
    throw new Error(`State directory ${stateRoot} already exists without mount metadata`);
  }
  await mkdir(dirname(metadataPath), { recursive: true });
  const temporary = `${metadataPath}.${process.pid}.tmp`;
  await writeFile(
    temporary,
    `${JSON.stringify({ instance, mountRoot }, null, 2)}\n`,
    { mode: 0o600 },
  );
  await rename(temporary, metadataPath);
  return stateRoot;
}

export function mountInstanceName(mountRoot: string): string {
  const name = basename(mountRoot);
  if (
    name === "" ||
    name === "." ||
    name === ".." ||
    name.startsWith(".") ||
    reservedNames.has(name)
  ) {
    throw new Error(`Mount root basename ${JSON.stringify(name)} cannot be used as a state instance`);
  }
  return name;
}

export function daemonMetadataPath(stateRoot: string): string {
  return join(stateRoot, ".raf", "daemon.json");
}

export async function writeDaemonMetadata(
  stateRoot: string,
  value: DaemonMetadata,
): Promise<void> {
  const path = daemonMetadataPath(stateRoot);
  await mkdir(dirname(path), { recursive: true });
  const temporary = `${path}.${process.pid}.tmp`;
  await writeFile(temporary, `${JSON.stringify(value, null, 2)}\n`, { mode: 0o600 });
  await rename(temporary, path);
}

export async function readDaemonMetadata(stateRoot: string): Promise<DaemonMetadata | undefined> {
  let data: string;
  try {
    data = await readFile(daemonMetadataPath(stateRoot), "utf8");
  } catch (error) {
    if (isMissing(error)) return undefined;
    throw error;
  }
  const value = JSON.parse(data) as Partial<DaemonMetadata>;
  if (
    typeof value.instance !== "string" ||
    typeof value.mountRoot !== "string" ||
    typeof value.stateRoot !== "string" ||
    typeof value.pid !== "number" ||
    typeof value.logPath !== "string" ||
    typeof value.startedAt !== "string"
  ) {
    throw new Error(`Invalid daemon metadata in ${daemonMetadataPath(stateRoot)}`);
  }
  return {
    instance: value.instance,
    mountRoot: value.mountRoot,
    stateRoot: value.stateRoot,
    pid: value.pid,
    logPath: value.logPath,
    startedAt: value.startedAt,
  };
}

async function readMetadata(path: string): Promise<MountMetadata | undefined> {
  let data: string;
  try {
    data = await readFile(path, "utf8");
  } catch (error) {
    if (isMissing(error)) return undefined;
    throw error;
  }
  const value = JSON.parse(data) as Partial<MountMetadata>;
  if (typeof value.instance !== "string" || typeof value.mountRoot !== "string") {
    throw new Error(`Invalid mount metadata in ${path}`);
  }
  return { instance: value.instance, mountRoot: value.mountRoot };
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}
