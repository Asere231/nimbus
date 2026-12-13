package azure

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/funcs"
)

// Deploying to a code web app, on its deployment (Kudu) site.
//
// Three clients, measured 2026-12-12 (az 2.90.0 and azurerm 4.81.0):
//
//   - `az webapp deploy --type zip` POSTs /api/publish?type=zip, takes 200 or
//     202, then reads /api/deployments/latest for an id and polls ARM's
//     .../sites/{n}/deploymentStatus/{id} until it says RuntimeSuccessful or
//     RuntimeFailed;
//   - `az webapp deployment source config-zip` POSTs /api/zipdeploy?isAsync=
//     true, wants 202, and polls /api/deployments/latest until status is 4;
//   - azurerm's zip_deploy_file asks GET /deployments whether the site is
//     ready, then POSTs /api/publish?type=zip.
//
// With SCM_DO_BUILD_DURING_DEPLOYMENT the code is built first, in
// webapp_build.go. A build that fails ends the deployment, and the site goes on
// with the code it had.
//
// A POST that is not async answers when the new code is running, or failed
// to: 500 with what it printed last. Azure answers once the files are in
// place and lets the runtime status say the rest; waiting is what lets a
// Terraform apply end with the app up, and fail if it is not.

// A deployment's status on the site's record.
const (
	deployRunning = "running"
	deployDone    = "succeeded"
	deployFailed  = "failed"
)

func endDeployment(dep map[string]any, reason string) {
	dep["status"], dep["ended"] = deployDone, time.Now().UTC().Format(time.RFC3339)
	if reason != "" {
		dep["status"], dep["reason"] = deployFailed, reason
	}
}

// serveCodeScm answers a code site's deployment site.
func (s *Server) serveCodeScm(w http.ResponseWriter, r *http.Request, id, name string, body map[string]any) string {
	dep, _ := body[siteDeployment].(map[string]any)
	p := strings.ToLower(strings.TrimSuffix(r.URL.Path, "/"))
	deployment := strings.TrimPrefix(strings.TrimPrefix(p, "/api"), "/deployments")
	switch {
	case r.Method == http.MethodPost && (p == "/api/publish" || p == "/api/zipdeploy"):
		return s.deployCode(w, r, id, name, body, p == "/api/publish")
	case r.Method == http.MethodGet && deployment == "":
		list := []any{}
		if dep != nil {
			list = append(list, kuduDeployment(dep))
		}
		writeJSON(w, 200, list)
		return ""
	case r.Method == http.MethodGet && dep != nil && (deployment == "/latest" || deployment == "/"+str(dep["id"])):
		writeJSON(w, 200, kuduDeployment(dep))
		return ""
	}
	return scmNotFound(w, r, name)
}

// kuduDeployment is the record in Kudu's shape. Its statuses: 2 deploying, 3
// failed, 4 success, which are the three az acts on.
func kuduDeployment(dep map[string]any) map[string]any {
	status, text := 2, ""
	switch dep["status"] {
	case deployDone:
		status = 4
	case deployFailed:
		status, text = 3, str(dep["reason"])
	}
	return map[string]any{
		"id": dep["id"], "status": status, "status_text": text,
		"complete": status != 2, "active": status == 4,
		"deployer": "Nimbus", "message": "deployed by Nimbus", "progress": "",
		"received_time": dep["received"], "start_time": dep["received"], "end_time": dep["ended"],
	}
}

