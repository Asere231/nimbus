// The panels over the 3D world: what opens, what makes room for it, and what
// each key does.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { PANELS, toggled, endsReplay, escapes } from "../../internal/ui/static/world-panels.js";

const none = Object.fromEntries(Object.keys(PANELS).map((k) => [k, false]));
const page = readFileSync(new URL("../../internal/ui/static/index.html", import.meta.url), "utf8");

test("every panel has a button on the page and a key of its own, which no other thing uses", () => {
  const keys = Object.values(PANELS).map((p) => p.key);
  assert.equal(new Set([...keys, "h", "/"]).size, keys.length + 2);
  for (const k of Object.keys(PANELS)) assert.ok(page.includes('data-panel="' + k + '"'), k + " has no button");
});

test("the drawer holds one thing at a time, and the rest stays as it was", () => {
  let p = toggled({ ...none, places: true, mini: true }, "activity", true, "wide");
  assert.deepEqual([p.activity, p.places, p.mini], [true, true, true]);
  p = toggled(p, "inspect", true, "wide");
  assert.deepEqual([p.activity, p.inspect, p.places], [false, true, true]);
  p = toggled(p, "legend", true, "wide");
  assert.deepEqual([p.inspect, p.legend], [false, true]);
  p = toggled(p, "legend", false, "wide");
  assert.equal(Object.values(p).filter(Boolean).length, 2);
});

test("on a phone one panel is open at a time, and the small map stays", () => {
  let p = { ...none, mini: true };
  for (const k of Object.keys(PANELS)) if (k !== "mini") { p = toggled(p, k, true, "phone"); assert.deepEqual(Object.keys(p).filter((n) => p[n]).sort(), [k, "mini"].sort()); }
});

test("in a narrow window nothing lies on another, and the list of places stays beside the inspector", () => {
  let p = toggled({ ...none, places: true, mini: true }, "inspect", true, "narrow");
  assert.deepEqual([p.places, p.inspect, p.mini], [true, true, true], "a place chosen from the list does not close the list");
  p = toggled(p, "filters", true, "narrow");
  assert.deepEqual(Object.keys(p).filter((k) => p[k]).sort(), ["filters", "mini"]);
  assert.deepEqual(Object.keys(toggled(p, "replay", true, "narrow")).filter((k) => toggled(p, "replay", true, "narrow")[k]).sort(), ["mini", "replay"]);
  assert.equal(toggled(p, "mini", true, "phone").filters, true, "the small map closes nothing");
});

test("the replay bar has a button that closes it, and nothing holds it open", () => {
  const css = readFileSync(new URL("../../internal/ui/static/map.css", import.meta.url), "utf8");
  assert.match(page, /id="tl-close"[^>]*aria-label="Close the replay/); assert.match(page, /id="council-close"/);
  assert.ok(!/\.replaying\s*\{[^}]*display:\s*block/.test(css), "a run that is playing kept the bar on the page whatever the button said");
});

test("closing the replay goes back to live, and making room for another panel does not", () => {
  const all = { ...none, replay: true, mini: true };
  assert.equal(endsReplay("replay", false), true); assert.equal(endsReplay("replay", true), false); assert.equal(endsReplay("inspect", true), false, "a building chosen in a replay does not end it");
  assert.equal(toggled(all, "inspect", true, "phone").replay, false);
  // Escape closes the replay from the page and from the bar's own controls,
  // and leaves the search box its own Escape.
  assert.equal(escapes({ replay: true }, null), true); assert.equal(escapes({ replay: true }, "timeline"), true); assert.equal(escapes({ replay: true }, "typing"), false); assert.equal(escapes({ replay: false }, null), false);
  assert.equal(escapes({ replay: false }, null, true), true, "a run whose bar made room for something else can still be left");
});

test("on a phone the connections of the 3D world can be put away too", () => {
  // They are there from the start, so the button that hides them must be.
  const sheet = readFileSync(new URL("../../internal/ui/static/map.css", import.meta.url), "utf8");
  assert.match(sheet, /\.mode-world #map-lines \{ display: inline-block; \}/);
});
