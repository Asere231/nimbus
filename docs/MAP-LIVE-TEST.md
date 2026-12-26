# The map, tested live, one resource at a time

Made on 2026-12-25 on Bryan's Mac, on the branch `constantinople-3d`, with real servers and
real containers. Every row was looked at in the 3D world the moment the resource existed.

**197 of the 197 rows that can be made pass.** In the first run 5 could not be created. Since
2026-12-26 three of them can, an AWS route turned out to be no resource (it has no id, and is
the road from its table), and an Event Grid private endpoint connection is refused by name.

## How each one was checked

For every new resource, by a program that does not use the map's own code for the answers:

1. The number of resources in the API, in the world and in the top bar is the same.
2. The building is the one approved in [the mapping](CONSTANTINOPLE-MAPPING.md).
3. Its label is the resource's name, and the search finds it.
4. The camera flies to it, and **a real click on it** opens the inspector on it, which says
   the building's Greek name.
5. Every connection names the field it was read from, and both ends exist.
6. The other way round: every ID and every address in its body that belongs to another
   resource here is drawn as a connection. This is what found the most.

**It can be run again**, by hand before a release, against whatever a Nimbus holds:

```bash
node test/map-live/check.mjs --matrix=/tmp/map-matrix.json
```

It needs Google Chrome and no package. `--view=map` looks at the 2D map, `--only=NAME` at a
few, `--shots=DIR` keeps a picture of what is wrong and `--missing` lists the types that were
not there. The matrix grows from run to run, so several stacks make one table.
`node test/map-live/speed.mjs URL night` measures how fast it is drawn. What should be there
is worked out in `test/map-live/judge.mjs` from the server and the mapping, never from the
map's code, and `test/ui/map-live.test.js` tests that. The clicks are the browser's own
events and still simulated: a trackpad, a phone and the night are for a person.

| | |
|---|---|
| Checks of one resource | 742, of 305 different resources |
| Steps, each with a count | 271 |
| Most at once | 278 resources, 13 containers |
| The NovaBank stack | 40 of 40 Terraform resources, one at a time, and once all together |

**The clients:** Terraform with azurerm 4.81.0 for NovaBank, aws-cli, gcloud and kubectl. The
other Azure types were made with ARM requests written for this, not with Terraform or `az`.

### The run with the program in the repository (2026-12-25, evening)

Over a server with 190 resources made with ARM, aws-cli and REST calls, a second one with
Terraform stacks, a function and a real cluster with a deployment made by kubectl, and the
example sets of 64 and 226. In 3D and on the 2D map, "nothing wrong" at the end.

**186 of the 198 types in the mapping were there and pass.** The other 12 were not in this
run, and passed or could not be made in the first one: `eip`, `natgateway`, `networkacl` and
`route` of EC2, an EKS add-on and Fargate profile, a Cloud Function, an alert, and four of Event
Grid (a CA certificate, a private endpoint connection, and the subscriptions of a namespace
topic and of a system topic).

It cannot notice everything. A click that lands 60 pixels beside a large building still
counts when it opens the right one. All its clicks and gestures are simulated.

| Found by it | Now |
|---|---|
| A quarter with yards of many sizes took nine times the land it needed, and one of 240 buildings and 30 namespaces took 16 seconds to lay out, now 0.2. This came with the new order of the quarters, a few hours before | A full band takes another row, and yards stand against each other |
| A queue was not joined to its dead letter queue | It is |
| A click on a name plate chose what is behind it | It chooses what it names |
| A chosen quarter or network could lose its name to what it holds, and on the 2D map a chosen namespace had none from far off | What is chosen is always named |
| On a phone the third city had no name from above | It has |

### The run after the last suggestions (2026-12-25, night)

A server with a VPC made by Terraform, two Azure VMs, one of them deallocated, a topic, a
bucket and a network. 24 resources in 3D and on the 2D map, 51 clicks, nothing wrong, no
error in the console. A replay of 73 steps through the page's own controls took 62 to 69
milliseconds a step. A deallocated VM stands in shade and says so, and a route whose NAT
gateway is gone reads "blackhole, for 0.0.0.0/0" in its table's inspector.

### The run on Windows (2026-12-26)

Windows 11, Chrome 159, a screen of 1920 by 1080 at 150%. A server with five Terraform stacks
(30 resources, 31 with a queue added later), the example set of 64, and a server with 1,033 resources made with
plain API calls. In 3D and on the 2D map 94 resources were checked in each, nothing wrong.

| Frames a second at 1,033 resources | empire | city | street |
|---|---|---|---|
| Radeon (built in), day / night | 75 / 73 | 77 / 75 | 93 / 89 |
| RTX 3060, day / night | 144 / 144 | 109 / 109 | 142 / 133 |

