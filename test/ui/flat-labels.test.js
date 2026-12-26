// What can be read on the map at each zoom.

import { test } from "node:test";
import assert from "node:assert/strict";

import { buildModel, tally, everyBuilding } from "../../internal/ui/static/map-model.js";
import { layoutMap, boundsOf, domeOf } from "../../internal/ui/static/flat-layout.js";
import { buildLinks } from "../../internal/ui/static/map-links.js";
import { camera, project, unproject } from "../../internal/ui/static/map-geo.js";
import { chooseLabels, NAME_FROM } from "../../internal/ui/static/flat-labels.js";
import { middle } from "../../internal/ui/static/map-words.js";
import { groundOf, goneAt, stateAt } from "../../internal/ui/static/replay.js";

const SUB = "/subscriptions/s", RG = SUB + "/resourceGroups/rg", NET = RG + "/providers/Microsoft.Network/";
const res = (id, type, body = {}, parentId = RG) => ({ cloud: "azure", id, type, name: id.split("/").pop(), parentId, backing: "state", body });
const stack = (districts, each) => {
  const list = [res(SUB, "Microsoft.Resources/subscriptions", {}, ""), res(RG, "Microsoft.Resources/resourceGroups", {}, SUB),
    res(NET + "virtualNetworks/n", "Microsoft.Network/virtualNetworks")];
  for (let d = 0; d < districts; d++) {
    const s = `${NET}virtualNetworks/n/subnets/subnet-${d}`;
    list.push(res(s, "Microsoft.Network/virtualNetworks/subnets", {}, NET + "virtualNetworks/n"));
    for (let i = 0; i < each; i++) {
      list.push(res(`${NET}networkInterfaces/nic-with-a-long-name-${d}-${i}`, "Microsoft.Network/networkInterfaces",
        { properties: { ipConfigurations: [{ properties: { subnet: { id: s } } }] } }));
    }
  }
  return new Map(list.map((r) => [r.id.toLowerCase(), r]));
};
const measure = (text, role) => text.length * (role === "name" ? 6.6 : 6);
const view = { width: 1200, height: 800 };
const opts = { measure, badgeOf: () => "NIC" };
const at = (model, node, scale) => {
  const cam = camera(view, model.world), b = boundsOf(node);
  cam.x = b.x + b.w / 2; cam.y = b.y + b.h / 2;
  cam.scale = scale || cam.fitScale(b.w, b.h);
  return cam;
};
const apart = (labels) => {
  for (let i = 0; i < labels.length; i++) for (let j = i + 1; j < labels.length; j++) {
    const a = labels[i], b = labels[j];
    assert.ok(a.x + a.w <= b.x + 1e-6 || b.x + b.w <= a.x + 1e-6 || a.y + a.h <= b.y + 1e-6 || b.y + b.h <= a.y + 1e-6,
      `${a.node.name} is written over ${b.node.name}`);
  }
};

test("a network of any number of subnets can be read at some zoom, and nothing overlaps", () => {
  for (const n of [1, 5, 20, 100]) {
    const model = layoutMap(buildModel(stack(n, 3)));
    const net = model.nodes.get((NET + "virtualNetworks/n").toLowerCase());
    const cam = at(model, net);
    const labels = chooseLabels(model, cam, view, opts);
    apart(labels);
    const named = labels.filter((l) => l.node.kind === "district").length;
    // Fitted to the view, the network says how many resources are in it, and
    // its subnets are named or can be zoomed to.
    assert.equal(labels.find((l) => l.node === net).count, String(1 + n * 4));
    if (n <= 20) assert.ok(named >= Math.min(n, 12), `${named} of ${n} subnets named`);
    for (const d of net.children.filter((c) => c.kind === "district").slice(0, 10)) {
      const close = chooseLabels(model, at(model, d), view, opts);
      assert.ok(close.some((l) => l.node === d), d.name + " is not named even when it fills the view");
    }
  }
});

test("at building zoom every building on screen has its name and its badge", () => {
  const model = layoutMap(buildModel(stack(6, 30)));
  for (const scale of [NAME_FROM, 0.7, 1, 1.6]) {
    for (const d of [...model.nodes.values()].filter((n) => n.kind === "district")) {
      const cam = at(model, d, scale), labels = chooseLabels(model, cam, view, opts);
      apart(labels);
      const written = new Set(labels.filter((l) => l.kind === "building").map((l) => l.node.key));
      for (const n of everyBuilding(model)) {
        const b = boundsOf(n), p = cam.toScreen(b.x, b.y);
        const inside = p.x > 0 && p.y > 0 && p.x + b.w * scale < view.width && p.y + b.h * scale < view.height;
        if (inside) assert.ok(written.has(n.key), `${n.name} has no name at ${scale}`);
      }
      for (const l of labels) if (l.kind === "building") assert.ok(l.badge && l.lines[0].text);
    }
  }
});

test("what is selected has its whole name, however crowded it is", () => {
  const model = layoutMap(buildModel(stack(2, 40)));
  for (const n of [...everyBuilding(model)].slice(0, 20)) for (const scale of [0.1, 0.25, 0.35, NAME_FROM, 0.8]) {
    const labels = chooseLabels(model, at(model, n, scale), view, { ...opts, selected: n.key });
    apart(labels);
    assert.equal(labels.find((l) => l.node === n).lines[0].text, n.name);
  }
});

test("a long name keeps its two ends", () => {
  const m = (s) => s.length;
  assert.equal(middle("short", 10, m), "short");
  const a = middle("web-production-eu-west-01", 12, m), b = middle("web-production-eu-west-02", 12, m);
  assert.notEqual(a, b);
  assert.ok(a.startsWith("web-") && a.length <= 12);
});

