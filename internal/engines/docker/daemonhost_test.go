package docker

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// stubDocker writes a script that answers `docker info` with osLine and
// `docker network inspect` with gateway, so every branch of the probe can
// be driven without needing one machine of each kind. An empty answer
// stands for a command that fails.
func stubDocker(t *testing.T, osLine, gateway string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub is a shell script; the probe is platform-independent")
	}
	path := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  info) " + answer(osLine) + " ;;\n" +
		"  network) " + answer(gateway) + " ;;\n" +
		"  *) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func answer(s string) string {
	if s == "" {
		return "exit 1"
	}
	return "echo '" + s + "'"
}

func probe(t *testing.T, osLine, gateway string) string {
	t.Helper()
	c := &CLI{Binary: stubDocker(t, osLine, gateway), Timeout: 5 * time.Second}
	return daemonHostAddress(context.Background(), c)
}

// Docker Desktop runs the daemon in a VM, where host.docker.internal is
// the only name that reaches the host process -- measured on 29.9.2, with
// localhost being the VM and the bridge gateway timing out. So Desktop
// must keep that name even though a gateway is discoverable.
func TestOnDockerDesktopTheDaemonReachesTheHostByName(t *testing.T) {
	if got := probe(t, "Docker Desktop", "172.17.0.1"); got != HostAlias {
		t.Errorf("got %q, want %q", got, HostAlias)
	}
}

// Docker Engine runs the daemon as an ordinary host process, where
// host.docker.internal does not resolve at all: there is no --add-host for
// something that is not a container. CI measured the consequence --
// `docker login` failed with "lookup host.docker.internal on
// 127.0.0.53:53: no such host" -- so Engine must get the gateway.
func TestOnDockerEngineTheDaemonReachesTheHostByGateway(t *testing.T) {
	if got := probe(t, "Ubuntu 24.04.3 LTS", "172.17.0.1"); got != "172.17.0.1" {
		t.Errorf("got %q, want the bridge gateway", got)
	}
}

// The gateway is DISCOVERED, never assumed: a daemon on a machine whose
// bridge sits elsewhere must get its own address. A test using only
// 172.17.0.1 would pass against a hard-coded constant.
func TestTheGatewayIsReadFromDockerRatherThanAssumed(t *testing.T) {
	if got := probe(t, "Debian GNU/Linux 12", "10.255.0.1"); got != "10.255.0.1" {
		t.Errorf("got %q, want the gateway docker reported", got)
	}
}

// Anything unexpected falls back to the name that shipped before the
// probe existed, so a machine this cannot read is no worse off than it
// was. Both failing commands are covered: no daemon at all, and a daemon
// whose bridge cannot be inspected.
func TestAnUnreadableDaemonFallsBackToTheName(t *testing.T) {
	for _, tc := range []struct{ name, osLine, gateway string }{
		{"no daemon", "", ""},
		{"no bridge", "Ubuntu 24.04.3 LTS", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := probe(t, tc.osLine, tc.gateway); got != HostAlias {
				t.Errorf("got %q, want %q", got, HostAlias)
			}
		})
	}
}

// A missing binary is the case where Docker is not installed, which must
// not be a panic or an empty realm.
func TestAMissingDockerFallsBackToTheName(t *testing.T) {
	c := &CLI{Binary: "definitely-not-a-real-binary-nimbus", Timeout: 5 * time.Second}
	if got := daemonHostAddress(context.Background(), c); got != HostAlias {
		t.Errorf("got %q, want %q", got, HostAlias)
	}
}
