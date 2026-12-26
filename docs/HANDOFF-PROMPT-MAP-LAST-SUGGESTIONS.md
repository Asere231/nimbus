# Handoff: the last suggestions for the Constantinople map

Written 2026-12-25 on Bryan's Mac, branch `constantinople-3d`. Bryan's brief was to build what
was still suggested, except the freeze at 10,000 resources and rain, bells and a crowd. Nothing
is merged: that is Bryan's to approve.

## What was built

| # | What | Result | Where |
|---|---|---|---|
| 1 | A faster replay step | 62 to 69 ms over a real run of 73 steps, 0.6 to 1 s before; 0.15 s at 1,000 resources. The ground is laid out once for a run | `stepModel` in `map-model.js`, `rebuild` in `map-view.js` |
| 2 | A quarter of namespaces that keeps its shape | One more moves 20% of it on average, 66% before. More than half moves in 9 of 125 tries, 85 before. A test holds it under 30% | `inSlots` in `world-layout.js` |
| 3 | An Azure VM really off and on | `deallocate`, `powerOff`, `start`, `restart` stop and start the container; files stay; the map shows it in shade | `vm_power.go` |
| 4 | People who walk | Legs and arms swing, steps match the pace, they turn round in 1.3 s. The frame rate is unchanged | `personAt` in `world-life.js`, `WALKS` in `world-scene.js` |
| 6 | A deleted Log Analytics workspace | Kept 14 days and recoverable, as on Azure, or forgotten for good with `force` | `loganalytics_deleted.go` |
| 7 | The five types that could not be made | Elastic IP, NAT gateway and network ACL are real records with their rules. A route has no id in AWS, so it is the road from its table. An Event Grid private endpoint connection is refused by name | `ec2_addresses.go`, `ec2_nat.go`, `ec2_networkacl.go`, `ec2_routes.go` |
| 8 | The Capitol, the baths of Zeuxippus, the Horrea | Looked for, and no measured drawing found. Not built | `CONSTANTINOPLE-MAPPING.md` |

Frames a second at 1,000 resources, whole empire / city / street: 103 / 98 / 143 by day and
92 / 83 / 118 by night. The floor is 60.

## Good to know

- **A plain `terraform destroy` and `apply` brings a workspace's rows back.** azurerm sends
  `force=false`, which is Azure's soft delete. To start empty:
  `features { log_analytics_workspace { permanently_delete_on_destroy = true } }`, or
  `az monitor log-analytics workspace delete --force`.
- Two answers are Nimbus's choice, because Microsoft's pages do not say: 409 for `restart` on a
  VM that is off, and 409 for a deleted workspace's name in another region.
- The slots of item 2 are for a quarter with three yards or more. Used everywhere they made a
  world of 1,000 resources a third larger and a quarter slower to draw.
- The 2D map was left alone. There one more namespace still moves about 80% of its quarter.
- **The Mac was brought down twice in this job**, by node working out the difference of two
  very long texts in a failing test. CLAUDE.md has the rule that came of it.
- Security reviews during the job found gaps in what EC2 asks a policy about. They are closed
  and tested: a resource named two ways, an id in another casing, a key pair by its id.

## Not tried

- All clicks and gestures were simulated. A trackpad, a phone and the night are Bryan's to judge.
- Windows was tried by CI only.

## What could come next

| What | Why | Cost |
|---|---|---|
| Release what is on this branch, once Bryan has looked at it | Everything since 0.29.0 waits here | small |
| The baths of Zeuxippus from the report of the dig | It is the one of the three with a plan in print. It needs a scan of Casson and Talbot Rice, or of Bassett's plan | medium |
| The same calm for quarters on the 2D map | See above | medium |
| No freeze at 10,000 resources, and rain, bells and a crowd | Kept back by Bryan | large, medium |
