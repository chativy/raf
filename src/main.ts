// CLI entry point for the ReactiveFuse Pi Durable bridge.
import { resolve } from "node:path";
import { parseArgs } from "node:util";
import { Bridge } from "./bridge.ts";

const { values } = parseArgs({
  options: {
    "state-root": { type: "string", default: "./.reactivestate" },
    "mount-root": { type: "string", default: "./mount" },
    exec: { type: "string" },
    "poll-ms": { type: "string", default: "200" },
  },
});
const bridge = new Bridge({
  stateRoot: resolve(values["state-root"]),
  mountRoot: resolve(values["mount-root"]),
  ...(values.exec === undefined ? {} : { execPath: resolve(values.exec) }),
  pollMs: Number(values["poll-ms"]),
});
process.once("SIGINT", () => void bridge.stop());
process.once("SIGTERM", () => void bridge.stop());
await bridge.run();
