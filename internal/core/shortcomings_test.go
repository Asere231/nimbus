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
