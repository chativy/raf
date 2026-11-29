import assert from "node:assert/strict";
import test from "node:test";
import { macFuseMountpoints, stateRootForMount } from "../scripts/raf-mounts.ts";

test("macFuseMountpoints extracts only macFUSE mountpoints", () => {
  const output = [
    "macfuse://uuid-a on /mnt/a (macfuse, nodev, fskit)",
    "/dev/disk1 on / (apfs, local)",
    "macfuse://uuid-b on /mnt/b (macfuse, nodev, fskit)",
  ].join("\n");
  assert.deepEqual(macFuseMountpoints(output), ["/mnt/a", "/mnt/b"]);
});

test("stateRootForMount locates the sibling .rafstate instance", () => {
  assert.equal(
    stateRootForMount("/Users/quho/project/mount-a"),
    "/Users/quho/project/.rafstate/mount-a",
  );
});
