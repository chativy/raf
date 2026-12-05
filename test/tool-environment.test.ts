import assert from "node:assert/strict";
import { mkdir, mkdtemp, realpath, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { appendGitConfig, createToolEnvironment } from "../src/tool-environment.ts";

test("appendGitConfig preserves existing command config", () => {
  const result = appendGitConfig(
    {
      GIT_CONFIG_COUNT: "1",
      GIT_CONFIG_KEY_0: "user.name",
      GIT_CONFIG_VALUE_0: "Existing",
    },
    [{ key: "safe.directory", value: "/repo" }],
  );

  assert.equal(result.GIT_CONFIG_COUNT, "2");
  assert.equal(result.GIT_CONFIG_KEY_0, "user.name");
  assert.equal(result.GIT_CONFIG_KEY_1, "safe.directory");
  assert.equal(result.GIT_CONFIG_VALUE_1, "/repo");
});

test("tool environment adds agent and configured Git safe directories", async () => {
  const root = await realpath(await mkdtemp(join(tmpdir(), "raf-tool-env-")));
  const agentDir = join(root, "agent");
  const workDir = join(agentDir, "work");
  const templateDir = join(root, "template");
  const extraDir = join(root, "extra");
  await Promise.all([
    mkdir(workDir, { recursive: true }),
    mkdir(templateDir, { recursive: true }),
    mkdir(extraDir, { recursive: true }),
  ]);
  await writeFile(join(agentDir, ".template"), `${templateDir}\n`);

  const env = await createToolEnvironment(workDir, {
    HOME: root,
    PATH: "/usr/bin:/bin",
    RAF_GIT_SAFE_DIRECTORIES: extraDir,
  });
  const values = gitConfigValues(env);

  assert.ok(values.includes(workDir));
  assert.ok(values.includes(templateDir));
  assert.ok(values.includes(extraDir));
  assert.equal(env.GIT_PAGER, "cat");
  assert.equal(env.GIT_TERMINAL_PROMPT, "0");
});

function gitConfigValues(env: NodeJS.ProcessEnv): string[] {
  const count = Number(env.GIT_CONFIG_COUNT ?? "0");
  const values: string[] = [];
  for (let index = 0; index < count; index += 1) {
    if (env[`GIT_CONFIG_KEY_${index}`] === "safe.directory") {
      const value = env[`GIT_CONFIG_VALUE_${index}`];
      if (value !== undefined) values.push(value);
    }
  }
  return values;
}
