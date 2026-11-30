// Build a clean JavaScript package tree from the TypeScript runtime sources.
import { execFileSync } from "node:child_process";
import { rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
rmSync(join(packageRoot, "dist"), { recursive: true, force: true });
execFileSync("tsc", ["-p", "tsconfig.package.json"], {
  cwd: packageRoot,
  stdio: "inherit",
});
