package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
)

// request sends one with the query written in the path.
func request(t *testing.T, s *Server, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw := []byte{}
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(raw)))
	return rec
}

func doPath(t *testing.T, s *Server, method, path string, body any) (int, map[string]any) {
	t.Helper()
	rec, out := request(t, s, method, path, body), map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// powerOf reads a VM's power state the way az and azurerm do: out of the
// instance view, from the one status whose code begins PowerState/.
func powerOf(t *testing.T, s *Server, id string) string {
	t.Helper()
	code, got := doPath(t, s, "GET", id+"?$expand=instanceView&api-version=2024-11-01", nil)
	if code != 200 {
		t.Fatalf("GET with the instance view = %d", code)
	}
	list, _ := objAt(got, "properties", "instanceView")["statuses"].([]any)
	for _, e := range list {
		if c := str(e.(map[string]any)["code"]); strings.HasPrefix(c, "PowerState/") {
			return strings.TrimPrefix(c, "PowerState/")
		}
	}
	return ""
}

func vmContainers(f *docker.Fake) (up, all int, names []string) {
	for _, c := range f.Containers() {
		if c.Labels[docker.LabelRole] != "instance" {
			continue
		}
		all++
		if c.Running {
			up++
		}
		names = append(names, c.Name)
	}
	return up, all, names
}

// verb asks for one and waits for the operation it was answered with.
func (s *Server) testVerb(t *testing.T, id, verb string) {
	t.Helper()
	rec := request(t, s, "POST", id+"/"+verb+"?api-version=2024-11-01", nil)
	if rec.Code != 202 {
		t.Fatalf("%s = %d %s", verb, rec.Code, rec.Body)
	}
	opURL := rec.Header().Get("Azure-AsyncOperation")
	if opURL == "" {
		t.Fatalf("%s: no operation to poll", verb)
	}
	s.waitForProvisions()
	if op := s.ops.get(operationIDFromPath(strings.Split(opURL, "?")[0])); op == nil || op.Status != opSucceeded {
		t.Errorf("%s: its operation reads %+v", verb, op)
	}
}

// Deallocate, power off, start and restart answered 200 and did nothing until
// 2026-12-26, so `az vm deallocate` left the machine running and said it had
// worked.
func TestAVirtualMachineReallyStopsAndStarts(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putVM(t, srv, az, "echo hi")
	if p := powerOf(t, az, id); p != "running" {
		t.Fatalf("after its create the power state is %q", p)
	}
	_, _, before := vmContainers(f)
	for _, c := range []struct {
		verb, power string
		up          int
	}{
		{"deallocate", "deallocated", 0}, {"deallocate", "deallocated", 0}, {"powerOff", "deallocated", 0},
		{"start", "running", 1}, {"start", "running", 1}, {"powerOff", "stopped", 0},
		{"deallocate", "deallocated", 0}, {"start", "running", 1}, {"restart", "running", 1},
	} {
		az.testVerb(t, id, c.verb)
		up, all, names := vmContainers(f)
		if p := powerOf(t, az, id); p != c.power || up != c.up || all != 1 || names[0] != before[0] {
			t.Errorf("after %s: %q with %d of %d containers up (%v), want %q with %d up and the same container", c.verb, p, up, all, names, c.power, c.up)
		}
	}
	if len(f.Runs) != 1 {
		t.Errorf("the machine was made %d times; stopping and starting keeps its disk", len(f.Runs))
	}
}

// The plain read says nothing of the power state, as Azure's does not: azurerm
// would otherwise read back something nobody wrote.
func TestThePowerStateIsOnlyInTheInstanceView(t *testing.T) {
	srv, az, _ := vmTestServer(t)
	id, read := putVM(t, srv, az, "echo hi")
	if objAt(read, "properties")["instanceView"] != nil {
		t.Error("the instance view came without being asked for")
	}
	code, view := doPath(t, az, "GET", id+"/instanceView?api-version=2024-11-01", nil)
	if list, _ := view["statuses"].([]any); code != 200 || len(list) != 2 {
		t.Errorf("the instance view's own path = %d %v", code, view)
	}
	code, _ = doPath(t, az, "GET", id+"x/instanceView?api-version=2024-11-01", nil)
	if code != 404 {
		t.Errorf("the instance view of no machine = %d, want 404", code)
	}
}

func TestRestartingAMachineThatIsOffIsRefused(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putVM(t, srv, az, "echo hi")
	az.testVerb(t, id, "deallocate")
	rec := request(t, az, "POST", id+"/restart?api-version=2024-11-01", nil)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "OperationNotAllowed") {
		t.Errorf("restart of a deallocated machine = %d %s", rec.Code, rec.Body)
	}
	if up, _, _ := vmContainers(f); up != 0 {
		t.Error("it started")
	}
}

