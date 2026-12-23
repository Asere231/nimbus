package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// AZURE MONITOR ALERTS, fired by Event Grid.
//
// From handler-azure-monitor-alerts.md and
// handle-key-vault-events-using-azure-monitor-alerts.md (azure-docs commit
// 2fb52f07, read 2026-12-23): a MonitorAlert destination takes Key Vault
// events, in CloudEvents only, and fires one alert per event with the
// subscription's severity, description and action groups. The alert is read
// through Microsoft.AlertsManagement 2019-05-05-preview, whose published spec
// this follows: alerts, one alert, its history, alertsSummary and
// changestate. An alert is kept 30 days, the furthest its own time ranges
// reach.
//
// An ACTION GROUP is what notifies. Its webhooks, and its functions by their
// trigger URL, are called with the common alert schema when they are on a
// hostname Nimbus serves; an email, an SMS, a call, a push notification and a
// webhook anywhere else would leave the machine, so none is ever sent and the
// activity feed says which one was not.
//
// Three values Microsoft documents nowhere are Nimbus's: signalType is "Log"
// and monitorService "Platform", the nearest of the spec's own lists, and
// alertRule is the event subscription's id.

const (
	typeAlert      = "Microsoft.AlertsManagement/alerts"
	typeActionGrp  = "Microsoft.Insights/actionGroups"
	alertRetention = 30 * 24 * time.Hour
	alertHistory   = "nimbusHistory"
)

var alertStates = []string{"New", "Acknowledged", "Closed"}

// oneOf answers v in the list's own spelling.
func oneOf(v string, list ...string) (string, bool) {
	for _, x := range list {
		if eq(v, x) {
			return x, true
		}
	}
	return "", false
}

func (s *Server) checkMonitorAlert(dp map[string]any, schema, source string) *armError {
	if sourceTopicType(source) != keyVaultTopicType {
		return badSubscription("A MonitorAlert destination takes Key Vault events only: subscribe on a vault, or on a system topic over one.")
	}
	if !eq(schema, "CloudEventSchemaV1_0") {
		return badSubscription("A MonitorAlert destination takes CloudEvents only: set eventDeliverySchema to CloudEventSchemaV1_0.")
	}
	sev, ok := oneOf(str(dp["severity"]), "Sev0", "Sev1", "Sev2", "Sev3", "Sev4")
	if !ok {
		return badSubscription("A MonitorAlert destination needs properties.severity, Sev0 to Sev4; got %q.", str(dp["severity"]))
	}
	dp["severity"] = sev
	for _, g := range asSlice(dp["actionGroups"]) {
		if res, err := s.store.Get(str(g)); err != nil || !eq(res.Type, typeActionGrp) {
			return badSubscription("The action group %q does not exist; create it first.", str(g))
		}
	}
	return nil
}

func historyItem(event, old, new, by, comment string, at time.Time) map[string]any {
	return map[string]any{"modificationEvent": event, "oldValue": old, "newValue": new, "modifiedBy": by,
		"modifiedAt": at.UTC().Format(time.RFC3339Nano), "comments": comment}
}

