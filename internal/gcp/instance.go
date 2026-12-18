package gcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/vm"
)

// Compute instances, which really run: one container per instance, on the
// cloud-neutral engine in internal/engines/vm.
//
// The exact body google provider 6.50.0 sends, captured from a debug log:
//
//	POST /compute/v1/projects/nimbus-local/zones/us-central1-a/instances
//	{
//	 "canIpForward": false, "deletionProtection": false,
//	 "disks": [{"autoDelete": true, "boot": true, "mode": "READ_WRITE",
//	            "initializeParams": {"sourceImage":
//	              "projects/debian-cloud/global/images/debian-12"}}],
//	 "labels": {"goog-terraform-provisioned": "true"},
//	 "machineType": "projects/nimbus-local/zones/us-central1-a/machineTypes/e2-micro",
//	 "metadata": {"items": [{"key": "ssh-keys", "value": "..."},
//	                        {"key": "startup-script", "value": "..."}]},
//	 "name": "measure-web",
//	 "networkInterfaces": [{"subnetwork":
//	   "projects/nimbus-local/regions/us-central1/subnetworks/measure-subnet"}],
//	 "params": {}, "scheduling": {"automaticRestart": true},
//	 "tags": {"items": ["web", "ssh"]}
//	}
//
// Four things worth knowing about it.
//
// The body is NOT wrapped. GKE's is -- `{"cluster": {...}}` -- and nothing
// else in GCP is, so an instance reads like every other Compute resource.
//
// `metadata` is an ARRAY of key/value pairs under `items`, not an object,
// and that is where `startup-script` and `ssh-keys` live. A startup script
// is metadata in GCE, where it is a separate UserData parameter in EC2.
//
// `tags` is also `{items: [...]}`, and they are network tags -- strings a
// firewall rule matches on -- not the key/value labels EC2 calls tags.
// Labels are the key/value ones, in a separate field.
//
// The lifecycle verbs are TRAILING PATH SEGMENTS: `POST
// .../instances/{name}/stop`. Not colon verbs like GKE's `:setSize`, and
// not query parameters. Three conventions for "do a thing to a resource" in
// one cloud, and this is the third.

// TypeInstance is what the store and the visualizer call one.
const TypeInstance = "compute.googleapis.com/Instance"

// instanceImageKey is the metadata key that overrides which container image
// backs an instance. Rarely needed: unlike an AMI id, a GCE image name says
// what it is, so images.go can usually derive it.
const instanceImageKey = "nimbus-image"

// Metadata size limits, from Google's own page
// (docs.cloud.google.com/compute/docs/metadata/setting-custom-metadata,
// read 2026-12-10), verbatim: "Compute Engine enforces a combined total
// limit of 512 KB for all metadata entries"; "Each metadata `key` has a
// maximum limit of 128 bytes"; "Each metadata `value` has a maximum limit
// of 256 KB." A startup script counts towards the total -- the page says
// contents provided directly "might also be stored as custom metadata and
// count toward these size limitations".
//
// KB there is 1024 bytes: these are power-of-two limits, which is what
// every other size in the Compute API means by KB.
//
// The page gives NO error code and NO message for exceeding one -- it says
// only that for SSH keys "you won't be able to add more SSH keys" -- so the
// 400 and the wording are NIMBUS'S CHOICE, and the refusal says so rather
// than presenting an invented message as Google's. Enforcing is the safe
// direction anyway: accepting a 1 MB value would let a configuration work
// here and be refused by real GCE, which is the one way round this
// emulator must not be wrong.
const (
	maxMetadataKey   = 128
	maxMetadataValue = 256 * 1024
	maxMetadataTotal = 512 * 1024
)

// checkMetadataLimits measures the items a client sent. The total counts
// keys AND values, because Google's limit is on "all metadata entries"
// rather than on their values alone.
func checkMetadataLimits(items []any) *apiError {
	total := 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		key, value := str(m["key"]), str(m["value"])
		if len(key) > maxMetadataKey {
			return badRequest("Metadata key %q is %d bytes, over the %d byte (128 bytes) "+
				"limit Google documents for a metadata key. (Nimbus's wording and status: "+
				"the limit is Google's, the refusal is Nimbus's, as no page gives one.)",
				truncateKey(key), len(key), maxMetadataKey)
		}
		if len(value) > maxMetadataValue {
			return badRequest("The value for metadata key %q is %d bytes, over the %d byte "+
				"(256 KB) limit Google documents for a metadata value. (Nimbus's wording and "+
				"status: the limit is Google's, the refusal is Nimbus's, as no page gives one.)",
				truncateKey(key), len(value), maxMetadataValue)
		}
		total += len(key) + len(value)
	}
	if total > maxMetadataTotal {
		return badRequest("The metadata is %d bytes in all, over the %d byte (512 KB) combined "+
			"total Google documents for all metadata entries. (Nimbus's wording and status: the "+
			"limit is Google's, the refusal is Nimbus's, as no page gives one.)",
			total, maxMetadataTotal)
	}
	return nil
}

