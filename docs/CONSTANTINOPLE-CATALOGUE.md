# The catalogue of Constantinople

What every thing on the map looks like, why, and which picture it was modelled on. The map is built to this document: `internal/ui/static/map-art.js` draws the buildings, `map-scene.js` the ground and the walls, `map-life.js` what moves.

`test/ui/map-catalogue.test.js` checks that every building the code can draw has an entry here, and that every resource type Nimbus names is listed under the building the code really gives it.

## Rules for all of it

- **The costume never replaces the fact.** A building always carries the resource's real name and its type badge. The Greek name stands beside the real one, in italic, and never alone.
- **Nothing misleads.** A type nobody mapped gets a plain house with its badge. Scenery (trees, ships, citizens, streets) has no label and no count, and the legend says it is scenery.
- **Light** comes from the left. A left wall is its own colour, a right wall is 28% darker, a roof is lighter. Every shape has the same porphyry outline, `#2a0b2e`.
- **Scale**: one plot is a diamond 128 by 64 pixels at zoom 1. A house is one plot wide and about 56 pixels high, and "as high as a house" below means that.
- **Hagia Sophia is the only building of its size**, and stands for the capital itself.
- **Roof colour is the city's**: lead blue for Azure, terracotta for AWS, green copper for GCP. Gold domes are gold everywhere.
- **Licences.** The pictures were looked at as models only. None is copied into the repository, traced or embedded. All art is drawn in code. Each picture is listed at the end with its author and licence, so the credit is given even where it is not required.
- **Where history has no answer**, the form is invented in the style of the period, and the entry says so.

## Status, for every building

| State | What is drawn | What is written |
| --- | --- | --- |
| Healthy | Windows lit, and smoke or steam where the entry says so | a green dot on the badge |
| Being built | Timber scaffolding and a small crane | "building" |
| Failed | Dark smoke and a red banner | "failed" |
| Stopped | Walls in shade, shutters closed, no light and no smoke | "stopped" |
| Being deleted | Half transparent, rubble at its foot | "deleting" |
| Deleted | Ruins with grass for fifteen seconds | "name, deleted" |
| Planned | Pale and transparent with a dashed outline | "planned" |
| No status reported | As healthy, without the lamp | an open ring on the badge |

Accepted-only resources, which Nimbus stores without running anything, stand on a dashed plot, a little pale, and have a dashed frame on their badge. A word the API uses that nobody has mapped is shown as it is, and never as healthy.

## Labels, for every building and place

- **A building's** name and badge stand under its front corner. Close up, the Greek name stands below them.
- **A place's** name stands on its own back corner. Where that is taken, it moves aside and a thin leader line joins it to its corner.
- No label covers another label, and none is put under a panel. What cannot be shown is still counted in the label of the place around it.

## Zoom

| Level | What can be seen |
| --- | --- |
| Empire | Sea, coast, fields, cities with name and count, roads between cities |
| City | Walls, main street, districts and commons with name and count |
| District | Streets, yards, houses with badges, citizens |
| Building | Full detail, name, badge, Greek name, and the inspector's facts |

## The world

### Θάλασσα, the sea

`sea`

