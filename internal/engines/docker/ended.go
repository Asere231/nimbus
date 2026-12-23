package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// A container that has died while something waits for it to be ready.
//
// Until 2026-12-23 most of the readiness loops polled a port and never
// looked at the container behind it, so one that had exited after three
// seconds was waited on for the whole timeout and the error named whatever
// had not answered: "only 0 of 1 nodes joined within 5m0s" for a k3s whose
// process had ended. Every loop that waits on a container asks Ended too.

// EndedError is a container whose process ended, or that is gone, while it
// was being waited for.
type EndedError struct {
	Container string
	Code      int
	Log       string // the last lines it printed
	Gone      bool   // there is no such container any more
}

func (e *EndedError) Error() string {
	if e.Gone {
		return fmt.Sprintf("the container %s is gone: something removed it while it was starting", e.Container)
	}
	msg := fmt.Sprintf("the container's process ended as it started (exit code %d)", e.Code)
	if e.Log != "" {
		msg += "; its last log lines:\n" + e.Log
	}
	return msg + "\n\nCheck `docker logs " + e.Container + "`"
}

// Ended is an *EndedError when the container's process has ended, and nil
// when it has not or when Docker did not answer: no answer says nothing
// about the container.
func Ended(ctx context.Context, d Client, name string) error {
	c, err := d.Inspect(ctx, name)
	var nf *NotFoundError
	if errors.As(err, &nf) {
		return &EndedError{Container: name, Gone: true}
	}
	if err != nil || c.Running || (c.Status != "exited" && c.Status != "dead") {
		return nil
	}
	out, _ := d.Logs(ctx, name, time.Time{})
	return &EndedError{Container: name, Code: c.ExitCode, Log: LastLines(out)}
}

const (
	lastLogLines = 6
	lastLogWidth = 300
)

// LastLines is the end of a log, short enough to go into an error.
func LastLines(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > lastLogLines {
		lines = lines[len(lines)-lastLogLines:]
	}
	for i, l := range lines {
		if l = strings.TrimSpace(l); len(l) > lastLogWidth {
			l = strings.ToValidUTF8(l[:lastLogWidth], "") + "..."
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// ReadFile reads one file out of a container with `docker cp`, which starts
// no process in it and works on one that has stopped.
func (c *CLI) ReadFile(ctx context.Context, name, path string) ([]byte, error) {
	out, err := c.run(ctx, "cp", name+":"+path, "-")
	if err != nil {
		var nf *NotFoundError
		if errors.As(err, &nf) {
			return nil, &NotFoundError{Name: name}
		}
		return nil, err
	}
	// `docker cp ... -` writes a tar archive holding the one file.
	r := tar.NewReader(bytes.NewReader(out))
	for {
		h, err := r.Next()
		if err != nil {
			return nil, fmt.Errorf("docker cp %s:%s: no file in what it answered: %w", name, path, err)
		}
		if h.Typeflag == tar.TypeReg {
			return io.ReadAll(r)
		}
	}
}

// ReadFile returns what Files holds for a path.
func (f *Fake) ReadFile(ctx context.Context, name, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("cp %s:%s", name, path)
	if err := f.check(); err != nil {
		return nil, err
	}
	if _, ok := f.containers[name]; !ok {
		return nil, &NotFoundError{Name: name}
	}
	if out, ok := f.Files[path]; ok {
		return out, nil
	}
	return nil, fmt.Errorf("fake docker: no file %s in %s", path, name)
}
