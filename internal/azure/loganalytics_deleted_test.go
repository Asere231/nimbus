package azure

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

const lawPath = "/subscriptions/" + DefaultSubscriptionID + "/resourceGroups/rg/providers/Microsoft.OperationalInsights/workspaces/law"
const lawDeleted = "/subscriptions/" + DefaultSubscriptionID + "/providers/Microsoft.OperationalInsights/deletedWorkspaces?api-version=2025-07-01"

func lawServer(t *testing.T, store *core.Store, dir string) *Server {
	t.Helper()
	if store == nil {
		store, _ = core.NewStore(core.NewBus(10), "")
	}
	s := New(Config{PublicURL: "https://localhost:4701", DataDir: dir}, store, core.NewBus(10))
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	return s
}

func putLaw(t *testing.T, s *Server, body map[string]any) (id string, got map[string]any) {
	t.Helper()
	doPath(t, s, "PUT", rgPath("rg")+"?api-version=2024-01-01", map[string]any{"location": "eastus"})
	code, got := doPath(t, s, "PUT", lawPath+"?api-version=2025-07-01", body)
	if code >= 300 {
		t.Fatalf("PUT the workspace = %d %v", code, got)
	}
	return str(objAt(got, "properties")["customerId"]), got
}

func messages(s *Server, id string) string {
	var out []string
	for _, l := range s.logs.all(id) {
		out = append(out, l.Message)
	}
	return strings.Join(out, ",")
}

// Microsoft's delete-workspace page, read 2026-12-26: a delete is soft, and
// creating the workspace again brings back its configuration and its data;
// force=true deletes "without the recovery option". Nimbus kept the rows for
// ever and called none of it a recovery.
func TestAWorkspaceDeletedForGoodComesBackEmpty(t *testing.T) {
	dir := t.TempDir()
	s := lawServer(t, nil, dir)
	id, _ := putLaw(t, s, map[string]any{"location": "eastus"})
	s.logs.append(id, logLine{Message: "old"})
	if rec := request(t, s, "DELETE", lawPath+"?api-version=2025-07-01&force=true", nil); rec.Code != 202 {
		t.Fatalf("DELETE = %d", rec.Code)
	}
	if _, list := doPath(t, s, "GET", lawDeleted, nil); len(list["value"].([]any)) != 0 {
		t.Errorf("it can still be recovered: %v", list)
	}
	// What still runs may log to it for a moment more.
	s.logs.append(id, logLine{Message: "late"})
	again, _ := putLaw(t, s, map[string]any{"location": "eastus"})
	if again != id || messages(s, id) != "" {
		t.Errorf("the new workspace holds %q", messages(s, id))
	}
	files, _ := os.ReadDir(dir + "/loganalytics")
	for _, f := range files {
		if strings.HasSuffix(f.Name(), workspaceFileSuffix) {
			t.Errorf("its rows are still on disk: %s", f.Name())
		}
	}
}

func TestAWorkspaceIsRecoveredByCreatingItAgain(t *testing.T) {
	store, _ := core.NewStore(core.NewBus(10), "")
	dir := t.TempDir()
	s := lawServer(t, store, dir)
	id, _ := putLaw(t, s, map[string]any{"location": "eastus", "tags": map[string]any{"a": "b"}, "properties": map[string]any{"retentionInDays": 90}})
	s.logs.append(id, logLine{Message: "old"})
	request(t, s, "DELETE", lawPath+"?api-version=2025-07-01", nil)

	if rec := request(t, s, "POST", "/loganalytics/v1/workspaces/"+id+"/query", map[string]any{"query": "Heartbeat"}); rec.Code != 404 {
		t.Errorf("a query of a deleted workspace = %d", rec.Code)
	}
	s.logs.append(id, logLine{Message: "while deleted"})
	s = lawServer(t, store, dir) // and a restart in between
	_, list := doPath(t, s, "GET", lawDeleted, nil)
	entries, _ := list["value"].([]any)
	if len(entries) != 1 || str(objAt(entries[0].(map[string]any), "properties")["customerId"]) != id {
		t.Fatalf("the deleted workspaces are %v", list)
	}
	if code, got := doPath(t, s, "PUT", lawPath+"?api-version=2025-07-01", map[string]any{"location": "westus"}); code != 409 {
		t.Errorf("recovering it in another region = %d %v", code, got)
	}
	again, got := putLaw(t, s, map[string]any{"location": "eastus"})
	if again != id || messages(s, id) != "old" || objAt(got, "properties")["retentionInDays"] != float64(90) || objAt(got, "tags")["a"] != "b" {
		t.Errorf("recovered with rows %q and %v", messages(s, id), got)
	}
	if _, list := doPath(t, s, "GET", lawDeleted, nil); len(list["value"].([]any)) != 0 {
		t.Errorf("it is still among the deleted: %v", list)
	}
}

