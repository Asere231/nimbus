// The 3D world by night.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

test("every material that draws the sky is told whether it is night", () => {
  // A shader with a uniform nobody gives it reads 0: it would stay by day.
  const src = readFileSync(new URL("../../internal/ui/static/world-scene.js", import.meta.url), "utf8");
  const uses = src.split("${SKY}").length - 1, given = (src.match(/uNight: dark|uNight = dark/g) || []).length;
  assert.ok(uses >= 4, `${uses} shaders with the sky`);
  assert.equal(given, uses);
});