// toMonitorAlert fires one alert for one event.
func (s *Server) toMonitorAlert(sub egSubscription, p *egPending) egOutcome {
	var ev map[string]any
	_ = json.Unmarshal(p.Event, &ev)
	now := time.Now().UTC()
	target := str(ev["source"])
	segs := strings.Split(strings.Trim(target, "/"), "/")
	if len(segs) < 2 || !eq(segs[0], "subscriptions") {
		s.egNote(sub, 400, p.EventType+" fired no alert: its source is not a resource")
		return egOutcome{name: "BadRequest"}
	}
	group := ""
	if len(segs) > 3 && eq(segs[2], "resourceGroups") {
		group = segs[3]
	}
	s.dropOldAlerts(now)
	name := newUUID()
	id := "/subscriptions/" + segs[1] + "/providers/" + typeAlert + "/" + name
	essentials := map[string]any{
		"severity": sub.alert["severity"], "signalType": "Log", "alertState": "New", "monitorCondition": "Fired",
		"targetResource": target, "targetResourceName": segs[len(segs)-1], "targetResourceGroup": group,
		"targetResourceType": "vaults", "monitorService": "Platform", "alertRule": sub.id,
		"sourceCreatedId": str(ev["id"]), "startDateTime": now.Format(time.RFC3339Nano),
		"lastModifiedDateTime": now.Format(time.RFC3339Nano), "lastModifiedUserName": "System",
		"actionStatus": map[string]any{"isSuppressed": false}, "description": str(sub.alert["description"]),
	}
	history := []any{historyItem("AlertCreated", "", "New", "System", "", now)}
	alert := map[string]any{"id": id, "name": name, "type": typeAlert,
		"properties": map[string]any{"essentials": essentials, "context": ev}}
	groups := asSlice(sub.alert["actionGroups"])
	for _, g := range groups {
		s.notifyActionGroup(sub, str(g), commonAlert(id, sub, ev, essentials))
		history = append(history, historyItem("ActionsTriggered", "", str(g), "System", "", time.Now()))
	}
	alert[alertHistory] = history
	raw, _ := json.Marshal(alert)
	s.store.Put(&core.Resource{Cloud: "azure", ID: id, Type: typeAlert, Name: name,
		ParentID: "/subscriptions/" + segs[1], Backing: "modelled", Body: raw})
	s.egNote(sub, 200, fmt.Sprintf("%s fired %s alert %s", p.EventType, sub.alert["severity"], name))
	return egOutcome{ok: true}
}

// commonAlert is the common alert schema's payload.
func commonAlert(id string, sub egSubscription, ev, e map[string]any) []byte {
	return mustJSON(map[string]any{"schemaId": "azureMonitorCommonAlertSchema", "data": map[string]any{
		"essentials": map[string]any{
			"alertId": id, "alertRule": sub.name, "alertRuleId": sub.id, "severity": e["severity"], "signalType": e["signalType"],
			"monitorCondition": "Fired", "monitoringService": e["monitorService"], "alertTargetIDs": []any{e["targetResource"]},
			"configurationItems": []any{e["targetResourceName"]}, "originAlertId": e["sourceCreatedId"],
			"firedDateTime": e["startDateTime"], "description": e["description"], "essentialsVersion": "1.0", "alertContextVersion": "1.0",
		},
		"alertContext": ev, "customProperties": map[string]any{},
	}})
}

// unsentReceivers are an action group's ways out that leave the machine.
var unsentReceivers = map[string]string{
	"emailReceivers": "email", "smsReceivers": "SMS", "voiceReceivers": "call", "azureAppPushReceivers": "push notification",
	"armRoleReceivers": "email to a role", "itsmReceivers": "ITSM ticket", "automationRunbookReceivers": "Automation runbook",
	"logicAppReceivers": "Logic App", "eventHubReceivers": "event hub message",
}

func (s *Server) notifyActionGroup(sub egSubscription, groupID string, payload []byte) {
	res, err := s.store.Get(groupID)
	if err != nil {
		s.egNote(sub, 404, "action group "+groupID+" does not exist: nobody was notified")
		return
	}
	var b map[string]any
	_ = json.Unmarshal(res.Body, &b)
	props, _ := b["properties"].(map[string]any)
	if on, ok := props["enabled"].(bool); ok && !on {
		s.egNote(sub, 200, "action group "+res.Name+" is disabled: nobody was notified")
		return
	}
	for _, kind := range sortedKeys(unsentReceivers) {
		for _, raw := range asSlice(props[kind]) {
			m, _ := raw.(map[string]any)
			s.egNote(sub, 501, fmt.Sprintf("action group %s: the %s to %s was NOT sent; Nimbus sends none", res.Name, unsentReceivers[kind], str(m["name"])))
		}
	}
	for kind, field := range map[string]string{"webhookReceivers": "serviceUri", "azureFunctionReceivers": "httpTriggerUrl"} {
		for _, raw := range asSlice(props[kind]) {
			m, _ := raw.(map[string]any)
			target := str(m[field])
			if s.webhookAllowed(target) != nil {
				s.egNote(sub, 501, fmt.Sprintf("action group %s: %s was NOT called; %s is not on a hostname Nimbus serves", res.Name, str(m["name"]), webhookBase(target)))
				continue
			}
			rep := s.localCall(http.MethodPost, target, http.Header{"Content-Type": {"application/json; charset=utf-8"}}, payload)
			status := rep.status
			if rep.timedOut {
				status = 504
			}
			s.egNote(sub, status, fmt.Sprintf("action group %s called %s at %s", res.Name, str(m["name"]), webhookBase(target)))
		}
	}
}

