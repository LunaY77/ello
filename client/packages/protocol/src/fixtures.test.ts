import { Ajv } from "ajv";
import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";

const schemaDir = fileURLToPath(new URL("../../../../api/schema/v1/", import.meta.url));
const fixtureDir = fileURLToPath(new URL("../../../../api/fixtures/v1/", import.meta.url));

describe("Python protocol fixtures", () => {
  for (const file of readdirSync(schemaDir).filter((name) => name.endsWith(".schema.json"))) {
    it.each(['', '.typescript'])(`decodes ${file} %s`, (origin) => {
      const name = file.replace(".schema.json", "");
      const schema = JSON.parse(readFileSync(`${schemaDir}/${file}`, "utf8"));
      const fixture = JSON.parse(readFileSync(`${fixtureDir}/${name}${origin}.json`, "utf8"));
      const ajv = new Ajv();
      ajv.addKeyword("discriminator"); // pydantic 的 OpenAPI 注解；oneOf 成员上的 const 已约束判别字段
      const valid = ajv.compile(schema);
      expect(valid(fixture), JSON.stringify(valid.errors)).toBe(true);
      expect(JSON.parse(JSON.stringify(fixture))).toEqual(fixture);
      expect(valid({ ...fixture, unexpected: true })).toBe(false);
    });
  }
});
