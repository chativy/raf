// Prepare shell tools to avoid macOS wrappers that block under synthetic agent UIDs.
import { execFile } from "node:child_process";
import { access, readFile, realpath, stat } from "node:fs/promises";
import { constants } from "node:fs";
import { homedir } from "node:os";
import { basename, dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";

type GitConfigEntry = {
  readonly key: string;
  readonly value: string;
};

const run = promisify(execFile);
const gitDeveloperCandidates = [
  "/Applications/Xcode.app/Contents/Developer",
  "/Library/Developer/CommandLineTools",
];

export async function createToolEnvironment(
  cwd: string,
  requestEnv: Readonly<Record<string, string>> | undefined,
): Promise<NodeJS.ProcessEnv> {
  const env: NodeJS.ProcessEnv = { ...process.env, ...requestEnv };
  const developerDirectory = await gitDeveloperDirectory(env);
  if (developerDirectory !== undefined) {
    env.DEVELOPER_DIR = developerDirectory;
    env.PATH = prependPath(env.PATH, join(developerDirectory, "usr", "bin"));
  }

  const entries = (await gitSafeDirectories(cwd, env)).map((directory) => ({
    key: "safe.directory",
    value: directory,
  }));
  Object.assign(env, appendGitConfig(env, entries));
  env.GIT_PAGER ??= "cat";
  env.GIT_TERMINAL_PROMPT ??= "0";
  return env;
}

export function appendGitConfig(
  env: NodeJS.ProcessEnv,
  entries: readonly GitConfigEntry[],
): NodeJS.ProcessEnv {
  const result = { ...env };
  const parsed = Number(result.GIT_CONFIG_COUNT ?? "0");
  let count = Number.isSafeInteger(parsed) && parsed > 0 ? parsed : 0;
  for (const entry of entries) {
    result[`GIT_CONFIG_KEY_${count}`] = entry.key;
    result[`GIT_CONFIG_VALUE_${count}`] = entry.value;
    count += 1;
  }
  if (count > 0) result.GIT_CONFIG_COUNT = String(count);
  return result;
}

function prependPath(current: string | undefined, directory: string): string {
  const parts = (current ?? "/usr/bin:/bin").split(":").filter((part) => part !== "");
  return parts.includes(directory) ? parts.join(":") : [directory, ...parts].join(":");
}

async function gitDeveloperDirectory(env: NodeJS.ProcessEnv): Promise<string | undefined> {
  const configured = env.DEVELOPER_DIR;
  const candidates = [
    ...(configured === undefined ? [] : [configured]),
    ...gitDeveloperCandidates,
  ];
  for (const candidate of candidates) {
    if (await executable(join(candidate, "usr", "bin", "git"))) return candidate;
  }
  try {
    const selected = (await run("/usr/bin/xcode-select", ["-p"], { timeout: 2_000 })).stdout.trim();
    return (await executable(join(selected, "usr", "bin", "git"))) ? selected : undefined;
  } catch {
    return undefined;
  }
}

async function gitSafeDirectories(cwd: string, env: NodeJS.ProcessEnv): Promise<string[]> {
  const candidates = new Set<string>([
    cwd,
    installRoot(),
    agentRoot(cwd),
    ...configuredSafeDirectories(env),
  ]);
  const template = await templateDirectory(agentRoot(cwd), env);
  if (template !== undefined) candidates.add(template);

  const directories: string[] = [];
  for (const candidate of candidates) {
    const directory = await existingDirectory(resolveHome(candidate, env));
    if (directory !== undefined && !directories.includes(directory)) directories.push(directory);
  }
  return directories;
}

function installRoot(): string {
  const directory = dirname(fileURLToPath(import.meta.url));
  return basename(directory) === "src" && basename(dirname(directory)) === "dist"
    ? dirname(dirname(directory))
    : dirname(directory);
}

function agentRoot(cwd: string): string {
  return basename(cwd) === "work" ? dirname(cwd) : cwd;
}

async function templateDirectory(
  agentDirectory: string,
  env: NodeJS.ProcessEnv,
): Promise<string | undefined> {
  try {
    const value = (await readFile(join(agentDirectory, ".template"), "utf8")).trim();
    if (value === "") return undefined;
    return resolveHome(value, env) === value
      ? resolve(agentDirectory, value)
      : resolveHome(value, env);
  } catch {
    return undefined;
  }
}

function configuredSafeDirectories(env: NodeJS.ProcessEnv): string[] {
  return (env.RAF_GIT_SAFE_DIRECTORIES ?? "")
    .split(":")
    .map((value) => value.trim())
    .filter((value) => value !== "");
}

function resolveHome(path: string, env: NodeJS.ProcessEnv): string {
  if (path !== "~" && !path.startsWith("~/")) return path;
  const home = env.HOME === undefined ? homedir() : env.HOME;
  return join(home, path.slice(2));
}

async function existingDirectory(path: string): Promise<string | undefined> {
  try {
    const info = await stat(path);
    if (!info.isDirectory()) return undefined;
    return await realpath(path);
  } catch {
    return undefined;
  }
}

async function executable(path: string): Promise<boolean> {
  try {
    await access(path, constants.X_OK);
    return true;
  } catch {
    return false;
  }
}
