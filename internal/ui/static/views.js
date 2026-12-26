// The views that can be opened beside Classic, in the order of their buttons.
// This is the only file that knows which there are, and each has ONE line.
//
// To take one out: delete its line here, its view-*.js, and every file that
// begins with its prefix: world- for the 3D view, flat- for the 2D map. Files
// of neither prefix are used by both, or by Classic too. docs/VIEWS.md has the
// whole list, and test/views/remove.mjs takes each of them out of a copy.

export const VIEWS = [];

import { WORLD } from "./view-world.js"; VIEWS.push(WORLD);
import { FLAT } from "./view-flat.js"; VIEWS.push(FLAT);
