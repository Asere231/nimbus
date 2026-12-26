// A real Chrome, driven over its own debugging protocol. No packages: node has
// WebSocket and fetch. Every click, key and turn of the wheel goes in as the
// browser's own input event, so the page is asked what a person would ask it.
//
// They are SIMULATED all the same. How a trackpad feels, and a phone in a hand,
// is for a person to judge.

import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const PLACES = [process.env.CHROME, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/usr/bin/google-chrome", "/usr/bin/chromium", "C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe"];
export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// launch opens a window of its own, with a profile of its own that goes when it
// is closed. `phone` is a touch screen with a phone's size.
export async function launch({ width = 1440, height = 820, dpr = 2, phone = false, headed = false, vsync = true, reduced = false } = {}) {
  const exe = PLACES.find((p) => p && existsSync(p));
  if (!exe) throw new Error("no Chrome found: name one with CHROME=/path/to/chrome");
  const home = mkdtempSync(join(tmpdir(), "nimbus-map-live-"));
  const child = spawn(exe, ["--remote-debugging-port=0", `--user-data-dir=${home}`, "--no-first-run", "--no-default-browser-check", "--disable-background-networking", "--disable-component-update", "--disable-sync", "--disable-renderer-backgrounding", "--disable-backgrounding-occluded-windows", `--window-size=${width},${height + 90}`, ...(headed ? [] : ["--headless=new"]), ...(vsync ? [] : ["--disable-frame-rate-limit", "--disable-gpu-vsync"]), "about:blank"], { stdio: ["ignore", "ignore", "pipe"] });
  const gone = new Promise((r) => child.once("exit", r));
  const end = async () => { child.kill(); await Promise.race([gone, sleep(4000)]); for (let i = 0; i < 10; i++) { try { rmSync(home, { recursive: true, force: true }); return; } catch (_) { await sleep(200); } } };
  try {
    const port = await new Promise((ok, no) => { let said = ""; child.stderr.on("data", (d) => { said += d; const m = said.match(/ws:\/\/127\.0\.0\.1:(\d+)\//); if (m) ok(m[1]); }); gone.then(() => no(new Error("Chrome ended: " + said.slice(-400)))); setTimeout(() => no(new Error("Chrome did not start: " + said.slice(-400))), 20000).unref(); });
    const tab = (await (await fetch(`http://127.0.0.1:${port}/json`)).json()).find((t) => t.type === "page");
    const ws = new WebSocket(tab.webSocketDebuggerUrl);
    await new Promise((ok, no) => { ws.onopen = ok; ws.onerror = no; });
    let id = 0; const waiting = new Map(), errors = [], asked = [], listeners = [];
    ws.onmessage = (m) => {
      const d = JSON.parse(m.data);
      if (d.id) { const w = waiting.get(d.id); waiting.delete(d.id); if (w) d.error ? w.no(new Error(`${w.method}: ${d.error.message}`)) : w.ok(d.result); return; }
      if (d.method === "Runtime.exceptionThrown") errors.push(d.params.exceptionDetails.exception?.description || d.params.exceptionDetails.text);
      if (d.method === "Runtime.consoleAPICalled" && d.params.type === "error") errors.push(d.params.args.map((a) => a.value ?? a.description).join(" "));
      if (d.method === "Log.entryAdded" && d.params.entry.level === "error") errors.push(`${d.params.entry.text} ${d.params.entry.url || ""}`);
      if (d.method === "Network.requestWillBeSent") asked.push(d.params.request.url);
      for (const fn of listeners) fn(d);
    };
    const send = (method, params = {}) => new Promise((ok, no) => { waiting.set(++id, { ok, no, method }); ws.send(JSON.stringify({ id, method, params })); });
    for (const d of ["Page", "Runtime", "Log", "Network"]) await send(d + ".enable");
    await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: dpr, mobile: phone });
    if (phone) await send("Emulation.setTouchEmulationEnabled", { enabled: true, maxTouchPoints: 5 });
    if (reduced) await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
    const mouse = (type, x, y, more = {}) => send("Input.dispatchMouseEvent", { type, x, y, ...more });
    const page = {
      width, height, errors, asked, send, end,
      // evaluate runs a function of the page, with `v` the map's own module.
      async evaluate(fn, ...args) {
        const text = typeof fn === "string" ? fn : `(${fn})(...${JSON.stringify(args)})`;
        const r = await send("Runtime.evaluate", { expression: text, awaitPromise: true, returnByValue: true });
        if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
        return r.result.value;
      },
      async open(url) { const done = new Promise((r) => { const fn = (d) => { if (d.method === "Page.loadEventFired") { listeners.splice(listeners.indexOf(fn), 1); r(); } }; listeners.push(fn); }); await send("Page.navigate", { url }); await Promise.race([done, sleep(20000)]); },
      async until(fn, ms = 15000, ...args) { const end = Date.now() + ms; for (;;) { const v = await page.evaluate(fn, ...args).catch(() => null); if (v) return v; if (Date.now() > end) throw new Error(`not so after ${ms} ms: ${String(fn).slice(0, 160)}`); await sleep(60); } },
      async click(x, y) { if (phone) return page.tap(x, y); await mouse("mouseMoved", x, y); await mouse("mousePressed", x, y, { button: "left", buttons: 1, clickCount: 1 }); await mouse("mouseReleased", x, y, { button: "left", clickCount: 1 }); },
      async tap(x, y) { await send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y }] }); await send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }); },
      async drag(x, y, dx, dy, { button = "left", steps = 12, pause = 12 } = {}) { const buttons = button === "right" ? 2 : 1; await mouse("mouseMoved", x, y); await mouse("mousePressed", x, y, { button, buttons, clickCount: 1 }); for (let i = 1; i <= steps; i++) { await mouse("mouseMoved", x + (dx * i) / steps, y + (dy * i) / steps, { button, buttons }); await sleep(pause); } await mouse("mouseReleased", x + dx, y + dy, { button, clickCount: 1 }); },
      // pinch is two fingers on a touch screen, from one distance to another.
      async pinch(x, y, from, to, steps = 14) { const at = (d) => [{ x: x - d / 2, y, id: 1 }, { x: x + d / 2, y, id: 2 }]; await send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: at(from) }); for (let i = 1; i <= steps; i++) { await send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: at(from + ((to - from) * i) / steps) }); await sleep(12); } await send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] }); },
      wheel: (x, y, deltaY, deltaX = 0, modifiers = 0) => mouse("mouseWheel", x, y, { deltaX, deltaY, modifiers }),
      async key(key, code = key.length === 1 ? "Key" + key.toUpperCase() : key) { const text = key.length === 1 ? key : undefined; await send("Input.dispatchKeyEvent", { type: "keyDown", key, code, text }); await send("Input.dispatchKeyEvent", { type: "keyUp", key, code }); },
      async shot(file, scale = 1) { const r = await send("Page.captureScreenshot", { format: file.endsWith(".jpg") ? "jpeg" : "png", ...(file.endsWith(".jpg") ? { quality: 82 } : {}), ...(scale !== 1 ? { clip: { x: 0, y: 0, width, height, scale } } : {}) }); writeFileSync(file, Buffer.from(r.data, "base64")); return file; },
    };
    return page;
  } catch (err) { await end(); throw err; }
}