// truncateKey keeps a refusal readable when the key is the oversize thing.
func truncateKey(key string) string {
	if len(key) > 40 {
		return key[:40] + "..."
	}
	return key
}

// serveInstances routes everything under a zone's instances collection.
//
// rest is what follows the zone: instances / [name] / [verb].
func (s *Server) serveInstances(w http.ResponseWriter, r *http.Request, scope string, rest []string) string {
	name, verb := "", ""
	if len(rest) > 1 {
		name = rest[1]
	}
	if len(rest) > 2 {
		verb = rest[2]
	}

	switch {
	case name == "" && r.Method == http.MethodPost:
		return s.insertInstance(w, r, scope)
	case name == "" && r.Method == http.MethodGet:
		return s.listInstances(w, r, scope)
	case verb == "setMetadata" && r.Method == http.MethodPost:
		return s.setInstanceMetadata(w, r, scope, name)
	case verb == "setLabels" && r.Method == http.MethodPost:
		return s.setInstanceLabels(w, r, scope, name)
	case verb == "setTags" && r.Method == http.MethodPost:
		return s.setInstanceTags(w, r, scope, name)
	case verb == "setMachineType" && r.Method == http.MethodPost:
		return s.setInstanceMachineType(w, r, scope, name)
	case verb != "" && r.Method == http.MethodPost:
		return s.instanceVerb(w, scope, name, verb)
	case r.Method == http.MethodGet:
		return s.getInstance(w, scope, name)
	case r.Method == http.MethodDelete:
		return s.deleteInstance(w, scope, name)
	}
	writeError(w, notFound("Nimbus does not implement %s %s yet", r.Method, r.URL.Path))
	return "compute instances " + r.Method
}

func (s *Server) instanceLink(scope, name string) string {
	return s.computeLink(scope, "instances", name)
}

func (s *Server) insertInstance(w http.ResponseWriter, r *http.Request, scope string) string {
	var body map[string]any
	if err := readJSON(r, &body); err != nil {
		writeError(w, badRequest("reading the instance: %v", err))
		return "bad instance"
	}
	if body == nil {
		body = map[string]any{}
	}
	name := str(body["name"])
	if name == "" {
		writeError(w, badRequest("an instance needs a name"))
		return "instance without a name"
	}
	link := s.instanceLink(scope, name)
	if s.store.Exists(link) {
		writeError(w, alreadyExists("instances/"+name, s.cfg.ProjectID))
		return "instance exists"
	}
	// The size limits apply to a CREATE as well, or an instance could be
	// created over the limit and never refused -- setMetadata alone would
	// police changes to metadata while the original went unchecked.
	if meta, ok := body["metadata"].(map[string]any); ok {
		if items, ok := meta["items"].([]any); ok {
			if err := checkMetadataLimits(items); err != nil {
				writeError(w, err)
				return "instance " + name + ": over the metadata limit"
			}
		}
	}

	zone := strings.TrimPrefix(scope, "zones/")
	s.fillInstance(body, scope, zone, name, link)

	raw, err := json.Marshal(body)
	if err != nil {
		writeError(w, internalError(err))
		return "encoding the instance"
	}
	s.store.Put(&core.Resource{
		Cloud: "gcp", ID: link, Type: TypeInstance, Name: name,
		ParentID: s.instanceParent(body), Location: zone,
		Backing: "real", Body: raw,
	})

	// The operation stays RUNNING until the container answers, and the
	// provider polls it before reading the instance. Answering DONE at once
	// -- which every other Compute write here does -- would hand back a
	// RUNNING instance with nothing running in it.
	op := s.newPendingOperation(scope, "insert", link)
	s.background(func() { s.bootInstance(link, op.SelfLink, body) })

	writeJSON(w, http.StatusOK, op)
	return "instance " + name
}

