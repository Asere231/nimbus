// The buildings of the map: what each one is called, in Greek and in plain
// English, and which filter it belongs to. Pure.
//
// The Greek is the costume and the English is the fact. Nothing is ever shown
// by its Greek name alone: a building always carries the resource's real name
// and its type badge as well. The words are the ones the city itself used
// where there is one -- the Kommerkion really was the customs, the Dromos the
// imperial post, the Milion the stone that every road was measured from.

export const KINDS = {
  monastery:    { greek: "Μονή", english: "cluster", group: "compute" },
  refectory:    { greek: "Τράπεζα", english: "deployment of pods", group: "compute" },
  dormitory:    { greek: "Κοιτών", english: "node", group: "compute" },
  insula:       { greek: "Συνοικία", english: "node pool or scale set", group: "compute" },
  cell:         { greek: "Κελλίον", english: "pod, version or part", group: "compute" },
  house:        { greek: "Οικία", english: "virtual machine", group: "compute" },
  hippodrome:   { greek: "Ιππόδρομος", english: "placement or availability group", group: "compute" },
  workshop:     { greek: "Εργαστήριον", english: "web app or workflow", group: "compute" },
  scriptorium:  { greek: "Γραφείον", english: "function", group: "compute" },
  shipyard:     { greek: "Νεώριον", english: "container app or job", group: "compute" },
  granary:      { greek: "Ωρείον", english: "object storage", group: "data" },
  pithos:       { greek: "Πιθεών", english: "disk, image or snapshot", group: "data" },
  church:       { greek: "Ναός", english: "database or table", group: "data" },
  baths:        { greek: "Λουτρόν", english: "cache", group: "data" },
  cistern:      { greek: "Κινστέρνα", english: "file share", group: "data" },
  kiln:         { greek: "Κεραμείον", english: "image registry", group: "data" },
  library:      { greek: "Βιβλιοθήκη", english: "logs and traces", group: "watch" },
  watchtower:   { greek: "Σκοπιά", english: "alert, action or scaling rule", group: "watch" },
  hospital:     { greek: "Ξενών", english: "backup or recovery", group: "watch" },
  treasury:     { greek: "Θησαυροφυλάκιον", english: "keys and secrets", group: "identity" },
  mint:         { greek: "Χαραγή", english: "identity", group: "identity" },
  seal:         { greek: "Σφραγίς", english: "key pair, certificate or shared key", group: "identity" },
  chrysobull:   { greek: "Χρυσόβουλλον", english: "policy or grant", group: "identity" },
  palace:       { greek: "Παλάτιον", english: "management", group: "identity" },
  dromos:       { greek: "Δρόμος", english: "topic or event service", group: "messaging" },
  xenodocheion: { greek: "Ξενοδοχείον", english: "queue", group: "messaging" },
  dovecote:     { greek: "Περιστερεών", english: "subscription or client", group: "messaging" },
  aqueduct:     { greek: "Αγωγός", english: "event stream", group: "messaging" },
  guard:        { greek: "Φρουρά", english: "security group or rule", group: "network" },
  fortress:     { greek: "Φρούριον", english: "firewall or lock", group: "network" },
  gatehouse:    { greek: "Πύλη", english: "VPN or network gateway", group: "network" },
  postern:      { greek: "Παραπόρτιον", english: "private endpoint", group: "network" },
  customs:      { greek: "Κομμέρκιον", english: "NAT gateway", group: "network" },
  market:       { greek: "Αγορά", english: "load balancer or service", group: "network" },
  milion:       { greek: "Μίλιον", english: "routes", group: "network" },
  lighthouse:   { greek: "Φάρος", english: "DNS or traffic manager", group: "network" },
  jetty:        { greek: "Αποβάθρα", english: "network interface", group: "network" },
  bridge:       { greek: "Γέφυρα", english: "peering or connection", group: "network" },
  harbour:      { greek: "Λιμήν", english: "public address or internet gateway", group: "network" },
  causeway:     { greek: "Βασιλική Οδός", english: "dedicated circuit", group: "network" },
  forum:        { greek: "Φόρος", english: "transit hub", group: "network" },
  ally:         { greek: "Σύμμαχος Πόλις", english: "on-premises site", group: "network" },
  inn:          { greek: "Πανδοχείον", english: "outside service", group: "network" },
  building:     { greek: "Κτίσμα", english: "other resource", group: "other" },
};

// What the pieces of land are called.
export const PLACES = {
  empire:   { greek: "Βασιλεία", english: "empire" },
  city:     { greek: "Πόλις", english: "city" },
  network:  { greek: "Τείχη", english: "network walls" },
  district: { greek: "Ρεγεών", english: "subnet district" },
  ward:     { greek: "Κοινά", english: "commons, no subnet" },
  sea:      { greek: "Θάλασσα", english: "the internet" },
};

export const GROUPS = {
  compute: "Compute", data: "Data", network: "Network", messaging: "Messaging",
  identity: "Identity", watch: "Monitoring", other: "Other",
};

// Where a kind stands when it is not inside a subnet. A harbour is on the
// shore; an allied city, a hub and a circuit are beyond the land gate.
export const ZONES = {
  harbour: "shore", ally: "beyond", causeway: "beyond", forum: "beyond", inn: "beyond",
};

export const greekOf = (kind) => (KINDS[kind] || KINDS.building).greek;
export const englishOf = (kind) => (KINDS[kind] || KINDS.building).english;
// A church or a bath house with nobody in it: the resource is kept on record
// and no database or cache is running behind it.
export const noEngine = (n) => (n.kind === "church" || n.kind === "baths") && Boolean(n.r) && !n.r.ghost && n.r.backing === "state";
export const groupOf = (kind) => (KINDS[kind] || KINDS.building).group;

// How a connection is drawn, by its words. Colour never says it alone: each
// has its own dashes too, and its words are written beside it.
const EDGE_STYLES = [
  [/^(VPN)$/, { color: "#6b3d1e", dash: [14, 5], wide: 4 }],
  [/^(dedicated circuit)$/, { color: "#d9a521", dash: [], wide: 6 }],
  [/^(peering|joins)$/, { color: "#8a7750", dash: [], wide: 5 }],
  [/guarded/, { color: "#a83222", dash: [2, 5], wide: 2.4 }],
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
