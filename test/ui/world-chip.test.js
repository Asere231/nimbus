// A city's banner never hides a resource. Seen from afar it hangs whole. Close
// to a city it is folded to a chip, on ground that no building stands on.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildModel, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutWorld, centreOf } from "../../internal/ui/static/world-layout.js";
import { buildTown } from "../../internal/ui/static/world-town.js";
import { fitView } from "../../internal/ui/static/world-flight.js";
import { worldCamera } from "../../internal/ui/static/world-geo.js";
import { openFrom } from "../../internal/ui/static/world-chip.js";
import { chooseWorldLabels, houseBox, wallsBox } from "../../internal/ui/static/world-labels.js";

const list = JSON.parse(readFileSync(new URL("../../internal/ui/static/fixture.json", import.meta.url))).resources;
const model = layoutWorld(buildModel(new Map(list.map((r) => [r.id.toLowerCase(), r]))));
const land = buildTown(model).heights, measure = (t, role) => t.length * (role === "badge" ? 6 : 7.5);
const houses = everyBuilding(model).filter((n) => !n.absent), cities = model.empire.children.filter((n) => !n.absent);
const DESK = { width: 1440, height: 820, panels: [{ x: 0, y: 0, w: 1440, h: 46 }, { x: 8, y: 696, w: 208, h: 116 }, { x: 706, y: 780, w: 730, h: 34 }] };
const PHONE = { width: 390, height: 844, panels: [{ x: 0, y: 0, w: 390, h: 142 }, { x: 8, y: 740, w: 374, h: 96 }] };
const near = (view, n, share, yaw = 0) => { const c = worldCamera(view, model.world, land), p = centreOf(n); c.x = p.x; c.y = p.y; c.yaw = yaw; c.scale = c.scale * c.dist / 1000; c.settle(); let city = n; while (city.kind !== "city") city = city.parent; const wide = Math.max(city.w, city.h) * 38 * c.scaleAt(1000); c.scale = c.scale * share * view.width / wide; c.settle(); return c; };
const choose = (cam, view, o = {}) => chooseWorldLabels(model, cam, view, { measure, badgeOf: () => "type", titleOf: (n) => "Πανδιδακτήριον, " + n.cloud, shortOf: (n) => n.cloud.toUpperCase(), sees: land.sees, blocked: view.panels, walls: view.panels, ...o });
const over = (a, b) => a && b && a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h;
const walled = [...model.nodes.values()].filter((n) => n.kind === "network" && !n.absent);
const boxes = (cam, view) => [...houses.map((n) => [n, houseBox(n, cam, view)]), ...walled.map((n) => [n, wallsBox(n, cam, view)])].filter(([, b]) => b);

test("close to a city its banner is a small chip, with the number and what is wrong, on every cloud and on a phone", () => {
  assert.deepEqual(cities.map((c) => c.cloud).sort(), ["aws", "azure", "gcp"]);
  for (const view of [DESK, PHONE]) for (const c of cities) for (const share of [0.5, 1, 2]) for (const yaw of [0, 2, 4]) {
    const l = choose(near(view, c, share, yaw), view).find((x) => x.node === c), what = `${c.cloud} at ${share}, turned ${yaw}, ${view.width} wide`;
    assert.ok(l, what + " has no chip"); assert.ok(l.compact, what + " is a whole banner");
    assert.ok(l.w <= 230 && l.h <= 28, `${what}: ${l.w} by ${l.h}`);
    assert.equal(l.count, String(c.count));
    assert.deepEqual(l.pills.map((p) => p.state), [c.failed && "failed", c.starting && "creating"].filter(Boolean));
  }
});

test("neither a chip nor a whole banner covers a resource", () => {
  let looked = 0, chips = 0, whole = 0;
  for (const view of [DESK, PHONE]) for (const c of cities) for (const at of [c, ...houses.filter((n) => n.r && n.r.cloud === c.cloud).filter((_, i) => i % 5 === 0)]) for (const share of [0.12, 0.3, 0.45, 0.8, 1.5, 4]) for (const yaw of [0, 1.6, 3.2, 4.8]) {
    const cam = near(view, at, share, yaw), under = boxes(cam, view);
    for (const l of choose(cam, view)) if (l.big) {
      looked++; if (l.compact) chips++; else whole++;
      const hidden = under.filter(([, b]) => over(l, b)).map(([n]) => n.name);
      assert.deepEqual(hidden, [], `${l.compact ? "chip" : "banner"} of ${l.node.cloud}, ${at.name} at ${share}, turned ${yaw}, ${view.width} wide`);
    }
  }
  assert.ok(walled.some((n) => n.cloud === "gcp"), "a walled network of GCP is among them");
  assert.ok(chips > 300 && whole > 50, `${looked}: ${chips} chips, ${whole} whole`);
});