// fillInstance sets what the server owns. Everything a client sent is left
// exactly as it arrived.
func (s *Server) fillInstance(body map[string]any, scope, zone, name, link string) {
	body["kind"] = "compute#instance"
	body["id"] = numericID(link)
	body["name"] = name
	body["selfLink"] = link
	body["creationTimestamp"] = timestamp()
	body["zone"] = s.base() + "/compute/v1/projects/" + s.cfg.ProjectID + "/" + scope
	body["status"] = "PROVISIONING"
	body["cpuPlatform"] = "Intel Broadwell"
	body["lastStartTimestamp"] = timestamp()

	// A partial machineType URL must come back as a full self link, like a
	// subnetwork's region and network do -- the provider compares it with
	// what it sent and plans a change when it differs.
	if mt := str(body["machineType"]); mt != "" {
		body["machineType"] = s.linkFor(mt)
	} else {
		body["machineType"] = s.computeLink(scope, "machineTypes", "e2-micro")
	}

	// Disks: fill in what the server decides, keeping the client's own
	// fields. The device name and source are what a client reads back.
	disks, _ := body["disks"].([]any)
	for i, d := range disks {
		disk, ok := d.(map[string]any)
		if !ok {
			continue
		}
		device := str(disk["deviceName"])
		if device == "" {
			device = name
			if i > 0 {
				device = fmt.Sprintf("%s-%d", name, i)
			}
			disk["deviceName"] = device
		}
		disk["kind"] = "compute#attachedDisk"
		disk["index"] = float64(i)
		disk["type"] = orDefault(disk["type"], "PERSISTENT")
		disk["interface"] = orDefault(disk["interface"], "SCSI")
		if disk["source"] == nil {
			disk["source"] = s.computeLink(scope, "disks", device)
		}
		if params, ok := disk["initializeParams"].(map[string]any); ok {
			if img := str(params["sourceImage"]); img != "" {
				params["sourceImage"] = s.linkFor(img)
			}
			params["diskSizeGb"] = orDefault(params["diskSizeGb"], "10")
			params["diskType"] = s.computeLink(scope, "diskTypes", "pd-balanced")
		}
	}

	// Network interfaces: the subnetwork arrives as a partial URL and the
	// addresses are the server's to assign.
	nics, _ := body["networkInterfaces"].([]any)
	for i, n := range nics {
		nic, ok := n.(map[string]any)
		if !ok {
			continue
		}
		nic["kind"] = "compute#networkInterface"
		nic["name"] = fmt.Sprintf("nic%d", i)
		if sub := str(nic["subnetwork"]); sub != "" {
			nic["subnetwork"] = s.linkFor(sub)
			// The network follows from the subnetwork, and the provider
			// reads it back even when it only sent the subnetwork.
			if nic["network"] == nil {
				if net := s.networkOfSubnetwork(nic["subnetwork"].(string)); net != "" {
					nic["network"] = net
				}
			}
		} else if net := str(nic["network"]); net != "" {
			nic["network"] = s.linkFor(net)
		} else {
			nic["network"] = s.linkFor(defaultNetwork)
		}
		// Derived from the instance's own link, so it is the same on every
		// read: a value that differed between reads is a permanent diff.
		nic["networkIP"] = internalIPFor(link)
		nic["stackType"] = orDefault(nic["stackType"], "IPV4_ONLY")
	}

	body["scheduling"] = orDefault(body["scheduling"], map[string]any{})
	if sch, ok := body["scheduling"].(map[string]any); ok {
		sch["onHostMaintenance"] = orDefault(sch["onHostMaintenance"], "MIGRATE")
		sch["automaticRestart"] = orDefault(sch["automaticRestart"], true)
		sch["preemptible"] = orDefault(sch["preemptible"], false)
		sch["provisioningModel"] = orDefault(sch["provisioningModel"], "STANDARD")
	}

	// Metadata keeps whatever items the client sent and gains a
	// fingerprint, which the provider sends back on an update.
	meta, _ := body["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{"items": []any{}}
		body["metadata"] = meta
	}
	meta["kind"] = "compute#metadata"
	meta["fingerprint"] = fingerprintOf(link + "/metadata")
	// Tags ALWAYS exist, even with none set. gcloud reads
	// `instance.tags.items` off the GET before it sends a setTags, so an
	// absent object is not a missing field -- measured with gcloud 592.0.0
	// on 2026-12-10, `compute instances add-tags` crashed client-side with
	// `AttributeError: 'NoneType' object has no attribute 'items'` and no
	// request ever reached the server. Google's Instance resource declares
	// `tags` with `items` and a `fingerprint`.
	tags, _ := body["tags"].(map[string]any)
	if tags == nil {
		tags = map[string]any{"items": []any{}}
		body["tags"] = tags
	}
	if tags["items"] == nil {
		tags["items"] = []any{}
	}
	tags["fingerprint"] = tagsFingerprint(link, tags["items"])
	body["labelFingerprint"] = fingerprintOf(link + "/labels")
	body["fingerprint"] = fingerprintOf(link)
}

// instanceParent nests an instance under its subnetwork, so the graph shows
// it inside the network it is on with no GCP knowledge in the visualizer.
func (s *Server) instanceParent(body map[string]any) string {
	nics, _ := body["networkInterfaces"].([]any)
	for _, n := range nics {
		if nic, ok := n.(map[string]any); ok {
			for _, on := range []string{str(nic["subnetwork"]), str(nic["network"])} {
				if on != "" && s.store.Exists(on) {
					return on
				}
			}
		}
	}
	return s.projectSelfLink()
}

// networkOfSubnetwork reads a stored subnetwork's network link.
func (s *Server) networkOfSubnetwork(link string) string {
	res, err := s.store.Get(link)
	if err != nil {
		return ""
	}
	var sub struct {
		Network string `json:"network"`
	}
	if json.Unmarshal(res.Body, &sub) != nil {
		return ""
	}
	return sub.Network
}

// metadataValue reads one key out of the items array.
func metadataValue(body map[string]any, key string) string {
	meta, _ := body["metadata"].(map[string]any)
	if meta == nil {
		return ""
	}
	items, _ := meta["items"].([]any)
	for _, it := range items {
		if item, ok := it.(map[string]any); ok && str(item["key"]) == key {
			return str(item["value"])
		}
	}
	return ""
}

