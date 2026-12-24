package run

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

// Probe is a health check of a container, on the port the service publishes.
type Probe struct {
	Kind    string // "http", "tcp" or "grpc"
	Path    string
	Headers http.Header
	Service string // what a gRPC check asks about

	Delay, Timeout, Period time.Duration
	Failures, Successes    int // in a row, to change its mind
}

// Check asks once.
func (p *Probe) Check(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	address := fmt.Sprintf("127.0.0.1:%d", port)
	switch p.Kind {
	case "http":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+p.Path, nil)
		if err != nil {
			return err
		}
		for k, v := range p.Headers {
			req.Header[k] = v
		}
		if host := p.Headers.Get("Host"); host != "" {
			req.Host = host
		}
		resp, err := probeClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 399 {
			return fmt.Errorf("GET %s answered %d", p.Path, resp.StatusCode)
		}
		return nil
	case "grpc":
		return p.checkGRPC(ctx, address)
	}
	return checkTCP(ctx, address)
}

// probeClient does not follow a redirect: a 3xx is an answer, and a good one.
var probeClient = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// checkTCP reports whether something in the container listens. Docker's own
// forwarder accepts a connection to a published port in any case, and closes
// it when nobody is behind it, so accepting one proves nothing: it has to stay
// open.
func checkTCP(ctx context.Context, address string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	_, err = conn.Read(make([]byte, 1))
	if timeout, ok := err.(net.Error); err == nil || ok && timeout.Timeout() {
		return nil
	}
	return fmt.Errorf("nothing listens: %w", err)
}

// checkGRPC calls grpc.health.v1.Health/Check. The two messages are small
// enough to write out: a string in field 1, and a number in field 1, where 1
// is SERVING.
func (p *Probe) checkGRPC(ctx context.Context, address string) error {
	var message []byte
	if p.Service != "" {
		message = append([]byte{0x0a}, binary.AppendUvarint(nil, uint64(len(p.Service)))...)
		message = append(message, p.Service...)
	}
	frame := binary.BigEndian.AppendUint32([]byte{0}, uint32(len(message)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/grpc.health.v1.Health/Check", bytes.NewReader(append(frame, message...)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	transport := h2c()
	defer transport.CloseIdleConnections()
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
	if err != nil {
		return err
	}
	status := resp.Trailer.Get("Grpc-Status")
	if status == "" {
		status = resp.Header.Get("Grpc-Status")
	}
	if status != "0" {
		return fmt.Errorf("the gRPC health check answered status %s", strconv.Quote(status))
	}
	if len(body) != 7 || body[5] != 0x08 || body[6] != 1 {
		return fmt.Errorf("the gRPC health check says it is not serving")
	}
	return nil
}

// h2c is HTTP/2 without TLS, which is what a container that speaks gRPC has.
func h2c() *http.Transport {
	t := &http.Transport{Protocols: new(http.Protocols)}
	t.Protocols.SetUnencryptedHTTP2(true)
	return t
}

// waitProbe waits for a service's startup probe, as often as it says.
func (e *Engine) waitProbe(ctx context.Context, svc *Service, container string, port int) error {
	p := svc.Startup
	pause := func(d time.Duration) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
			return nil
		}
	}
	if err := pause(p.Delay); err != nil {
		return err
	}
	var last error
	for failed := 0; failed < p.Failures; {
		if e.isClosing() {
			return errShuttingDown(svc)
		}
		if err := docker.Ended(ctx, e.docker, container); err != nil {
			return err
		}
		began := time.Now()
		if last = p.Check(ctx, port); last == nil {
			return nil
		}
		// A container that is only just starting refuses a connection at once,
		// and a probe every 240 seconds would find it 240 seconds later. A
		// connection the application does not see, so until the period is over
		// it is tried again; a request it does see is made when it is due.
		for time.Since(began) < p.Period {
			wait := p.Period - time.Since(began)
			if p.Kind == "tcp" {
				wait = min(wait, 100*time.Millisecond)
			}
			if err := pause(wait); err != nil {
				return fmt.Errorf("%w: %v\n\nCheck `docker logs %s`", err, last, container)
			}
			if e.isClosing() {
				return errShuttingDown(svc)
			}
			if err := docker.Ended(ctx, e.docker, container); err != nil {
				return err
			}
			if p.Kind == "tcp" {
				if last = p.Check(ctx, port); last == nil {
					return nil
				}
			}
		}
		failed++
	}
	return fmt.Errorf("the container did not start and listen: its startup probe failed %d time(s): %v\n\nCheck `docker logs %s`", p.Failures, last, container)
}
