// Detect, clean, and prepare a macFUSE mountpoint for one supervisor run.
import { execFile } from "node:child_process";
import { mkdir, realpath, stat } from "node:fs/promises";
import { basename, dirname, join } from "node:path";
import { promisify } from "node:util";

type CommandResult = {
  readonly stdout: string;
  readonly stderr: string;
};

export type MountLifecycleDependencies = {
  readonly run: (command: string, args: readonly string[]) => Promise<CommandResult>;
  readonly pathStat: (path: string) => Promise<unknown>;
  readonly pathRealpath: (path: string) => Promise<string>;
  readonly makeDirectory: (path: string) => Promise<void>;
};

const execFileCommand = promisify(execFile);

const defaultDependencies: MountLifecycleDependencies = {
  run: async (command, args) => {
    const result = await execFileCommand(command, [...args]);
    return { stdout: result.stdout, stderr: result.stderr };
  },
  pathStat: stat,
  pathRealpath: realpath,
  makeDirectory: async (path) => {
    await mkdir(path, { recursive: true });
  },
};

export async function prepareMountpoint(
  requestedPath: string,
  dependencies: MountLifecycleDependencies = defaultDependencies,
): Promise<string> {
  const path = await canonicalMountpoint(requestedPath, dependencies);
  if (await isMounted(path, dependencies)) {
    if (await canStat(path, dependencies)) {
      throw new Error(`Refusing to start: ${path} is already mounted and active`);
    }
    await forceUnmount(path, dependencies);
  }
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      await dependencies.makeDirectory(path);
      return dependencies.pathRealpath(path);
    } catch (error) {
      if (attempt !== 0 || !isStaleMountError(error)) throw error;
      await forceUnmount(path, dependencies);
    }
  }
  throw new Error(`Unable to prepare mountpoint ${path}`);
}

export async function cleanupMountpoint(
  requestedPath: string,
  dependencies: MountLifecycleDependencies = defaultDependencies,
): Promise<void> {
  const path = await canonicalMountpoint(requestedPath, dependencies);
  if (await isMounted(path, dependencies)) {
    await forceUnmount(path, dependencies);
    if (await isMounted(path, dependencies)) {
      throw new Error(`Mountpoint ${path} is still mounted after force unmount`);
    }
  }
}

async function canonicalMountpoint(
  path: string,
  dependencies: MountLifecycleDependencies,
): Promise<string> {
  try {
    return await dependencies.pathRealpath(path);
  } catch {
    const parent = await dependencies.pathRealpath(dirname(path));
    return join(parent, basename(path));
  }
}

async function isMounted(path: string, dependencies: MountLifecycleDependencies): Promise<boolean> {
  const { stdout } = await dependencies.run("/sbin/mount", []);
  return stdout.split("\n").some((line) => line.includes(` on ${path} (`));
}

async function canStat(path: string, dependencies: MountLifecycleDependencies): Promise<boolean> {
  try {
    await dependencies.pathStat(path);
    return true;
  } catch {
    return false;
  }
}

async function forceUnmount(path: string, dependencies: MountLifecycleDependencies): Promise<void> {
  try {
    await dependencies.run("/usr/sbin/diskutil", ["unmount", "force", path]);
    return;
  } catch (diskutilError) {
    try {
      await dependencies.run("/sbin/umount", ["-f", path]);
      return;
    } catch (umountError) {
      const messages = `${errorMessage(diskutilError)} ${errorMessage(umountError)}`;
      if (messages.includes("not mounted")) return;
      throw new Error(`Unable to force-unmount ${path}: ${messages}`);
    }
  }
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function isStaleMountError(error: unknown): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    "code" in error &&
    (error.code === "ENXIO" || error.code === "EIO")
  );
}
