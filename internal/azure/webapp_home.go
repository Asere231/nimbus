package azure

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/run"
)

// A site's /home (2026-12-12).
//
// App Service mounts a network share at /home, and it is all of a Linux site
// that stays: "any changes you make outside [/home] ... don't persist beyond
// an app restart". Here it is one docker volume per site. A code site always
// has it. A container site has it when WEBSITES_ENABLE_APP_SERVICE_STORAGE is
// true, "By default, persistent storage is disabled on Linux custom
// containers" (both Microsoft's configure pages, read 2026-12-12).
//
// The volume is kept over a deploy, a restart and a stop. It goes when the
// site does, or when a Nimbus without --persist stops.
//
// A volume and not a directory of the host's, because containers run as root
// and write to it: files of root's are what once made a Lambda impossible to
// deploy twice (see /var/task in internal/engines/funcs).
//
// Code is put in /home/site/wwwroot by a container that does only that,
// before the site is started: see placeScript.

const (
	// siteHome is on a site whose volume is its own. A site new to its
	// name may find a volume that a killed Nimbus left, with another
	// site's files in it, so the volume is removed before the first use.
	siteHome = "nimbusHome"
	// siteBuild is the file beside a deployment's code that asks for a build.
	siteBuild = "build"

	// Where the container that places the code has things.
	stepHome, stepCode, stepPackages = "/nimbus/home", "/nimbus/code", "/nimbus/packages"

	// buildTimeout is for a build, on top of what a start may take.
	buildTimeout = 10 * time.Minute
)

// homeVolume is the name of a site's volume, derived so that it is found
// again by a Nimbus that did not make it.
func homeVolume(siteID string) string {
	return docker.Name("nimbus-home", siteID, siteID[strings.LastIndex(siteID, "/")+1:])
}

// settingIsOn reads an app setting that is a switch.
func settingIsOn(env map[string]string, name string) bool {
	for k, v := range env {
		if strings.EqualFold(k, name) {
			v = strings.TrimSpace(v)
			return v == "1" || strings.EqualFold(v, "true")
		}
	}
	return false
}

// ensureSiteHome returns a site's volume, empty if it has not had one.
func (s *Server) ensureSiteHome(ctx context.Context, t target, body map[string]any) (string, error) {
	name := homeVolume(t.ID)
	if body[siteHome] == true {
		return name, nil
	}
	s.stopSiteContainer(t.ID)
	if err := s.docker.RemoveVolume(ctx, name); err != nil {
		return "", fmt.Errorf("making room for the site's /home: %w", err)
	}
	// Until 2026-12-12 each deploy was an image.
	_ = s.docker.RemoveImage(ctx, codeSiteImageTag(t.ID, t.Name))
	body[siteHome] = true
	return name, s.store.Update(t.ID, func(b map[string]any) error {
		b[siteHome] = true
		return nil
	})
}

// removeSiteHomes is for a shutdown that keeps nothing.
func (s *Server) removeSiteHomes(ctx context.Context) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeFunctionApp) }) {
		if appBody(r)[siteHome] == true {
			_ = s.docker.RemoveVolume(ctx, homeVolume(r.ID))
		}
	}
}

// placeCode puts one deployment's code in a site's volume, built if it asks
// for that. A volume that has it already is left as it is, so this is done
// before every start, and finishes what a killed Nimbus began.
func (s *Server) placeCode(ctx context.Context, t target, body map[string]any, home, code string) error {
	dir := s.siteContext(t.ID, code)
	site := filepath.Join(dir, "site")
	if _, err := os.Stat(site); err != nil {
		return fmt.Errorf("the code deployed to it is not on disk any more; deploy it again: %w", err)
	}
	step := run.Step{
		ResourceID: t.ID, Name: t.Name, Image: codeImage(body),
		Env:       containerSiteEnv(body),
		Volumes:   map[string]string{home: stepHome},
		VolumesRO: map[string]string{site: stepCode},
	}
	build := ""
	if _, err := os.Stat(filepath.Join(dir, siteBuild)); err == nil {
		if build, err = s.prepareBuild(&step, body); err != nil {
			return err
		}
	}
	step.Command = []string{"bash", "-c", placeScript(build), "place", code}
	return s.funcapps.RunStep(ctx, step)
}

// placeScript is what the container that places the code runs. $1 is the
// deployment.
//
// The app is put together in the container's own /home/site/wwwroot, because a
// Python virtual environment has the path it was made at written into it, and
// only then copied into the volume and put in the old one's place. So a build
// that fails leaves the site as it was, and so does a container killed at any
// point before the last line but one: the marker is written last, and without
// it the whole of this is done again.
func placeScript(build string) string {
	return `set -e
home=` + stepHome + `/site
mkdir -p $home ` + stepHome + `/LogFiles
[ "$(cat $home/.nimbus-deployment 2>/dev/null)" != "$1" ] || exit 0
app=` + wwwroot + `
rm -rf $app; mkdir -p $app; cd $app
cp -dR --preserve=mode,timestamps,links ` + stepCode + `/. .
` + build + `
cd /
rm -rf $home/.new $home/.old
cp -dR --preserve=mode,timestamps,links $app $home/.new
[ ! -e $home/wwwroot ] || mv $home/wwwroot $home/.old
mv $home/.new $home/wwwroot
printf %s "$1" > $home/.nimbus-deployment
rm -rf $home/.old
`
}

// buildFailed is a deployment that was not carried out: the site goes on with
// the code it had.
type buildFailed struct{ error }

func (b buildFailed) Error() string { return "The build failed: " + b.error.Error() }
func (b buildFailed) Unwrap() error { return b.error }

// isStepFailure tells a step that ran and failed from one that was called off
// or could not be run.
func isStepFailure(err error) bool {
	var failed *run.StepFailed
	return errors.As(err, &failed)
}
