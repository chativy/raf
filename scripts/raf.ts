// Public RAF mount controller CLI.
import { execFile, spawn } from "node:child_process";
import { access, mkdir, open, readFile, realpath, unlink } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { parseArgs } from "node:util";
import { cleanupMountpoint, prepareMountpoint } from "./mount-lifecycle.ts";
import { macFuseMountpoints, stateRootForMount } from "./raf-mounts.ts";
import { runAgentChat } from "./agent-tui.ts";
import {
  daemonMetadataPath,
  mountInstanceName,
  prepareMountInstanceState,
  readDaemonMetadata,
  writeDaemonMetadata,
} from "./mount-instance.ts";

if (process.geteuid?.() === 0) {
  reportError(new Error("Do not run RAF with sudo"));
  process.exit(1);
}

const { values, positionals } = parseCLI();
const command = positionals[0];
const repositoryRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const acceptsMountpoint = command === "mount" || command === "unmount";
const allowedPositionals = acceptsMountpoint ? 2 : 1;
if (positionals.length > allowedPositionals) {
  reportError(new Error(`unexpected arguments: ${positionals.slice(allowedPositionals).join(" ")}`));
  process.exit(1);
}
const positionalMountRoot = acceptsMountpoint ? positionals[1] : undefined;
if (positionalMountRoot !== undefined && values["mount-root"] !== undefined) {
  reportError(new Error("specify the mountpoint either positionally or with --mount-root, not both"));
  process.exit(1);
}
const mountRoot = resolve(positionalMountRoot ?? values["mount-root"] ?? "./mount");

try {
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
    case "tui":
      await runAgentChat(resolve(values["agent-dir"]), values.print);
      break;
    case "help":
    case undefined:
      printHelp();
      break;
    default:
      throw new Error(`unknown command ${JSON.stringify(command)}`);
  }
} catch (error) {
  reportError(error);
  process.exitCode = 1;
}

async function mount(): Promise<void> {
  const preparedMount = await prepareMountpoint(mountRoot);
  const stateBase = join(dirname(preparedMount), ".rafstate");
  await mkdir(stateBase, { recursive: true });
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
      RAF_DELETE_NODE: await helperNodePath(),
      RAF_DELETE_SCRIPT: join(repositoryRoot, "src", "delete-agent.ts"),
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

async function helperNodePath(): Promise<string> {
  const configured = process.env.RAF_NODE;
  if (configured !== undefined && configured !== "") return resolve(configured);
  for (const candidate of ["/opt/homebrew/bin/node", "/usr/local/bin/node"]) {
    try {
      await access(candidate);
      return candidate;
    } catch {
      // Try the next stable Node location.
    }
  }
  return process.execPath;
}

async function unmount(): Promise<void> {
  const canonical = await canonicalPath(mountRoot);
  const stateRoot = stateRootForMount(canonical);
  const metadata = await readDaemonMetadata(stateRoot);
  if (metadata === undefined) {
    const mountMetadata = await readMountMetadata(stateRoot);
    const knownMountRoot = mountMetadata?.mountRoot;
    if (knownMountRoot === undefined) throw new Error(`unknown RAF instance for ${mountRoot}`);
    await cleanupMountpoint(knownMountRoot);
    await stopBridgeFromLock(join(stateRoot, ".raf", "bridge.lock"));
    await unlink(join(stateRoot, ".raf", "bridge.lock")).catch(() => {});
    await unlink(daemonMetadataPath(stateRoot)).catch(() => {});
    process.stdout.write(`unmounted ${knownMountRoot}\n`);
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
  const mountOutput = (await promisify(execFile)("/sbin/mount")).stdout;
  const rows: string[] = ["NAME\tSTATUS\tMOUNT\tDAEMON\tBRIDGE"];
  const mounts: Array<{ readonly stateRoot: string; readonly mountRoot: string }> = [];
  for (const mountRoot of macFuseMountpoints(mountOutput)) {
    const stateRoot = stateRootForMount(mountRoot);
    const metadata = await readMountMetadata(stateRoot);
    if (metadata !== undefined && metadata.mountRoot === mountRoot) {
      mounts.push({ stateRoot, mountRoot });
    }
  }
  for (const entry of mounts.sort((left, right) => left.mountRoot.localeCompare(right.mountRoot))) {
    const stateRoot = entry.stateRoot;
    const daemon = await readDaemonMetadata(stateRoot);
    const daemonState = daemon !== undefined && processExists(daemon.pid) ? `alive:${daemon.pid}` : "stopped";
    const bridgePID = await readPID(join(stateRoot, ".raf", "bridge.lock"));
    const bridgeState = bridgePID !== undefined && processExists(bridgePID) ? `alive:${bridgePID}` : "stopped";
    rows.push(`${mountInstanceName(entry.mountRoot)}\tmounted\t${entry.mountRoot}\t${daemonState}\t${bridgeState}`);
  }
  process.stdout.write(`${rows.join("\n")}\n`);
}

function printHelp(): void {
  process.stdout.write(
    "Usage:\n" +
      "  raf mount [mountpoint]\n" +
      "  raf unmount [mountpoint]\n" +
      "  raf list\n" +
      "  raf tui [--agent-dir <dir>]\n\n" +
      "Options:\n" +
      "  --mount-root <dir>  Mountpoint alternative to the positional form\n" +
      "  --agent-dir <dir>   Agent directory for tui (default .)\n" +
      "  --print             Print tui status once and exit\n" +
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

function parseCLI() {
  try {
    return parseArgs({
      allowPositionals: true,
      options: {
        "mount-root": { type: "string" },
        "agent-dir": { type: "string", default: "." },
        print: { type: "boolean", default: false },
        exec: { type: "string" },
        "poll-ms": { type: "string", default: "200" },
      },
    });
  } catch (error) {
    reportError(error);
    process.exit(1);
  }
}

function reportError(error: unknown): void {
  if (process.env.RAF_DEBUG === "1" && error instanceof Error) {
    process.stderr.write(`${error.stack ?? error.message}\n`);
    return;
  }
  process.stderr.write(`raf: ${errorText(error)}\n`);
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
