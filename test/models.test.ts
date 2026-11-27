import assert from "node:assert/strict";
import test from "node:test";
import { createProductionModels, resolveModelConfig } from "../src/models.ts";

test("Anthropic-compatible base URL and custom model ID override the catalog", () => {
  const previous = {
    baseUrl: process.env.ANTHROPIC_BASE_URL,
    model: process.env.ANTHROPIC_MODEL,
  };
  process.env.ANTHROPIC_BASE_URL = "https://example.invalid/anthropic";
  process.env.ANTHROPIC_MODEL = "custom-model";
  try {
    const models = createProductionModels("anthropic");
    assert.equal(models.getProvider("anthropic")?.baseUrl, "https://example.invalid/anthropic");
    assert.equal(models.getModel("anthropic", "custom-model")?.id, "custom-model");
  } finally {
    restore("ANTHROPIC_BASE_URL", previous.baseUrl);
    restore("ANTHROPIC_MODEL", previous.model);
  }
});

test("an empty config resolves the Anthropic-compatible model from the environment", () => {
  const previous = {
    provider: process.env.REACTIVEFUSE_MODEL_PROVIDER,
    model: process.env.REACTIVEFUSE_MODEL_ID,
    anthropic: process.env.ANTHROPIC_MODEL,
  };
  delete process.env.REACTIVEFUSE_MODEL_PROVIDER;
  delete process.env.REACTIVEFUSE_MODEL_ID;
  process.env.ANTHROPIC_MODEL = "gateway-model";
  try {
    assert.deepEqual(resolveModelConfig({}), {
      provider: "anthropic",
      modelId: "gateway-model",
    });
  } finally {
    restore("REACTIVEFUSE_MODEL_PROVIDER", previous.provider);
    restore("REACTIVEFUSE_MODEL_ID", previous.model);
    restore("ANTHROPIC_MODEL", previous.anthropic);
  }
});

test("a config API key overrides ambient Anthropic credentials", async () => {
  const models = createProductionModels("anthropic", {
    modelId: "custom-model",
    apiKey: "config-key",
  });
  const auth = await models.getAuth("anthropic");
  assert.equal(auth?.source, "config.json");
  assert.equal(auth?.auth.apiKey, "config-key");
  assert.deepEqual(resolveModelConfig({
    model: { provider: "anthropic", modelId: "custom-model", apiKey: "config-key" },
  }), {
    provider: "anthropic",
    modelId: "custom-model",
    apiKey: "config-key",
  });
});

test("config supplies the gateway URL, model, and bearer token without environment", async () => {
  const previous = {
    baseUrl: process.env.ANTHROPIC_BASE_URL,
    model: process.env.ANTHROPIC_MODEL,
    token: process.env.ANTHROPIC_AUTH_TOKEN,
  };
  delete process.env.ANTHROPIC_BASE_URL;
  delete process.env.ANTHROPIC_MODEL;
  delete process.env.ANTHROPIC_AUTH_TOKEN;
  try {
    const model = resolveModelConfig({
      model: {
        provider: "anthropic",
        modelId: "gateway-model",
        baseUrl: "https://gateway.invalid",
        authToken: "config-token",
      },
    });
    assert.deepEqual(model, {
      provider: "anthropic",
      modelId: "gateway-model",
      baseUrl: "https://gateway.invalid",
      authToken: "config-token",
    });
    const models = createProductionModels(model.provider, model);
    assert.equal(models.getProvider("anthropic")?.baseUrl, "https://gateway.invalid");
    const auth = await models.getAuth("anthropic");
    assert.equal(auth?.source, "config.json");
    assert.equal(auth?.auth.headers?.Authorization, "Bearer config-token");
  } finally {
    restore("ANTHROPIC_BASE_URL", previous.baseUrl);
    restore("ANTHROPIC_MODEL", previous.model);
    restore("ANTHROPIC_AUTH_TOKEN", previous.token);
  }
});

function restore(name: string, value: string | undefined): void {
  if (value === undefined) delete process.env[name];
  else process.env[name] = value;
}
