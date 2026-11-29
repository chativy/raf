import assert from "node:assert/strict";
import { mkdir, mkdtemp, readFile, realpath } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import {
  daemonMetadataPath,
  mountInstanceName,
  prepareMountInstanceState,
  readDaemonMetadata,
  writeDaemonMetadata,
} from "../scripts/mount-instance.ts";

test("mount basename selects a direct child state root", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-mount-instance-"));
  const stateBase = join(root, ".rafstate");
  const mountRoot = join(root, "mount-a");
  await mkdir(mountRoot);

  const stateRoot = await prepareMountInstanceState(stateBase, mountRoot);

  assert.equal(stateRoot, join(await realpath(stateBase), "mount-a"));
  const metadata = JSON.parse(
    await readFile(join(stateRoot, ".raf", "mount.json"), "utf8"),
  ) as { readonly instance: string; readonly mountRoot: string };
  assert.deepEqual(metadata, { instance: "mount-a", mountRoot });
});

test("the same mount can reopen its state but a basename collision is rejected", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-mount-instance-"));
  const stateBase = join(root, ".rafstate");
  const first = join(root, "one", "mount-a");
  const second = join(root, "two", "mount-a");
  await mkdir(first, { recursive: true });
  await mkdir(second, { recursive: true });

  await prepareMountInstanceState(stateBase, first);
  await prepareMountInstanceState(stateBase, first);
  await assert.rejects(
    prepareMountInstanceState(stateBase, second),
    /belongs to .*one\/mount-a/,
  );
});

test("reserved and invalid instance names are rejected", () => {
  for (const name of [".raf", "agents", "templates", "mounts", "instances"]) {
    assert.throws(() => mountInstanceName(`/tmp/${name}`), /cannot be used/);
  }
});

test("daemon metadata round-trips inside the instance", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-mount-instance-"));
  const metadata = {
    instance: "mount-a",
    mountRoot: join(root, "mount-a"),
    stateRoot: join(root, ".rafstate", "mount-a"),
    pid: 1234,
    logPath: join(root, ".rafstate", "mount-a", ".raf", "daemon.log"),
    startedAt: new Date().toISOString(),
  };
  await writeDaemonMetadata(metadata.stateRoot, metadata);
  assert.equal(daemonMetadataPath(metadata.stateRoot), join(metadata.stateRoot, ".raf", "daemon.json"));
  assert.deepEqual(await readDaemonMetadata(metadata.stateRoot), metadata);
});
