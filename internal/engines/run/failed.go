package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// failedLines is how much of what a failed app printed goes in the error.
// Measured: gunicorn prints 34 lines of its own after the app's exception.
const failedLines = 45

// failedStart is what a start that never became ready returns. For a service
// that asked for ExitIsFailure it stops the container, so a restart policy
// does not run a broken app for ever, and adds the last lines it printed. A
// start that was called off is left alone: whoever called it off clears up.
func (e *Engine) failedStart(ctx context.Context, svc *Service, err error) error {
	if !svc.ExitIsFailure || errors.Is(ctx.Err(), context.Canceled) || e.isClosing() {
		return err
	}
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	out, _ := e.docker.Logs(c, svc.Container, time.Time{})
	_ = e.docker.Stop(c, svc.Container)
	if last := lastLines(out); last != "" {
		var ended *EndedError
		if errors.As(err, &ended) {
			ended.Log = "" // said once, and at more length, below
		}
		return fmt.Errorf("%w\n\nThe last it printed:\n%s\n\nAll of it: docker logs %s", err, last, svc.Container)
	}
	return err
}

// Leftovers removes containers with this engine's role that no service is
// registered for: an app that failed to start is kept for its logs, and a
// shutdown that asks only the registry would leave it. mine says whose they
// are, since every Nimbus on the machine uses the same labels. It returns the
// resources they belonged to.
func (e *Engine) Leftovers(ctx context.Context, mine func(resourceID string) bool) []string {
	var ids []string
	found, _ := e.docker.List(ctx, docker.LabelRole+"="+e.cfg.Role)
	for _, c := range found {
		if id := c.Labels[docker.LabelResource]; mine(id) && e.Get(id) == nil {
			// The whole group: a sidecar carries another role and would not
			// be found by this engine's own.
			group, _ := e.docker.List(ctx, docker.LabelResource+"="+id)
			for _, g := range append(group, c) {
				_ = e.docker.Remove(ctx, strings.TrimPrefix(g.Name, "/"))
			}
			ids = append(ids, id)
		}
	}
	return ids
}