func sortedKeys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// --- reading them ----------------------------------------------------------------

// alertDoc is a stored alert, opened.
type alertDoc struct {
	id         string
	body       map[string]any
	essentials map[string]any
}

func (s *Server) alerts(subscription string) []alertDoc {
	prefix := strings.ToLower("/subscriptions/" + subscription + "/")
	var out []alertDoc
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return eq(r.Type, typeAlert) && strings.HasPrefix(strings.ToLower(r.ID), prefix)
	}) {
		var b map[string]any
		_ = json.Unmarshal(r.Body, &b)
		p, _ := b["properties"].(map[string]any)
		e, _ := p["essentials"].(map[string]any)
		out = append(out, alertDoc{r.ID, b, e})
	}
	return out
}

func alertTime(e map[string]any, field string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, str(e[field]))
	return t
}

func (s *Server) dropOldAlerts(now time.Time) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeAlert) }) {
		var b map[string]any
		_ = json.Unmarshal(r.Body, &b)
		p, _ := b["properties"].(map[string]any)
		e, _ := p["essentials"].(map[string]any)
		if now.Sub(alertTime(e, "startDateTime")) > alertRetention {
			s.store.Delete(r.ID)
		}
	}
}

// alertFields are the filters that compare one field, by query parameter.
var alertFields = map[string]string{
	"targetResource": "targetResource", "targetResourceType": "targetResourceType", "targetResourceGroup": "targetResourceGroup",
	"monitorService": "monitorService", "monitorCondition": "monitorCondition", "severity": "severity",
	"alertState": "alertState", "alertRule": "alertRule",
}

var alertSortFields = []string{"name", "severity", "alertState", "monitorCondition", "targetResource", "targetResourceName",
	"targetResourceGroup", "targetResourceType", "startDateTime", "lastModifiedDateTime"}

