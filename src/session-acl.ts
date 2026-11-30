// Add a user ACL to one session directory while running as its owning agent.
import { execFile } from "node:child_process";
import { text } from "node:stream/consumers";
import { promisify } from "node:util";

type Request = {
  readonly directory: string;
  readonly userName: string;
};

const request = JSON.parse(await text(process.stdin)) as Request;
const rule = `user:${request.userName} allow read,write,append,execute,delete`;
await promisify(execFile)("chmod", ["-R", "+a", rule, request.directory]);
process.stdout.write(`${JSON.stringify({ ok: true })}\n`);
