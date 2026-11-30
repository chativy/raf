// Agent skills are discovered from skills/**/SKILL.md and advertised to the agent by path.
import { readdir, readFile } from "node:fs/promises";
import { homedir } from "node:os";
import { basename, delimiter, join, relative, sep } from "node:path";

export type SkillsMode = "all" | "agent-only" | "system-only";
export type SkillSource = "system" | "mount" | "agent";

export type AgentSkill = {
  readonly source: SkillSource;
  readonly name: string;
  readonly description: string;
  readonly path: string;
};

const maxDepth = 5;
const maxDescriptionLength = 200;

export async function discoverSkills(
  agentDir: string,
  mode: SkillsMode = "all",
  systemRoots: readonly string[] = defaultSystemSkillRoots(),
  mountRoots: readonly string[] = [],
): Promise<readonly AgentSkill[]> {
  const skills: AgentSkill[] = [];
  if (mode === "all" || mode === "system-only") {
    for (const root of systemRoots) {
      await walkSkills(root, (path) => path, "system", false, 0, skills);
    }
    for (const root of mountRoots) {
      await walkSkills(root, (path) => path, "mount", false, 0, skills);
    }
  }
  if (mode === "all" || mode === "agent-only") {
    await walkSkills(
      join(agentDir, "skills"),
      (path) => relative(agentDir, path).split(sep).join("/"),
      "agent",
      true,
      0,
      skills,
    );
  }
  return skills.sort(
    (left, right) =>
      sourceOrder(left.source) - sourceOrder(right.source) ||
      left.name.localeCompare(right.name) ||
      left.path.localeCompare(right.path),
  );
}

export function skillPrompt(skills: readonly AgentSkill[]): string {
  return [
    "Available skills. When a task matches a skill, read its SKILL.md with the read tool before acting.",
    "System and mount skill paths may be outside the agent directory; reading an advertised skill is allowed.",
    ...skills.map(
      (skill) => `- [${skill.source}] ${skill.name}: ${skill.description} (read ${skill.path})`,
    ),
  ].join("\n");
}

async function walkSkills(
  directory: string,
  displayPath: (path: string) => string,
  source: SkillSource,
  skipHidden: boolean,
  depth: number,
  skills: AgentSkill[],
): Promise<void> {
  if (depth > maxDepth) return;
  const entries = await readdir(directory, { withFileTypes: true }).catch((error: unknown) => {
    if (
      error instanceof Error &&
      "code" in error &&
      (error.code === "ENOENT" || error.code === "EACCES" || error.code === "ENOTDIR")
    ) {
      return [];
    }
    throw error;
  });
  for (const entry of entries) {
    if (
      entry.name === "node_modules" ||
      (skipHidden && entry.name.startsWith(".")) ||
      entry.name === ".git" ||
      entry.name === ".DS_Store"
    ) {
      continue;
    }
    const path = join(directory, entry.name);
    if (entry.isDirectory()) {
      await walkSkills(path, displayPath, source, skipHidden, depth + 1, skills);
      continue;
    }
    if (!entry.isFile() || entry.name !== "SKILL.md") continue;
    const contents = await readFile(path, "utf8");
    skills.push({
      source,
      name: frontmatterValue(contents, "name") ?? basename(directory),
      description: truncate(
        frontmatterValue(contents, "description") ?? firstDescription(contents),
      ),
      path: displayPath(path),
    });
  }
}

function sourceOrder(source: SkillSource): number {
  switch (source) {
    case "system":
      return 0;
    case "mount":
      return 1;
    case "agent":
      return 2;
  }
}

export function defaultSystemSkillRoots(): readonly string[] {
  const configured = process.env.RAF_SYSTEM_SKILLS?.split(delimiter) ?? [];
  return [...configured, join(homedir(), ".pi", "skills")].filter(
    (path, index, paths) => path !== "" && paths.indexOf(path) === index,
  );
}

function frontmatterValue(contents: string, name: string): string | undefined {
  if (!contents.startsWith("---\n")) return undefined;
  const end = contents.indexOf("\n---", 4);
  if (end < 0) return undefined;
  const prefix = `${name}:`;
  for (const line of contents.slice(4, end).split("\n")) {
    if (!line.startsWith(prefix)) continue;
    const value = line.slice(prefix.length).trim();
    if (value === "") return undefined;
    return value.startsWith('"') && value.endsWith('"') ? value.slice(1, -1) : value;
  }
  return undefined;
}

function firstDescription(contents: string): string {
  for (const line of contents.split("\n")) {
    const value = line.trim();
    if (value === "" || value === "---" || value.startsWith("#") || value.includes(":")) continue;
    return value;
  }
  return "No description";
}

function truncate(value: string): string {
  return value.length <= maxDescriptionLength
    ? value
    : `${value.slice(0, maxDescriptionLength - 1)}…`;
}
