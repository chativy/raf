// Pack the current npm release and update the Homebrew formula URL and checksum.
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFile, writeFile } from "node:fs/promises";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const output = execFileSync("npm", ["pack", "--json"], {
  cwd: packageRoot,
  encoding: "utf8",
});
const packed = JSON.parse(output) as Array<{
  readonly name: string;
  readonly version: string;
  readonly filename: string;
}>;
const release = packed[0];
if (release === undefined) throw new Error("npm pack returned no package");

const tarball = join(packageRoot, release.filename);
const sha256 = createHash("sha256").update(await readFile(tarball)).digest("hex");
const url = `https://github.com/chativy/raf/releases/download/v${release.version}/${release.filename}`;
const formulaPath = join(packageRoot, "Formula", "raf.rb");
let formula = await readFile(formulaPath, "utf8");
formula = formula.replace(/^  url ".*"$/m, `  url "${url}"`);
formula = formula.replace(/^  sha256 ".*"$/m, `  sha256 "${sha256}"`);
await writeFile(formulaPath, formula);
process.stdout.write(`${release.filename}\nsha256 ${sha256}\n`);
