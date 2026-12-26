// How fast the 3D map is drawn while the camera moves, in a real window without
// the screen's own limit. The floor is 60 pictures a second at 1,000 resources.
//
//   node test/map-live/speed.mjs "http://localhost:4700/?3d"            by day
//   node test/map-live/speed.mjs "http://localhost:4700/?3d" night

import { launch, sleep } from "./chrome.mjs";

const [, , url = "http://localhost:4700/?3d", when = "day", only = "empire,city,street"] = process.argv;
const p = await launch({ width: 1440, height: 820, dpr: 2, headed: true, vsync: false });
try {
  await p.open(url);
  await p.evaluate((night) => { sessionStorage.setItem("nimbus.flown", "1"); localStorage.setItem("nimbus.map", JSON.stringify({ night, arcs: true })); }, when === "night");
  await p.open(url);
  await p.until(() => { const m = window.nimbusMap && window.nimbusMap(); return Boolean(m && m.model && m.cam && !m.touring); }, 30000);
  await sleep(1500);
  // The right button is held and the pointer goes a little way for every picture,
  // so that each is a new view, drawn from the beginning.
  const turning = (ms) => p.evaluate((ms) => new Promise((done) => {
    const el = document.querySelector("#map-overlay"), took = [], from = performance.now(); let last = from, x = 700, way = 3;
    const hand = (type) => el.dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, pointerId: 1, pointerType: "mouse", isPrimary: true, button: type === "pointermove" ? -1 : 2, buttons: type === "pointerup" ? 0 : 2, clientX: x, clientY: 400 }));
    const yaw = window.nimbusMap().cam.yaw; hand("pointerdown");
    const step = () => {
      const now = performance.now(); took.push(now - last); last = now; x += way; if (x > 1000 || x < 400) way = -way; hand("pointermove");
      if (now - from < ms) return requestAnimationFrame(step);
      hand("pointerup"); took.sort((a, b) => a - b);
      done({ fps: Math.round((took.length * 1000) / (now - from)), slowest5: Math.round(1000 / took[Math.floor(took.length * 0.95)]), turned: Math.abs(window.nimbusMap().cam.yaw - yaw) > 0.01 });
    };
    requestAnimationFrame(step);
  }), ms);
  const out = {}; let done = 0;
  for (const [name, clicks] of [["empire", 0], ["city", 5], ["street", 11]]) {
    if (!only.includes(name)) continue;
    if (!clicks) await p.evaluate(() => document.querySelector("#map-fit").click());
    for (let i = 0; i < clicks - done; i++) { await p.evaluate(() => document.querySelector("#map-in").click()); await sleep(120); }
    done = clicks; await sleep(1200); out[name] = { ...(await turning(2500)), scale: await p.evaluate(() => +window.nimbusMap().scale.toFixed(2)) };
  }
  console.log(when, JSON.stringify(out), p.errors.length ? p.errors : "");
} finally { await p.end(); }
