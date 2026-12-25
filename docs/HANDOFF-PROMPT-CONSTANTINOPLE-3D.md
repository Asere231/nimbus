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

## The Mac check

Run 2026-12-24 at commit 2ede406 on macOS 27 (M2), after Bryan approved the
pictures. **No code was changed.** The check passed, with the faults below. It
ran in the main checkout `~/nimbus`, which was switched from `main` to this
branch.

How each browser was driven, because it limits what the results say:

- **Chrome 159**: scripted, in a real window on the real GPU.
- **Safari's engine** (WebKit): scripted in a small window app. Safari itself
  refuses scripts while "Allow remote automation" is off, and that setting is
  Bryan's. The page was also looked at in the real Safari window, view only.
- **Trackpad and phone**: made-up events and a 390x844 touch window. No real
  fingers and no real phone.

### Passed

| Check | Result |
|---|---|
| Build, `gofmt`, `go vet`, `go test ./...`, 270 UI tests; `-race` on core, ui, k3s | all pass |
| Opening flight | runs, ends at the first view, not repeated on reload; Skip, Fly in, a key, a click and the wheel work |
| Four live Terraform stacks (30 resources added, all three clouds) | applied, next plan empty |
| Counts | API 31, world 31, top bar 31 |
| Three cities | stay through views, tabs, search, replay and an accepted Reset, also after a reload |
| Closing a replay | both X buttons, Escape and T go back to live |
| Panels and H | every key works, H hides all and brings them back |
| Live change | a new DynamoDB table had its house after 106 ms, with a rider; gone after the delete |
| Pause, reduced motion | 0 pixels change; no flight with reduced motion |
| Map and Classic | work in both engines |
| Phone | no sideways scrolling; pan, pinch and twist work; the four panel buttons tested open and close |
| Connections and rings | ribbons pass over the roofs; the rings tell resources from scenery |
| Errors, requests off the machine | none |
| Accessibility scan (axe) | nothing on the first page or with panels open, one finding on the breadcrumb (below) |

### Frames

1440x820 at 2x pixels, turning all the time. With 64 resources, at 60 Hz:

| | Empire | City | Street |
|---|---|---|---|
| Chrome, fps | 60 | 58 | 60 |
| WebKit, fps | 60 | 60 | 60 |

Chrome with no frame limit, median / slowest 5%, in ms:

| Resources | Empire | City | Street |
|---|---|---|---|
| 64 | 12.6 / 30.9 | 16.3 / 34.4 | 14.5 / 32.3 |
| 1,000 | 15 / 36.7 | 17.1 / 34.7 | 16.1 / 35.1 |
| 1,000 at 1x pixels | 1.6 / 19.3 | 6 / 11.4 | 5.5 / 11 |
| 5,000 | 22.4 / 92.5 | 18.9 / 41.1 | 13 / 33.5 |
| 10,000 | 18.5 / 95.6 | 22.7 / 54.2 | 15 / 42.8 |

Building the world took 1.3 s at 1,000, 4.3 s at 5,000 and 8.6 s at 10,000.

### Faults found and improvements, ranked

Numbers 1 to 5 are built. The rest is ranked again further down, with new ones.

| # | What | Cost | Risk |
|---|---|---|---|
| 1 | **Trackpad.** Safari's pinch does nothing to the world (there is no `gesturechange` handler). Chrome's pinch to 2x zooms 1.25x. Two fingers sideways do nothing. All in the wheel handler of `map-view.js` | small | low; a mouse wheel must feel as it does now |
| 2 | **"Legend" is printed over the status** in the top bar at window widths of about 1260 to 1300 in Chrome and up to 1324 in Safari. 1280 is a common laptop width | small, CSS | low |
| 3 | **Flying to a building can leave another in front of it.** From `id-nimbus-app` to `func-reports`, the dome of `kv-nimbus-app` covers it and takes the click. `clearView` in `world-geo.js` | medium | medium; it moves the camera for every flight |
| 4 | **Reset leaves containers running.** It empties the store and stops nothing: the Cloud Run container was still up with no resource behind it, until Nimbus stopped. `main` does the same | medium, server | medium; every engine is concerned |
| 5 | **Screen reader and keyboard.** The cloud tabs do not say which is chosen, breadcrumb buttons are 20 px high (axe asks for 24), 27 tab stops come before the map | small | low |
| 6 | **Fewer pixels while the camera moves**, sharp again when it stops. Pixels are the cost on a Retina screen, see 1,000 at 1x | small | medium; a visible change of sharpness |
| 7 | **Connection banners name no ends.** Several say only "joins" and crowd the first view. Name the target, or show them only near or when selected | medium | low |
| 8 | **Search leaves networks out**: "vnet" says 0 of 16 match though a network has that name | small | low |
| 9 | **Fit cuts off the near end of the capital**: 1 of 49 buildings, `pip-web`, is outside | small | low |
| 10 | **Phone**: Activity, Inspector and Legend are past the edge with nothing to say so; 20 buttons are under 44 px high | small | low |
| 11 | **Reset's name** reads like a camera reset and it deletes everything (it does ask first). "Delete all" would say so | tiny | none |
| 12 | **The page freezes while a very large world is built**, about 9 s at 10,000. Build in slices or in a worker | large | medium |

