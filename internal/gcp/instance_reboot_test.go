package gcp

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// A boot AFTER the first reads the instance's CURRENT metadata.
//
// Measured on 2026-12-10 before this existed: `gcloud compute instances
// add-metadata --metadata startup-script=...` changed the value, the
// metadata SERVER answered the new script (it reads the store on every
// request), and a stop/start re-ran the ORIGINAL one -- because the script
// is baked into container env at `docker run`, a container's environment
// cannot be changed, and Resume is `docker start` of the same container.
// Two sources of truth disagreeing with nothing failing. A changed
// `nimbus-image` was worse: it never took effect at all, not even across a
// stop/start, because Resume does not look at the image.
//
// Google's Linux startup-script page (read 2026-12-10) puts
// `startup-script` in an order-of-execution table as running "First during
// each boot after the initial boot", and says the guest agent "reads the
// script content or URL from the instance's metadata and initiates
// execution" -- so the current script at each boot is GCE's behaviour, not
// a convenience. `nimbus-image` is Nimbus's own key, so "takes effect at
// the next boot" is Nimbus's choice.

func stopAndStart(t *testing.T, s *Server, verb string) {
	t.Helper()
	if verb == "start" {
		must(t, s, "POST", zonePath+"/instances/web/stop", "")
		waitForInstanceStatus(t, s, "web", "TERMINATED")
	}
	must(t, s, "POST", zonePath+"/instances/web/"+verb, "")
	waitForInstanceStatus(t, s, "web", "RUNNING")
}

func setStartupScript(t *testing.T, s *Server, script string) {
	t.Helper()
	fp, _ := metadataOf(t, s)
	must(t, s, "POST", zonePath+"/instances/web/setMetadata",
		setMetadataBody(fp, map[string]string{"startup-script": script}))
}

// execScripts decodes every boot script the engine exec'd into a container
// since the mark. The command carries the script base64-encoded, for the
// same reason the create does -- it is whatever somebody wrote -- so the
// test decodes what was really sent rather than matching plain text, which
// would pass against a command that sent nothing.
func execScripts(t *testing.T, f *docker.Fake, from int) string {
	t.Helper()
	var out []string
	for _, call := range f.Calls[from:] {
		if !strings.HasPrefix(call, "exec ") {
			continue
		}
		for _, line := range strings.Split(call, "\n") {
			i := strings.Index(line, `printf '%s' "`)
			if i < 0 {
				continue
			}
			rest := line[i+len(`printf '%s' "`):]
			j := strings.Index(rest, `"`)
			if j < 0 {
				continue
			}
			raw, err := base64.StdEncoding.DecodeString(rest[:j])
			if err != nil {
				t.Fatalf("the exec'd script is not base64: %q", rest[:j])
			}
			out = append(out, string(raw))
		}
	}
	return strings.Join(out, "\n")
}

func TestABootAfterTheFirstRunsTheCurrentScriptAndNotTheOldOne(t *testing.T) {
	s, f := instanceServer(t)
	runInstance(t, s)

	const oldScript = "echo hello > /var/log/nimbus-startup.log"
	if _, items := metadataOf(t, s); !strings.Contains(items["startup-script"], "hello") {
		t.Fatalf("the fixture should start with the old script: %v", items)
	}
	setStartupScript(t, s, "echo NEWSCRIPT")

	for _, verb := range []string{"start", "reset"} {
		mark := len(f.Calls)
		stopAndStart(t, s, verb)

		ran := execScripts(t, f, mark)
		if ran == "" {
			t.Fatalf("%s ran no boot script at all; calls: %v", verb, f.Calls[mark:])
		}
		// The NEW script runs.
		if !strings.Contains(ran, "echo NEWSCRIPT") {
			t.Errorf("%s did not run the NEW script; what ran was %q", verb, ran)
		}
		// And the OLD one does not, which is the half that makes this a
		// fix rather than an addition.
		if strings.Contains(ran, oldScript) {
			t.Errorf("%s re-ran the OLD script; what ran was %q", verb, ran)
		}
		// The engine writes it to the path boot.go names, so the
		// bootstrap and the restart cannot drift apart.
		if !strings.Contains(strings.Join(f.Calls[mark:], "\n"), vm.BootScriptPath) {
			t.Errorf("%s did not write %s", verb, vm.BootScriptPath)
		}
	}
}

// The container is NOT replaced when only the script changed: Resume is
// deliberately not Start, so an ordinary stop/start keeps the instance's
// filesystem. A replacement would be data loss for a change that does not
// need one.
func TestAChangedScriptKeepsTheSameContainer(t *testing.T) {
	s, f := instanceServer(t)
	runInstance(t, s)
	before := str(must(t, s, "GET", zonePath+"/instances/web", "")["nimbusContainer"])

	setStartupScript(t, s, "echo NEWSCRIPT")
	mark := len(f.Calls)
	stopAndStart(t, s, "start")

	after := str(must(t, s, "GET", zonePath+"/instances/web", "")["nimbusContainer"])
	if after != before {
		t.Errorf("the container was replaced for a script change: %q then %q", before, after)
	}

	// The NAME cannot show this on its own: it is derived from the
	// resource id, so a replacement reuses it and the field looks
	// unchanged either way. An injection that replaced the container on
	// EVERY boot passed an earlier version of this test for exactly that
	// reason. What distinguishes them is the calls: a resume is a `start`,
	// a replacement is a `remove` and a fresh `run`.
	boot := strings.Join(f.Calls[mark:], "\n")
	if strings.Contains(boot, "remove ") || strings.Contains(boot, "run ") {
		t.Errorf("a script-only boot removed and re-ran the container, losing its filesystem:\n%s", boot)
	}
	if !strings.Contains(boot, "start ") {
		t.Errorf("a script-only boot did not start the existing container:\n%s", boot)
	}
}

// A changed nimbus-image DOES replace the container, which is the only way
// a different image can take effect -- and it is why the replacement is
// kept to that case.
func TestAChangedImageReplacesTheContainerAtTheNextBoot(t *testing.T) {
	s, f := instanceServer(t)
	f.Images["nginx:alpine"] = true
	runInstance(t, s)

	fp, items := metadataOf(t, s)
	items[instanceImageKey] = "nginx:alpine"
	must(t, s, "POST", zonePath+"/instances/web/setMetadata", setMetadataBody(fp, items))

	// Still the old image while it is running: the change is a BOOT-time
	// one, as a new boot disk would be.
	if opts, ok := f.LastRunOptionsFor(str(must(t, s, "GET", zonePath+"/instances/web", "")["nimbusContainer"])); ok {
		if opts.Image == "nginx:alpine" {
			t.Error("the image changed without a boot")
		}
	}

	stopAndStart(t, s, "start")
	inst := must(t, s, "GET", zonePath+"/instances/web", "")
	opts, ok := f.LastRunOptionsFor(str(inst["nimbusContainer"]))
	if !ok {
		t.Fatalf("no container was run for %v", inst["nimbusContainer"])
	}
	if opts.Image != "nginx:alpine" {
		t.Errorf("after a boot the image is %q, want nginx:alpine", opts.Image)
	}
	if str(inst["status"]) != "RUNNING" {
		t.Errorf("status = %v, want RUNNING", inst["status"])
	}
}
