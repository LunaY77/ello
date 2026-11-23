import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";

const manifest = JSON.parse(await readFile(new URL("./package.json", import.meta.url), "utf8"));
const { agent, connect } = await import(new URL(manifest.magpie.agent, import.meta.url));

const gateway = { url: "http://localhost:2345", v1: "http://localhost:2345/v1", key: "test-only" };
const basic = { id: "demo/basic", name: "Basic", context: 0, output: 0, images: false };
const vision = {
  id: "demo/vision", name: "Vision", context: 128000, output: 8192, images: true,
  efforts: ["low", "high"], pricing: { prompt: "0.00001" }, native_endpoints: ["/v1/responses"],
};
const input = {
  gateway, model: vision, models: [basic, vision],
  decisionModels: [{ id: "demo/router", name: "Router", provider: "demo", endpoints: ["/v1/decisions"] }],
  agent: { id: "ello", config: "/example/.ello/models.json" },
};

test("清单入口声明 Ello 的配置文件和默认模型键", () => {
  assert.deepEqual(agent, {
    id: "ello", name: "Ello", config: "~/.ello/models.json", format: "json", model: "default", prefix: "",
  });
});

test("合并后仅覆盖四个托管键，保留模型顺序、零限额和推理档位", () => {
  const patch = connect(input);
  assert.equal(Object.hasOwn(patch, agent.model), false);
  const original = { default: "old", models: [], note: "保留" };
  assert.deepEqual({ ...original, ...patch, [agent.model]: agent.prefix + input.model.id }, {
    note: "保留", default: "demo/vision", base_url: "http://localhost:2345/v1", api_key: "test-only",
    models: [
      { ...basic, efforts: [] },
      { id: "demo/vision", name: "Vision", context: 128000, output: 8192, images: true, efforts: ["low", "high"] },
    ],
  });
});

test("目录为空时不把所选模型或决策模型补入列表", () => {
  assert.deepEqual(connect({ ...input, models: null }).models, []);
});