// sourceImageOf reads the boot disk's image reference.
func sourceImageOf(body map[string]any) string {
	disks, _ := body["disks"].([]any)
	for _, d := range disks {
		disk, ok := d.(map[string]any)
		if !ok {
			continue
		}
		if params, ok := disk["initializeParams"].(map[string]any); ok {
			if img := str(params["sourceImage"]); img != "" {
				return img
			}
		}
		if img := str(disk["sourceImage"]); img != "" {
			return img
		}
	}
	return ""
}

// bootInstance starts the container, then finishes the operation and marks
// the instance RUNNING.
//
// Under s.vmMu for its whole length: a delete that arrives meanwhile must
// not be overtaken, or a destroy reports success and leaves a container
// running. That is what the GKE node pool's rescale paid for.
func (s *Server) bootInstance(link, opLink string, body map[string]any) {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	err := s.bootInstanceLocked(link, body)
	if err != nil && s.store.Wanted(link) {
		// A create that failed made nothing. The provider drops the instance
		// from its state when the operation fails, so one left behind
		// answered 409 to every apply after it and kept its subnetwork from
		// being destroyed (measured 2026-12-12). A create finished by a
		// RESTART that fails keeps its record instead: nobody is waiting for
		// that operation, so TERMINATED is the only thing left to say it.
		_, _ = s.store.Delete(link)
	}
	s.operations.finish(opLink, err)
}

// errInstanceDeleted ends the operation of an instance that was deleted
// before its turn came. Without an end its client would wait for ever.
var errInstanceDeleted = errors.New("the instance was deleted before this operation could finish")

// bootFromStore boots an instance that has no container, as its record
// describes it. Called with vmMu held.
func (s *Server) bootFromStore(link string) error {
	r, err := s.store.Get(link)
	if err != nil {
		return errInstanceDeleted
	}
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return err
	}
	return s.bootInstanceLocked(link, body)
}

// bootInstanceLocked is bootInstance's body, with vmMu already held.
func (s *Server) bootInstanceLocked(link string, body map[string]any) error {
	if !s.store.Wanted(link) {
		return errInstanceDeleted
	}

	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()

	name := str(body["name"])
	image := metadataValue(body, instanceImageKey)
	if image == "" {
		image = dockerImageFor(sourceImageOf(body))
	}

	var keys []string
	// GCE's ssh-keys metadata is "user:key" per line, because one instance
	// can have keys for several users. Only the key goes in the file; SSH
	// itself uses the user too (instance_ssh.go).
	for _, k := range gceSSHKeys(body) {
		keys = append(keys, k.key)
	}

	m := &vm.Instance{
		ResourceID: link,
		Name:       name,
		Image:      image,
		UserData:   metadataValue(body, "startup-script"),
		PublicKeys: keys,
		Metadata:   s.instanceMetadata(link),
		MetadataEnv: func(_, hostPort string) map[string]string {
			// GCE_METADATA_HOST is host:port with NO scheme, where AWS's
			// endpoint variable is a full URL. The plugin decides, which is
			// why the engine hands over both forms.
			return map[string]string{"GCE_METADATA_HOST": hostPort}
		},
	}
	if err := s.vms.Start(ctx, m); err != nil {
		log.Printf("nimbus: instance %s failed to start: %v", name, err)
		s.setInstanceStatus(link, "TERMINATED", "")
		return err
	}
	s.setInstanceStatus(link, "RUNNING", m.Container)
	return nil
}

// setInstanceStatus moves the status along, through Store.Update so the
// read, the change and the write are one step.
func (s *Server) setInstanceStatus(link, status, container string) {
	_ = s.store.Update(link, func(body map[string]any) error {
		body["status"] = status
		if container != "" {
			// Recorded so `nimbus ssh` -- a separate process, which cannot
			// see the engine -- can find the container. The same field name
			// AWS uses, so that command needs no per-cloud table.
			body["nimbusContainer"] = container
		}
		return nil
	})
}

func (s *Server) getInstance(w http.ResponseWriter, scope, name string) string {
	link := s.instanceLink(scope, name)
	res, err := s.store.Get(link)
	if err != nil {
		writeError(w, notFound("The resource '%s' was not found", link))
		return "no such instance"
	}
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(res.Body)
	return ""
}

func (s *Server) listInstances(w http.ResponseWriter, r *http.Request, scope string) string {
	prefix := s.instanceLink(scope, "")
	var rows []listRow
	for _, res := range s.store.List(func(r *core.Resource) bool {
		return r.Cloud == "gcp" && r.Type == TypeInstance && strings.HasPrefix(r.ID, prefix)
	}) {
		rows = append(rows, rowOf(res, scope))
	}
	return s.answerList(w, r, rows, "compute#instance",
		"projects/"+s.cfg.ProjectID+"/"+scope+"/instances", prefix)
}

