package azure

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Running a CONTAINER web app (2026-12-11).
//
// A Microsoft.Web/sites that is not a function app and whose
// linuxFxVersion is `DOCKER|image` runs that image on the function-app run
// engine (s.funcapps) -- the same hostname routing, reattach and delete a
// function app already has, with nothing to build. Before this, every
// engine step was gated on isFunctionApp and such a site answered 404
// FunctionAppNotFound on its defaultHostName, through az and azurerm
// alike.
//
// Microsoft's "Configure a custom container" page
// (learn.microsoft.com/azure/app-service/configure-custom-container, read
// 2026-12-11) decides what runs:
//
//   - "By default, App Service assumes your custom container listens on
//     port 80. If your container listens to a different port, set the
//     WEBSITES_PORT app setting";
//   - "the App Service app settings are automatically injected into the
//     process as environment variables";
//   - DOCKER_REGISTRY_SERVER_URL, _USERNAME and _PASSWORD are "reserved
//     variable names" and "none of these ... are exposed to the
//     application".
//
// A CODE-runtime site (PYTHON|3.11, NODE|20-lts, ...) is webapp_code.go's.

// siteFx is a site's linuxFxVersion as written, case kept: the image
// reference after `DOCKER|` is case-sensitive in its tag.
func siteFx(body map[string]any) string {
	props, _ := body["properties"].(map[string]any)
	cfg, _ := props["siteConfig"].(map[string]any)
	return str(cfg["linuxFxVersion"])
}

// isContainerSite reports whether a site is a container WEB app.
func isContainerSite(body map[string]any) bool {
	if isFunctionApp(body) {
		return false
	}
	return strings.HasPrefix(strings.ToLower(siteFx(body)), "docker|")
}

// containerSiteImage is the image a container site names, as written.
func containerSiteImage(body map[string]any) string {
	fx := siteFx(body)
	return strings.TrimSpace(fx[len("DOCKER|"):])
}

// containerSiteEnv is the app settings minus the reserved registry ones.
func containerSiteEnv(body map[string]any) map[string]string {
	out := map[string]string{}
	props, _ := body["properties"].(map[string]any)
	cfg, _ := props["siteConfig"].(map[string]any)
	for _, raw := range toList(cfg["appSettings"]) {
		e, _ := raw.(map[string]any)
		name := str(e["name"])
		if name == "" || strings.HasPrefix(strings.ToUpper(name), "DOCKER_REGISTRY_SERVER_") {
			continue
		}
		out[name] = settingText(e["value"])
	}
	return out
}

