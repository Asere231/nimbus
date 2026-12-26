package azure

import (
	"context"
	"encoding/base64"
	"log"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/vm"
)

// Virtual machines, which really run: one container per VM, on the
// cloud-neutral engine in internal/engines/vm.
//
// Azure started from the opposite place to the other two clouds. The type
// is already in the spec table (internal/azure/spectypes_gen.go), so an
// `azurerm_linux_virtual_machine` applied before a line of this file
// existed -- in one second, with a NIC and an OS disk, because ARM's
// generic path already stored the JSON. What was missing was that nothing
// ran. This file is about making it real, not about making it accepted.
//
// Four things measured against azurerm 4.x, all of which differ from EC2
// and GCE:
//
// **azurerm validates the SSH key client-side.** It decodes
// admin_ssh_key.public_key and fails with `decoding
// "admin_ssh_key.0.public_key" for public key data` before any request is
// sent. The aws provider accepted an obviously fake key; this one does
// not, so the example carries a real (throwaway) public key.
//
// **An empty object echoed back is not the same as absent.** azurerm sends
// `additionalCapabilities: {}` and, reading that back, flattens it into an
// `additional_capabilities` block with hibernation_enabled = false and
// ultra_ssd_enabled = false -- which its configuration does not have, so
// every plan wants to remove it. Measured: a clean apply followed by a
// dirty plan, with nothing in the diff explaining where the block came
// from. So an empty one is dropped.
//
// **The image is a publisher/offer/sku triple**, not an id and not a
// single name: Canonical / ubuntu-24_04-lts / server. Like GCE's image
// name and unlike an AMI id it says what it is, so the container image is
// derived from it rather than needing a tag.
//
// **Custom data is base64 in the body**, the same shape EC2's UserData
// arrives in, where GCE puts a startup script in metadata.

const typeVirtualMachine = "Microsoft.Compute/virtualMachines"

// DefaultVMImage backs an image reference nothing else matches.
const DefaultVMImage = "alpine:3.20"

// vmImageAliases maps the offer or sku half of an Azure image reference to
// a container image. Longest match wins.
//
// These are real base images, so a custom-data script that runs apt is
// running the real thing. They are not Azure's images: there is no kernel,
// no waagent and no cloud-init, which is why the list is short rather than
// an attempt at a catalogue.
var vmImageAliases = []struct{ prefix, image string }{
	{"ubuntu-24_04", "ubuntu:24.04"},
	{"ubuntu-22_04", "ubuntu:22.04"},
	{"ubuntu-20_04", "ubuntu:20.04"},
	{"0001-com-ubuntu-server-jammy", "ubuntu:22.04"},
	{"0001-com-ubuntu-server-noble", "ubuntu:24.04"},
	{"ubuntuserver", "ubuntu:22.04"},
	{"ubuntu", "ubuntu:24.04"},
	{"debian-12", "debian:12"},
	{"debian-11", "debian:11"},
	{"debian", "debian:12"},
	{"rhel", "rockylinux:9"},
	{"centos", "rockylinux:9"},
	{"almalinux", "almalinux:9"},
	{"alpine", "alpine:3.20"},
}

// vmDockerImage reads the publisher/offer/sku triple and picks a container
// image. The offer is tried first, then the sku, then the publisher.
func vmDockerImage(body map[string]any) string {
	ref := objAt(body, "properties", "storageProfile", "imageReference")
	for _, key := range []string{"offer", "sku", "publisher"} {
		name := strings.ToLower(strings.TrimSpace(str(ref[key])))
		if name == "" {
			continue
		}
		for _, a := range vmImageAliases {
			if strings.HasPrefix(name, a.prefix) {
				return a.image
			}
		}
	}
	// A custom image, a gallery image or a disk: nothing to read a name
	// out of, so the default stands.
	return DefaultVMImage
}

