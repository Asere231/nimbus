// The form a building takes because of what its resource says: starting gates
// that are shut, a fountain that is dry, a galley that is out. Pure.
//
// Each cloud's table has FORMS: a type, what to read, and what it means. A
// form is a number the pictures know, 0 for the ordinary one, with the words
// the inspector says it in and the field it was read from. Without that field
// a building has its ordinary form.

import { tableOf } from "./map-clouds.js";
import { noEngine } from "./map-kinds.js";

const PLAIN = { v: 0, word: "", field: "" };

export function formOf(n) {
  if (!n || !n.r) return PLAIN;
  if (n.kind === "nymphaeum") return noEngine(n) ? { v: 1, word: "a dry fountain: nothing runs behind it", field: "backing" } : PLAIN;
  // A watchtower has its fire lit when it has something to report.
  if (n.kind === "watchtower") return /fired|alarm/i.test((n.status || {}).text || "") ? { v: 1, word: "its fire lit: the alert has fired", field: (n.status || {}).field || "" } : PLAIN;
  const type = String(n.r.type || "").toLowerCase();
  for (const [pattern, read] of tableOf(n.cloud).FORMS || []) {
    if (!pattern.test(type)) continue;
    const found = read(n.r.body || {}, n.r, n.parent && n.parent.r);
    return found ? { v: found[0], word: found[1], field: found[2] } : PLAIN;
  }
  return PLAIN;
}