// deploymentStatus answers ARM's GET .../sites/{n}/deploymentStatus/{id}. az
// reads every field here, the counts with int(), so none may be missing.
func (s *Server) deploymentStatus(w http.ResponseWriter, t target) string {
	res, err := s.store.Get(t.ParentID)
	if err == nil {
		_, body := s.siteNamed(res.Name)
		if dep, _ := body[siteDeployment].(map[string]any); dep != nil && eq(str(dep["id"]), t.Name) {
			p := map[string]any{
				"deploymentId": dep["id"], "status": "RuntimeStarting",
				"numberOfInstancesInProgress": 1, "numberOfInstancesSuccessful": 0, "numberOfInstancesFailed": 0,
				"failedInstancesLogs": []any{}, "errors": []any{},
			}
			switch dep["status"] {
			case deployRunning:
				if dep["building"] == true {
					p["status"], p["numberOfInstancesInProgress"] = "BuildInProgress", 0
				}
			case deployDone:
				p["status"], p["numberOfInstancesInProgress"], p["numberOfInstancesSuccessful"] = "RuntimeSuccessful", 0, 1
			case deployFailed:
				p["status"], p["numberOfInstancesInProgress"], p["numberOfInstancesFailed"] = "RuntimeFailed", 0, 1
				p["errors"] = []any{map[string]any{"extendedCode": "ContainerFailedToStart", "message": dep["reason"]}}
				if dep["buildFailed"] == true {
					p["status"], p["numberOfInstancesFailed"] = "BuildFailed", 0
					p["errors"] = []any{map[string]any{"extendedCode": "BuildFailed", "message": dep["reason"]}}
				}
			}
			writeJSON(w, 200, map[string]any{"id": t.ID, "name": t.Name, "type": t.Type, "properties": p})
			return ""
		}
	}
	writeError(w, 404, "ResourceNotFound", "The Resource '%s' was not found.", t.ID)
	return "no such deployment"
}

// refuseDeploy says why an archive cannot be taken, before it is read.
func refuseDeploy(r *http.Request, body map[string]any, publish bool) (code, message string) {
	if codeImage(body) == "" {
		return "RuntimeNotAvailable", noRuntime(body)
	}
	q := r.URL.Query()
	if kind := strings.ToLower(q.Get("type")); publish && kind != "zip" {
		if kind == "" {
			return "BadRequest", "/api/publish needs type=zip: the kind of artifact was not given."
		}
		return "UnsupportedArtifact", fmt.Sprintf("Nimbus deploys a zip, and not type=%s.", kind)
	}
	if to := q.Get("path"); to != "" && path.Clean("/"+to) != wwwroot {
		return "UnsupportedPath", fmt.Sprintf("Nimbus unpacks a zip into %s, and not into %s.", wwwroot, to)
	}
	return "", ""
}

