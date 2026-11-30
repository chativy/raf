import assert from "node:assert/strict";
import { mkdir, mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { discoverSkills, skillPrompt } from "../src/skills.ts";

test("agent skills are discovered from SKILL.md frontmatter", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-skills-"));
  const systemRoot = join(root, "system-skills");
  const mountRoot = join(root, "mount-skills");
  const skillDir = join(root, "skills", "summary");
  const systemSkillDir = join(systemRoot, ".system", "system-one");
  const mountSkillDir = join(mountRoot, "mount-one");
  await mkdir(join(skillDir, "details"), { recursive: true });
  await mkdir(systemSkillDir, { recursive: true });
  await mkdir(mountSkillDir, { recursive: true });
  await writeFile(
    join(skillDir, "SKILL.md"),
    "---\nname: source-summary\ndescription: Summarize source files.\n---\n\n# Summary\n",
  );
  await writeFile(join(skillDir, "details", "SKILL.md"), "# Detail\n\nUse exact paths.\n");
  await writeFile(join(skillDir, "notes.md"), "not a skill");
  await writeFile(
    join(systemSkillDir, "SKILL.md"),
    "---\nname: system-one\ndescription: System capability.\n---\n",
  );
  await writeFile(
    join(mountSkillDir, "SKILL.md"),
    "---\nname: mount-one\ndescription: Mount capability.\n---\n",
  );

  const skills = await discoverSkills(root, "all", [systemRoot], [mountRoot]);
  assert.deepEqual(skills, [
    {
      source: "system",
      name: "system-one",
      description: "System capability.",
      path: join(systemSkillDir, "SKILL.md"),
    },
    {
      source: "mount",
      name: "mount-one",
      description: "Mount capability.",
      path: join(mountSkillDir, "SKILL.md"),
    },
    {
      source: "agent",
      name: "details",
      description: "Use exact paths.",
      path: "skills/summary/details/SKILL.md",
    },
    {
      source: "agent",
      name: "source-summary",
      description: "Summarize source files.",
      path: "skills/summary/SKILL.md",
    },
  ]);
  assert.match(skillPrompt(skills), /\[system\] system-one/);
  assert.match(skillPrompt(skills), /\[mount\] mount-one/);
  assert.match(skillPrompt(skills), /skills\/summary\/SKILL\.md/);
});

test("missing skills directory produces no prompt section", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-skills-empty-"));
  assert.deepEqual(await discoverSkills(root, "all", []), []);
});

test("skill modes can restrict system or agent sources", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-skills-mode-"));
  const systemRoot = join(root, "system");
  const mountRoot = join(root, "mount-skills");
  await mkdir(join(root, "skills", "agent"), { recursive: true });
  await mkdir(join(systemRoot, "system"), { recursive: true });
  await mkdir(join(mountRoot, "mount"), { recursive: true });
  await writeFile(join(root, "skills", "agent", "SKILL.md"), "# Agent\n\nAgent-only skill.\n");
  await writeFile(join(systemRoot, "system", "SKILL.md"), "# System\n\nSystem-only skill.\n");
  await writeFile(join(mountRoot, "mount", "SKILL.md"), "# Mount\n\nMount-only skill.\n");

  assert.deepEqual(
    (await discoverSkills(root, "agent-only", [systemRoot], [mountRoot])).map(
      (skill) => skill.source,
    ),
    ["agent"],
  );
  assert.deepEqual(
    (await discoverSkills(root, "system-only", [systemRoot], [mountRoot])).map(
      (skill) => skill.source,
    ),
    ["system", "mount"],
  );
});

test("bundled RAF usage skill is discovered as a system skill", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-skills-bundled-"));
  const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
  const skills = await discoverSkills(root, "system-only", [join(packageRoot, "skills")]);
  const rafUsage = skills.find((skill) => skill.name === "raf-usage");
  assert.equal(rafUsage?.source, "system");
  assert.match(rafUsage?.path ?? "", /skills\/raf-usage\/SKILL\.md$/);
});
