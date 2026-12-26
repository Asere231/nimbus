// Takes a view out of a COPY of the repository, and says what it took:
//
//   node test/views/remove.mjs <new folder> world|flat|both
//
// It is docs/VIEWS.md carried out, so that the list there is known to be whole.
// The copy can then be tested, built and started like any other checkout.
// `both` takes out what the two shared as well, and leaves Classic.

import { execFileSync } from "node:child_process";
import { cpSync, existsSync, mkdirSync, readFileSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

const [to, what] = process.argv.slice(2);
if (!to || !["world", "flat", "both"].includes(what)) { console.error("usage: node test/views/remove.mjs <new folder> world|flat|both"); process.exit(2); }
if (existsSync(to)) { console.error(to + " is there already"); process.exit(2); }

for (const f of execFileSync("git", ["ls-files", "-co", "--exclude-standard"], { encoding: "utf8" }).split("\n").filter((x) => x && existsSync(x))) {
  mkdirSync(dirname(join(to, f)), { recursive: true });
  cpSync(f, join(to, f));
}

const page = join(to, "internal/ui/static"), tests = join(to, "test/ui"), gone = [];
const drop = (dir, is) => { for (const f of readdirSync(dir)) if (is(f)) { rmSync(join(dir, f)); gone.push(join(dir, f).slice(to.length + 1).replace(/\\/g, "/")); } };
const change = (f, by) => { const p = join(page, f), was = readFileSync(p, "utf8"), now = by(was); if (was === now) throw new Error(f + ": nothing to change"); writeFileSync(p, now); };
const LIBRARY = { world: /^three\./, flat: /^pixi\./ };

for (const v of what === "both" ? ["world", "flat"] : [what]) {
  const own = new RegExp(`^(view-)?${v}[-.]`);
  drop(page, (f) => own.test(f));
  drop(tests, (f) => own.test(f));
  drop(join(page, "vendor"), (f) => LIBRARY[v].test(f));
  change("views.js", (s) => s.replace(new RegExp(`^import .*"\\./view-${v}\\.js".*\\r?\\n`, "m"), ""));
}
if (what === "both") {
  drop(page, (f) => /^(map|art)-/.test(f) || f === "map.css");
  drop(tests, (f) => /^(map|art)-/.test(f));
  for (const d of ["test/map-live", "internal/ui/static/vendor"]) { rmSync(join(to, d), { recursive: true }); gone.push(d + "/"); }
  // The marks on the page that only the views use, whole elements each.
  change("index.html", (s) => {
    s = s.replace(/^.*href="map\.css".*\r?\n/m, "");
    for (;;) {
      const m = /[ \t]*<(\w+)\b[^>]*class="[^"]*\b(?:map|full)-only\b[^"]*"[^>]*>/.exec(s);
      if (!m) return s;
      const tag = new RegExp(`<(/?)${m[1]}\\b[^>]*>`, "g"); tag.lastIndex = m.index;
      let deep = 0, t; do { t = tag.exec(s); deep += t[1] ? -1 : 1; } while (deep);
      s = s.slice(0, m.index) + s.slice(tag.lastIndex).replace(/^[ \t]*\r?\n/, "");
    }
  });
}
console.log(gone.join("\n"));
