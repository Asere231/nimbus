# The catalogue of Constantinople

What every thing on the map looks like, why, and which picture it was modelled on. The buildings are drawn once, in `internal/ui/static/world-models.js` and `world-trades.js`: the 3D world shows them, and `map-cast.js` casts the same models for the map drawn from above, so the two cannot disagree. `map-art.js` draws what is no resource there, `map-scene.js` the ground and the walls, `map-life.js` what moves.

Which building stands for which type, and the history behind it, was approved by Bryan on 2026-12-25: see [the mapping](CONSTANTINOPLE-MAPPING.md). The letters behind "In history" (H1, N2 and so on) are its list of sources. "Read" means that a source says it, "inferred" that it follows from one, "general" that it is general knowledge and "invented" that it is ours.

`test/ui/map-catalogue.test.js` checks that every building the code can draw has an entry here, and that every resource type Nimbus names is listed under the building the code really gives it.

## Rules for all of it

- **The costume never replaces the fact.** A building always carries the resource's real name and its type badge. The Greek name stands beside the real one, in italic, and never alone.
- **Nothing misleads.** A type nobody mapped gets a plain house with its badge. Scenery (trees, ships, citizens, streets) has no label and no count, and the legend says it is scenery.
- **Light** comes from the left. A left wall is its own colour, a right wall is 28% darker, a roof is lighter. Every shape has the same porphyry outline, `#2a0b2e`.
- **Scale**: one plot is a diamond 128 by 64 pixels at zoom 1. A house is one plot wide and about 56 pixels high, and "as high as a house" below means that.
- **Hagia Sophia is the only building of its size**, and stands for the capital itself. Her model and her picture are used once. She is no resource and no scenery, and has her own name on the map. The parish churches are other models, a tenth of her size, without a name.
- **What is not known of a landmark is left plain** and listed in its entry. It is not filled with an invention that looks like a fact.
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
- **Ornament:** Orange standards. Its landmark is the granary of Justinian on Tenedos, see [the 3D world](#the-3d-world).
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
- **Ornament:** Green standards. Its landmark is the Basilike Stoa, see [the 3D world](#the-3d-world).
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

### Ῥεγεών, a district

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

### Ιππόδρομος, function

`racecourse`

- **For:** `aws::lambda::function`, `cloudfunctions.googleapis.com/function`, `microsoft.web/sites` with `kind: functionapp`
- **In history:** The Hippodrome. A race day had about 24 races of seven laps. Up to eight chariots started from the gates, and the track was empty between races. (read, H1, H2)
- **Why:** A function waits, starts on a signal, runs to its end and stops. Many can run at once.
- **Form:** A small track with a spine, starting gates at one end and a curved end. A chariot runs seven laps when a call to the function is recorded, never otherwise.
- **Materials and colours:** Pale stone tiers `#e6d9ba` and marble `#f4ead6`, sand `#dcb870`, a rose obelisk, brick gates.
- **Roof:** Tile over the starting gates and the emperor’s box, in the city’s colour. The track is open.
- **Doors and windows:** Five gates at one end, dark inside.
- **Ornament:** A spine with an obelisk and gilded turning posts, a box for the emperor, the track itself empty.
- **Scale:** 24 by 20 m and 10 m high, on a plot of 24 m.
- **Animation:** A chariot runs seven laps when Nimbus records a call to this function. Between calls nobody runs.
- **Status:** As every building. Creating: scaffolding. Failed: a red column and smoke. Stopped: in shade.
- **Zoom:** City: the curved end. District: gates and spine. Building: the team, while it runs.
- **Modelled on:** [picture 400](#picture-400): teams of four at full run; [picture 63](#picture-63): the curved end and its substructure; [picture 76](#picture-76): the obelisk on the spine.

### Κάγκελλα, what starts a function

`gates`

- **For:** `aws::lambda::eventsourcemapping`
- **In history:** The carceres, the starting gates at the north end of the Hippodrome. (read, H1)
- **Why:** A mapping holds the function back until records arrive, then lets it run.
- **Form:** A row of arched gates. Open when enabled, shut when disabled.
- **Materials and colours:** Marble piers, brick above, plank doors `#8a5a33`.
- **Roof:** In the city’s roof colour, one long ridge.
- **Doors and windows:** Five arches with two leaves each.
- **Ornament:** A blue flag at one end and a green one at the other.
- **Scale:** 23 by 13 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. Its doors stand open, and shut when the API says the mapping is disabled.
- **Zoom:** District: the row of arches. Building: the open or shut leaves.
- **Modelled on:** [picture 400](#picture-400): the teams that came out of them. No picture of the starting gates was found. Their row of arches is from the description (H1), their look is invented.

### Μνημεῖον Πορφυρίου, published version

`victor`

- **For:** `aws::lambda::version`
- **In history:** The statue bases of the charioteer Porphyrius on the spine of the track: seven are known and two survive. (read, H3)
- **Why:** A version is a record of one state, cut in stone and never changed.
- **Form:** A carved base with a bronze charioteer. The version number is on the plaque.
- **Materials and colours:** Marble base, bronze `#8a6a3a` team, a gold wreath.
- **Roof:** None.
- **Doors and windows:** None. A carved field on two sides.
- **Ornament:** Four bronze horses, the driver, his wreath held up.
- **Scale:** 11 by 9 m and 13 m high, on a plot of 24 m.
- **Animation:** None: a version never changes.
- **Status:** As every building.
- **Zoom:** District: the base. Building: horses and wreath.
- **Modelled on:** [picture 401](#picture-401): the carved base of the charioteer, on all four sides; [picture 144](#picture-144): four bronze horses in step.

### Δῆμος, function alias

`factions`

- **For:** `aws::lambda::alias`
- **In history:** The Blues and the Greens, the racing factions. (read, H4)
- **Why:** An alias is the banner behind which a version runs, and its weights share races between two: a blue and green deployment, literally.
- **Form:** A viewing box with a blue and a green banner. Two weights make two banners of unlike length.
- **Materials and colours:** Marble and stone seats, brick back wall, blue and green cloth with gold hems.
- **Roof:** In the city’s roof colour, on three columns.
- **Doors and windows:** Open to the front.
- **Ornament:** A blue banner. Where a second version has a share of the calls, a green one beside it, as long as its share.
- **Scale:** 20 by 13 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the seats. Building: the banners and who sits under which.
- **Modelled on:** [picture 76](#picture-76): the emperor’s box and the crowd in rows, on the obelisk’s base.

### Στάβλος, function layer

`stable`

- **For:** `aws::lambda::layerversion`
- **In history:** The stables and harness rooms that served the teams. (inferred, H1)
- **Why:** A layer is gear kept once and used by many functions.
- **Form:** A low range of stalls with harness on the wall.
- **Materials and colours:** Brick range on trodden earth `#b08a5a`, a wooden rail.
- **Roof:** In the city’s roof colour, one low ridge.
- **Doors and windows:** Six stalls with dark arches.
- **Ornament:** Harness and collars on the rail, hay, three horses.
- **Scale:** 22 by 14 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the stalls. Building: harness and hay.
- **Modelled on:** [picture 50](#picture-50): a range of like stalls round a yard; [picture 54](#picture-54): a plain low house of cut stone. No picture of the Hippodrome’s stables exists. Invented.

### Οἰκία, virtual machine

`house`

- **For:** `microsoft.compute/virtualmachines`, `aws::ec2::instance`, `compute.googleapis.com/instance`
- **In history:** The domus, the city house. The Notitia counts them for each region. (read, N1)
- **Why:** A whole household of its own: its own rooms, store and door.
- **Form:** Two wings of two storeys round a small yard.
- **Materials and colours:** Plaster, rose or honey, by the resource’s ID, on a stone yard wall.
- **Roof:** In the city’s roof colour, on two wings and a porch.
- **Doors and windows:** Arched windows on two floors, a porch on columns.
- **Ornament:** A yard with a cypress and a well.
- **Scale:** 20 by 18 m and 10 m high, on a plot of 24 m.
- **Animation:** Smoke from the hearth while the API says it is running.
- **Status:** As every building. A larger machine is a higher house: the inspector names the field.
- **Zoom:** City: the plaque. District: wings and yard. Building: windows and well.
- **Modelled on:** [picture 60](#picture-60): the pitched stone houses of Serjilla; [picture 54](#picture-54): two storeys and a yard wall; [picture 211](#picture-211): red tile roofs at Mystras.

### Συνοικία, node pool or scale set

`insula`

- **For:** `microsoft.compute/virtualmachinescalesets`, `microsoft.containerservice/managedclusters/agentpools`, `aws::eks::nodegroup`, `container.googleapis.com/nodepool`
- **In history:** The tenement: many like rooms under one owner. (general)
- **Why:** Equal machines, added and removed together.
- **Form:** A tenement of five storeys over shops.
- **Materials and colours:** Brick `#b4573a` over a stone ground floor.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Shops with arches below, rows of windows on five floors.
- **Ornament:** Wooden balconies and three awnings.
- **Scale:** 20 by 20 m and 24 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. As many houses as the count says, up to nine. The number is on the plaque.
- **Zoom:** City: its height. District: rows of windows. Building: balconies and awnings.
- **Modelled on:** [picture 59](#picture-59): the Ara Coeli insula: shops below, storeys of rooms above; [picture 125](#picture-125): brick streets of Ostia.

### Προσθήκη, VM extension

`annex`

- **For:** `microsoft.compute/virtualmachines/extensions`
- **In history:** A lean-to built on a house. (invented)
- **Why:** It has no life without its machine.
- **Form:** A small lean-to with a tool bench.
- **Materials and colours:** Honey plaster house, timber posts.
- **Roof:** A hipped roof on the house and one slope of tiles over the lean-to, in the city’s colour.
- **Doors and windows:** Two windows. The lean-to is open.
- **Ornament:** A bench, a crate and a jar.
- **Scale:** 17 by 13 m and 11 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: house and lean-to. Building: the bench.
- **Modelled on:** [picture 59](#picture-59): later building leaned against an older house. Invented.

### Κολληγιᾶτοι, availability or placement group

`firewatch`

- **For:** `microsoft.compute/availabilitysets`, `microsoft.compute/proximityplacementgroups`, `microsoft.compute/hostgroups`
- **In history:** The collegiati, the firemen the Notitia lists for each region. Zeno's building law asked for twelve feet between houses. (read, N1, Z1)
- **Why:** The group says how far apart machines stand, so that one fire does not take them all, or that they stand close.
- **Form:** A watch house with buckets, hooks and ladders.
- **Materials and colours:** Stone hall, rose brick tower.
- **Roof:** In the city’s roof colour on both.
- **Doors and windows:** One porphyry door.
- **Ornament:** A ladder, hooks on poles, a row of buckets, a water trough, a bell in the tower.
- **Scale:** 20 by 15 m and 16 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: hall and tower. Building: ladder and buckets.
- **Modelled on:** [picture 402](#picture-402): the barracks of the fire watch at Ostia. The collegiati had no barracks that we know. The look is invented.

### Ἐργαστήριον, web app or static site

`workshop`

- **For:** `microsoft.web/sites`, `microsoft.web/sites/slots`, `microsoft.web/staticsites`
- **In history:** A shop open to the street under the porticoes of the Mese. (read, M1)
- **Why:** It serves whoever comes to its door. A slot is a second shop, made ready behind.
- **Form:** A brick workshop with two gables and a chimney, open to the street.
- **Materials and colours:** Dark brick with pale bands.
- **Roof:** Two gables side by side in the city’s roof colour, and a tall chimney.
- **Doors and windows:** Three wide shop arches.
- **Ornament:** Barrels and crates at the door.
- **Scale:** 21 by 17 m and 15 m high, on a plot of 24 m.
- **Animation:** Smoke from the chimney while running.
- **Status:** As every building.
- **Zoom:** City: chimney. District: arches. Building: barrels.
- **Modelled on:** [picture 99](#picture-99): the row of vaulted shops in Trajan’s Market; [picture 154](#picture-154): a masonry counter open to the street; [picture 87](#picture-87): shops along the wall at Sardis.

### Ἔμβολος, App Service plan

`embolos`

- **For:** `microsoft.web/serverfarms`
- **In history:** A colonnaded portico whose shops paid rent. A law of 424 gives the rents of the shops in the portico of Zeuxippus to the upkeep of the baths. (read, C1)
- **Why:** The plan is the building that is paid for. The apps are the shops in it.
- **Form:** A two-storey portico with shop bays. A bay is open for every app that names the plan.
- **Materials and colours:** Brick shops below, honey plaster above, marble columns with gold capitals.
- **Roof:** In the city’s roof colour, one long roof.
- **Doors and windows:** Five shops with counters, seven windows above.
- **Ornament:** Two storeys of columns in front, five awnings, two passers-by.
- **Scale:** 24 by 15 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. As many as the plan has instances.
- **Zoom:** City: the double colonnade. District: awnings. Building: counters.
- **Modelled on:** [picture 154](#picture-154): shops with wide doors and a counter; [picture 209](#picture-209): a long colonnade before them; [picture 99](#picture-99): shops on two floors.

### Μαγναύρα, logic app

`automaton`

- **For:** `microsoft.logic/workflows`
- **In history:** The throne of the Magnaura: lions that roared and birds that sang, moved by machinery, to awe visitors. (read, G1)
- **Why:** A trigger sets off fixed steps in a fixed order.
- **Form:** A throne hall with a golden tree and two lions. They move only for a recorded run.
- **Materials and colours:** Brick, marble front, porphyry steps, gold throne.
- **Roof:** A high ridge over the nave and lower roofs on the aisles, in the city’s colour.
- **Doors and windows:** One great open arch, windows along the aisles.
- **Ornament:** The throne, two gold lions and a gold tree with birds. It is left open in front so that they are seen.
- **Scale:** 22 by 20 m and 16 m high, on a plot of 24 m.
- **Animation:** None. What it runs is not recorded by Nimbus.
- **Status:** As every building.
- **Zoom:** City: the arch. District: throne. Building: lions and tree.
- **Modelled on:** [picture 98](#picture-98): the brickwork of the Great Palace. No picture of the Magnaura exists. That it had three aisles, the throne, the lions and the tree are in the descriptions (G1); the open front is invented.

### Λιμήν τοῦ Νεωρίου, Container Apps environment

`basin`

- **For:** `microsoft.app/managedenvironments`
- **In history:** The Neorion, the first harbour of the new city, with its docks. (read, P1)
- **Why:** The basin in which all the ships of one environment lie.
- **Form:** A walled basin with ship sheds round it.
- **Materials and colours:** Stone moles with marble tops, brick sheds, sea green water.
- **Roof:** Four barrel roofs in the city’s colour.
- **Doors and windows:** Four sheds open to the water, one entrance between two lights.
- **Ornament:** Two ships and a flame on each mole.
- **Scale:** 23 by 22 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the four sheds. District: ships. Building: the lights.
- **Modelled on:** [picture 34](#picture-34): the excavated harbour of Theodosius; [picture 200](#picture-200): sheds side by side, open to the water; [picture 102](#picture-102): harbours within walls on the old map. Its size and its lights are invented.

### Νεώριον, container app or service

`shipyard`

- **For:** `microsoft.app/containerapps`, `microsoft.containerinstance/containergroups`, `run.googleapis.com/service`
- **In history:** A ship shed with a hull on the slip. (read, P1)
- **Why:** Goods travelled in jars, all alike: containers. The ship is the service that carries them.
- **Form:** Two ship sheds side by side, a hull on the slip.
- **Materials and colours:** Rose brick, timber, brown hull.
- **Roof:** Two long barrel roofs in the city’s colour.
- **Doors and windows:** Two tall open arches.
- **Ornament:** A ship with a sail on the slip, crates: containers as cargo.
- **Scale:** 20 by 23 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. As many as the lowest number of replicas the API gives.
- **Zoom:** City: twin vaults. District: hull. Building: crates.
- **Modelled on:** [picture 200](#picture-200): the Venetian neoria at Chania: a row of long vaults open to the water; [picture 201](#picture-201): the same from across the harbour.

### Δρόμων, container job

`dromon`

- **For:** `microsoft.app/jobs`, `microsoft.batch/batchaccounts`, `run.googleapis.com/job`
- **In history:** The dromon, the oared warship that went out on an order and came home. (general)
- **Why:** A job goes out, does its work and ends.
- **Form:** A galley in an open slip, oars drawn in. It is out while an execution runs.
- **Materials and colours:** Stone quays, timber posts, a porphyry red hull.
- **Roof:** In the city’s roof colour, one long roof on posts.
- **Doors and windows:** Open on every side.
- **Ornament:** A long low galley with nine pairs of oars and a red cabin.
- **Scale:** 23 by 13 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. Out: the slip is empty while an execution runs, where the API says so.
- **Zoom:** City: the long roof. District: the galley. Building: oars.
- **Modelled on:** [picture 83](#picture-83): the dromon: a low hull and banked oars; [picture 201](#picture-201): the shed it lies in.

### Πλοῦς, one execution of a job

`voyage`

- **For:** `run.googleapis.com/execution`
- **In history:** One voyage. (general)
- **Why:** It has a start, an end and an outcome.
- **Form:** A small galley at a mooring: under oars, home, or wrecked.
- **Materials and colours:** Timber hull, sail in the city’s colour, a stone quay.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Mooring ropes to two posts.
- **Scale:** 15 by 10 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. Under sail while it runs, home with the sail down when it has ended, broken in two when it failed.
- **Zoom:** District: hull and sail. Building: ropes.
- **Modelled on:** [picture 15](#picture-15): small hulls and one sail.

### Σκαρίον, revision

`hull`

- **For:** `run.googleapis.com/revision`
- **In history:** A hull on the stocks. (general)
- **Why:** Each is built once and kept. The newest one sails.
- **Form:** A hull on a timber cradle, launched when it carries traffic.
- **Materials and colours:** Fresh timber on the stocks, darker once afloat.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Ribs, props, planks in a pile. Afloat it has a sail in the city’s colour.
- **Scale:** 18 by 10 m and 6 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. On the stocks until it carries traffic, then in the water under sail. The inspector says how much.
- **Zoom:** District: ribs or sail. Building: props and planks.
- **Modelled on:** [picture 34](#picture-34): a hull with its ribs, as excavated; [picture 201](#picture-201): the slip.

### Μηχανικοί, template deployment

`lodge`

- **For:** `microsoft.resources/deployments`
- **In history:** The builders' lodge of the mechanikoi, as Anthemios and Isidoros were called. (general)
- **Why:** A deployment is a plan that has others built.
- **Form:** An open lodge with a drawing floor, a crane and a model.
- **Materials and colours:** Timber posts on earth, a plaster drawing floor, marble blocks.
- **Roof:** In the city’s roof colour, on posts.
- **Doors and windows:** Open.
- **Ornament:** A plan drawn in blue on the floor, a crane with a block, a model of a domed hall on a table.
- **Scale:** 22 by 17 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. Failed: a red column and smoke.
- **Zoom:** District: the crane. Building: plan and model.
- **Modelled on:** [picture 403](#picture-403): masons at work, a scaffold and a hod; [picture 35](#picture-35): a crane with its block. Invented.

### Μονή, cluster

`monastery`

- **For:** `microsoft.containerservice/managedclusters`, `aws::eks::cluster`, `container.googleapis.com/cluster`
- **In history:** The great monasteries, Stoudios and Pantokrator, lived by a written rule, the typikon. (read, T1, T2)
- **Why:** A cluster keeps to a declared state. The control plane is its abbot.
- **Form:** The great church of a monastery, on its own walled ground, with the nodes, deployments, pods and services of the cluster round it.
- **Materials and colours:** Rose brick in courses, marble doorway.
- **Roof:** Five domes on drums and four vaults in the city’s roof colour.
- **Doors and windows:** A porch on columns, tall windows, a rounded apse.
- **Ornament:** A gold cross on each dome.
- **Scale:** 20 by 19 m and 27 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: its dome. City: badge. District: the wall round its ground and what stands in it. Building: porch and crosses.
- **Modelled on:** [picture 22](#picture-22): Hosios Loukas: two churches, cloisonné brickwork, octagonal drum; [picture 52](#picture-52): the courtyard ranges of the Great Lavra; [picture 49](#picture-49): a monastery as one walled block.

### Κοιτών, node

`dormitory`

- **For:** `nimbus.kubernetes/nodes`
- **In history:** The range where the monks slept. (general, T1)
- **Why:** Pods live on it.
- **Form:** A two-storey range with a timber gallery.
- **Materials and colours:** Rose brick, a timber gallery.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Doors and windows in rows along the gallery.
- **Ornament:** A small cross on the ridge.
- **Scale:** 22 by 13 m and 17 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the gallery. Building: doors and posts.
- **Modelled on:** [picture 52](#picture-52): galleries on timber posts above a stone ground floor.

### Τράπεζα, deployment of pods

`refectory`

- **For:** `nimbus.kubernetes/deployments`
- **In history:** The hall where the whole community met. The Pantokrator rule fixed the number of monks at 80. (read, T2)
- **Why:** A deployment fixes how many pods there are.
- **Form:** A long vaulted hall with a rounded end.
- **Materials and colours:** Rose brick.
- **Roof:** One barrel roof in the city’s colour and a half dome over the round end.
- **Doors and windows:** A row of arched windows on the long side.
- **Ornament:** A kitchen chimney, a bench outside.
- **Scale:** 24 by 15 m and 13 m high, on a plot of 24 m.
- **Animation:** Smoke from the kitchen while running.
- **Status:** As every building. The number on the plaque is how many pods are wanted.
- **Zoom:** City: the long vault. District: windows. Building: bench.
- **Modelled on:** [picture 52](#picture-52): the long ranges round the court at the Great Lavra.

### Χορός, replica set

`choir`

- **For:** `nimbus.kubernetes/replicasets`
- **In history:** A monastery sang with two choirs, right and left, taking turns. (general)
- **Why:** The old and the new replica set take over from each other.
- **Form:** A small chapel with one row of stalls.
- **Materials and colours:** Rose brick on a stone floor, wooden stalls.
- **Roof:** In the city’s roof colour, a ridge and a half dome over the apse.
- **Doors and windows:** Three windows on the side.
- **Ornament:** Five choir stalls in a row with a monk in each, a cross on the gable.
- **Scale:** 15 by 12 m and 11 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: chapel and apse. Building: the five stalls.
- **Modelled on:** [picture 49](#picture-49): a church within a monastery and its range; [picture 43](#picture-43): monks before a screen.

### Κελλίον, pod

`cell`

- **For:** `nimbus.kubernetes/pods`
- **In history:** A monk's cell. (general, T1)
- **Why:** One pod, one small dwelling, easily left and taken up.
- **Form:** A round hut with a dome. Pods only.
- **Materials and colours:** Plastered stone.
- **Roof:** A small dome in the city’s roof colour.
- **Doors and windows:** One dark door.
- **Ornament:** A cross on the dome, a bench at the door.
- **Scale:** 13 by 14 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: dome and badge. Building: door and bench.
- **Modelled on:** [picture 138](#picture-138): a small dome on a low round drum; [picture 41](#picture-41): huts alone on the rock.

### Μετόχιον, Fargate profile

`metochion`

- **For:** `aws::eks::fargateprofile`
- **In history:** A monastery's dependency on somebody else's ground. (read, T3)
- **Why:** Pods of the cluster that live on no node of its own.
- **Form:** A small walled church house with the mother house's banner.
- **Materials and colours:** Stone wall, rose brick chapel, plaster range.
- **Roof:** One dome with a cross and a low ridge, in the city’s colour.
- **Doors and windows:** One gate, two windows.
- **Ornament:** A cypress, and the purple banner of the mother house.
- **Scale:** 19 by 18 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the walled square. District: chapel. Building: the banner.
- **Modelled on:** [picture 107](#picture-107): a small church of brick and stone; [picture 41](#picture-41): a house of monks away from the city.

### Διακονία, cluster add-on

`diakonia`

- **For:** `aws::eks::addon`
- **In history:** The service offices of a monastery: bakery, infirmary, lamps. (general, T2)
- **Why:** It serves the cluster and not the users.
- **Form:** A bakehouse with an oven.
- **Materials and colours:** Honey plaster hall, a brick oven.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Windows on the side, the glowing mouth of the oven.
- **Ornament:** A table with seven loaves, a chimney.
- **Scale:** 17 by 13 m and 8 m high, on a plot of 24 m.
- **Animation:** Smoke from the oven while it is active.
- **Status:** As every building.
- **Zoom:** District: the oven. Building: loaves.
- **Modelled on:** [picture 404](#picture-404): the arched mouth of a bakery oven; [picture 405](#picture-405): loaves in a pile, handed out over a table. Invented.

## Buildings: data

### Ὡρεῖον, object storage

`granary`

- **For:** `microsoft.storage/storageaccounts`, `aws::s3::bucket`, `storage.googleapis.com/bucket`
- **In history:** The horrea, such as the Alexandrina in the ninth region. (read, N1)
- **Why:** Goods of any kind in bulk, by the sack.
- **Form:** Two long stores under two gables.
- **Materials and colours:** Dark brick with pale bands.
- **Roof:** Two gables side by side in the city’s roof colour.
- **Doors and windows:** High slits for air between buttresses, loading doors.
- **Ornament:** Sacks and a crate at the foot.
- **Scale:** 21 by 21 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: twin gables. District: buttresses. Building: sacks.
- **Modelled on:** [picture 31](#picture-31): a rebuilt horreum: long, buttressed, few openings; [picture 36](#picture-36): the granary at Andriake; [picture 40](#picture-40): amphorae stacked in rows.

### Θόλος, blob container

`bay`

- **For:** `microsoft.storage/storageaccounts/blobservices/containers`
- **In history:** One vaulted bay of a granary. (inferred, N1)
- **Why:** A container is a part of its account and has its own door: open to all, or shut.
- **Form:** One vault with its own door. The door stands open when it is public.
- **Materials and colours:** Brick `#b4573a`, a marble lintel.
- **Roof:** One barrel roof in the city’s colour.
- **Doors and windows:** One wide door of two leaves with a dark bar.
- **Ornament:** Heaps of grain inside, seen when the door is open.
- **Scale:** 14 by 15 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. The door is open when the API says that anybody may read it, and barred otherwise.
- **Zoom:** District: vault and door. Building: the grain.
- **Modelled on:** [picture 31](#picture-31): one vaulted store beside the next; [picture 427](#picture-427): the doors of a granary, all alike.

### Λογιστήριον, settings of a storage service

`clerk`

- **For:** `microsoft.storage/storageaccounts/blobservices`, `microsoft.storage/storageaccounts/fileservices`, `microsoft.storage/storageaccounts/queueservices`, `microsoft.storage/storageaccounts/tableservices`
- **In history:** The clerk's desk of a store. (inferred)
- **Why:** It holds only the settings of one part of the account.
- **Form:** A desk under an awning.
- **Materials and colours:** Four posts, a wooden desk.
- **Roof:** An awning in the city’s colour with a gold edge.
- **Doors and windows:** Open.
- **Ornament:** A clerk, an ink jar, a rack with rolls.
- **Scale:** 12 by 10 m and 6 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the awning. Building: desk and rolls.
- **Modelled on:** [picture 13](#picture-13): a scribe, his table and his cupboard. Invented.

### Κῶδιξ, database or table

`register`

- **For:** `microsoft.sql/servers/databases`, `microsoft.storage/storageaccounts/tableservices/tables`, `aws::dynamodb::table`
- **In history:** The tax registers of the empire. One, the Cadaster of Thebes, survives in part. (read, R1)
- **Why:** Rows under a key.
- **Form:** A hall with tall shelves of bound registers behind an arcade.
- **Materials and colours:** Honey plaster, marble columns with gold capitals.
- **Roof:** In the city’s roof colour, one ridge and a slope over the columns.
- **Doors and windows:** Five tall arches, each filled with shelves.
- **Ornament:** Four shelves of bound registers in each arch, a porphyry volume on a stand.
- **Scale:** 21 by 17 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. A dashed plot, and no light, when no database runs behind it.
- **Zoom:** City: the columned front. District: shelves. Building: the books.
- **Modelled on:** [picture 13](#picture-13): bound books lying on the shelves of a cupboard; [picture 406](#picture-406): a tax register cut in marble. The hall is invented. The bound books are real.

### Γενικόν, database server

`genikon`

- **For:** `microsoft.dbformysql/flexibleservers`, `microsoft.dbforpostgresql/flexibleservers`, `microsoft.sql/servers`
- **In history:** The Genikon, the office of the general taxes. That the registers lay there is my inference. (inferred, R1)
- **Why:** The server is the office. Its databases are the registers it keeps.
- **Form:** A strong three-storey office round a court.
- **Materials and colours:** Pale stone, a porphyry centre.
- **Roof:** In the city’s roof colour, on three wings and the centre.
- **Doors and windows:** One gilded door, windows on every floor.
- **Ornament:** A great gold coin over the door, a cross, a table with three coins.
- **Scale:** 23 by 21 m and 19 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. A dashed plot when no database runs behind it.
- **Zoom:** City: the porphyry centre. District: the coin. Building: the table.
- **Modelled on:** [picture 66](#picture-66): a hall of three storeys in banded stone and brick; [picture 8](#picture-8): the coin. Its form is not known. Invented.

### Χαρτοφυλάκιον, document database

`chartophylakion`

- **For:** `microsoft.documentdb/databaseaccounts`
- **In history:** The chartophylax kept the documents and records of the Great Church. (read, R2)
- **Why:** Cosmos DB keeps documents, not only rows.
- **Form:** A two-storey record house with chests of scrolls.
- **Materials and colours:** Rose brick, a marble porch.
- **Roof:** A hipped roof with a cross, in the city’s colour.
- **Doors and windows:** Four windows above a porch of five columns.
- **Ornament:** Four chests, each full of single rolled documents.
- **Scale:** 20 by 17 m and 17 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. A dashed plot when no database runs behind it.
- **Zoom:** City: the porch. District: chests. Building: rolls and locks.
- **Modelled on:** [picture 13](#picture-13): books and rolls kept in a chest; [picture 82](#picture-82): clergy with their documents. It was in the patriarch’s palace, whose form is not known. Invented.

### Νυμφαῖον, cache

`nymphaeum`

- **For:** `microsoft.cache/redis`
- **In history:** The four nymphaea of the Notitia: basins in the city, filled from the aqueduct. (read, N2)
- **Why:** Water kept near at hand, so that nobody goes to the source.
- **Form:** A half dome over a basin with running spouts. Dry when no engine runs.
- **Materials and colours:** Marble, water `#4fa3a5`, a porphyry spout.
- **Roof:** A half dome in the city’s colour.
- **Doors and windows:** One great arch, open.
- **Ornament:** Columns round the back wall, a broad basin.
- **Scale:** 21 by 21 m and 16 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. The basin is dry and the spouts are still when nothing runs behind it.
- **Zoom:** City: the arch. District: water. Building: the spouts.
- **Modelled on:** [picture 407](#picture-407): columns before niches, and water into a long basin; [picture 408](#picture-408): the basin’s rim.

### Κινστέρνα, file share

`cistern`

- **For:** `microsoft.storage/storageaccounts/fileservices/shares`
- **In history:** The cisterns, from which many houses drew at the same time. (read, N2)
- **Why:** Many machines use one share at once.
- **Form:** The ground cut open to show a hall of columns that stands in water.
- **Materials and colours:** Stone rim, marble columns, water `#4fa3a5`, a brick vault.
- **Roof:** One barrel over the back row, in the city’s colour. The rest is cut open.
- **Doors and windows:** Open.
- **Ornament:** Rows of columns standing in the water.
- **Scale:** 22 by 20 m and 11 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: columns in water.
- **Modelled on:** [picture 14](#picture-14): the Basilica Cistern: red light, columns doubled in the water; [picture 29](#picture-29): marble columns close together; [picture 30](#picture-30): tall brick vaults of Philoxenos.

### Πιθεών, disk or snapshot

`pithos`

- **For:** `microsoft.compute/disks`, `microsoft.compute/snapshots`
- **In history:** A cellar of great jars, sunk in the floor of a house. (general)
- **Why:** A disk belongs to a machine and keeps what is in it.
- **Form:** A yard of great jars, sunk to the shoulder.
- **Materials and colours:** Terracotta `#c0703f`, earth, a low stone wall.
- **Roof:** None.
- **Doors and windows:** A gap in the wall.
- **Ornament:** Twelve great jars and a trough.
- **Scale:** 19 by 19 m and 4 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. A snapshot is one large jar with a lid and a red seal.
- **Zoom:** District: the jars. Building: the seal.
- **Modelled on:** [picture 40](#picture-40): the jar shapes and their pale crust.

### Εἰκονογραφεῖον, machine image or gallery

`iconshop`

- **For:** `microsoft.compute/galleries`, `microsoft.compute/images`
- **In history:** The icon painter copied a fixed model. By Theodore of Stoudios' teaching the copy bears the likeness of its prototype. (read, I1)
- **Why:** Many machines are made after one image.
- **Form:** A painter's workshop with one model and its copies.
- **Materials and colours:** Honey plaster, gold grounds, blue robes.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** A wide dark front, open.
- **Ornament:** One larger panel on an easel and four smaller copies in a row, a painter, a pot of paint.
- **Scale:** 21 by 16 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: model and copies. Building: painter.
- **Modelled on:** [picture 409](#picture-409): the painter at his panel; [picture 410](#picture-410): panel, easel and pots. The shop is invented.

### Ὡρολόγιον, subscription snapshot

`horologion`

- **For:** `pubsub.googleapis.com/snapshot`
- **In history:** The clock house near the Augustaion. (read, O1)
- **Why:** The snapshot holds one instant of a subscription's backlog.
- **Form:** A front with a sundial and small doors. The hands stand at the snapshot's time.
- **Materials and colours:** Marble.
- **Roof:** In the city’s roof colour, one gable.
- **Doors and windows:** Twelve small doors in two rows, one of them lit.
- **Ornament:** A dial, and a gilded stand before the building.
- **Scale:** 15 by 12 m and 14 m high, on a plot of 24 m.
- **Animation:** None: a snapshot is one moment, so the hands do not move.
- **Status:** As every building.
- **Zoom:** District: the dial. Building: the twelve doors.
- **Modelled on:** [picture 131](#picture-131): a building that is a clock. The Horologion by the Augustaion is described and not drawn. Its twelve doors are after the descriptions of ancient public clocks.

### Κεραμεῖον, container registry

`kiln`

- **For:** `microsoft.containerregistry/registries`
- **In history:** A potter's yard: jars made alike and stamped. (general)
- **Why:** It keeps the images that containers are made from.
- **Form:** A domed kiln with its shed and its jars.
- **Materials and colours:** Fired clay, brick shed.
- **Roof:** The kiln’s own dome with a vent, and a gable in the city’s colour.
- **Doors and windows:** A glowing stoke hole.
- **Ornament:** Jars of one shape in a row, a pile of wood.
- **Scale:** 21 by 19 m and 11 m high, on a plot of 24 m.
- **Animation:** A thread of smoke while running.
- **Status:** As every building.
- **Zoom:** City: the clay dome. District: jars.
- **Modelled on:** [picture 35](#picture-35): the man-driven wheel of the medieval crane; [picture 40](#picture-40): jars stacked neck between shoulders; [picture 37](#picture-37): the plain beehive shape of a kiln.

## Buildings: monitoring

### Βιβλιοθήκη, logs and traces

`library`

- **For:** `microsoft.insights/components`, `microsoft.operationalinsights/workspaces`, `microsoft.operationsmanagement/solutions`, `aws::logs::loggroup`
- **In history:** The imperial library that Constantius II founded, with its copyists. (read, L1)
- **Why:** Everything written down and kept to be read later.
- **Form:** A hall with columns all round, on six steps.
- **Materials and colours:** Marble on six steps.
- **Roof:** In the city’s roof colour, a temple roof.
- **Doors and windows:** Open between columns, a dark door behind.
- **Ornament:** A colonnade all round.
- **Scale:** 20 by 20 m and 16 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: columns. District: steps and door.
- **Modelled on:** [picture 2](#picture-2): the Library of Celsus: paired columns, niches with statues; [picture 13](#picture-13): the cupboard with its books lying flat.

### Νοτάριος, diagnostic setting

`notary`

- **For:** `microsoft.insights/diagnosticsettings`
- **In history:** A notary. The Book of the Eparch opens with their guild. (read, E1)
- **Why:** He writes down what happens in one place and sends it to the library.
- **Form:** A booth with a scribe.
- **Materials and colours:** Honey plaster, a purple awning.
- **Roof:** A small hipped roof in the city’s colour.
- **Doors and windows:** One wide window with a counter.
- **Ornament:** The notary, a scroll with gold ends, a gilded sign.
- **Scale:** 11 by 10 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the awning. Building: the scroll.
- **Modelled on:** [picture 13](#picture-13): the writer at his table.

### Σκοπιά, alert or network watcher

`watchtower`

- **For:** `microsoft.alertsmanagement/alerts`, `microsoft.insights/metricalerts`, `microsoft.network/networkwatchers`
- **In history:** A lookout tower. (general, B1)
- **Why:** It watches one thing and lights its fire. The fire burns only for an alert that has fired.
- **Form:** A tall square tower with a fire basket.
- **Materials and colours:** Stone with pale courses, a small brick guardhouse.
- **Roof:** A canopy in the city’s colour on four posts.
- **Doors and windows:** A door and slits.
- **Ornament:** A brazier with logs under the canopy.
- **Scale:** 16 by 12 m and 30 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. The fire burns only when the API reports the alert as fired.
- **Zoom:** City: height. District: brazier.
- **Modelled on:** [picture 81](#picture-81): the chain of beacons that ran to the capital; [picture 44](#picture-44): the plain round shaft of Galata with a gallery near the top; [picture 118](#picture-118): rubble and brick of the Thessaloniki walls.

### Βίγλα, action group

`vigla`

- **For:** `microsoft.insights/actiongroups`
- **In history:** The Vigla, the regiment of the Watch, which guarded the palace. (read, V1)
- **Why:** An action group is who is woken.
- **Form:** A guardroom with shields and a bell.
- **Materials and colours:** Rose brick, a stone parapet.
- **Roof:** Flat behind crenels, with a low roof in the city’s colour.
- **Doors and windows:** One porphyry door, windows on two floors.
- **Ornament:** Shields on poles in red and blue, a great bell on a frame, two guards.
- **Scale:** 21 by 16 m and 11 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: crenels. District: shields. Building: the bell.
- **Modelled on:** [picture 84](#picture-84): guards with shields; [picture 118](#picture-118): walls with crenels. Invented.

### Ἀννώνα, autoscale setting

`annona`

- **For:** `microsoft.insights/autoscalesettings`
- **In history:** The prefect of the grain supply, who measured what the city needed. (read, A1)
- **Why:** It raises and lowers the number by the need.
- **Form:** An office with a great balance.
- **Materials and colours:** Honey plaster hall, a gold balance on a wooden post.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Windows on the side.
- **Ornament:** Sacks of grain in one pan, a weight in the other.
- **Scale:** 17 by 14 m and 9 m high, on a plot of 24 m.
- **Animation:** None: Nimbus does not record a scaling decision as an event.
- **Status:** As every building.
- **Zoom:** District: the balance. Building: sacks and weight.
- **Modelled on:** [picture 405](#picture-405): goods handed out in public. No picture of a Byzantine public balance was found. A common balance.

### Ξενών, backup or recovery

`hospital`

- **For:** `microsoft.recoveryservices/vaults`, `microsoft.dataprotection/backupvaults`
- **In history:** The hospital of the Pantokrator, with about fifty beds. (read, T2)
- **Why:** What is hurt is brought back.
- **Form:** Three ranges round a court with a small domed chapel.
- **Materials and colours:** Honey plaster.
- **Roof:** In the city’s roof colour, on three ranges round a court, and a small dome.
- **Doors and windows:** Rows of arched windows, one gate.
- **Ornament:** A cross on the dome, beds of herbs in the court.
- **Scale:** 22 by 21 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the court. Building: herbs.
- **Modelled on:** [picture 92](#picture-92): plant pages of the Vienna Dioscurides; [picture 68](#picture-68): the Pantokrator, whose hospital had fifty beds.

## Buildings: identity and management

### Σκευοφυλάκιον, key vault or key ring

`treasury`

- **For:** `microsoft.keyvault/vaults`, `cloudkms.googleapis.com/keyring`
- **In history:** The skeuophylakion of Hagia Sophia, the round house beside the church that kept the holy vessels. It still stands. (read, S1)
- **Why:** What is precious in one strong round house, given out only to those who may have it.
- **Form:** The skeuophylakion of Hagia Sophia as it still stands: a round building of three storeys.
- **Materials and colours:** Courses of stone and brick, a third storey of brick alone.
- **Roof:** A low dome in the city’s roof colour, with a cross.
- **Doors and windows:** A porch with one gilded door. Two rings of windows, most of them walled up.
- **Ornament:** Marble string courses, a guard on each side.
- **Scale:** 17 by 18 m and 21 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the round body. District: banded walls. Building: door and guards.
- **Modelled on:** [picture 411](#picture-411): the skeuophylakion itself: a round body of banded stone and brick, windows walled up; [picture 7](#picture-7): a thick round wall under one roof.

### Βουλλωτήριον, encryption key

`boulloterion`

- **For:** `cloudkms.googleapis.com/cryptokey`
- **In history:** The iron tongs that struck a lead seal. They stayed with their owner, and only the seals went out. (general)
- **Why:** A key never leaves the vault. Only its signatures do.
- **Form:** Great tongs on a block, inside the vault's yard.
- **Materials and colours:** Iron `#3a2230`, a wooden block on stone, gold.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Two arms on one pin with the die between their jaws, two lead seals beside them.
- **Scale:** 12 by 9 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the arms. Building: the lead seals.
- **Modelled on:** [picture 413](#picture-413): the lead seal it struck. No free picture of the tool was found. Its form, two arms on a pin with a die in each jaw, is general knowledge.

### Σφραγίς, key pair or certificate

`seal`

- **For:** `microsoft.compute/sshpublickeys`, `microsoft.eventgrid/namespaces/cacertificates`, `microsoft.eventhub/namespaces/authorizationrules`, `microsoft.eventhub/namespaces/eventhubs/authorizationrules`, `microsoft.relay/namespaces/authorizationrules`, `microsoft.relay/namespaces/hybridconnections/authorizationrules`, `microsoft.servicebus/namespaces/authorizationrules`, `microsoft.servicebus/namespaces/queues/authorizationrules`, `microsoft.servicebus/namespaces/topics/authorizationrules`, `aws::ec2::keypair`
- **In history:** The lead seal that proved who sent a letter. (general)
- **Why:** It proves who is speaking.
- **Form:** A lead seal under a canopy.
- **Materials and colours:** Marble, a lead disc.
- **Roof:** A small canopy in the city’s colour on four columns.
- **Doors and windows:** Open.
- **Ornament:** A lead seal with a cross, on a porphyry stand.
- **Scale:** 13 by 13 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: canopy and disc.
- **Modelled on:** [picture 4](#picture-4): the hanging gold bull under an emperor’s charter; [picture 122](#picture-122): a disc seal with its border of letters.

### Χαραγή, role or service identity

`mint`

- **For:** `microsoft.managedidentity/userassignedidentities`, `aws::iam::role`, `iam.googleapis.com/serviceaccount`
- **In history:** The imperial mint: a coin is taken everywhere for the face on it. (general)
- **Why:** It gives out tokens that are taken for whose they are.
- **Form:** A strong square workshop with a great coin before it.
- **Materials and colours:** Pale stone.
- **Roof:** In the city’s roof colour, one gable, and a chimney.
- **Doors and windows:** A porphyry door between two columns.
- **Ornament:** A great gold coin with a cross stands before the door.
- **Scale:** 18 by 19 m and 14 m high, on a plot of 24 m.
- **Animation:** Smoke from the chimney while it is in use.
- **Status:** As every building.
- **Zoom:** City: the coin. District: chimney.
- **Modelled on:** [picture 8](#picture-8): the frontal helmeted bust and beaded rim of the solidus; [picture 17](#picture-17): the cup-shaped hyperpyron.

### Βεστιάριον, instance profile

`vestiarion`

- **For:** `aws::iam::instanceprofile`
- **In history:** The Vestiarion, the imperial wardrobe office, later the treasury. That robes of office came from it is my inference. (inferred, V2)
- **Why:** The profile is the robe of office that a machine puts on to act in a role.
- **Form:** A wardrobe hall with robes on stands.
- **Materials and colours:** Rose brick, purple, blue and red cloth, gold.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** A wide dark front, open.
- **Ornament:** Three court robes on stands, each with a gold band down the front.
- **Scale:** 17 by 14 m and 8 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: three robes. Building: hems and bands.
- **Modelled on:** [picture 414](#picture-414): the jewelled loros down the front; [picture 415](#picture-415): court dress in ranks; [picture 84](#picture-84): purple cloak and gold. The hall is invented.

### Κλητορολόγιον, user

`kletorologion`

- **For:** `aws::iam::user`
- **In history:** The list of 899 that gives every office holder his rank. (read, K1)
- **Why:** A user is one named person on the list.
- **Form:** A lectern with a roll of names.
- **Materials and colours:** Marble steps, a porphyry post, parchment `#f0e2c0`.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** A list of names between two gilded rollers, and the usher who reads it.
- **Scale:** 11 by 11 m and 9 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the sheet. Building: the lines.
- **Modelled on:** [picture 130](#picture-130): a scribe and his roll. The list was a treatise. That it stands on a post is invented.

### Σκρίνιον τῶν βαρβάρων, outside identity provider

`barbaroi`

- **For:** `aws::iam::oidcprovider`, `iam.googleapis.com/workloadidentitypool`, `iam.googleapis.com/workloadidentitypoolprovider`
- **In history:** The Bureau of Barbarians, which kept the records of dealings with foreigners. (read, F1)
- **Why:** It vouches for people whom another power has already named.
- **Form:** An office with foreign banners at the door.
- **Materials and colours:** Pale stone, a marble porch.
- **Roof:** In the city’s roof colour, a gable and a slope over the porch.
- **Doors and windows:** Windows on two floors.
- **Ornament:** Four foreign standards, envoys, a chest of gifts, a cross on the ridge.
- **Scale:** 22 by 17 m and 14 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: standards. District: envoys.
- **Modelled on:** [picture 415](#picture-415): guards and foreigners round the emperor; [picture 100](#picture-100): peoples of other dress. Its form is not known. Invented.

### Χρυσόβουλλον, grant

`chrysobull`

- **For:** `microsoft.authorization/roleassignments`, `microsoft.eventgrid/namespaces/permissionbindings`, `aws::eks::accessentry`, `aws::iam::policy`
- **In history:** A decree with the emperor's gold seal, which gave a right to somebody. (read, X1)
- **Why:** Who may do what, and where.
- **Form:** An emperor’s charter, unrolled between two posts. For grants only.
- **Materials and colours:** Parchment, gold, marble.
- **Roof:** None.
- **Doors and windows:** None.
- **Ornament:** Lines of writing between two posts, a gold seal.
- **Scale:** 10 by 7 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: the sheet. Building: seal.
- **Modelled on:** [picture 4](#picture-4): the charter of Alexios III: emperor and empress, tall narrow sheet, gold seals.

### Ἔπαρχος, policy or rule

`eparch`

- **For:** `microsoft.authorization/policyassignments`, `microsoft.authorization/policydefinitions`, `microsoft.network/firewallpolicies`, `microsoft.servicebus/namespaces/topics/subscriptions/rules`, `microsoft.storage/storageaccounts/managementpolicies`
- **In history:** The Eparch governed the city and its guilds by the Book of the Eparch. (read, E1, E2)
- **Why:** A rule for everyone in a place, not a gift to one.
- **Form:** The Praetorium: a court front with an open book.
- **Materials and colours:** Honey plaster, marble columns with gold capitals, four steps.
- **Roof:** In the city’s roof colour, a temple roof with a gold disc in the gable.
- **Doors and windows:** Three tall doors.
- **Ornament:** The Book of the Eparch, open on a stand before the door.
- **Scale:** 22 by 18 m and 14 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the front. District: the book.
- **Modelled on:** [picture 416](#picture-416): a temple front on steps with one great door. The praetorium’s form is not known. A public hall of the period.

### Ἅλυσις, management lock

`chain`

- **For:** `microsoft.authorization/locks`
- **In history:** The great chain that closed the Golden Horn. (read, J1)
- **Why:** While it hangs, nothing gets out or in: nothing can be deleted or changed.
- **Form:** A chain between two short towers, at the place it locks.
- **Materials and colours:** Stone towers, iron links, water.
- **Roof:** None: crenels.
- **Doors and windows:** Slits.
- **Ornament:** A chain hanging from tower to tower, each link turned against the next, and a gilded lock.
- **Scale:** 25 by 8 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: chain. Building: lock.
- **Modelled on:** [picture 417](#picture-417): the links of the chain itself; [picture 418](#picture-418): how large they are.

### Παλάτιον, management group

`palace`

- **For:** `microsoft.management/managementgroups`
- **In history:** The Great Palace. (read, D1)
- **Why:** It rules over whole cities.
- **Form:** A throne hall between two wings, behind a colonnade.
- **Materials and colours:** Honey plaster, porphyry, marble columns.
- **Roof:** A gold dome on a drum, gables in the city’s colour.
- **Doors and windows:** A colonnade of eight columns, windows on two floors.
- **Ornament:** Two purple banners.
- **Scale:** 23 by 20 m and 24 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: gold dome. District: colonnade.
- **Modelled on:** [picture 78](#picture-78): the terraces of the palace going down to the sea; [picture 66](#picture-66): the striped arcades of Tekfur Palace; [picture 56](#picture-56): the loggia over the sea wall at Boukoleon; [picture 18](#picture-18): an eight-sided domed hall.

## Buildings: messaging

### Λογοθέσιον τοῦ δρόμου, messaging namespace or event domain

`logothesion`

- **For:** `microsoft.eventgrid/domains`, `microsoft.eventgrid/namespaces`, `microsoft.servicebus/namespaces`
- **In history:** The office of the logothete of the dromos, head of the imperial post. (read, D2)
- **Why:** It holds many topics and queues and carries nothing itself.
- **Form:** An office with a courtyard and post horses.
- **Materials and colours:** Rose brick, a marble gate.
- **Roof:** In the city’s roof colour, on three wings.
- **Doors and windows:** One porphyry door, windows all round.
- **Ornament:** A gold disc over the door, three horses, two couriers, a trough.
- **Scale:** 23 by 20 m and 13 m high, on a plot of 24 m.
- **Animation:** None. A rider leaves only for a recorded delivery.
- **Status:** As every building.
- **Zoom:** City: three wings. District: horses.
- **Modelled on:** [picture 155](#picture-155): ranges round one court; [picture 57](#picture-57): the roads it had in its care. Its form is not known. Invented.

### Δρόμος, topic

`dromos`

- **For:** `microsoft.eventgrid/domains/topics`, `microsoft.eventgrid/namespaces/topics`, `microsoft.eventgrid/namespaces/topicspaces`, `microsoft.eventgrid/systemtopics`, `microsoft.eventgrid/topics`, `microsoft.servicebus/namespaces/topics`, `pubsub.googleapis.com/topic`
- **In history:** The imperial post. (read, D2, D3)
- **Why:** A message handed in here goes out to every station that asked for it.
- **Form:** A station of the imperial post.
- **Materials and colours:** Rose brick, a stone porch.
- **Roof:** In the city’s roof colour, on hall, porch and tower.
- **Doors and windows:** Arches under the porch.
- **Ornament:** Two horses at a rail, a trough, a tower.
- **Scale:** 23 by 20 m and 18 m high, on a plot of 24 m.
- **Animation:** A rider leaves only for a recorded event.
- **Status:** As every building.
- **Zoom:** City: tower. District: horses.
- **Modelled on:** [picture 57](#picture-57): the post road map with its stations; [picture 100](#picture-100): riders in the Madrid Skylitzes.

### Ἀλλαγή, subscription or client

`station`

- **For:** `microsoft.eventgrid/domains/eventsubscriptions`, `microsoft.eventgrid/domains/topics/eventsubscriptions`, `microsoft.eventgrid/eventsubscriptions`, `microsoft.eventgrid/namespaces/clientgroups`, `microsoft.eventgrid/namespaces/clients`, `microsoft.eventgrid/namespaces/topics/eventsubscriptions`, `microsoft.eventgrid/systemtopics/eventsubscriptions`, `microsoft.eventgrid/topics/eventsubscriptions`, `microsoft.servicebus/namespaces/topics/subscriptions`, `pubsub.googleapis.com/subscription`
- **In history:** The change stations of the post, with fresh horses. (read, D3)
- **Why:** Each receives the post of one road.
- **Form:** A small stable with two stalls by the road.
- **Materials and colours:** Brick on trodden earth.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Two stalls and a door.
- **Ornament:** Two horses, hay, a feeding trough, a mile column.
- **Scale:** 16 by 13 m and 8 m high, on a plot of 24 m.
- **Animation:** None. A rider leaves only for a recorded delivery.
- **Status:** As every building.
- **Zoom:** District: stalls. Building: the column.
- **Modelled on:** [picture 57](#picture-57): the stations on the road map; [picture 50](#picture-50): stalls for the animals. Invented.

### Βαθμοί, queue

`steps`

- **For:** `microsoft.servicebus/namespaces/queues`, `microsoft.storage/storageaccounts/queueservices/queues`, `aws::sqs::queue`
- **In history:** The bread steps. By law each loaf was given out on the steps, in public, to a person named on a bronze tablet there. A modern study counts 117 in the Notitia. (read, B2, B3)
- **Why:** A line in order, and each message handed to one taker.
- **Form:** A flight of steps with a counter and a bronze tablet. The number waiting is on the plaque. It comes from the store that keeps the messages. A queue nobody counts has no number and nobody on its steps.
- **Materials and colours:** Marble and stone steps, brick hall, bronze tablet.
- **Roof:** In the city’s roof colour, one ridge.
- **Doors and windows:** Three arches over a counter.
- **Ornament:** Nine loaves on the counter, the bronze tablet with the names, and one person for each message that waits: up to 31 in line, and up to 8 in grey at the side for a Service Bus queue’s dead letters. They are drawn 1.7 times life size, to be seen.
- **Scale:** 21 by 16 m and 13 m high, on a plot of 24 m.
- **Animation:** The line is as long as the queue is now. It is asked for after each API call and every 2.5 seconds, and nobody stands there in a replay. A message that a consumer holds has left the line.
- **Status:** As every building.
- **Zoom:** City: the steps. District: the line. Building: tablet and loaves.
- **Modelled on:** [picture 405](#picture-405): bread handed down to people who stand in front. The hall behind them is invented. Steps, line and tablet are in the law (B2).

### Ἀγωγός, event stream

`aqueduct`

- **For:** `microsoft.eventhub/namespaces`, `microsoft.eventhub/namespaces/eventhubs`
- **In history:** The aqueduct of Valens. (read, N2)
- **Why:** It flows on whether or not anybody drinks.
- **Form:** Two tiers of arches with water along the top.
- **Materials and colours:** Limestone, water.
- **Roof:** The open channels.
- **Doors and windows:** Three arches above three.
- **Ornament:** A basin at its foot.
- **Scale:** 24 by 10 m and 18 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. As many channels as the stream has partitions, six at most. The inspector gives the number.
- **Zoom:** City: arches. District: channels.
- **Modelled on:** [picture 28](#picture-28): the two tiers of the Valens aqueduct; [picture 150](#picture-150): broken arches with the channel visible.

### Κρουνός, consumer group

`outlet`

- **For:** `microsoft.eventhub/namespaces/eventhubs/consumergroups`
- **In history:** A public spout fed by the aqueduct. (general, N2)
- **Why:** Each group draws the whole stream at its own pace.
- **Form:** A wall spout with a basin.
- **Materials and colours:** Stone wall, marble basin, a gilded spout.
- **Roof:** A small ridge in the city’s colour.
- **Doors and windows:** A niche.
- **Ornament:** A lion’s head for a spout, a jar, somebody who draws water.
- **Scale:** 13 by 10 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: basin. Building: spout.
- **Modelled on:** [picture 419](#picture-419): a carved head for a spout; [picture 420](#picture-420): a basin in the street.

### Φρυκτός, relay

`signalfire`

- **For:** `microsoft.relay/namespaces`, `microsoft.relay/namespaces/hybridconnections`
- **In history:** The beacon line from Loulon to the capital, 720 km in about an hour. (read, B1)
- **Why:** A relay passes a signal on and keeps nothing.
- **Form:** A beacon on a rock. It burns while the connection has a listener, if the API says so.
- **Materials and colours:** Rock, a round stone tower.
- **Roof:** None: a ring of crenels.
- **Doors and windows:** None.
- **Ornament:** An iron basket, a pile of wood, a watchman and his hut.
- **Scale:** 19 by 20 m and 18 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. The fire burns. It is out, with the logs laid, when the API says that nobody listens.
- **Zoom:** City: rock and fire. District: hut.
- **Modelled on:** [picture 81](#picture-81): the line of beacons to the capital; [picture 44](#picture-44): a round stone tower. The towers’ look is invented.

### Ἔμβολος τῶν Βενετῶν, partner namespace or registration

`latins`

- **For:** `microsoft.eventgrid/partnernamespaces`, `microsoft.eventgrid/partnerregistrations`
- **In history:** The Venetian quarter with its own shops, church and bakery, granted in 1082. (read, W1)
- **Why:** An outside partner with a place of its own in the city.
- **Form:** A small quay house with a lion banner.
- **Materials and colours:** Terracotta plaster `#c4754a`, green water.
- **Roof:** Red tiles, whatever the city: it is not built as the rest are.
- **Doors and windows:** Three arches to the quay, two floors of windows.
- **Ornament:** A bell tower with a pointed roof, a red flag with a gold lion, crates.
- **Scale:** 23 by 20 m and 19 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: bell tower. District: quay. Building: flag.
- **Modelled on:** [picture 421](#picture-421): two rows of round arches on the water; [picture 422](#picture-422): towers at the ends. Its houses are gone. Venice’s own of the thirteenth century was the model.

## Buildings: network

### Πυλωρός, Kubernetes service

`porter`

- **For:** `nimbus.kubernetes/services`
- **In history:** The gatekeeper of a monastery, who receives whoever comes and calls the right brother. (general, T1)
- **Why:** A steady address before pods that change.
- **Form:** A gate lodge with a bell. The bell moves only for a recorded event.
- **Materials and colours:** Stone with brick courses.
- **Roof:** In the city’s roof colour, on lodge and gate.
- **Doors and windows:** One open arch and the porter’s door.
- **Ornament:** A bell in its own small arch over the gate, the porter.
- **Scale:** 17 by 13 m and 14 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: gate and bell. Building: porter.
- **Modelled on:** Nothing in particular. Invented.

### Φρουρά, security group or rule

`guard`

- **For:** `microsoft.eventhub/namespaces/networkrulesets`, `microsoft.network/applicationsecuritygroups`, `microsoft.network/networksecuritygroups`, `microsoft.network/networksecuritygroups/securityrules`, `microsoft.relay/namespaces/networkrulesets`, `microsoft.servicebus/namespaces/networkrulesets`, `microsoft.sql/servers/firewallrules`, `aws::ec2::networkacl`, `aws::ec2::securitygroup`, `compute.googleapis.com/firewall`
- **In history:** The guards at a gate. (read, V3)
- **Why:** They let through or turn away, by a list.
- **Form:** A guardhouse with a tower.
- **Materials and colours:** Stone.
- **Roof:** Flat with crenels.
- **Doors and windows:** A porphyry door and slits.
- **Ornament:** Four shields on poles, two guards.
- **Scale:** 21 by 16 m and 17 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building. A single rule is one guard with his hut.
- **Zoom:** City: tower. District: shields.
- **Modelled on:** [picture 10](#picture-10): the square wall tower with its brick bands; [picture 143](#picture-143): cloak, spear and round shield.

### Φρούριον, firewall

`fortress`

- **For:** `microsoft.network/azurefirewalls`
- **In history:** A fort. (general)
- **Why:** All traffic is made to pass through it.
- **Form:** A keep within four towers.
- **Materials and colours:** Stone.
- **Roof:** Flat with crenels, the keep with a roof in the city’s colour.
- **Doors and windows:** One arch.
- **Ornament:** Four corner towers round a keep.
- **Scale:** 22 by 22 m and 24 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: towers.
- **Modelled on:** [picture 24](#picture-24): the tower ring of Yedikule; [picture 79](#picture-79): the row of vaulted cells in the Prison of Anemas; [picture 129](#picture-129): round towers close together at Anadoluhisarı.

### Χαλκῆ, bastion

`chalke`

- **For:** `microsoft.network/bastionhosts`
- **In history:** The Chalke, the bronze entrance hall of the Great Palace. (read, Y1)
- **Why:** The one guarded door to houses that have no door to the street.
- **Form:** A domed gatehouse with bronze doors.
- **Materials and colours:** Rose brick, marble arches, bronze doors.
- **Roof:** A dome of bronze tiles, whatever the city, with a cross.
- **Doors and windows:** Four great arches; the front one has two bronze leaves.
- **Ornament:** A gold picture over the door, two shields, two guards.
- **Scale:** 21 by 19 m and 25 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: bronze dome. District: doors. Building: the picture.
- **Modelled on:** [picture 412](#picture-412): the picture of Christ of the gate’s kind; [picture 89](#picture-89): a palace gate with guards. It is gone. A dome with bronze tiles on four piers is in the descriptions (Y1).

### Πύλη, VPN or network gateway

`gatehouse`

- **For:** `microsoft.network/virtualnetworkgateways`, `microsoft.network/vpngateways`
- **In history:** A gate of the land walls. (general)
- **Why:** A road from outside ends here.
- **Form:** A gate between two square towers.
- **Materials and colours:** Rose brick towers, marble arch.
- **Roof:** In the city’s roof colour on two square towers.
- **Doors and windows:** One arch.
- **Ornament:** Two blue banners, a cross over the arch.
- **Scale:** 24 by 23 m and 22 m high, on a plot of 24 m.
- **Animation:** None. The state of a connection is written on the connection.
- **Status:** As every building.
- **Zoom:** City: twin towers. District: arch.
- **Modelled on:** [picture 159](#picture-159): the restored gate at Belgradkapı; [picture 136](#picture-136): proportions of a Roman arch; [picture 24](#picture-24): the pylons of the Golden Gate.

### Διαβατικά, private endpoint or private link

`passage`

- **For:** `microsoft.eventgrid/namespaces/privateendpointconnections`, `microsoft.network/privateendpoints`, `microsoft.network/privatelinkservices`
- **In history:** The palace had covered passages. One led from the Daphne to the emperor's box in the Hippodrome. (read, D1)
- **Why:** You reach a public building without setting foot in the street.
- **Form:** A covered gallery on arches over the street, from the subnet to the service.
- **Materials and colours:** Stone arches, a brick gallery.
- **Roof:** In the city’s roof colour, one long ridge.
- **Doors and windows:** Four arches for the street below, eight small windows, a door at each end.
- **Ornament:** People pass under it.
- **Scale:** 25 by 6 m and 13 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the gallery. District: arches.
- **Modelled on:** [picture 56](#picture-56): a gallery high over a wall on the sea; [picture 28](#picture-28): arches with a street below.

### Κομμέρκιον, NAT gateway

`customs`

- **For:** `microsoft.network/natgateways`, `aws::ec2::natgateway`
- **In history:** The customs, where the kommerkiarios sat. (read, U1)
- **Why:** Everything leaves by one door, under one seal.
- **Form:** The customs house, with its one door.
- **Materials and colours:** Stone, a porch on columns.
- **Roof:** A hipped roof, a porch and a small dome in the city’s colour.
- **Doors and windows:** One way through.
- **Ornament:** Scales, jars and a crate at the door.
- **Scale:** 21 by 20 m and 16 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: dome. District: scales.
- **Modelled on:** [picture 125](#picture-125): the offices of the shippers at Ostia; [picture 102](#picture-102): warehouses along the harbour wall.

### Ἀγορά, load balancer

`market`

- **For:** `microsoft.network/loadbalancers`
- **In history:** A market square: buyers spread over the stalls. (general)
- **Why:** Requests spread over like servers.
- **Form:** A round pavilion with six stalls. For plain load balancing only.
- **Materials and colours:** Marble pavement, five colours of awning.
- **Roof:** A round pavilion in the city’s colour.
- **Doors and windows:** Open on every side.
- **Ornament:** Six stalls with goods.
- **Scale:** 21 by 21 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: awnings. District: goods.
- **Modelled on:** [picture 117](#picture-117): the round pavilion and columns of the macellum; [picture 99](#picture-99): shops in tiers round a curve.

### Τετράπυλον, application gateway

`tetrapylon`

- **For:** `microsoft.network/applicationgateways`, `microsoft.network/frontdoors`, `microsoft.cdn/profiles`
- **In history:** A four-way arch over a crossing. (read, Q1)
- **Why:** Where you go depends on what you ask for: host and path.
- **Form:** An arch with four ways, one road for each rule.
- **Materials and colours:** Marble.
- **Roof:** A pyramid in the city’s colour with a gilded ball.
- **Doors and windows:** Four arches, one to each street.
- **Ornament:** Four free columns with gold capitals, a gilded sign over each arch.
- **Scale:** 23 by 23 m and 19 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: four arches. District: signs.
- **Modelled on:** [picture 424](#picture-424): four groups of columns and a way through; [picture 423](#picture-423): seen from the corner; [picture 26](#picture-26): four arches under one roof. The one on the Mese is known only by name. Its roof is invented.

### Ἐπὶ τῶν δεήσεων, API Management

`petitions`

- **For:** `microsoft.apimanagement/service`
- **In history:** The master of petitions, who received every petition and answered it. (read, Q2)
- **Why:** One desk before many offices. It checks who asks.
- **Form:** A hall with one long counter.
- **Materials and colours:** Rose brick, marble columns, a long wooden counter.
- **Roof:** In the city’s roof colour, a high ridge and a slope over the counter.
- **Doors and windows:** Windows above.
- **Ornament:** Three clerks, six petitioners in line, a gilded notice.
- **Scale:** 22 by 19 m and 13 m high, on a plot of 24 m.
- **Animation:** None: the line does not count calls.
- **Status:** As every building.
- **Zoom:** City: the porch. District: counter. Building: the line.
- **Modelled on:** [picture 82](#picture-82): an official’s bench and those who wait. The hall is invented.

### Μίλιον, route table or router

`milion`

- **For:** `microsoft.network/routetables`, `aws::ec2::routetable`, `compute.googleapis.com/router`
- **In history:** The Milion, from which every road was measured. (read, M2)
- **Why:** It says which way leads where.
- **Form:** The domed arch from which every road was measured.
- **Materials and colours:** Marble.
- **Roof:** A dome in the city’s colour, with a cross.
- **Doors and windows:** Four open arches.
- **Ornament:** Signposts at the corners.
- **Scale:** 20 by 18 m and 18 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: dome. District: signposts.
- **Modelled on:** [picture 26](#picture-26): the drawn reconstruction: four piers, arches, one dome; [picture 6](#picture-6): a milestone set upright in a ring; [picture 131](#picture-131): a building that points to every quarter.

### Μιλιάριον, single route

`milestone`

- **For:** `microsoft.network/routetables/routes`, `aws::ec2::route`, `compute.googleapis.com/route`
- **In history:** A milestone. (read, M2)
- **Why:** One road, one destination.
- **Form:** A stone with the destination cut in it.
- **Materials and colours:** Marble column on a paved strip.
- **Roof:** A gilded cap.
- **Doors and windows:** None.
- **Ornament:** Four carved lines, a wooden signpost.
- **Scale:** 24 by 6 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: column. Building: lines.
- **Modelled on:** [picture 38](#picture-38): the roads that such stones counted. No free picture of one from the Via Egnatia was found.

### Νοτιτία, DNS zone

`notitia`

- **For:** `microsoft.network/dnszones`, `microsoft.network/privatednszones`, `microsoft.network/privatednszones/virtualnetworklinks`
- **In history:** The Notitia, the list of every region, street and building of the city. (read, N1)
- **Why:** It turns a name into a place.
- **Form:** An office with a great wall list. A link to a network is a copy of the list.
- **Materials and colours:** Marble list, honey plaster hall.
- **Roof:** In the city’s roof colour, one ridge and a cap over the list.
- **Doors and windows:** Four carved panels.
- **Ornament:** In each panel eight lines: a name in porphyry and its place in gold. Two readers, a scroll on a table.
- **Scale:** 22 by 16 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** City: the pale front. District: panels. Building: lines.
- **Modelled on:** [picture 406](#picture-406): names and places in rows, cut in marble; [picture 78](#picture-78): the places themselves. The list was a book. That it stands on a wall is invented.

### Φάρος, Traffic Manager

`lighthouse`

- **For:** `microsoft.network/trafficmanagerprofiles`, `microsoft.network/trafficmanagerprofiles/azureendpoints`, `microsoft.network/trafficmanagerprofiles/externalendpoints`, `microsoft.network/trafficmanagerprofiles/nestedendpoints`
- **In history:** A lighthouse. (read, B1)
- **Why:** It tells a ship which harbour to make for. An endpoint is one harbour light.
- **Form:** A tower in stages. For the direction of traffic only.
- **Materials and colours:** Stone with brick courses, a pale upper stage.
- **Roof:** A gold lantern dome.
- **Doors and windows:** A door and slits.
- **Ornament:** Crenels round the middle stage.
- **Scale:** 18 by 20 m and 39 m high, on a plot of 24 m.
- **Animation:** The beam turns slowly. It is scenery and says nothing about queries.
- **Status:** As every building.
- **Zoom:** Empire: the light. District: stages.
- **Modelled on:** [picture 16](#picture-16): the Tower of Hercules: square stages stepping in; [picture 121](#picture-121): the three stages of the Pharos; [picture 21](#picture-21): the Maiden’s Tower alone on the water.

### Πρόθυρον, network interface

`porch`

- **For:** `microsoft.network/networkinterfaces`
- **In history:** The porch of a house on the street. (general)
- **Why:** A machine's own door to its network, with its address. It replaces the jetty, which stood far from any water.
- **Form:** A house front with a porch on two columns.
- **Materials and colours:** Marble steps and columns, honey plaster house.
- **Roof:** A small gable in the city’s colour.
- **Doors and windows:** One porphyry door.
- **Ornament:** A gilded plate over the entrance, as a house has its address.
- **Scale:** 14 by 16 m and 11 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District: columns. Building: the plate.
- **Modelled on:** [picture 416](#picture-416): columns, steps and a gable; [picture 54](#picture-54): a house front of cut stone.

### Γέφυρα, peering or connection

`bridge`

- **For:** `microsoft.network/virtualnetworks/virtualnetworkpeerings`, `microsoft.network/connections`
- **In history:** A stone bridge. (general)
- **Why:** Two places joined, each still its own.
- **Form:** A stone bridge of three arches.
- **Materials and colours:** Pale stone, water.
- **Roof:** None.
- **Doors and windows:** Three round arches.
- **Ornament:** Four gilded posts and a small shrine in the middle.
- **Scale:** 23 by 11 m and 13 m high, on a plot of 24 m.
- **Animation:** None. The inspector says that a peering does not go on to a third network.
- **Status:** As every building.
- **Zoom:** City: arches.
- **Modelled on:** [picture 77](#picture-77): the long level Sangarius bridge with its wide arches.

### Σκάλα, public address

`skala`

- **For:** `microsoft.network/publicipaddresses`, `microsoft.network/publicipprefixes`, `aws::ec2::eip`
- **In history:** The skalai, the landing stages of the Golden Horn. (read, P2)
- **Why:** A numbered place where the outside can land.
- **Form:** A stone landing stage on the sea with its own board.
- **Materials and colours:** Stone with a marble top.
- **Roof:** A small hipped roof in the city’s colour.
- **Doors and windows:** One porphyry door.
- **Ornament:** A column with a gilded board, as every landing stage had its own name; steps to the water, bollards, cargo.
- **Scale:** 17 by 23 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: along the shore. District: the column. Building: steps.
- **Modelled on:** [picture 56](#picture-56): marble steps and a gate on the sea; [picture 117](#picture-117): columns by the water. The board is invented.

### Λιμήν, internet gateway

`harbour`

- **For:** `aws::ec2::internetgateway`
- **In history:** A harbour in the sea walls. (read, P1)
- **Why:** The one opening of a network to the sea, which is the internet.
- **Form:** A quay with a store, a crane and a light: larger than a landing stage.
- **Materials and colours:** Quay stone, brick store.
- **Roof:** In the city’s roof colour on store and light.
- **Doors and windows:** Two arches.
- **Ornament:** A crane, a light tower, cargo.
- **Scale:** 22 by 22 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: along the shore. City: light tower.
- **Modelled on:** [picture 102](#picture-102): harbours cut into the sea wall; [picture 207](#picture-207): traders at anchor; [picture 16](#picture-16): a light at the harbour mouth.

### Ἐγνατία Ὁδός, dedicated circuit

`causeway`

- **For:** `microsoft.network/expressroutecircuits`
- **In history:** The Via Egnatia, the paved road from the capital to the Adriatic. (read, M3)
- **Why:** A road of your own, not over the open sea.
- **Form:** A purple road through a gilded arch.
- **Materials and colours:** White slabs, purple cloth, gold.
- **Roof:** A gilded arch.
- **Doors and windows:** One arch.
- **Ornament:** Eight columns with gold balls along a purple road.
- **Scale:** 24 by 10 m and 12 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: gold. District: arch.
- **Modelled on:** [picture 77](#picture-77): a road carried level on arches; [picture 25](#picture-25): a single column as a landmark; [picture 38](#picture-38): the straight roads of the empire.

### Φιλαδέλφειον, transit hub

`forum`

- **For:** `microsoft.network/virtualhubs`, `microsoft.network/virtualwans`
- **In history:** The Philadelphion, where the Mese parted in two. (read, M4)
- **Why:** Roads meet and part, and nobody lives there.
- **Form:** A round forum with one great column.
- **Materials and colours:** Marble paving, a porphyry column with gold bands.
- **Roof:** A ring of roofs in the city’s colour.
- **Doors and windows:** Four gaps for roads.
- **Ornament:** A gilded statue on the column.
- **Scale:** 23 by 23 m and 34 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: the column. District: colonnade.
- **Modelled on:** [picture 25](#picture-25): the Column of Constantine: porphyry drums, iron hoops; [picture 23](#picture-23): the Column of Marcian on its base; [picture 109](#picture-109): a rider on top of a column; [picture 112](#picture-112): one white column among trees.

### Σύμμαχος Πόλις, on-premises site

`ally`

- **For:** Any type that has no building of its own.
- **In history:** A city that is not ours. (invented)
- **Why:** A network that Nimbus does not hold.
- **Form:** A small walled town of its own, far off.
- **Materials and colours:** Stone walls.
- **Roof:** In the city’s roof colour on four towers and a hall.
- **Doors and windows:** One gate.
- **Ornament:** A small dome with a cross inside the walls.
- **Scale:** 24 by 24 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** Empire: a town on the hill. City: name.
- **Modelled on:** [picture 104](#picture-104): the little walled towns on the Madaba map; [picture 137](#picture-137): a town shut behind its own wall at Monemvasia.

### Πανδοχεῖον, outside service

`inn`

- **For:** A service on this machine that is no resource of Nimbus.
- **In history:** An inn on the road. (general)
- **Why:** Somebody else's host, named by a resource here.
- **Form:** A traveller’s inn outside the walls.
- **Materials and colours:** Honey plaster, a porch on columns.
- **Roof:** In the city’s roof colour, and a chimney.
- **Doors and windows:** Windows on two floors.
- **Ornament:** A lantern, a trough, a cart.
- **Scale:** 19 by 19 m and 11 m high, on a plot of 24 m.
- **Animation:** Smoke from the chimney.
- **Status:** As every building.
- **Zoom:** Empire: beyond the wall. City: the hostname.
- **Modelled on:** [picture 50](#picture-50): a caravanserai alone in dry land; [picture 157](#picture-157): one great gate in a blank wall; [picture 203](#picture-203): the camel of the Great Palace floor.

## Buildings: other

### Κτίσμα, other resource

`building`

- **For:** Any type that has no building of its own.
- **In history:** - (-)
- **Why:** It says only that something is here.
- **Form:** A plain house with no trade shown. It says only that something is here.
- **Materials and colours:** Pale stone.
- **Roof:** In the city’s roof colour, one gable.
- **Doors and windows:** One porphyry door, windows on two floors.
- **Ornament:** None on purpose: a type nobody mapped is not given a costume. Its badge says what it is.
- **Scale:** 16 by 14 m and 10 m high, on a plot of 24 m.
- **Animation:** None.
- **Status:** As every building.
- **Zoom:** District and building: badge.
- **Modelled on:** [picture 60](#picture-60): the plainest houses of Serjilla.

## The 3D world

The 3D world builds the same resources in the same forms, and adds the city they stand in. **Everything marked scenery stands for nothing**: it has no name and no badge, cannot be selected and is not counted, and the legend says so. A resource is told from it by a ring of light round its foot, its stone foot, its cloud's roof, its lit windows and its name.

`internal/ui/static/world-models.js` draws the resources, `world-scenery.js` the scenery, `world-sophia.js` the church. All of it is drawn in code from these measures. No model or picture was copied.

| What | In the code | The real one | Here | Form, and what is invented | Source |
| --- | --- | --- | --- | --- | --- |
| sophia in 3D | `sophia` | 81 by 73 m, dome 55 m high | 2.5 times that: about 140 m to the dome | The one building made larger than life against the rest, so that she is vast. At her real size she would be only twice as high as the houses. A ring of gold runs round the foot of the dome. | W1 |
| Basilike Stoa, Βασίλειος Στοά | `basilike` | "a certain very large court, very long, and broad in proportion", with a colonnaded stoa on each of its four sides, on living rock; the cistern under it is about 138 by 65 m | 138 by 66 m, true size; walls 13 m, invented | **The landmark of the Google Cloud city**, and that project to whoever clicks on it. The city's schools, library and law courts were round this court. **Known:** the open court of rock, four stoas, about how large, the cistern below. **Not known:** height, the number and order of the columns, the roofs, the doors. Those are plain and ours. | W10, [picture 14](#picture-14), [picture 425](#picture-425), [picture 209](#picture-209) |
| Granary of Justinian on Tenedos, Ὡρεῖον τῆς Τενέδου | `horreum` | "in breadth not less than ninety feet and in length two hundred and eighty feet, and rising to a very great height": about 85 by 27 m | 85 by 27 m, true size; 26 m to the ridge, invented | **The landmark of the AWS city**, and that account to whoever clicks on it. The grain ships of Alexandria unloaded there when the wind kept them from the capital. **It stood on the island of Tenedos and not in Constantinople**, and nothing is left. **Known:** length, breadth, "very great height". **Not known:** the front and the roof. The front is that of Hadrian's granary at Patara, 75 by 25 m, which still stands: eight stores side by side, a door to each, a small window above. | W11, [picture 426](#picture-426), [picture 427](#picture-427), [picture 36](#picture-36) |
| Parish church with a dome | `parish0` | not looked up | 9 by 7 m and a small apse, 11 m to its cross | **Scenery.** Four columns, a cross of low vaults, one small dome, plain brick under tiles. No church in particular. | [picture 428](#picture-428), [picture 119](#picture-119) |
| Parish church without a dome | `parish1` | Stoudios, the oldest basilica left, is far larger | 12 by 10 m, 10 m high | **Scenery.** A nave between two aisles and a round apse, after Stoudios in small. | [picture 429](#picture-429), [picture 75](#picture-75) |
| Public baths | `bathhouse` | not looked up | 18 by 12 m | **Scenery.** Low vaulted rooms, glass eyes in the domes, a boiler's chimney, a cold pool. The great Baths of Zeuxippus have no model: their form is not known. | [picture 80](#picture-80), [picture 87](#picture-87) |
| Theodosian walls | `wall`, `outer`, `tower`, `bastion`, `gate` | inner wall 12 m, its towers 15 to 20 m, outer wall 8.5 to 9 m, moat 20 m wide | 2.5 times: 29 m, 45 m, 13 m. The corner towers, 63 m with their flag, are invented | A network. The tall blind arches on the inner wall are invented, to make its height read. The gate is after the Golden Gate, whose size was not found, so its size is ours. | W2 |
| Plain house | `tenement`, `mass`, `speck` | not found | 12 to 28 m, on streets of about 5 m | **Scenery.** Four wings round a yard, shops at the street, arched windows without light, dull brown-red tiles. The number of floors and the width of the streets rest on no source: they were chosen so that a street feels narrow. From far away it is drawn as two boxes, and from high over the empire as one. |  - |
| Ring of light | - | - | 30 m across | Blue for Azure, amber for AWS, green for Google Cloud, red for what has failed, grey for what is stopped. It belongs to the resource. Invented. | - |
| Connections | - | - | 9 m or more over the roofs | Ribbons through the air, in the colours and dashes of the 2D map, with an arrow. Faint until something is chosen; then its own are bright, and each has a banner with both ends. From more than about 900 m those between two quarters are one ribbon with a seal that says how many. Invented, so that they can be seen from above. | - |
| Column of light | - | - | as high on the screen from anywhere | Over what failed (red, a cross), is being built (amber, dots) or is stopped (grey, two bars). It belongs to the resource. Invented. | - |
| Several houses on a plot | - | - | up to nine | As many as a field of the resource says there are, such as replicas or nodes; the number is on the plaque. A house is higher for a larger machine. | - |
| Order of a quarter | - | not known | rows from the sea inwards | What lets people in stands at the front (networks, gates), then what works, then what is kept or waits, and the offices at the back. It says what a resource is and not what it is connected to. Invented. | - |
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

**Light:** a low golden sun from the west, long shadows, haze that is golden towards the sun, and lamplight in every healthy resource. **At night**, a button, a moon from the same side, stars, a dark sea with the moon's road on it, walls pale towards the moon and dark behind, lamps along the avenue and in the streets, light on the street before the door of what works (little before what is being built, none before what has failed or is stopped), and a lamp in about a third of the windows of the plain houses. A resource that runs has all its windows lit. **People** are 1.7 m high, and so are the eyes of whoever stands in a street.

### Read for the measures

- **W1.** World History Encyclopedia, [Hagia Sophia](https://www.worldhistory.org/Hagia_Sophia/).
- **W2.** World History Encyclopedia, [Theodosian Walls](https://www.worldhistory.org/Theodosian_Walls/).
- **W3.** Wikipedia, [Divanyolu Street](https://en.wikipedia.org/wiki/Divanyolu_Street), the Mese's successor.
- **W4.** Wikipedia, [Column of Justinian](https://en.wikipedia.org/wiki/Column_of_Justinian). The estimates of its height contradict each other.
- **W5.** Wikipedia, [Aqueduct of Valens](https://en.wikipedia.org/wiki/Aqueduct_of_Valens).
- **W6.** World History Encyclopedia, [The Hippodrome of Constantinople](https://www.worldhistory.org/article/1158/the-hippodrome-of-constantinople/).
- **W7.** Wikipedia, [Column of Constantine](https://en.wikipedia.org/wiki/Column_of_Constantine).
- **W8.** Wikipedia, [Forum of Theodosius](https://en.wikipedia.org/wiki/Forum_of_Theodosius).
- **W10.** Procopius, *Buildings* 1.11.12-13, [Dewing's translation](https://penelope.uchicago.edu/Thayer/E/Roman/Texts/Procopius/Buildings/1C*.html); Wikipedia, [Basilica Cistern](https://en.wikipedia.org/wiki/Basilica_Cistern), for the size.
- **W11.** Procopius, *Buildings* 5.1.7-16, [the same](https://penelope.uchicago.edu/Thayer/E/Roman/Texts/Procopius/Buildings/5*.html); Wikipedia, [Patara](https://en.wikipedia.org/wiki/Patara_(Lycia)), for Hadrian's granary.
- **W9.** Wikipedia, [Cistern of Aspar](https://en.wikipedia.org/wiki/Cistern_of_Aspar) and [Cistern of Aetius](https://en.wikipedia.org/wiki/Cistern_of_Aetius).

## Items in the brief that are drawn as part of something else

- **Palace, terraces and Chrysotriklinos:** `palace`: management groups.
- **Inner cloister:** Pods and services of the system namespaces stand in the monastery only when "system namespaces" is on.
- **Guards turning denied traffic away:** A refused call is recorded, so it is a red rider that stops at the gate. No other refusal is drawn, because Nimbus routes no packets and knows of none.
- **Traffic splitting at a market:** Drawn as connections from the market to each backend its settings name. No amounts are shown, because none are known.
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
- <a id="picture-400"></a>**400.** [The restored Circus Games Mosaic depicting a chariot race in quadrigas, 2nd century AD, from Lugdunum, Musée gallo-romain de Fourvière, Lyon (9191588535).jpg](https://commons.wikimedia.org/wiki/File:The_restored_Circus_Games_Mosaic_depicting_a_chariot_race_in_quadrigas,_2nd_century_AD,_from_Lugdunum,_Mus%C3%A9e_gallo-romain_de_Fourvi%C3%A8re,_Lyon_%289191588535%29.jpg). Carole Raddato from FRANKFURT, Germany. CC BY-SA 2.0.
- <a id="picture-401"></a>**401.** [Das Denkmal des Porphyrios (AthMitt 1880 pl 16).jpg](https://commons.wikimedia.org/wiki/File:Das_Denkmal_des_Porphyrios_%28AthMitt_1880_pl_16%29.jpg). Guillaume Berggren (photographer). Public domain.
- <a id="picture-402"></a>**402.** [Shrine Caserma dei Vigili Ostia Antica 2006-09-08.jpg](https://commons.wikimedia.org/wiki/File:Shrine_Caserma_dei_Vigili_Ostia_Antica_2006-09-08.jpg). Marie-Lan Nguyen (User:Jastrow). CC BY 2.5.
- <a id="picture-403"></a>**403.** [Babel tower construction (Monreale).jpg](https://commons.wikimedia.org/wiki/File:Babel_tower_construction_%28Monreale%29.jpg). Sibeaster. Public domain.
- <a id="picture-404"></a>**404.** [Pompeii, Panificio IX.1.3 IX.1.33 (48441194567).jpg](https://commons.wikimedia.org/wiki/File:Pompeii,_Panificio_IX.1.3_IX.1.33_%2848441194567%29.jpg). Gary Todd from Xinzheng, China. Public domain.
- <a id="picture-405"></a>**405.** [Sale of bread fresco from Pompeii restored.jpg](https://commons.wikimedia.org/wiki/File:Sale_of_bread_fresco_from_Pompeii_restored.jpg). Public domain.
- <a id="picture-406"></a>**406.** [Orange, cadastre B (Orange Mus).jpg](https://commons.wikimedia.org/wiki/File:Orange,_cadastre_B_%28Orange_Mus%29.jpg). Mark Landon. CC BY 4.0.
- <a id="picture-407"></a>**407.** [Sagalassos Antonine Fountain in 2012 2715.jpg](https://commons.wikimedia.org/wiki/File:Sagalassos_Antonine_Fountain_in_2012_2715.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-408"></a>**408.** [Sagalassos Antonine Fountain in 2012 2684.jpg](https://commons.wikimedia.org/wiki/File:Sagalassos_Antonine_Fountain_in_2012_2684.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-409"></a>**409.** [Saint-Luke-Painting-the-Blessed-Virgin.jpg](https://commons.wikimedia.org/wiki/File:Saint-Luke-Painting-the-Blessed-Virgin.jpg). Michael Damaskinos. Public domain.
- <a id="picture-410"></a>**410.** [El Greco - St Luke Painting the Virgin - Google Art Project.jpg](https://commons.wikimedia.org/wiki/File:El_Greco_-_St_Luke_Painting_the_Virgin_-_Google_Art_Project.jpg). El Greco. Public domain.
- <a id="picture-411"></a>**411.** [Hagia Sophia Skeuphylakion in 2015 1458.jpg](https://commons.wikimedia.org/wiki/File:Hagia_Sophia_Skeuphylakion_in_2015_1458.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-412"></a>**412.** [Christ from the Church of the Dormition in Nicaea.jpg](https://commons.wikimedia.org/wiki/File:Christ_from_the_Church_of_the_Dormition_in_Nicaea.jpg). Public domain.
- <a id="picture-413"></a>**413.** [Seal of Michael VII Doukas (Schlumberger, 1900).png](https://commons.wikimedia.org/wiki/File:Seal_of_Michael_VII_Doukas_%28Schlumberger,_1900%29.png). Original designs: unknown Byzantine-era artists; Sketches: Gustave Schlumberger . Public domain.
- <a id="picture-414"></a>**414.** [Emperor Constantine IX.jpg](https://commons.wikimedia.org/wiki/File:Emperor_Constantine_IX.jpg). Unknown 11th-century Byzantine mosaicist; Deuterium 1. Public domain.
- <a id="picture-415"></a>**415.** [Emperor Theophilos Chronicle of John Skylitzes.jpg](https://commons.wikimedia.org/wiki/File:Emperor_Theophilos_Chronicle_of_John_Skylitzes.jpg). John Skylitzes. Public domain.
- <a id="picture-416"></a>**416.** [Croatia Pula Temple of Roma and Augustus 2014-10-11 11-30-05.jpg](https://commons.wikimedia.org/wiki/File:Croatia_Pula_Temple_of_Roma_and_Augustus_2014-10-11_11-30-05.jpg). Berthold Werner. CC BY-SA 3.0.
- <a id="picture-417"></a>**417.** [Istanbul Military Museum Chain of Golden Horn in 2006 04 1844.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_Military_Museum_Chain_of_Golden_Horn_in_2006_04_1844.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-418"></a>**418.** [Istanbul Military Museum Chain of Golden Horn in 2016 03 9265.jpg](https://commons.wikimedia.org/wiki/File:Istanbul_Military_Museum_Chain_of_Golden_Horn_in_2016_03_9265.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-419"></a>**419.** [Fountain in Pompeii 01.jpg](https://commons.wikimedia.org/wiki/File:Fountain_in_Pompeii_01.jpg). Bernard Gagnon. CC BY 4.0.
- <a id="picture-420"></a>**420.** [Public fountain in a split street Pompeii Walk.jpg](https://commons.wikimedia.org/wiki/File:Public_fountain_in_a_split_street_Pompeii_Walk.jpg). Isaac Harjo of Prowalk Tours. CC BY-SA 4.0.
- <a id="picture-421"></a>**421.** [Fondaco dei Turchi.jpg](https://commons.wikimedia.org/wiki/File:Fondaco_dei_Turchi.jpg). Didier Descouens. CC BY-SA 4.0.
- <a id="picture-422"></a>**422.** [Fondaco dei Turchi e Museo di Storia naturale Venezia.jpg](https://commons.wikimedia.org/wiki/File:Fondaco_dei_Turchi_e_Museo_di_Storia_naturale_Venezia.jpg). This Photo was taken by Wolfgang Moroder.  . CC BY-SA 3.0.
- <a id="picture-423"></a>**423.** [Aphrodisias - Tetrapylon 06.jpg](https://commons.wikimedia.org/wiki/File:Aphrodisias_-_Tetrapylon_06.jpg). Bernard Gagnon. CC BY-SA 3.0.
- <a id="picture-424"></a>**424.** [Aphrodisias - Tetrapylon 08.jpg](https://commons.wikimedia.org/wiki/File:Aphrodisias_-_Tetrapylon_08.jpg). Bernard Gagnon. CC BY-SA 3.0.
- <a id="picture-425"></a>**425.** [Cistern basilica plan.svg](https://commons.wikimedia.org/wiki/File:Cistern_basilica_plan.svg). Cistern_basilica_plan.png: Marsyas / *derivative work: Malyszkz (talk). CC BY 2.5.
- <a id="picture-426"></a>**426.** [Patara - hadrian's granary - panoramio.jpg](https://commons.wikimedia.org/wiki/File:Patara_-_hadrian%27s_granary_-_panoramio.jpg). Angela Stefanoni. CC BY 3.0.
- <a id="picture-427"></a>**427.** [Patara Hadrian's Granary 2013 4688.jpg](https://commons.wikimedia.org/wiki/File:Patara_Hadrian%27s_Granary_2013_4688.jpg). Dosseman. CC BY-SA 4.0.
- <a id="picture-428"></a>**428.** [Myrelaion church nw.jpg](https://commons.wikimedia.org/wiki/File:Myrelaion_church_nw.jpg). Oykubalci. CC BY-SA 4.0.
- <a id="picture-429"></a>**429.** [John W. Barker lecturing at the Monastery of Studios (Imrahor Mosque), Istanbul on May 24, 1993.jpg](https://commons.wikimedia.org/wiki/File:John_W._Barker_lecturing_at_the_Monastery_of_Studios_%28Imrahor_Mosque%29,_Istanbul_on_May_24,_1993.jpg). Zmigrod. CC BY-SA 4.0.
