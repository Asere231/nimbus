// The 2D map, as the rest of the page knows it. Everything of its own is in
// the files that begin with flat-.

import * as atlas from "./map-view.js";
import * as layout from "./map-layout.js";
import * as ways from "./map-ways.js";
import { createScene } from "./flat-scene.js";
import { createWorldOverlay } from "./map-overlay.js";
import { flatCamera, fitOver } from "./flat-camera.js";
import { PLOT } from "./map-land.js";
import { arcsOf, strengthOf, shows } from "./map-arcs.js";
import { bundled, farOff } from "./map-bundles.js";

export const FLAT = {
  id: "map", label: "Map", asked: "map", atlas,
  picture: {
    make: createScene, write: createWorldOverlay,
    // The panels lie over it, and `links` is the choice that shows its connections.
    full: true, turns: false, links: "arcs",
    camera: (view, world, town) => flatCamera(view, world, town.heights),
    kit: {
      layout: layout.layoutWorld, boundsOf: layout.boundsOf, centreOf: layout.centreOf, fallen: layout.fallen, within: layout.within,
      ways: ways.buildWays, lane: ways.lane, PLOT, arcsOf, strengthOf, shows, bundled, farOff,
      // It looks down from one corner for good: there is no way round to find,
      // and no flight.
      clearView: () => ({}), frontOf: () => 0, firstView: () => null, flightOver: () => null, fitView: fitOver, sharpener: () => () => ({ ratio: 1, until: 0 }),
    },
  },
};
