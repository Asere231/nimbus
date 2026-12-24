# Handoff — the Constantinople map, and system namespaces

Written 2026-12-24 on Windows. It assumes you have no context from earlier sessions.

- **Repository:** Nimbus, an offline cloud emulator in Go for Azure, AWS and GCP. The main module uses the standard library only. Read `CLAUDE.md` at the root first.
- **Branch:** `constantinople`, in its own worktree at `C:\Users\Bryan\Desktop\nimbus-constantinople`. It starts from `main` at `b079d9a`.
- **`main` is untouched.** Nothing is merged or pushed to it until Bryan approves the screenshots. If he rejects the redesign, delete the branch (here and on GitHub) and the worktree, and `main` is as it was.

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

- **Tests:** `gofmt -l`, `go vet ./...`, `go test ./...` and the UI tests (168) pass. `go test -race` cannot run on Windows; CI does it.
- **Teeth:** 27 faults were put into a copy of the tree, one at a time, and each was confirmed to be in effect. A test failed for every one, in the end: six first broke nothing, and the missing cases were added.
- **Real clients:** Terraform applied and destroyed the azure-aks, aws-serverless, gcp-run-pubsub and azure-basic examples together, with kubectl on the cluster. `/api/resources` gave 34 resources without the system namespaces and 45 with them, and the map's own count followed.
- **`az` controls:** storage upload, download, snapshot, lease and delete behave as before.
- **A plan and a public bucket:** a real `terraform plan -destroy` marks networks and subnets on the map, and a bucket with a public policy is marked "Public".
- **Speed:** 4,981 resources are laid out in 185 ms. A benchmark before the map was built drew 5,000 pictures in about 13 ms with PixiJS, against 124 ms with Canvas 2D and 183 ms with SVG. In the finished map a frame took about 34 ms at that size, measured in a small browser pane and with the wait for the next frame included.
- **Review:** the whole diff was reviewed twice. Eight faults were fixed, among them: hiding system pods drew them as deleted, and a push subscription could be joined to the wrong Cloud Run service. Looking at the pictures afterwards found one more, a city's name written over its network.

## What to check on the Mac

1. `node --test 'test/ui/*.test.js'`, `go vet ./...`, `go test ./...`, and `go test -race ./internal/core ./internal/ui ./internal/engines/k3s`.
2. Build, start, and open `http://localhost:4700/?fixture` in Safari and in Chrome. Look at each zoom level, the Greek text (it uses the system's own fonts) and the trackpad: two fingers or a pinch zoom, and a drag moves the map. Say whether two fingers should move it instead.
3. Turn on Reduce Motion in System Settings and reload: nothing should move.
4. Apply `examples/terraform/azure-aks` on a live server, tick and untick "system namespaces", and see that nothing is drawn as deleted.
5. Replay a run, export a PNG, switch to Classic and back, and reload.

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