- **For:** The internet. Not a resource, so it has no badge and no count.
- **Form:** Open water on both front sides of the empire, so the capital stands on a point as the real one does between the Propontis and the Golden Horn. Bands of depth run parallel to the coast.
- **Materials and colours:** Foam `#e9f4ee` at the stones, shallow `#4fa3a5`, open water `#2a7f93`, deep `#1b5877`. Small tesserae laid along the map diagonals.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Rows of short white wave crests, two strokes each, thinner with distance. The name is lettered along the coast: Θάλασσα, the internet.
- **Scale:** Wider than any city, never more than a third of the first view.
- **Animation:** Crests drift along the coast and fade in and out. Two merchant ships and two dromons sail up and down it, and five gulls circle. All of it is scenery and carries no data.
- **Status:** None. The sea has no state.
- **Zoom:** Empire: colour bands, crests and ships. City: foam line and quays. District and building: seldom in view.
- **Modelled on:** [picture 207](#picture-207): the hull and lateen sail of Bosphorus ships; [picture 214](#picture-214): white gulls low over blue-green water with broken white crests; [picture 142](#picture-142): the change from pale shallows to deep blue round Marmara Island

### Ακτή, the coast and its quays

`coast`

- **For:** The edge between the empire and the internet.
- **Form:** A stone quay follows every city edge that faces the sea. Between cities it turns to a sandy beach.
- **Materials and colours:** Sand `#e8d3a0`, dressed quay stone `#cfc0a0`, dark waterline `#2a0b2e`.
- **Roof:** None.
- **Doors and windows:** None. Each mooring has its own steps.
- **Ornament:** Bollards every two plots.
- **Scale:** Half a plot deep.
- **Animation:** None of its own; the crests move beside it.
- **Status:** None.
- **Zoom:** Empire: a pale rim. City: bollards and steps.
- **Modelled on:** [picture 102](#picture-102): the coast as Buondelmonti drew it: walls directly on the water, harbours cut into the shore; [picture 36](#picture-36): worn quay blocks at Andriake

### Χώρα, the land

`land`

- **For:** Ground outside the cities. Scenery, not resources.
- **Form:** Farms of ploughed strips, some along and some across, olive groves in rows, and stands of pine and cypress.
- **Materials and colours:** Gold-tan parchment `#dcb964`, six field colours between straw `#d9b95c` and green `#b9b465`, furrows `#9a7f35`.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Furrows, one line for each quarter plot.
- **Scale:** A farm is about five by four plots.
- **Animation:** None.
- **Status:** None.
- **Zoom:** Empire: patchwork behind the cities, so there is no empty desert. Closer: furrows and trees.
- **Modelled on:** [picture 104](#picture-104): the Madaba map: tan ground, single trees, small walled towns seen from above; [picture 153](#picture-153): olive terraces and cypresses round Nea Moni

### Κυπάρισσοι, Ελαίαι, Πίτυες: cypress, olive and pine

`trees`

- **For:** Scenery only.
- **Form:** Cypress: a tall narrow flame. Olive: a split trunk and a round crown. Pine: a bare trunk and a flat umbrella.
- **Materials and colours:** Cypress `#2f6b45`, olive `#8a9a5b`, pine `#3f7a4a`, trunks `#8a5a33`, porphyry outline.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Olives carry a few dark fruit.
- **Scale:** Cypress as tall as a house, olive half of that, pine a little taller.
- **Animation:** None.
- **Status:** None.
- **Zoom:** Placed on purpose: cypresses line the right-hand street of each city, olives stand in rows in groves, and gardens fill plots nobody uses. A garden holds one tree or is a paved yard with a border of flowers.
- **Modelled on:** [picture 12](#picture-12): the dense dark green of cypress; [picture 9](#picture-9): the flat umbrella crown of the stone pine; [picture 3](#picture-3): grey-green olive leaves and dark fruit; [picture 153](#picture-153): cypresses standing in lines beside a monastery

### Μέση, the main street

`mese`

- **For:** Scenery: the paved street through each city. The roads of real connections run on it.
- **Form:** A straight street behind the front wall of the city, paved with large slabs, with a colonnade on its far side.
- **Materials and colours:** Slabs `#d8ccb0`, joints `#a99a7c`, columns `#eadfc4`, gilded capitals `#d9a521`, drain line `#8d7f6b`.
- **Roof:** A tiled lean-to over the colonnade in the city’s own roof colour.
- **Doors and windows:** Open between the columns.
- **Ornament:** A bronze lamp hangs between every second pair of columns.
- **Scale:** Two thirds of a plot wide, the widest street. Side streets are half a plot.
- **Animation:** None. The lamps are lit and still.
- **Status:** None.
- **Zoom:** Empire: a pale line. City: columns and slabs. District: lamps.
- **Modelled on:** [picture 209](#picture-209): the standing colonnade of Apamea, columns close together under one entablature; [picture 33](#picture-33): the line of the Mese through the city; [picture 128](#picture-128): the small clay lamps

### Πολίται, the people

`people`

- **For:** Scenery, except riders. A rider is a recorded API call or delivery and nothing else.
- **Form:** Icon figures: a long tunic, a round head, no face. Citizen, merchant with a bale, monk in black, guard with a round shield and spear.
- **Materials and colours:** Tunics porphyry, sea blue, brick, malachite; skin `#e2b88c`; monks `#3a2230`; shields gold on red.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Merchants carry a sack. Guards stand at guard posts, the treasury and the palace, and do not walk.
- **Scale:** A man is a third as high as a house door’s wall: small, but readable at district zoom.
- **Animation:** Up to four citizens for each district and at most 90 on the whole map walk back and forth on one street each. They never cross from one resource to another, so they cannot be read as traffic. Pause and the system’s reduced motion setting stop them.
- **Status:** Riders: purple for a change, blue for a read, green for a delivery, red for a failure, always with the method and status written above.
- **Zoom:** Empire: none. City: none. District and building: shown.
- **Modelled on:** [picture 84](#picture-84): gold ground, frontal figures, the jewelled purple cloak; [picture 143](#picture-143): the short cloak and tunic of a soldier saint; [picture 202](#picture-202): loose tunics of the Great Palace floor; [picture 89](#picture-89): guards in rows with spears

### Πλοία, the ships

`ships`

- **For:** Scenery.
- **Form:** Merchantman: a round hull, high stern, one mast. Dromon: a long low hull with a row of oars.
- **Materials and colours:** Planks `#8a5a33`, sails marble `#f4ead0` with a purple cross or a red stripe.
- **Roof:** None.
- **Doors and windows:** Oar ports along the dromon.
- **Ornament:** A red pennant at the stern.
- **Scale:** A merchantman is as long as one plot, a dromon as long as one and a half.
- **Animation:** They sail along the coast and turn at its ends.
- **Status:** None.
- **Zoom:** Empire and city.
- **Modelled on:** [picture 83](#picture-83): the dromon in the Madrid Skylitzes: low hull, banked oars, raised prow; [picture 15](#picture-15): fleets seen from the side in rows; [picture 207](#picture-207): round-hulled Bosphorus traders under sail

## The parts of a city

### Ἁγία Σοφία, Hagia Sophia

`sophia`

- **For:** The Azure subscription itself: the seat of the capital. It is not a resource of its own, so it has no badge and no count, and selecting it selects the subscription. Only the capital has one.
- **Form:** The church as the Christian empire knew it. A great dome on four piers; a half dome as wide as the dome to the east and another to the west; two smaller half domes, the exedrae, out of the eastern one; and the apse at the very end. In front of it lie a double narthex and an atrium with a fountain. It points east, which here is down to the right, so the apse and the long south side face the viewer. Nothing that was added after 1453 is drawn: no minarets, no crescents, no roundels.
- **Materials and colours:** Rose plaster `#dfa58c` with courses of brick `#b4573a`, a foot of marble slabs in white, verd antique `#5f8f7a` and violet, lead domes `#7b93a4`, gold crosses.
- **Roof:** Lead sheets on every dome, with their seams drawn: twenty on the great dome, nine on each half dome. The dome is wide and shallow.
- **Doors and windows:** A ring of forty windows at the foot of the dome, all of them really there and about half of them in view; nine windows in the eastern half dome, five in each exedra; two rows of seven and five under the great south arch; two storeys of windows in the aisles. All are lit gold. The Imperial Door in the narthex is purple in a gold frame.
- **Ornament:** A gold cross on the dome, gilded crosses over the Imperial Door and on the buttresses. In the apse the Mother of God with the Child, in dark blue on gold. In the real church she is inside the half dome; here the wall is opened so that she can be seen.
- **Scale:** Five plots by four, the largest building on the map, and more than twice as high as any wall. Other churches are one plot and have one small dome in their city’s colour, so the two are never confused.
- **Animation:** The gold light of the windows and of the apse grows and fades slowly. Pause and reduced motion hold it still.
- **Status:** None. A subscription has no state that the map draws.
- **Zoom:** Empire: the dome and its cross, seen over the city. City: the cascade of domes, the ring of light, the buttresses. Building: brick courses, marble, crosses, the mosaic.
- **Modelled on:** [picture 352](#picture-352): the whole from the south: wide low dome, the great arch full of windows, paired buttresses, rose walls. Its minarets were left out; [picture 356](#picture-356): the cutaway: how dome, half domes and exedrae step down, and where narthex and atrium lie; [picture 348](#picture-348): the plan: square nave between two half circles, exedrae at the corners, apse at the end; [picture 364](#picture-364): the plan again, for the sizes of the piers and buttresses; [picture 322](#picture-322): forty windows with a rib between each two; [picture 308](#picture-308): how close together the windows stand, and the light that comes through them; [picture 310](#picture-310): the pendentives that carry a round dome on a square. They are inside, so the square block under the dome stands for them; [picture 324](#picture-324): the Theotokos: dark blue robe, the Child in gold, jewelled throne, gold ground; [picture 351](#picture-351): marble slabs of different colours, cut to mirror each other; [picture 306](#picture-306): courses of rose stone and brick beside the narthex door; [picture 354](#picture-354): the lunette over the Imperial Door, for the colours of the door; [picture 335](#picture-335): the old view across the square, for how far it rises above the houses; [picture 353](#picture-353): the omphalion floor, for the paving round it

### Κωνσταντινούπολις, the Azure city

`azure`

- **For:** An Azure subscription. The capital, in the middle and in front.
- **Form:** A square walled quarter on the point, water on two sides.
- **Materials and colours:** Lapis banner `#1f4e9c`; city ground `#e6d8b6`.
- **Roof:** Azure roofs are lead blue-grey `#6f8fa3` and brick tile.
- **Doors and windows:** Main gate in the middle of the front.
- **Ornament:** Lapis standards with a gold cross at the corners.
- **Scale:** The biggest city when it holds the most.
- **Animation:** The standards sway a little.
- **Status:** See Status below.
- **Zoom:** Empire: walls, standards, name and count. City: main street and wards.
- **Modelled on:** [picture 102](#picture-102): the walled triangle with water round it; [picture 33](#picture-33): its regions and main streets; [picture 88](#picture-88): Hagia Sophia’s grey lead domes above the roofs

### Εμπόριον, the AWS city

`aws`

- **For:** An AWS account. The trading port, on the right shore.
- **Form:** The same square quarter, with its long quay on the right-hand water.
- **Materials and colours:** Orange banner `#c8641b`; ground a little redder `#ead3ac`.
- **Roof:** AWS roofs are bright terracotta `#c4552d`.
- **Doors and windows:** Gate towards the main street.
- **Ornament:** Orange standards.
- **Scale:** By what it holds.
- **Animation:** The standards sway a little.
- **Status:** See Status.
- **Zoom:** As Azure.
- **Modelled on:** [picture 201](#picture-201): the long row of quay buildings at Chania; [picture 125](#picture-125): the traders’ square at Ostia; [picture 36](#picture-36): a granary standing on its harbour

### Πανδιδακτήριον, the GCP city

`gcp`

- **For:** A Google Cloud project. The city of scholars, on the left shore.
- **Form:** The same square quarter, with its quay on the left-hand water.
- **Materials and colours:** Green banner `#2f7d5b`; ground a little greener `#dfdcb6`.
- **Roof:** GCP roofs are malachite green `#4f8f6d`, as copper turns.
- **Doors and windows:** Gate towards the main street.
- **Ornament:** Green standards.
- **Scale:** By what it holds.
- **Animation:** The standards sway a little.
- **Status:** See Status.
- **Zoom:** As Azure.
- **Modelled on:** [picture 98](#picture-98): the tall brick hall that stands in for the University; [picture 2](#picture-2): the library front at Ephesus

### Τείχη, the walls

`walls`

- **For:** `microsoft.network/virtualnetworks`, `aws::ec2::vpc`, `compute.googleapis.com/network`. An address space.
- **Form:** A double line: a high inner wall with towers, a low outer wall before it, and a moat before that, on the two sides that face the viewer. A smaller opening is in the right-hand side.
- **Materials and colours:** Limestone `#dccfb0` with bands of five brick courses `#b4573a`; moat `#4a93a0`.
- **Roof:** Towers at the corners have low conical roofs of the city’s tile; towers between them are flat with crenels.
- **Doors and windows:** One main gate, the Golden Gate: three arches between two marble pylons, with gilded doors.
- **Ornament:** Gilded doors and a small gilded quadriga over the arch. The address range is on its label once there is room to read it.
- **Scale:** The inner wall is a little lower than a house, so what is inside can be seen.
- **Animation:** None.
- **Status:** Planned: pale and dashed.
- **Zoom:** Empire: a banded red and white line. City: towers and gate. District: crenels, and the address range.
- **Modelled on:** [picture 10](#picture-10): the restored stretch: pale stone, regular red brick bands, square towers, low outer wall in front; [picture 159](#picture-159): the gate between two towers at Belgradkapı; [picture 24](#picture-24): Yedikule and the Golden Gate’s marble pylons; [picture 144](#picture-144): the gilded horses

### Ρεγεών, a district

`districts`

- **For:** Subnets of all three clouds. An address range inside the walls.
- **Form:** A block of paved streets with houses on both sides and a boundary stone at the front corner.
- **Materials and colours:** Each district keeps one of five paving colours, chosen by its ID: olive green, pale violet, sea blue, honey, rose. Streets `#d8ccb0`.
- **Roof:** None.
- **Doors and windows:** Open to the street; no gate, because a subnet has none.
- **Ornament:** A boundary stone with a cross. The range is on its label once there is room, and in the inspector.
- **Scale:** As large as what it holds.
- **Animation:** Citizens walk its streets.
- **Status:** Planned: half transparent with a dashed edge.
- **Zoom:** Empire: a coloured square inside the walls. City: name and count. District: streets, yards, stone.
- **Modelled on:** [picture 33](#picture-33): the numbered regions of the city; [picture 54](#picture-54): houses at Serjilla standing wall to wall along narrow lanes

### Κοινά, the commons

`commons`

- **For:** Resource groups, and everything that names no subnet.
- **Form:** Open ground outside every network wall, paved like a square and kerbed, with a fountain in the middle when there is room.
- **Materials and colours:** Paving `#e3d3a6`, kerb `#8a7750`.
- **Roof:** None.
- **Doors and windows:** Open on every side, so it is never taken for a subnet.
- **Ornament:** A round fountain with a pine cone.
- **Scale:** As large as what it holds.
- **Animation:** Citizens walk its streets.
- **Status:** As districts.
- **Zoom:** City: name and count. The inspector says in words that the resource names no subnet.
- **Modelled on:** [picture 99](#picture-99): the open space before Trajan’s Market; [picture 32](#picture-32): the worn marble ground of the Forum of Theodosius

## Buildings: compute

### Μονή, cluster

`monastery`

- **For:** `microsoft.containerservice/managedclusters`, `aws::eks::cluster`, `container.googleapis.com/cluster`
- **Form:** A walled complex on its own ground: the great church stands in the middle, and nodes, deployments, pods and services stand round it as its cells, refectory and halls.
- **Materials and colours:** Alternating stone `#eadfc4` and brick `#b4573a`, courtyard `#d6c08a`.
- **Roof:** A central dome in the city’s roof colour on a tall drum, four smaller domes on the corners.
- **Doors and windows:** A deep purple west door under an arch, tall narrow windows, eight windows in the drum.
- **Ornament:** Courses of brick, a red line under the eaves, a gilded cross, a bell arch beside the door.
- **Scale:** The largest building on one plot, one and a half times a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** Empire: its dome is visible. City: badge. District: the cloister wall and its cells. Building: brick bands and bell. System namespaces are an inner cloister that opens only with the toggle.
- **Modelled on:** [picture 22](#picture-22): Hosios Loukas: two churches, cloisonné brickwork, octagonal drum; [picture 52](#picture-52): the courtyard ranges of the Great Lavra; [picture 49](#picture-49): a monastery as one walled block

### Τράπεζα, deployment of pods

`refectory`

- **For:** `nimbus.kubernetes/deployments`
- **Form:** A long hall with a rounded end, where the brothers eat together: one deployment feeds many pods.
- **Materials and colours:** Plaster `#e8d2b0`, brick arches.
- **Roof:** One long gable in the city’s tile and a half cone over the apse.
- **Doors and windows:** A row of five arched windows and one door on the long side.
- **Ornament:** A painted band of red under the eaves.
- **Scale:** As long as a plot, lower than the church.
- **Animation:** Smoke from the kitchen while running.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: gable and apse. Building: windows and painted band.
- **Modelled on:** [picture 52](#picture-52): the long ranges round the court at the Great Lavra

### Κοιτών, node

`dormitory`

- **For:** `nimbus.kubernetes/nodes`
- **Form:** A two-storey range with an open gallery, where the brothers sleep: one node that carries pods.
- **Materials and colours:** Stone below, plaster above, timber gallery `#8a5a33`.
- **Roof:** A low gable in the city’s tile.
- **Doors and windows:** Four doors below, four windows on the gallery.
- **Ornament:** A small flag in the city’s colour.
- **Scale:** As wide as a plot, as high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: gallery visible. Building: doors and posts.
- **Modelled on:** [picture 52](#picture-52): galleries on timber posts above a stone ground floor

### Συνοικία, node pool or scale set

`insula`

- **For:** `microsoft.containerservice/managedclusters/agentpools`, `microsoft.compute/virtualmachinescalesets`, `aws::eks::nodegroup`, `aws::eks::fargateprofile`, `container.googleapis.com/nodepool`
- **Form:** A tenement of four storeys: many equal rooms, one owner.
- **Materials and colours:** Brick `#c06a45` with pale string courses.
- **Roof:** Flat behind a parapet, with a small tiled stair hut.
- **Doors and windows:** Shops below, twelve equal windows above in three rows.
- **Ornament:** Balconies on the second floor and a line of washing.
- **Scale:** The tallest dwelling, twice as high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and shutters closed and no washing. Deleted: ruins.
- **Zoom:** City: height sets it apart. District: rows of windows. Building: balconies and washing; the size is a fact in the inspector.
- **Modelled on:** [picture 59](#picture-59): the Ara Coeli insula: shops below, storeys of rooms above; [picture 125](#picture-125): brick streets of Ostia

### Κελλίον, pod, version or part

`cell`

- **For:** `nimbus.kubernetes/pods`, `microsoft.compute/virtualmachines/extensions`, `aws::eks::addon`, `aws::lambda::layerversion`, `aws::lambda::version`, `aws::lambda::alias`, `run.googleapis.com/execution`, `run.googleapis.com/revision`
- **Form:** A monk’s cell: one round hut.
- **Materials and colours:** Plastered stone `#eadfc4`.
- **Roof:** A small shallow dome in the city’s roof colour.
- **Doors and windows:** One dark door.
- **Ornament:** A cross scratched over the door.
- **Scale:** The smallest building, half a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: dome and badge. Building: door and cross.
- **Modelled on:** [picture 138](#picture-138): a small dome on a low round drum; [picture 41](#picture-41): huts alone on the rock

### Οικία, virtual machine

`house`

- **For:** `microsoft.compute/virtualmachines`, `aws::ec2::instance`, `compute.googleapis.com/instance`
- **Form:** A brick-and-stone house round a small yard with a stable at its side.
- **Materials and colours:** Stone `#eadfc4` with two brick bands.
- **Roof:** A pitched roof in the city’s tile, laid in ridges.
- **Doors and windows:** A plank door, two shuttered windows, an upper gallery window.
- **Ornament:** A vine over the door and a clay chimney. Three patterns, picked by ID, so a street is not one house repeated.
- **Scale:** The measure for everything else: one plot, one storey and a loft.
- **Animation:** Smoke rises from the chimney while the API says it is running.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and shutters closed and no smoke. Deleted: ruins.
- **Zoom:** City: badge. District: roof and door. Building: shutters, vine, stable.
- **Modelled on:** [picture 60](#picture-60): the pitched stone houses of Serjilla; [picture 54](#picture-54): two storeys and a yard wall; [picture 211](#picture-211): red tile roofs at Mystras

### Ιππόδρομος, placement or availability group

`hippodrome`

- **For:** `microsoft.compute/availabilitysets`, `microsoft.compute/proximityplacementgroups`
- **Form:** The arena in small: a long track, rounded at one end, with a spine down the middle.
- **Materials and colours:** Marble seats `#eadfc4`, sand `#dcb870`.
- **Roof:** None; it is open.
- **Doors and windows:** Four starting gates at the straight end.
- **Ornament:** An obelisk, a serpent column and a turning post on the spine.
- **Scale:** Fills its plot, low except for the obelisk.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: the obelisk. District: track and seats.
- **Modelled on:** [picture 47](#picture-47): the obelisk standing alone in the square; [picture 76](#picture-76): its sculpted marble base; [picture 71](#picture-71): the twisted bronze serpent column; [picture 63](#picture-63): the curved end, the Sphendone

### Εργαστήριον, web app or workflow

`workshop`

- **For:** `microsoft.web/serverfarms`, `microsoft.web/sites`, `microsoft.web/sites/slots`, `microsoft.web/staticsites`, `microsoft.logic/workflows`
- **Form:** A shop open to the street with a workroom behind.
- **Materials and colours:** Honey plaster `#ddcba0`, green and white awning.
- **Roof:** Flat, with one small dome and a brick flue.
- **Doors and windows:** A wide shop arch, a counter window, one side window.
- **Ornament:** Goods on the counter and a hanging sign.
- **Scale:** As wide as a house, a little lower.
- **Animation:** Smoke from the flue while running.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: awning. District: counter. Building: goods and sign.
- **Modelled on:** [picture 99](#picture-99): the row of vaulted shops in Trajan’s Market; [picture 154](#picture-154): a masonry counter open to the street; [picture 87](#picture-87): shops along the wall at Sardis

### Γραφείον, function

`scriptorium`

- **For:** `aws::lambda::function`, `cloudfunctions.googleapis.com/function`
- **Form:** One small room with a scribe at a desk, seen through a wide arch.
- **Materials and colours:** Marble front `#eadfc4`, purple back wall.
- **Roof:** A short barrel vault in the city’s roof colour.
- **Doors and windows:** One arch, wide enough to see in.
- **Ornament:** A book cupboard, a lamp, a scroll on the desk.
- **Scale:** Small: two thirds of a house.
- **Animation:** None of its own. Its scribe is a picture; a recorded call sends a rider.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the room is dark and empty. Deleted: ruins.
- **Zoom:** District: arch and lamp. Building: scribe, desk, cupboard.
- **Modelled on:** [picture 13](#picture-13): Ezra writing before an open book cupboard; [picture 130](#picture-130): a scribe at a sloping desk

### Νεώριον, container app or job

`shipyard`

- **For:** `microsoft.containerinstance/containergroups`, `microsoft.app/managedenvironments`, `microsoft.app/containerapps`, `microsoft.app/jobs`, `run.googleapis.com/service`, `run.googleapis.com/job`
- **Form:** Two ship sheds side by side with their open ends to the front, a hull on one slip.
- **Materials and colours:** Pale stone `#d9c9a4`, timber slip, brown hull.
- **Roof:** Two long barrel roofs in the city’s tile.
- **Doors and windows:** Two tall open arches.
- **Ornament:** Crates on the quay: containers as cargo.
- **Scale:** As wide as a plot, as high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and no hull on the slip. Deleted: ruins.
- **Zoom:** City: twin vaults. District: hull. Building: crates and slip timbers.
- **Modelled on:** [picture 200](#picture-200): the Venetian neoria at Chania: a row of long vaults open to the water; [picture 201](#picture-201): the same from across the harbour

## Buildings: data

### Ωρείον, object storage

`granary`

- **For:** `microsoft.storage/storageaccounts`, `microsoft.storage/storageaccounts/blobservices/containers`, `aws::s3::bucket`, `storage.googleapis.com/bucket`
- **Form:** A long vaulted warehouse with buttresses.
- **Materials and colours:** Brick `#b4573a` and stone bands, pale floor.
- **Roof:** Two parallel gables in the city’s tile.
- **Doors and windows:** A wide loading door with a pediment, high slit windows for air.
- **Ornament:** Amphorae stacked at the side, sacks and a tally board by the door. A bucket anyone can read carries a red “Public” mark.
- **Scale:** As wide as a plot, higher than a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: twin gables. District: door and amphorae. Building: sacks and tally board.
- **Modelled on:** [picture 31](#picture-31): a rebuilt horreum: long, buttressed, few openings; [picture 36](#picture-36): the granary at Andriake; [picture 40](#picture-40): amphorae stacked in rows

### Πιθεών, disk, image or snapshot

`pithos`

- **For:** `microsoft.compute/disks`, `microsoft.compute/snapshots`, `microsoft.compute/images`, `microsoft.compute/galleries`, `pubsub.googleapis.com/snapshot`
- **Form:** A yard of great storage jars sunk to the shoulder.
- **Materials and colours:** Terracotta `#c4754a`, earth `#b08a5a`, low stone wall.
- **Roof:** A small lean-to over the back row.
- **Doors and windows:** A gap in the wall.
- **Ornament:** Lids of stone, rope round the necks.
- **Scale:** Low: a third of a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and lids on the jars. Deleted: ruins.
- **Zoom:** District: six jars. Building: lids and rope.
- **Modelled on:** [picture 40](#picture-40): the jar shapes and their pale crust

### Ναός, database or table

`church`

- **For:** `microsoft.storage/storageaccounts/tableservices/tables`, `microsoft.sql/servers`, `microsoft.sql/servers/databases`, `microsoft.documentdb/databaseaccounts`, `microsoft.dbforpostgresql/flexibleservers`, `microsoft.dbformysql/flexibleservers`, `aws::dynamodb::table`
- **Form:** A cross-in-square church.
- **Materials and colours:** Brick and stone in thin bands, marble door frame.
- **Roof:** One dome in the city’s roof colour on an eight-sided drum, a gable on each arm.
- **Doors and windows:** A west door, three windows in the apse.
- **Ornament:** Gold light of an icon screen in the door when a local engine really runs. When none does, the nave is empty and dark and the label says “no engine”.
- **Scale:** Higher than a house, lower than a monastery’s church.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the doors are shut. Deleted: ruins.
- **Zoom:** City: dome. District: apse. Building: bands and door light.
- **Modelled on:** [picture 107](#picture-107): the Kapnikarea: small, tight, tiled gables round a drum; [picture 108](#picture-108): the all-brick Panagia Chalkeon; [picture 119](#picture-119): arcaded brick and several drums; [picture 43](#picture-43): the gold wall of an icon screen

### Λουτρόν, cache

`baths`

- **For:** `microsoft.cache/redis`
- **Form:** A row of three halls joined together, each under its own dome.
- **Materials and colours:** Rose plaster `#d9a58c`, brick, blue pool.
- **Roof:** Three shallow domes pierced with glass eyes, in the city’s roof colour.
- **Doors and windows:** One low door, no windows, because heat escapes through them.
- **Ornament:** A pool in front and a furnace mouth at the side.
- **Scale:** As wide as a plot, low.
- **Animation:** Steam rises from the domes while running.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the pool is dry and there is no steam. Deleted: ruins.
- **Zoom:** City: three domes. District: pool. Building: furnace.
- **Modelled on:** [picture 80](#picture-80): the Byzantine bath in Thessaloniki: brick, one main dome, almost no windows; [picture 87](#picture-87): the bath-gymnasium at Sardis

### Κινστέρνα, file share

`cistern`

- **For:** `microsoft.storage/storageaccounts/fileservices/shares`
- **Form:** The ground cut open to show the water hall below: rows of columns standing in it.
- **Materials and colours:** Marble columns `#eadfc4`, brick vaults, water `#2f8f9b`, warm lamp light.
- **Roof:** Its roof is the pavement of a square; the front half is cut away.
- **Doors and windows:** A stair going down.
- **Ornament:** One column stands on an upturned head, as two do in the real one.
- **Scale:** As wide as a plot, low above ground and deep below.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the floor is dry. Deleted: ruins.
- **Zoom:** District: columns in water. Building: the head and the stair.
- **Modelled on:** [picture 14](#picture-14): the Basilica Cistern: red light, columns doubled in the water; [picture 29](#picture-29): marble columns close together; [picture 30](#picture-30): tall brick vaults of Philoxenos

### Κεραμείον, image registry

`kiln`

- **For:** `microsoft.containerregistry/registries`
- **Form:** A potter’s yard: a domed kiln, a crane and stacked goods, each sealed the same way.
- **Materials and colours:** Fired clay `#b4573a`, timber, straw.
- **Roof:** The kiln’s own dome with a vent.
- **Doors and windows:** A glowing stoke hole.
- **Ornament:** Amphorae in a stack, a tread-wheel crane, crates with a lead seal.
- **Scale:** The crane is higher than a house, the kiln lower.
- **Animation:** A thread of smoke while running.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the stoke hole is cold. Deleted: ruins.
- **Zoom:** City: crane. District: kiln and stack. Building: wheel and seals.
- **Modelled on:** [picture 35](#picture-35): the man-driven wheel of the medieval crane; [picture 40](#picture-40): jars stacked neck between shoulders; [picture 37](#picture-37): the plain beehive shape of a kiln

## Buildings: monitoring

### Βιβλιοθήκη, logs and traces

`library`

- **For:** `microsoft.operationalinsights/workspaces`, `microsoft.insights/components`, `microsoft.insights/diagnosticsettings`, `aws::logs::loggroup`
- **Form:** A hall of scrolls behind a columned front.
- **Materials and colours:** Marble `#eadfc4`, purple and gold scroll ends.
- **Roof:** A pitched roof in the city’s roof colour.
- **Doors and windows:** Open between five columns.
- **Ornament:** Shelves of scroll ends in the back wall, a statue niche on each side.
- **Scale:** As wide as a plot, a little higher than a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and shutters between the columns. Deleted: ruins.
- **Zoom:** City: columns. District: shelves. Building: niches.
- **Modelled on:** [picture 2](#picture-2): the Library of Celsus: paired columns, niches with statues; [picture 13](#picture-13): the cupboard with its books lying flat

### Σκοπιά, alert, action or scaling rule

`watchtower`

- **For:** `microsoft.network/networkwatchers`, `microsoft.insights/autoscalesettings`, `microsoft.insights/actiongroups`, `microsoft.insights/metricalerts`, `microsoft.alertsmanagement/alerts`
- **Form:** A tall square tower with a fire basket on top.
- **Materials and colours:** Rubble stone `#cdbd94` with brick corners.
- **Roof:** None; an iron basket on a platform.
- **Doors and windows:** One raised door with a ladder, slits above.
- **Ornament:** A bell under the platform.
- **Scale:** Twice a house, the tallest thin building.
- **Animation:** None. The fire on top burns only when the API reports the alert as fired.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: height. District: basket and ladder.
- **Modelled on:** [picture 81](#picture-81): the chain of beacons that ran to the capital; [picture 44](#picture-44): the plain round shaft of Galata with a gallery near the top; [picture 118](#picture-118): rubble and brick of the Thessaloniki walls

### Ξενών, backup or recovery

`hospital`

- **For:** Types the API accepts that have no badge of their own; see `map-azure.js`.
- **Form:** Two wards joined by a loggia round a herb garden.
- **Materials and colours:** White plaster `#f1e7d2`, green doors.
- **Roof:** Two low gables in the city’s tile.
- **Doors and windows:** A loggia of three arches.
- **Ornament:** Herbs in beds, a gold disc with a red cross over the door.
- **Scale:** As wide as a plot, one storey.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: garden. Building: beds and sign.
- **Modelled on:** [picture 92](#picture-92): plant pages of the Vienna Dioscurides; [picture 68](#picture-68): the Pantokrator, whose hospital had fifty beds

## Buildings: identity and management

### Θησαυροφυλάκιον, keys and secrets

`treasury`

- **For:** `microsoft.keyvault/vaults`, `cloudkms.googleapis.com/keyring`, `cloudkms.googleapis.com/cryptokey`
- **Form:** A round vault of porphyry.
- **Materials and colours:** Porphyry `#5a1f3d` speckled pale, gold bands.
- **Roof:** A gilded dome with a cross, always gold whatever the city.
- **Doors and windows:** One gilded door with a keyhole, a barred window.
- **Ornament:** A guard on each side of the door, a gold cornice.
- **Scale:** A little higher than a house and heavier.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and a bar across the door. Deleted: ruins.
- **Zoom:** Empire: the gold dome. District: door and guards. Building: keyhole and speckle.
- **Modelled on:** [picture 7](#picture-7): the Rotunda in Thessaloniki: a thick plain drum under one roof; [picture 27](#picture-27): the colour of worked porphyry; [picture 133](#picture-133): its pale speckle; [picture 18](#picture-18): San Vitale’s many-sided walls

### Χαραγή, identity

`mint`

- **For:** `microsoft.managedidentity/userassignedidentities`, `aws::iam::role`, `aws::iam::user`, `aws::iam::instanceprofile`, `aws::iam::oidcprovider`, `iam.googleapis.com/serviceaccount`, `iam.googleapis.com/workloadidentitypool`, `iam.googleapis.com/workloadidentitypoolprovider`
- **Form:** A strong square workshop where the emperor’s face is struck on gold.
- **Materials and colours:** Dark stone `#8d7f6b`, purple door.
- **Roof:** A flat roof with a brick flue.
- **Doors and windows:** A barred window and a heavy door.
- **Ornament:** A great gold coin with a crowned head stands over the door.
- **Scale:** As high as a house without its loft.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: the coin. District: flue and window. Building: crown and rim dots.
- **Modelled on:** [picture 8](#picture-8): the frontal helmeted bust and beaded rim of the solidus; [picture 17](#picture-17): the cup-shaped hyperpyron

### Σφραγίς, key pair, certificate or shared key

`seal`

- **For:** `microsoft.compute/sshpublickeys`, `microsoft.servicebus/namespaces/authorizationrules`, `microsoft.servicebus/namespaces/queues/authorizationrules`, `microsoft.servicebus/namespaces/topics/authorizationrules`, `microsoft.relay/namespaces/authorizationrules`, `microsoft.relay/namespaces/hybridconnections/authorizationrules`, `microsoft.eventhub/namespaces/authorizationrules`, `microsoft.eventhub/namespaces/eventhubs/authorizationrules`, `microsoft.eventgrid/namespaces/cacertificates`, `aws::ec2::keypair`
- **Form:** A lead seal as tall as a man, on a marble stand.
- **Materials and colours:** Lead `#9aa3ab` or gold, marble stand.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** A cross with letters in its corners and a cord through the disc.
- **Scale:** Half a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: disc and cord. Building: cross and letters.
- **Modelled on:** [picture 4](#picture-4): the hanging gold bull under an emperor’s charter; [picture 122](#picture-122): a disc seal with its border of letters

### Χρυσόβουλλον, policy or grant

`chrysobull`

- **For:** `microsoft.authorization/roleassignments`, `microsoft.servicebus/namespaces/topics/subscriptions/rules`, `microsoft.authorization/policydefinitions`, `microsoft.authorization/policyassignments`, `microsoft.eventgrid/namespaces/permissionbindings`, `microsoft.storage/storageaccounts/managementpolicies`, `aws::iam::policy`, `aws::eks::accessentry`
- **Form:** An emperor’s charter, unrolled on a stand.
- **Materials and colours:** Parchment `#f3e6c4`, purple ink, gold seal.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Lines of writing, the emperor’s red signature, a gold seal on silk cords.
- **Scale:** Two thirds of a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the sheet is rolled up. Deleted: ruins.
- **Zoom:** District: sheet and seal. Building: signature and cords.
- **Modelled on:** [picture 4](#picture-4): the charter of Alexios III: emperor and empress, tall narrow sheet, gold seals

### Παλάτιον, management

`palace`

- **For:** `microsoft.resources/deployments`, `microsoft.management/managementgroups`
- **Form:** Three terraces with a throne hall on top.
- **Materials and colours:** White marble, porphyry columns, gold cornice.
- **Roof:** A golden eight-sided dome over the throne room and tiled side wings.
- **Doors and windows:** A bronze gate with two guards, eight windows in the drum.
- **Ornament:** Purple banners with gold crosses, a gold cornice, a stair up the terraces.
- **Scale:** The highest of the ordinary buildings after the monastery.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and no guards at the gate. Deleted: ruins.
- **Zoom:** City: gold dome. District: terraces and gate.
- **Modelled on:** [picture 78](#picture-78): the terraces of the palace going down to the sea; [picture 66](#picture-66): the striped arcades of Tekfur Palace; [picture 56](#picture-56): the loggia over the sea wall at Boukoleon; [picture 18](#picture-18): an eight-sided domed hall

## Buildings: messaging

### Δρόμος, topic or event service

`dromos`

- **For:** `microsoft.servicebus/namespaces`, `microsoft.servicebus/namespaces/topics`, `microsoft.relay/namespaces`, `microsoft.relay/namespaces/hybridconnections`, `microsoft.eventgrid/topics`, `microsoft.eventgrid/domains`, `microsoft.eventgrid/domains/topics`, `microsoft.eventgrid/systemtopics`, `microsoft.eventgrid/namespaces`, `microsoft.eventgrid/namespaces/topicspaces`, `microsoft.eventgrid/namespaces/topics`, `microsoft.eventgrid/partnernamespaces`, `microsoft.eventgrid/partnerregistrations`, `pubsub.googleapis.com/topic`
- **Form:** A station of the imperial post: a stable with three arches and a waiting horse.
- **Materials and colours:** Honey stone, blue banner.
- **Roof:** A long gable in the city’s tile.
- **Doors and windows:** Three stable arches.
- **Ornament:** A saddled horse, a rack of scroll tubes, a gold flag.
- **Scale:** As wide as a plot, one storey.
- **Animation:** The horse waits. A rider leaves only for a recorded event.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the stable is empty. Deleted: ruins.
- **Zoom:** City: flag. District: horse. Building: scroll tubes.
- **Modelled on:** [picture 57](#picture-57): the post road map with its stations; [picture 100](#picture-100): riders in the Madrid Skylitzes

### Ξενοδοχείον, queue

`xenodocheion`

- **For:** `microsoft.storage/storageaccounts/queueservices/queues`, `microsoft.servicebus/namespaces/queues`, `aws::sqs::queue`
- **Form:** A hostel round a court: travellers wait in line for a bed, as messages wait in a queue.
- **Materials and colours:** Pale stone, timber gallery.
- **Roof:** Four low roofs round an open court, in the city’s tile.
- **Doors and windows:** One tall gate and a gallery of arches inside.
- **Ornament:** Benches with bundles along the wall. The number of messages is a fact in the inspector and is never drawn as people.
- **Scale:** As wide as a plot, as high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the gate is dark and nobody waits. Deleted: ruins.
- **Zoom:** City: the open court. District: gate and benches.
- **Modelled on:** [picture 105](#picture-105): the vaulted hall of a pilgrims’ hostel; [picture 75](#picture-75): the pilgrim halls round Saint Simeon’s; [picture 157](#picture-157): a blank wall with one great gate; [picture 155](#picture-155): striped arches round an inner court

### Περιστερεών, subscription or client

`dovecote`

- **For:** `microsoft.servicebus/namespaces/topics/subscriptions`, `microsoft.eventhub/namespaces/eventhubs/consumergroups`, `microsoft.eventgrid/topics/eventsubscriptions`, `microsoft.eventgrid/domains/eventsubscriptions`, `microsoft.eventgrid/domains/topics/eventsubscriptions`, `microsoft.eventgrid/systemtopics/eventsubscriptions`, `microsoft.eventgrid/eventsubscriptions`, `microsoft.eventgrid/namespaces/clients`, `microsoft.eventgrid/namespaces/clientgroups`, `microsoft.eventgrid/namespaces/topics/eventsubscriptions`, `aws::lambda::eventsourcemapping`, `pubsub.googleapis.com/subscription`
- **Form:** A round pigeon tower: each hole belongs to one bird, as each subscription to one reader.
- **Materials and colours:** White plaster, brick rings.
- **Roof:** A small cone in the city’s tile.
- **Doors and windows:** Rows of small round holes.
- **Ornament:** Two pigeons on the ledge.
- **Scale:** Slim, as high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the holes are stopped and the birds are gone. Deleted: ruins.
- **Zoom:** District: holes. Building: pigeons.
- **Modelled on:** [picture 58](#picture-58): a square dovecote with a lantern roof; [picture 48](#picture-48): niches in rows on a round wall

### Αγωγός, event stream

`aqueduct`

- **For:** `microsoft.eventhub/namespaces`, `microsoft.eventhub/namespaces/eventhubs`
- **Form:** Two tiers of arches with water running along the top: a stream that does not stop.
- **Materials and colours:** Limestone with moss, water `#4fa3a5`.
- **Roof:** The open channel.
- **Doors and windows:** Three arches below, five above.
- **Ornament:** A small basin where the water falls.
- **Scale:** Crosses its plot, higher than a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the channel is dry. Deleted: ruins.
- **Zoom:** City: arches. District: the water. Building: basin.
- **Modelled on:** [picture 28](#picture-28): the two tiers of the Valens aqueduct; [picture 150](#picture-150): broken arches with the channel visible

## Buildings: network

### Φρουρά, security group or rule

`guard`

- **For:** `microsoft.network/networksecuritygroups`, `microsoft.network/networksecuritygroups/securityrules`, `microsoft.network/applicationsecuritygroups`, `microsoft.sql/servers/firewallrules`, `microsoft.servicebus/namespaces/networkrulesets`, `microsoft.relay/namespaces/networkrulesets`, `microsoft.eventhub/namespaces/networkrulesets`, `aws::ec2::securitygroup`, `aws::ec2::networkacl`, `compute.googleapis.com/firewall`
- **Form:** A guard post: one square tower with two guards.
- **Materials and colours:** Brick and stone bands, red shields.
- **Roof:** Flat, with crenels.
- **Doors and windows:** A narrow door and two slits.
- **Ornament:** A round red shield with a gold cross on the wall.
- **Scale:** As high as a house and slimmer.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and no guards. Deleted: ruins.
- **Zoom:** City: tower. District: shield and guards.
- **Modelled on:** [picture 10](#picture-10): the square wall tower with its brick bands; [picture 143](#picture-143): cloak, spear and round shield

### Φρούριον, firewall or lock

`fortress`

- **For:** `microsoft.network/azurefirewalls`, `microsoft.network/firewallpolicies`, `microsoft.authorization/locks`
- **Form:** A keep with four round towers and a chained gate.
- **Materials and colours:** Grey stone `#a89f8c`.
- **Roof:** Flat with crenels.
- **Doors and windows:** One gate with a chain across it.
- **Ornament:** Chains and a hanging lock.
- **Scale:** Heavier than any house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the gate is dark. Deleted: ruins.
- **Zoom:** City: towers. District: chain and lock.
- **Modelled on:** [picture 24](#picture-24): the tower ring of Yedikule; [picture 79](#picture-79): the row of vaulted cells in the Prison of Anemas; [picture 129](#picture-129): round towers close together at Anadoluhisarı

### Πύλη, VPN or network gateway

`gatehouse`

- **For:** `microsoft.network/bastionhosts`, `microsoft.network/virtualnetworkgateways`
- **Form:** A great gate between two towers, at the end of a road.
- **Materials and colours:** White marble with gold trim.
- **Roof:** Flat with crenels.
- **Doors and windows:** A gilded arch with its two doors open, wide enough for a cart.
- **Ornament:** A banner on each tower. The state is written on the road itself in the API’s own word.
- **Scale:** As wide as a plot, higher than the walls.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the doors are shut. Deleted: ruins.
- **Zoom:** City: twin towers. District: arch and doors.
- **Modelled on:** [picture 159](#picture-159): the restored gate at Belgradkapı; [picture 136](#picture-136): proportions of a Roman arch; [picture 24](#picture-24): the pylons of the Golden Gate

### Παραπόρτιον, private endpoint

`postern`

- **For:** `microsoft.network/privateendpoints`, `microsoft.eventgrid/namespaces/privateendpointconnections`
- **Form:** A small door in a piece of wall.
- **Materials and colours:** Banded wall, marble frame, purple door.
- **Roof:** Crenels.
- **Doors and windows:** One low arched door.
- **Ornament:** A lamp over it.
- **Scale:** Low.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the door is bricked up. Deleted: ruins.
- **Zoom:** District: door. Building: lamp and frame.
- **Modelled on:** [picture 10](#picture-10): the small openings in the outer wall; [picture 118](#picture-118): patched rubble round a gate

### Κομμέρκιον, NAT gateway

`customs`

- **For:** `microsoft.network/natgateways`, `aws::ec2::natgateway`
- **Form:** The customs house: every cart leaves by its one door.
- **Materials and colours:** Stone and red awning.
- **Roof:** Flat timber.
- **Doors and windows:** One public door and a desk window.
- **Ornament:** Scales on the roof, a cart with a bale, an inscription of tariffs.
- **Scale:** As a workshop.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: scales. District: cart and desk.
- **Modelled on:** [picture 125](#picture-125): the offices of the shippers at Ostia; [picture 102](#picture-102): warehouses along the harbour wall

### Αγορά, load balancer or service

`market`

- **For:** `microsoft.network/loadbalancers`, `nimbus.kubernetes/services`, `microsoft.network/applicationgateways`, `microsoft.apimanagement/service`
- **Form:** A colonnaded square with a round pavilion and four stalls.
- **Materials and colours:** Marble pavement, four awning colours.
- **Roof:** A cone on the pavilion in the city’s tile.
- **Doors and windows:** Open on every side.
- **Ornament:** Fruit, cloth and scales on the stalls, a herald on a step.
- **Scale:** As wide as a plot, low.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the tables are bare. Deleted: ruins.
- **Zoom:** City: coloured awnings. District: goods.
- **Modelled on:** [picture 117](#picture-117): the round pavilion and columns of the macellum; [picture 99](#picture-99): shops in tiers round a curve

### Μίλιον, routes

`milion`

- **For:** `microsoft.network/routetables`, `microsoft.network/routetables/routes`, `aws::ec2::routetable`, `aws::ec2::route`, `compute.googleapis.com/route`, `compute.googleapis.com/router`
- **Form:** The domed arch from which every road was measured.
- **Materials and colours:** Marble piers and gold cone.
- **Roof:** A shallow dome in the city’s roof colour.
- **Doors and windows:** Four open arches.
- **Ornament:** A gilded milestone inside and signposts at the corner.
- **Scale:** As high as a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** City: dome. District: milestone and posts.
- **Modelled on:** [picture 26](#picture-26): the drawn reconstruction: four piers, arches, one dome; [picture 6](#picture-6): a milestone set upright in a ring; [picture 131](#picture-131): a building that points to every quarter

### Φάρος, DNS or traffic manager

`lighthouse`

- **For:** `microsoft.network/privatednszones`, `microsoft.network/privatednszones/virtualnetworklinks`, `microsoft.network/dnszones`, `microsoft.network/trafficmanagerprofiles`, `microsoft.network/trafficmanagerprofiles/azureendpoints`, `microsoft.network/trafficmanagerprofiles/externalendpoints`, `microsoft.network/trafficmanagerprofiles/nestedendpoints`
- **Form:** A striped tower in three stages: it tells a ship the name of the shore.
- **Materials and colours:** White and brick stripes.
- **Roof:** A lantern with a flame.
- **Doors and windows:** A door at the foot and a window on each stage.
- **Ornament:** Boards with names at the foot.
- **Scale:** Taller than everything but a scale set’s tenement.
- **Animation:** The beam turns slowly. It is scenery and says nothing about queries.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and the lantern is dark. Deleted: ruins.
- **Zoom:** Empire: the light. District: stages. Building: name boards.
- **Modelled on:** [picture 16](#picture-16): the Tower of Hercules: square stages stepping in; [picture 121](#picture-121): the three stages of the Pharos; [picture 21](#picture-21): the Maiden’s Tower alone on the water

### Αποβάθρα, network interface

`jetty`

- **For:** `microsoft.network/networkinterfaces`
- **Form:** A short timber landing with a mooring post.
- **Materials and colours:** Timber `#8a5a33`, rope.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** One crate and a coil of rope.
- **Scale:** The lowest building.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District: planks. Building: rope.
- **Modelled on:** [picture 34](#picture-34): the Yenikapı shore, where the landing piles were dug up; [picture 36](#picture-36): the harbour edge at Andriake

### Γέφυρα, peering or connection

`bridge`

- **For:** `microsoft.network/virtualnetworks/virtualnetworkpeerings`
- **Form:** A stone bridge of three arches with a toll gate in the middle.
- **Materials and colours:** Pale stone, darker keystones.
- **Roof:** None.
- **Doors and windows:** Three round arches.
- **Ornament:** A cross in the middle. The inspector says that a peering joins two networks and does not go on to a third.
- **Scale:** Crosses its plot, low.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and a barrier is down. Deleted: ruins.
- **Zoom:** City: arches. District: toll gate.
- **Modelled on:** [picture 77](#picture-77): the long level Sangarius bridge with its wide arches

### Λιμήν, public address or internet gateway

`harbour`

- **For:** `microsoft.network/publicipaddresses`, `aws::ec2::internetgateway`, `aws::ec2::eip`
- **Form:** A numbered mooring on the open sea.
- **Materials and colours:** Quay stone, striped lantern tower, ship.
- **Roof:** A small lantern.
- **Doors and windows:** Steps to the water.
- **Ornament:** A mooring stone; the address is on its label.
- **Scale:** One plot on the quay.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, and no ship at the quay. Deleted: ruins.
- **Zoom:** Empire: masts along the shore. City: ship and stone. Building: steps.
- **Modelled on:** [picture 102](#picture-102): harbours cut into the sea wall; [picture 207](#picture-207): traders at anchor; [picture 16](#picture-16): a light at the harbour mouth

### Βασιλική Οδός, dedicated circuit

`causeway`

- **For:** Types the API accepts that have no badge of their own; see `map-azure.js`.
- **Form:** A raised imperial road on low arches with a milestone and an eagle.
- **Materials and colours:** White slabs, gold rail.
- **Roof:** None.
- **Doors and windows:** Low arches below.
- **Ornament:** A two-headed eagle on a column. The bandwidth, when the API gives it, is on the road.
- **Scale:** Crosses its plot.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** Empire: gold road. District: eagle.
- **Modelled on:** [picture 77](#picture-77): a road carried level on arches; [picture 25](#picture-25): a single column as a landmark; [picture 38](#picture-38): the straight roads of the empire

### Φόρος, transit hub

`forum`

- **For:** Types the API accepts that have no badge of their own; see `map-azure.js`.
- **Form:** A round forum with one great column: roads arrive and leave, and nobody lives there.
- **Materials and colours:** Marble paving, porphyry drum column.
- **Roof:** None.
- **Doors and windows:** Open colonnade with four gaps for roads.
- **Ornament:** A statue with a rayed crown on the column.
- **Scale:** Fills its plot; the column is as high as the monastery.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** Empire: the column. District: colonnade.
- **Modelled on:** [picture 25](#picture-25): the Column of Constantine: porphyry drums, iron hoops; [picture 23](#picture-23): the Column of Marcian on its base; [picture 109](#picture-109): a rider on top of a column; [picture 112](#picture-112): one white column among trees

### Σύμμαχος Πόλις, on-premises site

`ally`

- **For:** Types the API accepts that have no badge of their own; see `map-azure.js`.
- **Form:** A small walled town of its own, far off, with its own banner.
- **Materials and colours:** Grey stone `#c9bb97`, green banner.
- **Roof:** Green and brown roofs that belong to no cloud.
- **Doors and windows:** One gate towards the road.
- **Ornament:** A tower with a dome.
- **Scale:** One plot, everything in it small.
- **Animation:** None.
- **Status:** As its record says; an on-premises site is not run by Nimbus.
- **Zoom:** Empire: a town on the hill. City: name.
- **Modelled on:** [picture 104](#picture-104): the little walled towns on the Madaba map; [picture 137](#picture-137): a town shut behind its own wall at Monemvasia

### Πανδοχείον, outside service

`inn`

- **For:** A host named by a resource here. Not a resource, so no badge and no count.
- **Form:** A traveller’s inn outside the walls: a service that Nimbus does not hold.
- **Materials and colours:** Rough stone, timber gate.
- **Roof:** Flat walks round an open court.
- **Doors and windows:** One tall gate.
- **Ornament:** A camel at the gate and a board with the hostname.
- **Scale:** One plot.
- **Animation:** None.
- **Status:** None. Nimbus knows nothing of its state and says so.
- **Zoom:** Empire: beyond the wall. City: the hostname.
- **Modelled on:** [picture 50](#picture-50): a caravanserai alone in dry land; [picture 157](#picture-157): one great gate in a blank wall; [picture 203](#picture-203): the camel of the Great Palace floor

## Buildings: other

### Κτίσμα, other resource

`building`

- **For:** Any type nobody mapped. No type Nimbus names today needs it.
- **Form:** A plain house with no trade shown. It says only that something is here.
- **Materials and colours:** Honey plaster.
- **Roof:** A small pyramid in the city’s tile.
- **Doors and windows:** One door, one window.
- **Ornament:** None on purpose: a type nobody mapped is not given a costume. Its badge says what it is.
- **Scale:** Two thirds of a house.
- **Animation:** None.
- **Status:** Creating: scaffolding and a crane. Failed: dark smoke and a red banner. Stopped: in shade, with no light. Deleted: ruins.
- **Zoom:** District and building: badge.
- **Modelled on:** [picture 60](#picture-60): the plainest houses of Serjilla

## The 3D world

The 3D world builds the same resources in the same forms, and adds the city they stand in. **Everything marked scenery stands for nothing**: it has no name and no badge, cannot be selected and is not counted, and the legend says so. A resource is told from it by a ring of light round its foot, its stone foot, its cloud's roof, its lit windows and its name.

`internal/ui/static/world-models.js` draws the resources, `world-scenery.js` the scenery, `world-sophia.js` the church. All of it is drawn in code from these measures. No model or picture was copied.

| What | In the code | The real one | Here | Form, and what is invented | Source |
| --- | --- | --- | --- | --- | --- |
| sophia in 3D | `sophia` | 81 by 73 m, dome 55 m high | 2.5 times that: about 140 m to the dome | The one building made larger than life against the rest, so that she is vast. At her real size she would be only twice as high as the houses. A ring of gold runs round the foot of the dome. | W1 |
| Theodosian walls | `wall`, `outer`, `tower`, `bastion`, `gate` | inner wall 12 m, its towers 15 to 20 m, outer wall 8.5 to 9 m, moat 20 m wide | 2.5 times: 29 m, 45 m, 13 m. The corner towers, 63 m with their flag, are invented | A network. The tall blind arches on the inner wall are invented, to make its height read. The gate is after the Golden Gate, whose size was not found, so its size is ours. | W2 |
| Plain house | `tenement`, `mass`, `speck` | not found | 12 to 28 m, on streets of about 5 m | **Scenery.** Four wings round a yard, shops at the street, arched windows without light, dull brown-red tiles. The number of floors and the width of the streets rest on no source: they were chosen so that a street feels narrow. From far away it is drawn as two boxes, and from high over the empire as one. |  - |
| Ring of light | - | - | 30 m across | Blue for Azure, amber for AWS, green for Google Cloud, red for what has failed, grey for what is stopped. It belongs to the resource. Invented. | - |
| Connections | - | - | 9 m or more over the roofs | Ribbons through the air, in the colours and dashes of the 2D map, with an arrow. Faint until something is chosen; then its own are bright, and each has a banner with both ends. Invented, so that they can be seen from above. | - |
| Column of light | - | - | as high on the screen from anywhere | Over what failed (red, a cross), is being built (amber, dots) or is stopped (grey, two bars). It belongs to the resource. Invented. | - |
| Several houses on a plot | - | - | up to nine | As many as a field of the resource says there are, such as replicas or nodes; the number is on the plaque. A house is higher for a larger machine. | - |
| Stone foot | `plinth` | - | 4 m | What a resource stands on, so that it stands over the plain houses. It belongs to the resource. Invented. | - |
| Μέση, the great avenue | `stoa`, `standards` | about 25 m wide, with covered walks on both sides | 24 m | **Scenery.** From the square of the church to the shore. Banners with a gold cross, in the city's colour. | W3 |
| Αὐγουσταῖον, the square before the church | `augustaion` | the column's height is disputed, from 30 to over 50 m | 62 m, with the rider | **Scenery.** Justinian on horseback on his column, a senate house, fountains. The senate house is invented. | W4 |
| Aqueduct of Valens | `valens`, `valensgate` | 971 m long, 29 m high | 36 m high | **Scenery.** Two rows of arches, in from the hills. That the avenue goes under it by one wide arch is ours. | W5 |
| Great Palace | `terraces` | not found | 140 by 140 m, three terraces | **Scenery.** A throne hall under a gold dome, wings, a pool, cypresses. Its plan is invented; that it went down towards the sea in terraces is general knowledge. | - |
| Hippodrome | `arena` | obelisk 18.5 m, 25.6 m with its foot; Serpent Column about 8 m | track and seats 132 by 290 m, obelisk 36 m | **Scenery.** Seats on three sides, starting gates with four gilded horses, the obelisk, the Serpent Column and the built obelisk on the spine, the emperor's box on the palace side. | W6 |
| Forum of Constantine | `constantine` | column about 40 m | round, 118 m across; column 50 m, with the statue 58 m | **Scenery.** Two floors of columns in a ring, an arch where the avenue goes in and out, the porphyry column with bands of gold wreaths. | W7 |
| Forum of Theodosius | `tauri` | 120 by 100 m by the smaller estimate; column 40 to 50 m | 116 m square, column 46 m | **Scenery**, seen only in a capital long enough for a second forum. A column with a spiral after Trajan's, two arches, a basilica. | W8 |
| Open cistern | `cisterna` | Aspar 152 m square, Aetius 244 by 85 m | 142 by 70 m | **Scenery.** A lake within walls, open to the sky and without columns, as Aspar's and Aetius' were. | W9 |
| Lighthouse | `pharos` | - | 54 m on its rock | **Scenery.** Before the point of the capital, with a faint beam that turns. Invented after ancient lighthouses. The small `pharos` on a plot is a DNS zone or a traffic manager and has its entry above. | - |
| Harbours | `beacon`, `boat`, `goods` | not measured | basins 140 m wide, beacons 20 m | **Scenery.** Basins cut into the shore with moles round them, as the harbours of Julian and Theodosius lay on the Marmara side. Jars, sacks, bales and timber on the quays. Sizes and places are ours. | - |
| Country | `farm` | - | - | **Scenery.** Farms, fields and winding roads between the cities. A country road is not a connection, and the legend says so. Invented. | - |
| Street life | `cart`, `lamp` | - | people 1.7 m | **Scenery.** Ox carts, oil lamps, and townsmen, women, porters, monks, soldiers and donkeys. Invented in the style of the period. | - |
| Stalls and cranes | `stall`, `crane` | - | 3.4 m and 17 m | **Scenery.** Striped awnings with fruit; a crane with a treadwheel. Invented in the style of the period. | - |
| Suburbs, Golden Horn, far shore |  | - | - | **Scenery.** Plain houses thinning into the fields on the land side; a winding arm of the sea along one side of the capital, a point where it meets the strait, hills across the water. Their places relative to the city follow the real ones and their lines are ours. The names on them, on the forums and on the avenue are historical, in slanted letters without a plate. | - |

**Light:** a low golden sun from the west, long shadows, haze that is golden towards the sun, and lamplight in every healthy resource. **At night**, a button, a moon from the same side, stars, a dark sea with the moon's road on it, lamps along the avenue and in the streets, and a lamp in about a third of the windows of the plain houses. A resource that runs has all its windows lit. **People** are 1.7 m high, and so are the eyes of whoever stands in a street.

### Read for the measures

- **W1.** World History Encyclopedia, [Hagia Sophia](https://www.worldhistory.org/Hagia_Sophia/).
- **W2.** World History Encyclopedia, [Theodosian Walls](https://www.worldhistory.org/Theodosian_Walls/).
- **W3.** Wikipedia, [Divanyolu Street](https://en.wikipedia.org/wiki/Divanyolu_Street), the Mese's successor.
- **W4.** Wikipedia, [Column of Justinian](https://en.wikipedia.org/wiki/Column_of_Justinian). The estimates of its height contradict each other.
- **W5.** Wikipedia, [Aqueduct of Valens](https://en.wikipedia.org/wiki/Aqueduct_of_Valens).
- **W6.** World History Encyclopedia, [The Hippodrome of Constantinople](https://www.worldhistory.org/article/1158/the-hippodrome-of-constantinople/).
- **W7.** Wikipedia, [Column of Constantine](https://en.wikipedia.org/wiki/Column_of_Constantine).
- **W8.** Wikipedia, [Forum of Theodosius](https://en.wikipedia.org/wiki/Forum_of_Theodosius).
- **W9.** Wikipedia, [Cistern of Aspar](https://en.wikipedia.org/wiki/Cistern_of_Aspar) and [Cistern of Aetius](https://en.wikipedia.org/wiki/Cistern_of_Aetius).

## Items in the brief that are drawn as part of something else

- **Palace, terraces and Chrysotriklinos:** `palace`: management groups and template deployments.
- **Inner cloister:** Pods and services of the system namespaces stand in the monastery only when "system namespaces" is on.
- **Guards turning denied traffic away:** A refused call is recorded, so it is a red rider that stops at the gate. No other refusal is drawn, because Nimbus routes no packets and knows of none.
- **Traffic splitting at a market:** Drawn as roads from the market to each backend its settings name. No amounts are shown, because none are known.
- **Queue of carts and travellers:** Fixed scenery on the building. Counts are facts in the inspector.
- **Council, Σύνοδος:** A replayed run: the emperor and six bishops, with the step written beside them. Modelled on [picture 82](#picture-82) and [picture 86](#picture-86), the emperor in the middle and the bishops in a half circle.
- **Banners and flags:** A gold cross on the city colour. Modelled on [picture 85](#picture-85) and [picture 95](#picture-95).
- **Mosaic frame of the panels:** Gold tesserae at the corners. Modelled on [picture 84](#picture-84) and [picture 91](#picture-91).

## The pictures

All are on Wikimedia Commons, looked at on 2026-12-24. "Not read" means that Commons did not return the licence that day. Those pictures were looked at like the others and nothing was copied from them.

- <a id="picture-2"></a>**2.** [Ephesus Celsus Library Façade.jpg](https://commons.wikimedia.org/wiki/File:Ephesus_Celsus_Library_Fa%C3%A7ade.jpg). Benh LIEU SONG. CC BY-SA 3.0.
- <a id="picture-3"></a>**3.** [Olivesfromjordan.jpg](https://commons.wikimedia.org/wiki/File:Olivesfromjordan.jpg). en:User:Nickfraser. CC BY-SA 3.0.
- <a id="picture-4"></a>**4.** [Ο Αλέξιος Γ’ Μεγάλος Κομνηνός 1349-1390 με τη σύζυγο του Θεοδώρα σε μικρογραφία του κτιτορ](https://commons.wikimedia.org/wiki/File:%CE%9F_%CE%91%CE%BB%CE%AD%CE%BE%CE%B9%CE%BF%CF%82_%CE%93%E2%80%99_%CE%9C%CE%B5%CE%B3%CE%AC%CE%BB%CE%BF%CF%82_%CE%9A%CE%BF%CE%BC%CE%BD%CE%B7%CE%BD%CF%8C%CF%82_1349-1390_%CE%BC%CE%B5_%CF%84%CE%B7_%CF%83%CF%8D%CE%B6%CF%85%CE%B3%CE%BF_%CF%84%CE%BF%CF%85_%CE%98%CE%B5%CE%BF%CE%B4%CF%8E%CF%81%CE%B1_%CF%83%CE%B5_%CE%BC%CE%B9%CE%BA%CF%81%CE%BF%CE%B3%CF%81%CE%B1%CF%86%CE%AF%CE%B1_%CF%84%CE%BF%CF%85_%CE%BA%CF%84%CE%B9%CF%84%CE%BF%CF%81%CE%B9%CE%BA%CE%BF%CF%8D_%CF%87%CF%81%CF%85%CF%83%CF%8C%CE%B2%CE%BF%CF%85%CE%BB%CE%BB%CE%BF%CF%85_%CF%84%CE%B7%CF%82_%CE%9C%CE%BF%CE%BD%CE%AE%CF%82_%CE%94%CE%B9%CE%BF%CE%BD%CF%85%CF%83%CE%AF%CE%BF%CF%85_%CF%84%CE%BF%CF%85.jpg). Unknown authorUnknown author. Public domain.
- <a id="picture-6"></a>**6.** [Cumberland 258.jpg](https://commons.wikimedia.org/wiki/File:Cumberland_258.jpg). Sam Howzit. CC BY 2.0.
- <a id="picture-7"></a>**7.** [Ac.galerius2.jpg](https://commons.wikimedia.org/wiki/File:Ac.galerius2.jpg). Adam Carr. CC BY-SA 3.0.
- <a id="picture-8"></a>**8.** [Theodosius II solidus.jpg](https://commons.wikimedia.org/wiki/File:Theodosius_II_solidus.jpg). Byzantium565. CC BY-SA 4.0.
- <a id="picture-9"></a>**9.** [Pinus pinea Wellington Botanic Gardens.jpg](https://commons.wikimedia.org/wiki/File:Pinus_pinea_Wellington_Botanic_Gardens.jpg). Karora. Public domain.
- <a id="picture-10"></a>**10.** [Theodosian Walls of Constantinople.jpg](https://commons.wikimedia.org/wiki/File:Theodosian_Walls_of_Constantinople.jpg). Apaleutos25. CC BY-SA 4.0.
- <a id="picture-12"></a>**12.** [Εθνικός Δρυμός Σαμαριάς.jpg](https://commons.wikimedia.org/wiki/File:%CE%95%CE%B8%CE%BD%CE%B9%CE%BA%CF%8C%CF%82_%CE%94%CF%81%CF%85%CE%BC%CF%8C%CF%82_%CE%A3%CE%B1%CE%BC%CE%B1%CF%81%CE%B9%CE%AC%CF%82.jpg). Andloukakis. CC BY-SA 4.0.
- <a id="picture-13"></a>**13.** [CodxAmiatinusFolio5rEzra.jpg](https://commons.wikimedia.org/wiki/File:CodxAmiatinusFolio5rEzra.jpg). Public domain.
- <a id="picture-14"></a>**14.** [Cisterna Basílica, Estambul, Turquía, 2024-09-28, DD 58-60 HDR.jpg](https://commons.wikimedia.org/wiki/File:Cisterna_Bas%C3%ADlica,_Estambul,_Turqu%C3%ADa,_2024-09-28,_DD_58-60_HDR.jpg). Diego Delso. CC BY-SA 4.0.
- <a id="picture-15"></a>**15.** [Byzantines repel the Russian attack of 941.jpg](https://commons.wikimedia.org/wiki/File:Byzantines_repel_the_Russian_attack_of_941.jpg). John Skylitzes (about 1040-1101). Public domain.
- <a id="picture-16"></a>**16.** [Torre de Hércules 2023.jpg](https://commons.wikimedia.org/wiki/File:Torre_de_H%C3%A9rcules_2023.jpg). Fernando. CC BY-SA 4.0.
- <a id="picture-17"></a>**17.** [Hyperpyron-Manuel I-sb1965.jpg](https://commons.wikimedia.org/wiki/File:Hyperpyron-Manuel_I-sb1965.jpg). CC BY-SA 3.0.
- <a id="picture-18"></a>**18.** [Basilica of San Vitale.jpg](https://commons.wikimedia.org/wiki/File:Basilica_of_San_Vitale.jpg). Commonists. CC BY-SA 4.0.
- <a id="picture-21"></a>**21.** [Istanbul Kız Kulesi (54511155871) (cropped).jpg](https://commons.wikimedia.org/wiki/File:Istanbul_K%C4%B1z_Kulesi_%2854511155871%29_%28cropped%29.jpg). Jorge Franganillo. CC BY 2.0.
- <a id="picture-22"></a>**22.** [Μονή Οσίου Λουκά 1290.jpg](https://commons.wikimedia.org/wiki/File:%CE%9C%CE%BF%CE%BD%CE%AE_%CE%9F%CF%83%CE%AF%CE%BF%CF%85_%CE%9B%CE%BF%CF%85%CE%BA%CE%AC_1290.jpg). C messier. CC BY-SA 4.0.
- <a id="picture-23"></a>**23.** [ColumnOfMarcianInIstanbulApril2007.jpg](https://commons.wikimedia.org/wiki/File:ColumnOfMarcianInIstanbulApril2007.jpg). Alessandro57. CC BY 2.5.
- <a id="picture-24"></a>**24.** [Istanbul asv2021-11 img61 Yedikule.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_asv2021-11_img61_Yedikule.jpg). A.Savin. FAL.
- <a id="picture-25"></a>**25.** [Coluna de Constantino 01-2.jpg](https://commons.wikimedia.org/wiki/File:Coluna_de_Constantino_01-2.jpg). Stegop. CC BY-SA 4.0.
- <a id="picture-26"></a>**26.** [Milion of Constantinople reconstruction.pdf](https://commons.wikimedia.org/wiki/File:Milion_of_Constantinople_reconstruction.pdf). Greek Strategos. CC BY-SA 4.0.
- <a id="picture-27"></a>**27.** [Venice – The Tetrarchs 03.jpg](https://commons.wikimedia.org/wiki/File:Venice_%E2%80%93_The_Tetrarchs_03.jpg). Nino Barbieri (talk · contribs). Public domain.
- <a id="picture-28"></a>**28.** [Bozdoģan Kemeri - panoramio.jpg](https://commons.wikimedia.org/wiki/File:Bozdo%C4%A3an_Kemeri_-_panoramio.jpg). Laima Gūtmane (simka…. CC BY-SA 3.0.
- <a id="picture-29"></a>**29.** [Theodosius cistern 08.jpg](https://commons.wikimedia.org/wiki/File:Theodosius_cistern_08.jpg). Izabela Miszczak. CC BY-SA 4.0.
- <a id="picture-30"></a>**30.** [Binbirdirek (Filoksenos) Sarnıcı.jpg](https://commons.wikimedia.org/wiki/File:Binbirdirek_%28Filoksenos%29_Sarn%C4%B1c%C4%B1.jpg). Afurkanakin. CC BY 4.0.
- <a id="picture-31"></a>**31.** [Horrea.JPG](https://commons.wikimedia.org/wiki/File:Horrea.JPG). Gorinin. CC BY-SA 3.0.
- <a id="picture-32"></a>**32.** [Forum Theodosius Istanbul March 2008 (1).JPG](https://commons.wikimedia.org/wiki/File:Forum_Theodosius_Istanbul_March_2008_%281%29.JPG). Gryffindor. CC BY-SA 4.0.
- <a id="picture-33"></a>**33.** [Byzantine Constantinople-en.png](https://commons.wikimedia.org/wiki/File:Byzantine_Constantinople-en.png). Cplakidas. CC BY-SA 3.0.
- <a id="picture-34"></a>**34.** [YenikapıM2.jpg](https://commons.wikimedia.org/wiki/File:Yenikap%C4%B1M2.jpg). B'Tian D. P. Dorsam. CC BY-SA 3.0.
- <a id="picture-35"></a>**35.** [Treadmillcrane.jpg](https://commons.wikimedia.org/wiki/File:Treadmillcrane.jpg). Marie Reed. Public domain.
- <a id="picture-36"></a>**36.** [Andriake Harbour area 0287.jpg](https://commons.wikimedia.org/wiki/File:Andriake_Harbour_area_0287.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-37"></a>**37.** [Charcoal Kilns, California.JPG](https://commons.wikimedia.org/wiki/File:Charcoal_Kilns,_California.JPG). Mav at English Wikipedia. CC BY-SA 3.0.
- <a id="picture-38"></a>**38.** [Roads in the Roman Empire.jpg](https://commons.wikimedia.org/wiki/File:Roads_in_the_Roman_Empire.jpg). Mellangoose. CC0.
- <a id="picture-40"></a>**40.** [Amphorae stacking.jpg](https://commons.wikimedia.org/wiki/File:Amphorae_stacking.jpg). Ad Meskens. CC BY-SA 3.0.
- <a id="picture-41"></a>**41.** [Meteora's monastery 2.jpg](https://commons.wikimedia.org/wiki/File:Meteora's_monastery_2.jpg). Stathis floros. CC BY-SA 4.0.
- <a id="picture-43"></a>**43.** [Iconostasis in Moscow.jpg](https://commons.wikimedia.org/wiki/File:Iconostasis_in_Moscow.jpg). Public domain.
- <a id="picture-44"></a>**44.** [Istanbul asv2020-02 img48 Galata Tower.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_asv2020-02_img48_Galata_Tower.jpg). A.Savin. FAL.
- <a id="picture-47"></a>**47.** [Sultanahmet Square, Obelisk of Theodosius, Istanbul (52121868925).jpg](https://commons.wikimedia.org/wiki/File:Sultanahmet_Square,_Obelisk_of_Theodosius,_Istanbul_%2852121868925%29.jpg). Ninara. CC BY 2.0.
- <a id="picture-48"></a>**48.** [Columbarium-500.jpg](https://commons.wikimedia.org/wiki/File:Columbarium-500.jpg). Hugh7 at English Wikipedia. CC BY 2.5.
- <a id="picture-49"></a>**49.** [Katharinenkloster Sinai BW 2.jpg](https://commons.wikimedia.org/wiki/File:Katharinenkloster_Sinai_BW_2.jpg). Berthold Werner. CC BY-SA 3.0.
- <a id="picture-50"></a>**50.** [Izadkhvast Caravanserai 01.jpg](https://commons.wikimedia.org/wiki/File:Izadkhvast_Caravanserai_01.jpg). Bernard Gagnon. CC BY-SA 4.0.
- <a id="picture-52"></a>**52.** [Megistis Lavras 3.jpg](https://commons.wikimedia.org/wiki/File:Megistis_Lavras_3.jpg). Aroche. CC BY-SA 3.0.
- <a id="picture-54"></a>**54.** [Serjilla 01.jpg](https://commons.wikimedia.org/wiki/File:Serjilla_01.jpg). Bernard Gagnon. CC BY-SA 3.0.
- <a id="picture-56"></a>**56.** [Bucoleon March 2008 (3).JPG](https://commons.wikimedia.org/wiki/File:Bucoleon_March_2008_%283%29.JPG). Gryffindor. CC BY-SA 4.0.
- <a id="picture-57"></a>**57.** [Part of Tabula Peutingeriana.jpg](https://commons.wikimedia.org/wiki/File:Part_of_Tabula_Peutingeriana.jpg). Unknown authorUnknown author. Public domain.
- <a id="picture-58"></a>**58.** [Dovecote at Nymans Gardens, West Sussex, England May 2006 3.JPG](https://commons.wikimedia.org/wiki/File:Dovecote_at_Nymans_Gardens,_West_Sussex,_England_May_2006_3.JPG). GrahamBould. Public domain.
- <a id="picture-59"></a>**59.** [Insula Ara Coeli - Rome (IT62) - 2021-08-27 - 2.jpg](https://commons.wikimedia.org/wiki/File:Insula_Ara_Coeli_-_Rome_%28IT62%29_-_2021-08-27_-_2.jpg). Chabe01. CC BY-SA 4.0.
- <a id="picture-60"></a>**60.** [Sejilla-ruins.jpg](https://commons.wikimedia.org/wiki/File:Sejilla-ruins.jpg). Heretiq. CC BY-SA 2.5.
- <a id="picture-63"></a>**63.** [A view from The Sphendone of the Hippodrome.jpg](https://commons.wikimedia.org/wiki/File:A_view_from_The_Sphendone_of_the_Hippodrome.jpg). Hbomber. CC BY-SA 4.0.
- <a id="picture-66"></a>**66.** [Palace of the Porphyrogenitus 2.jpg](https://commons.wikimedia.org/wiki/File:Palace_of_the_Porphyrogenitus_2.jpg). Antoloji. CC BY-SA 4.0.
- <a id="picture-68"></a>**68.** [Istanbul Zeyrek Mosque (54523853532).jpg](https://commons.wikimedia.org/wiki/File:Istanbul_Zeyrek_Mosque_%2854523853532%29.jpg). Jorge Franganillo. CC BY 2.0.
- <a id="picture-71"></a>**71.** [The Serpent Column.jpg](https://commons.wikimedia.org/wiki/File:The_Serpent_Column.jpg). Apaleutos25. CC BY-SA 4.0.
- <a id="picture-75"></a>**75.** [Church of Saint Simeon Stylites 17.jpg](https://commons.wikimedia.org/wiki/File:Church_of_Saint_Simeon_Stylites_17.jpg). Bernard Gagnon. CC BY-SA 3.0.
- <a id="picture-76"></a>**76.** [Obelisk of Theodosius I.jpg](https://commons.wikimedia.org/wiki/File:Obelisk_of_Theodosius_I.jpg). Apaleutos25. CC BY-SA 4.0.
- <a id="picture-77"></a>**77.** [Sangarius Bridge, a 430 m late Roman bridge over the river Sangarius built by the East Rom](https://commons.wikimedia.org/wiki/File:Sangarius_Bridge,_a_430_m_late_Roman_bridge_over_the_river_Sangarius_built_by_the_East_Roman_Emperor_Justinian_I_to_improve_communications_between_the_capital_Constantinople_and_the_eastern_provinces_of_his_empire,_Turkey_%2840056210301%29.jpg). Carole Raddato from Frankfurt, Germany. CC BY-SA 2.0.
- <a id="picture-78"></a>**78.** [Constantinople imperial district.png](https://commons.wikimedia.org/wiki/File:Constantinople_imperial_district.png). Cplakidas. CC BY-SA 3.0.
- <a id="picture-79"></a>**79.** [Millingen - Plan of Anemas Prison.jpg](https://commons.wikimedia.org/wiki/File:Millingen_-_Plan_of_Anemas_Prison.jpg). Alexander van Millingen (1840–1915). Public domain.
- <a id="picture-80"></a>**80.** [Βυζαντινά λουτρά Άνω Πόλης 1790.jpg](https://commons.wikimedia.org/wiki/File:%CE%92%CF%85%CE%B6%CE%B1%CE%BD%CF%84%CE%B9%CE%BD%CE%AC_%CE%BB%CE%BF%CF%85%CF%84%CF%81%CE%AC_%CE%86%CE%BD%CF%89_%CE%A0%CF%8C%CE%BB%CE%B7%CF%82_1790.jpg). C messier. CC BY-SA 4.0.
- <a id="picture-81"></a>**81.** [Byzantine beacon system.svg](https://commons.wikimedia.org/wiki/File:Byzantine_beacon_system.svg). Constantine Plakidas. CC BY-SA 3.0.
- <a id="picture-82"></a>**82.** [Μιχαήλ Δαμασκηνός - Α΄ Οικουμενική Σύνοδος 7741.jpg](https://commons.wikimedia.org/wiki/File:%CE%9C%CE%B9%CF%87%CE%B1%CE%AE%CE%BB_%CE%94%CE%B1%CE%BC%CE%B1%CF%83%CE%BA%CE%B7%CE%BD%CF%8C%CF%82_-_%CE%91%CE%84_%CE%9F%CE%B9%CE%BA%CE%BF%CF%85%CE%BC%CE%B5%CE%BD%CE%B9%CE%BA%CE%AE_%CE%A3%CF%8D%CE%BD%CE%BF%CE%B4%CE%BF%CF%82_7741.jpg). C messier. Public domain.
- <a id="picture-83"></a>**83.** [Greekfire-madridskylitzes1.jpg](https://commons.wikimedia.org/wiki/File:Greekfire-madridskylitzes1.jpg). Unknown authorUnknown author. Public domain.
- <a id="picture-84"></a>**84.** [Mosaic of Justinianus I - Basilica San Vitale (Ravenna).jpg](https://commons.wikimedia.org/wiki/File:Mosaic_of_Justinianus_I_-_Basilica_San_Vitale_%28Ravenna%29.jpg). Petar Milošević. CC BY-SA 4.0.
- <a id="picture-85"></a>**85.** [Labarum of Constantine the Great.svg](https://commons.wikimedia.org/wiki/File:Labarum_of_Constantine_the_Great.svg). Labarum_of_Constantine_I.svg: TRAJAN 117 Vexilloid. CC BY-SA 3.0.
- <a id="picture-86"></a>**86.** [Menologion of Basil 024.jpg](https://commons.wikimedia.org/wiki/File:Menologion_of_Basil_024.jpg). Authors of Menologion of Basil II (circa 985 AC, C. Public domain.
- <a id="picture-87"></a>**87.** [The Bath-Gymnasium complex at Sardis, late 2nd - early 3rd century AD, Sardis, Turkey (170](https://commons.wikimedia.org/wiki/File:The_Bath-Gymnasium_complex_at_Sardis,_late_2nd_-_early_3rd_century_AD,_Sardis,_Turkey_%2817098680002%29.jpg). Carole Raddato from FRANKFURT, Germany. CC BY-SA 2.0.
- <a id="picture-88"></a>**88.** [Hagia Sophia Mars 2013.jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_Mars_2013.jpg). Arild Vågen. CC BY-SA 3.0.
- <a id="picture-89"></a>**89.** [The body of Leo V is dragged to the Hippodrome through the Skyla Gate.jpg](https://commons.wikimedia.org/wiki/File:The_body_of_Leo_V_is_dragged_to_the_Hippodrome_through_the_Skyla_Gate.jpg). Public domain.
- <a id="picture-91"></a>**91.** [Christ Pantocrator mosaic from Hagia Sophia 2744 x 2900 pixels 3.1 MB.jpg](https://commons.wikimedia.org/wiki/File:Christ_Pantocrator_mosaic_from_Hagia_Sophia_2744_x_2900_pixels_3.1_MB.jpg). Dianelos Georgoudis. Public domain.
- <a id="picture-92"></a>**92.** [ViennaDioscoridesPlant.jpg](https://commons.wikimedia.org/wiki/File:ViennaDioscoridesPlant.jpg). Unknown authorUnknown author. Public domain.
- <a id="picture-95"></a>**95.** [Byzantine imperial flag, 14th century.svg](https://commons.wikimedia.org/wiki/File:Byzantine_imperial_flag,_14th_century.svg). Cplakidas This file was derived from: Byzantine im. CC BY-SA 3.0.
- <a id="picture-98"></a>**98.** [Büyük Saray Merdiven Kulesi.jpg](https://commons.wikimedia.org/wiki/File:B%C3%BCy%C3%BCk_Saray_Merdiven_Kulesi.jpg). Afurkanakin. CC BY-SA 4.0.
- <a id="picture-99"></a>**99.** [Mercati di Traiano - Roma.jpg](https://commons.wikimedia.org/wiki/File:Mercati_di_Traiano_-_Roma.jpg). NikonZ7II. CC BY-SA 4.0.
- <a id="picture-100"></a>**100.** [Skylitzes. Basil II vs Georgians.jpg](https://commons.wikimedia.org/wiki/File:Skylitzes._Basil_II_vs_Georgians.jpg). Unknown authorUnknown author. Public domain.
- <a id="picture-102"></a>**102.** [Map of Constantinople, Buondelmonti.jpg](https://commons.wikimedia.org/wiki/File:Map_of_Constantinople,_Buondelmonti.jpg). Cristoforo Buondelmonti. Public domain.
- <a id="picture-104"></a>**104.** [Palmer & Guthe image of the Medaba map.jpg](https://commons.wikimedia.org/wiki/File:Palmer_%26_Guthe_image_of_the_Medaba_map.jpg). Paul Palmer, architect in Jerusalem Guthe, Friedri. Public domain.
- <a id="picture-105"></a>**105.** [Xenodochio longobardo1.jpg](https://commons.wikimedia.org/wiki/File:Xenodochio_longobardo1.jpg). Calendasco. CC BY-SA 2.5.
- <a id="picture-107"></a>**107.** [2012 Church of Panagia Kapnikarea 1.jpg](https://commons.wikimedia.org/wiki/File:2012_Church_of_Panagia_Kapnikarea_1.jpg). Chris06. CC BY-SA 4.0.
- <a id="picture-108"></a>**108.** [THES Panaghia Chalkeon 5944.JPG](https://commons.wikimedia.org/wiki/File:THES_Panaghia_Chalkeon_5944.JPG). Konstantinos Stampoulis (el:User:Geraki). CC BY-SA 2.5.
- <a id="picture-109"></a>**109.** [Gurlitt Justinian column.jpg](https://commons.wikimedia.org/wiki/File:Gurlitt_Justinian_column.jpg). Public domain.
- <a id="picture-112"></a>**112.** [Goths' Column, Gulhane Park, Istanbul, 2017.jpg](https://commons.wikimedia.org/wiki/File:Goths'_Column,_Gulhane_Park,_Istanbul,_2017.jpg). Bjørn Erik Pedersen. CC BY-SA 4.0.
- <a id="picture-117"></a>**117.** [Charles Lyell - Pillars of Pozzuoli.jpg](https://commons.wikimedia.org/wiki/File:Charles_Lyell_-_Pillars_of_Pozzuoli.jpg). Charles Lyell. Public domain.
- <a id="picture-118"></a>**118.** [Saloniki City Walls 2.jpg](https://commons.wikimedia.org/wiki/File:Saloniki_City_Walls_2.jpg). Julian Nyča. CC BY-SA 3.0.
- <a id="picture-119"></a>**119.** [Ναός Αγίας Αικατερίνης, Θεσσαλονίκη 1953.jpg](https://commons.wikimedia.org/wiki/File:%CE%9D%CE%B1%CF%8C%CF%82_%CE%91%CE%B3%CE%AF%CE%B1%CF%82_%CE%91%CE%B9%CE%BA%CE%B1%CF%84%CE%B5%CF%81%CE%AF%CE%BD%CE%B7%CF%82,_%CE%98%CE%B5%CF%83%CF%83%CE%B1%CE%BB%CE%BF%CE%BD%CE%AF%CE%BA%CE%B7_1953.jpg). C messier. CC BY-SA 4.0.
- <a id="picture-121"></a>**121.** [Lighthouse - Thiersch.png](https://commons.wikimedia.org/wiki/File:Lighthouse_-_Thiersch.png). Prof. Hermann Thiersch (1874–1939). Public domain.
- <a id="picture-122"></a>**122.** [Seal of Náchod town from 1570 (big).jpg](https://commons.wikimedia.org/wiki/File:Seal_of_N%C3%A1chod_town_from_1570_%28big%29.jpg). Kozuch. CC BY-SA 3.0.
- <a id="picture-125"></a>**125.** [La place des corporations (Ostia Antica) (5900530118).jpg](https://commons.wikimedia.org/wiki/File:La_place_des_corporations_%28Ostia_Antica%29_%285900530118%29.jpg). Jean-Pierre Dalbéra from Paris, France. CC BY 2.0.
- <a id="picture-128"></a>**128.** [Group of ancient hellenistic an roan oil lamps.jpg](https://commons.wikimedia.org/wiki/File:Group_of_ancient_hellenistic_an_roan_oil_lamps.jpg). Combirom2. CC BY-SA 4.0.
- <a id="picture-129"></a>**129.** [Anadolu Hisarı in 2024 (cropped).jpg](https://commons.wikimedia.org/wiki/File:Anadolu_Hisar%C4%B1_in_2024_%28cropped%29.jpg). flowcomm. CC BY 2.0.
- <a id="picture-130"></a>**130.** [BL Royal Vincent of Beauvais.jpg](https://commons.wikimedia.org/wiki/File:BL_Royal_Vincent_of_Beauvais.jpg). Medieval scribe and illuminator. Public domain.
- <a id="picture-131"></a>**131.** [The Clocktower of Andronicus Cyrrhestes in Athens on May 6, 2021.jpg](https://commons.wikimedia.org/wiki/File:The_Clocktower_of_Andronicus_Cyrrhestes_in_Athens_on_May_6,_2021.jpg). George E. Koronaios. CC BY-SA 2.0.
- <a id="picture-133"></a>**133.** ["Imperial Porphyry" - porphyritic metadacite to porphyritic meta-andesite (Dokhan Volcanic](https://commons.wikimedia.org/wiki/File:%22Imperial_Porphyry%22_-_porphyritic_metadacite_to_porphyritic_meta-andesite_%28Dokhan_Volcanics,_Neoproterozoic,_~593-602_Ma%3B_Mons_Porphyrites,_Red_Sea_Mountains,_Egypt%29_2_%2830040632451%29.jpg). James St. John. CC BY 2.0.
- <a id="picture-136"></a>**136.** [Triumphal Arch of Orange, built during the reign of Augustus on the Via Agrippa to Lyon, A](https://commons.wikimedia.org/wiki/File:Triumphal_Arch_of_Orange,_built_during_the_reign_of_Augustus_on_the_Via_Agrippa_to_Lyon,_Arausio_%2814827022832%29.jpg). Carole Raddato from FRANKFURT, Germany. CC BY-SA 2.0.
- <a id="picture-137"></a>**137.** [Καστροπολιτεια μονεμβασιας.jpg](https://commons.wikimedia.org/wiki/File:%CE%9A%CE%B1%CF%83%CF%84%CF%81%CE%BF%CF%80%CE%BF%CE%BB%CE%B9%CF%84%CE%B5%CE%B9%CE%B1_%CE%BC%CE%BF%CE%BD%CE%B5%CE%BC%CE%B2%CE%B1%CF%83%CE%B9%CE%B1%CF%82.jpg). Katsikas pantelis. CC BY-SA 4.0.
- <a id="picture-138"></a>**138.** [Kloster Daphni 2017.jpg](https://commons.wikimedia.org/wiki/File:Kloster_Daphni_2017.jpg). Ktiv. CC BY-SA 4.0.
- <a id="picture-142"></a>**142.** [Marmara Island aerial view.jpg](https://commons.wikimedia.org/wiki/File:Marmara_Island_aerial_view.jpg). Toksave. CC BY-SA 3.0.
- <a id="picture-143"></a>**143.** [Meister der Kahriye-Cami-Kirche in Istanbul 002.jpg](https://commons.wikimedia.org/wiki/File:Meister_der_Kahriye-Cami-Kirche_in_Istanbul_002.jpg). Meister der Kahriye-Cami-Kirche in Istanbul. Public domain.
- <a id="picture-144"></a>**144.** [Horses of Basilica San Marco bright.jpg](https://commons.wikimedia.org/wiki/File:Horses_of_Basilica_San_Marco_bright.jpg). Horses_of_Basilica_San_Marco.jpg: Tteske derivativ. Public domain.
- <a id="picture-150"></a>**150.** [Barbegal aqueduct 01.jpg](https://commons.wikimedia.org/wiki/File:Barbegal_aqueduct_01.jpg). Licence not read.
- <a id="picture-153"></a>**153.** [NEA MONH.jpg](https://commons.wikimedia.org/wiki/File:NEA_MONH.jpg). Licence not read.
- <a id="picture-154"></a>**154.** [GrandeTaberna.JPG](https://commons.wikimedia.org/wiki/File:GrandeTaberna.JPG). Licence not read.
- <a id="picture-155"></a>**155.** [Khan As'ad Pasha Panorama.jpg](https://commons.wikimedia.org/wiki/File:Khan_As'ad_Pasha_Panorama.jpg). Licence not read.
- <a id="picture-157"></a>**157.** [Sultan Hanı Kervansaray; Nordseite.jpg](https://commons.wikimedia.org/wiki/File:Sultan_Han%C4%B1_Kervansaray%3B_Nordseite.jpg). Licence not read.
- <a id="picture-159"></a>**159.** [Car bed kap deu2.jpg](https://commons.wikimedia.org/wiki/File:Car_bed_kap_deu2.jpg). Licence not read.
- <a id="picture-200"></a>**200.** [Chania neoria.png](https://commons.wikimedia.org/wiki/File:Chania_neoria.png). Attribution.
- <a id="picture-201"></a>**201.** [Chania - Venetian harbor 5.jpg](https://commons.wikimedia.org/wiki/File:Chania_-_Venetian_harbor_5.jpg). Lapplaender. CC BY-SA 3.0 de.
- <a id="picture-202"></a>**202.** [Istanbul Mosaic Museum dec 2016 1517.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_Mosaic_Museum_dec_2016_1517.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-203"></a>**203.** [Istanbul Mosaic Museum Boys on Camel.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_Mosaic_Museum_Boys_on_Camel.jpg). No machine-readable author provided. Pat. CC BY-SA 3.0.
- <a id="picture-207"></a>**207.** [Turkse zeilschepen op de Bosphorus reproductie aquarel, asset u2TbcVNgsXFHZfpeTSusSYj0.tif](https://commons.wikimedia.org/wiki/File:Turkse_zeilschepen_op_de_Bosphorus_reproductie_aquarel,_asset_u2TbcVNgsXFHZfpeTSusSYj0.tif). Unknown authorUnknown author. Public domain.
- <a id="picture-209"></a>**209.** [Apamea 07.jpg](https://commons.wikimedia.org/wiki/File:Apamea_07.jpg). Bernard Gagnon. CC BY-SA 3.0.
- <a id="picture-211"></a>**211.** [Despot's Palace (Mystras, Greece, 2017).jpg](https://commons.wikimedia.org/wiki/File:Despot's_Palace_%28Mystras,_Greece,_2017%29.jpg). Gregor Hagedorn. CC BY-SA 4.0.
- <a id="picture-214"></a>**214.** [Martılar & İstanbul Boğazı - Şubat 2013.ogv](https://commons.wikimedia.org/wiki/File:Mart%C4%B1lar_%26_%C4%B0stanbul_Bo%C4%9Faz%C4%B1_-_%C5%9Eubat_2013.ogv). VikiPicture. CC BY-SA 3.0.
- <a id="picture-306"></a>**306.** [Hagia Sophia courtyard entrance to narthex in 2016 9088.jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_courtyard_entrance_to_narthex_in_2016_9088.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-308"></a>**308.** [Seraphim in Hagia Sofia.jpg](https://commons.wikimedia.org/wiki/File:Seraphim_in_Hagia_Sofia.jpg). Julian Fong. CC BY-SA 2.0.
- <a id="picture-310"></a>**310.** [Seraph mosaic in Hagia Sophia - August 2022.jpg](https://commons.wikimedia.org/wiki/File:Seraph_mosaic_in_Hagia_Sophia_-_August_2022.jpg). Tetiana Stepanets. CC BY-SA 4.0.
- <a id="picture-322"></a>**322.** [3. Part of the domes of Hagia Sophia, Istanbul, Turkey.jpg](https://commons.wikimedia.org/wiki/File:3._Part_of_the_domes_of_Hagia_Sophia,_Istanbul,_Turkey.jpg). Osama Shukir Muhammed Amin FRCP(Glasg). CC BY-SA 4.0.
- <a id="picture-324"></a>**324.** [Apse mosaic Hagia Sophia Virgin and Child.jpg](https://commons.wikimedia.org/wiki/File:Apse_mosaic_Hagia_Sophia_Virgin_and_Child.jpg). Photograph: Myrabella. Public domain.
- <a id="picture-335"></a>**335.** [Church of St. Sophia - DPLA - 819badb39389878fb7d648a2f13b9e53.jpg](https://commons.wikimedia.org/wiki/File:Church_of_St._Sophia_-_DPLA_-_819badb39389878fb7d648a2f13b9e53.jpg). Catsimpoolas, Nicholas. Public domain.
- <a id="picture-348"></a>**348.** [Hagia-Sophia-Grundriss.jpg](https://commons.wikimedia.org/wiki/File:Hagia-Sophia-Grundriss.jpg). Public domain.
- <a id="picture-351"></a>**351.** [Hagia Sophia (16064799696).jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_%2816064799696%29.jpg). Clay Gilliland. CC BY-SA 2.0.
- <a id="picture-352"></a>**352.** [Hagia Sophia (228968325).jpeg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_%28228968325%29.jpeg). Adli Wahid. CC BY-SA 3.0.
- <a id="picture-353"></a>**353.** [Hagia Sophia - Omphalion - Ayasofya - Αγία Σοφία - 47856233651.jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_-_Omphalion_-_Ayasofya_-_%CE%91%CE%B3%CE%AF%CE%B1_%CE%A3%CE%BF%CF%86%CE%AF%CE%B1_-_47856233651.jpg). fusion-of-horizons. CC BY 2.0.
- <a id="picture-354"></a>**354.** [Hagia Sophia Imperial Gate mosaic 2.jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_Imperial_Gate_mosaic_2.jpg). Hagia_Sophia_Imperial_Gate_mosaic.jpg: Photograph: Myrabella. Public domain.
- <a id="picture-356"></a>**356.** [Hagia Sophia Segment.svg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_Segment.svg). Ogodej. CC BY-SA 3.0.
- <a id="picture-364"></a>**364.** [Hram Svetog Save und Hagia Sophia Überlagerunng der Pläne leg P.Cikovac.jpg](https://commons.wikimedia.org/wiki/File:Hram_Svetog_Save_und_Hagia_Sophia_%C3%9Cberlagerunng_der_Pl%C3%A4ne_leg_P.Cikovac.jpg). P.Cikovac. CC BY-SA 4.0.
