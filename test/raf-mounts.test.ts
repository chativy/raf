import assert from "node:assert/strict";
import { mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { macFuseMountpoints, readRafMount } from "../scripts/raf-mounts.ts";

test("macFuseMountpoints extracts only macFUSE mountpoints", () => {
  const output = [
    "macfuse://uuid-a on /mnt/a (macfuse, nodev, fskit)",
    "/dev/disk1 on / (apfs, local)",
    "macfuse://uuid-b on /mnt/b (macfuse, nodev, fskit)",
  ].join("\n");
  assert.deepEqual(macFuseMountpoints(output), ["/mnt/a", "/mnt/b"]);
});

test("readRafMount reads the RAF marker", async () => {
  const root = await mkdtemp(join(tmpdir(), "raf-marker-"));
  await writeFile(
    join(root, ".raf"),
    `${JSON.stringify({
      instance: "mount-a",
      stateRoot: "/state/mount-a",
      mountRoot: root,
    })}\n`,
  );
  assert.deepEqual(await readRafMount(root), {
    instance: "mount-a",
    stateRoot: "/state/mount-a",
    mountRoot: root,
  });
});
