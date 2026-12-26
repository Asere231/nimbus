// The 3D world, as the rest of the page knows it. Everything of its own is in
// the files that begin with world-.

import * as atlas from "./map-view.js";
import * as layout from "./map-layout.js";
import * as ways from "./map-ways.js";
import { createWorldScene } from "./world-scene.js";
import { createWorldOverlay } from "./map-overlay.js";
import { worldCamera, clearView, BEFORE, FLY_TILTS } from "./world-geo.js";
import { PLOT } from "./map-land.js";
import { frontOf } from "./map-town.js";
import { firstView, fitView, flightOver, along, FLIGHT_MS } from "./world-flight.js";
import { arcsOf, strengthOf, shows } from "./map-arcs.js";
import { bundled, farOff } from "./map-bundles.js";
import { sharpener } from "./world-sharp.js";

export const WORLD = {
  id: "world", label: "3D", asked: "3d", atlas,
  picture: {
    make: createWorldScene, write: createWorldOverlay,
    // The panels lie over it, and `links` is the choice that shows its connections.
    full: true, links: "arcs",
    camera: (view, world, town) => worldCamera(view, world, town.heights),
    kit: {
      layout: layout.layoutWorld, boundsOf: layout.boundsOf, centreOf: layout.centreOf, fallen: layout.fallen, within: layout.within,
      ways: ways.buildWays, lane: ways.lane,
      clearView, BEFORE, FLY_TILTS, PLOT, frontOf, firstView, fitView, flightOver, along, FLIGHT_MS, arcsOf, strengthOf, shows, bundled, farOff, sharpener,
    },
  },
};
