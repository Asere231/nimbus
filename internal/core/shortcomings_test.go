package core

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// docs/SHORTCOMINGS.md is the one page that says what is wrong with
// Nimbus, and it states counts.
//
// It deliberately does not RESTATE docs/ROADMAP.md's Known limits or
// docs/LIMITATIONS.md's structural ones -- a third copy of either would
// drift, which is the failure this repository keeps finding -- so what it
// carries of its own is a total, a per-category count, and for each Known
// limit the condition that would reopen it. The totals are the part a
// reader trusts without checking, so they are checked here against the
// sections they describe, exactly as the roadmap head's own counts are.
//
// Two things this cannot check, said plainly rather than implied: whether
// a reopening condition is a FAITHFUL reading of its entry's stated
// reason, and whether the deferred-item count is the right way to count a
// listed group. Both are judgement, and the page says which rule it used.
func TestTheShortcomingsPageCountsWhatTheRoadmapHolds(t *testing.T) {
	root := repoRoot(t)
	page := readDoc(t, filepath.Join(root, "docs", "SHORTCOMINGS.md"))
	roadmap := readDoc(t, filepath.Join(root, "docs", "ROADMAP.md"))

	// The Known limits count is the one number both files state, so it is
	// the one that can be compared rather than merely parsed.
	limits := countRoadmapBullets(t, roadmap, "Known limits")
	claim := regexp.MustCompile(`\*\*(\d+) Known limits\*\*`).FindStringSubmatch(page)
	if claim == nil {
		t.Fatal("docs/SHORTCOMINGS.md no longer states the Known limits count where this test looks")
	}
	if claim[1] != strconv.Itoa(limits) {
		t.Errorf("the shortcomings page says %s Known limits; docs/ROADMAP.md holds %d",
			claim[1], limits)
	}

	// Every Known limit must appear on the page with a reopening
	// condition, because that is the only content here the roadmap does
	// not already carry: grepped on 2026-12-16, not one of the 45 states
	// one. A page listing 44 of 45 is worse than one listing none, since
	// the missing one reads as "nothing would reopen it".
	//
	// Counted over the page with its whitespace collapsed, because the
	// marker legitimately falls across a line break when the prose wraps
	// -- the first version of this test counted the raw text and reported
	// 38 of 45 for seven rows that were present and merely wrapped. A
	// guard that breaks on reflow teaches people to fight the formatter.
	rows := strings.Count(strings.Join(strings.Fields(page), " "), "| reopens:")
	if rows != limits {
		t.Errorf("the page carries %d reopening conditions for %d Known limits", rows, limits)
	}

	// The three categories Bryan settled on 2026-12-09. A page that lost
	// one would still read as complete, which is why they are named.
	for _, want := range []string{
		"## 1. Deferred work",
		"## 2. Known limits",
		"## 3. Reported and not fixed",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("docs/SHORTCOMINGS.md has no %q section", want)
		}
	}

	// It must point at the two files it indexes rather than replacing
	// them. Without this a later edit could quietly turn it into the
	// third copy it exists not to be.
	//
	// This is the weakest assertion here and the comment says so: it
	// asks only that the name appear, so removing ONE of several links
	// does not bite -- measured, an injection that took the comparison
	// table's link reported no teeth, correctly, because the page still
	// pointed at the file three other times. Removing every mention does
	// bite. The claim is "points at it", not "points at it from a
	// particular place", and a stronger claim would pin a layout nobody
	// promised.
	for _, want := range []string{"ROADMAP.md", "LIMITATIONS.md"} {
		if !strings.Contains(page, want) {
			t.Errorf("docs/SHORTCOMINGS.md does not point at %s", want)
		}
	}
}

// The page opens with a total and a breakdown, and NOTHING checked them:
// the first version of this guard compared only the Known-limits claim, so a
// stale total or a stale category-3 count would have sat there unnoticed --
// which is the exact drift this page exists to record about other files. The
// deferred-work count is checked by TestTheDeferredWorkTableAddsUp.
//
// The category-3 count is checked against the numbered entries under its own
// heading, so closing a finding without renumbering, or renumbering without
// changing the opening sentence, fails.
func TestTheShortcomingsPageAddsUp(t *testing.T) {
	page := readDoc(t, filepath.Join(repoRoot(t), "docs", "SHORTCOMINGS.md"))

	total := claimedNumber(t, page, `\*\*(\d+) things are wrong with Nimbus`)
	deferred := claimedNumber(t, page, `(\d+) pieces of\s+deferred work`)
	limits := claimedNumber(t, page, `\*\*(\d+) Known limits\*\*`)
	findings := claimedNumber(t, page, `(\d+) findings reported and not fixed`)

	if got := deferred + limits + findings; got != total {
		t.Errorf("the page claims %d things in total and its breakdown adds to %d (%d + %d + %d)",
			total, got, deferred, limits, findings)
	}

	// The numbered entries of category 3, counted between its heading and
	// the next one.
	section := page[strings.Index(page, "\n## 3."):]
	if next := strings.Index(section[1:], "\n## "); next >= 0 {
		section = section[:next+1]
	}
	n := 0
	for _, line := range strings.Split(section, "\n") {
		if regexp.MustCompile(`^\d+\. \*\*`).MatchString(line) {
			n++
		}
	}
	if n != findings {
		t.Errorf("the page claims %d findings reported and not fixed and lists %d under its own heading",
			findings, n)
	}
}

