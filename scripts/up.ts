// Build the mount controller, launch it, and provide shutdown fallback cleanup.
import { execFile, spawn, type ChildProcess } from "node:child_process";
import { mkdir, readFile, realpath, unlink } from "node:fs/promises";
import { join, resolve } from "node:path";
import { promisify } from "node:util";
import { parseArgs } from "node:util";
import { cleanupMountpoint, prepareMountpoint } from "./mount-lifecycle.ts";
import { prepareMountInstanceState } from "./mount-instance.ts";

if (process.geteuid?.() === 0) {
  throw new Error(
    "Do not run RAF with sudo. Install the worker helper once with `sudo npm run install-helper`, then run `npm run up` as your normal user.",
  );
}

const { values } = parseArgs({
  options: {
    "state-base": { type: "string", default: "./.rafstate" },
    "mount-root": { type: "string", default: "./mount" },
    exec: { type: "string" },
    "poll-ms": { type: "string", default: "200" },
  },
});
const stateBase = resolve(values["state-base"]);
await mkdir(stateBase, { recursive: true });
const mountRoot = await prepareMountpoint(resolve(values["mount-root"]));
const stateRoot = await prepareMountInstanceState(await realpath(stateBase), mountRoot);
const rafdPath = join(stateRoot, ".raf", "rafd");
const bridgeLock = join(stateRoot, ".raf", "bridge.lock");
const run = promisify(execFile);
await run("go", ["build", "-o", rafdPath, "./cmd/rafd"], {
  cwd: process.cwd(),
});

const mount = spawn(rafdPath, ["mount", stateRoot, mountRoot], {
  cwd: process.cwd(),
  stdio: "inherit",
  env: {
    ...process.env,
    RAF_BRIDGE_NODE: process.execPath,
    RAF_BRIDGE_SCRIPT: resolve("src/main.ts"),
    RAF_BRIDGE_POLL_MS: values["poll-ms"],
    ...(values.exec === undefined ? {} : { RAF_BRIDGE_EXEC: resolve(values.exec) }),
  },
});

let signalCount = 0;
for (const signal of ["SIGINT", "SIGTERM"] as const) {
  process.on(signal, () => {
    signalCount += 1;
    if (mount.exitCode !== null || mount.signalCode !== null) return;
    mount.kill(signalCount > 1 ? "SIGKILL" : signal);
  });
}

const exited = exitOf(mount);
try {
  await waitForMount(mount, mountRoot);
  const code = await exited;
  process.exitCode = code ?? 0;
} catch (error) {
  process.stderr.write(`[up] ${errorText(error)}\n`);
  await stopChild(mount, 8_000);
  process.exitCode = 1;
} finally {
  await stopBridgeFromLock(bridgeLock);
  try {
    await cleanupMountpoint(mountRoot);
  } finally {
    await unlink(bridgeLock).catch(() => {});
  }
}

async function stopChild(child: ChildProcess, timeoutMs: number): Promise<void> {
  if (child.exitCode !== null || child.signalCode !== null) return;
  const exited = exitOf(child);
  child.kill("SIGTERM");
  await Promise.race([
    exited,
    new Promise<void>((resolveTimeout) => setTimeout(resolveTimeout, timeoutMs)),
  ]);
  if (child.exitCode === null && child.signalCode === null) {
    child.kill("SIGKILL");
    await exited;
  }
}

async function stopBridgeFromLock(lockPath: string): Promise<void> {
  let pid: number;
  try {
    pid = Number((await readFile(lockPath, "utf8")).trim());
  } catch {
    return;
  }
  if (!Number.isSafeInteger(pid) || pid <= 0 || !processExists(pid)) return;
  process.kill(pid, "SIGTERM");
  const deadline = Date.now() + 5_000;
  while (Date.now() < deadline) {
    if (!processExists(pid)) return;
    await new Promise((resolveWait) => setTimeout(resolveWait, 50));
  }
  if (processExists(pid)) process.kill(pid, "SIGKILL");
}

function processExists(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

function exitOf(child: ChildProcess): Promise<number | null> {
  if (child.exitCode !== null || child.signalCode !== null) {
    return Promise.resolve(child.exitCode);
  }
  return new Promise((resolveExit) => child.once("exit", (code) => resolveExit(code)));
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

async function waitForMount(child: ChildProcess, mountRoot: string): Promise<void> {
  const mountCommand = promisify(execFile);
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      throw new Error(`FUSE mount exited with code ${child.exitCode ?? child.signalCode}`);
    }
    const { stdout } = await mountCommand("/sbin/mount");
    if (stdout.includes(` on ${mountRoot} (`)) return;
    await new Promise((resolveWait) => setTimeout(resolveWait, 100));
  }
  throw new Error(`Timed out waiting for FUSE mount at ${mountRoot}`);
}
