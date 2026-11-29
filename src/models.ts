// Production model collections use explicit provider selection.
import { createModels } from "@earendil-works/pi-ai/models";
import { anthropicProvider } from "@earendil-works/pi-ai/providers/anthropic";
import { openaiProvider } from "@earendil-works/pi-ai/providers/openai";
import type { AgentConfig } from "./protocol.ts";

export function resolveModelConfig(config: AgentConfig): {
  provider: string;
  modelId: string;
  baseUrl?: string;
  apiKey?: string;
  authToken?: string;
} {
  const provider =
    config.model?.provider ??
    process.env.RAF_MODEL_PROVIDER ??
    (process.env.ANTHROPIC_MODEL === undefined ? "openai" : "anthropic");
  const modelId =
    config.model?.modelId ?? process.env.RAF_MODEL_ID ?? process.env.ANTHROPIC_MODEL;
  if (modelId === undefined || modelId === "") {
    throw new Error("config.model, RAF_MODEL_ID, or ANTHROPIC_MODEL is required");
  }
  const apiKey = config.model?.apiKey;
  const authToken = config.model?.authToken;
  const baseUrl = config.model?.baseUrl;
  return {
    provider,
    modelId,
    ...(baseUrl === undefined || baseUrl === "" ? {} : { baseUrl }),
    ...(apiKey === undefined || apiKey === "" ? {} : { apiKey }),
    ...(authToken === undefined || authToken === "" ? {} : { authToken }),
  };
}

export type ProductionModelOptions = {
  readonly modelId?: string;
  readonly baseUrl?: string;
  readonly apiKey?: string;
  readonly authToken?: string;
};

export function createProductionModels(provider: string, options: ProductionModelOptions = {}) {
  const models = createModels();
  switch (provider) {
    case "anthropic": {
      const base = anthropicProvider();
      const baseUrl = options.baseUrl ?? process.env.ANTHROPIC_BASE_URL;
      const modelId = options.modelId ?? process.env.ANTHROPIC_MODEL;
      if (baseUrl === undefined && modelId === undefined) {
        models.setProvider(base);
        return models;
      }
      const catalog = base.getModels();
      // Custom-compatible endpoints may reject newer Anthropic-only request fields.
      const template =
        catalog.find((candidate) => candidate.id === modelId) ??
        catalog.find((candidate) => candidate.id === "claude-sonnet-4-5") ??
        catalog[0];
      if (template === undefined) throw new Error("Anthropic provider has no model template");
      const custom = {
        ...template,
        id: modelId ?? template.id,
        name: modelId ?? template.name,
        provider: "anthropic",
        ...(baseUrl === undefined ? {} : { baseUrl }),
      };
      const authToken = options.authToken === "" ? undefined : options.authToken;
      const apiKey = options.apiKey === "" ? undefined : options.apiKey;
      const auth =
        base.auth.apiKey === undefined
          ? base.auth
          : authToken !== undefined
            ? {
                ...base.auth,
                apiKey: {
                  ...base.auth.apiKey,
                  check: async () => ({ source: "config.json", type: "api_key" as const }),
                  resolve: async () => ({
                    auth: { headers: { Authorization: `Bearer ${authToken}` } },
                    source: "config.json",
                  }),
                },
              }
            : apiKey !== undefined
              ? {
                  ...base.auth,
                  apiKey: {
                    ...base.auth.apiKey,
                    check: async () => ({ source: "config.json", type: "api_key" as const }),
                    resolve: async () => ({ auth: { apiKey }, source: "config.json" }),
                  },
                }
              : base.auth;
      models.setProvider({
        ...base,
        auth,
        ...(baseUrl === undefined ? {} : { baseUrl }),
        getModels: () => [custom],
      });
      return models;
    }
    case "openai":
      models.setProvider(openaiProvider());
      return models;
    default:
      throw new Error(`Unsupported model provider: ${provider}`);
  }
}