test("a replay builds on ground that does not move, and counts only what stood", () => {
  const all = [...stack(2, 2).values()];
  const events = all.map((r, i) => ({ kind: "resource", action: "create", cloud: r.cloud, resourceId: r.id, resourceType: r.type, name: r.name, parentId: r.parentId, time: new Date(i).toISOString() }));
  const last = all[all.length - 1];
  events.push({ ...events[events.length - 1], action: "delete" });
  const live = new Map(all.slice(0, -1).map((r) => [r.id.toLowerCase(), r]));
  const ground = groundOf(events, live, []);
  assert.equal(ground.size, all.length, "what was deleted since is still part of the ground");
  const places = new Set();
  for (let n = 0; n <= events.length; n++) {
    const now = stateAt(events, n, live, []);
    const model = layoutMap(buildModel(ground, { present: (k) => now.has(k) }));
    assert.equal(tally(model).total, now.size, "step " + n);
    places.add(JSON.stringify([...model.nodes.values()].filter((x) => x.spot).map((x) => [x.key, x.spot])));
    for (const e of buildLinks(model).edges) assert.ok(now.has(e.from) || !model.nodes.get(e.from).r, "nothing absent is joined");
  }
  assert.equal(places.size, 1, "the ground moved");
  assert.ok(goneAt(events, events.length).has(last.id.toLowerCase()));
  assert.equal(goneAt(events, events.length - 1).size, 0);
});

test("a place that a plan will change says so, and is still clear of the rest", () => {
  const model = layoutMap(buildModel(stack(5, 3)));
  const net = model.nodes.get((NET + "virtualNetworks/n").toLowerCase());
  const plain = chooseLabels(model, at(model, net), view, opts).find((l) => l.node === net);
  const labels = chooseLabels(model, at(model, net), view, { ...opts, markOf: (n) => (n.kind === "network" || n.kind === "district" ? "plan -" : "") });
  apart(labels);
  const l = labels.find((x) => x.node === net);
  assert.equal(l.mark, "plan -");
  assert.ok(l.w > plain.w, "the mark has room of its own");
});

// The city's own corner is off the screen when its network fills the view, and
// its name written over the network would read as the name of something there.
test("a place's name is never written on the ground of a place inside it", () => {
  let looked = 0;
  for (const n of [1, 3, 8]) {
    const model = layoutMap(buildModel(stack(n, 3)));
    for (const place of model.nodes.values()) {
      if (place.building || place.kind === "empire") continue;
      const cam = at(model, place);
      for (const l of chooseLabels(model, cam, view, { ...opts, titleOf: () => "title" })) {
        if (l.kind !== "place") continue;
        const w = cam.toWorld(l.x + l.w / 2, l.y + l.h / 2), g = unproject(w.x, w.y);
        const on = l.node.children.find((c) => !c.building && !c.zone && g.x > c.x && g.x < c.x + c.w && g.y > c.y && g.y < c.y + c.h);
        // A name hangs on its own back corner or on the edge of the view.
        if (l.y > 2 && Math.abs(cam.toScreen(...Object.values(project(l.node.x, l.node.y))).y - l.y - l.h) > 1) assert.ok(!on, l.node.name + " is written on " + (on && on.name));
        looked++;
      }
    }
  }
  assert.ok(looked > 20);
});

test("no name is put under a panel or over the domes of the landmark", () => {
  const panels = [{ x: 0, y: 0, w: 270, h: 500 }, { x: 0, y: 560, w: 270, h: 240 }, { x: 700, y: 740, w: 500, h: 60 }];
  let seen = 0, led = 0;
  for (const n of [2, 9, 30]) {
    const model = layoutMap(buildModel(stack(n, 4))), city = model.empire.children[0];
    for (const place of [city, ...city.children]) for (const k of [0.6, 1, 2]) {
      const cam = at(model, place); cam.scale *= k;
      const b = domeOf(city.landmark), p = cam.toScreen(b.x, b.y), dome = { x: p.x, y: p.y, w: b.w * cam.scale, h: b.h * cam.scale };
      const labels = chooseLabels(model, cam, view, { ...opts, titleOf: () => "a title", blocked: panels });
      apart(labels);
      for (const l of labels) {
        seen++;
        if (l.lead) { led++; assert.ok(l.lead.x >= 0 && l.lead.x <= view.width && l.lead.y >= 0 && l.lead.y <= view.height); }
        for (const o of [...panels, dome]) assert.ok(l.x + l.w <= o.x || o.x + o.w <= l.x || l.y + l.h <= o.y || o.y + o.h <= l.y, `${l.node.name} is hidden, or hides the dome`);
      }
    }
  }
  assert.ok(seen > 60 && led > 0, `${seen} labels, ${led} of them on a line`);
});

test("a place says its address range once there is room for it", () => {
  const model = layoutMap(buildModel(stack(2, 3)));
  const net = model.nodes.get((NET + "virtualNetworks/n").toLowerCase()), rangeOf = (n) => (n === net ? "10.0.0.0/16" : "");
  const label = (scale) => chooseLabels(model, at(model, net, scale), view, { ...opts, rangeOf }).find((l) => l.node === net);
  assert.equal(label(0.6).range, "10.0.0.0/16");
  assert.equal(label(0.12).range, "");
  assert.ok(label(0.6).w > chooseLabels(model, at(model, net, 0.6), view, opts).find((l) => l.node === net).w);
});