func (s *Server) deleteInstance(w http.ResponseWriter, scope, name string) string {
	link := s.instanceLink(scope, name)
	// The container is removed SYNCHRONOUSLY, before the operation is
	// answered, and the operation is DONE when it is.
	//
	// Measured, because the obvious shape was wrong: doing it in the
	// background and answering a pending operation made `terraform
	// destroy` return while the container was still being removed --
	// reproducibly, one container still up the instant destroy exited and
	// gone three seconds later. A destroy that reports success with a
	// container still running is exactly the failure the GKE node pool
	// taught, so there is no version of this worth leaving asynchronous.
	//
	// The create has to be asynchronous because it pulls an image. A delete
	// has nothing slow in it: `docker rm -f` takes well under a second.
	if !s.deleteRunning(link) {
		writeError(w, notFound("The resource '%s' was not found", link))
		return "no such instance"
	}
	writeJSON(w, http.StatusOK, s.newOperation(scope, "delete", link))
	return "instance " + name + " deleted"
}

// instanceVerb is stop, start and reset: trailing path segments, not colon
// verbs. GKE's setSize is a colon verb and Pub/Sub's publish is too, which
// makes this the third convention in one cloud.
func (s *Server) instanceVerb(w http.ResponseWriter, scope, name, verb string) string {
	link := s.instanceLink(scope, name)
	if _, err := s.store.Get(link); err != nil {
		writeError(w, notFound("The resource '%s' was not found", link))
		return "no such instance"
	}
	switch verb {
	case "stop", "start", "reset":
	default:
		writeError(w, notFound("Nimbus does not implement the instance verb %q yet", verb))
		return "instance verb " + verb
	}

	// STOPPING and STAGING are the states GCE reports while it happens.
	n := s.verbs.take(link, func() {
		switch verb {
		case "stop":
			s.setInstanceStatus(link, "STOPPING", "")
		default:
			s.setInstanceStatus(link, "STAGING", "")
		}
	})
	op := s.newPendingOperation(scope, verb, link)
	work := s.instanceWork
	if work == nil {
		work = s.background
	}
	work(func() { s.applyNewestInstanceVerb(link, verb, op.SelfLink, n) })
	writeJSON(w, http.StatusOK, op)
	return "instance " + name + " " + verb
}

// setInstanceMetadata is `POST .../instances/{name}/setMetadata`, which the
// google provider sends to change `metadata` -- ssh-keys, say -- in place.
//
// Google's description is the rule (gcloud's generated compute_v1 client):
// it "Sets metadata for the specified instance to the data included in the
// request", so the items are REPLACED, not merged; the provider sends every
// item, unchanged ones included. The fingerprint is "essentially a hash of
// the metadata's contents ... used for optimistic locking": one that is not
// the current one -- or none at all, since one must "always" be given --
// fails with 412 conditionNotMet, which is how a client learns somebody
// else changed the metadata first. The check and the write are one
// store.Update, so two concurrent calls cannot both pass the check.
//
// The new fingerprint is derived from the link and the new items, so it
// changes when the content does and is the same on every read. Changing
// the metadata does not touch the running container: what reads it --
// the SSH login and the instance's metadata server -- reads the store on
// every request, so new keys apply at once, and a changed startup script
// runs at the next boot rather than now. A synchronous write, so the
// operation is DONE at once, as every non-boot Compute write here is.
func (s *Server) setInstanceMetadata(w http.ResponseWriter, r *http.Request, scope, name string) string {
	link := s.instanceLink(scope, name)
	if _, err := s.store.Get(link); err != nil {
		writeError(w, notFound("The resource '%s' was not found", link))
		return "no such instance"
	}
	var req struct {
		Fingerprint string `json:"fingerprint"`
		Items       []any  `json:"items"`
	}
	if err := readJSON(r, &req); err != nil {
		writeError(w, badRequest("reading the metadata: %v", err))
		return "bad metadata"
	}
	items := req.Items
	if items == nil {
		items = []any{}
	}
	if err := checkMetadataLimits(items); err != nil {
		writeError(w, err)
		return "instance " + name + " setMetadata: over the metadata limit"
	}
	var refused *apiError
	err := s.store.Update(link, func(body map[string]any) error {
		meta, _ := body["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			body["metadata"] = meta
		}
		current := str(meta["fingerprint"])
		if !sameFingerprint(req.Fingerprint, current) {
			refused = preconditionFailed("Supplied fingerprint does not match current metadata fingerprint.")
			return errors.New("stale fingerprint")
		}
		meta["kind"] = "compute#metadata"
		meta["items"] = items
		meta["fingerprint"] = metadataFingerprint(link, items)
		return nil
	})
	if refused != nil {
		writeError(w, refused)
		return "instance " + name + " setMetadata: stale fingerprint"
	}
	if err != nil {
		writeError(w, internalError(err))
		return "instance " + name + " setMetadata failed"
	}
	writeJSON(w, http.StatusOK, s.newOperation(scope, "setMetadata", link))
	return "instance " + name + " setMetadata"
}

