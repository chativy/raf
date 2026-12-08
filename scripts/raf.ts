#!/usr/bin/env node
// Public RAF mount controller CLI.
import { execFile, execFileSync, spawn } from "node:child_process";
import { access, chmod, copyFile, mkdir, open, readFile, realpath, stat, unlink } from "node:fs/promises";
import { connect } from "node:net";
import { basename, dirname, join, resolve } from "node:path";
import { createInterface } from "node:readline";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { parseArgs } from "node:util";
import { cleanupMountpoint, prepareMountpoint } from "./mount-lifecycle.ts";
import { macFuseMountpoints, stateRootForMount } from "./raf-mounts.ts";
import { runAgentChat } from "./agent-tui.ts";
import { terminalModeResetSequence } from "./terminal-input.ts";
import { HELPER_NODE_PATH, helperNodeAvailable, helperNodePath } from "../src/node-runtime.ts";
import {
  daemonMetadataPath,
  mountInstanceName,
  prepareMountInstanceState,
  readDaemonMetadata,
  writeDaemonMetadata,
} from "./mount-instance.ts";

type BridgeControlResponse = {
  readonly processes?: ReadonlyArray<{
    readonly agentId: string;
    readonly id: string;
    readonly status: string;
    readonly pids: readonly number[];
    readonly command: string;
  }>;
  readonly killed?: boolean;
};

const { values, positionals } = parseCLI();
const command = positionals[0];
if (process.geteuid?.() === 0 && command !== "install-helper") {
  reportError(new Error("Do not run RAF with sudo"));
  process.exit(1);
}
const moduleDirectory = dirname(fileURLToPath(import.meta.url));
const repositoryRoot = resolve(
  moduleDirectory,
  import.meta.url.endsWith(".js") && basename(dirname(moduleDirectory)) === "dist" ? "../.." : "..",
);
const allowedPositionals = command === "kill" ? 4 : command === "mount" || command === "unmount" || command === "ps" ? 2 : 1;
if (positionals.length > allowedPositionals) {
  reportError(new Error(`unexpected arguments: ${positionals.slice(allowedPositionals).join(" ")}`));
  process.exit(1);
}
const positionalMountRoot =
  command === "mount" || command === "unmount" || command === "ps"
    ? positionals[1]
    : command === "kill"
      ? positionals[3]
      : undefined;
if (positionalMountRoot !== undefined && values["mount-root"] !== undefined) {
  reportError(new Error("specify the mountpoint either positionally or with --mount-root, not both"));
  process.exit(1);
}
const detectedMountRoot = command === "ps" || command === "kill" ? await currentMountRoot() : undefined;
const defaultMountRoot =
  detectedMountRoot ?? "./mount";
