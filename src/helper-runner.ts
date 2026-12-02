// Run one short JSON request through raf-exec under an agent execution identity.
import { spawn } from "node:child_process";
import { createInterface } from "node:readline";

export type HelperRunnerOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly agentId: string;
  readonly execPath: string;
  readonly nodePath: string;
  readonly workerPath: string;
  readonly cwd: string;
  readonly env?: Readonly<Record<string, string>>;
};

export async function runAgentHelper<T>(
  options: HelperRunnerOptions,
  request: unknown,
  signal: AbortSignal | undefined,
): Promise<T> {
  const child = spawn(
    options.execPath,
    [
      "--state-root",
      options.stateRoot,
      "--mount-root",
      options.mountRoot,
      "--agent",
      options.agentId,
      "--node",
      options.nodePath,
      "--worker",
      options.workerPath,
    ],
    {
      cwd: options.cwd,
      ...(options.env === undefined ? {} : { env: { ...process.env, ...options.env } }),
      stdio: ["pipe", "pipe", "pipe"],
    },
  );
  let stderr = "";
  createInterface({ input: child.stderr }).on("line", (line) => {
    stderr = `${stderr}${line}\n`;
  });
  const abort = () => child.kill("SIGTERM");
  signal?.addEventListener("abort", abort, { once: true });
  child.stdin.on("error", () => {});
  child.stdin.end(`${JSON.stringify(request)}\n`);
  try {
    const exit = new Promise<number | null>((resolve, reject) => {
      child.once("error", reject);
      child.once("exit", (code) => resolve(code));
    });
    const stdout = await readAll(child.stdout);
    const exitCode = await exit;
    if (exitCode !== 0) {
      throw new Error(stderr.trim() || `agent helper exited (${exitCode ?? "signal"})`);
    }
    return JSON.parse(stdout) as T;
  } finally {
    signal?.removeEventListener("abort", abort);
  }
}

async function readAll(stream: NodeJS.ReadableStream): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of stream) chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk));
  return Buffer.concat(chunks).toString("utf8");
}
