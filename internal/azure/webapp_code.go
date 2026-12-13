package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// Running a CODE web app (2026-12-12): a site whose linuxFxVersion names a
// language rather than an image, such as PYTHON|3.11.
//
// It runs in the image App Service itself runs it in, mcr.microsoft.com/
// appsvc/*, because everything the platform does at startup is in there. The
// image's entrypoint looks at /home/site/wwwroot and starts what it finds
// (gunicorn for a Flask or Django app, `npm start` or server.js for Node, the
// published dll for .NET), runs the site's startup command instead if it is
// given one, and serves Microsoft's welcome page when there is no code. So
// Nimbus decides nothing about any language here: it puts the code in the
// site's /home (webapp_home.go), built if that was asked for (webapp_build.go),
// passes the startup command, and says which port.
//
// Measured 2026-12-12 on Apple silicon, with no network at all: each of the
// three starts in about 25 s with the welcome page and 35 s with code, and
// uses 45 to 105 MB. The images exist for amd64 only, so a Mac emulates them.
//
// What differs from Azure, for the offline rule, is that a build has only the
// packages somebody downloaded before, and that the image's calls home are
// turned off: see codeSiteEnv.

// codeImages is the image for each runtime, by lower-cased linuxFxVersion.
//
// The tags are dated because there are no others: the registry has no
// "3.11". A fixed one is also what makes a single pull last.
var codeImages = map[string]string{
	"python|3.10":    "mcr.microsoft.com/appsvc/python:3.10_20261126.1.tuxprod",
	"python|3.11":    "mcr.microsoft.com/appsvc/python:3.11_20261126.1.tuxprod",
	"python|3.12":    "mcr.microsoft.com/appsvc/python:3.12_20261126.1.tuxprod",
	"python|3.13":    "mcr.microsoft.com/appsvc/python:3.13_20261126.1.tuxprod",
	"node|20-lts":    "mcr.microsoft.com/appsvc/node:20-lts_20261209.5.tuxprod",
	"node|22-lts":    "mcr.microsoft.com/appsvc/node:22-lts_20261209.5.tuxprod",
	"dotnetcore|8.0": "mcr.microsoft.com/appsvc/dotnetcore:8.0_20261209.2.tuxprod",
}

// Fields Nimbus keeps on a code site, at the top level where no client reads
// a property. Only Nimbus writes them.
const (
	// siteCode is the directory under siteDir holding the code the site runs,
	// which is put in the site's /home before a start,
	// absent until something is deployed. A deploy unpacks into a new one and
	// then changes this field, so there is never a half-written app to run.
	siteCode = "nimbusCode"
	// siteDeployment is the last deployment: id, status, reason, times.
	siteDeployment = "nimbusDeployment"
	// siteNotServing says why the site's hostname answers 503.
	siteNotServing = "nimbusNotServing"
)

// isCodeSite reports a site that is neither a function app nor a container,
// whether or not Nimbus has an image for its runtime.
func isCodeSite(body map[string]any) bool {
	return !isFunctionApp(body) && !isContainerSite(body)
}

// codeImage is the image a code site runs in, or "".
func codeImage(body map[string]any) string {
	if !isCodeSite(body) {
		return ""
	}
	return codeImages[linuxFxVersion(body)]
}

// noRuntime says which runtimes there are, for a site that has none of them.
func noRuntime(body map[string]any) string {
	have := make([]string, 0, len(codeImages))
	for fx := range codeImages {
		have = append(have, strings.ToUpper(strings.SplitN(fx, "|", 2)[0])+"|"+strings.SplitN(fx, "|", 2)[1])
	}
	sort.Strings(have)
	return fmt.Sprintf("Nimbus does not run this site: its linuxFxVersion is %q, and the runtimes it has are %s.",
		siteFx(body), strings.Join(have, ", "))
}

// startupCommand is the site's appCommandLine, `az webapp config set
// --startup-file` and azurerm's app_command_line.
func startupCommand(body map[string]any) string {
	props, _ := body["properties"].(map[string]any)
	cfg, _ := props["siteConfig"].(map[string]any)
	return strings.TrimSpace(str(cfg["appCommandLine"]))
}

