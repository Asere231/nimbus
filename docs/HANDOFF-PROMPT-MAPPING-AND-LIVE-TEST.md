# Handoff: historical buildings, the live test, and what could come next

Written 2026-12-25 on Bryan's Mac. Branch `constantinople-3d`. **Nothing is merged.** Bryan
decides, after he has looked at it and tried the trackpad, a phone and the night.

## Where it stands

1. **The mapping he approved is built.** 85 kinds of building, each for what a resource does:
   [the mapping](CONSTANTINOPLE-MAPPING.md) and [the catalogue](CONSTANTINOPLE-CATALOGUE.md).
   His two changes:
   - The AWS and Google Cloud cities have landmarks whose form is described: Justinian's
     granary on Tenedos and the Basilike Stoa. The Horrea Alexandrina and the Capitol were
     dropped, because their form is not known. What is not known of the two that were built
     (heights, roofs, the granary's front) is said in the catalogue, not guessed in silence.
   - Hagia Sophia is one model, used once, with her own name. Parish churches are two other
     models a tenth of her size, scenery without names.
2. **The Map draws the same buildings**, cast from the 3D models by `map-cast.js`, so the two
   views cannot disagree.
3. **A chariot runs seven laps** when Nimbus records that a function ran, and never otherwise.
4. **The live test is done**: [every type, one at a time](MAP-LIVE-TEST.md). 194 of 199 rows
   pass, and 5 are types Nimbus refuses to create. The faults it found are listed there, and
   all are fixed.
5. **The tests were weaker than first said.** Faults were put into the code on purpose to see
   whether a test notices. The first count, 26 of 26, was wrong: the runner's copy lacked a file,
   so it failed with no fault in it. Repaired, and with a control, 20 of 39 were noticed. Tests
   were added, and two guards that decided nothing were removed. Now every one is noticed.

## Measured on this Mac, frames a second while the camera moves

| | Whole empire | City | Street |
|---|---|---|---|
| 64 resources | 114 | 135 | 146 |
| 1,000 resources | 103 | 123 | 135 |
| 1,000, night | 89 | 122 | 115 |
| Safari's engine, 64 | 60, its limit | 60 | 60 |

The floor is 60. Opening takes under 2 s at 1,000 resources. No accessibility fault by axe, no trouble
at any width tried, the four touch gestures work on an emulated phone.

## How to test it again

- `node --test 'test/ui/*.test.js'` and `go test ./...`.
- `test/ui/map-mapping.test.js` reads the approved document. Change the document first.
- The live harness was a scratch program and is not in the repository. Its six checks are
  listed in the report. The sixth, reading every body for the names of other resources
  without the map's code, found most of the faults.
- When faults are injected into a copy, run the untouched copy first. It has to pass.
- A test that compares two whole nodes of the model prints all of it when it fails, and
  took 10 GB of memory doing so. Compare keys.

## What could come next, best first

Nothing here is built. Bryan picks. No mocks were made.

| # | What | Why | Cost | Risk | Frames |
|---|---|---|---|---|---|
| 1 | **The view from above** (8 on the last list): Fit fills the window with the city, less empty sky and no torn edge in the haze | It is the first thing one sees after the flight, and at 200 resources the buildings are lost among the houses | medium | low | none |
| 2 | **Quarters in the order of the work**: entrance, compute, data, within each group | Today the order comes from names. "What talks to what" would be read from the streets as well as the ribbons | medium | medium: everything moves once | none |
| 3 | **Ribbons bundled by quarter from afar**, one with a number, that open as one comes near | At 270 resources several hundred thin lines cross the city | medium | low | better |
| 4 | **The cloud's button follows the camera** | It says Azure while one stands in the AWS city | small | low | none |
| 5 | **Follow a call**: a rider goes on from the function to what it called, where the record has both | Behaviour across several resources in one look | medium | medium: only where the record proves it | none |
| 6 | **Messages waiting, as people on the steps** | The most asked question about a queue. Nimbus has to report the number first | medium, in Go too | low | none |
| 7 | **Moonlight with more depth**: light from the doors on the street, darker backs, a brighter ring round what is chosen (11, improved) | The night is even; what runs could stand out more | small | low | about 5% |
| 8 | **People close up** (12): they turn as they walk and move their legs | The street is where the figures look simplest | medium | low | a little |
| 9 | **A replay step in under 0.3 s**: change the buildings that changed, not the town | About a second at 73 resources | medium | medium | none |
| 10 | **No freeze while a very large world is built** (13) | 4 to 9 s at 10,000 | large | medium | none |
| 11 | **Landmarks grow with the evidence**: the Capitol, the baths of Zeuxippus, the Horrea, if Bryan finds a drawing he trusts | He asked for history and not invention | small each | none | none |
| 12 | **The live harness in the repository**, run by hand before a release | It found a dozen faults that 340 tests had not | small | low | none |
| 13 | **Rain, harbour bells, a crowd**: weather and sound | Only for the mood | medium | medium: it may tire | a little |

Known limits are in the report under "Still open".
