# Handoff: Constantinople in 3D

Written 2026-12-24 on Windows, after the fourth round ("fix"). Branch `constantinople-3d`, made from
`constantinople` (the 2D map, itself unmerged). Worktree
`C:\Users\Bryan\Desktop\nimbus-constantinople-3d`. Main and the 2D branch are
unchanged.

## Where it stands

Four rounds are built. The first made the world; Bryan's verdict was "3D better
but misses grandiose wow effect, scale still small, model village on table".
The second round was about scale, density, light and camera. The third gives the
world the whole window and a city and coast without a grid. The fourth fixes what
he met when he used it. His test for all:
**would this pass as a real city in a game?** Bryan has to judge the pictures.
**Nothing is merged, and nothing may be until he has approved them AND a Mac
check has passed.** If he says no, delete the branch and its worktree.

The page has three views, **3D, Map, Classic**, and opens in 3D on this branch.
The choice is kept in `localStorage` under `nimbus.view`. `?3d`, `?map` and
`?classic` open one directly.

## What the fourth round did

Bryan tried the third round and named five things.

- **The replay can be closed**: an X on its bar and on the council, Escape, the
  button and the T key. All go back to live and are remembered as closed. The bar
  had stayed because a style rule held it open while a run played. Opening
  another panel does not end a replay. With nothing to replay the button is not
  there.
- **Cities no longer vanish.** Two causes, both found live:
  - The server keeps the last 1,000 events when it runs without `--persist`, and
    requests are events. After about a thousand calls the creation of the cities
    had gone out of that record, so a replay began with an empty world.
    `startOf` in `replay.js` now adds what the live store knows to be older than
    the run, and every cloud's root. This helps the 2D map and Classic too.
  - `Reset` deleted the subscription, the account and the project, and nothing
    made them again before a restart. `core.Store.OnReset` puts them back.
- **Connections fly** (`world-arcs.js`): ribbons from roof to roof, over what
  stands between, as wide on the screen from anywhere, with an arrow and a banner
  that says the kind and the state. All are on from the start; the button "All
  connections" puts them away, and the choice is kept. With something selected
  its own are bright and the rest faint. A ribbon that only names the place a
  resource stands in shows when one of the two is selected. **Riders still go by
  the streets.** The colours, dashes and words are the 2D map's.
- **A resource is told from scenery** (`world-glow.js`): a ring of light round its
  foot, blue for Azure, amber for AWS, green for Google Cloud, red when it has
  failed, grey when it is stopped. From high up it shows through the roofs.
  Plain houses are duller. The legend shows each.
- **More room**: a street round every plot inside a quarter (38 m from one
  resource to the next, before 30 m on average) and at least 36 m between
  quarters (before 23 m). The plain houses there are broader, so it is as full.
  A city's size goes in steps, and everything in it moves on a step: 3 times or
  fewer in 24 new resources, by a test.

## What the third round did

- **The world fills the window**: 95% of it is free on a desktop (goal 85%) and
  83% on a 390 by 844 phone (goal 80%). One slim bar on top; Places, Filters,
  Activity, Inspector, Legend, the small map and Replay lie over the world and
  open and close with a button or a key (O V A I L M T, and H for all). What was
  open is remembered under `nimbus.panels`. Choosing something opens the
  Inspector. What is on the right shares one place; below 1,300 pixels Filters
  and Replay also close what they would cover; on a phone one is open at a time.
- **A layout of its own** (`world-layout.js`). Cities are round and uneven, on a
  winding coast with a Golden Horn, a Bosporus, cliffs and harbours. Quarters lie
  at angles, streets bend, and real quarters stay straight inside. Cities are
  about twice as far apart. The seven modules of the 2D map are byte for byte
  those of the 2D branch.
- **Country roads** join the cities. They are scenery and the legend says so.
- **Look**: stained brick, mossy roofs, bare plaster, uneven lamplight, sparks
  on the sea, one sky for haze, sea and horizon, better people, more goods, carts,
  lamps, boats and banners.
- **Labels**: larger plaques with the Greek and the real name, banners on
  connections, carved-looking names for forums, avenue and waters. Fewer at once,
  fading with distance, never over Hagia Sophia or what is selected.
- **A change shows at once.** A single new resource used to wait up to 7 s for
  the next rebuild. The land is kept while it is the same (rebuild 517 to 170 ms)
  and the wait has a limit.

## What the second round did

