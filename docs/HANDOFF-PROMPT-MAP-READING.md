# Handoff: eight better ways to read the 3D map

Written 2026-12-25 on Bryan's Mac. Branch `constantinople-3d`. **Nothing is merged.** Bryan
decides, after he has looked at it and tried the trackpad, a phone and the night. `main` and
the branch of the 2D map were not touched.

## What was built

Numbers 1 to 7 and 12 of [the last list](HANDOFF-PROMPT-MAPPING-AND-LIVE-TEST.md). The changelog
says what each does.

| # | What | Where |
|---|---|---|
| 1 | Fit fills the window | `fitView` in `world-flight.js`, `fitTo` in `world-geo.js` |
| 2 | Quarters in the order of the work | `inOrder` in `world-layout.js` |
| 3 | Ribbons bundled from afar | `world-bundles.js` |
| 4 | The cloud button follows the camera | `cityBefore` in `map-geo.js` |
| 5 | A rider goes on from who called | `internal/core/reached.go`, `callerResource` in each cloud |
| 6 | Messages waiting, as people | `/api/queues`, `map-queue.js`, `map-waiting.js` |
| 7 | Moonlight with depth | `world-scene.js`, `doorsOf` in `world-town.js` |
| 12 | The live test in the repository | `test/map-live`, [how to run it](MAP-LIVE-TEST.md) |

## Measured on this Mac, frames a second while the camera moves

| | Whole empire | City | Street |
|---|---|---|---|
| 64 resources | 135 | 128 | 148 |
| 1,000 resources | 106 | 102 | 145 |
| 1,000, night | 96 | 86 | 123 |

The floor is 60. Fit now shows the empire nearly twice as large, so there is more to draw in it.

A quarter of single buildings is calmer than before: one more moves about 5% of it, where
it was 10 to 44%. Where namespaces with queues stand among them, one more namespace still
moves 60 to 70%, about as before.

## Known limits

- The caller is named for a Lambda, an EC2 instance, an Azure VM with an identity of its own,
  a Compute Engine instance, a Cloud Run service and a Cloud Function. A pod, a Cloud Run job, a
  user-assigned identity, an account key and a person prove no single resource, so nobody is
  named.
- The number of waiting messages is asked for soon after a call and every 2.5 s otherwise.
- All clicks and gestures were simulated. A real trackpad, a real phone and how the night
  looks are for Bryan to judge.

## What could come next, best first

1, 2, 3 and 5 were built on 2026-12-25, and 6 was looked for and not found: see
[the handoff after it](HANDOFF-PROMPT-MAP-LAST-SUGGESTIONS.md). 4 and 7 were kept back by Bryan.

| # | What | Why | Cost | Risk |
|---|---|---|---|---|
| 1 | **A replay step in under 0.3 s**: change the buildings that changed, not the town | About a second at 73 resources | medium | medium |
| 2 | **Yards that stay where they are** when one more is added | A new namespace moves most of its quarter | medium | medium |
| 3 | **People close up**: they turn as they walk and move their legs | The street is where the figures look simplest | medium | low |
| 4 | **No freeze while a very large world is built** | 4 to 9 s at 10,000 | large | medium |
| 5 | **Switching off an Azure VM** in Nimbus itself | The map can show it, the server cannot do it | small, in Go | low |
| 6 | **Landmarks grow with the evidence**: the Capitol, the baths of Zeuxippus, the Horrea, if Bryan finds a drawing he trusts | He asked for history and not invention | small each | none |
| 7 | **Rain, harbour bells, a crowd** | Only for the mood | medium | medium: it may tire |
