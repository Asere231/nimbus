package azure

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

const alertsPath = sub + "/providers/Microsoft.AlertsManagement/"

func (f *egFixture) alertTo(severity string, groups ...any) map[string]any {
	return map[string]any{"eventDeliverySchema": "CloudEventSchemaV1_0", "destination": map[string]any{"endpointType": "MonitorAlert",
		"properties": map[string]any{"severity": severity, "description": "a secret changed", "actionGroups": groups}}}
}

func (f *egFixture) get(t *testing.T, path string, q string) (int, map[string]any) {
	t.Helper()
	res, err := f.srv.Client().Get(f.srv.URL + path + "?api-version=2019-05-05-preview&" + q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (f *egFixture) alertList(t *testing.T, q string) []map[string]any {
	t.Helper()
	code, out := f.get(t, alertsPath+"alerts", q)
	if code != 200 || out["value"] == nil {
		t.Fatalf("alerts?%s = %d %v", q, code, out)
	}
	var list []map[string]any
	for _, a := range asSlice(out["value"]) {
		list = append(list, a.(map[string]any))
	}
	return list
}

func essentials(a map[string]any) map[string]any {
	return a["properties"].(map[string]any)["essentials"].(map[string]any)
}

func TestAKeyVaultEventFiresAnAlertThatIsReadAndClosed(t *testing.T) {
	f := newEventGridFixture(t)
	az := testServers[f.srv]
	f.subscribe(t, f.scoped("alert"), f.alertTo("sev1"))
	f.setSecret(t, "db", `{"value":"x"}`)
	az.sweepEventGrid(time.Now())
	list := f.alertList(t, "")
	if len(list) != 1 {
		t.Fatalf("%d alerts", len(list))
	}
	e := essentials(list[0])
	for k, want := range map[string]string{"severity": "Sev1", "alertState": "New", "monitorCondition": "Fired", "targetResource": f.vault,
		"targetResourceName": "kv-events", "targetResourceGroup": "rg-eg", "description": "a secret changed", "alertRule": f.scoped("alert")} {
		if str(e[k]) != want {
			t.Errorf("%s = %v, want %s", k, e[k], want)
		}
	}
	if list[0]["properties"].(map[string]any)["context"] != nil || list[0][alertHistory] != nil {
		t.Errorf("the list shows what it was not asked for: %v", list[0])
	}
	if withCtx := f.alertList(t, "includeContext=true"); str(withCtx[0]["properties"].(map[string]any)["context"].(map[string]any)["subject"]) != "db" {
		t.Errorf("context: %v", withCtx[0])
	}
	name := str(list[0]["name"])
	code, out := f.get(t, alertsPath+"alerts/"+name, "")
	if code != 200 || out[alertHistory] != nil || str(out["name"]) != name {
		t.Errorf("one alert: %d %v", code, out)
	}
	req, _ := http.NewRequest("POST", f.srv.URL+alertsPath+"alerts/"+name+"/changestate?newState=closed", strings.NewReader(`{"comments":"rotated"}`))
	res, err := f.srv.Client().Do(req)
	if err != nil || res.StatusCode != 200 {
		t.Fatalf("changestate: %v %v", res, err)
	}
	res.Body.Close()
	_, hist := f.get(t, alertsPath+"alerts/"+name+"/history", "")
	mods := asSlice(hist["properties"].(map[string]any)["modifications"])
	if len(mods) != 2 {
		t.Fatalf("history %v", hist)
	}
	last := mods[1].(map[string]any)
	if str(last["modificationEvent"]) != "StateChange" || str(last["oldValue"]) != "New" || str(last["newValue"]) != "Closed" || str(last["comments"]) != "rotated" {
		t.Errorf("the change: %v", last)
	}
	if n := len(f.alertList(t, "alertState=New")); n != 0 {
		t.Errorf("%d alerts still New", n)
	}
	for _, c := range []struct{ method, path string }{{"DELETE", "alerts/" + name}, {"PUT", "alerts/mine"}, {"POST", "alerts/" + name}} {
		if code, _ := do(t, f.srv, c.method, alertsPath+c.path, map[string]any{}); code != 405 {
			t.Errorf("%s %s = %d", c.method, c.path, code)
		}
	}
	if code, _ := f.get(t, alertsPath+"alerts/nope", ""); code != 404 {
		t.Errorf("an alert that is not there: %d", code)
	}
}

func TestAlertsAreFilteredSortedPagedAndCounted(t *testing.T) {
	f := newEventGridFixture(t)
	az := testServers[f.srv]
	f.subscribe(t, f.scoped("one"), f.alertTo("Sev1"))
	f.subscribe(t, f.scoped("three"), f.alertTo("Sev3"))
	f.setSecret(t, "a", `{"value":"x"}`)
	f.setSecret(t, "b", `{"value":"x"}`)
	az.sweepEventGrid(time.Now())
	for q, want := range map[string]int{"severity=Sev1": 2, "severity=Sev2": 0, "targetResource=" + url.QueryEscape(strings.ToUpper(f.vault)): 4,
		"alertRule=" + url.QueryEscape(f.scoped("one")): 2, "timeRange=1h": 4, "customTimeRange=2020-01-01T00:00:00Z/2020-01-02T00:00:00Z": 0,
		"targetResourceGroup=other": 0} {
		if n := len(f.alertList(t, q)); n != want {
			t.Errorf("%s: %d, want %d", q, n, want)
		}
	}
	if l := f.alertList(t, "sortBy=severity&sortOrder=desc"); str(essentials(l[0])["severity"]) != "Sev3" || str(essentials(l[3])["severity"]) != "Sev1" {
		t.Errorf("sorted by severity: %v", l)
	}
	if l := f.alertList(t, "select=severity,alertState"); len(essentials(l[0])) != 2 {
		t.Errorf("select: %v", l[0])
	}
	seen := map[string]bool{}
	_, page := f.get(t, alertsPath+"alerts", "pageCount=3")
	if n := len(asSlice(page["value"])); n != 3 {
		t.Errorf("a page of 3 holds %d", n)
	}
	for pages := 0; pages < 3; pages++ {
		for _, a := range asSlice(page["value"]) {
			seen[str(a.(map[string]any)["name"])] = true
		}
		next := str(page["nextLink"])
		if next == "" {
			break
		}
		u, _ := url.Parse(next)
		_, page = f.get(t, u.Path, u.RawQuery)
	}
	if len(seen) != 4 {
		t.Errorf("paging showed %d of 4", len(seen))
	}
	_, sum := f.get(t, alertsPath+"alertsSummary", "groupby=severity,alertState")
	p := sum["properties"].(map[string]any)
	first := asSlice(p["values"])[0].(map[string]any)
	if p["total"] != 4.0 || str(first["name"]) != "Sev1" || first["count"] != 2.0 || asSlice(first["values"])[0].(map[string]any)["count"] != 2.0 {
		t.Errorf("summary %v", p)
	}
	for _, q := range []string{"timeRange=2d", "timeRange=1d&customTimeRange=a/b", "customTimeRange=x", "pageCount=251", "pageCount=26&includeContext=true", "sortBy=size", "sortOrder=up"} {
		if code, _ := f.get(t, alertsPath+"alerts", q); code != 400 {
			t.Errorf("%s = %d, want 400", q, code)
		}
	}
	if code, _ := f.get(t, alertsPath+"alertsSummary", "groupby=colour"); code != 400 {
		t.Errorf("groupby=colour = %d", code)
	}
	az.dropOldAlerts(time.Now().Add(29 * 24 * time.Hour))
	if n := len(az.alerts(DefaultSubscriptionID)); n != 4 {
		t.Errorf("%d alerts after 29 days", n)
	}
	az.dropOldAlerts(time.Now().Add(31 * 24 * time.Hour))
	if n := len(az.alerts(DefaultSubscriptionID)); n != 0 {
		t.Errorf("%d alerts after 31 days", n)
	}
}

func TestAnActionGroupCallsWhatIsHereAndSaysWhatItDidNotSend(t *testing.T) {
	f := newEventGridFixture(t)
	az := testServers[f.srv]
	var got []string
	var payload map[string]any
	az.egLocal = func(r *http.Request) localReply {
		raw, _ := io.ReadAll(r.Body)
		got = append(got, r.URL.Path)
		_ = json.Unmarshal(raw, &payload)
		return localReply{status: 200}
	}
	group := f.rg + "/providers/Microsoft.Insights/actionGroups/ops"
	props := map[string]any{"groupShortName": "ops", "enabled": true,
		"emailReceivers": []any{map[string]any{"name": "duty", "emailAddress": "duty@example.com"}},
		"webhookReceivers": []any{map[string]any{"name": "here", "serviceUri": f.hookURL("/alert?code=shh")},
			map[string]any{"name": "away", "serviceUri": "https://example.com/hook"}}}
	mustPut(t, f.srv, group, map[string]any{"location": "Global", "properties": props})
	events, _, stop := az.bus.Subscribe()
	defer stop()
	f.subscribe(t, f.scoped("alert"), f.alertTo("Sev0", group))
	f.setSecret(t, "db", `{"value":"x"}`)
	az.sweepEventGrid(time.Now())
	if len(got) != 1 || got[0] != "/alert" {
		t.Fatalf("called %v", got)
	}
	e := payload["data"].(map[string]any)["essentials"].(map[string]any)
	if str(payload["schemaId"]) != "azureMonitorCommonAlertSchema" || str(e["severity"]) != "Sev0" || asSlice(e["alertTargetIDs"])[0] != f.vault ||
		!strings.HasSuffix(str(e["alertId"]), str(f.alertList(t, "")[0]["name"])) {
		t.Errorf("payload %v", payload)
	}
	notes := ""
	for drained := false; !drained; {
		select {
		case ev := <-events:
			notes += ev.Note + "\n"
		default:
			drained = true
		}
	}
	if !strings.Contains(notes, "the email to duty was NOT sent") || !strings.Contains(notes, "away was NOT called") || strings.Contains(notes, "shh") {
		t.Errorf("the feed:\n%s", notes)
	}
	props["enabled"] = false
	mustPut(t, f.srv, group, map[string]any{"location": "Global", "properties": props})
	f.setSecret(t, "db", `{"value":"y"}`)
	az.sweepEventGrid(time.Now())
	if len(got) != 1 || len(f.alertList(t, "")) != 2 {
		t.Errorf("a disabled group: %d calls, %d alerts", len(got), len(f.alertList(t, "")))
	}
}

func TestAMonitorAlertIsRefusedWhereAzureHasNone(t *testing.T) {
	f := newEventGridFixture(t)
	topic, _, _ := f.putTopic(t, "orders", nil)
	schema := f.alertTo("Sev1")
	schema["eventDeliverySchema"] = "EventGridSchema"
	for want, c := range map[string]struct {
		id    string
		props map[string]any
	}{
		"Key Vault events only": {topic + "/eventSubscriptions/a", f.alertTo("Sev1")},
		"CloudEvents only":      {f.scoped("b"), schema},
		"Sev0 to Sev4":          {f.scoped("c"), f.alertTo("Sev5")},
		"does not exist":        {f.scoped("d"), f.alertTo("Sev1", f.rg+"/providers/Microsoft.Insights/actionGroups/none")},
	} {
		if code, out := do(t, f.srv, "PUT", c.id, map[string]any{"properties": c.props}); code != 400 || !strings.Contains(message(out), want) {
			t.Errorf("%s: %d %s", want, code, message(out))
		}
	}
}
