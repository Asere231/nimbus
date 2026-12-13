package azure

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Asere231/nimbus/internal/engines/run"
)

// Building a code web app as it is deployed (2026-12-12): what App Service
// does when SCM_DO_BUILD_DURING_DEPLOYMENT is set, which `az webapp up` sets.
//
// The steps are Microsoft's, from its Python, Node and .NET configuration
// pages (read 2026-12-12):
//
//   - Python: PRE_BUILD_COMMAND; pip install -r requirements.txt, or
//     pip install . with a setup.py; manage.py collectstatic unless
//     DISABLE_COLLECTSTATIC; POST_BUILD_COMMAND. Into a virtual environment
//     called antenv, which the runtime's image looks for.
//   - Node: PRE_BUILD_COMMAND; npm install; npm run build and npm run
//     build:azure where there are such scripts; POST_BUILD_COMMAND.
//   - .NET: PRE_BUILD_COMMAND; dotnet restore and dotnet publish;
//     POST_BUILD_COMMAND.
//
// What differs is where the packages come from. Nimbus calls nothing real, so
// the container that builds has no network at all, and installs only what is
// in the packages directory: ~/.nimbus/packages, which somebody fills once
// while online (docs/TROUBLESHOOTING.md has the commands). A package that is
// not there fails the deployment, and the tool's own message names it.

// dotnetBuildImage is where a .NET app is built. The runtime's image has no
// SDK in it, where Python's has pip and Node's has npm.
const dotnetBuildImage = "mcr.microsoft.com/dotnet/sdk:8.0"

// packageKinds are the directories under the packages directory.
var packageKinds = []string{"pip", "npm", "nuget"}

// wantsBuild reports SCM_DO_BUILD_DURING_DEPLOYMENT.
func wantsBuild(body map[string]any) bool {
	return settingIsOn(containerSiteEnv(body), "SCM_DO_BUILD_DURING_DEPLOYMENT")
}

// refuseBuild names a package manager that Nimbus does not run. Which one
// App Service picks is Microsoft's: a requirements.txt comes first, a
// pyproject.toml is uv's with a uv.lock and Poetry's without.
func refuseBuild(dir string, body map[string]any) error {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	tool, instead := "", ""
	switch {
	case strings.HasPrefix(linuxFxVersion(body), "python|") && !has("requirements.txt") && has("pyproject.toml"):
		tool, instead = "Poetry", "Put a requirements.txt beside the pyproject.toml, and pip is used."
		if has("uv.lock") {
			tool = "uv"
		}
	case strings.HasPrefix(linuxFxVersion(body), "node|") && has("yarn.lock"):
		tool, instead = "Yarn", "Leave the yarn.lock out, and npm is used."
	}
	if tool == "" {
		return nil
	}
	return fmt.Errorf("this app is built with %s, and Nimbus builds with pip, npm and dotnet only. %s", tool, instead)
}

// prepareBuild gives a step what a build needs, and returns its script.
func (s *Server) prepareBuild(step *run.Step, body map[string]any) (string, error) {
	if s.cfg.PackagesDir != "" {
		for _, kind := range packageKinds {
			// Made here: docker would make a missing one, and as root.
			if err := os.MkdirAll(filepath.Join(s.cfg.PackagesDir, kind), 0o755); err != nil {
				return "", err
			}
		}
		step.VolumesRO[s.cfg.PackagesDir] = stepPackages
	}
	script := ""
	tool := map[string]string{}
	switch fx := linuxFxVersion(body); {
	case strings.HasPrefix(fx, "python|"):
		// In the environment, so a command of the site's own is offline too.
		tool = map[string]string{"PIP_NO_INDEX": "1", "PIP_FIND_LINKS": stepPackages + "/pip", "PIP_DISABLE_PIP_VERSION_CHECK": "1"}
		script = pythonBuild
	case strings.HasPrefix(fx, "node|"):
		tool = map[string]string{"npm_config_offline": "true", "npm_config_cache": "/tmp/npm", "npm_config_audit": "false",
			"npm_config_fund": "false", "npm_config_update_notifier": "false"}
		script = nodeBuild
	default:
		step.Image = dotnetBuildImage
		tool = map[string]string{"HOME": "/tmp", "DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1"}
		script = dotnetBuild
	}
	for k, v := range tool {
		step.Env[k] = v
	}
	return siteCommand("PRE_BUILD") + script + siteCommand("POST_BUILD"), nil
}

// siteCommand runs a command of the site's own: "PRE_BUILD_COMMAND" is one, and
// "PRE_BUILD_SCRIPT_PATH" a script in the app.
func siteCommand(when string) string {
	return `if [ -n "$` + when + `_COMMAND" ]; then bash -ec "$` + when + `_COMMAND"
elif [ -n "$` + when + `_SCRIPT_PATH" ]; then bash -e "$` + when + `_SCRIPT_PATH"; fi
`
}

const pythonBuild = `
python -m venv --copies antenv
. antenv/bin/activate
if [ -f requirements.txt ]; then pip install -r requirements.txt
elif [ -f setup.py ]; then pip install .
else echo "Could not find setup.py or requirements.txt; Not running pip install."; fi
if [ -f manage.py ]; then case "$DISABLE_COLLECTSTATIC" in 1|true|True|TRUE) ;; *) python manage.py collectstatic --noinput;; esac; fi
`

// npm writes to its cache, and the packages are mounted read-only.
const nodeBuild = `
mkdir -p /tmp/npm; cp -R ` + stepPackages + `/npm/. /tmp/npm/ 2>/dev/null || true
if [ -f package.json ]; then
  npm install
  npm run build --if-present
  npm run build:azure --if-present
fi
`

// PROJECT names the project to publish, as on App Service. Without it the one
// at the top is taken, or the first web project there is.
const dotnetBuild = `
project="$PROJECT"
[ -n "$project" ] || project=$(ls *.csproj *.fsproj *.vbproj 2>/dev/null | head -1)
[ -n "$project" ] || project=$(grep -rl --include='*.*proj' Microsoft.NET.Sdk.Web . | sort | head -1)
[ -n "$project" ] || { echo "There is no .NET project in the zip to build."; exit 1; }
dotnet publish "$project" -c Release -o /tmp/published -p:RestoreSources=` + stepPackages + `/nuget
app=/tmp/published
`