// sameFingerprint compares two fingerprints as the BYTES they encode.
//
// The field is bytes in Google's API, and the clients disagree about the
// alphabet: gcloud 592.0.0 read "a28+4ER7HE8=" and sent back
// "a28-4ER7HE8=", because its generated client decodes a BytesField and
// re-encodes it URL-safe; the google provider sends back the string it
// read. A missing fingerprint never matches.
func sameFingerprint(sent, current string) bool {
	if sent == "" || current == "" {
		return false
	}
	if sent == current {
		return true
	}
	decode := func(v string) []byte {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding,
			base64.RawStdEncoding, base64.RawURLEncoding} {
			if b, err := enc.DecodeString(v); err == nil {
				return b
			}
		}
		return nil
	}
	a, b := decode(sent), decode(current)
	return a != nil && b != nil && bytes.Equal(a, b)
}

// metadataFingerprint derives a metadata fingerprint from the instance and
// what its metadata now holds.
func metadataFingerprint(link string, items []any) string {
	raw, _ := json.Marshal(items)
	return fingerprintOf(link + "/metadata/" + string(raw))
}

// tagsFingerprint and labelsFingerprint are derived from the CONTENT, as
// the metadata one is, so each changes when what it covers changes. The
// initial value a create writes is derived from the content too, which for
// an instance with none is the empty list -- so two instances with no tags
// share a tag fingerprint, which costs nothing, because a fingerprint is
// only ever compared against the same instance's own.
func tagsFingerprint(link string, items any) string {
	raw, _ := json.Marshal(items)
	return fingerprintOf(link + "/tags/" + string(raw))
}

func labelsFingerprint(link string, labels any) string {
	raw, _ := json.Marshal(labels)
	return fingerprintOf(link + "/labels/" + string(raw))
}

// setInstanceLabels is `POST .../instances/{name}/setLabels`.
//
// Measured with gcloud 592.0.0 on 2026-12-10: `compute instances add-labels
// web --labels=env=dev` GETs the instance, reads `labelFingerprint` off it
// and POSTs `{"labelFingerprint": "oHMWIW6kFvY=", "labels": {"env":
// "dev"}}` -- so even an "add" sends the whole set, because the call
// REPLACES it. Google's reference gives the body as `labels` plus
// `labelFingerprint`, the fingerprint being "used to prevent conflicts":
// "Provide the latest fingerprint value when making a request to add or
// change labels."
//
// The page states no error for a stale or missing one, so the 412
// conditionNotMet below is Nimbus's choice -- and it is the same answer
// setMetadata already gives, whose fingerprint Google DOES document that
// way, so it is consistent with this package's own vocabulary rather than
// freshly invented. The check and the write are one store.Update, so two
// concurrent calls cannot both pass the check.
func (s *Server) setInstanceLabels(w http.ResponseWriter, r *http.Request, scope, name string) string {
	var req struct {
		LabelFingerprint string            `json:"labelFingerprint"`
		Labels           map[string]string `json:"labels"`
	}
	return s.instanceWrite(w, r, scope, name, "setLabels", &req, func(body map[string]any) *apiError {
		if !sameFingerprint(req.LabelFingerprint, str(body["labelFingerprint"])) {
			return preconditionFailed("Supplied fingerprint does not match current label fingerprint.")
		}
		labels := map[string]any{}
		for k, v := range req.Labels {
			labels[k] = v
		}
		body["labels"] = labels
		body["labelFingerprint"] = labelsFingerprint(s.instanceLink(scope, name), labels)
		return nil
	})
}

// setInstanceTags is `POST .../instances/{name}/setTags`.
//
// gcloud sends `{"fingerprint": "...", "items": ["webserver"]}` -- the
// fingerprint from the instance's own `tags` object, not the instance-level
// one. Google: the tags fingerprint is "used for optimistic locking", and
// "You must always provide an up-to-date fingerprint hash in order to
// update or change tags." Replaced, not merged, like labels and metadata.
//
// The order the client sent is kept, because a tag list is what a firewall
// rule matches on and a client that reads its own tags back in a different
// order sees a change nobody made.
func (s *Server) setInstanceTags(w http.ResponseWriter, r *http.Request, scope, name string) string {
	var req struct {
		Fingerprint string   `json:"fingerprint"`
		Items       []string `json:"items"`
	}
	return s.instanceWrite(w, r, scope, name, "setTags", &req, func(body map[string]any) *apiError {
		tags, _ := body["tags"].(map[string]any)
		if tags == nil {
			tags = map[string]any{}
			body["tags"] = tags
		}
		if !sameFingerprint(req.Fingerprint, str(tags["fingerprint"])) {
			return preconditionFailed("Supplied fingerprint does not match current tags fingerprint.")
		}
		items := make([]any, 0, len(req.Items))
		for _, it := range req.Items {
			items = append(items, it)
		}
		tags["items"] = items
		tags["fingerprint"] = tagsFingerprint(s.instanceLink(scope, name), items)
		return nil
	})
}

