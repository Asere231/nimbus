// The buildings of the map: what each one is called, in Greek and in plain
// English, and which filter it belongs to. Pure.
//
// The Greek is the costume and the English is the fact. Nothing is ever shown
// by its Greek name alone: a building always carries the resource's real name
// and its type badge as well. The words are the ones the city itself used
// where there is one -- the Kommerkion really was the customs, the Dromos the
// imperial post, the Milion the stone that every road was measured from.
//
// A building is chosen for what it DID: a function is a race, which waits, starts
// on a signal, runs and ends. docs/CONSTANTINOPLE-MAPPING.md has the reason and
// the source for each. Bryan approved it on 2026-12-25.

export const KINDS = {
  racecourse:      { greek: "Ιππόδρομος", english: "function", group: "compute" },
  gates:           { greek: "Κάγκελλα", english: "what starts a function", group: "compute" },
  victor:          { greek: "Μνημεῖον Πορφυρίου", english: "published version", group: "compute" },
  factions:        { greek: "Δῆμος", english: "function alias", group: "compute" },
  stable:          { greek: "Στάβλος", english: "function layer", group: "compute" },
  house:           { greek: "Οἰκία", english: "virtual machine", group: "compute" },
  insula:          { greek: "Συνοικία", english: "node pool or scale set", group: "compute" },
  annex:           { greek: "Προσθήκη", english: "VM extension", group: "compute" },
  firewatch:       { greek: "Κολληγιᾶτοι", english: "availability or placement group", group: "compute" },
  workshop:        { greek: "Ἐργαστήριον", english: "web app or static site", group: "compute" },
  embolos:         { greek: "Ἔμβολος", english: "App Service plan", group: "compute" },
  automaton:       { greek: "Μαγναύρα", english: "logic app", group: "compute" },
  basin:           { greek: "Λιμήν τοῦ Νεωρίου", english: "Container Apps environment", group: "compute" },
  shipyard:        { greek: "Νεώριον", english: "container app or service", group: "compute" },
  dromon:          { greek: "Δρόμων", english: "container job", group: "compute" },
  voyage:          { greek: "Πλοῦς", english: "one execution of a job", group: "compute" },
  hull:            { greek: "Σκαρίον", english: "revision", group: "compute" },
  lodge:           { greek: "Μηχανικοί", english: "template deployment", group: "compute" },
  monastery:       { greek: "Μονή", english: "cluster", group: "compute" },
  dormitory:       { greek: "Κοιτών", english: "node", group: "compute" },
  refectory:       { greek: "Τράπεζα", english: "deployment of pods", group: "compute" },
  choir:           { greek: "Χορός", english: "replica set", group: "compute" },
  cell:            { greek: "Κελλίον", english: "pod", group: "compute" },
  metochion:       { greek: "Μετόχιον", english: "Fargate profile", group: "compute" },
  diakonia:        { greek: "Διακονία", english: "cluster add-on", group: "compute" },
  granary:         { greek: "Ὡρεῖον", english: "object storage", group: "data" },
  bay:             { greek: "Θόλος", english: "blob container", group: "data" },
  clerk:           { greek: "Λογιστήριον", english: "settings of a storage service", group: "data" },
  register:        { greek: "Κῶδιξ", english: "database or table", group: "data" },
  genikon:         { greek: "Γενικόν", english: "database server", group: "data" },
  chartophylakion: { greek: "Χαρτοφυλάκιον", english: "document database", group: "data" },
  nymphaeum:       { greek: "Νυμφαῖον", english: "cache", group: "data" },
  cistern:         { greek: "Κινστέρνα", english: "file share", group: "data" },
  pithos:          { greek: "Πιθεών", english: "disk or snapshot", group: "data" },
  iconshop:        { greek: "Εἰκονογραφεῖον", english: "machine image or gallery", group: "data" },
  horologion:      { greek: "Ὡρολόγιον", english: "subscription snapshot", group: "data" },
  kiln:            { greek: "Κεραμεῖον", english: "container registry", group: "data" },
  library:         { greek: "Βιβλιοθήκη", english: "logs and traces", group: "watch" },
  notary:          { greek: "Νοτάριος", english: "diagnostic setting", group: "watch" },
  watchtower:      { greek: "Σκοπιά", english: "alert or network watcher", group: "watch" },
  vigla:           { greek: "Βίγλα", english: "action group", group: "watch" },
  annona:          { greek: "Ἀννώνα", english: "autoscale setting", group: "watch" },
  hospital:        { greek: "Ξενών", english: "backup or recovery", group: "watch" },
  treasury:        { greek: "Σκευοφυλάκιον", english: "key vault or key ring", group: "identity" },
  boulloterion:    { greek: "Βουλλωτήριον", english: "encryption key", group: "identity" },
  seal:            { greek: "Σφραγίς", english: "key pair or certificate", group: "identity" },
  mint:            { greek: "Χαραγή", english: "role or service identity", group: "identity" },
  vestiarion:      { greek: "Βεστιάριον", english: "instance profile", group: "identity" },
  kletorologion:   { greek: "Κλητορολόγιον", english: "user", group: "identity" },
  barbaroi:        { greek: "Σκρίνιον τῶν βαρβάρων", english: "outside identity provider", group: "identity" },
  chrysobull:      { greek: "Χρυσόβουλλον", english: "grant", group: "identity" },
  eparch:          { greek: "Ἔπαρχος", english: "policy or rule", group: "identity" },
  chain:           { greek: "Ἅλυσις", english: "management lock", group: "identity" },
  palace:          { greek: "Παλάτιον", english: "management group", group: "identity" },
  logothesion:     { greek: "Λογοθέσιον τοῦ δρόμου", english: "messaging namespace or event domain", group: "messaging" },
  dromos:          { greek: "Δρόμος", english: "topic", group: "messaging" },
  station:         { greek: "Ἀλλαγή", english: "subscription or client", group: "messaging" },
  steps:           { greek: "Βαθμοί", english: "queue", group: "messaging" },
  aqueduct:        { greek: "Ἀγωγός", english: "event stream", group: "messaging" },
  outlet:          { greek: "Κρουνός", english: "consumer group", group: "messaging" },
  signalfire:      { greek: "Φρυκτός", english: "relay", group: "messaging" },
  latins:          { greek: "Ἔμβολος τῶν Βενετῶν", english: "partner namespace or registration", group: "messaging" },
  porter:          { greek: "Πυλωρός", english: "Kubernetes service", group: "network" },
  guard:           { greek: "Φρουρά", english: "security group or rule", group: "network" },
  fortress:        { greek: "Φρούριον", english: "firewall", group: "network" },
  chalke:          { greek: "Χαλκῆ", english: "bastion", group: "network" },
  gatehouse:       { greek: "Πύλη", english: "VPN or network gateway", group: "network" },
  passage:         { greek: "Διαβατικά", english: "private endpoint or private link", group: "network" },
  customs:         { greek: "Κομμέρκιον", english: "NAT gateway", group: "network" },
  market:          { greek: "Ἀγορά", english: "load balancer", group: "network" },
  tetrapylon:      { greek: "Τετράπυλον", english: "application gateway", group: "network" },
  petitions:       { greek: "Ἐπὶ τῶν δεήσεων", english: "API Management", group: "network" },
  milion:          { greek: "Μίλιον", english: "route table or router", group: "network" },
  milestone:       { greek: "Μιλιάριον", english: "single route", group: "network" },
  notitia:         { greek: "Νοτιτία", english: "DNS zone", group: "network" },
  lighthouse:      { greek: "Φάρος", english: "Traffic Manager", group: "network" },
  porch:           { greek: "Πρόθυρον", english: "network interface", group: "network" },
  bridge:          { greek: "Γέφυρα", english: "peering or connection", group: "network" },
  skala:           { greek: "Σκάλα", english: "public address", group: "network" },
  harbour:         { greek: "Λιμήν", english: "internet gateway", group: "network" },
  causeway:        { greek: "Ἐγνατία Ὁδός", english: "dedicated circuit", group: "network" },
  forum:           { greek: "Φιλαδέλφειον", english: "transit hub", group: "network" },
  ally:            { greek: "Σύμμαχος Πόλις", english: "on-premises site", group: "network" },
  inn:             { greek: "Πανδοχεῖον", english: "outside service", group: "network" },
  building:        { greek: "Κτίσμα", english: "other resource", group: "other" },
};

