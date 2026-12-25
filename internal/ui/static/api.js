// Every call to the Nimbus server goes through here, which is what makes
// fixture mode possible: with ?fixture in the URL the whole app reads a
// committed JSON file instead of the API, so the visualizer can be opened and
// checked -- in another browser, in light mode, at phone width -- without
// running Terraform, Docker, or even Nimbus itself.

const params = new URLSearchParams(location.search);
export const fixtureMode = params.has("fixture");

let fixturePromise = null;
function fixture() {
  if (!fixturePromise) fixturePromise = fetch("fixture.json").then((r) => r.json());
  return fixturePromise;
}

async function json(url) {
  const res = await fetch(url);
  if (!res.ok) throw new Error(url + ": " + res.status);
  return res.json();
}

export async function getInfo() {
  if (fixtureMode) return (await fixture()).info;
  return json("/api/info");
}

// Whether to include the clusters' own machinery, such as kube-system. The
// server leaves it out of everything unless it is asked for.
let system = false;
export function includeSystem(on) { system = on; }
const query = (params) => {
  const q = new URLSearchParams(params);
  if (system) q.set("system", "1");
  return q.size ? "?" + q : "";
};

export async function getResources(cloud) {
  if (fixtureMode) {
    return (await fixture()).resources.filter((r) => (!cloud || r.cloud === cloud) && (system || !r.system));
  }
  return json("/api/resources" + query(cloud ? { cloud } : {}));
}

export async function getResource(id) {
  if (fixtureMode) {
    const want = id.toLowerCase();
    return (await fixture()).resources.find((r) => r.id.toLowerCase() === want) || null;
  }
  try {
    return await json("/api/resource?id=" + encodeURIComponent(id));
  } catch (_) {
    return null;
  }
}

// getQueues is what every queue holds now. See map-queue.js.
export async function getQueues() {
  if (fixtureMode) return (await fixture()).queues || [];
  try { return await json("/api/queues"); } catch (_) { return null; }
}

export async function reset() {
  if (fixtureMode) return;
  await fetch("/api/reset", { method: "POST" });
}

// Subscribe to the event stream, and get back a function that ends it. In fixture mode the committed events are
// delivered once; they are all in the past, so the app treats them as history
// and fills the activity feed without touching the graph.
export function subscribe({ onEvent, onOpen, onError }) {
  if (fixtureMode) {
    fixture().then((f) => {
      onOpen("fixture");
      for (const e of f.events || []) if (system || !e.system) onEvent(e);
    });
    return () => {};
  }
  const es = new EventSource("/api/events" + query({}));
  es.onopen = () => onOpen("live");
  es.onerror = () => onError();
  es.onmessage = (msg) => onEvent(JSON.parse(msg.data));
  return () => es.close();
}

export async function getBlobs(account, container) {
  if (fixtureMode) {
    const f = await fixture();
    return (f.blobs || {})[account + "/" + container] || [];
  }
  return json(`/api/storage/blobs?account=${encodeURIComponent(account)}&container=${encodeURIComponent(container)}`);
}

export function blobURL(account, container, name) {
  return `/api/storage/blob?account=${encodeURIComponent(account)}&container=${encodeURIComponent(container)}&name=${encodeURIComponent(name)}`;
}

export async function getSecrets(vault) {
  if (fixtureMode) return ((await fixture()).secrets || {})[vault] || [];
  return json("/api/keyvault/secrets?vault=" + encodeURIComponent(vault));
}

export async function getSecret(vault, name) {
  if (fixtureMode) return { value: "(fixture)" };
  return json(`/api/keyvault/secret?vault=${encodeURIComponent(vault)}&name=${encodeURIComponent(name)}`);
}

export async function getRuns() {
  if (fixtureMode) return ((await fixture()).runs || []).map((r) => ({ ...r, events: undefined }));
  return json("/api/runs");
}

export async function getRun(id) {
  if (fixtureMode) return ((await fixture()).runs || []).find((r) => r.id === id) || null;
  try {
    return await json("/api/run" + query({ id }));
  } catch (_) {
    return null;
  }
}

export async function getPlan() {
  if (fixtureMode) return (await fixture()).plan || { changes: [] };
  try {
    return await json("/api/plan");
  } catch (_) {
    return { changes: [] };
  }
}

export async function clearPlan() {
  if (fixtureMode) return;
  await fetch("/api/plan", { method: "DELETE" });
}

// getAccess asks why the current principal can or cannot act on a
// resource. In ?fixture mode the answers come from the fixture, so the
// panel can be looked at with no server at all.
export async function getAccess(id) {
  if (fixtureMode) return ((await fixture()).access || {})[id] || null;
  return json("/api/authz?resource=" + encodeURIComponent(id));
}

// getLogs asks for a workspace's recent lines, optionally one app's. In
// ?fixture mode they come from the fixture, so the panel can be looked at
// with no server.
export async function getLogs(workspace, app) {
  if (fixtureMode) {
    const all = ((await fixture()).logs || {})[workspace] || [];
    return app ? all.filter((l) => l.app === app) : all;
  }
  const q = new URLSearchParams({ workspace });
  if (app) q.set("app", app);
  return json("/api/loganalytics/logs?" + q.toString());
}