Measured in a window of 1280 by 632 at 1.5 pixels to a point, with the screen's own limit on.
Opening took 4.0 s (Radeon) and 5.3 s (RTX) in a browser that had never seen the page, and
2.2 and 2.6 s after that.

- **Chrome takes the Radeon by itself**, although the page asks for the fast card. To choose:
  `--force_high_performance_gpu` or `--force_low_power_gpu`.
- **`speed.mjs` is too hard on the Radeon.** It lifts the screen's limit and draws four pixels
  to a point: 42 to 85 frames there, and over the whole empire single frames of 0.4 s, because
  an upload waits for a graphics card that is never idle. With the limit on, none took
  longer than 24 ms.
- Found and fixed: the back of the avenue's covered walk showed a line of dots on the Radeon.
  Two faces lay on one plane.

## What was found and fixed

| Expected | What happened | Now |
|---|---|---|
| A web app that names its database's address is joined to it | Nothing was drawn, although the address was exact. The same for Redis, a connection string, a vault's reference, a queue's URL and a gateway's backend | An exact address in any field is a connection, in all three clouds. Part of one is not |
| Traffic Manager's road to API Management stays inside | It left for an inn outside | It goes to the service |
| A Pub/Sub push to a Cloud Run service by its own name reaches it | It went to an inn outside | It goes to the service |
| A policy assignment is joined to its policy | Not when the policy was at the subscription | It is |
| The four services of a storage account are offices, as approved | They were counted and never drawn | They are drawn, each by its own name |
| A site's settings row is no building | It stood as a second workshop | It is counted, not drawn, and the top bar's tooltip says so |
| A function that holds a queue's URL "names the address of" it | It "delivers to" the queue, because the setting was called `QUEUE_URL` | What somebody called a setting decides nothing |
| A layer, a route to the internet and an image family are whole | The inspector said that they name something Nimbus does not hold | It does not |
| Something deleted leaves a ruin for a while | Its neighbours closed up over the plot, and nearly always nothing was left: 0 in a destroy of 40 | Every one does, on a plot that is empty |
| Every run in the list can be replayed | A function app's host polls its queue every other second. That pushed the creations out of a memory-only server's record: the run changed its name and answered 404, and no run ever ended | What was built is kept apart from the calls, and five minutes without a change end a run |
| A call to a storage account rides to the account | It rode to the gate, because the path does not say which account | The record says which account, vault or topic was reached |
| The record that a function ran is no API call | It read "undefined" in the feed, was counted as a call and could be named as the cause of a change | It reads RUN and is neither |
| The camera sees past scaffolding | It stopped behind some | It counts as high as it is drawn |
| `127.0.0.1` in a setting is no connection | It could be drawn to the one service that answers there, when Nimbus is started with `--host 127.0.0.1`. Found by the review afterwards | A number, or a host that needs a path, is nobody's name |
| A card is as wide as what is on it | Long Greek names ran over its edge | It is |

## Behaviour

| Tried | Result |
|---|---|
| Nothing happens | No rider. What rides is exactly what Nimbus recorded, compared with the event stream |
| A read, a change | The read is counted and sends nobody. The change sends a rider |
| A function runs | A chariot, for a Lambda and a Cloud Function. None for a container app. The track is empty before and after |
| Scale 3 to 5 and back | 5 houses, then 3, on one plot |
| Stop and start: EC2, Compute Engine, a web app | In shade, then lit |
| An app that cannot start | Failed, and gone once it is deleted |
| Clusters: EKS, AKS, GKE | Creating, nodes, pools, a deployment, a service, 1 to 3 pods, all gone on delete |
| Kill the server, start it again, with `--persist` | The same resources, each building in the same place, and a clean Terraform plan |
| Replay of 114 steps | At each step tried, the number the record gives, in both views |
| `terraform destroy` | Counted once a second. In 82 of 89 looks the same as the API, the rest a moment behind |
| Delete all with 273 resources | 13 seconds, 13 containers gone, the three accounts left |
| 3D, Map and Classic | The same resources, buildings and states |
| Search | As many as the API's names and types hold |

## Still open

- After something selected is deleted, the browser's console has one 404 for it. Nothing is
  wrong on the page.
- Trackpad, a real phone and the night are for Bryan to judge.

## Azure: 139 pass