// deployCode takes a zip and runs it.
func (s *Server) deployCode(w http.ResponseWriter, r *http.Request, id, name string, body map[string]any, publish bool) string {
	if code, msg := refuseDeploy(r, body, publish); code != "" {
		writeError(w, 400, code, "%s", msg)
		return "deploy to " + name + ": " + msg
	}
	turn := s.siteTurns.of(id)
	if !turn.deploy.TryLock() {
		writeError(w, 409, "DeploymentInProgress", "Another deployment of %s is in progress.", name)
		return "deploy to " + name + ": another is in progress"
	}
	release := turn.deploy.Unlock
	defer func() {
		if release != nil {
			release()
		}
	}()

	archive, err := io.ReadAll(io.LimitReader(r.Body, maxDeployZip+1))
	if err == nil && len(archive) > maxDeployZip {
		err = fmt.Errorf("it is larger than %d MB", maxDeployZip>>20)
	}
	if err == nil && len(archive) == 0 {
		err = fmt.Errorf("it is empty")
	}
	// Into a directory of its own, so the code the site has is untouched
	// until the site's record names the new one.
	dep := strings.ReplaceAll(newUUID(), "-", "")
	dir := s.siteContext(id, dep)
	if err == nil {
		if err = os.MkdirAll(filepath.Join(dir, "site"), 0o755); err == nil {
			err = funcs.Unpack(archive, filepath.Join(dir, "site"))
		}
	}
	build := wantsBuild(body)
	if err == nil && build {
		if err = refuseBuild(filepath.Join(dir, "site"), body); err == nil {
			// On disk with the code, so it is built again the same way
			// whenever it has to be put in the volume again.
			err = os.WriteFile(filepath.Join(dir, siteBuild), nil, 0o644)
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		writeError(w, 400, "BadRequest", "the deployment zip cannot be used: %v", err)
		return "deploy to " + name + ": " + err.Error()
	}

	q := r.URL.Query()
	// A stopped site goes the same way and is not started: see
	// provisionCodeSite.
	start := !strings.EqualFold(q.Get("restart"), "false")
	err = s.store.Update(id, func(body map[string]any) error {
		props, _ := body["properties"].(map[string]any)
		if props == nil || props["provisioningState"] == stateDeleting {
			return fmt.Errorf("the site is being deleted")
		}
		rec := map[string]any{"id": dep, "status": deployRunning, "received": time.Now().UTC().Format(time.RFC3339)}
		rec["building"], rec["previous"] = build, body[siteCode]
		if !start {
			rec["restart"] = false
		}
		props["provisioningState"] = stateCreating
		body[siteCode], body[siteDeployment] = dep, rec
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(dir)
		writeError(w, 404, "ResourceNotFound", "%v", err)
		return "deploy to " + name + ": " + err.Error()
	}

	finish := func() (reason string) {
		s.runSite(id)
		reason = s.awaitDeployment(id, dep)
		s.pruneDeployments(id)
		return reason
	}
	if strings.EqualFold(q.Get("isAsync"), "true") || strings.EqualFold(q.Get("async"), "true") {
		unlock := release
		release = nil
		s.provisions.Add(1)
		go func() {
			defer s.provisions.Done()
			defer unlock()
			if reason := finish(); reason != "" {
				log.Printf("nimbus: the deployment of %s failed: %s", name, reason)
			}
		}()
		w.WriteHeader(202)
		return "deploy to " + name + ": accepted"
	}
	if reason := finish(); reason != "" {
		if _, body := s.siteNamed(name); body[siteCode] == dep {
			reason = "The code is deployed and the app did not start. " + reason
		}
		writeError(w, 500, "DeploymentFailed", "%s", reason)
		return "deploy to " + name + ": " + reason
	}
	w.WriteHeader(200)
	return "deploy to " + name + ": running"
}

// runSite starts a site from its saved record and returns when that is over.
func (s *Server) runSite(id string) {
	res, err := s.store.Get(id)
	if err != nil {
		return
	}
	t, ok := parseTarget(res.ID)
	_, body := s.siteNamed(res.Name)
	if ok && body != nil {
		s.provision(s.hookFor(typeFunctionApp), t, body, s.ops.start(id))
	}
}

// awaitDeployment returns why a deployment failed, or "". It waits because a
// change of settings during the deployment starts the site again, with this
// code, and it is that start which settles it.
func (s *Server) awaitDeployment(id, dep string) string {
	for end := time.Now().Add(s.cfg.ClusterTimeout + buildTimeout); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		res, err := s.store.Get(id)
		if err != nil {
			return "the site was deleted"
		}
		_, body := s.siteNamed(res.Name)
		rec, _ := body[siteDeployment].(map[string]any)
		if rec["id"] != dep || rec["status"] != deployRunning {
			return str(rec["reason"])
		}
	}
	return "it did not finish starting in time"
}

// pruneDeployments removes the code of every deployment but the current one,
// with whatever a killed one left. Called with the site's deploy lock held,
// so nothing is being unpacked.
func (s *Server) pruneDeployments(id string) {
	res, err := s.store.Get(id)
	if err != nil {
		return
	}
	dirs, _ := os.ReadDir(s.siteDir(id))
	for _, d := range dirs {
		if d.Name() != str(appBody(res)[siteCode]) {
			_ = os.RemoveAll(filepath.Join(s.siteDir(id), d.Name()))
		}
	}
}

// refuseSiteExtension answers PUT .../sites/{n}/extensions/{onedeploy,...},
// which is how `az webapp deploy --src-url` has Azure fetch a package. Stored
// like any unknown type it would read as a deployment that had been made.
func refuseSiteExtension(s *Server, t target, body, existing map[string]any) *armError {
	return &armError{400, "UnsupportedDeployment", fmt.Sprintf(
		"Nimbus does not deploy through sites/extensions/%s: it fetches nothing from a URL. "+
			"Deploy a local zip instead: az webapp deploy --type zip --src-path app.zip.", t.Name)}
}
