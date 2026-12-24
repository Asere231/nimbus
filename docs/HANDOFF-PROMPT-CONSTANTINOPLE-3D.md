# Handoff: Constantinople in 3D

Written 2026-12-24 on Windows. Branch `constantinople-3d`, made from
`constantinople` (the 2D map, itself unmerged). Worktree
`C:\Users\Bryan\Desktop\nimbus-constantinople-3d`. Main and the 2D branch are
unchanged.

## Where it stands

The 3D prototype is built. Bryan has to choose: 3D, 2D, or neither. **Nothing
is merged, and nothing may be until he has seen the pictures and said so AND a
Mac check has passed.** If he says no, delete the branch and its worktree.

The page has three views, **3D, Map, Classic**. It opens in 3D on this branch;
the choice is kept in `localStorage` under `nimbus.view` (a new key, so that a
choice made on the 2D branch does not hide the new view). `?3d`, `?map` and
`?classic` open one directly.

## How it is made

Everything that says something true comes from the 2D map's modules: the
model, layout, connections, the ways they take, traffic, panels, filters. The
counts cannot differ. `map-view.js` is the controller of both; `pictures`
holds a scene and a camera for each.

| File | What it does |
|---|---|
| `world-geo.js` | the camera, the land, the height of things, clicks (pure) |
| `world-mesh.js` | boxes, columns, domes, roofs, arches as numbers (pure) |
| `world-models.js` | all 41 kinds, walls, towers, gate, ships, trees (pure) |
| `world-sophia.js`, `world-icon.js` | Hagia Sophia and the mosaic of her apse |
| `world-town.js` | what stands where, from the layout (pure) |
| `world-labels.js` | which names float where, on the 2D map's collision grid (pure) |
| `world-scene.js` | Three.js: light, sea, sky, materials, copies, ribbons |

- **Scale:** a plot is 24 m, streets 12 m, the inner wall 12 m with its
  battlements over that, towers about 20 m, Hagia Sophia about 55 m to the
  dome and 62 m with her cross.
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

The real page, window 1920×1080 (canvas 1490×771), vsync off, turning all the
time, names and all. Median time of a picture in milliseconds:

| Resources | Empire | City | Street | Built in |
|---|---|---|---|---|
| 1,000, built-in Radeon | 9.1 | 9.8 | 5.6 | 386 ms |
| 5,000, Radeon | 14.3 | 9.4 | 9.9 | 497 ms |
| 10,000, Radeon | 21.2 | 14.3 | 11.7 | 617 ms |
| 10,000, RTX 3060 | 8.6 | 9.9 | 9.2 | 857 ms |

So at worst about 47 pictures a second, with 10,000 resources on the slower
chip. The browser picks the built-in Radeon by itself. **No phone was
measured**: the phone layout was checked in a narrow window on this PC only.

## Proven

- Node tests for the camera, land, floor, clicks, models, town and labels, and
  33 injections, all caught. Three were not at first; their tests were fixed.
- `TestEveryModuleImportResolves` reaches Three.js.
- Live, with `--clouds azure,aws,gcp`: `azure-aks`, `azure-basic`,
  `aws-serverless` and `gcp-run-pubsub` applied together. The API gave 29
  resources and the world showed 29 (15 Azure, 8 AWS, 6 GCP). `aws dynamodb
  create-table` sent a rider and built a house; `az network nsg delete` left
  ruins; `kubectl apply` built the pods. `az group list` and `az network vnet
  list` answered as before. All destroyed, no container left.
- A real browser: a click picked the right building 31 of 31 times; drag,
  right drag, two fingers, keys, wheel, filters, pause, the three views and
  the remembered choice. With WebGL switched off the page says so and Classic
  still draws.

## Decisions worth knowing

- AWS and Google Cloud use the same full models, with their own roofs. The
  plan allowed simpler ones, but sharing cost nothing.
- Only the two seaward sides of a network have the double wall and moat, as on
  the 2D map. The other sides have the single high wall, because the next
  network's ground begins there.
- Flying to a building turns the camera if another building is in the way.
- In 3D a rider starts on the quay and not out at sea.
- A rider is drawn larger the farther it is, or nobody would see it.
- The replay with the council works in 3D: buildings appear in order.
- The mark of a stored-only resource is a fine sieve of holes, not true
  transparency, which needs sorting.

## Known limits

- The country has fields, groves and hills, but no roads between the cities;
  a road there would look like a connection.
- Empty plots are gardens. Houses that stand for nothing were not added, so a
  small deployment is a green city and not a dense one.
- "All connections" with many thousands of them was not measured in 3D.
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