| Type | Building | Tried with | State shown | Connections, all from a field | Result |
|---|---|---|---|---|---|
| `microsoft.alertsmanagement/alerts` | Σκοπιά | … ×1 | no status reported | → refers to ag-a; → names the address of kvsweep1; → refers to kvsweep1; → refers to al | pass |
| `microsoft.apimanagement/service` | Ἐπὶ τῶν δεήσεων | apim-partner-novabank-us-a-lab ×8 | Succeeded | → network snet-partner | pass |
| `microsoft.app/containerapps` | Νεώριον | app-a ×2 | Succeeded | → runs ← env-a | pass |
| `microsoft.app/jobs` | Δρόμων | job-a ×2 | Succeeded | → runs ← env-a | pass |
| `microsoft.app/managedenvironments` | Λιμήν τοῦ Νεωρίου | env-a ×2 | Succeeded | ← runs in app-a; ← runs in job-a | pass |
| `microsoft.authorization/locks` | Ἅλυσις | keep ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.authorization/policyassignments` | Ἔπαρχος | need-tag-rg ×2 | Succeeded | → refers to need-tag | pass |
| `microsoft.authorization/policydefinitions` | Ἔπαρχος | need-tag ×2 | Succeeded | ← refers to need-tag-rg | pass |
| `microsoft.authorization/roleassignments` | Χρυσόβουλλον | … ×2 | Succeeded | → grants on rg-sweep | pass |
| `microsoft.cache/redis` | Νυμφαῖον | redis-novabank-us-a-lab ×8 | Succeeded | ← names the address of app-account-opening-novabank-us-a-lab; ← names the address of app-aml-novabank-us-a-lab; ← names the address of app-card-lifecycle-novabank-us-a-lab; ← names the address of app-fraud-novabank-us-a-lab; ← names the address of app-payment- | pass |
| `microsoft.compute/availabilitysets` | Κολληγιᾶτοι | avail-a ×2 | Succeeded | ← refers to vm-a | pass |
| `microsoft.compute/disks` | Πιθεών | disk-a ×2 | Succeeded | ← refers to img-a; ← refers to snap-a; ← refers to vm-a | pass |
| `microsoft.compute/galleries` | Εἰκονογραφεῖον | gal_a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.compute/images` | Εἰκονογραφεῖον | img-a ×2 | Succeeded | → refers to disk-a | pass |
| `microsoft.compute/proximityplacementgroups` | Κολληγιᾶτοι | ppg-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.compute/snapshots` | Πιθεών | snap-a ×2 | Succeeded | → refers to disk-a | pass |
| `microsoft.compute/sshpublickeys` | Σφραγίς | key-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.compute/virtualmachines` | Οἰκία | vm-a ×2 | Succeeded | → refers to avail-a; → network nic-a; → refers to disk-a; ← refers to cpu-high | pass |
| `microsoft.compute/virtualmachines/extensions` | Προσθήκη | mon ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.compute/virtualmachinescalesets` | Συνοικία | vmss-a ×2 | Succeeded | → network snet-a; ← refers to as-a | pass |
| `microsoft.containerinstance/containergroups` | Νεώριον | aci-a ×2 | Succeeded | → network snet-a | pass |
| `microsoft.containerregistry/registries` | Κεραμεῖον | acrsweep ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.containerservice/managedclusters` | Μονή | aks-a ×1 | Creating | → network snet-a; ← refers to MC_rg-sweep_aks-a_eastus | pass |
| `microsoft.containerservice/managedclusters/agentpools` | Συνοικία | user1 ×1 | Succeeded | none, and none is claimed | pass |
| `microsoft.dbformysql/flexibleservers` | Γενικόν | mysql-a ×2 | Succeeded | → network snet-a | pass |
| `microsoft.dbforpostgresql/flexibleservers` | Γενικόν | psql-reporting-novabank-us-a-lab ×56 | Succeeded | → refers to psql-ledger-novabank-us-a-lab; ← names the address of func-novabank-us-a-lab | pass |
| `microsoft.documentdb/databaseaccounts` | Χαρτοφυλάκιον | cosmos-a ×2 | Succeeded | → refers to snet-a | pass |
| `microsoft.eventgrid/domains` | Λογοθέσιον τοῦ δρόμου | egd-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/domains/eventsubscriptions` | Ἀλλαγή | es-d ×2 | Succeeded | → delivers to stsweep | pass |
| `microsoft.eventgrid/domains/topics` | Δρόμος | dt1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/domains/topics/eventsubscriptions` | Ἀλλαγή | es-dt ×2 | Succeeded | → delivers to stsweep | pass |
| `microsoft.eventgrid/eventsubscriptions` | Ἀλλαγή | es-st ×2 | Succeeded | → delivers to stsweep | pass |
| `microsoft.eventgrid/namespaces` | Λογοθέσιον τοῦ δρόμου | egns-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/cacertificates` | Σφραγίς | ca1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/clientgroups` | Ἀλλαγή | sensors ×4 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/clients` | Ἀλλαγή | sensor1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/permissionbindings` | Χρυσόβουλλον | pb1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/topics` | Δρόμος | nt1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/topics/eventsubscriptions` | Ἀλλαγή | es-n ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/namespaces/topicspaces` | Δρόμος | ts1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventgrid/partnernamespaces` | Ἔμβολος τῶν Βενετῶν | egpn-a ×2 | Succeeded | → refers to egpr-a | pass |
| `microsoft.eventgrid/partnerregistrations` | Ἔμβολος τῶν Βενετῶν | egpr-a ×2 | Succeeded | ← refers to egpn-a | pass |
| `microsoft.eventgrid/systemtopics` | Δρόμος | egst-kv ×3 | Succeeded | → events from kvsweep1 | pass |
| `microsoft.eventgrid/systemtopics/eventsubscriptions` | Ἀλλαγή | al ×3 | Succeeded | → delivers to ag-a; ← refers to … | pass |
| `microsoft.eventgrid/topics` | Δρόμος | egt-novabank-us-a-lab ×8 | Succeeded | ← names the address of func-novabank-us-a-lab | pass |
| `microsoft.eventgrid/topics/eventsubscriptions` | Ἀλλαγή | es-t ×2 | Succeeded | → delivers to stsweep | pass |
| `microsoft.eventhub/namespaces` | Ἀγωγός | ehsweep ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventhub/namespaces/authorizationrules` | Σφραγίς | app ×4 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventhub/namespaces/eventhubs` | Ἀγωγός | hub1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventhub/namespaces/eventhubs/authorizationrules` | Σφραγίς | r ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventhub/namespaces/eventhubs/consumergroups` | Κρουνός | cg1 ×4 | Succeeded | none, and none is claimed | pass |
| `microsoft.eventhub/namespaces/networkrulesets` | Φρουρά | default ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.insights/actiongroups` | Βίγλα | ag-a ×2 | Succeeded | ← refers to cpu-high | pass |
| `microsoft.insights/autoscalesettings` | Ἀννώνα | as-a ×2 | Succeeded | → refers to vmss-a | pass |
| `microsoft.insights/components` | Βιβλιοθήκη | appi-a ×2 | Succeeded | → logs to log-a | pass |
| `microsoft.insights/diagnosticsettings` | Νοτάριος | diag-a ×2 | Succeeded | → logs to log-a | pass |
| `microsoft.insights/metricalerts` | Σκοπιά | cpu-any ×3 | Succeeded | → refers to ag-a; → refers to vm-a | pass |
| `microsoft.keyvault/vaults` | Σκευοφυλάκιον | kv-novabank-us-a ×8 | Succeeded | none, and none is claimed | pass |
| `microsoft.logic/workflows` | Μαγναύρα | logic-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.managedidentity/userassignedidentities` | Χαραγή | id-a ×2 | Succeeded | → may act on rg-sweep | pass |
| `microsoft.management/managementgroups` | Παλάτιον | mg-lab ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/applicationgateways` | Τετράπυλον | agw-a ×2 | Succeeded | → names the address of web-a; → public address pip-a; → network snet-a | pass |
| `microsoft.network/applicationsecuritygroups` | Φρουρά | asg-dep ×4 | Succeeded | ← refers to dep-a | pass |
| `microsoft.network/azurefirewalls` | Φρούριον | fw-a ×2 | Succeeded | → refers to fwp-a; → public address pip-c; → network AzureFirewallSubnet | pass |
| `microsoft.network/bastionhosts` | Χαλκῆ | bas-a ×2 | Succeeded | → public address pip-a; → network AzureBastionSubnet | pass |
| `microsoft.network/dnszones` | Νοτιτία | lab.example ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/firewallpolicies` | Ἔπαρχος | fwp-a ×2 | Succeeded | ← refers to fw-a | pass |
| `microsoft.network/loadbalancers` | Ἀγορά | lb-a ×2 | Succeeded | → public address pip-b; ← refers to nic-a; ← refers to pls-a | pass |
| `microsoft.network/natgateways` | Κομμέρκιον | nat-a ×2 | Succeeded | → public address pip-a; → public address ippre-a; ← refers to snet-a | pass |
| `microsoft.network/networkinterfaces` | Πρόθυρον | nic-a ×2 | Succeeded | → refers to asg-a; → refers to lb-a; → network snet-a; → guarded by nsg-a; ← network vm-a | pass |
| `microsoft.network/networksecuritygroups` | Φρουρά | nsg-a ×2 | Succeeded | ← guarded by nic-a; ← guarded by snet-a | pass |
| `microsoft.network/networksecuritygroups/securityrules` | Φρουρά | allow-https ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/networkwatchers` | Σκοπιά | nw-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/privatednszones` | Νοτιτία | privatelink.database.windows.net ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/privatednszones/virtualnetworklinks` | Νοτιτία | link-a ×2 | Succeeded | → refers to vnet-a | pass |
| `microsoft.network/privateendpoints` | Διαβατικά | pe-eg ×3 | Succeeded | → private link egns-a; → network snet-a | pass |
| `microsoft.network/publicipaddresses` | Σκάλα | pip-a ×9 | Succeeded | ← public address agw-a; ← public address bas-a; ← public address nat-a; ← refers to to-pip | pass |
| `microsoft.network/routetables` | Μίλιον | rt-a ×2 | Succeeded | ← routes from snet-a | pass |
| `microsoft.network/routetables/routes` | Μιλιάριον | to-fw ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/trafficmanagerprofiles` | Φάρος | tm-child ×7 | Succeeded | ← refers to to-child | pass |
| `microsoft.network/trafficmanagerprofiles/azureendpoints` | Φάρος | to-pip ×2 | Succeeded | → refers to pip-a | pass |
| `microsoft.network/trafficmanagerprofiles/externalendpoints` | Φάρος | client-apim-us-a ×5 | Succeeded | → sends traffic to apim-client-novabank-us-a-lab | pass |
| `microsoft.network/trafficmanagerprofiles/nestedendpoints` | Φάρος | to-child ×2 | Succeeded | → refers to tm-child | pass |
| `microsoft.network/virtualnetworkgateways` | Πύλη | vgw-a ×5 | Succeeded | → dedicated circuit erc-a; → VPN lgw-office; → public address pip-b; → network GatewaySubnet; ← joins cn-er; ← joins cn-office | pass |
| `microsoft.network/virtualnetworks` | Τείχη | vnet-a ×10 | land | → peering vnet-b; ← refers to link-a; ← peering vnet-b; ← joins b-to-a | pass |
| `microsoft.network/virtualnetworks/subnets` | Ῥεγεών | snet-a ×38 | land | → refers to nat-a; → guarded by nsg-a; → routes from rt-a; ← network vmss-a; ← network aci-a; ← network mysql-a; ← refers to cosmos-a; ← network agw-a; ← network nic-a; ← network pe-sql; ← network pls-a; ← refers to stsweep; ← network web-a | pass |
| `microsoft.network/virtualnetworks/virtualnetworkpeerings` | Γέφυρα | b-to-a ×4 | Succeeded | → joins vnet-a; ↔ peering vnet-a | pass |
| `microsoft.operationalinsights/workspaces` | Βιβλιοθήκη | log-a ×8 | Succeeded | ← logs to appi-a; ← logs to ContainerInsights(log-a); ← logs to diag-a | pass |
| `microsoft.relay/namespaces` | Φρυκτός | relaysweep ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.relay/namespaces/authorizationrules` | Σφραγίς | app ×4 | Succeeded | none, and none is claimed | pass |
| `microsoft.relay/namespaces/hybridconnections` | Φρυκτός | hc1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.relay/namespaces/hybridconnections/authorizationrules` | Σφραγίς | r ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.relay/namespaces/networkrulesets` | Φρουρά | default ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.resources/deployments` | Μηχανικοί | dep-a ×2 | Succeeded | → refers to asg-dep | pass |
| `microsoft.resources/resourcegroups` | Γειτονία | rg-sweep ×9 | land | ← grants on …; ← may act on id-a | pass |
| `microsoft.resources/subscriptions` | Πόλις | … ×7 | land | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces` | Λογοθέσιον τοῦ δρόμου | sbsweep ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/authorizationrules` | Σφραγίς | app ×4 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/networkrulesets` | Φρουρά | default ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/queues` | Βαθμοί | q1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/queues/authorizationrules` | Σφραγίς | r ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/topics` | Δρόμος | t1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/topics/authorizationrules` | Σφραγίς | r ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/topics/subscriptions` | Ἀλλαγή | s1 ×1 | Succeeded | none, and none is claimed | pass |
| `microsoft.servicebus/namespaces/topics/subscriptions/rules` | Ἔπαρχος | only-big ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.sql/servers` | Γενικόν | sql-a ×2 | Succeeded | ← private link pe-sql | pass |
| `microsoft.sql/servers/databases` | Κῶδιξ | db1 ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.sql/servers/firewallrules` | Φρουρά | office ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts` | Ὡρεῖον | stsweep ×14 | Succeeded | → refers to snet-a; ← refers to batchsweep; ← delivers to es-d; ← delivers to es-dt; ← events from egst-a; ← delivers to es-sys; ← delivers to es-t; ← delivers to es-st | pass |
| `microsoft.storage/storageaccounts/blobservices` | Λογιστήριον | default ×12 | no status reported | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/blobservices/containers` | Θόλος | azure-webjobs-hosts ×13 | Succeeded | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/fileservices` | Λογιστήριον | default ×12 | no status reported | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/fileservices/shares` | Κινστέρνα | share-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/managementpolicies` | Ἔπαρχος | default ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/queueservices` | Λογιστήριον | default ×12 | no status reported | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/queueservices/queues` | Βαθμοί | batch-queue-poison ×14 | Succeeded | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/tableservices` | Λογιστήριον | default ×12 | no status reported | none, and none is claimed | pass |
| `microsoft.storage/storageaccounts/tableservices/tables` | Κῶδιξ | ledger ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.web/serverfarms` | Ἔμβολος | asp-novabank-us-a-lab ×8 | Succeeded | ← runs in app-account-opening-novabank-us-a-lab; ← runs in app-aml-novabank-us-a-lab; ← runs in app-card-lifecycle-novabank-us-a-lab; ← runs in app-fraud-novabank-us-a-lab; ← runs in app-payment-rails-novabank-us-a-lab; ← runs in func-novabank-us-a-lab | pass |
| `microsoft.web/sites` | Ἐργαστήριον | app-payment-rails-novabank-us-a-lab ×20 | Succeeded | → runs ← asp-novabank-us-a-lab; → names the address of psql-payment-rails-novabank-us-a-lab; → names the address of redis-novabank-us-a-lab | pass |
| `microsoft.web/sites/slots` | Ἐργαστήριον | staging ×2 | Succeeded | → runs ← plan-a | pass |
| `microsoft.web/staticsites` | Ἐργαστήριον | swa-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.network/connections` | Γέφυρα | cn-office ×4 | Succeeded | → joins lgw-office; → joins vgw-a; ↔ VPN lgw-office | pass |
| `microsoft.network/localnetworkgateways` | Σύμμαχος Πόλις | lgw-office ×2 | Succeeded | ← VPN vgw-a; ← joins cn-office | pass |
| `microsoft.network/expressroutecircuits` | Ἐγνατία Ὁδός | erc-a ×2 | Succeeded | ← dedicated circuit vgw-a; ← joins cn-er | pass |
| `microsoft.network/virtualhubs` | Φιλαδέλφειον | vhub-a ×2 | Succeeded | → refers to vwan-a; ← refers to vpng-a | pass |
| `microsoft.network/virtualwans` | Φιλαδέλφειον | vwan-a ×2 | Succeeded | ← refers to vhub-a | pass |
| `microsoft.network/vpngateways` | Πύλη | vpng-a ×2 | Succeeded | → refers to vhub-a | pass |
| `microsoft.network/vpnsites` | Σύμμαχος Πόλις | site-a ×1 | Succeeded | → refers to vwan-a | pass |
| `microsoft.network/publicipprefixes` | Σκάλα | ippre-a ×2 | Succeeded | ← public address nat-a | pass |
| `microsoft.network/privatelinkservices` | Διαβατικά | pls-a ×2 | Succeeded | → network snet-a; → refers to lb-a | pass |
| `microsoft.network/frontdoors` | Τετράπυλον | fd-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.compute/hostgroups` | Κολληγιᾶτοι | hg-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.cdn/profiles` | Τετράπυλον | cdn-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.batch/batchaccounts` | Δρόμων | batchsweep ×2 | Succeeded | → refers to stsweep | pass |
| `microsoft.operationsmanagement/solutions` | Βιβλιοθήκη | ContainerInsights(log-a) ×2 | Succeeded | → logs to log-a | pass |
| `microsoft.recoveryservices/vaults` | Ξενών | rsv-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.dataprotection/backupvaults` | Ξενών | bv-a ×2 | Succeeded | none, and none is claimed | pass |
| `microsoft.web/sites` with `kind: functionapp` | Ιππόδρομος | func-novabank-us-a-lab ×5 | Succeeded | → runs ← asp-novabank-us-a-lab; → names the address of psql-reporting-novabank-us-a-lab; → names the address of egt-novabank-us-a-lab; → names the address of redis-novabank-us-a-lab | pass |