// What the pieces of land are called.
export const PLACES = {
  empire:   { greek: "Βασιλεία", english: "empire" },
  city:     { greek: "Πόλις", english: "city" },
  network:  { greek: "Τείχη", english: "network walls" },
  district: { greek: "Ῥεγεών", english: "subnet district" },
  ward:     { greek: "Γειτονία", english: "quarter, no subnet" },
  sea:      { greek: "Θάλασσα", english: "the internet" },
};

export const GROUPS = {
  compute: "Compute", data: "Data", network: "Network", messaging: "Messaging",
  identity: "Identity", watch: "Monitoring", other: "Other",
};

// Where a kind stands when it is not inside a subnet. A harbour is on the
// shore; an allied city, a hub and a circuit are beyond the land gate.
export const ZONES = {
  harbour: "shore", skala: "shore", ally: "beyond", causeway: "beyond", forum: "beyond", inn: "beyond",
};

export const greekOf = (kind) => (KINDS[kind] || KINDS.building).greek;
export const englishOf = (kind) => (KINDS[kind] || KINDS.building).english;
// An office with nobody in it, or a dry fountain: the resource is kept on record
// and no database or cache is running behind it.
export const noEngine = (n) => /^(genikon|register|chartophylakion|nymphaeum)$/.test(n.kind) && Boolean(n.r) && !n.r.ghost && n.r.backing === "state";
export const groupOf = (kind) => (KINDS[kind] || KINDS.building).group;

