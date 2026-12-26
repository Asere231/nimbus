// Every kind of building has a picture on the 2D map.
import { test } from "node:test";
import assert from "node:assert/strict";
import { KINDS } from "../../internal/ui/static/map-kinds.js";
import { pictureNames } from "../../internal/ui/static/flat-art.js";

test("every kind has a picture of its own", () => {
  const drawn = new Set(pictureNames());
  for (const kind of Object.keys(KINDS)) assert.ok(drawn.has(kind), kind + " would be drawn as a plain building");
});
