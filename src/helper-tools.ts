// Coding tools route file and shell work through a temporary agent-identity process.
import type { Context } from "@earendil-works/chord/context";
import {
  defineExtension,
  type ToolExecutionApi,
  type ToolExecutionResult,
  type ToolRegistration,
} from "@earendil-works/pi-durable";
import { CodingTools } from "@earendil-works/pi-durable/tools";
import { runAgentHelper } from "./helper-runner.ts";
import { executeToolRequest } from "./tool-runner.ts";

export type HelperToolOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly agentId: string;
  readonly cwd: string;
  readonly execPath?: string;
  readonly nodePath?: string;
  readonly workerPath?: string;
};

export function createHelperCodingTools(options: HelperToolOptions) {
  const tools = (CodingTools.tools as readonly ToolRegistration[]).map((tool) => ({
    ...tool,
    executionMode: "sequential" as const,
    execute: async (
      argumentsValue: unknown,
      api: ToolExecutionApi,
      context: Context,
    ) => {
      const result = await executeHelperTool(
        options,
        tool.name,
        argumentsValue as Record<string, unknown>,
        context.abortSignal,
      );
      const content = result.output;
      if (content === undefined || !content.every((part) => part.type === "text")) return result;
      api.output(content.map((part) => part.text).join(""));
      const { output: _output, ...withoutOutput } = result;
      return withoutOutput;
    },
  }));
  return defineExtension({ name: "coding-tools", tools });
}

async function executeHelperTool(
  options: HelperToolOptions,
  tool: string,
  argumentsValue: Record<string, unknown>,
  signal: AbortSignal | undefined,
): Promise<ToolExecutionResult> {
  const request = { tool, arguments: argumentsValue, cwd: options.cwd };
  if (options.execPath === undefined || options.nodePath === undefined || options.workerPath === undefined) {
    return executeToolRequest(request);
  }
  return runAgentHelper<ToolExecutionResult>(
    {
      stateRoot: options.stateRoot,
      mountRoot: options.mountRoot,
      agentId: options.agentId,
      execPath: options.execPath,
      nodePath: options.nodePath,
      workerPath: options.workerPath,
      cwd: options.cwd,
    },
    request,
    signal,
  );
}
