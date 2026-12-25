// The page for somebody who uses the keyboard or a screen reader.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { inWords, news } from "../../internal/ui/static/map-panel.js";

const read = (f) => readFileSync(new URL("../../internal/ui/static/" + f, import.meta.url), "utf8");
const page = read("index.html"), css = read("map.css"), app = read("app.js");
const list = JSON.parse(read("fixture.json")).resources;
const m = buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r])));
const named = (name) => everyBuilding(m).find((n) => n.name === name);

test("what is chosen is said in words: name, kind, state, place", () => {
  assert.match(inWords(named("func-reports")), /^func-reports, [^,]+, stopped\. In rg-nimbus-app$/i);
  assert.match(inWords(named("nimbus-public-site")).replace("nimbus-public-site", ""), /public/i, "that anyone can reach it is not only a colour");
  const city = m.empire.children.find((n) => n.cloud === "azure");
  assert.match(inWords(city), new RegExp(`${city.count} resources, 1 failed, 1 being built$`));
  assert.match(inWords(m.empire), /^All clouds, \d+ resources$/);
  assert.equal(inWords(null), "");
  for (const n of m.nodes.values()) assert.doesNotMatch(inWords(n), /undefined|null|NaN/, n.key);
});

test("a choice is told once, and so is going to another cloud with the choice kept", () => {
  const was = { chosen: "a", at: "x" };
  assert.equal(news(was, { chosen: "b", at: "y" }), "b");
  assert.equal(news(was, { chosen: "a", at: "y" }), "y");
  assert.equal(news(was, { chosen: null, at: "y" }), "y");
  assert.equal(news(was, { ...was }), null, "an event elsewhere says nothing");
  assert.equal(news(was, { chosen: null, at: "x" }), null);
});

test("the page has somewhere to say it, and a way past the toolbar", () => {
  assert.match(page, /id="map-said" role="status"/);
  const first = page.slice(page.indexOf("<body>")).match(/<(a|button|input)\b[^>]*>/)[0];
  assert.match(first, /href="#map-overlay"/, "the first stop of the Tab key leads to the map");
});

test("the tabs say which cloud and which view is chosen, and keep the keyboard", () => {
  for (const f of ["renderCloudTabs", "renderViewTabs"]) {
    const body = app.slice(app.indexOf("function " + f), app.indexOf("\n}", app.indexOf("function " + f)));
    assert.match(body, /setAttribute\("aria-pressed"/, f);
    assert.match(body, /if \(wasOn && .*\) b\.focus\(\)/, f);
  }
});

test("a step of the trail is big enough to hit", () => {
  assert.match(css.match(/^\.crumb \{.*$/m)[0], /min-height: 24px; min-width: 24px/);
});

test("the buttons of the bar end where the status begins, at every width", () => {
  // It was a fixed place, and the status is as long as its numbers.
  const rules = [...css.matchAll(/\.mode-world \.canvas-toolbar \{([^}]*)\}/g)].map((r) => r[1]).filter((r) => /right:/.test(r));
  assert.ok(rules.length >= 2);
  for (const r of rules) assert.match(r, /right: (var\(--status-w, 262px\)|0);/, r);
  assert.match(read("world-panels.js"), /setProperty\("--status-w", Math\.ceil\(status\.offsetWidth\)/);
});

test("every material that draws the sky is told whether it is night", () => {
  // A shader with a uniform nobody gives it reads 0: it would stay by day.
  const src = read("world-scene.js");
  const uses = src.split("${SKY}").length - 1, given = (src.match(/uNight: dark|uNight = dark/g) || []).length;
  assert.ok(uses >= 4, `${uses} shaders with the sky`);
  assert.equal(given, uses);
});

test("on a phone everything that is pressed is 44 pixels high", () => {
  const phone = css.slice(css.indexOf("--row: 44px"));
  assert.ok(phone.length < css.length, "the phone's rows are 44 pixels");
  const rule = phone.split("}").filter((r) => r.includes("min-height: var(--row)")).join();
  for (const what of [".btn", ".tab", ".chip", ".toggle", "#tl-close", "#council-close", "#tl-run", "#filter", ".place", ".view"]) assert.ok(rule.includes(what), what);
});