// A write to a machine is not a request to boot it. Until 2026-12-26 any
// update, a tag included, replaced the container: its files were gone, and a
// machine that was switched off would have come back on.
func TestAnUpdateKeepsTheMachineAndItsPower(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putVM(t, srv, az, "echo hi")
	patch := map[string]any{"tags": map[string]any{"a": "b"}}
	for _, power := range []string{"running", "deallocated"} {
		if power == "deallocated" {
			az.testVerb(t, id, "deallocate")
		}
		for _, method := range []string{"PATCH", "PUT"} {
			body := patch
			if method == "PUT" {
				_, body = do(t, srv, "GET", id, nil)
				for k := range body { // a client sends what it knows of
					if strings.HasPrefix(k, "nimbus") {
						delete(body, k)
					}
				}
				objAt(body, "properties", "hardwareProfile")["vmSize"] = "Standard_B2s"
				objAt(body, "properties", "storageProfile")["imageReference"] = nil // as az sends it
			}
			if code, got := do(t, srv, method, id, body); code != 200 {
				t.Fatalf("%s = %d %v", method, code, got)
			}
			az.waitForProvisions()
			want := map[string]int{"running": 1, "deallocated": 0}[power]
			if up, all, _ := vmContainers(f); powerOf(t, az, id) != power || up != want || all != 1 || len(f.Runs) != 1 {
				t.Errorf("%s of a %s machine: %q, %d up of %d, made %d times", method, power, powerOf(t, az, id), up, all, len(f.Runs))
			}
		}
	}
	az.testVerb(t, id, "start")
	if up, _, _ := vmContainers(f); up != 1 {
		t.Error("it does not start after the updates")
	}
}

// Another image is another machine.
func TestAnotherImageStillReplacesTheMachine(t *testing.T) {
	srv, az, f := vmTestServer(t)
	f.Images["debian:12"] = true
	id, body := putVM(t, srv, az, "echo hi")
	objAt(body, "properties", "storageProfile", "imageReference")["offer"] = "debian-12"
	do(t, srv, "PUT", id, body)
	az.waitForProvisions()
	if last := f.Runs[len(f.Runs)-1]; len(f.Runs) != 2 || last.Image != "debian:12" {
		t.Errorf("%d runs, the last of %s", len(f.Runs), last.Image)
	}
}

// Two verbs asked back to back end as the second one says, whichever's
// goroutine runs first.
func TestTheLastPowerVerbAskedWins(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putVM(t, srv, az, "echo hi")
	var held []func()
	var mu sync.Mutex
	az.vmWork = func(fn func()) { mu.Lock(); held = append(held, fn); mu.Unlock() }
	for _, order := range [][2]string{{"deallocate", "start"}, {"start", "deallocate"}} {
		held = nil
		for _, v := range order {
			if rec := request(t, az, "POST", id+"/"+v+"?api-version=2024-11-01", nil); rec.Code != 202 {
				t.Fatalf("%s = %d", v, rec.Code)
			}
		}
		for i := len(held) - 1; i >= 0; i-- { // newest first
			held[i]()
		}
		want, wantUp := "running", 1
		if order[1] == "deallocate" {
			want, wantUp = "deallocated", 0
		}
		if up, _, _ := vmContainers(f); powerOf(t, az, id) != want || up != wantUp {
			t.Errorf("%v: %q with %d up", order, powerOf(t, az, id), up)
		}
	}
}