// claimedNumber reads one number the page states about itself.
func claimedNumber(t *testing.T, page, pattern string) int {
	t.Helper()
	// Over collapsed whitespace, so a claim that has wrapped across a line
	// still matches: a guard that breaks on reflow teaches people to fight
	// the formatter.
	flat := strings.Join(strings.Fields(page), " ")
	m := regexp.MustCompile(strings.Join(strings.Fields(pattern), " ")).FindStringSubmatch(flat)
	if m == nil {
		t.Fatalf("docs/SHORTCOMINGS.md no longer states %q", pattern)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%q is not a number: %v", m[1], err)
	}
	return n
}

// countRoadmapBullets counts the top-level bullets of one "Later"
// subsection, by the same rule TestTheRoadmapHeadCountsWhatLaterHolds
// uses -- so the two tests cannot disagree about what an entry is.
func countRoadmapBullets(t *testing.T, doc, want string) int {
	t.Helper()
	later := strings.Index(doc, "\n## Later\n")
	if later < 0 {
		t.Fatal(`docs/ROADMAP.md has no "## Later" section`)
	}
	n, section := 0, ""
	for _, line := range strings.Split(doc[later:], "\n") {
		switch {
		case strings.HasPrefix(line, "### Shipped"):
			section = "Shipped"
		case strings.HasPrefix(line, "### Known limits"):
			section = "Known limits"
		case strings.HasPrefix(line, "### Intake"):
			section = "Intake"
		case strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "### "):
			section = ""
		case strings.HasPrefix(line, "- ") && section == want:
			n++
		}
	}
	return n
}

// The deferred count was the one number on the page nothing checked,
// because it counts a listed GROUP as one item by judgement. The judgement
// is written down per area now, in the table's items column, so the sum and
// the number of areas can be checked even though the grouping cannot.
//
// Each area must also have a sub-bullet of its own under ROADMAP's Intake:
// this page is an index, and a row pointing at nothing is a third copy.
func TestTheDeferredWorkTableAddsUp(t *testing.T) {
	root := repoRoot(t)
	page := readDoc(t, filepath.Join(root, "docs", "SHORTCOMINGS.md"))
	roadmap := readDoc(t, filepath.Join(root, "docs", "ROADMAP.md"))
	_, intake, ok := strings.Cut(roadmap, "\n### Intake\n")
	if !ok {
		t.Fatal(`docs/ROADMAP.md has no "### Intake" section`)
	}
	intake, _, _ = strings.Cut(intake, "\n## ")

	_, section, _ := strings.Cut(page, "\n## 1. Deferred work\n")
	section, _, _ = strings.Cut(section, "\n## ")
	row := regexp.MustCompile(`(?m)^\| \*\*([^*]+)\*\* \| (\d+) \| .+ \|$`)
	areas, items := 0, 0
	for _, m := range row.FindAllStringSubmatch(section, -1) {
		n, _ := strconv.Atoi(m[2])
		if n == 0 {
			t.Errorf("%s defers nothing and is still listed as deferred work", m[1])
		}
		areas++
		items += n
		if !strings.Contains(intake, "\n  - **"+m[1]+"**:") {
			t.Errorf("%s is in the deferred table and has no sub-bullet under ROADMAP's Intake", m[1])
		}
	}
	// A row the pattern cannot read would otherwise drop out of both sums.
	if got := strings.Count(section, "\n| **"); got != areas {
		t.Errorf("the deferred table has %d rows and %d carry an items number", got, areas)
	}
	if want := claimedNumber(t, page, `(\d+) pieces of\s+deferred work`); items != want {
		t.Errorf("the page claims %d pieces of deferred work; its table adds to %d", want, items)
	}
	if want := claimedNumber(t, page, `\*\*(\d+) areas still defer work`); areas != want {
		t.Errorf("the page claims %d areas still defer work; its table lists %d", want, areas)
	}
}
