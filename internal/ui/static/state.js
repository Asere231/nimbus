// The one piece of mutable state every module shares. Kept in its own module
// so nothing has to import the entry point (which would be a cycle).

export const state = {
  cloud: "azure",
  mode: "classic",      // or the id of a view in views.js
  view: "topology", // which canvas view is showing: see render.js
  resources: new Map(), // the current cloud's: lowercased id -> resource
  all: new Map(),       // every cloud's, which is what the map shows
  deleted: new Set(),   // ids a delete event named since the map was last built
  rev: 0,               // goes up whenever `all` changes
  selected: null,
  entered: new Set(),   // ids to animate in on next render
  flashed: new Set(),   // ids to flash on next render
  info: null,
  // Replay: when the timeline is driving, this holds the graph as it stood
  // partway through a run, and `current` is the resource the current step
  // touched. `resources` above stays the live store throughout.
  replay: null,
  current: null,
  // The pending plan, pushed in by `nimbus plan-view`: what is about to
  // change, drawn over the graph before it does.
  plan: null,
  queues: new Map(),    // lowercased id -> { ready, held, dead }: messages in each queue now
};

// Whether a view of views.js is open. They are pictures of one thing, and share
// their panels, their choices and their rules.
export const onMap = () => state.mode !== "classic";