### Not checked

- VoiceOver by ear.
- Real fingers on the trackpad, and a real phone.
- Clicking in the real Safari window.

### Skills on the Mac

In `~/nimbus`, project scope, left out of git through `.git/info/exclude`:

| Skill | Source |
|---|---|
| the seven `threejs-*` skills named below | `cloudai-x/threejs-skills` |
| `pixijs`, `pixijs-3d`, `pixijs-sound` | `pixijs/pixijs-skills`, the PixiJS project's own. The names match Windows; the Windows source was never written down |
| `frontend-design`, `code-review`, `security-guidance` | plugins from `claude-plugins-official` |

Missing: **the nine isometric skills.** Their source is known
(`0xheycat/isometric-game-skills`), but it holds 21 and nothing says which nine
Windows has. `diagnosing-bugs` was not installed, as asked.

## Improvements 1 to 5, built

2026-12-24 on the Mac, after Bryan approved them from the ranked list above.
Items 6 and 7 and the five smaller ones wait. Nothing is merged.

| # | What changed | Proof |
|---|---|---|
| 1 | **Trackpad** (`map-hand.js`). A pinch zooms by as much as the fingers spread, in Chrome and in Safari, and Safari no longer zooms the page. Two fingers sideways move the map. A mouse wheel is as it was | A pinch to 2x zooms 2.00x in Chrome and in WebKit, to 0.5x zooms 0.50x. A wheel notch 1.169x, was 1.174x |
| 2 | **Top bar.** The buttons end where the status begins, however wide that is (`--status-w`). The counts now step aside below 1320 px, not 1240 | No overlap at 86 widths from 700 to 1728 in Chrome, each also with a five-digit count, and at seven widths in WebKit |
| 3 | **Flying to a building** (`clearView`). It is looked at in nine places over its width and height, not in a strip of 6 m, and where nothing is quite clear the best view is taken, not the last tried | Of the 2,450 flights between two buildings of the fixture, 176 ended with less than half of it in sight. Now none. In the page: 26 flights and the one that was reported, all clear, and a click chooses the right one |
| 4 | **Reset stops containers** in all three clouds, by the same steps as each type's own delete. What is created while it runs is kept. The button says "Resetting…" | Six stacks, ten containers, `--persist`: none left after 3.2 s, networks included, three cities still there. Also with a Reset 0, 0.3 and 1 s after a launch |
| 5 | **Keyboard and screen reader.** The tabs say which is chosen and keep the focus. What is chosen or gone to is said in words. "Skip to the map" is the first stop. Breadcrumb buttons are 24 px high | axe finds nothing, also with Places open. Driven with the keyboard. VoiceOver was not listened to |

**`main` needs number 4 too.** Its `Store.Reset` only empties the store. This
branch brings the fix with the merge. If the branch is not merged, take
`internal/core/store.go`, the three `reset.go` files with their tests, and
`markClusterStopping` in `gke_delete.go`.

Checks: all Go tests, 283 UI tests, `-race` on the five packages touched. 29
faults put in on purpose. All are caught; five were not at first: two of those
lines did nothing and are gone, and three tests were made stronger. Reviewed
twice: one fault found, a container left when a Reset met a slow EC2 launch,
fixed with a test.

**Frames.** The changes cost none. Old and new build in turn, three times each,
gave the same: 52, 43 and 45 fps in Chrome (empire, city, street). That is less
than in the table above for both, with a Safari window drawing the same world
at the time. WebKit 60, 60 and 60.