func TestADeletedWorkspaceIsGoneAfterFourteenDays(t *testing.T) {
	s := lawServer(t, nil, t.TempDir())
	id, _ := putLaw(t, s, map[string]any{"location": "eastus"})
	s.logs.append(id, logLine{Message: "old"})
	request(t, s, "DELETE", lawPath+"?api-version=2025-07-01", nil)
	now := time.Now()
	if got := s.logs.deletedAt(now.Add(14*24*time.Hour - time.Minute)); len(got) != 1 {
		t.Errorf("a minute before: %d", len(got))
	}
	if got := s.logs.deletedAt(now.Add(14*24*time.Hour + time.Minute)); len(got) != 0 {
		t.Errorf("a minute after: %d", len(got))
	}
	putLaw(t, s, map[string]any{"location": "eastus"})
	if messages(s, id) != "" {
		t.Errorf("its rows outlived it: %q", messages(s, id))
	}
}

// A group's delete is a delete of what is in it, and soft for a workspace.
func TestAGroupsDeleteLeavesItsWorkspaceRecoverable(t *testing.T) {
	s := lawServer(t, nil, "")
	id, _ := putLaw(t, s, map[string]any{"location": "eastus"})
	s.logs.append(id, logLine{Message: "old"})
	request(t, s, "DELETE", rgPath("rg")+"?api-version=2024-01-01", nil)
	if again, _ := putLaw(t, s, map[string]any{"location": "eastus"}); messages(s, again) != "old" {
		t.Errorf("recovered with %q", messages(s, again))
	}
}

// Rows an older Nimbus left behind a workspace that is gone.
func TestRowsOfNoWorkspaceAreForgottenAtStart(t *testing.T) {
	dir := t.TempDir()
	l := newLogStore()
	_ = l.Persist(dir + "/loganalytics")
	const stray = "11111111-2222-3333-4444-555555555555"
	l.append(stray, logLine{Message: "x"})
	if s := lawServer(t, nil, dir); messages(s, stray) != "" {
		t.Error("they are still there")
	}
}

// What writes to a workspace names it in any casing.
func TestRowsWrittenUnderAnotherCasingAreForgottenToo(t *testing.T) {
	s := lawServer(t, nil, "")
	id, _ := putLaw(t, s, map[string]any{"location": "eastus"})
	s.logs.append(strings.ToUpper(id), logLine{Message: "old"})
	if messages(s, id) != "old" {
		t.Errorf("the workspace holds %q", messages(s, id))
	}
	request(t, s, "DELETE", lawPath+"?api-version=2025-07-01&force=true", nil)
	putLaw(t, s, map[string]any{"location": "eastus"})
	if messages(s, id)+messages(s, strings.ToUpper(id)) != "" {
		t.Error("its rows are still there")
	}
}

// A row on its way in as the workspace is deleted for good must not land after
// its rows were forgotten.
func TestARowOnItsWayDoesNotOutliveTheWorkspace(t *testing.T) {
	l := newLogStore()
	alive, asked := true, make(chan bool)
	l.live = func(string) bool {
		was := alive
		asked <- true
		<-asked
		return was
	}
	done := make(chan bool)
	go func() { l.append("w", logLine{Message: "late"}); done <- true }()
	<-asked
	forgotten := make(chan bool)
	go func() { l.forget("w"); forgotten <- true }()
	select {
	case <-forgotten:
	case <-time.After(50 * time.Millisecond):
	}
	asked <- true
	<-done
	select {
	case <-forgotten:
	case <-time.After(50 * time.Millisecond):
	}
	if n := len(l.all("w")); n != 0 {
		t.Errorf("%d rows outlived it", n)
	}
}