func registerVMHooks(s *Server) {
	s.registerHook(typeVirtualMachine, Hook{
		BeforePut: func(s *Server, t target, body map[string]any, existing map[string]any) *armError {
			s.fillVM(t, body, existing)
			return nil
		},
		// Provision, not AfterPut: the write answers at once with
		// provisioningState "Creating" and an operation to poll, and the
		// resource reaches Succeeded when the container is really up.
		//
		// Measured why it matters: with AfterPut the apply finished in
		// about a second and the container was still being pulled, so
		// `nimbus ssh` right after a successful apply found nothing
		// running. EC2 waits for the instance to report `running` and GCE
		// polls its operation; azurerm waits on this. Real Azure takes
		// minutes over a VM, so waiting is also the honest shape.
		Provision: func(s *Server, t target, body map[string]any) error {
			return s.bootVM(t.ID, body)
		},
		// The delete is answered once this has returned, so a `terraform
		// destroy` cannot finish with the container still up.
		Teardown: func(ctx context.Context, s *Server, t target) error {
			s.vmMu.Lock()
			defer s.vmMu.Unlock()
			return s.vms.DeleteFor(ctx, t.ID, t.Name)
		},
		Backing: "real",
	})
}

// fillVM sets what the server owns, and prunes what azurerm must not read
// back.
func (s *Server) fillVM(t target, body, existing map[string]any) {
	// What Nimbus knows of the machine: its container, its power, its SSH
	// address. A PUT is the whole body, so without this it forgot them, and
	// what a client sends of them is not taken: az sends back what it read,
	// and anybody could have named another machine's container.
	mine := func(k string) bool { return strings.HasPrefix(strings.ToUpper(k), "NIMBUS") } // upper: Go reads "nimbuſ" as "nimbus" too
	for k := range body {
		if mine(k) {
			delete(body, k)
		}
	}
	for k, v := range existing {
		if mine(k) {
			body[k] = v
		}
	}
	props, ok := body["properties"].(map[string]any)
	if !ok {
		props = map[string]any{}
		body["properties"] = props
	}

	// Derived, never generated: azurerm re-reads vmId on every refresh, so
	// a fresh GUID each time would be a permanent diff. The same rule as
	// the AKS kubeconfig and an etag.
	props["vmId"] = identityGUID(t.ID, "vmId")
	props["timeCreated"] = time.Now().UTC().Format(time.RFC3339)
	if was := str(objAt(existing, "properties")["timeCreated"]); was != "" {
		props["timeCreated"] = was
	}
	props["provisioningState"] = "Succeeded"

	// An empty additionalCapabilities is DROPPED. azurerm sends `{}` and
	// then flattens what it reads back into a block with two false fields
	// that its configuration does not have -- a clean apply followed by a
	// plan that wants to remove something nobody wrote. Absent is the only
	// answer that round-trips.
	if caps, ok := props["additionalCapabilities"].(map[string]any); ok && len(caps) == 0 {
		delete(props, "additionalCapabilities")
	}

	// A write that names no image does not ask for another one. `az vm update`
	// sends imageReference as null, whatever it changes (az 2.90.0, 2026-12-26):
	// read as a different image, that replaced the machine for a tag.
	if storageProfile, ok := props["storageProfile"].(map[string]any); ok && storageProfile["imageReference"] == nil {
		if was := objAt(existing, "properties", "storageProfile")["imageReference"]; was != nil {
			storageProfile["imageReference"] = was
		}
	}

	// The OS disk gets the name Azure would give it, so a client reading
	// osDisk.name finds one.
	if storageProfile, ok := props["storageProfile"].(map[string]any); ok {
		if osDisk, ok := storageProfile["osDisk"].(map[string]any); ok {
			if str(osDisk["name"]) == "" {
				osDisk["name"] = t.Name + "_OsDisk_1_" + strings.ReplaceAll(identityGUID(t.ID, "osDisk"), "-", "")
			}
			if str(osDisk["createOption"]) == "" {
				osDisk["createOption"] = "FromImage"
			}
			if str(osDisk["osType"]) == "" {
				osDisk["osType"] = "Linux"
			}
			if _, has := osDisk["diskSizeGB"]; !has {
				osDisk["diskSizeGB"] = float64(30)
			}
		}
	}
}