// codeSitePort is the PORT setting, else the image's own default. Microsoft:
// "PORT: for Linux apps, the port that the Python app listens to in the
// container", and the Python image's start-up banner names "App setting
// (PORT)" as what overrides its 8000. The engine passes it back as PORT.
func codeSitePort(body map[string]any, env map[string]string) int {
	if p, err := strconv.Atoi(strings.TrimSpace(env["PORT"])); err == nil && p > 0 && p < 65536 {
		return p
	}
	if strings.HasPrefix(linuxFxVersion(body), "python|") {
		return 8000
	}
	return 8080
}

// codeSiteEnv is the app settings, two of the variables App Service adds, and
// two switches.
//
// The image's tools report to Microsoft: Oryx, which writes the startup
// script, sends telemetry unless ORYX_DISABLE_TELEMETRY is true (Oryx's
// configuration page), and a diagnostics agent is started and run again every
// five minutes unless WEBSITE_USE_DIAGNOSTIC_SERVER is false (the image's
// init_container.sh). Both are off whatever the settings say, because Nimbus
// calls nothing real.
func (s *Server) codeSiteEnv(name string, body map[string]any) map[string]string {
	env := containerSiteEnv(body)
	env["WEBSITE_SITE_NAME"] = name
	env["WEBSITE_HOSTNAME"] = s.functionAppHostname(name)
	env["ORYX_DISABLE_TELEMETRY"] = "true"
	env["WEBSITE_USE_DIAGNOSTIC_SERVER"] = "false"
	return env
}

// siteDir holds everything a code site has on disk: one directory per
// deployment. Beside the function apps', so it
// is kept with --persist and goes with the process without.
func (s *Server) siteDir(resourceID string) string {
	return filepath.Join(s.functionRoot(), docker.SanitiseName(docker.Name("web", resourceID, "")))
}

// codeSiteImageTag is the image a site had until 2026-12-12, when its code was
// baked into one. Only ever removed now.
func codeSiteImageTag(id, name string) string { return docker.ImageTag("nimbus-web", id, name) }

// siteContext is the directory of one deployment: the code in site/, and
// beside it siteBuild if it is to be built.
func (s *Server) siteContext(resourceID, code string) string {
	return filepath.Join(s.siteDir(resourceID), code)
}

// notServing is a start that failed without the site failing. App Service
// creates and updates a site whether or not its container comes up: the
// hostname is what says so.
type notServing struct{ error }

// provisionCodeSite puts a code site's code in its volume and runs the site.
func provisionCodeSite(s *Server, t target, body map[string]any) error {
	image, code := codeImage(body), str(body[siteCode])
	// A deployment is carried out even for a site that is stopped, and for
	// one whose client asked for no restart.
	dep, _ := body[siteDeployment].(map[string]any)
	deploying := code != "" && dep["status"] == deployRunning && dep["id"] == code
	if image == "" {
		if !siteStopped(body) {
			s.stopSiteContainer(t.ID) // of the runtime it had before
		}
		return nil
	}
	if siteStopped(body) && !deploying {
		return nil
	}
	ctx, cancel := s.siteStart(t.ID, s.cfg.ClusterTimeout+buildTimeout)
	defer cancel()
	home, err := s.ensureSiteHome(ctx, t, body)
	if err != nil {
		return notServing{err}
	}
	env := s.codeSiteEnv(t.Name, body)
	svc := &run.Service{
		ResourceID:    t.ID,
		Name:          t.Name,
		Image:         image,
		ContainerPort: codeSitePort(body, env),
		Env:           env,
		Volumes:       map[string]string{home: "/home"},
		RestartOnExit: true,
		ExitIsFailure: true,
	}
	if cmd := startupCommand(body); cmd != "" {
		// One argument, however many words: the image's script joins what it
		// is given, and takes a single argument that is a file as a script.
		svc.Args = []string{cmd}
	}

	var failed error // the deployment, with the site going on as it was
	if code != "" {
		err := s.placeCode(ctx, t, body, home, code)
		switch {
		case err == nil:
			s.buildIsOver(t.ID, code)
		case !deploying || !isStepFailure(err):
			return notServing{err}
		default:
			failed = buildFailed{err}
		}
	}
	if siteStopped(body) || (deploying && dep["restart"] == false) {
		return failed
	}
	if failed != nil {
		if sameService(s.funcapps.Get(t.ID), svc) {
			return failed
		}
		if previous := str(dep["previous"]); previous != "" {
			if err := s.placeCode(ctx, t, body, home, previous); err != nil {
				return errors.Join(failed, notServing{err})
			}
		}
	}
	// Until the new one answers the hostname says the site is starting.
	s.funcapps.Forget(t.ID)
	if err := s.funcapps.Start(ctx, svc); err != nil {
		return errors.Join(failed, notServing{err})
	}
	return failed
}

