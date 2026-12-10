package vm

import (
	"context"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Finding instances again after Nimbus restarts.
//
// With KeepRunning set the containers outlive the process, so a fresh
// Nimbus has to adopt them rather than start a second set. Everything it
// needs is on the containers themselves: the resource id and the instance
// name are labels.
//
// An adopted instance DOES get its metadata listener back, on the port it
// had before -- which is the only port that is any use, since the
// environment variable telling the container where to look was fixed when
// the container started. This comment used to say the port "would be a
// different one", and that was true only because nothing recorded it: SSH
// has recorded nimbusSSHPort since Milestone 11 and metadata simply never
// did. Measured 2026-12-10: after a --persist restart nothing listened on
// the instance's metadata port, SSH came back on a new one, and a request
// from inside the container answered "Network is unreachable" while the
// instance read `running`.
//
// Config.Metadata is what makes it possible: the handler and the recorded
// port both belong to the cloud, and reattach builds its own Instance. If
// the port has been taken in the meantime there is no listener, which is
// the honest state this comment used to describe -- an instance cannot be
// told to look somewhere else.

// Found is one adopted instance.
type Found struct {
	ResourceID string
	Name       string
	Container  string
	Running    bool
	// Status is Docker's word for the container's state. A container in a
	// restart loop reads "restarting" with Running still true, so a caller
	// asking "is it up" needs both.
	Status string
}

// Reattach adopts every instance this engine's containers describe.
//
// keep decides which resource ids are still wanted; a container whose
// resource has been deleted is left alone rather than adopted, since
// something else is responsible for cleaning it up.
func (e *Engine) Reattach(ctx context.Context, keep func(resourceID string) bool) []Found {
	if err := e.docker.Available(ctx); err != nil {
		return nil
	}
	containers, err := e.docker.List(ctx, docker.LabelRole+"=instance")
	if err != nil {
		return nil
	}

	var found []Found
	for _, c := range containers {
		id := c.Labels[docker.LabelResource]
		// Another cloud's instances carry the same role label. They are
		// told apart by `keep`, not by the container name: a resource id is
		// already cloud-shaped -- an ARN, an ARM path, a self link -- so
		// the plugin recognising its own is both simpler and surer than
		// matching a prefix. Same division as k3s.Reattach.
		if id == "" || (keep != nil && !keep(id)) {
			continue
		}
		i := &Instance{
			ResourceID: id,
			Name:       c.Labels[docker.LabelInstance],
			Image:      c.Image,
			Container:  c.Name,
		}
		if m := e.cfg.Metadata; m != nil && m.Handler != nil {
			i.Metadata = m.Handler(id)
		}
		e.Put(i)
		if c.Running {
			// Metadata first: a credential path that is dead while the
			// instance reads `running` is the quietest way for this to be
			// wrong. false, because this container's environment already
			// names a port -- see serveMetadata.
			_ = e.serveMetadata(i, false)
			// SSH is the host's own listener, so unlike metadata nothing
			// inside the container has to agree with its port: serving
			// it again on the recorded one is all a client needs.
			_ = e.serveSSH(i)
		}
		found = append(found, Found{
			ResourceID: id, Name: i.Name, Container: c.Name, Running: c.Running, Status: c.Status,
		})
	}
	return found
}