// bootVM starts the container and records it.
func (s *Server) bootVM(id string, body map[string]any) error {
	s.vmMu.Lock()
	defer s.vmMu.Unlock()
	if !s.store.Wanted(id) {
		return nil // deleted before it finished booting
	}

	// A write to a machine that is there already does not boot it. Its tags,
	// its size and its keys change without that, and booting it replaced the
	// container and everything in it, and would have switched on one that is
	// off. Another image is another machine.
	stored := s.storedVM(id)
	if m := s.vms.Get(id); m != nil && str(stored["nimbusContainer"]) == m.Container && m.Image == vmDockerImage(body) {
		return nil
	}
	if err := s.startVM(id, body); err != nil {
		return err
	}
	s.setPower(id, powerRunning)
	return nil
}

// startVM makes the machine and boots it. vmMu is held.
func (s *Server) startVM(id string, body map[string]any) error {
	ctx, cancel := context.WithTimeout(context.Background(), vmStartTimeout)
	defer cancel()

	props, _ := body["properties"].(map[string]any)
	osProfile := objAt(body, "properties", "osProfile")

	// Custom data is base64 in the body, like EC2's UserData.
	script := ""
	if raw := str(osProfile["customData"]); raw != "" {
		if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil {
			script = string(decoded)
		} else {
			script = raw
		}
	}

	m := &vm.Instance{
		ResourceID: id,
		Name:       lastPathSegment(id),
		Image:      vmDockerImage(body),
		UserData:   script,
		PublicKeys: vmPublicKeys(osProfile),
		// The VM's IMDS, for its managed identity's token (see
		// vm_identity.go). msal and azure-identity read
		// AZURE_POD_IDENTITY_AUTHORITY_HOST in place of 169.254.169.254,
		// so that is how the VM is told where it is. Every VM gets one,
		// so a VM with no identity is refused the way Azure refuses it
		// rather than finding nothing listening.
		Metadata: s.vmMetadata(id),
		MetadataEnv: func(endpoint, _ string) map[string]string {
			return map[string]string{"AZURE_POD_IDENTITY_AUTHORITY_HOST": endpoint}
		},
		// The rest of Azure's instance metadata is not served, so it is
		// given as environment variables instead.
		Env: map[string]string{
			"NIMBUS_VM_NAME":     lastPathSegment(id),
			"NIMBUS_VM_ID":       str(props["vmId"]),
			"NIMBUS_VM_LOCATION": str(body["location"]),
			"NIMBUS_VM_SIZE":     str(objAt(props, "hardwareProfile")["vmSize"]),
		},
	}
	if err := s.vms.Start(ctx, m); err != nil {
		log.Printf("nimbus: virtual machine %s failed to start: %v", m.Name, err)
		// Returned, not swallowed: the resource then reaches Failed and
		// the operation carries the reason, which is what a client shows.
		return err
	}
	// Recorded so `nimbus ssh` -- a separate process, which cannot see the
	// engine -- can find the container. The same field name AWS and GCP
	// use, so that command needs no per-cloud table.
	return s.store.Update(id, func(stored map[string]any) error {
		stored["nimbusContainer"] = m.Container
		return nil
	})
}

// vmPublicKeys reads the keys out of linuxConfiguration.ssh.publicKeys,
// which is where azurerm puts admin_ssh_key.
func vmPublicKeys(osProfile map[string]any) []string {
	ssh := objAt(osProfile, "linuxConfiguration", "ssh")
	entries, _ := ssh["publicKeys"].([]any)
	var keys []string
	for _, e := range entries {
		if entry, ok := e.(map[string]any); ok {
			if k := str(entry["keyData"]); k != "" {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// vmStartTimeout bounds starting a container, which includes pulling its
// image -- most of a first run.
const vmStartTimeout = 10 * time.Minute

// objAt walks a path of nested objects, returning an empty map rather than
// nil so a caller can read a field without checking at every level.
func objAt(body map[string]any, path ...string) map[string]any {
	cur := body
	for _, key := range path {
		next, ok := cur[key].(map[string]any)
		if !ok {
			return map[string]any{}
		}
		cur = next
	}
	return cur
}

// lastPathSegment is the resource's own name out of an ARM id.
func lastPathSegment(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		return id[i+1:]
	}
	return id
}
