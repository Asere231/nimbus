package azure

import (
	"strings"
	"testing"
)

// Microsoft's own query for a container app's console must work verbatim.
//
// learn.microsoft.com/en-us/azure/container-apps/log-monitoring (read
// 2026-12-11, fetched raw) says "You can view console logs by querying the
// `ContainerAppConsoleLogs_CL` table", and every example query on the page
// starts with that name. Nimbus named the table `ContainerAppConsoleLogs`,
// so the documented query was refused with `"Log_s" is not a column this
// emulator knows (known: TimeGenerated)` -- the unknown table is empty, and
// the refusal named a column rather than the table. Measured live with az
// 2.90.0 on 2026-12-11 against an app whose logs had really arrived.
//
// The documented name is the table; the old one stays as an alias, so a query
// written against Nimbus before keeps working, and so do rows persisted
// under the old name before the rename.
func TestMicrosoftsContainerAppQueryWorksVerbatim(t *testing.T) {
	rows := []logLine{
		{Time: "2026-11-18T00:00:01Z", Table: tableContainerAppConsole,
			App: "album-api", Stream: "stdout", Message: "listening"},
		// A row written before the rename, as a --persist workspace holds.
		{Time: "2026-11-18T00:00:02Z", Table: "ContainerAppConsoleLogs",
			App: "album-api", Stream: "stdout", Message: "older line"},
	}

	if tableContainerAppConsole != "ContainerAppConsoleLogs_CL" {
		t.Errorf("the console table is %q; Microsoft's page names ContainerAppConsoleLogs_CL",
			tableContainerAppConsole)
	}

	// The page's own query, with the one column (LogLevel_s) Nimbus has no
	// value for left out.
	documented := `ContainerAppConsoleLogs_CL | where ContainerAppName_s == 'album-api' | ` +
		`project TimeGenerated, ContainerAppName_s, Log_s | take 100`
	for _, q := range []string{documented, strings.Replace(documented,
		"ContainerAppConsoleLogs_CL", "ContainerAppConsoleLogs", 1)} {
		table, err := runKQL(q, rows)
		if err != nil {
			t.Errorf("%s: %v", q, err)
			continue
		}
		if len(table.Rows) != 2 {
			t.Errorf("%s: got %d rows, want both (the new name and the alias are one table): %v",
				q, len(table.Rows), table.Rows)
		}
	}
}
