# Handoff — the Constantinople map, and system namespaces

Written 2026-12-24 on Windows. It assumes you have no context from earlier sessions.

- **Repository:** Nimbus, an offline cloud emulator in Go for Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the root first.
- **Branch:** `constantinople`, in its own worktree at `C:\Users\Bryan\Desktop\nimbus-constantinople`. It starts from `main` at `b079d9a`.
- **`main` is untouched.** Nothing is merged or pushed to it until Bryan approves the screenshots. If he rejects the redesign, delete the branch (here and on GitHub) and the worktree, and `main` is as it was.

## The second round

Bryan asked for better art, a fuller city and connections drawn as roads, all of it modelled on real pictures. What changed since the first round (`d913bf2`):

- **A catalogue**, `docs/CONSTANTINOPLE-CATALOGUE.md`: every building, what it stands for, and the 124 pictures it was modelled on, with their sources. The pictures were for reference only. None is in the repository.
- **The empire is one place now.** The Azure city stands on a point of land with the sea on two sides, GCP and AWS stand on the shores beside it, and an office or a host outside stands in the country behind.
- **Hagia Sophia** is the landmark of the Azure city, the largest building, and visible from the farthest zoom. It has its own file, `map-sophia.js`: the dome with its ring of 40 windows, half domes, buttresses, atrium, and an apse with the Theotokos. Bryan asked for it as a church, so it has crosses and nothing from after 1453. It stands for the subscription and is not counted as a resource.
- **Connections are roads** (`map-ways.js`). A route follows the streets and passes a wall only at a gate. A VPN, a circuit and a peering are built of stone, others are painted lines. The route itself means nothing, and the legend says so.
- **Blocks and streets**, farms and groves, moats, and 38 kinds of building.
- **Life** (`map-life.js`): ships, gulls, waves, smoke and people. None of it is data. It stops with "Pause motion", with reduced motion, and in a hidden tab.
- **Names** keep clear of each other, of the panels and of the dome. One that has to stand aside has a line to its place.
- **On a phone** the map opens on the chosen cloud's city.

## State

- Built and checked on Windows. **Not done yet:** it has to be checked on the Mac first (list below), and Bryan has to approve the pictures.
- CI does not start by itself for this branch, because the workflow runs on pushes to `main`, on pull requests and by hand. Start it with `gh workflow run ci.yml --ref constantinople` and read the run whose commit is the head of the branch.

## What was built

**The map.** The page opens on one animated map of all three clouds. It is 2:1 dimetric, drawn with PixiJS 8.24.0 from a single vendored file, and every picture is painted by code when the page loads. There are no image files and no web fonts, and it works offline.

| On the map | What it is |
| --- | --- |
| City | An Azure subscription (Constantinople), an AWS account (the trading port), a GCP project (the scholarly city) |
| Walls and districts | A network and its subnets |
| Buildings | Every other resource, with its real name and type badge always readable |
| Commons, or a resource group's ground | A resource that names no subnet. The inspector says why it stands there |
| Sea, on-premises town, road, causeway, bridge, inn | The internet, a local network gateway, VPN, ExpressRoute, peering, a webhook to a host outside |
| Scaffolding, smoke, dark, ruins | Being built, failed, stopped, deleted a moment ago |

Selecting something shows its connections both ways and dims the rest. Each connection says its kind and the field it was read from. There are filters with counts, a search that flies to its result, a minimap, a list of places that a keyboard or a screen reader can use, a legend, PNG export, and replay of a run ("the Council").

**Classic** is the old view, unchanged and one click away. The choice is remembered. SVG export is only there.

**System namespaces.** `kube-system`, `kube-public` and `kube-node-lease` are now mirrored and marked `system`. They are left out of the resources, the feed, the runs, the ARM listing and the AKS monitoring add-on unless asked for: `?system=1` on the API, a checkbox on the page.

## Where the code is

- `internal/ui/static/map-*.js` and `map.css`. The model, layout, links, labels and traffic are pure and tested in `test/ui`. `map-scene.js`, `map-overlay.js`, `map-panel.js` and `map-view.js` draw.
- `map-azure.js`, `map-aws.js` and `map-gcp.js` are the only map files that may name a cloud's types; `test/ui/clouds.test.js` checks that.
- `core.Resource.System` and `core.Event.System`, set by the k3s watcher.
- `?fixture` shows a made-up stack with no server.

## The six choices Bryan approved

1. PixiJS, 2:1 dimetric, all art in code.
2. The new map is the default, Classic is one click away and remembered.
3. The outside world shows only what the server holds.
4. A courier moves only for a recorded call or delivery. If the event names no resource, it stops at the city gate.
5. The layout depends only on resource IDs, and a test limits how far one new resource may move the others.
6. System namespaces are marked and left out unless switched on.

