package azure

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Asere231/nimbus/internal/core"
)

// Switching a virtual machine off and on: POST .../virtualMachines/{n}/
// deallocate, powerOff, start and restart.
//
// They answered 200 and did nothing until 2026-12-26, so `az vm deallocate`
// exited 0 and left the machine running. The container is stopped and started
// now, and is the same one each time, so its files are kept as an OS disk's
// are.
//
// The two ways of being off are told apart because Azure bills them apart: a
// machine that is powered off is "VM stopped" and still paid for, and only a
// deallocated one is not. Here both are a stopped container.
//
// Where a client reads it: not in the machine itself but in its instance view,
// with $expand=instanceView (az vm list -d, azurerm's data source) or at a path
// of its own. In the store it is nimbusPower, a field of Nimbus's own like
// nimbusSSHPort, which the map draws. While a verb is carried out it holds
// the word for that (deallocating), which is what a restart finishes from.
//
// Both clients poll the operation in Azure-AsyncOperation. azure-mgmt-compute
// (az 2.90.0) takes 200 or 202 for each of the four.

const (
	powerRunning      = "running"
	powerStopped      = "stopped"
	powerDeallocated  = "deallocated"
	powerStarting     = "starting"
	powerStopping     = "stopping"
	powerDeallocating = "deallocating"
	powerRestarting   = "restarting"
)

// powerVerbs: what a verb writes while it is carried out, and where it ends.
var powerVerbs = map[string]struct{ during, after string }{
	"deallocate": {powerDeallocating, powerDeallocated},
	"poweroff":   {powerStopping, powerStopped},
	"start":      {powerStarting, powerRunning},
	"restart":    {powerRestarting, powerRunning},
}

// powerAfter is where a word found by a restart was going.
func powerAfter(word string) string {
	for _, v := range powerVerbs {
		if word == v.during {
			return v.after
		}
	}
	return word
}

// vmVerbs numbers the verbs asked of each machine. Two asked back to back have
// two goroutines that may run in either order; all but the newest do nothing.
// EC2 and GCE number theirs for the same measured reason.
type vmVerbs struct {
	mu sync.Mutex
	m  map[string]int
}

func (v *vmVerbs) take(id string, write func()) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil {
		v.m = map[string]int{}
	}
	id = strings.ToLower(id)
	v.m[id]++
	write()
	return v.m[id]
}

func (v *vmVerbs) newest(id string, n int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.m[strings.ToLower(id)] == n
}

func vmPower(body map[string]any) string {
	if p := str(body["nimbusPower"]); p != "" {
		return p
	}
	if str(body["nimbusContainer"]) == "" {
		return "" // it never started
	}
	return powerRunning // saved before there was such a field
}

func (s *Server) setPower(id, word string) {
	_ = s.store.Update(id, func(body map[string]any) error {
		body["nimbusPower"] = word
		return nil
	})
}

// vmPowerAction answers the four verbs, and says whether it was one.
func (s *Server) vmPowerAction(w http.ResponseWriter, t target) bool {
	verb, ok := powerVerbs[strings.ToLower(t.Action)]
	if !ok || !eq(t.Type, typeVirtualMachine+"/"+t.Action) {
		return false
	}
	r, err := s.store.Get(t.ID)
	if err != nil {
		return false
	}
	// The casing it was made with, which is what the engine knows it by. ARM
	// takes any, and with the caller's the machine read "deallocated" while
	// its container ran.
	t.ID, t.Name = r.ID, r.Name
	body := s.storedVM(t.ID)
	if aerr := s.refuseWhileDeleting(t); aerr != nil {
		writeError(w, aerr.Status, aerr.Code, "%s", aerr.Message)
		return true
	}
	now := powerAfter(vmPower(body))
	if eq(t.Action, "restart") && now != powerRunning {
		// The refusal is Nimbus's choice: Microsoft's Restart page (read
		// 2026-12-26) does not say what one that is off answers.
		writeError(w, 409, "OperationNotAllowed",
			"The virtual machine is %s, and only one that is running can be restarted. Start it instead.", now)
		return true
	}
	during, after := verb.during, verb.after
	if after == powerStopped && now == powerDeallocated {
		during, after = powerDeallocating, powerDeallocated // it is off already, and further off than this asks
	}
	op := s.ops.start(t.ID)
	n := s.vmVerbs.take(t.ID, func() { s.setPower(t.ID, during) })
	s.publishPower(t, during)
	s.provisions.Add(1)
	s.runVMWork(func() {
		defer s.provisions.Done()
		s.ops.finish(op.ID, s.carryOutPower(t, during, after, n))
	})
	s.markAsyncOperation(w, t, op)
	w.WriteHeader(202)
	return true
}

func (s *Server) runVMWork(fn func()) {
	if s.vmWork != nil {
		s.vmWork(fn)
		return
	}
	go fn()
}

func (s *Server) publishPower(t target, word string) {
	s.bus.Publish(core.Event{Kind: "resource", Action: "update", Cloud: "azure",
		ResourceID: t.ID, ResourceType: typeVirtualMachine, Name: lastPathSegment(t.ID), Note: "VM " + word})
}