// A verb the last process accepted and did not finish is finished, and a
// machine that is off stays off.
func TestARestartFinishesAPowerVerb(t *testing.T) {
	for _, c := range []struct{ saved, want string }{
		{"deallocating", "deallocated"}, {"stopping", "stopped"}, {"starting", "running"}, {"restarting", "running"},
		{"deallocated", "deallocated"}, {"stopped", "stopped"}, {"running", "running"},
	} {
		for _, wasUp := range []bool{true, false} {
			bus := core.NewBus(100)
			store, _ := core.NewStore(bus, "")
			f := sshFake()
			srv, first := sshVMServer(t, store, bus, f, true)
			id, _ := putVM(t, srv, first, "echo hi")
			first.waitForProvisions()
			_ = store.Update(id, func(b map[string]any) error { b["nimbusPower"] = c.saved; return nil })
			_, _, names := vmContainers(f)
			if !wasUp {
				_ = f.Stop(context.Background(), names[0])
			}
			first.vms.Shutdown(context.Background()) // KeepRunning: only its listeners close
			_, next := sshVMServer(t, store, bus, f, true)
			next.reattach(context.Background())
			next.waitForProvisions()
			up, _, _ := vmContainers(f)
			want, wantUp := c.want, 0
			if c.want == "running" {
				wantUp = 1
			}
			if c.saved == "running" && !wasUp {
				want, wantUp = "stopped", 0 // it went down on its own, and says so
			}
			if p := powerOf(t, next, id); p != want || up != wantUp {
				t.Errorf("saved %s, container up %v: reads %q with %d up, want %q", c.saved, wasUp, p, up, want)
			}
			next.vms.Shutdown(context.Background())
		}
	}
}

// Azure hands custom data to the first boot only. EC2 and GCE differ.
// ARM resolves an id in any casing, and so must a verb.
func TestAVerbFindsTheMachineInAnyCasing(t *testing.T) {
	srv, s, f := vmTestServer(t)
	id, _ := putVM(t, srv, s, "")
	up := strings.Replace(strings.ToUpper(id), "/SUBSCRIPTIONS/", "/subscriptions/", 1)
	s.testVerb(t, up, "deallocate")
	if running, _, _ := vmContainers(f); running != 0 || powerOf(t, s, id) != "deallocated" {
		t.Errorf("%d containers run and it reads %s", running, powerOf(t, s, id))
	}
}

// az sends back what it read, and anybody can send more.
func TestAClientCannotSayWhatNimbusKnows(t *testing.T) {
	srv, s, _ := vmTestServer(t)
	id, _ := putVM(t, srv, s, "")
	was := s.storedVM(id)
	sent := deepCopy(was)
	sent["nimbusContainer"], sent["NimbusPower"], sent["nimbuſSSHUser"] = "another", "deallocated", "$(x)"
	if code, out := doPath(t, s, "PUT", id+"?api-version=2024-11-01", sent); code >= 300 {
		t.Fatalf("PUT = %d %v", code, out)
	}
	s.waitForProvisions()
	now := s.storedVM(id)
	for _, k := range []string{"nimbusContainer", "nimbusPower", "NimbusPower", "nimbusSSHUser", "nimbuſSSHUser"} {
		if now[k] != was[k] {
			t.Errorf("%s = %v, was %v", k, now[k], was[k])
		}
	}
}

// azurerm takes a tag away by a PATCH that carries the others.
func TestAPatchOfTheTagsReplacesThem(t *testing.T) {
	s := lawServer(t, nil, "")
	putLaw(t, s, map[string]any{"location": "eastus", "tags": map[string]any{"a": "1", "b": "2"}})
	_, got := doPath(t, s, "PATCH", lawPath+"?api-version=2025-07-01", map[string]any{"tags": map[string]any{"b": "2"}})
	if tags := objAt(got, "tags"); len(tags) != 1 || tags["b"] != "2" {
		t.Errorf("tags = %v", tags)
	}
	_, got = doPath(t, s, "PATCH", lawPath+"?api-version=2025-07-01", map[string]any{"properties": map[string]any{"retentionInDays": 60}})
	if tags := objAt(got, "tags"); len(tags) != 1 {
		t.Errorf("a PATCH that says nothing of the tags left %v", tags)
	}
}

func TestCustomDataRunsAtTheFirstBootOnly(t *testing.T) {
	srv, az, f := vmTestServer(t)
	id, _ := putVM(t, srv, az, "echo first-boot")
	az.testVerb(t, id, "powerOff")
	az.testVerb(t, id, "start")
	for _, c := range f.AllCalls() {
		if strings.HasPrefix(c, "exec") {
			t.Errorf("the start ran something in the machine: %s", c)
		}
	}
}
