// Names cut to the room there is. Pure, and for every view.

// middle shortens a name in its middle, because the end is usually what tells
// two names apart: web-prod-eu-01 and web-prod-eu-02.
export function middle(text, max, measure) {
  const s = String(text);
  if (measure(s, "name") <= max) return s;
  let lo = 1, hi = s.length;
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2);
    if (measure(cut(s, mid), "name") <= max) lo = mid; else hi = mid - 1;
  }
  return cut(s, lo);
}
const cut = (s, n) => {
  if (n >= s.length) return s;
  const tail = Math.floor(n * 0.45);
  return s.slice(0, n - tail) + "…" + (tail ? s.slice(-tail) : "");
};