// setInstanceMachineType is `POST .../instances/{name}/setMachineType`.
//
// The one verb of the three that carries NO fingerprint: gcloud sends only
// `{"machineType": "<full URL>"}`. It is also the only one with a state
// precondition. Google's reference describes the call as changing "the
// machine type for a stopped instance", so a RUNNING one is refused --
// nothing on that page gives an error or a status for the running case, so
// the 400 and its wording are Nimbus's. Refusing is the safe direction: an
// emulator that accepted it would let a script work here and fail against
// real GCE, which is the one way round this project must not be wrong.
//
// The machine type is COSMETIC here. Nimbus models no CPU or memory limits,
// so changing it changes what the API reports and nothing about the running
// container; it is not a resize. The URL is echoed back verbatim, because a
// client compares what it reads against what it sent.
func (s *Server) setInstanceMachineType(w http.ResponseWriter, r *http.Request, scope, name string) string {
	var req struct {
		MachineType string `json:"machineType"`
	}
	return s.instanceWrite(w, r, scope, name, "setMachineType", &req, func(body map[string]any) *apiError {
		if st := str(body["status"]); st != "TERMINATED" {
			return badRequest("Instance %s must be stopped before its machine type can be "+
				"changed; it is %s. (Nimbus's wording: Google documents the call as changing "+
				"the machine type for a stopped instance and gives no error for a running one.)",
				name, st)
		}
		if req.MachineType == "" {
			return badRequest("No machineType was supplied.")
		}
		body["machineType"] = req.MachineType
		return nil
	})
}

// instanceWrite is the shape setMetadata already had: look the instance up,
// read the body, then make the check and the change inside ONE
// store.Update, so the fingerprint cannot be checked against a value
// another call is in the middle of replacing -- the lost update this
// project has a rule about. Answers a DONE operation, as every Compute
// write here does except the create, which has a container to start.
func (s *Server) instanceWrite(w http.ResponseWriter, r *http.Request, scope, name, verb string,
	req any, apply func(map[string]any) *apiError) string {

	link := s.instanceLink(scope, name)
	if _, err := s.store.Get(link); err != nil {
		writeError(w, notFound("The resource '%s' was not found", link))
		return "no such instance"
	}
	if err := readJSON(r, req); err != nil {
		writeError(w, badRequest("reading the %s request: %v", verb, err))
		return "bad " + verb
	}
	var refused *apiError
	err := s.store.Update(link, func(body map[string]any) error {
		if refused = apply(body); refused != nil {
			return errors.New("refused")
		}
		return nil
	})
	if refused != nil {
		writeError(w, refused)
		return "instance " + name + " " + verb + " refused"
	}
	if err != nil {
		writeError(w, internalError(err))
		return "instance " + name + " " + verb + " failed"
	}
	writeJSON(w, http.StatusOK, s.newOperation(scope, verb, link))
	return "instance " + name + " " + verb
}

// applyNewestInstanceVerb stops, starts or resets an instance, then finishes
// the operation: in the same breath, so DONE is never said before the
// instance reads TERMINATED or RUNNING.
//
// Unless a later verb has been asked of the instance since the n'th: that
// one carries out what the client asked for last, and this one, run after
// it, would undo it. Its operation finishes DONE with nothing done: what the
// client asked for last is what happens, and an error would read as this verb
// failing. No Google page says what GCE answers here; DONE is Nimbus's choice.
func (s *Server) applyNewestInstanceVerb(link, verb, opLink string, n int) {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	if !s.verbs.newest(link, n) {
		s.operations.finish(opLink, nil)
		return
	}
	s.operations.finish(opLink, s.instanceVerbLocked(link, verb))
}

// applyInstanceVerb is a verb carried out whatever was asked since: a restart
// of Nimbus finishing one that was cut short, when nothing newer can be.
func (s *Server) applyInstanceVerb(link, verb, opLink string) {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	s.operations.finish(opLink, s.instanceVerbLocked(link, verb))
}

func (s *Server) instanceVerbLocked(link, verb string) error {
	if !s.store.Wanted(link) {
		return errInstanceDeleted
	}

	ctx, cancel := context.WithTimeout(context.Background(), backgroundTimeout)
	defer cancel()

	m := s.vms.Get(link)
	if m == nil {
		// Its launch failed, or its container is gone. The status has
		// already been moved, so it has to be moved on.
		if verb == "stop" {
			s.setInstanceStatus(link, "TERMINATED", "")
			return nil
		}
		return s.bootFromStore(link)
	}
	if verb == "stop" {
		err := s.vms.Stop(ctx, m)
		if err != nil {
			log.Printf("nimbus: stopping instance: %v", err)
		}
		s.setInstanceStatus(link, "TERMINATED", "")
		return err
	}
	return s.bootAgain(ctx, link, verb, m)
}