// filteredAlerts applies the query the list and the summary share.
func (s *Server) filteredAlerts(subscription string, q url.Values, now time.Time) ([]alertDoc, error) {
	from, to := now.Add(-24*time.Hour), now.Add(time.Minute)
	tr, custom := q.Get("timeRange"), q.Get("customTimeRange")
	switch {
	case tr != "" && custom != "":
		return nil, fmt.Errorf("timeRange and customTimeRange cannot both be given")
	case custom != "":
		a, b, _ := strings.Cut(custom, "/")
		var err1, err2 error
		from, err1 = time.Parse(time.RFC3339, a)
		to, err2 = time.Parse(time.RFC3339, b)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("customTimeRange must be {start}/{end} in ISO 8601; got %q", custom)
		}
	case tr != "":
		d, ok := map[string]time.Duration{"1h": time.Hour, "1d": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": alertRetention}[tr]
		if !ok {
			return nil, fmt.Errorf("timeRange must be 1h, 1d, 7d or 30d; got %q", tr)
		}
		from = now.Add(-d)
	}
	var out []alertDoc
next:
	for _, a := range s.alerts(subscription) {
		if at := alertTime(a.essentials, "startDateTime"); at.Before(from) || at.After(to) {
			continue
		}
		for param, field := range alertFields {
			if want := q.Get(param); want != "" && !eq(want, str(a.essentials[field])) {
				continue next
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// serveAlerts answers everything under Microsoft.AlertsManagement/alerts and
// alertsSummary. false is a request that is about neither.
func (s *Server) serveAlerts(w http.ResponseWriter, r *http.Request, t target) (string, bool) {
	const summary = "microsoft.alertsmanagement/alertssummary"
	typ, base := strings.ToLower(t.Type), strings.ToLower(typeAlert)
	if typ != base && typ != summary && !strings.HasPrefix(typ, base+"/") {
		return "", false
	}
	segs := strings.Split(strings.Trim(r.URL.Path, "/"), "/") // subscriptions/{s}/providers/{ns}/alerts[/{id}[/{verb}]]
	if t.ResourceGroup != "" || len(segs) < 5 || len(segs) > 7 {
		writeError(w, 404, "NotFound", "Alerts are read at a subscription; there is nothing at %s.", r.URL.Path)
		return "", true
	}
	verb := ""
	if len(segs) == 7 {
		verb = segs[6]
	}
	if eq(verb, "changestate") && r.Method == http.MethodPost {
		return s.changeAlertState(w, r, t.Subscription, segs[5]), true
	}
	if r.Method != http.MethodGet || (verb != "" && !eq(verb, "history")) {
		writeError(w, 405, "MethodNotAllowed", "An alert is read, or has its state changed with POST .../changestate; %s %s is neither.", r.Method, r.URL.Path)
		return "", true
	}
	if len(segs) == 5 {
		docs, err := s.filteredAlerts(t.Subscription, r.URL.Query(), time.Now())
		if err != nil {
			writeError(w, 400, "BadRequest", "%s.", err)
			return "", true
		}
		if eq(segs[4], "alertsSummary") {
			s.alertsSummary(w, r, t.Subscription, docs)
		} else {
			s.listAlerts(w, r, docs)
		}
		return "", true
	}
	for _, a := range s.alerts(t.Subscription) {
		if !strings.EqualFold(str(a.body["name"]), segs[5]) {
			continue
		}
		history := a.body[alertHistory]
		delete(a.body, alertHistory)
		if verb == "" {
			writeJSON(w, 200, a.body)
		} else {
			writeJSON(w, 200, map[string]any{"id": a.id + "/history", "name": "history", "type": typeAlert + "/history",
				"properties": map[string]any{"alertId": str(a.body["name"]), "modifications": history}})
		}
		return "", true
	}
	writeError(w, 404, "NotFound", "There is no alert %s.", segs[5])
	return "", true
}

func (s *Server) listAlerts(w http.ResponseWriter, r *http.Request, docs []alertDoc) {
	q := r.URL.Query()
	bad := func(format string, args ...any) { writeError(w, 400, "BadRequest", format, args...) }
	withContext := eq(q.Get("includeContext"), "true")
	most := 250
	if withContext {
		most = 25
	}
	page, err := intParam(q, "pageCount", 25, 1, most)
	if err != nil {
		bad("%s", err)
		return
	}
	skip, err := intParam(q, "$skiptoken", 0, 0, 1<<30)
	if err != nil {
		bad("%s", err)
		return
	}
	by := "lastModifiedDateTime"
	if v := q.Get("sortBy"); v != "" {
		ok := false
		if by, ok = oneOf(v, alertSortFields...); !ok {
			bad("sortBy must be one of %s; got %q.", strings.Join(alertSortFields, ", "), v)
			return
		}
	}
	desc := strings.HasSuffix(by, "DateTime")
	if v := q.Get("sortOrder"); v != "" {
		o, ok := oneOf(v, "asc", "desc")
		if !ok {
			bad("sortOrder must be asc or desc; got %q.", v)
			return
		}
		desc = o == "desc"
	}
	less := func(a, b alertDoc) bool {
		switch {
		case by == "name":
			return str(a.body["name"]) < str(b.body["name"])
		case strings.HasSuffix(by, "DateTime"):
			return alertTime(a.essentials, by).Before(alertTime(b.essentials, by))
		}
		return strings.ToLower(str(a.essentials[by])) < strings.ToLower(str(b.essentials[by]))
	}
	sort.SliceStable(docs, func(i, j int) bool {
		if desc {
			return less(docs[j], docs[i])
		}
		return less(docs[i], docs[j])
	})
	out := map[string]any{}
	if skip > len(docs) {
		skip = len(docs)
	}
	end := skip + page
	if end < len(docs) {
		q.Set("$skiptoken", strconv.Itoa(end))
		out["nextLink"] = s.cfg.PublicURL + r.URL.Path + "?" + q.Encode()
	} else {
		end = len(docs)
	}
	value := []any{}
	for _, a := range docs[skip:end] {
		delete(a.body, alertHistory)
		p := a.body["properties"].(map[string]any)
		if !withContext {
			delete(p, "context")
		}
		if sel := q.Get("select"); sel != "" {
			kept := map[string]any{}
			for _, f := range strings.Split(sel, ",") {
				for k, v := range a.essentials {
					if eq(k, strings.TrimSpace(f)) {
						kept[k] = v
					}
				}
			}
			p["essentials"] = kept
		}
		value = append(value, a.body)
	}
	out["value"] = value
	writeJSON(w, 200, out)
}

// alertsSummary counts alerts by one field, or by one within another.
func (s *Server) alertsSummary(w http.ResponseWriter, r *http.Request, subscription string, docs []alertDoc) {
	var by []string
	for _, f := range strings.Split(r.URL.Query().Get("groupby"), ",") {
		k, ok := oneOf(strings.TrimSpace(f), "severity", "alertState", "monitorCondition", "monitorService", "signalType", "alertRule")
		if !ok {
			writeError(w, 400, "BadRequest", "groupby must name severity, alertState, monitorCondition, monitorService, signalType or alertRule; got %q.", f)
			return
		}
		by = append(by, k)
	}
	if len(by) > 2 {
		writeError(w, 400, "BadRequest", "groupby takes at most two fields; got %d.", len(by))
		return
	}
	var group func(docs []alertDoc, by []string) []any
	group = func(docs []alertDoc, by []string) []any {
		names, members := []string{}, map[string][]alertDoc{}
		for _, a := range docs {
			n := str(a.essentials[by[0]])
			if members[n] == nil {
				names = append(names, n)
			}
			members[n] = append(members[n], a)
		}
		sort.Strings(names)
		out := []any{}
		for _, n := range names {
			item := map[string]any{"name": n, "count": len(members[n])}
			if len(by) > 1 {
				item["groupedby"], item["values"] = by[1], group(members[n], by[1:])
			}
			out = append(out, item)
		}
		return out
	}
	writeJSON(w, 200, map[string]any{
		"id": "/subscriptions/" + subscription + "/providers/Microsoft.AlertsManagement/alertsSummary/current", "name": "current",
		"type":       "Microsoft.AlertsManagement/alertsSummary",
		"properties": map[string]any{"groupedby": by[0], "total": len(docs), "smartGroupsCount": 0, "values": group(docs, by)},
	})
}

func (s *Server) changeAlertState(w http.ResponseWriter, r *http.Request, subscription, name string) string {
	state, ok := oneOf(r.URL.Query().Get("newState"), alertStates...)
	if !ok {
		writeError(w, 400, "BadRequest", "newState must be New, Acknowledged or Closed; got %q.", r.URL.Query().Get("newState"))
		return ""
	}
	body, _ := readBody(r)
	who := s.resolvePrincipal(r).ID
	id := "/subscriptions/" + subscription + "/providers/" + typeAlert + "/" + name
	var out map[string]any
	err := s.store.Update(id, func(b map[string]any) error {
		now := time.Now().UTC()
		e := b["properties"].(map[string]any)["essentials"].(map[string]any)
		b[alertHistory] = append(asSlice(b[alertHistory]), historyItem("StateChange", str(e["alertState"]), state, who, str(body["comments"]), now))
		e["alertState"], e["lastModifiedDateTime"], e["lastModifiedUserName"] = state, now.Format(time.RFC3339Nano), who
		out = deepCopy(b)
		return nil
	})
	if err != nil {
		writeError(w, 404, "NotFound", "There is no alert %s.", name)
		return ""
	}
	delete(out, alertHistory)
	writeJSON(w, 200, out)
	return "alert " + name + " is now " + state
}
