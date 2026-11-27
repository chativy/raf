// Install the root-owned setuid worker launcher used for agent execution identities.
import { execFileSync } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

if (process.geteuid?.() !== 0) {
  throw new Error("Run this installer with sudo: sudo npm run install-helper");
}

const destination = "/usr/local/libexec/reactivefuse-exec";
const temporary = await mkdtemp(join(tmpdir(), "reactivefuse-helper-"));
const binary = join(temporary, "reactivefuse-exec");
try {
  execFileSync("go", ["build", "-o", binary, "./cmd/reactivefuse-exec"], {
    cwd: resolve("."),
    stdio: "inherit",
  });
  execFileSync("install", ["-d", "-o", "root", "-g", "wheel", "/usr/local/libexec"], {
    stdio: "inherit",
  });
  execFileSync("install", ["-o", "root", "-g", "wheel", "-m", "0755", binary, destination], {
    stdio: "inherit",
  });
  execFileSync("codesign", ["--force", "--sign", "-", destination], { stdio: "inherit" });
  execFileSync("chown", ["root:wheel", destination], { stdio: "inherit" });
  execFileSync("chmod", ["4755", destination], { stdio: "inherit" });
  process.stdout.write(`installed ${destination}\n`);
} finally {
  await rm(temporary, { recursive: true, force: true });
}
