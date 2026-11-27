// One DurableAgent owns the Pi conversation and durable task scheduler for one filesystem agent.
import { randomUUID } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { BACKGROUND_CONTEXT } from "@earendil-works/chord/context";
import type { Models } from "@earendil-works/pi-ai/models";
import type { AssistantMessage, ToolCall } from "@earendil-works/pi-ai";
import {
  AssistantEntry,
  createRegistry,
  defineExtension,
  defineSignal,
  defineTool,
  Harness,
  LiveDoc,
  type DocumentWatch,
  type LiveState,
  type NestedToolSlot,
  section,
  type ModelRef,
  type SignalToken,
  type TaskId,
  type ToolSlot,
} from "@earendil-works/pi-durable";
import { CodingTools } from "@earendil-works/pi-durable/tools";
import { openNodeJsonlStorage } from "@earendil-works/pi-durable/storage/jsonl/node";
import { NodeExecutionEnv } from "@earendil-works/pi-durable/env/node";
import { obj, str, unknown } from "@earendil-works/pi-schema";
import type { AgentConfig, AgentIdentity, JournalEvent } from "./protocol.ts";
import { sessionDir, mountedAgentDir } from "./paths.ts";
import { resolveModelConfig } from "./models.ts";
import { discoverSkills, skillPrompt } from "./skills.ts";
import { type InquiryValue, inquiryText, StateFiles } from "./state-files.ts";

const context = BACKGROUND_CONTEXT;

const Answer = defineSignal({
  name: "reactivefuse.answer",
  version: 2,
  schema: unknown(),
});

type DurableAgentOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly agentId: string;
  readonly identity: AgentIdentity;
  readonly config: AgentConfig;
  readonly models: Models;
  readonly answerPollMs?: number;
};

type InquiryState = {
  pending: InquiryValue | undefined;
};

type ToolCallState = {
  name: string;
  status: ToolSlot["status"];
  argumentsValue: unknown;
  argumentsJson: string;
  output: string | undefined;
  droppedBytes: number | undefined;
  droppedLines: number | undefined;
  details: unknown;
  diagnostics: unknown;
};

export class DurableAgent {
  readonly #options: DurableAgentOptions;
  readonly #stateFiles: StateFiles;
  readonly #harness: Harness;
  readonly #root: Awaited<ReturnType<Harness["root"]>>;
  readonly #answerWatch: ReturnType<typeof setInterval>;
  readonly #liveWatch: DocumentWatch<LiveState>;
  readonly #answers = new Set<string>();
  readonly #toolCalls = new Map<string, ToolCallState>();
  readonly #modelToolCalls = new Map<string, ToolCall>();
  readonly #inquiryState: InquiryState;
  #answerCandidate: { readonly raw: string; readonly seenAt: number } | undefined;
  #active = 0;
  #failed = false;
  #responseText = "";
  #closed = false;

