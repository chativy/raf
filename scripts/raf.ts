// Public RAF mount controller CLI.
import { execFile, spawn } from "node:child_process";
import { mkdir, open, readFile, readdir, realpath, unlink } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { parseArgs } from "node:util";
import { cleanupMountpoint, prepareMountpoint } from "./mount-lifecycle.ts";
import {
  daemonMetadataPath,
  mountInstanceName,
  prepareMountInstanceState,
  readDaemonMetadata,
  writeDaemonMetadata,
} from "./mount-instance.ts";

if (process.geteuid?.() === 0) {
  throw new Error("Do not run RAF with sudo");
}

const { values, positionals } = parseArgs({
  allowPositionals: true,
  options: {
    "state-base": { type: "string", default: "./.rafstate" },
    "mount-root": { type: "string", default: "./mount" },
    exec: { type: "string" },
    "poll-ms": { type: "string", default: "200" },
  },
});
const command = positionals[0];
const repositoryRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const stateBase = resolve(values["state-base"]);
const mountRoot = resolve(values["mount-root"]);

switch (command) {
  case "mount":
    await mount();
    break;
  case "unmount":
    await unmount();
    break;
  case "list":
    await list();
    break;
  case "help":
  case undefined:
    printHelp();
    break;
  default:
    throw new Error(`unknown command ${JSON.stringify(command)}`);
}

async function mount(): Promise<void> {
  await mkdir(stateBase, { recursive: true });
  const preparedMount = await prepareMountpoint(mountRoot);
  const stateRoot = await prepareMountInstanceState(await realpath(stateBase), preparedMount);
  const rafdPath = join(stateRoot, ".raf", "rafd");
  const logPath = join(stateRoot, ".raf", "daemon.log");
  const bridgeLock = join(stateRoot, ".raf", "bridge.lock");
  const run = promisify(execFile);
  await run("go", ["build", "-o", rafdPath, "./cmd/rafd"], { cwd: repositoryRoot });

  const log = await open(logPath, "a", 0o600);
  const daemon = spawn(rafdPath, ["mount", stateRoot, preparedMount], {
    cwd: repositoryRoot,
    detached: true,
    stdio: ["ignore", log.fd, log.fd],
    env: {
      ...process.env,
      RAF_BRIDGE_NODE: process.execPath,
      RAF_BRIDGE_SCRIPT: join(repositoryRoot, "src", "main.ts"),
      RAF_BRIDGE_POLL_MS: values["poll-ms"],
      ...(values.exec === undefined ? {} : { RAF_BRIDGE_EXEC: resolve(values.exec) }),
    },
  });
  daemon.unref();
  await log.close();
  const pid = daemon.pid;
  if (pid === undefined) throw new Error("mount daemon did not provide a pid");
  await writeDaemonMetadata(stateRoot, {
    instance: mountInstanceName(preparedMount),
    mountRoot: preparedMount,
    stateRoot,
    pid,
    logPath,
    startedAt: new Date().toISOString(),
  });

  try {
    await waitForMount(pid, preparedMount, 15_000);
    await waitForBridge(bridgeLock, 15_000);
  } catch (error) {
    await signalProcessGroup(pid, "SIGTERM");
    await waitForProcessExit(pid, 5_000);
    await cleanupMountpoint(preparedMount);
    await unlink(daemonMetadataPath(stateRoot)).catch(() => {});
    throw error;
  }
  process.stdout.write(`mounted ${preparedMount}\nstate ${stateRoot}\nlog ${logPath}\n`);
}

async function unmount(): Promise<void> {
  const base = await realpath(stateBase).catch(() => undefined);
  if (base === undefined) throw new Error(`state base does not exist: ${stateBase}`);
  const instance = mountInstanceName(await canonicalPath(mountRoot));
  const stateRoot = join(base, instance);
  const metadata = await readDaemonMetadata(stateRoot);
  if (metadata === undefined) {
    const mountMetadata = await readMountMetadata(stateRoot);
    if (mountMetadata === undefined) throw new Error(`unknown RAF instance for ${mountRoot}`);
    await cleanupMountpoint(mountMetadata.mountRoot);
    await stopBridgeFromLock(join(stateRoot, ".raf", "bridge.lock"));
    await unlink(join(stateRoot, ".raf", "bridge.lock")).catch(() => {});
    await unlink(daemonMetadataPath(stateRoot)).catch(() => {});
    process.stdout.write(`unmounted ${mountMetadata.mountRoot}\n`);
    return;
  }

  await signalProcessGroup(metadata.pid, "SIGTERM");
  if (!(await waitForProcessExit(metadata.pid, 8_000))) {
    await signalProcessGroup(metadata.pid, "SIGKILL");
    await waitForProcessExit(metadata.pid, 2_000);
  }
  await cleanupMountpoint(metadata.mountRoot);
  await stopBridgeFromLock(join(stateRoot, ".raf", "bridge.lock"));
  await unlink(join(stateRoot, ".raf", "bridge.lock")).catch(() => {});
  await unlink(daemonMetadataPath(stateRoot)).catch(() => {});
  process.stdout.write(`unmounted ${metadata.mountRoot}\n`);
}