// sameService reports that what is running was started as this one would be.
func sameService(running, want *run.Service) bool {
	return running != nil && running.Image == want.Image && running.ContainerPort == want.ContainerPort &&
		slices.Equal(running.Args, want.Args) && maps.Equal(running.Env, want.Env)
}

// buildIsOver has a deployment say that its app is starting, once built.
func (s *Server) buildIsOver(id, code string) {
	_ = s.store.Update(id, func(body map[string]any) error {
		dep, _ := body[siteDeployment].(map[string]any)
		if dep["id"] != code || dep["building"] != true {
			return errNoChange
		}
		dep["building"] = false
		return nil
	})
}

// settleCodeSite records how a start ended, for the site and for the
// deployment it was for, in one write: the site is Succeeded either way.
func (s *Server) settleCodeSite(t target, started map[string]any, err error) {
	var down notServing
	var build buildFailed
	reason := ""
	if errors.As(err, &down) {
		reason = down.Error()
	}
	ran, _ := started[siteDeployment].(map[string]any)
	_ = s.store.Update(t.ID, func(body map[string]any) error {
		props, _ := body["properties"].(map[string]any)
		if props == nil || props["provisioningState"] == stateDeleting {
			return errNoChange
		}
		props["provisioningState"] = "Succeeded"
		delete(props, "error")
		delete(body, siteNotServing)
		if reason != "" {
			body[siteNotServing] = reason
		}
		if dep, _ := body[siteDeployment].(map[string]any); dep != nil && dep["id"] == ran["id"] && dep["status"] == deployRunning {
			if errors.As(err, &build) {
				// The site goes on with what it had, and so does a restart.
				if body[siteCode] = dep["previous"]; body[siteCode] == nil {
					delete(body, siteCode)
				}
				dep["buildFailed"] = true
				endDeployment(dep, build.Error())
			} else {
				endDeployment(dep, reason)
			}
		}
		return nil
	})
}

// codeSiteDown is why a code site's hostname has nothing to answer with.
func codeSiteDown(body map[string]any) (code, message string) {
	props, _ := body["properties"].(map[string]any)
	switch {
	case codeImage(body) == "":
		return "RuntimeNotAvailable", noRuntime(body)
	case props["provisioningState"] == stateCreating:
		return "SiteStarting", "The web app is starting. Its container takes about half a minute, " +
			"and the first one of a runtime pulls the image."
	case str(body[siteNotServing]) != "":
		return "SiteNotServing", "The web app is not running: " + str(body[siteNotServing])
	}
	return "SiteNotServing", "The web app is not running. `az webapp restart` starts it."
}

// siteNamed finds a site by its name, which is its hostname and so is unique.
func (s *Server) siteNamed(name string) (*core.Resource, map[string]any) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeFunctionApp) && eq(r.Name, name) }) {
		var body map[string]any
		if json.Unmarshal(r.Body, &body) == nil {
			return r, body
		}
	}
	return nil, nil
}

// keepSiteFields carries what Nimbus keeps on a site over a client's write,
// which knows nothing of it and may send back an old reading.
func keepSiteFields(body, existing map[string]any) {
	for _, k := range []string{siteCode, siteDeployment, siteNotServing, siteHome} {
		delete(body, k)
		if v, ok := existing[k]; ok {
			body[k] = v
		}
	}
	startAfterDeploy(body)
}

// startAfterDeploy is for a change made to a site while a deployment that asked
// for no restart is under way: the change does ask for one.
func startAfterDeploy(body map[string]any) {
	if dep, _ := body[siteDeployment].(map[string]any); dep != nil {
		delete(dep, "restart")
	}
}

// removeSiteLeftovers removes what a shutdown's walk of the registry misses:
// the stopped container of an app that could not start, and the image of a
// function app.
func (s *Server) removeSiteLeftovers(ctx context.Context) {
	for _, id := range s.funcapps.Leftovers(ctx, s.store.OwnedBy("azure")) {
		if t, ok := parseTarget(id); ok {
			_ = s.docker.RemoveImage(ctx, docker.ImageTag("nimbus-fnapp", id, t.Name))
		}
	}
}
