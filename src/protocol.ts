// Shared RAF event and agent configuration types.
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
