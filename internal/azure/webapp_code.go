package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
// image, passes the startup command, and says which port.
//
// Measured 2026-12-12 on Apple silicon, with no network at all: each of the
// three starts in about 25 s with the welcome page and 35 s with code, and
// uses 45 to 105 MB. The images exist for amd64 only, so a Mac emulates them.
//
// What differs from Azure, each for the offline rule:
//
//   - Nothing is installed at deploy. Azure does not either unless
//     SCM_DO_BUILD_DURING_DEPLOYMENT is set ("By default, the deployment
//     engine assumes that a ZIP package is ready to run as-is", Microsoft's
//     deploy-zip page, read 2026-12-12); with it set the deploy is refused.
//   - The image's calls home are turned off: see codeSiteEnv.
//
// And one for simplicity: the code is baked into an image per deploy, so a
// file the app writes is gone at the next deploy or restart. On Azure /home
// is shared storage and keeps it.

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
// deployment, each a docker build context. Beside the function apps', so it
// is kept with --persist and goes with the process without.
func (s *Server) siteDir(resourceID string) string {
	return filepath.Join(s.functionRoot(), docker.SanitiseName(docker.Name("web", resourceID, "")))
}

// codeSiteImageTag is the image built for one site, replaced by each deploy.
func codeSiteImageTag(id, name string) string { return docker.ImageTag("nimbus-web", id, name) }

// siteContext is the build context of one deployment: the Dockerfile, and the
// code in site/. The code is a directory down so that a Dockerfile or a
// .dockerignore in somebody's zip is only a file of theirs.
func (s *Server) siteContext(resourceID, code string) string {
	if code == "" {
		code = "none"
	}
	return filepath.Join(s.siteDir(resourceID), code)
}

// writeSiteDockerfile bakes site/ into the runtime's image. LF endings on
// every platform, as writeFunctionDockerfile explains.
func writeSiteDockerfile(dir, image string) error {
	return os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(
		"# Generated by Nimbus.\nFROM "+image+"\nCOPY site/ "+wwwroot+"/\n"), 0o644)
}

// notServing is a start that failed without the site failing. App Service
// creates and updates a site whether or not its container comes up: the
// hostname is what says so.
type notServing struct{ error }

// provisionCodeSite builds a code site's image and runs it.
func provisionCodeSite(s *Server, t target, body map[string]any) error {
	image := codeImage(body)
	if siteStopped(body) {
		return nil
	}
	if image == "" {
		s.stopSiteContainer(t.ID) // of the runtime it had before
		return nil
	}
	// Until the new one answers the hostname says the site is starting.
	s.funcapps.Forget(t.ID)
	code := str(body[siteCode])
	dir := s.siteContext(t.ID, code)
	site := filepath.Join(dir, "site")
	if code == "" {
		if err := os.MkdirAll(site, 0o755); err != nil {
			return notServing{err}
		}
	} else if _, err := os.Stat(site); err != nil {
		return notServing{fmt.Errorf("the code deployed to it is not on disk any more; deploy it again: %w", err)}
	}
	if err := writeSiteDockerfile(dir, image); err != nil {
		return notServing{err}
	}
	env := s.codeSiteEnv(t.Name, body)
	svc := &run.Service{
		ResourceID:    t.ID,
		Name:          t.Name,
		Image:         codeSiteImageTag(t.ID, t.Name),
		BuildDir:      dir,
		BuildBase:     image,
		ContainerPort: codeSitePort(body, env),
		Env:           env,
		RestartOnExit: true,
		ExitIsFailure: true,
	}
	if cmd := startupCommand(body); cmd != "" {
		// One argument, however many words: the image's script joins what it
		// is given, and takes a single argument that is a file as a script.
		svc.Args = []string{cmd}
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ClusterTimeout)
	defer cancel()
	if err := s.funcapps.Start(ctx, svc); err != nil {
		return notServing{err}
	}
	return nil
}

// settleCodeSite records how a start ended, for the site and for the
// deployment it was for, in one write: the site is Succeeded either way.
func (s *Server) settleCodeSite(t target, started map[string]any, err error) {
	var down notServing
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
			endDeployment(dep, reason)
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
	for _, k := range []string{siteCode, siteDeployment, siteNotServing} {
		delete(body, k)
		if v, ok := existing[k]; ok {
			body[k] = v
		}
	}
}

// removeSiteLeftovers removes what a shutdown's walk of the registry misses:
// the stopped container and the image of an app that could not start.
func (s *Server) removeSiteLeftovers(ctx context.Context) {
	for _, id := range s.funcapps.Leftovers(ctx, s.store.OwnedBy("azure")) {
		if t, ok := parseTarget(id); ok {
			_ = s.docker.RemoveImage(ctx, codeSiteImageTag(id, t.Name))
			_ = s.docker.RemoveImage(ctx, docker.ImageTag("nimbus-fnapp", id, t.Name))
		}
	}
}