async function list(): Promise<void> {
  const base = await realpath(stateBase).catch(() => undefined);
  if (base === undefined) {
    process.stdout.write("NAME\tMOUNT\tDAEMON\tBRIDGE\n");
    return;
  }
  const mountOutput = (await promisify(execFile)("/sbin/mount")).stdout;
  const rows: string[] = ["NAME\tSTATUS\tMOUNT\tDAEMON\tBRIDGE"];
  const entries = await readdir(base, { withFileTypes: true });
  for (const entry of entries) {
    if (!entry.isDirectory() || entry.name.startsWith(".")) continue;
    const stateRoot = join(base, entry.name);
    const mountMetadata = await readMountMetadata(stateRoot);
    if (mountMetadata === undefined) continue;
    const daemon = await readDaemonMetadata(stateRoot);
    const daemonState = daemon !== undefined && processExists(daemon.pid) ? `alive:${daemon.pid}` : "stopped";
    const bridgePID = await readPID(join(stateRoot, ".raf", "bridge.lock"));
    const bridgeState = bridgePID !== undefined && processExists(bridgePID) ? `alive:${bridgePID}` : "stopped";
    const mounted = mountOutput.split("\n").some((line) => line.includes(` on ${mountMetadata.mountRoot} (`));
    rows.push(
      `${entry.name}\t${mounted ? "mounted" : "unmounted"}\t${mountMetadata.mountRoot}\t${daemonState}\t${bridgeState}`,
    );
  }
  process.stdout.write(`${rows.join("\n")}\n`);
}

function printHelp(): void {
  process.stdout.write(
    "Usage: raf <mount|unmount|list> [options]\n\n" +
      "Options:\n" +
      "  --state-base <dir>  Parent state directory (default ./.rafstate)\n" +
      "  --mount-root <dir>  Mount root (default ./mount)\n" +
      "  --poll-ms <ms>      Bridge journal poll interval (default 200)\n" +
      "  --exec <path>       Worker helper executable\n",
  );
}

async function waitForMount(pid: number, mountRoot: string, timeoutMs: number): Promise<void> {
  const run = promisify(execFile);
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (!processExists(pid)) throw new Error(`mount daemon exited before mounting ${mountRoot}`);
    const { stdout } = await run("/sbin/mount");
    if (stdout.includes(` on ${mountRoot} (`)) return;
    await new Promise((resolveWait) => setTimeout(resolveWait, 100));
  }
  throw new Error(`timed out waiting for mount ${mountRoot}`);
}

async function waitForBridge(lockPath: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const pid = await readPID(lockPath);
    if (pid !== undefined && processExists(pid)) return;
    await new Promise((resolveWait) => setTimeout(resolveWait, 100));
  }
  throw new Error("timed out waiting for bridge");
}

async function stopBridgeFromLock(path: string): Promise<void> {
  const pid = await readPID(path);
  if (pid === undefined || !processExists(pid)) return;
  process.kill(pid, "SIGTERM");
  if (!(await waitForProcessExit(pid, 5_000))) {
    process.kill(pid, "SIGKILL");
    await waitForProcessExit(pid, 2_000);
  }
}

async function signalProcessGroup(pid: number, signal: NodeJS.Signals): Promise<void> {
  try {
    process.kill(-pid, signal);
  } catch {
    if (processExists(pid)) process.kill(pid, signal);
  }
}

async function waitForProcessExit(pid: number, timeoutMs: number): Promise<boolean> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (!processExists(pid)) return true;
    await new Promise((resolveWait) => setTimeout(resolveWait, 50));
  }
  return !processExists(pid);
}

function processExists(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

async function readPID(path: string): Promise<number | undefined> {
  try {
    const pid = Number((await readFile(path, "utf8")).trim());
    return Number.isSafeInteger(pid) && pid > 0 ? pid : undefined;
  } catch {
    return undefined;
  }
}

async function readMountMetadata(
  stateRoot: string,
): Promise<{ readonly instance: string; readonly mountRoot: string } | undefined> {
  try {
    const value = JSON.parse(
      await readFile(join(stateRoot, ".raf", "mount.json"), "utf8"),
    ) as { readonly instance?: unknown; readonly mountRoot?: unknown };
    return typeof value.instance === "string" && typeof value.mountRoot === "string"
      ? { instance: value.instance, mountRoot: value.mountRoot }
      : undefined;
  } catch {
    return undefined;
  }
}

async function canonicalPath(path: string): Promise<string> {
  return realpath(path).catch(() => path);
}
