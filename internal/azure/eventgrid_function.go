package azure

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// EVENT GRID TO AN AZURE FUNCTION, with the Functions host's own keys.
//
// handler-functions.md (read 2026-12-18): an `AzureFunction` destination
// names `.../providers/Microsoft.Web/sites/{app}/functions/{function}`, and
// "Event Grid fetches the access key for the target function". What that
// key is and where the host keeps it was MEASURED on 2026-12-18 against
// mcr.microsoft.com/azure-functions/python:4-python3.11 with a Python
// eventGridTrigger:
//
//   - The host writes its keys ITSELF, to `azure-webjobs-secrets/{hostId}/
//     host.json` in the account AzureWebJobsStorage names -- Nimbus's own
//     storage -- as unencrypted JSON with masterKey, functionKeys and
//     systemKeys. It does so lazily, and only for a request that PRESENTS
//     a key: GET and POST `/admin/host/status` with no key answered 401 and
//     404 and wrote nothing, while POST `/runtime/webhooks/eventgrid?
//     functionName={f}&code=x` -- a wrong key -- answered 401 and the
//     secrets container appeared (measured on a fresh host, 2026-12-18).
//   - Without a host id set, the host's id came from the CONTAINER'S
//     hostname, so a replaced container would write a second set of keys
//     under another name. Nimbus sets `AzureFunctionsWebHost__hostid` to the
//     site's name, Microsoft's default for an app (lower case, at most 32
//     characters, no trailing dash).
//   - `eventgrid_extension` is NOT there until somebody creates it: GET
//     `/admin/host/systemkeys/eventgrid_extension` answered 404, and POST
//     with the master key in `x-functions-key` answered 201 with
//     {name, value, links} and wrote it into host.json.
//   - POST `/runtime/webhooks/eventgrid?functionName={f}&code={key}` with
//     `aeg-event-type: Notification` answered 202 and the function ran; an
//     unknown function 404 ("cannot find function"), no `aeg-event-type`
//     400, a wrong key 401, and a validation event 200 with the
//     validationResponse.
//
// So Nimbus reads the master key from the host's own blob, creates
// `eventgrid_extension` through the host's admin API when it is missing --
// the host keeps it from then on -- and posts the event. A 404 is
// `InvalidAzureFunctionDestination`, which Event Grid retries. ARM's
// `POST .../sites/{app}/host/default/listkeys` is answered from the same
// blob.

// splitFunctionID splits `{site}/functions/{name}`.
func splitFunctionID(id string) (site, fn string, ok bool) {
	i := strings.LastIndex(strings.ToLower(id), "/functions/")
	if i < 0 {
		return "", "", false
	}
	site, fn = id[:i], id[i+len("/functions/"):]
	segs := strings.Split(strings.Trim(site, "/"), "/")
	n := len(segs)
	if fn == "" || strings.Contains(fn, "/") || n < 4 || !eq(segs[n-3], "Microsoft.Web") || !eq(segs[n-2], "sites") {
		return "", "", false
	}
	return site, fn, true
}

func (s *Server) checkFunctionDestination(resourceID string) *armError {
	site, _, ok := splitFunctionID(resourceID)
	if !ok {
		return badSubscription("An AzureFunction destination's resourceId must name a function in a function app: "+
			".../providers/Microsoft.Web/sites/{app}/functions/{function}; got %s.", resourceID)
	}
	res, err := s.store.Get(site)
	if err != nil {
		return badSubscription("%s is not a function app Nimbus has; create the function app first.", site)
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body, &body)
	if !isFunctionApp(body) {
		return badSubscription("%s is a site but not a function app; an AzureFunction destination must be in a function app.", site)
	}
	return nil
}

// functionHostID is the host id Nimbus gives an app: its name, lower case,
// at most 32 characters, with no trailing dash.
func functionHostID(name string) string {
	id := strings.ToLower(name)
	if len(id) > 32 {
		id = id[:32]
	}
	return strings.TrimRight(id, "-")
}

type hostKeys struct {
	master   string
	function map[string]string
	system   map[string]string
}

// functionHost is an app's hostname and the account its keys are in.
func (s *Server) functionHost(siteID string) (host, account, hostID string, err error) {
	res, gerr := s.store.Get(siteID)
	if gerr != nil {
		return "", "", "", fmt.Errorf("function app %s does not exist", siteID)
	}
	var body map[string]any
	_ = json.Unmarshal(res.Body, &body)
	props, _ := body["properties"].(map[string]any)
	host = str(props["defaultHostName"])
	if host == "" {
		host = s.functionAppHostname(res.Name)
	}
	for _, part := range strings.Split(functionAppEnv(body)["AzureWebJobsStorage"], ";") {
		if k, v, ok := strings.Cut(part, "="); ok && eq(k, "AccountName") {
			account = v
		}
	}
	if account == "" {
		return "", "", "", fmt.Errorf("function app %s has no AzureWebJobsStorage account", siteID)
	}
	return host, account, functionHostID(res.Name), nil
}

