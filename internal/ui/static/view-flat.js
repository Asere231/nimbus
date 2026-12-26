// The 2D map, as the rest of the page knows it. Everything of its own is in
// the files that begin with flat-.

import * as atlas from "./map-view.js";
import * as layout from "./flat-layout.js";
import * as ways from "./flat-ways.js";
import { createScene } from "./flat-scene.js";
import { createOverlay } from "./flat-overlay.js";
import { camera } from "./map-geo.js";

export const FLAT = {
  id: "map", label: "Map", asked: "map", atlas,
  picture: {
    make: createScene, write: createOverlay,
    full: false, links: "lines",
    camera: (view, world) => camera(view, world),
    kit: {
      layout: layout.layoutMap, boundsOf: layout.boundsOf, centreOf: layout.centreOf, fallen: layout.fallen, domeOf: layout.domeOf,
      within: (n, x, y) => x >= n.x && x < n.x + n.w && y >= n.y && y < n.y + n.h,
      ways: ways.buildWays, lane: ways.lane,
    },
  },
};
