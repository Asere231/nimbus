# Handoff: the 2D map, the same city as 3D

Branch `constantinople-2d-improve`, from `main` at e938f7d. Bryan approved the direction on
2026-12-26 and it is built. **It is not merged.** Three things are open:

1. Bryan chooses how names behave with many resources (below).
2. Bryan approves the finished pictures, in `docs/images/2d-plan`.
3. Somebody checks it on the Mac, with a trackpad, and on a real phone.

## What is built

- The city plan of 3D is shared (`map-layout.js`, `map-coast.js`, `map-town.js`, `map-ways.js`,
  `map-land.js`), so a resource stands in the same place in both. The old square layout is gone.
- `flat-worker.js` paints the city off the page in squares of 512 pixels, like a street map on
  the web. `flat-scene.js` only moves the squares, and draws what is alive or chosen.
- Buildings are pictures of the 3D models (`flat-cast.js`), at every angle a street has.
- The whole window, rings, columns, curved connections, night, ships, people, riders, replay.
- The faults of the mock are gone: the lamps are small, the coast is smooth, and Hagia Sophia
  is seen from three quarters.

## Names: three options, and the one I recommend

The pictures are in `docs/images/2d-plan/labels`, with 1,033, 5,153 and 10,303 resources. They
are drawn over the real map by `prototype-2d/labels.js`. The map itself still has its old names.

| | How it works | Good | Bad |
|---|---|---|---|
| A, names by rank | important names first, the rest left out | simple; best close up | at 10,000 most quarters have no name, and nothing says so |
| **B, counts that open** | names that are too close become one, with a count | nothing is lost at any size | one more step to reach a name |
| C, lists at the edge | names in lists at the sides, with lines | buildings stay clear | the lines cross the map; worst on a phone |

**Recommended: B, with A close up.** A name is shown when there is room for it, and only what
does not fit becomes a count. In detail:

- Order: the chosen one and what it is joined to, then failed, then being built, then cities,
  networks, quarters and buildings.
- What failed is always named or counted. Columns that stand close become one, with a count.
- Lines from a name to its building only for the chosen one. Pointing or searching shows a name.
- Names are placed once for each step of the zoom, and not again while the map is dragged. So
  they do not jump, and the largest cost with 10,000 resources goes away.

Where the ideas are from: [Mapbox](https://docs.mapbox.com/help/dive-deeper/optimize-map-label-placement/)
and [Google Maps](https://developers.google.com/maps/documentation/javascript/examples/marker-collision-management)
for order and collisions, [Supercluster](https://blog.mapbox.com/clustering-millions-of-points-on-a-map-with-supercluster-272046ec5c97)
for counts, and [Been, Daiches and Yap](https://cs.nyu.edu/visual/home/pub/infovis06.pdf) for names that never jump.

`scene.lead()` in `flat-scene.js` says which columns stand for others. Only the mock calls it
until a choice is made.

## Measured

AMD Radeon, 1920 by 950, screen limit 144 a second.

| Resources | Empire / city / street, before | Now | Opens in, before | Now |
|---|---|---|---|---|
| 1,033 | 144 / 119 / 139 | 144 / 144 / 144 | 1.4 s | 1.2 s |
| 5,153 | 66 / 58 / 40 | 87 / 81 / 144 | 1.6 s | 3.1 s |
| 10,303 | 35 / 35 / 25 | 47 / 49 / 138 | 1.9 s | 5.6 s |

The larger worlds are the first one repeated. Not measured: a trackpad, a real phone, the Mac.

## Improvements left, best first

| | Improvement | Cost | Risk | Frames |
|---|---|---|---|---|
| 1 | Names by the chosen option | 1 day | medium | better at 5,000 and more: choosing names is the main cost |
| 2 | Columns merged from far off | with 1 | low | small gain |
| 3 | Opening faster at 5,000 and more: the shared layout is most of it | half a day to 1 day | medium, 3D uses it too | none, but opens sooner |
| 4 | Connections between quarters as one line with a count at 10,000 | half a day | low | small gain |
| 5 | A plain wide city less uniform: more gardens and squares | half a day | low | none |

The costs are estimates for a person.

## Checked

- Every resource of the fixture clicked in a real Chrome, in both views: nothing wrong.
- Terraform `aws-serverless`: apply, an empty plan and destroy while the map was open.
- Switching between 3D, Map and Classic, replay, and the clouds' buttons: no browser errors.
- 3D against `main`, three pictures: the same, pixel for pixel.
- 3D, 2D and both deleted in a copy (`test/views/remove.mjs`): tests pass and it builds.

## Before the merge

- Delete `prototype-2d/` and `docs/images/2d-plan/`.
- Run the checks above again after the names are built.
