// Build universal macOS RAF daemon and execution helper binaries for packaging.
import { execFileSync } from "node:child_process";
import { chmodSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

if (process.platform !== "darwin") {
  throw new Error("RAF packages are supported only on macOS");
}

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const output = join(packageRoot, "native", "darwin");
const temporary = mkdtempSync(join(tmpdir(), "raf-native-"));
try {
  mkdirSync(output, { recursive: true });
  for (const name of ["rafd", "raf-exec"]) {
    const command = name === "rafd" ? "./cmd/rafd" : "./cmd/raf-exec";
    const arm64 = join(temporary, `${name}-arm64`);
    const amd64 = join(temporary, `${name}-amd64`);
    build(command, arm64, "arm64");
    build(command, amd64, "amd64");
    const destination = join(output, name);
    execFileSync("lipo", ["-create", arm64, amd64, "-output", destination], { stdio: "inherit" });
    execFileSync("codesign", ["--force", "--sign", "-", destination], { stdio: "inherit" });
    chmodSync(destination, 0o755);
  }
} finally {
  rmSync(temporary, { recursive: true, force: true });
}

function build(command: string, destination: string, arch: string): void {
  execFileSync(
    "go",
    ["build", "-trimpath", "-ldflags", "-s -w", "-o", destination, command],
    {
      cwd: packageRoot,
      env: { ...process.env, GOOS: "darwin", GOARCH: arch, CGO_ENABLED: "0" },
      stdio: "inherit",
    },
  );
}