**A correction.** The trackpad numbers of the Mac check were taken at 1x pixels
on a 2x screen, where Chrome doubles what a wheel reports. The old pinch to 2x
really zoomed about 1.12x, not 1.25x.

**Other web pages can no longer write.** Any page open in the browser could
POST to `localhost:4700/api/reset`, which now also stops containers. Every write
to the visualizer from another site is refused with 403 (`sameSiteWrites`,
`internal/ui/server.go`); tried in Chrome from another page (403) and with the
Reset button (200). `main` has the same opening. A page that points its own
hostname here (DNS rebinding) got past that; the next section closes it.

## The last two fixes, and what could come next

2026-12-24 on the Mac. **`main` needs both fixes** and gets them with the merge.

**1. Only names nobody else can register are answered** (`core.OnlyHosts`), on
every port and for reads too: `localhost` and what is under it, IP addresses,
`.local` names, `--host`, the two names containers use, and what `--allow-host`
lists. The rest get 403 and a line that names the flag. `docs/CLI.md` has the
phone and the Tailscale case. The metadata listeners of instances and pods are
behind it as well.

| Asked as | Answer |
|---|---|
| `evil.example`, pointed at 127.0.0.1, in real Chrome: page and `fetch` | 403, 403 |
| the same on the AWS, GCP and Azure (TLS) ports | 403 |
| `192.168.1.70`, this Mac's address, as a phone would | 200 |
| this Mac's `.local` name | 200 |
| `my-mac.tail1234.ts.net` with `--allow-host` | 200 |

**2. Reset empties what is stored**, in all three clouds: objects, uploads, items,
stream records, messages, log lines, blobs, files, queues, tables, secrets, soft-deleted
vaults and registry images. Files that an earlier Reset left behind go too. Containers
stop and the three cities stay. Proven with `--persist` and 16 resources filled
through `aws`, `az`, `docker` and curl: after Reset the same names were applied
again and every one was empty, also after a restart, and the plan was clean. What
is made while a Reset runs keeps its data.

Checks: all Go tests, 283 UI tests, `-race` on the packages touched. Every line of
both fixes was broken on purpose and a test failed, except the order of the two stores in
GCP's reset, which has no test. Reviewed twice. One fault found
and fixed with a test: Reset asked for the names once, so a table made while a large
bucket was being cleared lost its items.

**Found and left:** after an ordinary delete, a Log Analytics workspace made again
under the same name still has its old rows. `logStore.forget` was written for that
and nothing calls it. Real Azure recovers a workspace within 14 days, from memory
and not checked, so the delete was not changed.

### Improvements, ranked again

**Bryan picked 1 to 7, 9, 10, and 11 if it could be made proper. They are built, see
the next section. 8, 12 and 13 wait.** What follows is the list as he saw it. "Mock" means that it was drawn by changing
the page's files in the browser only. Frames are Chrome at 1440 x 820 on the 2x
screen, without a frame limit: empire 43, city 59, street 65 before.

| # | What | Why | Cost | Risk | Frames |
|---|---|---|---|---|---|
| 1 | **Quiet connections, with both ends named.** Faint until something is chosen; then "vgw-hub, VPN: Connected, to lgw-office". Was 7. Mock | The ribbons and seven "joins" cover the city in the first view and say little | small | low | none expected |
| 2 | **Fewer pixels while the camera moves**, sharp when it stops. Was 6 | Pixels are the whole cost | small | medium: the change may be seen | 114, 140, 155 at 1.25x; at 1,000 resources 73 to 127 in the city |
| 3 | **A column of light over what failed, starts or is stopped**, with a sign beside the colour for the colour-blind. Mock | From above, one red ring among forty blue ones is easy to miss | small | low | measured, none |
| 4 | **State on the banners of cities and quarters**: "47, 1 failed" | A problem is seen without looking for it | small | low | none expected |
| 5 | **A calm picture round what is chosen.** Neighbours become a low outline and not a dotted veil | The veil lies in front of the chosen building and looks like a drawing fault | medium | medium | none or a little better |
| 6 | **Search finds networks and other places.** Was 8 | "vnet" finds 0 of 16 | small | low | none |
| 7 | **Scale you can see**: three replicas or nodes are three wings, a large size a taller building. Only from fields the resource has | Now one node and ten look alike | medium | medium: no number may be invented | none expected |
| 8 | **The view from above**: Fit holds the whole capital (was 9), less empty sky, and the land no longer ends in a torn edge in the haze | It is the first thing one sees after the flight | medium | low | none expected |
| 9 | **Phone**: all panels within reach, buttons of 44 px. Was 10 | Three panels cannot be found | small | low | none |
| 10 | **"Reset" becomes "Delete all".** Was 11 | It now deletes files too, and reads like a camera reset | tiny | none | none |
| 11 | **Night**, as a button. Mock | What runs has lit windows, so it stands out by itself; the best looking of the mocks | medium: the sea and the clouds need work | low | measured, none |
| 12 | **People close up**: they turn the way they walk, and move their legs | The street view is where the figures look simplest | medium | low | a little |
| 13 | **No freeze while a very large world is built.** Was 12 | 9 s at 10,000 | large | medium | none |

