// Whose a file is, its first word says, and nothing of one view is used by
// another or by what both share. That is what lets a view be taken out
// (docs/VIEWS.md) and leaves the rest as it was.

import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readFileSync, readdirSync } from "node:fs";

// The page's modules look at the page as they are read. This is all they ask.
globalThis.location ??= { search: "" };
globalThis.window ??= { matchMedia: () => ({ matches: false, addEventListener() {} }), addEventListener() {} };
globalThis.document ??= { querySelector: () => null, querySelectorAll: () => [], addEventListener() {}, documentElement: {} };
const { VIEWS } = await import("../../internal/ui/static/views.js");

const at = new URL("../../internal/ui/static/", import.meta.url), here = new URL("./", import.meta.url);
const read = (f, dir = at) => readFileSync(new URL(f, dir), "utf8").replace(/\r/g, "");
const files = readdirSync(at).filter((f) => f.endsWith(".js"));

// ownerOf is the view a file belongs to, "atlas" for what the views share, and
// "core" for what Classic and the page need too.
export const ownerOf = (f) => {
  const m = /^(?:view-)?(world|flat)[-.]/.exec(f);
  return m ? m[1] : /^(map|art)-/.test(f) ? "atlas" : f === "views.js" ? "registry" : "core";
};
export const importsOf = (src) => [...src.matchAll(/(?:\bfrom\s+|\bimport\s*\(?\s*|\bnew URL\(\s*)"\.\/([^"]+)"/g)].map((m) => m[1]);
const MAY = { core: ["core"], atlas: ["core", "atlas"], world: ["core", "atlas", "world"], flat: ["core", "atlas", "flat"], registry: ["world", "flat"] };

test("the names say whose a file is", () => {
  assert.deepEqual(["world-geo.js", "view-world.js", "flat-art.js", "view-flat.js", "map-view.js", "art-mesh.js", "app.js", "views.js"].map(ownerOf), ["world", "world", "flat", "flat", "atlas", "atlas", "core", "registry"]);
  assert.deepEqual(importsOf('import { a } from "./x.js";\nconst y = await import("./vendor/z.js"); import * as q from "./w.js"; VIEWS.push(q);'), ["x.js", "vendor/z.js", "w.js"]);
});

test("no view uses another, and what they share uses none", () => {
  let looked = 0;
  for (const f of files) for (const i of importsOf(read(f))) {
    if (i.startsWith("vendor/")) continue;
    const from = ownerOf(f), to = ownerOf(i); looked++;
    // The page plugs the views in, by the one file that lists them.
    if (f === "app.js" && to === "registry") continue;
    assert.ok(MAY[from].includes(to), `${f} (${from}) uses ${i} (${to})`);
  }
  assert.ok(looked > files.length, "only " + looked);
});

test("a library is one view's, and is loaded only when that view is opened", () => {
  for (const v of (existsSync(new URL("vendor/", at)) ? readdirSync(new URL("vendor/", at)) : []).filter((f) => f.endsWith(".js"))) {
    const users = files.filter((f) => read(f).includes("vendor/" + v));
    assert.equal(new Set(users.map(ownerOf)).size, 1, `${v} is used by ${users}`);
    for (const f of users) assert.match(read(f), new RegExp(`await import\\("\\./vendor/${v.replace(/\./g, "\\.")}"\\)`));
  }
});

test("each view has one line in the list, and its own name, button and address", () => {
  const lines = read("views.js").split("\n").filter((l) => l.startsWith("import "));
  assert.equal(lines.length, VIEWS.length);
  for (const l of lines) assert.match(l, /^import \{ (\w+) \} from "\.\/view-\w+\.js"; VIEWS\.push\(\1\);$/);
  for (const k of ["id", "label", "asked"]) assert.equal(new Set(VIEWS.map((v) => v[k])).size, VIEWS.length, k);
  for (const v of VIEWS) assert.ok(v.id !== "classic" && v.picture.make && v.picture.write && v.picture.camera && v.picture.kit.layout, v.id);
  const page = read("index.html"); assert.ok(!page.includes("data-mode"), "a button for a view belongs to the list");
});

test("a test is about one view, or about neither", () => {
  for (const f of readdirSync(here).filter((x) => x.endsWith(".test.js") && x !== "views.test.js")) {
    const own = ownerOf(f.replace(".test", ""));
    const uses = new Set([...read(f, here).matchAll(/(?:internal\/ui\/static\/|")([\w-]+\.js)"/g)].map((m) => ownerOf(m[1])).filter((o) => o === "world" || o === "flat"));
    for (const u of uses) assert.equal(own, u, `${f} is about ${own} and uses the ${u} view`);
  }
});

test("every library asks for the strong graphics card", () => {
  for (const f of files.filter((x) => /new \w+\.(WebGLRenderer|Application)\(/.test(read(x)))) assert.match(read(f), /powerPreference: "high-performance"/, f);
});