// readHostKeys reads the host's secrets blob.
func (s *Server) readHostKeys(account, hostID string) (hostKeys, bool, error) {
	a := s.storage.Store().Account(account)
	if a == nil {
		return hostKeys{}, false, nil
	}
	c := a.Container("azure-webjobs-secrets")
	if c == nil {
		return hostKeys{}, false, nil
	}
	b := c.Blob(hostID + "/host.json")
	if b == nil {
		return hostKeys{}, false, nil
	}
	var doc struct {
		MasterKey struct {
			Value     string `json:"value"`
			Encrypted bool   `json:"encrypted"`
		} `json:"masterKey"`
		FunctionKeys []struct {
			Name, Value string
			Encrypted   bool
		} `json:"functionKeys"`
		SystemKeys []struct {
			Name, Value string
			Encrypted   bool
		} `json:"systemKeys"`
	}
	if err := json.Unmarshal(b.Content, &doc); err != nil {
		return hostKeys{}, true, fmt.Errorf("the host's secrets blob %s/host.json is not JSON", hostID)
	}
	if doc.MasterKey.Encrypted {
		return hostKeys{}, true, fmt.Errorf("the host's keys are encrypted, which Nimbus cannot read")
	}
	k := hostKeys{master: doc.MasterKey.Value, function: map[string]string{}, system: map[string]string{}}
	for _, f := range doc.FunctionKeys {
		k.function[f.Name] = f.Value
	}
	for _, f := range doc.SystemKeys {
		k.system[f.Name] = f.Value
	}
	return k, true, nil
}

// hostKeysOf reads an app's keys, asking the host to write them first when
// it has not yet: the measured host writes its secrets only once a request
// presents a key, so the nudge is the request that measurement used.
func (s *Server) hostKeysOf(siteID string) (string, hostKeys, error) {
	host, account, hostID, err := s.functionHost(siteID)
	if err != nil {
		return "", hostKeys{}, err
	}
	k, found, err := s.readHostKeys(account, hostID)
	if err != nil || found {
		return host, k, err
	}
	h := http.Header{}
	h.Set("aeg-event-type", "Notification")
	h.Set("Content-Type", "application/json")
	s.localCall(http.MethodPost, "https://"+host+"/runtime/webhooks/eventgrid?functionName=nimbus-nudge&code=nimbus-nudge", h, []byte("[]"))
	for i := 0; i < 20; i++ {
		if k, found, err = s.readHostKeys(account, hostID); err != nil || found {
			return host, k, err
		}
		time.Sleep(250 * time.Millisecond)
	}
	return "", hostKeys{}, fmt.Errorf("the Functions host of %s has written no keys to %s/azure-webjobs-secrets/%s/host.json", siteID, account, hostID)
}

func (s *Server) toFunction(sub egSubscription, event []byte, eventType string) egOutcome {
	host, keys, err := s.hostKeysOf(sub.site)
	if err != nil {
		s.egNote(sub, 401, eventType+" not delivered to function "+sub.function+": "+err.Error())
		return egOutcome{retry: true, name: "Unauthorized"}
	}
	key := keys.system["eventgrid_extension"]
	if key == "" {
		h := http.Header{}
		h.Set("x-functions-key", keys.master)
		h.Set("Content-Type", "application/json")
		rep := s.localCall(http.MethodPost, "https://"+host+"/admin/host/systemkeys/eventgrid_extension", h, nil)
		var made map[string]any
		_ = json.Unmarshal(rep.body, &made)
		if key = str(made["value"]); key == "" {
			s.egNote(sub, rep.status, fmt.Sprintf("%s not delivered to function %s: the host did not create the eventgrid_extension key (%d)", eventType, sub.function, rep.status))
			return egOutcome{retry: true, name: "Unauthorized"}
		}
	}
	target := "https://" + host + "/runtime/webhooks/eventgrid?functionName=" + url.QueryEscape(sub.function) + "&code=" + url.QueryEscape(key)
	rep := s.notification(target, sub.schema, event)
	o := outcomeOf(rep.status, rep.timedOut, false)
	if rep.status == 404 {
		o = egOutcome{retry: true, name: "InvalidAzureFunctionDestination"}
	}
	if o.ok {
		s.egNote(sub, rep.status, "delivered "+eventType+" to function "+sub.function)
	} else {
		s.egNote(sub, rep.status, fmt.Sprintf("%s not delivered to function %s: %s", eventType, sub.function, o.name))
	}
	return o
}

// functionKeysAction answers ARM's POST .../sites/{app}/host/default/listkeys
// from the host's own secrets. Reached before the existence check, as
// `host/default` is not a stored resource.
func (s *Server) functionKeysAction(t target) (int, map[string]any, bool) {
	const suffix = "/host/default"
	if !eq(t.Action, "listkeys") || !strings.HasSuffix(strings.ToLower(t.ID), suffix) {
		return 0, nil, false
	}
	site := t.ID[:len(t.ID)-len(suffix)]
	res, err := s.store.Get(site)
	if err != nil || !eq(res.Type, typeFunctionApp) {
		return 0, nil, false
	}
	_, keys, err := s.hostKeysOf(site)
	if err != nil {
		return 400, map[string]any{"error": map[string]any{"code": "BadRequest", "message": err.Error()}}, true
	}
	return 200, map[string]any{"masterKey": keys.master, "functionKeys": keys.function, "systemKeys": keys.system}, true
}