  private constructor(
    options: DurableAgentOptions,
    harness: Harness,
    root: Awaited<ReturnType<Harness["root"]>>,
    liveWatch: DocumentWatch<LiveState>,
    stateFiles: StateFiles,
    inquiryState: InquiryState,
  ) {
    this.#options = options;
    this.#harness = harness;
    this.#root = root;
    this.#liveWatch = liveWatch;
    this.#stateFiles = stateFiles;
    this.#inquiryState = inquiryState;
    this.#answerWatch = setInterval(
      () => void this.#deliverAnswers(),
      options.answerPollMs ?? 250,
    );
    this.#answerWatch.unref();
  }

  static async open(options: DurableAgentOptions): Promise<DurableAgent> {
    const workDir = mountedAgentDir(options.mountRoot, options.agentId);
    const registry = createRegistry();
    const answer = Answer;
    const inquiryState: InquiryState = { pending: undefined };
    const stateFiles = new StateFiles(
      mountedAgentDir(options.mountRoot, options.agentId),
      options.identity,
      options.config,
    );
    const status = await stateFiles.readStatus();
    if (status === "waiting") {
      const restoredInquiry = await stateFiles.readLatestInquiry();
      if (restoredInquiry !== undefined) {
        const created = await stateFiles.writeInquiry(restoredInquiry);
        inquiryState.pending = restoredInquiry;
        if (created) await stateFiles.appendResponse(restoredInquiry);
      }
    }
    const askUser = defineTool({
      name: "ask_user",
      description: "Ask the user a blocking question through the agent inquiries directory",
      parameters: obj({ question: str() }),
      replay: "safe",
      async execute({ question }, api, ctx) {
        const inquiryId = await api.memo("reactivefuse.inquiry", randomUUID(), ctx);
        const state = await api.readSignal(answer, inquiryId, ctx);
        if (state !== undefined && "value" in state) {
          return { output: [{ type: "text", text: answerText(state.value) }] };
        }
        if (state !== undefined) {
          return { output: [{ type: "text", text: "No answer was provided" }], isError: true };
        }
        const inquiry: InquiryValue = {
          type: "inquiry",
          id: inquiryId,
          question,
          taskId: api.taskId,
          createdAt: new Date().toISOString(),
        };
        await stateFiles.writeStatus("waiting", `inquiry ${inquiryId}`);
        const created = await stateFiles.writeInquiry(inquiry);
        inquiryState.pending = inquiry;
        if (created) await stateFiles.appendResponse(inquiry);
        return {
          sleep: {
            checkpoint: { inquiryId },
            signals: [answer.key(inquiryId)],
          },
        };
      },
    });
    const skills = await discoverSkills(workDir, options.config.skills ?? "all");
    registry.install(CodingTools);
    registry.install(
      defineExtension({
        name: "reactivefuse",
        tools: [askUser],
        sections: [
          section(
            "reactivefuse",
            () =>
              `You are executing filesystem agent ${options.agentId}. Work only inside the provided working directory. ` +
              "Reading advertised system skill files outside it is allowed. " +
              "Use ask_user when a human decision is required.",
            { tag: false },
          ),
          ...(skills.length === 0
            ? []
            : [section("skills", () => skillPrompt(skills), { tag: false })]),
        ],
      }),
    );

    const storage = await openNodeJsonlStorage(sessionDir(options.stateRoot, options.agentId), context);
    const harness = await Harness.open(
      storage,
      {
        models: options.models,
        registry,
        env: () => new NodeExecutionEnv({ cwd: workDir }),
        onReport: (report) => {
          process.stderr.write(`[${options.agentId}] durable report: ${report.kind}\n`);
        },
      },
      context,
    );
    const level = thinkingLevel(options.config);
    const root = await harness.root(context, {
      agent: {
        model: modelRef(options.config),
        cwd: workDir,
        ...(level === undefined ? {} : { thinkingLevel: level }),
      },
    });
    harness.resume();
    const liveWatch = await harness.watchDoc(LiveDoc, root.id, context);
    if (liveWatch === undefined) throw new Error("Live document is unavailable");
    return new DurableAgent(options, harness, root, liveWatch, stateFiles, inquiryState);
  }

  startLiveUpdates(): void {
    this.#liveWatch.start(async (call) => {
      if (call.kind !== "value" || call.value === undefined) return;
      const generation = call.value.generation as { readonly message?: AssistantMessage } | undefined;
      const message = generation?.message;
      const text = assistantText(message);
      if (text !== undefined && text !== this.#responseText) {
        this.#responseText = text;
        await this.#stateFiles.writeResponse(text);
      }
      await this.#recordTools(message, call.value.tools, call.value.nestedTools);
      const tools = call.value.tools;
      if (
        this.#inquiryState.pending === undefined &&
        tools?.some((tool) => tool.status === "sleeping" || tool.status === "waiting")
      ) {
        await this.#stateFiles.writeStatus("waiting", "tool waiting");
      }
    });
  }

  async #recordTools(
    message: AssistantMessage | undefined,
    tools: readonly ToolSlot[] | undefined,
    nestedTools: readonly NestedToolSlot[] | undefined,
  ): Promise<void> {
    const modelCalls = new Map<string, ToolCall>();
    for (const part of message?.content ?? []) {
      if (part.type === "toolCall") {
        modelCalls.set(part.id, part);
        this.#modelToolCalls.set(part.id, part);
      }
    }
    if (
      (tools ?? []).some(
        (tool) => !modelCalls.has(tool.callId) && !this.#modelToolCalls.has(tool.callId),
      )
    ) {
      await this.#refreshModelToolCalls();
    }
    for (const tool of tools ?? []) {
      const call = modelCalls.get(tool.callId) ?? this.#modelToolCalls.get(tool.callId);
      await this.#recordToolCall(tool.callId, tool.name, tool.status, {
        argumentsValue: call?.arguments,
        argumentsError: call?.argumentsError,
        taskId: tool.taskId,
        entry: tool.entry,
        unoffered: tool.unoffered,
        output: tool.output,
        droppedBytes: tool.droppedBytes,
        droppedLines: tool.droppedLines,
        details: tool.details,
        diagnostics: tool.diagnostics,
      });
      if (tool.status === "done") this.#modelToolCalls.delete(tool.callId);
    }
    for (const tool of nestedTools ?? []) {
      await this.#recordToolCall(tool.callId, tool.name, tool.status, {
        argumentsValue: tool.arguments,
        taskId: tool.taskId,
        parentCallId: tool.parentCallId,
        parentTaskId: tool.parentTaskId,
        summary: tool.summary,
        output: tool.output,
        droppedBytes: tool.droppedBytes,
        droppedLines: tool.droppedLines,
        details: tool.details,
        diagnostics: tool.diagnostics,
      });
    }
  }

  async #refreshModelToolCalls(): Promise<void> {
    const view = await this.#root.context(context);
    for (const message of view.messages) {
      if (message.role !== "assistant") continue;
      for (const part of message.content) {
        if (part.type === "toolCall") this.#modelToolCalls.set(part.id, part);
      }
    }
  }

  async #recordToolCall(
    callId: string,
    name: string,
    status: ToolSlot["status"],
    value: {
      readonly argumentsValue: unknown;
      readonly argumentsError?: string | undefined;
      readonly taskId?: TaskId | undefined;
      readonly parentCallId?: string | undefined;
      readonly parentTaskId?: TaskId | undefined;
      readonly entry?: number | undefined;
      readonly unoffered?: true | undefined;
      readonly summary?: unknown;
      readonly output?: string | undefined;
      readonly droppedBytes?: number | undefined;
      readonly droppedLines?: number | undefined;
      readonly details?: unknown;
      readonly diagnostics?: unknown;
    },
  ): Promise<void> {
    const previous = this.#toolCalls.get(callId);
    const argumentsJson = value.argumentsValue === undefined ? "" : JSON.stringify(value.argumentsValue);
    const at = new Date().toISOString();
    if (previous === undefined) {
      await this.#stateFiles.appendResponse({
        type: "tool.start",
        callId,
        name,
        status,
        ...(value.taskId === undefined ? {} : { taskId: value.taskId }),
        ...(value.parentCallId === undefined ? {} : { parentCallId: value.parentCallId }),
        ...(value.parentTaskId === undefined ? {} : { parentTaskId: value.parentTaskId }),
        ...(value.argumentsValue === undefined ? {} : { arguments: value.argumentsValue }),
        ...(value.argumentsError === undefined ? {} : { argumentsError: value.argumentsError }),
        ...(value.unoffered === undefined ? {} : { unoffered: true }),
        at,
      });
    } else if (argumentsJson !== previous.argumentsJson && argumentsJson !== "") {
      await this.#stateFiles.appendResponse({
        type: "tool.arguments",
        callId,
        name,
        arguments: value.argumentsValue,
        ...(value.argumentsError === undefined ? {} : { argumentsError: value.argumentsError }),
        at,
      });
    }

    const state: ToolCallState = {
      name,
      status,
      argumentsValue: value.argumentsValue ?? previous?.argumentsValue,
      argumentsJson: argumentsJson === "" ? (previous?.argumentsJson ?? "") : argumentsJson,
      output: value.output ?? previous?.output,
      droppedBytes: value.droppedBytes ?? previous?.droppedBytes,
      droppedLines: value.droppedLines ?? previous?.droppedLines,
      details: value.details ?? previous?.details,
      diagnostics: value.diagnostics ?? previous?.diagnostics,
    };
    const statusChanged = previous !== undefined && status !== previous.status;
    const ended = status === "done" && (previous === undefined || previous.status !== "done");
    if (ended) {
      await this.#stateFiles.appendResponse({
        type: "tool.end",
        callId,
        name,
        status,
        ...(value.taskId === undefined ? {} : { taskId: value.taskId }),
        ...(value.entry === undefined ? {} : { entry: value.entry }),
        ...(value.summary === undefined ? {} : { summary: value.summary }),
        ...(state.output === undefined ? {} : { output: state.output }),
        ...(state.droppedBytes === undefined ? {} : { droppedBytes: state.droppedBytes }),
        ...(state.droppedLines === undefined ? {} : { droppedLines: state.droppedLines }),
        ...(state.details === undefined ? {} : { details: state.details }),
        ...(state.diagnostics === undefined ? {} : { diagnostics: state.diagnostics }),
        at,
      });
    } else if (statusChanged) {
      await this.#stateFiles.appendResponse({
        type: "tool.status",
        callId,
        name,
        status,
        ...(value.taskId === undefined ? {} : { taskId: value.taskId }),
        at,
      });
    }
    this.#toolCalls.set(callId, state);
  }

  async submit(event: JournalEvent): Promise<"done" | "failed"> {
    this.#active += 1;
    await this.#stateFiles.removeDone();
    await this.#stateFiles.writeStatus("running", `${event.kind} ${event.id}`);
    if (event.kind === "prompt" && this.#active === 1) {
      this.#responseText = "";
      await this.#stateFiles.writeResponse("");
    }
    await this.#stateFiles.appendResponse({
      type: "start",
      eventId: event.id,
      kind: event.kind,
      text: event.text ?? "",
      submissionId: undefined,
      at: new Date().toISOString(),
    });
    try {
      const submission = await this.#root.submit(
        { type: "input", content: event.text ?? "", requestId: event.id },
        context,
      );
      const settled = await submission.wait(context);
      if (settled.status !== "done" || settled.answer === undefined) {
        this.#failed = true;
        await this.#stateFiles.appendResponse({
          type: "error",
          eventId: event.id,
          reason: settled.reason,
          detail: settled.detail,
          at: new Date().toISOString(),
        });
        await this.#stateFiles.writeStatus("failed", settled.reason ?? "unanswered");
        return "failed";
      }

      const entry = await this.#root.commit(
        (tx) => tx.entry(AssistantEntry, settled.answer),
        context,
      );
      const text = assistantText(entry?.model?.[0]) ?? this.#responseText;
      this.#responseText = text;
      await this.#stateFiles.writeResponse(text);
      await this.#stateFiles.appendResponse({
        type: "answer",
        eventId: event.id,
        entryId: settled.answer,
        text,
        at: new Date().toISOString(),
      });
      return "done";
    } catch (error) {
      this.#failed = true;
      const message = errorText(error);
      await this.#stateFiles.appendResponse({
        type: "error",
        eventId: event.id,
        reason: "exception",
        detail: message,
        at: new Date().toISOString(),
      });
      await this.#stateFiles.writeStatus("failed", message);
      return "failed";
    } finally {
      this.#active -= 1;
      if (this.#active === 0) {
        if (this.#failed) {
          await this.#stateFiles.writeStatus("failed", "one or more submissions failed");
        } else {
          const usage = await this.#harness.usage(context);
          await this.#stateFiles.writeDone({
            agentId: this.#options.agentId,
            finishedAt: new Date().toISOString(),
            usage,
          });
          await this.#stateFiles.writeStatus("done", "all submissions settled");
        }
      }
    }
  }

  async close(): Promise<void> {
    if (this.#closed) return;
    this.#closed = true;
    clearInterval(this.#answerWatch);
    await this.#liveWatch.stop();
    await this.#harness.close(context);
  }

  async cancel(): Promise<void> {
    await this.#root.abort(context);
  }

  async #deliverAnswers(): Promise<void> {
    const pending = this.#inquiryState.pending;
    if (this.#closed || pending === undefined) return;
    const path = join(mountedAgentDir(this.#options.mountRoot, this.#options.agentId), "inquiry");
    try {
      const raw = (await readFile(path, "utf8")).trim();
      if (raw === "" || raw === inquiryText(pending).trim()) {
        this.#answerCandidate = undefined;
        return;
      }
      const now = Date.now();
      if (this.#answerCandidate?.raw !== raw) {
        this.#answerCandidate = { raw, seenAt: now };
        return;
      }
      if (now - this.#answerCandidate.seenAt < Math.max(50, this.#options.answerPollMs ?? 250)) return;
      const value = parseAnswer(raw);
      const fingerprint = `${pending.id}:${JSON.stringify(value)}`;
      if (this.#answers.has(fingerprint)) return;
      const result = await this.#harness.signal(
        pending.taskId as TaskId,
        Answer as SignalToken<unknown>,
        pending.id,
        value,
        context,
      );
      if (result === "delivered" || result === "duplicate") {
        this.#answers.add(fingerprint);
        await this.#stateFiles.appendResponse({
          type: "inquiry.answer",
          inquiryId: pending.id,
          taskId: pending.taskId,
          value,
          at: new Date().toISOString(),
        });
        await this.#stateFiles.restoreInquiry(pending);
        this.#inquiryState.pending = undefined;
        this.#answerCandidate = undefined;
        await this.#stateFiles.writeStatus("running", `answer ${pending.id}`);
      }
    } catch (error) {
      process.stderr.write(`[${this.#options.agentId}] inquiry answer: ${errorText(error)}\n`);
    }
  }
}

function parseAnswer(value: string): unknown {
  try {
    const parsed = JSON.parse(value) as unknown;
    if (typeof parsed === "object" && parsed !== null) return parsed;
  } catch {
    // Plain text is wrapped below.
  }
  return { text: value };
}

function answerText(value: unknown): string {
  return JSON.stringify(value) ?? String(value);
}

function modelRef(config: AgentConfig): ModelRef {
  return resolveModelConfig(config);
}

function thinkingLevel(config: AgentConfig) {
  const value = config.model?.thinkingLevel;
  if (value === undefined) return undefined;
  if (value === "off" || value === "minimal" || value === "low" || value === "medium" || value === "high" || value === "xhigh" || value === "max") {
    return value;
  }
  throw new Error(`Unsupported thinkingLevel ${value}`);
}

function assistantText(value: unknown): string | undefined {
  if (typeof value !== "object" || value === null || !("content" in value) || !Array.isArray(value.content)) {
    return undefined;
  }
  return value.content
    .flatMap((part) => {
      if (typeof part !== "object" || part === null || !("type" in part) || part.type !== "text") return [];
      return "text" in part && typeof part.text === "string" ? [part.text] : [];
    })
    .join("");
}

function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function isMissing(error: unknown): boolean {
  return error instanceof Error && "code" in error && error.code === "ENOENT";
}
