// List or signal processes owned by one agent execution UID.
import { execFile } from "node:child_process";
import { text } from "node:stream/consumers";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

type Request =
  | { readonly action: "kill"; readonly pids: readonly number[] }
  | { readonly action: "kill-all" };

export async function killAgentProcesses(pids?: readonly number[]): Promise<void> {
  let targets = pids;
  if (targets === undefined) {
    const output = await promisify(execFile)("ps", ["-axo", "uid=,pid="]);
    const uid = process.getuid?.();
    targets = output.stdout
      .trim()
      .split("\n")
      .flatMap((line) => {
        const [rawUid, rawPid] = line.trim().split(/\s+/, 2);
        const pid = Number(rawPid);
        return Number(rawUid) === uid && Number.isSafeInteger(pid) && pid !== process.pid ? [pid] : [];
      });
  }
  const valid = targets.filter((pid) => Number.isSafeInteger(pid) && pid > 0 && pid !== process.pid);
  for (const pid of valid) {
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      // The process may already be gone.
    }
  }
  await new Promise((resolveWait) => setTimeout(resolveWait, 500));
  for (const pid of valid) {
    try {
      process.kill(pid, "SIGKILL");
    } catch {
      // SIGTERM already stopped it.
    }
  }
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const request = JSON.parse(await text(process.stdin)) as Request;
  await (request.action === "kill-all" ? killAgentProcesses() : killAgentProcesses(request.pids));
  process.stdout.write(`${JSON.stringify({ ok: true })}\n`);
}
