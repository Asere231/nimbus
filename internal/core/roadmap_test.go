package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The head of docs/ROADMAP.md states how many entries "Later" holds in
// each of its three subsections, and those numbers are the subsections'.
//
// Milestone 28 split "Later" into Shipped, Known limits and Intake so a
// reader could tell what "finished" means without reading a thousand
// lines, and put the counts at the top. A count in prose is exactly what
// this repository keeps finding stale -- the README's spec-type count and
// a routed-action count both drifted -- so the count is checked against
// the top-level bullets it describes. Moving an entry between subsections
// without updating the head fails here, naming the subsection.
func TestTheRoadmapHeadCountsWhatLaterHolds(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "docs", "ROADMAP.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)

	later := strings.Index(doc, "\n## Later\n")
	if later < 0 {
		t.Fatal(`docs/ROADMAP.md has no "## Later" section`)
	}
	counts := map[string]int{}
	section := ""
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
		case strings.HasPrefix(line, "- ") && section != "":
			counts[section]++
		}
	}

	head := doc[:later]
	for _, tc := range []struct {
		section string
		claim   *regexp.Regexp
	}{
		{"Shipped", regexp.MustCompile(`\*\*(\d+) entries under Shipped\*\*`)},
		{"Known limits", regexp.MustCompile(`\*\*(\d+) Known limits\*\*`)},
		{"Intake", regexp.MustCompile(`\*\*(\d+) under Intake\*\*`)},
	} {
		m := tc.claim.FindStringSubmatch(head)
		if m == nil {
			t.Errorf("the roadmap head no longer states the %s count where this test looks", tc.section)
			continue
		}
		if m[1] != strconv.Itoa(counts[tc.section]) {
			t.Errorf("the roadmap head says %s entries under %s; the subsection holds %d",
				m[1], tc.section, counts[tc.section])
		}
	}
}