## AWS: 30 pass

| Type | Building | Tried with | State shown | Connections, all from a field | Result |
|---|---|---|---|---|---|
| `aws::account` | Πόλις | 000000000000 ×7 | land | none, and none is claimed | pass |
| `aws::dynamodb::table` | Κῶδιξ | orders ×5 | ACTIVE | none, and none is claimed | pass |
| `aws::ec2::eip` | see the mapping | nat-ip ×2 | in use, then free | → public address of the NAT gateway or the instance it is on | pass, 2026-12-25 |
| `aws::ec2::instance` | Οἰκία | web1 ×5 | running | → guarded by sg-…; → identity app; → key pair lab; → network subnet-…; → network shop | pass |
| `aws::ec2::internetgateway` | Λιμήν | igw-… ×5 | no status reported | → network shop; ← routes to rtb-… | pass |
| `aws::ec2::keypair` | Σφραγίς | lab ×5 | no status reported | ← key pair web1 | pass |
| `aws::ec2::natgateway` | see the mapping | nat-… ×3 | available | → network subnet; ← public address; ← routes to, for 0.0.0.0/0 | pass, 2026-12-25 |
| `aws::ec2::networkacl` | see the mapping | priv-acl and the default one ×4 | no status reported | → filters the subnet; → network | pass, 2026-12-25 |
| `aws::ec2::routetable` | Μίλιον | rtb-… ×5 | no status reported | → network shop; → routes to igw-…; → network subnet-… | pass |
| `aws::ec2::securitygroup` | Φρουρά | sg-… ×5 | no status reported | → network shop; ← guarded by hello; ← guarded by hello:1; ← guarded by web1 | pass |
| `aws::ec2::subnet` | Ῥεγεών | subnet-… ×10 | land | → network shop; ← network hello; ← network hello:1; ← network web1; ← network rtb-… | pass |
| `aws::ec2::vpc` | Τείχη | shop ×5 | land | ← network hello; ← network hello:1; ← network web1; ← network igw-…; ← network rtb-…; ← network sg-…; ← network subnet-…; ← network subnet-… | pass |
| `aws::eks::accessentry` | Χρυσόβουλλον | dev ×1 | no status reported | → refers to dev | pass |
| `aws::eks::addon` | Διακονία | vpc-cni ×1 | ACTIVE | none, and none is claimed | pass |
| `aws::eks::cluster` | Μονή | shop ×1 | CREATING | → identity app; → network subnet-…; → network subnet-…; → refers to 000000000000 | pass |
| `aws::eks::fargateprofile` | Μετόχιον | fp1 ×1 | CREATING | → identity app; → network subnet-… | pass |
| `aws::eks::nodegroup` | Συνοικία | ng1 ×1 | CREATING | → identity app; → network subnet-…; → network subnet-… | pass |
| `aws::iam::instanceprofile` | Βεστιάριον | app ×5 | no status reported | → identity app; → policy read; ← identity web1 | pass |
| `aws::iam::oidcprovider` | Σκρίνιον τῶν βαρβάρων | https://oidc.example.com ×5 | no status reported | none, and none is claimed | pass |
| `aws::iam::policy` | Χρυσόβουλλον | read ×5 | no status reported | ← policy app; ← policy app | pass |
| `aws::iam::role` | Χαραγή | app ×7 | no status reported | → policy read; ← identity app; ← identity hello; ← identity hello:1 | pass |
| `aws::iam::user` | Κλητορολόγιον | dev ×5 | no status reported | none, and none is claimed | pass |
| `aws::lambda::alias` | Δῆμος | hello:live ×5 | no status reported | none, and none is claimed | pass |
| `aws::lambda::eventsourcemapping` | Κάγκελλα | … ×1 | Enabled | → reads from orders; → calls hello | pass |
| `aws::lambda::function` | Ιππόδρομος | hello ×7 | Active | → refers to common:1; → logs to /aws/lambda/hello; → identity app; → guarded by sg-…; → network subnet-…; → network shop | pass |
| `aws::lambda::layerversion` | Στάβλος | common:1 ×5 | no status reported | ← refers to hello; ← refers to hello:1 | pass |
| `aws::lambda::version` | Μνημεῖον Πορφυρίου | hello:1 ×5 | Active | → identity app; → logs to /aws/lambda/hello; → refers to common:1; → network subnet-…; → guarded by sg-…; → network shop | pass |
| `aws::logs::loggroup` | Βιβλιοθήκη | /aws/lambda/hello ×12 | no status reported | ← logs to hello; ← logs to hello:1 | pass |
| `aws::s3::bucket` | Ὡρεῖον | shop-docs ×5 | no status reported | none, and none is claimed | pass |
| `aws::sqs::queue` | Βαθμοί | orders ×7 | no status reported | ← names the address of hello | pass |

