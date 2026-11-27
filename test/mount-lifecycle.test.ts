import assert from "node:assert/strict";
import test from "node:test";
import {
  cleanupMountpoint,
  prepareMountpoint,
  type MountLifecycleDependencies,
} from "../scripts/mount-lifecycle.ts";

test("preflight refuses an active mount", async () => {
  const dependencies = fakeDependencies({
    mountOutput: mounted("/mount/root"),
    statFails: false,
  });
  await assert.rejects(
    prepareMountpoint("/mount/root", dependencies),
    /already mounted and active/,
  );
  assert.deepEqual(dependencies.commands, [["/sbin/mount", []]]);
});

test("preflight force-unmounts a stale mount before recreating it", async () => {
  const dependencies = fakeDependencies({
    mountOutput: mounted("/mount/root"),
    statFails: true,
  });
  const root = await prepareMountpoint("/mount/root", dependencies);
  assert.equal(root, "/mount/root");
  assert.deepEqual(dependencies.commands, [
    ["/sbin/mount", []],
    ["/usr/sbin/diskutil", ["unmount", "force", "/mount/root"]],
  ]);
  assert.equal(dependencies.makeDirectoryCalls, 1);
});

test("preflight retries mkdir after recovering a stale kernel mount", async () => {
  const dependencies = fakeDependencies({
    mountOutput: "",
    statFails: false,
    mkdirErrors: [enxio()],
  });
  await prepareMountpoint("/mount/root", dependencies);
  assert.deepEqual(dependencies.commands, [
    ["/sbin/mount", []],
    ["/usr/sbin/diskutil", ["unmount", "force", "/mount/root"]],
  ]);
  assert.equal(dependencies.makeDirectoryCalls, 2);
});

test("cleanup force-unmounts a remaining mountpoint", async () => {
  const dependencies = fakeDependencies({
    mountOutput: mounted("/mount/root"),
    statFails: false,
  });
  await cleanupMountpoint("/mount/root", dependencies);
  assert.deepEqual(dependencies.commands, [
    ["/sbin/mount", []],
    ["/usr/sbin/diskutil", ["unmount", "force", "/mount/root"]],
    ["/sbin/mount", []],
  ]);
});

test("cleanup falls back to umount when diskutil cannot remove an FSKit mount", async () => {
  const dependencies = fakeDependencies({
    mountOutput: mounted("/mount/root"),
    statFails: false,
    diskutilFails: true,
  });
  await cleanupMountpoint("/mount/root", dependencies);
  assert.deepEqual(dependencies.commands, [
    ["/sbin/mount", []],
    ["/usr/sbin/diskutil", ["unmount", "force", "/mount/root"]],
    ["/sbin/umount", ["-f", "/mount/root"]],
    ["/sbin/mount", []],
  ]);
});

type FakeOptions = {
  readonly mountOutput: string;
  readonly statFails: boolean;
  readonly mkdirErrors?: readonly Error[];
  readonly diskutilFails?: boolean;
};

type FakeDependencies = MountLifecycleDependencies & {
  readonly commands: Array<readonly [string, readonly string[]]>;
  readonly makeDirectoryCalls: number;
};

function fakeDependencies(options: FakeOptions): FakeDependencies {
  const commands: Array<readonly [string, readonly string[]]> = [];
  const mkdirErrors = [...(options.mkdirErrors ?? [])];
  let makeDirectoryCalls = 0;
  let mountedState = options.mountOutput;
  const dependencies: FakeDependencies = {
    commands,
    get makeDirectoryCalls() {
      return makeDirectoryCalls;
    },
    run: async (command, args) => {
      commands.push([command, args]);
      if (command === "/sbin/mount") return { stdout: mountedState, stderr: "" };
      if (command === "/usr/sbin/diskutil" && options.diskutilFails === true) {
        throw new Error("diskutil unmount failed");
      }
      if (command === "/usr/sbin/diskutil" || command === "/sbin/umount") {
        mountedState = "";
      }
      return { stdout: "", stderr: "" };
    },
    pathStat: async () => {
      if (options.statFails) throw enxio();
      return {};
    },
    pathRealpath: async (path) => path,
    makeDirectory: async () => {
      makeDirectoryCalls += 1;
      const error = mkdirErrors.shift();
      if (error !== undefined) throw error;
    },
  };
  return dependencies;
}

function mounted(path: string): string {
  return `macfuse on ${path} (macfuse, local)\n`;
}

function enxio(): Error {
  return Object.assign(new Error("Device not configured"), { code: "ENXIO" });
}