Tried and not proposed: paler scenery. It washed the city out and the resources did
not stand out more.

## Built from that list

1 to 7, 9, 10 and 11. Pictures are not in git.

| # | What was done | Proof |
|---|---|---|
| 1 | Ribbons are faint until something is chosen. Then its own have a banner with both ends: "web, runs in → env-shop" (`saidOf`, `strengthOf`) | tests, live |
| 2 | 1.25 pixels to a point while the camera moves, all of them 140 ms after it stops (`world-sharp.js`) | tests, Chrome, Safari's engine |
| 3 | Columns with a cross, dots or two bars (`columnOf`), in one draw call each | tests, live: a failing container app and a stopped EC2 instance |
| 4 | "1 failed", "1 being built" on banners, in Places and in the spoken words | tests, live |
| 5 | What is not asked for is drawn at a tenth of its height, and clicks use that height | looked at |
| 6 | `map-search.js`. "vnet" found 0 of 16 and finds the networks now | tests, live |
| 7 | `map-scale.js`, with the fields in `COUNTS` and `SIZE` of the three cloud tables. No field, no claim | tests; live, an app scaled from 3 to 5 by Terraform had 5 houses in the open page |
| 9 | Below 700 px the panels have a row of their own and what is pressed is 44 px. "Fly in" and "Small map" are left out there | 390 and 360 px, every panel opened, nothing cut off or covered; 340 to 1728 px without an overlap |
| 10 | "Delete all", with a clearer question | live: 2.4 s, no container left, three cities stay |
| 11 | The first mock was rejected: too dark, black land, bright sea. Now the land is readable by the moon, the sea is dark with the moon's road, windows and lamps are warm, there are stars, and plaques are dark | looked at from the sea, from above and from a street, in Chrome and Safari's engine |

Frames, Chrome, 1440 x 820 on the 2x screen, no frame limit, camera moving:

| | Empire | City | Street |
|---|---|---|---|
| before | 43 | 59 | 65 |
| now, 64 resources | 111 | 130 | 139 |
| now, 1,000 resources | 100 | 124 | 123 |
| now, at night | 97 | 111 | 125 |

Safari's engine shows at most 60 a second, and had 58 at night.

28 faults put in on purpose, one for almost each new line of the pure modules, were
each caught by a test. The page has no accessibility violation that axe can find.
The scene itself (light, columns, low outlines) is looked at and not asserted: only
that every shader with the sky is told whether it is night.

At night from high up the roofs hide the windows, so the warmth there comes from
the streets, the avenue and the shore.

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
| `world-glow.js` | the colour of the light round a resource, and its column (pure) |
| `world-sharp.js` | how many pixels a picture has while the camera moves (pure) |
| `map-scale.js` | how many of something a resource is, and how large (pure) |
| `map-search.js` | what a search and the filters find (pure) |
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

0. **The mapping.** Bryan asked on 2026-12-25 for historical buildings chosen by what
   they did, for every type. The proposal is `docs/CONSTANTINOPLE-MAPPING.md`: 182 types,
   85 kinds, 50 of them to draw. It waits for him. Then: build it, test every type
   one by one on a NovaBank-sized stack, and list new suggestions.
1. Bryan looks at the night and the rest of "Built from that list", and tries the
   trackpad and a phone. 8, 12 and 13 wait for him.
2. If he says yes to the branch: the merge. Decide then whether the 2D map stays as
   the fallback.
