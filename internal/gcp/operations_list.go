package gcp

import (
	"encoding/json"
	"net/http"
)

// Listing Compute's operations: zoneOperations.list,
// regionOperations.list, globalOperations.list and
// globalOperations.aggregatedList.
//
// Until 2026-12-11 all four answered 404 "Nimbus does not implement the
// Compute collection "operations" yet", while their permissions were
// already Google's -- so a caller allowed to list got nothing, and
// `gcloud compute operations list` printed "WARNING: Some requests did not
// succeed" and "Listed 0 items" with exit 0 (gcloud 592.0.0). The shapes
// here are from the reference pages and the Compute discovery document,
// read 2026-12-11:
//
//   - A scoped list is `compute#operationList` (the discovery document's
//     default; the reference page's prose says `compute#operations`, and
//     the schema is the one a client is generated from), with `items` and,
//     while more remain, `nextPageToken`.
//   - The aggregated list is `compute#operationAggregatedList`, with
//     `items` a map from scope (`zones/us-central1-a`, `regions/us-central1`,
//     `global`) to `{"operations": [...]}`.
//   - `maxResults` is 0 to 500, default 500; `pageToken` is the previous
//     page's `nextPageToken`.
//   - Results are "in alphanumerical order based on the resource name", or
//     newest first with `orderBy="creationTimestamp desc"`; "only sorting by
//     `name` or `creationTimestamp desc` is supported".
//
// Each scope lists only its own operations: zone, region and global are
// parallel scopes, and aggregated exists to span them. The global list's
// own description says "within the specified project", which on its own
// is ambiguous; the path structure is not (Bryan's reading, 2026-12-11).

// list returns copies of every operation, oldest first.
func (o *operations) list() []operation {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]operation, 0, len(o.order))
	for _, link := range o.order {
		if op := o.byURL[link]; op != nil {
			out = append(out, *op)
		}
	}
	return out
}

// opScope is where an operation is listed: its zone, its region, or
// global. The fields hold full self links; the scope is the last segment.
func opScope(op operation) string {
	switch {
	case op.Zone != "":
		return "zones/" + lastSegment(op.Zone)
	case op.Region != "":
		return "regions/" + lastSegment(op.Region)
	}
	return "global"
}

// listOperations answers a scoped list, or the aggregated one when scope
// is empty. The filter, the order and the paging are every Compute list's
// (compute_list.go).
func (s *Server) listOperations(w http.ResponseWriter, r *http.Request, scope string) string {
	var rows []listRow
	for _, op := range s.operations.list() {
		if scope != "" && opScope(op) != scope {
			continue
		}
		raw, _ := json.Marshal(op)
		// Operation's own creationTimestamp is deprecated and Nimbus does
		// not send it; insertTime is when it was created.
		rows = append(rows, listRow{scope: opScope(op), name: op.Name, created: op.InsertTime, body: raw})
	}
	if scope == "" {
		return s.answerAggregated(w, r, rows, "compute#operation", "operations", "global")
	}
	project := "projects/" + s.cfg.ProjectID
	return s.answerList(w, r, rows, "compute#operation",
		project+"/"+scope+"/operations", s.base()+"/compute/v1/"+project+"/"+scope+"/operations")
}