## What the map will not claim

- Nimbus routes no packets, so the map says there is no network traffic data. Its count is of API calls while the map was showing.
- A connection to something Nimbus does not hold is listed as missing, never drawn to a guess.
- A replayed resource that no longer exists has no settings on record, and the inspector says so.
- A status word nobody mapped is shown as it is, and not as healthy.

## Checks on Windows

- **Tests:** `gofmt -l`, `go vet ./...`, `go test ./...` and the UI tests (184) pass. `go test -race` cannot run on Windows; CI does it.
- **Teeth:** 27 faults in the first round and 29 in the second were put into a copy of the tree, one at a time, and each was confirmed to be in effect. A test failed for every one, in the end: six and then four first broke nothing, and the missing cases were added. The harbour fault below came after that run; its test failed before the fix.
- **Real clients:** Terraform applied and destroyed the azure-aks, aws-serverless, gcp-run-pubsub and azure-basic examples together, with kubectl on the cluster. `/api/resources` gave 34 resources without the system namespaces and 45 with them, and the map's own count followed. In the second round the same four were applied again: 29 on the map and 29 from the API, 14 Lambda calls answered 200, and riders were seen on the streets while more calls ran. All four were destroyed.
- **`az` controls:** in the first round, storage upload, download, snapshot, lease and delete behaved as before. In the second, `az cloud show`, `group list` and `aks list` did.
- **A plan and a public bucket:** a real `terraform plan -destroy` marks networks and subnets on the map, and a bucket with a public policy is marked "Public".
- **Speed:** 4,564 resources are built in about 116 ms, and the page went on at over 100 frames a second while the map moved. First round: 4,981 resources in 185 ms. A benchmark before the map was built drew 5,000 pictures in about 13 ms with PixiJS, against 124 ms with Canvas 2D and 183 ms with SVG. In the finished map a frame took about 34 ms at that size, measured in a small browser pane and with the wait for the next frame included.
- **Review:** the whole diff was reviewed twice. Eight faults were fixed, among them: hiding system pods drew them as deleted, and a push subscription could be joined to the wrong Cloud Run service. Looking at the pictures afterwards found one more, a city's name written over its network.
- **Review, second round:** three faults were fixed. With AWS alone, public addresses could stand past the end of the quay. The scenery stood still for good once the tab had been hidden. The land ran out behind a very large city. The last two have no test, because they are in the drawing code. The land was looked at again with 4,564 resources after the fix; the hidden tab was not tried by hand.

## What to check on the Mac

1. `node --test 'test/ui/*.test.js'`, `go vet ./...`, `go test ./...`, and `go test -race ./internal/core ./internal/ui ./internal/engines/k3s`.
2. Build, start, and open `http://localhost:4700/?fixture` in Safari and in Chrome. Look at each zoom level, the Greek text (it uses the system's own fonts) and the trackpad: two fingers or a pinch zoom, and a drag moves the map. Say whether two fingers should move it instead.
3. Look at Hagia Sophia from the farthest zoom to the nearest, and at the ships and people. Hide the tab, come back, and see that they still move.
4. Turn on Reduce Motion in System Settings and reload: nothing should move.
5. Apply `examples/terraform/azure-aks` on a live server, tick and untick "system namespaces", and see that nothing is drawn as deleted.
6. Replay a run, export a PNG, switch to Classic and back, and reload.

Neither Safari nor a real trackpad was tried on Windows, and neither was a screen reader.

## Installed for this job, on the Windows machine

All of it is project scope, in the main checkout, and ignored through `.git/info/exclude`, so none of it is in the repository.

- `.claude/skills/`, recorded in `skills-lock.json`: `pixijs`, `pixijs-3d`, `pixijs-sound`, and nine isometric skills from `0xheycat/isometric-game-skills`.
- `.claude/settings.json`: the plugins `frontend-design` and `security-guidance`, both from `claude-plugins-official`.
- **Not installed:** `diagnosing-bugs`. No source for it was found, and Bryan said to go on without it.

## How the work left `main`

The first files were written in the main checkout, before Bryan asked for a branch. They were 20 untracked files. They were copied to the new worktree, their hashes were compared and matched, and only then were they removed from the main checkout. No commit was ever made on `main`.

## Disk and Docker

- Free space went from 254 GB to 249 GB. No clearing was needed.
- All containers this job made are gone. `docker volume prune -f` found nothing to remove. Three old containers and four named database volumes on the machine belong to other projects and were left alone.

## Counts

`docs/SHORTCOMINGS.md`: **33** in total, from 34. Known limits **31**, from 32: the hidden system namespaces are lifted. Deferred work 0 and findings 2, unchanged. ROADMAP has 198 Shipped entries, from 197.