## Google Cloud: 23 pass

| Type | Building | Tried with | State shown | Connections, all from a field | Result |
|---|---|---|---|---|---|
| `cloudfunctions.googleapis.com/function` | Ιππόδρομος | hello-fn ×1 | ACTIVE | none, and none is claimed | pass |
| `cloudkms.googleapis.com/cryptokey` | Βουλλωτήριον | k1 ×2 | no status reported | none, and none is claimed | pass |
| `cloudkms.googleapis.com/keyring` | Σκευοφυλάκιον | ring ×2 | no status reported | none, and none is claimed | pass |
| `cloudresourcemanager.googleapis.com/project` | Πόλις | nimbus-local ×7 | land | none, and none is claimed | pass |
| `compute.googleapis.com/firewall` | Φρουρά | allow-web ×2 | no status reported | → network core | pass |
| `compute.googleapis.com/instance` | Οἰκία | web ×2 | RUNNING | → network core; → network apps; → identity app@nimbus-local.iam.gserviceaccount.com | pass |
| `compute.googleapis.com/network` | Τείχη | core ×2 | land | ← network allow-web; ← network to-net; ← network rt; ← network apps; ← network web | pass |
| `compute.googleapis.com/route` | Μιλιάριον | to-net ×2 | no status reported | → network core | pass |
| `compute.googleapis.com/router` | Μίλιον | rt ×2 | no status reported | → network core | pass |
| `compute.googleapis.com/subnetwork` | Ῥεγεών | apps ×2 | land | → network core; ← network web | pass |
| `container.googleapis.com/cluster` | Μονή | gke1 ×1 | PROVISIONING | → network core; → network apps | pass |
| `container.googleapis.com/nodepool` | Συνοικία | extra ×2 | RUNNING | none, and none is claimed | pass |
| `iam.googleapis.com/serviceaccount` | Χαραγή | app@nimbus-local.iam.gserviceaccount.com ×2 | no status reported | ← identity web; ← identity web; ← identity web-00001-ef0 | pass |
| `iam.googleapis.com/workloadidentitypool` | Σκρίνιον τῶν βαρβάρων | ci-lab ×1 | ACTIVE | none, and none is claimed | pass |
| `iam.googleapis.com/workloadidentitypoolprovider` | Σκρίνιον τῶν βαρβάρων | github ×1 | ACTIVE | none, and none is claimed | pass |
| `pubsub.googleapis.com/snapshot` | Ὡρολόγιον | snap1 ×2 | no status reported | → subscribes to orders | pass |
| `pubsub.googleapis.com/subscription` | Ἀλλαγή | orders-push ×4 | ACTIVE | → subscribes to orders; → delivers to web | pass |
| `pubsub.googleapis.com/topic` | Δρόμος | orders ×2 | ACTIVE | ← subscribes to snap1; ← subscribes to orders-push; ← subscribes to orders-worker | pass |
| `run.googleapis.com/execution` | Πλοῦς | batch-91cc4 ×2 | no status reported | none, and none is claimed | pass |
| `run.googleapis.com/job` | Δρόμων | batch ×2 | CONDITION_SUCCEEDED | none, and none is claimed | pass |
| `run.googleapis.com/revision` | Σκαρίον | web-00001-ef0 ×2 | CONDITION_SUCCEEDED | → serves web; → identity app@nimbus-local.iam.gserviceaccount.com | pass |
| `run.googleapis.com/service` | Νεώριον | web ×2 | CONDITION_SUCCEEDED | → identity app@nimbus-local.iam.gserviceaccount.com; ← serves web-00001-ef0; ← delivers to orders-push | pass |
| `storage.googleapis.com/bucket` | Ὡρεῖον | nimbus-gcf-sources ×3 | no status reported | none, and none is claimed | pass |

## Kubernetes, in clusters of all three clouds: 5 pass

| Type | Building | Tried with | State shown | Connections, all from a field | Result |
|---|---|---|---|---|---|
| `nimbus.kubernetes/deployments` | Τράπεζα | shop ×2 | 0/1 ready | ← owned by shop-5cc4df4ff9 | pass |
| `nimbus.kubernetes/nodes` | Κοιτών | e65fe731118b ×6 | Ready | none, and none is claimed | pass |
| `nimbus.kubernetes/pods` | Κελλίον | shop-5cc4df4ff9-rn5dl ×6 | Pending | → owned by shop-5cc4df4ff9; → runs on b671653b7fe2; ← selects shop | pass |
| `nimbus.kubernetes/replicasets` | Χορός | shop-5cc4df4ff9 ×2 | 0/1 ready | → owned by shop; ← owned by shop-5cc4df4ff9-t86pm | pass |
| `nimbus.kubernetes/services` | Πυλωρός | shop ×5 | no status reported | → selects shop-5cc4df4ff9-t86pm | pass |

"×n" is how many times one of that type was checked. "Land" has no state: a city, a network, a
subnet or a group. → is what it names, ← what names it, ↔ what a third one joins it to. What a
resource is merely part of is left out here.