// settingText is an app setting's value as the text it is to an app. A client
// may send a JSON boolean or number: `az webapp up` sends true, which read as
// no text was an empty setting until 2026-12-12.
func settingText(v any) string {
	switch v := v.(type) {
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return str(v)
}

// textSettings writes a site's app settings as text, which is what a read of
// them answers.
func textSettings(cfg map[string]any) {
	for _, raw := range toList(cfg["appSettings"]) {
		if e, _ := raw.(map[string]any); e != nil && e["value"] != nil {
			e["value"] = settingText(e["value"])
		}
	}
}

// containerSitePort is WEBSITES_PORT, else 80.
func containerSitePort(env map[string]string) int {
	for k, v := range env {
		if strings.EqualFold(k, "WEBSITES_PORT") {
			if p, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && p > 0 && p < 65536 {
				return p
			}
		}
	}
	return 80
}

// siteStopped reports whether a site was stopped with POST .../stop.
func siteStopped(body map[string]any) bool {
	props, _ := body["properties"].(map[string]any)
	return eq(str(props["state"]), "Stopped")
}

// siteRuns reports whether Nimbus runs something for a site.
func siteRuns(body map[string]any) bool {
	return isFunctionApp(body) || isContainerSite(body) || codeImage(body) != ""
}

// siteSpec is everything that decides what a site runs, so a config write
// that changes none of it does not restart the container. azurerm's update
// PUTs the site (which re-runs it) and then PUTs config/appSettings with the
// same settings; re-running a second time for that would be a restart nobody
// asked for.
func siteSpec(body map[string]any) string {
	command := ""
	if isCodeSite(body) {
		command = startupCommand(body)
	}
	b, _ := json.Marshal([]any{siteFx(body), command, containerSiteEnv(body)})
	return string(b)
}

// provisionContainerSite runs a container site's image, unless the site
// is stopped -- an update must not bring a stopped site back.
func provisionContainerSite(s *Server, t target, body map[string]any) error {
	if siteStopped(body) {
		return nil
	}
	env := containerSiteEnv(body)
	svc := &run.Service{
		ResourceID:    t.ID,
		Name:          t.Name,
		Image:         containerSiteImage(body),
		ContainerPort: containerSitePort(env),
		Env:           env,
		// App Service restarts a container that exits; so does Docker
		// with this policy, which is what a function app already uses.
		RestartOnExit: true,
	}
	ctx, cancel := s.siteStart(t.ID, s.cfg.ClusterTimeout)
	defer cancel()
	if settingIsOn(env, "WEBSITES_ENABLE_APP_SERVICE_STORAGE") {
		home, err := s.ensureSiteHome(ctx, t, body)
		if err != nil {
			return err
		}
		// Without what the image has in /home, which a share mounted there
		// hides.
		svc.Volumes = map[string]string{home: "/home:nocopy"}
	}
	return s.funcapps.Start(ctx, svc)
}

// stopSite calls off a start under way, whose container would otherwise come
// up after the stop, and removes what the site has.
func (s *Server) stopSite(id string) {
	turn, _ := s.takeSiteTurn(id)
	turn.run.Lock()
	defer turn.run.Unlock()
	s.stopSiteContainer(id)
	res, err := s.store.Get(id)
	if err != nil || provisioningStateOf(res) != stateCreating {
		return
	}
	if _, body := s.siteNamed(res.Name); isCodeSite(body) {
		t, _ := parseTarget(res.ID)
		if dep, _ := body[siteDeployment].(map[string]any); dep["status"] == deployRunning {
			// The deployment goes on, for a site that is stopped now.
			s.provisionLater(s.hookFor(typeFunctionApp), t, body)
			return
		}
		s.settleCodeSite(t, body, nil)
		return
	}
	s.setProvisioningState(id, "Succeeded")
}

// stopSiteContainer removes whatever container a site has, registered or
// not: the engine sweeps by the resource-id label, so a container whose
// start never reached readiness (and so was never registered) goes too.
func (s *Server) stopSiteContainer(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ClusterTimeout)
	defer cancel()
	svc := s.funcapps.Get(id)
	if svc == nil {
		svc = &run.Service{ResourceID: id}
	}
	s.funcapps.Stop(ctx, svc)
	s.funcapps.Forget(id)
}

// finishSiteStops removes the container of every site whose stop was saved and
// cut short before the container went. Measured 2026-12-12: a restart adopted
// it, so a Stopped web app had its container running.
func (s *Server) finishSiteStops(mine func(string) bool) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeFunctionApp) }) {
		var body map[string]any
		if mine(r.ID) && json.Unmarshal(r.Body, &body) == nil && siteStopped(body) && s.funcapps.Get(r.ID) != nil {
			log.Printf("nimbus: web app %s was being stopped when Nimbus stopped; finishing it", r.Name)
			s.stopSiteContainer(r.ID)
		}
		// An app that could not start has its stopped container adopted, and
		// its hostname must go on saying why instead of trying the port.
		if mine(r.ID) && str(body[siteNotServing]) != "" {
			s.funcapps.Forget(r.ID)
		}
	}
}

// reprovisionSite re-runs a site in the background, recording the
// outcome on the site the way a PUT's Provision does.
func (s *Server) reprovisionSite(siteID string) {
	res, err := s.store.Get(siteID)
	if err != nil {
		return
	}
	var body map[string]any
	if json.Unmarshal(res.Body, &body) != nil || siteStopped(body) {
		return
	}
	t, ok := parseTarget(siteID)
	if !ok {
		return
	}
	h := s.hookFor(typeFunctionApp)
	if dep, _ := body[siteDeployment].(map[string]any); dep["restart"] == false {
		startAfterDeploy(body)
		_ = s.store.Update(siteID, func(b map[string]any) error { startAfterDeploy(b); return nil })
	}
	if provisioningStateOf(res) != stateCreating {
		// A start and a config change say so in the write that asks for it,
		// or a Nimbus killed between the two would forget it was asked.
		s.setProvisioningState(siteID, stateCreating)
	}
	s.provisionLater(h, t, body)
}

