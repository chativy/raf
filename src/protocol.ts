// Shared JSON-lines protocol between the bridge daemon and one job worker.
export type JournalEvent = {
  readonly id: string;
  readonly kind: "prompt" | "steer" | "answer";
  readonly jobId: string;
  readonly creatorUid: number;
  readonly principalUid: number;
  readonly principalGid: number;
  readonly text?: string;
  readonly textSha256?: string;
  readonly createdAt: string;
};

export type WorkerCommand =
  | { readonly type: "prompt"; readonly event: JournalEvent }
  | { readonly type: "steer"; readonly event: JournalEvent }
  | { readonly type: "stop" };

export type WorkerMessage =
  | { readonly type: "ready"; readonly jobId: string }
  | { readonly type: "log"; readonly level: "info" | "error"; readonly message: string }
  | { readonly type: "settled"; readonly eventId: string; readonly status: "done" | "failed" }
  | { readonly type: "stopped" };

export type WorkerOptions = {
  readonly stateRoot: string;
  readonly mountRoot: string;
  readonly jobId: string;
};

export type JobConfig = {
  readonly stateCommands?: Readonly<Record<string, readonly string[]>>;
  readonly skills?: "all" | "job-only" | "system-only";
  readonly model?: {
    readonly provider: string;
    readonly modelId: string;
    readonly thinkingLevel?: string;
    readonly baseUrl?: string;
    readonly apiKey?: string;
    readonly authToken?: string;
  };
};

export type JobIdentity = {
  readonly path: string;
  readonly uid: number;
  readonly gid: number;
  readonly creatorUid: number;
  readonly creatorJob?: string;
};
