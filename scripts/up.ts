// Start the FUSE daemon and Durable bridge as one supervised development command.
import { execFile, spawn, type ChildProcess } from "node:child_process";
import { mkdir, realpath, unlink } from "node:fs/promises";
import { join } from "node:path";
import { resolve } from "node:path";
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

const mount = spawn(
  "go",
  ["run", "./cmd/rafd", "mount", stateRoot, mountRoot],
  {
    cwd: process.cwd(),
    stdio: "inherit",
    detached: process.platform !== "win32",
  },
);
let bridge: ChildProcess | undefined;
let stopping = false;
let shutdownPromise: Promise<void> | undefined;
const mountExit = exitOf(mount);

process.once("SIGINT", () => void shutdown("SIGINT"));
process.once("SIGTERM", () => void shutdown("SIGTERM"));
mount.once("exit", (code) => {
  if (!stopping) void shutdown("SIGTERM", code ?? 1);
});

try {
  await waitForMount(mount, mountRoot);
} catch (error) {
  await shutdown("SIGTERM", 1);
  throw error;
}
if (stopping) {
  await shutdownPromise;
  process.exit();
}
bridge = spawn(
  process.execPath,
  [
    "--experimental-strip-types",
    resolve("src/main.ts"),
    "--state-root",
    stateRoot,
    "--mount-root",
    mountRoot,
    "--poll-ms",
    values["poll-ms"],
    ...(values.exec === undefined ? [] : ["--exec", resolve(values.exec)]),
  ],
  { cwd: process.cwd(), stdio: "inherit" },
);
const bridgeExit = exitOf(bridge);
bridge.once("exit", (code) => {
  if (!stopping) void shutdown("SIGTERM", code ?? 1);
});

const first = await Promise.race([mountExit, bridgeExit]);
if (!stopping) {
  await shutdown("SIGTERM", typeof first === "number" ? first : 1);
} else {
  await shutdownPromise;
}

function shutdown(signal: NodeJS.Signals, exitCode = 0): Promise<void> {
  if (shutdownPromise !== undefined) return shutdownPromise;
  stopping = true;
  shutdownPromise = performShutdown(signal, exitCode);
  return shutdownPromise;
}

async function performShutdown(signal: NodeJS.Signals, exitCode: number): Promise<void> {
  try {
    await stopChild(bridge, signal, 5_000);
    await stopChild(mount, signal, 8_000, true);
    await cleanupMountpoint(mountRoot);
    await unlink(join(stateRoot, ".raf", "bridge.lock")).catch(() => {});
  } finally {
    process.exitCode = exitCode;
  }
}

async function stopChild(
  child: ChildProcess | undefined,
  signal: NodeJS.Signals,
  timeoutMs: number,
  group = false,
): Promise<void> {
  if (child === undefined || child.exitCode !== null) return;
  const exited = exitOf(child);
  signalChild(child, signal, group);
  await Promise.race([
    exited,
    new Promise<void>((resolveTimeout) => setTimeout(resolveTimeout, timeoutMs)),
  ]);
  if (child.exitCode === null) {
    signalChild(child, "SIGKILL", group);
    await exited;
  }
}

function signalChild(child: ChildProcess, signal: NodeJS.Signals, group: boolean): void {
  if (group && child.pid !== undefined) {
    try {
      process.kill(-child.pid, signal);
      return;
    } catch {
      // Fall back to the direct child when its process group has already gone.
    }
  }
  child.kill(signal);
}

function exitOf(child: ChildProcess): Promise<number | null> {
  return new Promise((resolveExit) => child.once("exit", (code) => resolveExit(code)));
}

async function waitForMount(child: ChildProcess, mountRoot: string): Promise<void> {
  const mountCommand = promisify(execFile);
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`FUSE mount exited with code ${child.exitCode}`);
    const { stdout } = await mountCommand("/sbin/mount");
    if (stdout.includes(` on ${mountRoot} (`)) return;
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
  throw new Error(`Timed out waiting for FUSE mount at ${mountRoot}`);
}
