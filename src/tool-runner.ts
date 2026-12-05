// Execute one coding tool inside an agent identity and return its serialized result.
import { fileURLToPath } from "node:url";
import { text } from "node:stream/consumers";
import { BACKGROUND_CONTEXT, withAbortSignal } from "@earendil-works/chord/context";
import { createModels } from "@earendil-works/pi-ai/models";
import type { ToolExecutionApi, ToolExecutionResult, ToolRegistration } from "@earendil-works/pi-durable";
import { CodingTools } from "@earendil-works/pi-durable/tools";
import { NodeExecutionEnv } from "@earendil-works/pi-durable/env/node";
import { createToolEnvironment } from "./tool-environment.ts";

const MAX_OUTPUT_BYTES = 50 * 1024;
const MAX_OUTPUT_LINES = 2_000;

type ToolRequest = {
  readonly tool: string;
  readonly arguments: Record<string, unknown>;
  readonly cwd: string;
  readonly env?: Readonly<Record<string, string>>;
  readonly shellPath?: string;
};

export async function executeToolRequest(
  request: ToolRequest,
  signal?: AbortSignal,
): Promise<ToolExecutionResult> {
  const tool = (CodingTools.tools as readonly ToolRegistration[]).find((value) => value.name === request.tool);
  if (tool === undefined) throw new Error(`unknown coding tool ${request.tool}`);
  let retained = "";
  let truncated = false;
  let details: unknown;
  const diagnostics: Array<{ severity: "info" | "warn" | "error"; message: string; code?: string }> = [];
  const api = {
    env: new NodeExecutionEnv({
      cwd: request.cwd,
      shellEnv: await createToolEnvironment(request.cwd, request.env),
      ...(request.shellPath === undefined ? {} : { shellPath: request.shellPath }),
    }),
    models: createModels(),
    outputWindow: {
      maxBytes: MAX_OUTPUT_BYTES,
      maxLines: MAX_OUTPUT_LINES,
      minIntervalMs: 100,
      bytesPerSecond: 1_000_000,
    },
    output(chunk: string | Uint8Array, skipped?: unknown) {
      if (skipped !== undefined) truncated = true;
      retained = retainTail(`${retained}${typeof chunk === "string" ? chunk : Buffer.from(chunk).toString("utf8")}`);
    },
    retainedOutput() {
      return { text: retained, truncated };
    },
    diagnostic(value: { severity: "info" | "warn" | "error"; message: string; code?: string }) {
      diagnostics.push(value);
    },
    async details(value: unknown) {
      details = value;
    },
    async agent() {
      return {};
    },
  } as unknown as ToolExecutionApi;
  const context = signal === undefined ? BACKGROUND_CONTEXT : withAbortSignal(signal, BACKGROUND_CONTEXT);
  const result = await tool.execute(request.arguments, api, context);
  if ("sleep" in result || "wait" in result) throw new Error(`${request.tool} parked unexpectedly`);
  return {
    ...result,
    output: result.output ?? [{ type: "text", text: retained }],
    ...(result.details === undefined && details !== undefined ? { details } : {}),
    ...(diagnostics.length === 0
      ? {}
      : { diagnostics: [...diagnostics, ...(result.diagnostics ?? [])] }),
  } as ToolExecutionResult;
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  try {
    const request = JSON.parse(await text(process.stdin)) as ToolRequest;
    process.stdout.write(`${JSON.stringify(await executeToolRequest(request))}\n`);
  } catch (error) {
    process.stderr.write(`${error instanceof Error ? error.message : String(error)}\n`);
    process.exitCode = 1;
  }
}

function retainTail(text: string): string {
  let value = text;
  const buffer = Buffer.from(value);
  if (buffer.length > MAX_OUTPUT_BYTES) {
    value = buffer.subarray(buffer.length - MAX_OUTPUT_BYTES).toString("utf8");
  }
  const lines = value.split("\n");
  if (lines.length > MAX_OUTPUT_LINES) value = lines.slice(-MAX_OUTPUT_LINES).join("\n");
  return value;
}