- **Scale.** Hagia Sophia 2.5 times her real size, about 140 m to the dome
  (Bryan's choice). Inner wall 29 m, towers 45 m, corner towers 63 m. Plain
  houses 12 to 28 m on streets of about 7 m, the avenue 24 m.
- **City.** Every plot without a resource has a plain house, now and then a
  square, orchard or market. The capital has a strip of its own: church, square,
  aqueduct, palace, open cistern, race course and forums along the avenue to
  the shore. All of it is scenery: no name, no click, no count, and the legend
  says so. A resource stands on a stone foot under its cloud's roof, lit.
- **Land.** Thinning suburbs, the Golden Horn, a
  far shore, cliffs, higher hills, a lighthouse with a beam.
- **Light.** Low sun, haze golden towards it, clouds, glitter on the sea.
- **Camera.** Wider (60 degrees) and lower. In a street the eye comes closer
  and does not jump on a roof. The first view is over the quay, up the avenue.
- **Opening flight**, 17 seconds, once in a browser tab. Any key, press or
  wheel turn ends it, "Skip the flight" goes to the first view, "Fly in" repeats
  it. Not flown with reduced motion, in a replay or with Pause motion.
- **Labels.** From more than 1,100 m only the cities are named. Nothing is
  written over Hagia Sophia unless she fills 40% of the screen. What is
  selected always has its name.
- **The 2D map did not change**: a checksum of its layout, taken from the 2D
  branch, is a test.

## How it is made

Everything that says something true comes from the 2D map's modules: the
model, connections, traffic, panels, filters. Only where things stand and which
streets a way takes are the world's own. A test compares every fact, count and
connection of the two. `map-view.js` is the controller of both; `pictures`
holds a scene and a camera for each.

| File | What it does |
|---|---|
| `world-coast.js` | the shore, the Horn, the far coast (pure) |
| `world-layout.js` | where every city, quarter, house and road is (pure) |
| `world-ways.js` | the streets a rider takes, by gates and never through water (pure) |
| `world-arcs.js` | the connections as ribbons over the roofs, and how strong each is (pure) |
| `world-glow.js` | the colour of the light round a resource (pure) |
| `world-life.js` | ships, gulls and people, and where each is at a time (pure) |
| `world-panels.js` | the panels over the world, their keys and what is remembered |
| `world-overlay.js` | draws the plaques, banners and signs |
| `world-geo.js` | the camera, the land, the height of things, clicks (pure) |
| `world-mesh.js` | boxes, columns, domes, roofs, arches as numbers (pure) |
| `world-models.js` | all 41 kinds, walls, towers, gate, ships, trees (pure) |
| `world-sophia.js`, `world-icon.js` | Hagia Sophia and the mosaic of her apse |
| `world-town.js` | what stands where, from the layout (pure) |
| `world-scenery.js` | the plain houses, monuments, stalls, cranes, lighthouse (pure) |
| `world-flight.js` | the first view and the opening flight (pure) |
| `world-labels.js` | which names float where, on the 2D map's collision grid (pure) |
| `world-scene.js` | Three.js: light, sea, sky, materials, copies, ribbons |

- **Scale:** a plot is 24 m. The catalogue's section "The 3D world" has every
  measure beside the real one, with its source.
- **Plain houses** have painted windows (`PAT.facade`, in the graphics card) and
  are two boxes from 900 m on, and one from 2,100 m on. From 1,500 m up nothing is
  left out of the picture and nothing is sent to the graphics card again.
- **The 3D camera answers in the 2D map's own pixels** (`x`, `y`, `scale`,
  `toScreen`, `toWorld`), which is why the panels, search, filters, minimap
  and replay work for both. A plot's diagonal is 128 of those pixels.
- **It cannot go under the ground or into a house:** `heightsOf().floor` is
  the roof under the eye, and the eye stays 1.7 m over it.
- **Copies:** each model is drawn once for all its copies, near (windows,
  columns) within 280 m and plain beyond. Fading, lamplight, transparency and
  soot are four numbers on each copy (`look`).
- **Patterns** (brick, tile, stone, fields, waves) are worked out by the
  graphics card. There are no picture files. Only the apse mosaic is a
  texture, painted with a canvas.

### Three.js

r188 (npm `three@0.188.0`, MIT) ships no minified build, so it is bundled
once and checked in as `vendor/three.min.js`: 555 kB, 138 kB compressed. The
whole library would be 761 kB and PixiJS, which the 2D map uses, is 920 kB. To
make it again, unpack the npm package, export only the names that
`world-scene.js` uses (it calls them `T.`) plus `SunLight` from
`examples/jsm/lights/SunLight.js`, and run

```
npx esbuild@0.28.2 vendor.js --bundle --minify --format=esm --legal-comments=inline --outfile=three.min.js
```

with a tsconfig whose `paths` maps `three` to `build/three.module.js`. This is
done by hand, once; the project still has no build step.

## Measured

The real page, window 1920x1080, vsync off, turning all the time, names and
all, on the built-in Radeon, which the browser picks by itself. Median time of
a picture in milliseconds:

| Resources | Empire | City | Street | Slowest allowed |
|---|---|---|---|---|
| 1,000 | 13.0 | 15.7 | 6.3 | 16.7 |
| 5,000 | 9.9 | 19.7 | 8.8 | 22.2 |
| 10,000 | 12.5 | 12.0 | 16.6 | 33.3 |
| 1,000, 829 ribbons | 16.0 | 14.8 | 12.2 | 16.7 |
| 5,000, 4,631 ribbons | 12.4 | 21.5 | 12.1 | 22.2 |