// foldSiteConfig writes a config child into the site it belongs to.
//
// az updates a site through its config CHILDREN rather than the site:
// measured with az 2.90.0, `az webapp config container set` sends PATCH
// .../config/web and `az webapp config appsettings set` sends PUT
// .../config/appsettings. Both were stored as children and answered 200,
// while the site -- what every later read, and the engine, looks at --
// kept the old image and settings: the update was silently lost, for
// function apps as much as web apps. So `web` MERGES into siteConfig and
// `appsettings` REPLACES siteConfig.appSettings, for every site.
//
// An explicit null in a `web` write is SKIPPED rather than clearing the
// field, and the reason first written here -- that az sends whole
// SiteConfig objects full of nulls for fields it did not mean to touch --
// is NOT true of az 2.90.0: measured on 2026-12-15, `az webapp config
// set` and `az webapp config container set` each send ZERO nulls, and so
// does azurerm 4.81.0. What is true is that no client needs a null in
// order to clear anything. az cannot clear at all -- `--startup-file ""`
// is dropped client-side and the OLD value is sent back, so Nimbus never
// sees the clear -- and azurerm clears with an EMPTY STRING, which is not
// nil and passes straight through: measured, removing `app_command_line`
// sent `"appCommandLine":""`, the field cleared and the next plan was
// clean. App settings are replaced wholesale, so they need no null
// either. Only a hand-written `az rest` null is affected, and Microsoft's
// Update Configuration page states NOTHING about null values, merge
// semantics or JSON Merge Patch (read 2026-12-15) -- so honouring one
// would be a guess about ARM that no client is waiting for. Recorded as
// a Known limit instead.
//
// The site is run again only when what it runs changed: a container site
// since 2026-12-11, a code site and a function app since 2026-12-12.
func afterSiteConfigPut(s *Server, t target, body map[string]any) {
	what := strings.ToLower(t.Name)
	if what != "web" && what != "appsettings" {
		return
	}
	props, _ := body["properties"].(map[string]any)
	if props == nil {
		return
	}
	var before, after string
	var runs bool
	_ = s.store.Update(t.ParentID, func(site map[string]any) error {
		sp, _ := site["properties"].(map[string]any)
		if sp == nil {
			sp = map[string]any{}
			site["properties"] = sp
		}
		cfg, _ := sp["siteConfig"].(map[string]any)
		if cfg == nil {
			cfg = map[string]any{}
			sp["siteConfig"] = cfg
		}
		before = siteSpec(site)
		runs = siteRuns(site)
		switch what {
		case "web":
			for k, v := range props {
				if v == nil || k == "provisioningState" {
					continue
				}
				cfg[k] = v
			}
			textSettings(cfg)
		case "appsettings":
			list := []any{}
			for k, v := range props {
				if k == "provisioningState" {
					continue
				}
				list = append(list, map[string]any{"name": k, "value": settingText(v)})
			}
			sortNamed(list)
			cfg["appSettings"] = list
		}
		after = siteSpec(site)
		// Or did: a runtime Nimbus has no image for must not leave the old
		// one answering.
		runs = runs || siteRuns(site)
		if runs && before != after && !siteStopped(site) {
			sp["provisioningState"] = stateCreating
		}
		return nil
	})
	if runs && before != after {
		s.reprovisionSite(t.ParentID)
	}
}

// sortNamed orders {name, value} entries by name, so a dictionary turned
// into a list reads the same on every write.
func sortNamed(list []any) {
	for i := 1; i < len(list); i++ {
		for j := i; j > 0; j-- {
			a, _ := list[j-1].(map[string]any)
			b, _ := list[j].(map[string]any)
			if str(a["name"]) <= str(b["name"]) {
				break
			}
			list[j-1], list[j] = list[j], list[j-1]
		}
	}
}