const mountRoot = resolve(positionalMountRoot ?? values["mount-root"] ?? defaultMountRoot);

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
    case "reset-terminal":
      process.stdout.write(terminalModeResetSequence());
      process.stdout.write("terminal modes reset\n");
      break;
    case "ps":
      await ps(
        values.all,
        values.exited,
        positionalMountRoot === undefined && values["mount-root"] === undefined && detectedMountRoot === undefined,
      );
      break;
    case "kill":
      await kill(positionals[1], positionals[2]);
      break;
    case "tui":
      await runAgentChat(resolve(values["agent-dir"]), values.print);
      break;
    case "install-helper":
      await installHelper();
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
  await ensureExecutionHelper();
  const preparedMount = await prepareMountpoint(mountRoot);
  const stateBase = join(dirname(preparedMount), ".rafstate");
  await mkdir(stateBase, { recursive: true });
  const stateRoot = await prepareMountInstanceState(await realpath(stateBase), preparedMount);
  const rafdPath = join(stateRoot, ".raf", "rafd");
  const logPath = join(stateRoot, ".raf", "daemon.log");
  const bridgeLock = join(stateRoot, ".raf", "bridge.lock");
  const bridgeScript = await runtimePath("dist/src/main.js", "src/main.ts");
  const deleteScript = await runtimePath("dist/src/delete-agent.js", "src/delete-agent.ts");
  try {
    await copyFile(join(repositoryRoot, "native", "darwin", "rafd"), rafdPath);
    await chmod(rafdPath, 0o755);
  } catch {
    await promisify(execFile)("go", ["build", "-o", rafdPath, "./cmd/rafd"], {
      cwd: repositoryRoot,
    });
  }

  const bridgeNodePath =
    process.env.RAF_DISABLE_HELPER === "1" ? process.execPath : HELPER_NODE_PATH;
  const log = await open(logPath, "a", 0o600);
  const daemon = spawn(rafdPath, ["mount", stateRoot, preparedMount], {
    cwd: repositoryRoot,
    detached: true,
    stdio: ["ignore", log.fd, log.fd],
    env: {
      ...process.env,
      RAF_BRIDGE_NODE: bridgeNodePath,
      RAF_BRIDGE_SCRIPT: bridgeScript,
      RAF_BUNDLED_SKILLS: join(repositoryRoot, "skills"),
      RAF_DELETE_NODE: helperNodePath(),
      RAF_DELETE_SCRIPT: deleteScript,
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

async function runtimePath(compiled: string, source: string): Promise<string> {
  const compiledPath = join(repositoryRoot, compiled);
  try {
    await access(compiledPath);
    return compiledPath;
  } catch {
    return join(repositoryRoot, source);
  }
}

async function ensureExecutionHelper(): Promise<void> {
  if (process.env.RAF_DISABLE_HELPER === "1") return;
  if (
    (await validExecutionHelper("/usr/local/libexec/raf-exec")) &&
    (await helperNodeAvailable())
  ) {
    return;
  }
  const extension = import.meta.url.endsWith(".ts") ? ".ts" : ".js";
  process.stdout.write(
    [
      "RAF needs a one-time privileged helper to run agent tools under each agent's isolated UID.",
      "Without this helper, RAF cannot enforce per-agent process and filesystem permissions, so mount will not continue.",
      "Enter your macOS password when sudo prompts.",
      "",
    ].join("\n"),
  );
  try {
    execFileSync(
      "sudo",
      [
        process.execPath,
        ...(extension === ".ts" ? ["--experimental-strip-types"] : []),
        fileURLToPath(import.meta.url),
        "install-helper",
      ],
      { cwd: repositoryRoot, stdio: "inherit" },
    );
  } catch {
    throw new Error(
      "RAF did not mount because helper installation was canceled or failed; run: sudo raf install-helper",
    );
  }
  if (
    !(await validExecutionHelper("/usr/local/libexec/raf-exec")) ||
    !(await helperNodeAvailable())
  ) {
    throw new Error("RAF did not mount because the execution runtime is incomplete; rerun: sudo raf install-helper");
  }
}

async function validExecutionHelper(path: string): Promise<boolean> {
  try {
    const info = await stat(path);
    return info.uid === 0 && (info.mode & 0o4000) !== 0 && (info.mode & 0o111) !== 0;
  } catch {
    return false;
  }
}

async function installHelper(): Promise<void> {
  if (process.geteuid?.() !== 0) {
    throw new Error("run this command with sudo: sudo raf install-helper");
  }
  const extension = import.meta.url.endsWith(".ts") ? ".ts" : ".js";
  const script = fileURLToPath(new URL(`./install-helper${extension}`, import.meta.url));
  execFileSync(
    process.execPath,
    [
      ...(extension === ".ts" ? ["--experimental-strip-types"] : []),
      script,
    ],
    { cwd: repositoryRoot, stdio: "inherit" },
  );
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
  const rows: string[] = ["NAME\tSTATUS\tMOUNT\tDAEMON\tBRIDGE"];
  const mounts = await rafMounts();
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

async function ps(all: boolean, exitedOnly: boolean, allMounts: boolean): Promise<void> {
  if (all && exitedOnly) throw new Error("specify either --all or --exited, not both");
  const mounts = allMounts ? await rafMounts() : [{ mountRoot, stateRoot: stateRootForMount(await canonicalPath(mountRoot)) }];
  const processes: Array<{
    readonly agentId: string;
    readonly id: string;
    readonly status: string;
    readonly pids: readonly number[];
    readonly command: string;
  }> = [];
  for (const mount of mounts) {
    try {
      const response = await bridgeControl(mount.mountRoot, { action: "ps" });
      processes.push(...(response.processes ?? []));
    } catch (error) {
      process.stderr.write(`raf: ${mount.mountRoot}: ${errorText(error)}\n`);
      process.exitCode = 1;
    }
  }
  const visible = processes.filter((process) =>
    all ? true : exitedOnly ? process.status === "exited" : process.status !== "exited"
  );
  const header = ["AGENT", "JOB", "STATUS", "PIDS", "COMMAND"];
  const rows = [
    header,
    ...visible.map((process) => [
      process.agentId,
      process.id.split("-")[0] ?? process.id,
      process.status,
      process.pids.join(","),
      process.command.split(/\s*\n\s*/).join(" ; "),
    ]),
  ];
  const widths = header.map((_, index) =>
    Math.max(...rows.map((row) => row[index]?.length ?? 0)),
  );
  process.stdout.write(`${rows.map((row) => formatColumns(row, widths)).join("\n")}\n`);
}

async function kill(agentId: string | undefined, jobId: string | undefined): Promise<void> {
  if (agentId === undefined || jobId === undefined) {
    throw new Error("usage: raf kill <agent> <job-id> [mountpoint]");
  }
  const response = await bridgeControl(mountRoot, { action: "kill", agentId, jobId });
  if (response.killed !== true) throw new Error(`background process not found: ${agentId}/${jobId}`);
  process.stdout.write(`killed ${agentId}/${jobId}\n`);
}

async function bridgeControl(targetMountRoot: string, request: unknown): Promise<BridgeControlResponse> {
  const canonical = await canonicalPath(targetMountRoot);
  const stateRoot = stateRootForMount(canonical);
  const socketPath = join(stateRoot, ".raf", "bridge.sock");
  return new Promise((resolveResponse, reject) => {
    const socket = connect(socketPath);
    const lines = createInterface({ input: socket });
    let settled = false;
    const fail = (error: Error) => {
      if (settled) return;
      settled = true;
      reject(error);
    };
    socket.once("error", fail);
    lines.once("error", fail);
    socket.once("connect", () => socket.write(`${JSON.stringify(request)}\n`));
    lines.once("line", (line) => {
      if (settled) return;
      settled = true;
      socket.end();
      try {
        const response = JSON.parse(line) as BridgeControlResponse & { readonly error?: unknown };
        if (typeof response.error === "string") reject(new Error(response.error));
        else resolveResponse(response);
      } catch (error) {
        reject(error);
      }
    });
  });
}

async function currentMountRoot(): Promise<string | undefined> {
  let current = resolve(".");
  while (true) {
    const stateRoot = join(dirname(current), ".rafstate", basename(current));
    try {
      const metadata = JSON.parse(
        await readFile(join(stateRoot, ".raf", "mount.json"), "utf8"),
      ) as { readonly mountRoot?: unknown };
      if (typeof metadata.mountRoot === "string" && resolve(metadata.mountRoot) === current) {
        return current;
      }
    } catch {
      // Keep walking toward the filesystem root.
    }
    const parent = dirname(current);
    if (parent === current) return undefined;
    current = parent;
  }
}

async function rafMounts(): Promise<Array<{ readonly stateRoot: string; readonly mountRoot: string }>> {
  const mountOutput = (await promisify(execFile)("/sbin/mount")).stdout;
  const mounts: Array<{ readonly stateRoot: string; readonly mountRoot: string }> = [];
  for (const candidate of macFuseMountpoints(mountOutput)) {
    const stateRoot = stateRootForMount(candidate);
    const metadata = await readMountMetadata(stateRoot);
    if (metadata !== undefined && metadata.mountRoot === candidate) {
      mounts.push({ stateRoot, mountRoot: candidate });
    }
  }
  return mounts;
}

function formatColumns(row: readonly string[], widths: readonly number[]): string {
  return row
    .map((value, index) =>
      index === row.length - 1 ? value : value.padEnd(widths[index] ?? value.length),
    )
    .join("  ");
}

function printHelp(): void {
  process.stdout.write(
    "Usage:\n" +
      "  raf mount [mountpoint]\n" +
      "  raf unmount [mountpoint]\n" +
      "  raf list\n" +
      "  raf reset-terminal\n" +
      "  raf ps [mountpoint]\n" +
      "  raf kill <agent> <job-id> [mountpoint]\n" +
      "  raf tui [--agent-dir <dir>]\n\n" +
      "  sudo raf install-helper\n\n" +
      "Options:\n" +
      "  --mount-root <dir>  Mountpoint alternative to the positional form\n" +
      "  --agent-dir <dir>   Agent directory for tui (default .)\n" +
      "  --print             Print tui status once and exit\n" +
      "  --all               Show running and exited background processes\n" +
      "  --exited            Show only exited background processes\n" +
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
        all: { type: "boolean", default: false },
        exited: { type: "boolean", default: false },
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