test("from afar every city has its whole banner", () => {
  for (const [view, room] of [[DESK, { left: 0, right: 0, top: 46, bottom: 40 }], [PHONE, { left: 0, right: 0, top: 142, bottom: 104 }]]) {
    const cam = worldCamera(view, model.world, land); cam.lift = -(room.bottom - 0) / 2; Object.assign(cam, fitView(model, cam, room)); cam.settle();
    const l = choose(cam, view).filter((x) => x.big);
    assert.deepEqual(l.map((x) => [x.node.cloud, Boolean(x.compact)]).sort(), [["aws", false], ["azure", false], ["gcp", false]], view.width + " wide");
  }
});

test("a chip opens to the whole banner, and only the chip itself is there to be clicked", () => {
  let opened = 0;
  for (const view of [DESK, PHONE]) for (const c of cities) for (const yaw of [0, 2, 4]) {
    const cam = near(view, c, 0.6, yaw), shut = choose(cam, view), chip = shut.find((x) => x.node === c), all = choose(cam, view, { opened: c.key }), l = all.find((x) => x.node === c);
    assert.equal(chip.open, undefined);
    assert.deepEqual([l.x, l.y, l.w, l.h], [chip.x, chip.y, chip.w, chip.h], "what is clicked stays as small");
    assert.ok(l.open, "it opens"); opened++;
    const o = l.open;
    assert.ok(o.x >= 0 && o.y >= 0 && o.x + o.w <= view.width && o.y + o.h <= view.height, "whole on the screen");
    assert.ok(!view.panels.some((p) => over(o, p)), "not under a panel"); assert.ok(over(o, chip), "from the chip");
    assert.equal(o.lines[0].text, c.name); assert.equal(o.count, String(c.count));
    assert.deepEqual(o.pills.map((p) => p.text), [c.failed && `${c.failed} failed`, c.starting && `${c.starting} being built`].filter(Boolean));
  }
  assert.equal(opened, 18);
});

test("what is selected is never under a banner, a chip or an open chip, nor is its name", () => {
  let opened = 0;
  for (const view of [DESK, PHONE]) for (const n of houses.filter((n) => n.r)) for (const share of [0.45, 1.5]) for (const yaw of [0, 2.4]) {
    const cam = near(view, n, share, yaw), mine = houseBox(n, cam, view), city = cities.find((c) => c.cloud === n.r.cloud);
    const all = choose(cam, view, { selected: n.key, lit: new Set([n.key]), opened: city.key }), name = all.find((l) => l.node === n);
    assert.ok(name, n.name + " is named");
    for (const l of all) if (l.big) for (const b of [l, l.open]) if (b) { if (b === l.open) opened++; assert.ok(!over(b, mine), `${n.name} under ${l.node.cloud}`); assert.ok(!over(b, name), `the name of ${n.name} under ${l.node.cloud}`); }
  }
  assert.ok(opened > 100, opened + " opened");
});

test("a chip at the edge stays where it is while the camera moves a little", () => {
  let same = 0, all = 0;
  for (const c of cities) {
    const last = new Map(); let was = null;
    for (let i = 0; i < 12; i++) { const cam = near(DESK, c, 1.6, 1 + i * 0.01), l = choose(cam, DESK, { last }).find((x) => x.node === c); if (l.edge) last.set(c.key, { x: l.x, y: l.y }); else last.delete(c.key); if (was && was.edge && l.edge) { all++; if (was.x === l.x && was.y === l.y) same++; } was = l; }
  }
  assert.ok(all === 0 || same / all > 0.8, `${same} of ${all}`);
});

test("an open chip goes to the side where no panel is, and stays shut when there is none", () => {
  const view = { width: 1000, height: 600 }, chip = { x: 400, y: 300, w: 80, h: 26 }, l = { w: 340, h: 58, size: 1 }, right = { x: 490, y: 0, w: 510, h: 600 };
  const o = openFrom(chip, l, view, [right]);
  assert.ok(o && !over(o, right) && over(o, chip), JSON.stringify(o));
  assert.equal(openFrom(chip, l, view, [{ x: 0, y: 0, w: 1000, h: 600 }]), undefined);
  assert.ok(openFrom({ ...chip, x: 8 }, l, { width: 300, height: 600 }, []).w <= 284, "narrower on a narrow screen");
});

test("a network fills the screen as high as the towers at its corners", () => {
  const n = walled.find((x) => x.cloud === "gcp"), cam = near(DESK, n, 0.45), b = wallsBox(n, cam, DESK);
  for (const p of n.poly) { const top = cam.see(p.x * 24, 54, p.y * 24); assert.ok(top.x >= b.x && top.x <= b.x + b.w && top.y >= b.y, "a tower stands out of it"); }
});
