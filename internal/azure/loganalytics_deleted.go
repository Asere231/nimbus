package azure

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// What becomes of a workspace's rows when it is deleted.
//
// Microsoft's delete-workspace page and the REST reference of Workspaces -
// Delete (both read 2026-12-26): "Soft delete gives you 14 days to recover a
// workspace", which is done by creating it again with the same name in the
// same subscription, resource group and region, and brings back its
// configuration and its data. force=true "Deletes the workspace without the
// recovery option". So a plain delete keeps the rows for 14 days and one with
// force forgets them. azurerm 4.81.0 sends force=false (measured 2026-12-26)
// unless its feature permanently_delete_on_destroy is true, so a destroy and
// an apply bring the rows back, as they do on Azure; az sends it for --force.
//
// Until this existed nothing forgot anything: a workspace deleted for good
// and made again answered with the last one's rows.
//
// The pages do not say what creating the name in another region answers while
// it is kept; the 409 here is Nimbus's choice. The customerId is the same
// after a recovery because it is made from the resource id.

const workspaceRecovery = 14 * 24 * time.Hour

// deletedFile holds the deleted workspaces. No encoded customerId is named so.
const deletedFile = "deleted%"

type deletedWorkspace struct {
	ID         string
	CustomerID string
	Deleted    time.Time
	Body       map[string]any
}

// softDelete keeps a workspace's rows out of reach until it is recovered or
// its 14 days are over.
func (l *logStore) softDelete(d deletedWorkspace) {
	l.mu.Lock()
	if l.deleted == nil {
		l.deleted = map[string]deletedWorkspace{}
	}
	l.deleted[strings.ToLower(d.ID)] = d
	l.mu.Unlock()
	l.saveDeleted()
}

// takeDeleted removes a deleted workspace from the list, rows kept.
func (l *logStore) takeDeleted(id string) {
	l.mu.Lock()
	delete(l.deleted, strings.ToLower(id))
	l.mu.Unlock()
	l.saveDeleted()
}

// deletedAt is what could be recovered at a moment. What is past its days is
// forgotten here, where somebody asks, so there is no clock to run.
func (l *logStore) deletedAt(now time.Time) map[string]deletedWorkspace {
	l.mu.Lock()
	out, over := map[string]deletedWorkspace{}, []deletedWorkspace{}
	for id, d := range l.deleted {
		if now.Sub(d.Deleted) < workspaceRecovery {
			out[id] = d
		} else {
			over = append(over, d)
			delete(l.deleted, id)
		}
	}
	l.mu.Unlock()
	for _, d := range over {
		l.forget(d.CustomerID)
	}
	if len(over) > 0 {
		l.saveDeleted()
	}
	return out
}

func (l *logStore) saveDeleted() {
	l.disk.Lock()
	defer l.disk.Unlock()
	l.mu.Lock()
	data, err := json.Marshal(l.deleted)
	dir, none := l.dir, len(l.deleted) == 0
	l.mu.Unlock()
	if dir == "" || err != nil {
		return
	}
	path := filepath.Join(dir, deletedFile)
	if none {
		_ = os.Remove(path)
		return
	}
	if err = os.WriteFile(path+".tmp", data, 0o600); err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		log.Printf("nimbus: could not save which workspaces are deleted: %v", err)
	}
}

func (l *logStore) loadDeleted() {
	raw, err := os.ReadFile(filepath.Join(l.dir, deletedFile))
	if err == nil {
		err = json.Unmarshal(raw, &l.deleted)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("nimbus: could not read which workspaces are deleted: %v", err)
	}
}

// forgetStrayRows drops the rows of a workspace that is neither there nor
// recoverable, which an older Nimbus left on disk.
func (s *Server) forgetStrayRows() {
	keep := map[string]bool{}
	for id := range s.workspaceCustomerIDs() {
		keep[id] = true
	}
	for _, d := range s.logs.deletedAt(time.Now()) {
		keep[strings.ToLower(d.CustomerID)] = true
	}
	for _, id := range s.logs.workspaces() {
		if !keep[strings.ToLower(id)] {
			s.logs.forget(id)
		}
	}
}

// recoverWorkspace gives a create the configuration of the deleted workspace
// it brings back. What the create says itself wins.
func (s *Server) recoverWorkspace(t target, body map[string]any) *armError {
	d, ok := s.logs.deletedAt(time.Now())[strings.ToLower(t.ID)]
	if !ok {
		return nil
	}
	if was := normalizeLocation(str(d.Body["location"])); was != "" && normalizeLocation(str(body["location"])) != was {
		return &armError{Status: 409, Code: "Conflict", Message: "The workspace '" + t.Name + "' was deleted in " + was +
			" and its name is kept there for 14 days. Create it in " + was + " to recover it, or then delete it with force=true to free the name."}
	}
	merged := mergeMaps(deepCopy(d.Body), deepCopy(body))
	for k, v := range merged {
		if _, sent := body[k]; k == "properties" || !sent {
			body[k] = v
		}
	}
	s.logs.takeDeleted(t.ID)
	return nil
}

func (s *Server) afterWorkspaceDelete(t target, body map[string]any) {
	s.logs.softDelete(deletedWorkspace{ID: t.ID, CustomerID: str(objAt(body, "properties")["customerId"]), Deleted: time.Now().UTC(), Body: body})
}

// forceDeleted makes the delete that was just answered permanent.
func (s *Server) forceDeleted(r *http.Request, t target) {
	if !eq(t.Type, typeLogAnalyticsWorkspace) || !strings.EqualFold(r.URL.Query().Get("force"), "true") {
		return
	}
	if d, ok := s.logs.deletedAt(time.Now())[strings.ToLower(t.ID)]; ok {
		s.logs.takeDeleted(t.ID)
		s.logs.forget(d.CustomerID)
	}
}

// listDeletedWorkspaces answers .../Microsoft.OperationalInsights/
// deletedWorkspaces, for a subscription or one of its groups. `az monitor
// log-analytics workspace recover` looks here and then creates it.
func (s *Server) listDeletedWorkspaces(w http.ResponseWriter, r *http.Request, t target) bool {
	if r.Method != http.MethodGet || !eq(t.Type, "Microsoft.OperationalInsights/deletedWorkspaces") {
		return false
	}
	under := "/subscriptions/" + strings.ToLower(t.Subscription) + "/"
	if t.ResourceGroup != "" {
		under += "resourcegroups/" + strings.ToLower(t.ResourceGroup) + "/"
	}
	list := []any{}
	for id, d := range s.logs.deletedAt(time.Now()) {
		if strings.HasPrefix(id, under) {
			list = append(list, d.Body)
		}
	}
	writeJSON(w, 200, map[string]any{"value": list})
	return true
}