// How a connection is drawn, by its words. Colour never says it alone: each
// has its own dashes too, and its words are written beside it.
const EDGE_STYLES = [
  [/^(VPN)$/, { color: "#6b3d1e", dash: [14, 5], wide: 4 }],
  [/^(dedicated circuit)$/, { color: "#d9a521", dash: [], wide: 6 }],
  [/^(peering|joins)$/, { color: "#8a7750", dash: [], wide: 5 }],
  [/guarded|filters/, { color: "#a83222", dash: [2, 5], wide: 2.4 }],
  [/network|public address|private link|opens|joins/, { color: "#1f5c99", dash: [], wide: 2.2 }],
  [/route|traffic/, { color: "#1f5c99", dash: [10, 5], wide: 2.2 }],
  [/identity|policy|may act|granted|grants|key pair/, { color: "#7a2473", dash: [3, 4], wide: 2.2 }],
  [/deliver|events|reads|calls|subscribes|dead letters/, { color: "#2f7d5b", dash: [9, 4], wide: 2.4 }],
  [/logs/, { color: "#5c6b38", dash: [5, 3], wide: 2.2 }],
  [/part of|owned by/, { color: "#6d5b4a", dash: [1, 4], wide: 2 }],
];
export function edgeStyle(kind) {
  for (const [pattern, style] of EDGE_STYLES) if (pattern.test(kind)) return style;
  return { color: "#4b1248", dash: [], wide: 2 };
}

// The mark that says a state without its colour.
export const STATE_MARKS = {
  creating: "building", failed: "failed", stopped: "stopped", deleting: "deleting", planned: "planned",
};
export const STATE_COLORS = {
  ok: "#2f7d5b", creating: "#b57a12", failed: "#b3261e", stopped: "#5b5360", deleting: "#8a3b12", planned: "#2f6db5", other: "#6d5b4a", none: "#8d7f6b",
};

// underName is what a card says under the name of a building.
export const underName = (n) => greekOf(n.kind) + (noEngine(n) ? ", no engine" : "");
