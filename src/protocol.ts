// Shared JSON-lines protocol between the bridge daemon and one agent worker.
export type JournalEvent = {
  readonly id: string;
  readonly kind: "prompt" | "input" | "answer" | "cancel";
  readonly agentId: string;
  readonly creatorUid: number;
  readonly principalUid: number;
  readonly principalGid: number;
  readonly text?: string;
  readonly textSha256?: string;
  readonly inquiryId?: string;
  readonly createdAt: string;
};

export type WorkerCommand =
  | { readonly type: "prompt"; readonly event: JournalEvent }
  | { readonly type: "input"; readonly event: JournalEvent }
  | { readonly type: "answer"; readonly event: JournalEvent }
  | { readonly type: "cancel" }
  | { readonly type: "stop" };

export type WorkerMessage =
  | { readonly type: "ready"; readonly agentId: string }
  | { readonly type: "log"; readonly level: "info" | "error"; readonly message: string }
  | { readonly type: "settled"; readonly eventId: string; readonly status: "done" | "failed" }
  | { readonly type: "stopped" };

export type WorkerOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly agentId: string;
};

export type AgentConfig = {
  readonly stateCommands?: Readonly<Record<string, readonly string[]>>;
  readonly skills?: "all" | "agent-only" | "system-only";
  readonly model?: {
    readonly provider: string;
    readonly modelId: string;
    readonly thinkingLevel?: string;
    readonly baseUrl?: string;
    readonly apiKey?: string;
    readonly authToken?: string;
  };
};

export type AgentIdentity = {
  readonly path: string;
  readonly uid: number;
  readonly gid: number;
  readonly creatorUid: number;
  readonly creatorAgent?: string;
};
