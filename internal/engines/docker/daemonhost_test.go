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
func stubDocker(t *testing.T, versionLine, osLine, gateway string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stub is a shell script; the probe is platform-independent")
	}
	path := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"  version) " + answer(versionLine) + " ;;\n" +
		"  info) " + answer(osLine) + " ;;\n" +
		"  network) " + answer(gateway) + " ;;\n" +
		"  *) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// answer maps a stub reply: "" is a command that FAILS, and the sentinel
// "<empty>" is one that succeeds while printing nothing -- the shape a
// range template produces for an empty IPAM.Config, which is different
// from docker refusing the question and must be tested separately.
func answer(s string) string {
	if s == "" {
		return "exit 1"
	}
	if s == "<empty>" {
		return "echo ''"
	}
	return "echo '" + s + "'"
}

// probe drives the ordinary path, where `docker version` answers.
func probe(t *testing.T, platform, gateway string) string {
	t.Helper()
	c := &CLI{Binary: stubDocker(t, platform, "", gateway), Timeout: 5 * time.Second}
	return daemonHostAddress(context.Background(), c)
}

// probeViaInfo drives the OLDER-daemon path: `docker version` carries no
// Server.Platform.Name, so the probe falls back to the heavier
// `docker info`.
func probeViaInfo(t *testing.T, osLine, gateway string) string {
	t.Helper()
	c := &CLI{Binary: stubDocker(t, "", osLine, gateway), Timeout: 5 * time.Second}
	return daemonHostAddress(context.Background(), c)
}

// Docker Desktop runs the daemon in a VM, where host.docker.internal is
// the only name that reaches the host process -- measured on 29.9.2, with
// localhost being the VM and the bridge gateway timing out. So Desktop
// must keep that name even though a gateway is discoverable.
func TestOnDockerDesktopTheDaemonReachesTheHostByName(t *testing.T) {
	if got := probe(t, "Docker Desktop 4.98.0 (245422)", "172.17.0.1"); got != HostAlias {
		t.Errorf("got %q, want %q", got, HostAlias)
	}
}

// Docker Engine runs the daemon as an ordinary host process, where
// host.docker.internal does not resolve at all: there is no --add-host for
// something that is not a container. CI measured the consequence --
// `docker login` failed with "lookup host.docker.internal on
// 127.0.0.53:53: no such host" -- so Engine must get the gateway.
func TestOnDockerEngineTheDaemonReachesTheHostByGateway(t *testing.T) {
	if got := probe(t, "Docker Engine - Community", "172.17.0.1"); got != "172.17.0.1" {
		t.Errorf("got %q, want the bridge gateway", got)
	}
}

// The gateway is DISCOVERED, never assumed: a daemon on a machine whose
// bridge sits elsewhere must get its own address. A test using only
// 172.17.0.1 would pass against a hard-coded constant.
func TestTheGatewayIsReadFromDockerRatherThanAssumed(t *testing.T) {
	if got := probe(t, "Docker Engine - Community", "10.255.0.1"); got != "10.255.0.1" {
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
			if got := probeViaInfo(t, tc.osLine, tc.gateway); got != HostAlias {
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

// An empty IPAM.Config makes the range template print NOTHING while
// exiting zero, which is not the same as docker refusing the question.
// The old `index .IPAM.Config 0` form was a template ERROR here: docker
// exited non-zero and the probe fell back to a name that does not resolve
// on Engine -- the very bug it exists to fix. Either way the answer is the
// fallback, but this is the path that must not be a crash or an empty
// realm.
func TestAnEmptyBridgeConfigFallsBackRatherThanYieldingNothing(t *testing.T) {
	if got := probe(t, "Docker Engine - Community", "<empty>"); got != HostAlias {
		t.Errorf("got %q, want %q", got, HostAlias)
	}
}

// A range over several configs prints them space separated, so the first
// non-empty field is the answer -- never the whole string, which would be
// a realm host of "172.17.0.1 10.0.0.1" and resolve to nothing.
func TestSeveralBridgeConfigsTakeTheFirstGateway(t *testing.T) {
	if got := probe(t, "Docker Engine - Community", "172.17.0.1 10.0.0.1"); got != "172.17.0.1" {
		t.Errorf("got %q, want the first gateway", got)
	}
}

// An older daemon carries no Server.Platform.Name, so the probe falls back
// to `docker info` and the host OS. Both answers still have to be right:
// Desktop by name, anything else by gateway.
func TestAnOlderDaemonIsReadThroughInfoInstead(t *testing.T) {
	if got := probeViaInfo(t, "Docker Desktop", "172.17.0.1"); got != HostAlias {
		t.Errorf("Desktop via info: got %q, want %q", got, HostAlias)
	}
	if got := probeViaInfo(t, "Ubuntu 24.04.3 LTS", "172.17.0.1"); got != "172.17.0.1" {
		t.Errorf("Engine via info: got %q, want the gateway", got)
	}
}
