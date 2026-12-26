# Handoff: the 2D map, improved from the 3D world

Branch `constantinople-2d-improve`, from `main` at e938f7d (2026-12-26). **Nothing of the map
is changed yet.** This is a plan with mock pictures, and it changes direction, so it waits for
Bryan's word. The branch merges only when Bryan approves the finished pictures.

The pictures are in `docs/images/2d-plan`, made by `prototype-2d/run.mjs` from the real models,
the real layout and real resources. They are a prototype on a plain canvas, not the map.

## What is wrong today

Seen in Chrome at 1600 by 900, with the fixture and with 1,033 resources.

- The map gets a little over half of the window. Two bars and two panels take the rest.
- A city is a square on empty desert. Buildings stand far apart on bare paving.
- From far off, 1,033 resources are nine signs that crowd each other and a grey texture.
- Names cover the buildings they name, and at 1,000 resources each other's.

## What is proposed

**The 2D map gets the 3D world's city plan, drawn as inked sprites.** One coast, the Golden
Horn, the avenue, forums, harbours and Hagia Sophia, with every resource in the same place in
both views. The sprites are cast from the 3D models at any angle, so nothing is drawn twice.

| Today | Proposed |
|---|---|
| its own square layout | the 3D layout, which becomes shared |
| half the window | the whole window, panels over it as in 3D |
| buildings from one corner only | cast at 32 turns, so streets may run anywhere |
| flat lines on the ground | curves with a mark at both ends; bundled from far off |
| marks beside a name | a ring for each resource, a column of light for what failed, is being built or is stopped |
| no night | night |

Three things must differ from 3D, and the prototype showed each one:

1. **Plain houses are low and pale.** Nobody can walk round a building here, and at full height
   the houses hid the resources.
2. **The outline gets thinner with distance.** At full strength a far city was a black patch.
3. **A line to a resource group is shown only when one of its ends is chosen.** All at once
   they hid the city.

Kept as they are: the facts, counts and connections (the model is shared), couriers from
recorded requests only, no packets invented, and scenery that is never counted and is named
as scenery in the legend.

What changes for somebody who knows the map: every resource moves once, to where it is in 3D.

## Measured

Radeon, 100% scaling, frame limit on (144 a second at most).

| Resources | 2D today: empire / city / street | Laid out in | 3D today |
|---|---|---|---|
| 1,033 | 144 / 119 / 139 | 1.4 s | 53 / 49 / 74 |
| 5,153 | 66 / 58 / 40 | 1.6 s | 36 / 32 / 46 |
| 10,303 | 35 / 35 / 25 | 1.9 s | 28 / 26 / 31 |

The two larger worlds are the first one repeated under other names. The RTX 3060 gives 2D 144 /
139 / 144 at 1,033.

What the plan needs: about 13,400 sprites for the fixture's empire and 29,400 for 1,033
resources. PixiJS alone moved 30,000 at 71 frames a second on the Radeon, and 100,000 at 22. So
the far view has to be baked into tiles, and only what is near is drawn as single sprites.
Casting took 1 to 2 s for a new zoom, so it goes into a worker or is spread over frames.

Goals: 1,033 resources at 100 or more, 5,000 at 60, 10,000 at 40, and never below today.

## The order of the work

Each step is a commit that passes everything, with a picture looked at.

1. **Share the city plan.** `world-layout.js`, `world-coast.js`, and the parts of
   `world-town.js`, `world-ways.js` and `world-geo.js` that say what stands where become
   `map-*` files. 3D must look exactly as before: compare the ground, camera and names as
   `docs/VIEWS.md` describes. The old square layout goes at the end.
2. **Cast at any angle** (`flat-cast.js`), with the outline by zoom and the low, pale houses.
3. **The scene**: sea, relief, paving, shadows, sprites, baked tiles for far off.
4. **The whole window** (`full: true` in `view-flat.js`), with names, city banners and leader
   lines that cover no resource. Use the 3D rules (`world-labels.js`, `world-chip.js`).
5. **Rings, columns, connections, queue people, wings for scale, night.**
6. **Life**: people, ships, couriers, the flight in. Phone and trackpad.
7. **Prove it**: 1,000, 5,000 and 10,000 resources, `test/map-live/check.mjs` in both views, a
   Terraform apply while it is open, counts against Classic, two reviews.

**The rule of `docs/VIEWS.md` stays.** 2D may not use a `world-*` file, so step 1 comes first.
Run `test/views/remove.mjs` for `world`, `flat` and `both` before the merge.

## Known faults of the prototype

The coast is in steps of two pixels, the lamps at night are far too bright, roofs show too many
ridge lines, shadows are the sprite laid over and not cast, Hagia Sophia is seen from her side
and wants a better turn, and rings from far off fill a quarter with colour. It has no motion and
takes no clicks.

## Before the merge

- Delete `prototype-2d/` and `docs/images/2d-plan/`.
- Bryan looks at the finished pictures: empire, city, district, building, connections, night, phone.
- Not measured by a machine: how a trackpad and a real phone feel. The Mac has not been checked
  since the views were separated.

## To remove a view later

The exact files for 3D only, 2D only and both are in `docs/VIEWS.md`. Step 1 moves files from
`world-` to `map-`, so that list has to be read again after it.