These are medians, and by them every floor (60, 45 and 30 a second) is met. **Not
every picture is that fast**: at 5,000 the slowest 5% in the city view take 37 ms,
and 46 ms with the ribbons. One run differs from the next by a few milliseconds.
Opening 10,000 takes about 4.4 s, once. Selecting something among 4,631 ribbons
takes 19 ms. What was cut for speed is distant detail
only. The RTX was not measured. **No phone was measured** for speed.

## Proven

- Fourth round: 270 Node tests, 30 faults put into copies, all caught (two only
  after a test was added). The seven shared files of the 2D map are byte for byte
  those of the 2D branch.
- Fourth round, live on ports 4710 to 4715: the four stacks below, then 1,100
  calls, then two tables. The three cities were there through every tab, a search,
  a replay, its end and a Reset. The replay began before the two tables and
  closed by both X buttons, the button, T, and Escape from the slider. 16 of 16
  clicks. Selecting each building made its own ribbons bright.
- Fourth round, two reviews: two faults, both fixed. The ribbons could not be put
  away on a phone, and thousands of them missed the speed floor.

- Third round: 249 Node tests, and about 30 faults put into copies of the files. All were caught
  but these: one in the 2D map's `map-model.js`, which changes both pictures
  alike, and two guards on ships that each cover for the other (both removed
  together is caught). `gofmt`, `go vet` and `go test ./...` are clean. `-race`
  cannot run on Windows; CI does it.
- Third round, live on ports 4710 to 4715: the four stacks below again, 31 in the
  API and 31 in the world, 16 of 16 clicks, all keys, all three views and the
  panels remembered. A table made with `aws` stood within 100 ms and went when
  deleted. All destroyed.
- Third round, two reviews: three faults, all fixed. A city's radius was stored in
  the field that holds its resource, so cities had an empty badge and no type;
  panels covered each other in narrow windows; the 3D legend stayed open over the
  2D map.
- A real browser, about 35 checks: a click picks the right building 31 of 31
  times; the flight, everything that ends it, changing view in mid-flight, a
  replay in mid-flight; drag, fingers, keys, filters, riders, pause, the views.
- Live, on ports 4710 to 4715, because another Nimbus held 4700 to 4705:
  `azure-basic`, `azure-storage`, `aws-basic` and `gcp-run-pubsub` applied
  together. The API gave 31 resources and the world showed 31. `aws dynamodb
  create-table` sent a rider and built a house, `delete-table` left a ruin. All
  destroyed, no container left. **Not repeated live in this round:** `kubectl`
  and `az` writes, which the first round proved.
- Two reviews of the difference found five real faults, all fixed: the 2D map
  broke when chosen in mid-flight; buttons and keys did not end the flight; nor
  did a replay; suburb houses stood in the aqueduct; labels cost 15 ms a frame
  with 200 connections (now 2.6).
- Only the live run showed that the flight never started on a real server: the
  page is drawn once before it has heard of any resource. Only the browser run
  showed that a building holding others was flown to without a clear view.

## Decisions worth knowing

- AWS and Google Cloud use the same full models, with their own roofs. The
  plan allowed simpler ones, but sharing cost nothing.
- Flying to a building turns the camera if another building is in the way, and
  goes up over the roofs if every side is blocked.
- The time-of-day control was left out: Bryan wanted it only if it cost nothing,
  and lamps, haze, sea and sky would each need a second set of colours.
- In 3D a rider starts on the quay and not out at sea.
- A rider is drawn larger the farther it is, or nobody would see it.
- The replay with the council works in 3D: buildings appear in order.
- The mark of a stored-only resource is a fine sieve of holes, not true
  transparency, which needs sorting.

## Known limits

- Fit, which shows everything from high up, is still the view most like a map.
- Close up, people are simple figures without faces.
- The last building of a quarter leaves no ruin when it is deleted, because the
  quarter goes with it. The 2D map does the same.
- House heights, street width, the palace's plan and the gate's size rest on no
  source. The catalogue says so for each.
- More than about 5,000 ribbons were not measured.
- A subscription that a client makes by using its id shows from the first step of a
  replay, also when the run itself made it.
- People walk on straight lines and do not turn to face their way.

## Installed for this work

Project skills in main's folder, ignored by git through `.git/info/exclude`:
`threejs-animation`, `-fundamentals`, `-geometry`, `-labels`, `-lighting`,
`-materials`, `-performance` (`npx skills@1.12.2 add cloudai-x/threejs-skills`).
`threejs-labels` was not in the brief; Bryan approved it. The skills from the
2D rounds are in `docs/HANDOFF-PROMPT-CONSTANTINOPLE.md`.

## Next

1. Bryan looks at the pictures and chooses.
2. If 3D: a Mac check (Safari and Chrome, a trackpad, a real phone), then the
   merge question. Decide then whether the 2D map stays as the fallback.
3. If 2D: merge `constantinople` after its own Mac check, delete this branch.
