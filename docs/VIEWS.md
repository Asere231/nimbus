# The views, and how to take one out

The page can show the same resources in three ways: **3D**, **Map** (2D) and **Classic**. The
first two are plugged in. Either can be deleted, or both, and nothing else changes: not
Classic, not the server or its API, and not what Terraform or a CLI sees.

## Whose a file is

The first word of its name says. All of these are in `internal/ui/static`, and a test has the
same first word in `test/ui`.

| Name | Belongs to | May use |
|---|---|---|
| `view-world.js`, `world-*.js`, `vendor/three.*` | the 3D view | shared, core |
| `view-flat.js`, `flat-*.js`, `vendor/pixi.*` | the 2D map | shared, core |
| `map-*.js`, `map.css` | shared by both: the controller (`map-view.js`), the model, the city plan (`map-layout.js`, `map-town.js`, `map-coast.js`), connections, names, panels, search, traffic | shared, core |
| `art-*.js` | shared by both: every building, modelled once. 3D shows the model and 2D casts its picture from it | shared, core |
| `views.js` | the list of views, one line each | the `view-*.js` files |
| everything else | the page and Classic | core, and `app.js` reads the list |

`test/ui/views.test.js` fails when a view uses another view, when shared code uses a view, when
Classic uses shared code, or when a test of one thing opens a file of another.

A view is a descriptor (`view-world.js` is one): its name, button and address, how to make its
scene, overlay and camera, and a `kit` of its own pure functions. `map-view.js` gets the list
and names no view.

## Taking one out

`node test/views/remove.mjs <new folder> world|flat|both` does it in a **copy** of the
repository and prints every file it deleted. To do it for real, delete the same files.

**3D only** (`world`): 16 files and one line.

- `internal/ui/static/view-world.js`, `internal/ui/static/world-*.js`
- `internal/ui/static/vendor/three.min.js`, `three.LICENSE`
- `test/ui/world-*.test.js`
- the line in `views.js` that names `view-world.js`

**2D only** (`flat`): 15 files and one line.

- `internal/ui/static/view-flat.js`, `internal/ui/static/flat-*.js`
- `internal/ui/static/vendor/pixi.min.js`, `pixi.LICENSE`
- `test/ui/flat-*.test.js`
- the line in `views.js` that names `view-flat.js`

**Both**: everything above, and what the two shared.

- `internal/ui/static/map-*.js`, `internal/ui/static/art-*.js`, `internal/ui/static/map.css`
- `test/ui/map-*.test.js`, `test/ui/art-*.test.js`, and the folder `test/map-live`
- in `index.html`, the `map.css` link and every element whose class has `map-only` or `full-only`
- `views.js` stays, with an empty list. The page then has no style buttons and opens in Classic.

What stays behind does no harm. With one view gone, `map-view.js` keeps a few branches that
only the other took, and the page keeps buttons that only a full-window view shows. The
server's `/api/queues` stays too; only the views ask for it. `docs/CONSTANTINOPLE-*.md` are
about the views and are read by the `map-*` tests, so they may go when both go.

Rebuild afterwards (`go build`), because the page is embedded in the binary.

## Proved on 2026-12-26, on Windows

Each case was made with the script, built, and opened in Chrome beside a build from before the
views were separated.

| Build | Page tests | Classic | What is left |
|---|---|---|---|
| both views | all pass | 12 drawings and texts, byte for byte as before | both as before |
| without 3D | all pass | the same 12 | 2D: same ground, camera, names and counts |
| without 2D | all pass | the same 12 | 3D: same ground, camera, names and counts |
| without either | all pass | the same 12 | the whole Go suite, and a Terraform apply, clean plan and destroy |

No console error and no request to another host in any of them.
