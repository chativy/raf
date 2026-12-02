// Install the root-owned setuid launcher used for temporary agent execution identities.
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { HELPER_NODE_BINARY_PATH, HELPER_NODE_PATH } from "../src/node-runtime.ts";

if (process.geteuid?.() !== 0) {
  throw new Error("Run this installer with sudo: sudo raf install-helper");
}

const moduleDirectory = dirname(fileURLToPath(import.meta.url));
const packageRoot = resolve(
  moduleDirectory,
  import.meta.url.endsWith(".js") && basename(dirname(moduleDirectory)) === "dist" ? "../.." : "..",
);
const destination = "/usr/local/libexec/raf-exec";
const temporary = await mkdtemp(join(tmpdir(), "raf-helper-"));
const bundled = join(packageRoot, "native", "darwin", "raf-exec");
const binary = existsSync(bundled) ? bundled : join(temporary, "raf-exec");
try {
  if (!existsSync(bundled)) {
    execFileSync("go", ["build", "-o", binary, "./cmd/raf-exec"], {
      cwd: packageRoot,
      stdio: "inherit",
    });
  }
  execFileSync("install", ["-d", "-o", "root", "-g", "wheel", "/usr/local/libexec"], {
    stdio: "inherit",
  });
  execFileSync("install", ["-o", "root", "-g", "wheel", "-m", "0755", binary, destination], {
    stdio: "inherit",
  });
  execFileSync("codesign", ["--force", "--sign", "-", destination], { stdio: "inherit" });
  execFileSync("chown", ["root:wheel", destination], { stdio: "inherit" });
  execFileSync("chmod", ["4755", destination], { stdio: "inherit" });
  execFileSync(
    "install",
    ["-o", "root", "-g", "wheel", "-m", "0755", process.execPath, HELPER_NODE_BINARY_PATH],
    { stdio: "inherit" },
  );
  const wrapper = join(temporary, "raf-node");
  await writeFile(
    wrapper,
    `#!/bin/sh\nexec ${HELPER_NODE_BINARY_PATH} "$@"\n`,
    { mode: 0o755 },
  );
  execFileSync(
    "install",
    ["-o", "root", "-g", "wheel", "-m", "0755", wrapper, HELPER_NODE_PATH],
    { stdio: "inherit" },
  );
  process.stdout.write(`installed ${destination}\n`);
  process.stdout.write(`installed ${HELPER_NODE_BINARY_PATH}\n`);
  process.stdout.write(`installed ${HELPER_NODE_PATH}\n`);
} finally {
  await rm(temporary, { recursive: true, force: true });
}