// carryOutPower does the work of verb n, unless a newer one has been asked.
func (s *Server) carryOutPower(t target, during, after string, n int) *armError {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	if !s.vmVerbs.newest(t.ID, n) || !s.store.Wanted(t.ID) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), vmStartTimeout)
	defer cancel()
	err := s.applyPower(ctx, t.ID, during, after)
	if err != nil {
		after = powerStopped // it is not what was asked for, and it is not up
		if m := s.vms.Get(t.ID); m != nil && s.vms.Running(ctx, m) {
			after = powerRunning
		}
	}
	// In one step with asking again: a verb that came meanwhile has written
	// its own word, and this one must not write over it.
	_ = s.store.Update(t.ID, func(body map[string]any) error {
		if !s.vmVerbs.newest(t.ID, n) {
			return errNoChange
		}
		body["nimbusPower"] = after
		return nil
	})
	s.publishPower(t, after)
	if err != nil {
		return &armError{Status: 500, Code: "VMPowerOperationFailed", Message: err.Error()}
	}
	return nil
}

// applyPower makes the container agree with the power state. vmMu is held.
func (s *Server) applyPower(ctx context.Context, id, during, after string) error {
	m := s.vms.Get(id)
	if m == nil {
		if after != powerRunning {
			return nil // nothing runs
		}
		// Its boot failed, or its container was removed behind Nimbus's
		// back: a start is a boot.
		body := s.storedVM(id)
		if body == nil {
			return fmt.Errorf("the virtual machine is gone")
		}
		return s.startVM(id, body)
	}
	// Azure runs custom data at the first boot only, and the engine would run
	// it at each.
	m.UserData = ""
	switch {
	case during == powerRestarting:
		return s.vms.Restart(ctx, m)
	case after == powerRunning:
		if s.vms.Running(ctx, m) {
			return nil
		}
		return s.vms.Resume(ctx, m)
	default:
		return s.vms.Stop(ctx, m)
	}
}

// finishPower carries out what the last process was asked and did not finish,
// and corrects what changed while no Nimbus was looking.
func (s *Server) finishPower(ctx context.Context, mine func(string) bool) {
	for _, r := range s.store.List(func(r *core.Resource) bool { return eq(r.Type, typeVirtualMachine) && mine(r.ID) }) {
		var body map[string]any
		t, ok := parseTarget(r.ID)
		if r.Deleting || !ok || json.Unmarshal(r.Body, &body) != nil || str(body["nimbusContainer"]) == "" {
			continue
		}
		m, word := s.vms.Get(r.ID), vmPower(body)
		up, after := m != nil && s.vms.Running(ctx, m), powerAfter(word)
		switch {
		case word == powerRunning && !up:
			// Nobody asked for this, so it is said and not undone, as for
			// an EC2 instance.
			s.setPower(r.ID, powerStopped)
		case word != after || after != powerRunning && up:
			n := s.vmVerbs.take(r.ID, func() {})
			s.provisions.Add(1)
			go func() {
				defer s.provisions.Done()
				_ = s.carryOutPower(t, word, after, n)
			}()
		}
	}
}

// vmInstanceView is what a client asks for with $expand=instanceView. The two
// statuses are the ones az and azurerm read; there is no agent in the machine
// to report more.
func (s *Server) vmInstanceView(body map[string]any) map[string]any {
	state := str(objAt(body, "properties")["provisioningState"])
	statuses := []any{map[string]any{
		"code": "ProvisioningState/" + strings.ToLower(state), "level": "Info",
		"displayStatus": "Provisioning " + strings.ToLower(state), "time": time.Now().UTC().Format(time.RFC3339),
	}}
	if p := vmPower(body); p != "" {
		if p == powerRestarting {
			p = powerRunning // Azure has no word for it
		}
		statuses = append(statuses, map[string]any{"code": "PowerState/" + p, "level": "Info", "displayStatus": "VM " + p})
	}
	return map[string]any{"statuses": statuses}
}

// serveInstanceView answers a read that asks for the instance view: the
// machine with it, or at its own path the view alone.
func (s *Server) serveInstanceView(w http.ResponseWriter, r *http.Request, t target) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if eq(t.Type, typeVirtualMachine+"/instanceView") {
		id := r.URL.Path[:strings.LastIndex(strings.TrimRight(r.URL.Path, "/"), "/")]
		body := s.storedVM(id)
		if body == nil {
			writeError(w, 404, "ResourceNotFound", "The Resource 'Microsoft.Compute/virtualMachines/%s' was not found.", lastPathSegment(id))
			return true
		}
		writeJSON(w, 200, s.vmInstanceView(body))
		return true
	}
	if t.Kind != "resource" || !eq(t.Type, typeVirtualMachine) || !strings.Contains(strings.ToLower(r.URL.Query().Get("$expand")), "instanceview") {
		return false
	}
	body := s.storedVM(t.ID)
	if body == nil {
		return false
	}
	objAt(body, "properties")["instanceView"] = s.vmInstanceView(body)
	writeJSON(w, 200, body)
	return true
}