// bootAgain is `start` and `reset`: a boot AFTER the first, which has to
// read the instance's CURRENT metadata rather than the spec the create
// registered.
//
// Two things used to be missed, both measured on 2026-12-10 and both
// silent. A changed `startup-script` never ran: it is baked into container
// env at `docker run`, a container's environment cannot be changed, and
// Resume is `docker start` of the same container -- so the ORIGINAL script
// re-ran while the metadata server, which reads the store on every
// request, answered the new one. And a changed `nimbus-image` never took
// effect at all, not even across a stop/start, because Resume does not
// look at the image.
//
// Google's Linux startup-script page puts `startup-script` in an
// order-of-execution table as running "First during each boot after the
// initial boot", so the first of those is a fidelity fix. The second is
// NIMBUS'S CHOICE -- `nimbus-image` is Nimbus's own metadata key and no
// Google page describes it -- and "takes effect at the next boot" is the
// lifecycle chosen, because that is when a machine would pick up a new
// boot disk.
//
// The container is REPLACED only when the image changed, never merely
// because the script did. A replacement necessarily starts from a fresh
// filesystem, which is the whole point when the image is different and
// would be data loss otherwise: Resume is deliberately not Start, so that
// an ordinary stop/start keeps the instance's disk. The script is applied
// by exec instead, so a boot that only changed the script keeps everything
// the instance had written.
func (s *Server) bootAgain(ctx context.Context, link, verb string, m *vm.Instance) error {
	res, err := s.store.Get(link)
	if err != nil {
		return errInstanceDeleted
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body, &body); err != nil {
		return err
	}
	script := metadataValue(body, "startup-script")
	wanted := metadataValue(body, instanceImageKey)
	if wanted == "" {
		wanted = dockerImageFor(sourceImageOf(body))
	}

	if wanted != m.Image {
		// A different image is a different machine: the old container
		// cannot be started into it, so it goes and a fresh one takes its
		// place, under the same resource id and name.
		fresh := *m
		fresh.Image = wanted
		fresh.UserData = script
		fresh.Container = ""
		if err := s.vms.Delete(ctx, m); err != nil {
			log.Printf("nimbus: replacing instance container: %v", err)
		}
		if err := s.vms.Start(ctx, &fresh); err != nil {
			log.Printf("nimbus: %sing instance on its new image: %v", verb, err)
			s.setInstanceStatus(link, "TERMINATED", "")
			return err
		}
		// A fresh container gets a fresh SSH port, and `nimbus ssh` is a
		// separate process that reads it from the store.
		s.sshRecord(link, fresh.SSHPort)
		s.setInstanceStatus(link, "RUNNING", fresh.Container)
		return nil
	}

	m.UserData = script
	boot := s.vms.Resume
	if verb == "reset" {
		boot = s.vms.Restart
	}
	if err := boot(ctx, m); err != nil {
		log.Printf("nimbus: %sing instance: %v", verb, err)
		s.setInstanceStatus(link, "TERMINATED", "")
		return err
	}
	s.setInstanceStatus(link, "RUNNING", m.Container)
	return nil
}

// internalIPFor derives an address from the instance's link, so it is the
// same on every read -- a value that differed would be a permanent diff,
// the Content-MD5 lesson again. 10.128.0.0/9 is GCE's default auto-mode
// range, which is what a reader expects to see.
func internalIPFor(link string) string {
	sum := sha256.Sum256([]byte("nimbus/gcp/ip/" + link))
	// .2 upwards: GCE reserves the first addresses of a subnet, and .1 is
	// the gateway.
	return fmt.Sprintf("10.128.%d.%d", int(sum[0])%256, 2+int(sum[1])%250)
}

// fingerprintOf is a short DERIVED token. Compute sends a fingerprint back
// on every update to detect a concurrent write; nothing here does optimistic
// concurrency, so there is nothing to lose by deriving it and a stable read
// to gain -- the same reasoning as Azure's etags.
func fingerprintOf(seed string) string {
	sum := sha256.Sum256([]byte("nimbus/gcp/fingerprint/" + seed))
	return base64.StdEncoding.EncodeToString(sum[:8])
}

// serveAggregatedInstances answers `GET
// /compute/v1/projects/{p}/aggregated/instances`, which is how **gcloud**
// lists instances -- across every zone at once, rather than the zonal
// collection the Terraform provider uses:
//
//	gcloud compute instances list
//	  -> /compute/v1/projects/nimbus-local/aggregated/instances
//	     ?includeAllScopes=True&maxResults=500
//
// Two clients, two paths, one resource. The same split `gcloud run` and the
// Cloud Run provider have, and worth knowing before assuming a collection
// is served just because one client can read it.
//
// The answer is a MAP keyed by scope, not a list: items["zones/{z}"]
// carries that zone's instances. A client reading items as an array finds
// nothing.
func (s *Server) serveAggregatedInstances(w http.ResponseWriter, r *http.Request) string {
	if r.Method != http.MethodGet {
		writeError(w, notFound("Nimbus does not implement %s %s yet", r.Method, r.URL.Path))
		return "aggregated instances " + r.Method
	}

	var rows []listRow
	for _, res := range s.store.List(func(res *core.Resource) bool {
		return res.Cloud == "gcp" && res.Type == TypeInstance
	}) {
		var body map[string]any
		if json.Unmarshal(res.Body, &body) != nil {
			continue
		}
		zone := lastSegment(str(body["zone"]))
		if zone == "" {
			zone = res.Location
		}
		rows = append(rows, rowOf(res, "zones/"+zone))
	}
	return s.answerAggregated(w, r, rows, "compute#instance", "instances", "zones/"+s.cfg.Zone)
}