// siteLifecycleAction answers POST .../sites/{name}/stop, /start and
// /restart for any site Nimbus runs: a container site, a code one, or a
// function app.
//
// They answered 200 and did nothing: measured with az 2.90.0, `az webapp
// stop` left the site reading Running. Code and container sites were
// fixed on 2026-12-12 and function apps were left out, by a bail-out
// here -- measured again on 2026-12-15 against the azure-functions
// example with its real container running, `az functionapp stop` exited
// 0, the site read Running, the container was Up and the hostname
// answered 200, while the same verb on the other two kinds left each
// Stopped with a 403 and no container. Nothing else had to change for
// them: siteRuns already answered yes, reprovisionSite already goes
// through the shared Microsoft.Web/sites hook, the 403 SiteStopped a
// stopped hostname answers is decided by the stored state rather than by
// the kind, and a stopped site's state already survived a --persist
// restart. A site Nimbus does NOT run keeps the old answer, because
// stopping nothing while reporting Stopped would be the same lie turned
// round.
//
// Microsoft's Stop, Start and Restart pages (read 2026-12-15) give 200
// for all three and name no other query parameter than api-version,
// except on Restart: softRestart, "Specify true to apply the
// configuration settings and restarts the app only if necessary. By
// default, the API always restarts and reprovisions the app."; and
// synchronous, "Specify true to block until the app is restarted. By
// default, it is set to false, and the API responds immediately
// (asynchronous)." Nimbus's restart is awaited by its caller either way,
// so synchronous is accepted and changes nothing observable; softRestart
// is what decides whether an unchanged site is reprovisioned at all.
func (s *Server) siteLifecycleAction(w http.ResponseWriter, r *http.Request, t target) bool {
	verb := strings.ToLower(t.Action)
	if verb != "stop" && verb != "start" && verb != "restart" {
		return false
	}
	if !eq(t.Type, typeFunctionApp+"/"+verb) || t.ID == "" {
		return false
	}
	res, err := s.store.Get(t.ID)
	if err != nil {
		return false
	}
	var body map[string]any
	if json.Unmarshal(res.Body, &body) != nil || !siteRuns(body) {
		return false
	}
	setState := func(state string) {
		_ = s.store.Update(t.ID, func(site map[string]any) error {
			sp, _ := site["properties"].(map[string]any)
			if sp == nil {
				return errNoChange
			}
			sp["state"] = state
			if state == "Running" {
				sp["provisioningState"] = stateCreating
			}
			return nil
		})
	}
	note := verb
	switch verb {
	case "stop":
		setState("Stopped")
		s.stopSite(t.ID)
	case "start":
		setState("Running")
		s.reprovisionSite(t.ID)
	case "restart":
		// softRestart asks for the configuration to be applied and the
		// app restarted "only if necessary", where the default "always
		// restarts and reprovisions the app" (Microsoft's words, read
		// 2026-12-15). In Nimbus a configuration change is applied by
		// the write that makes it -- afterSiteConfigPut re-runs the
		// site when what it runs changed, and a site PUT re-runs it
		// too -- so a site that is running has nothing left to apply
		// and a soft restart does nothing to it. That nothing is the
		// honest answer rather than an inert one: the parameter still
		// DECIDES, since a plain restart reprovisions the same site.
		// Microsoft's page says what the parameter asks for and not
		// what makes a restart necessary, so reading "necessary" as
		// "the configuration has not been applied yet, which here is
		// never" is Nimbus's own.
		if strings.EqualFold(r.URL.Query().Get("softRestart"), "true") {
			note = "restart (soft: nothing to apply)"
			break
		}
		s.reprovisionSite(t.ID)
	}
	s.bus.Publish(core.Event{
		Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: t.ID, ResourceType: typeFunctionApp, Name: res.Name,
		Note: note,
	})
	writeJSON(w, 200, map[string]any{})
	return true
}

// stoppedSiteNamed reports whether a stored site of that name is stopped.
func (s *Server) stoppedSiteNamed(name string) bool {
	for _, r := range s.store.List(func(r *core.Resource) bool {
		return strings.EqualFold(r.Type, typeFunctionApp) && eq(r.Name, name)
	}) {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) == nil && siteStopped(body) {
			return true
		}
	}
	return false
}
