package docker

import (
	"context"
	"log"
	"sort"
	"strings"
	"sync"
	"time"
)

// CAPath is where the Nimbus CA is mounted inside every container, when
// there is one. A fixed path rather than a per-cloud choice, so a handler
// or an image can name it without knowing which cloud started it.
const CAPath = "/etc/nimbus/nimbus-ca.pem"

// HostExtras is what a container needs in order to reach Nimbus for
// anything more than an IP address: NAMES, and a certificate authority.
//
// Both exist because of Azure, and neither is Azure-specific here -- an
// engine knows about no cloud, so this carries hostnames and a file path
// and nothing about what they mean.
type HostExtras struct {
	// Aliases are hostnames that must resolve to the machine running
	// Nimbus from inside a container.
	//
	// host.docker.internal is passed unconditionally and is not in this
	// list. These are the ADDRESSABLE data planes: Azure's blob, queue,
	// table and file endpoints, a Key Vault's vaultUri host, a function
	// app and its SCM site. Those are reached by hostname, and nested
	// *.localhost names resolve to 127.0.0.1 -- which inside a container
	// is the container, so the real Azure SDK could not reach blob
	// storage from a Lambda or a Container App at all.
	//
	// There is no wildcard: /etc/hosts holds names, not patterns, so the
	// list is the concrete names that exist when the container starts.
	Aliases []string
	// CAFile is a path on the HOST to the PEM the Azure endpoint's
	// certificate is signed by. It is mounted read-only at CAPath and
	// pointed at by the usual environment variables.
	CAFile string
}

// The provider is process-wide, set once at startup, and consulted before
// every `docker run`.
//
// A field on RunOptions or on CLI would be a per-cloud opt-in, and this
// package's own history says what that costs: --add-host was once going to
// be per-caller, every cloud that needed it had to remember, and the two
// that did not remember were red in CI for three milestones. Each engine
// builds its own docker.Client -- AWS alone builds four -- so there is no
// single client to hang this on either. Here it reaches every container
// from every cloud, including the next one somebody adds.
var (
	extrasMu sync.RWMutex
	extrasFn func() HostExtras
)

// SetHostExtras registers the provider. Passing nil clears it, which is
// what a test does when it is finished.
//
// The provider is called on every Run rather than its result being cached,
// because the set of names GROWS: a storage account created after a
// container started is not in that container's /etc/hosts, and the only
// thing that can be done about it is to be right for the next one. See
// docs/CROSS-CLOUD.md.
func SetHostExtras(fn func() HostExtras) {
	extrasMu.Lock()
	defer extrasMu.Unlock()
	extrasFn = fn
}

// hostExtras resolves the provider, sorted and de-duplicated so the
// command line is stable. A store walked for names hands them back in map
// order otherwise, which would make the flags differ between two runs of
// the same container and any assertion about them a coin toss.
func hostExtras() HostExtras {
	extrasMu.RLock()
	fn := extrasFn
	extrasMu.RUnlock()
	if fn == nil {
		return HostExtras{}
	}
	got := fn()

	seen := map[string]bool{
		// Already passed unconditionally; a provider that repeats it
		// would make docker refuse the duplicate.
		HostAlias: true,
	}
	out := HostExtras{CAFile: got.CAFile}
	for _, name := range got.Aliases {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out.Aliases = append(out.Aliases, name)
	}
	sort.Strings(out.Aliases)
	return out
}

// caEnv is the environment every container gets when a CA is mounted, in a
// fixed order so the command line is stable.
//
// SSL_CERT_FILE and REQUESTS_CA_BUNDLE REPLACE the trust store rather than
// adding to it -- the trap that broke `az` in Milestone 5 -- and that is
// acceptable here and nowhere else: Nimbus is an offline emulator, the
// only TLS endpoint a container can reach is Nimbus itself, and a
// container that cannot verify it fails instead. NODE_EXTRA_CA_CERTS adds
// rather than replaces, which is simply how Node spells it.
//
// A caller's own value WINS, because these are appended before opts.Env
// and docker takes the last -e for a given name. A handler that has been
// given a bundle of its own is not second-guessed.
func caEnv() []string {
	return []string{
		"SSL_CERT_FILE",
		"REQUESTS_CA_BUNDLE",
		"CURL_CA_BUNDLE",
		"NODE_EXTRA_CA_CERTS",
	}
}

// HostAlias is the name every container gets for the machine running
// Nimbus, via --add-host. It is Docker Desktop's own convention and does
// not exist on Docker Engine, which is why runArgs passes it explicitly.
const HostAlias = "host.docker.internal"

// DaemonHostAddress returns the address a process on THIS machine is
// reachable at from the Docker DAEMON, which is not the same question as
// reaching it from inside a container.
//
// The container registry's token realm is why this exists. The realm is
// fetched by the daemon itself, and the daemon sits in a different place
// on the two Dockers:
//
//   - Docker DESKTOP runs it inside a VM. A realm on localhost is that
//     VM, and the bridge gateway times out; host.docker.internal is the
//     only name that reaches the host process. Measured on 29.9.2.
//   - Docker ENGINE runs it as an ordinary host process, where
//     host.docker.internal does not resolve AT ALL -- there is no
//     --add-host for a process that is not a container. Measured by CI:
//     `docker login` failed with "lookup host.docker.internal on
//     127.0.0.53:53: no such host".
//
// The bridge GATEWAY is the address that satisfies both consumers on
// Engine: it is one of the host's own addresses, so the daemon reaches
// it, and it is what host-gateway resolves to inside a container, so
// containerd in the k3s node reaches it too. It is discovered rather
// than hard-coded, because nothing may assume 172.17.0.1.
//
// Anything unexpected falls back to HostAlias, which is what shipped
// before this probe existed: a wrong answer here can only break a
// registry that was already broken on that platform.
func DaemonHostAddress(ctx context.Context) string {
	return daemonHostAddress(ctx, &CLI{Timeout: 30 * time.Second})
}

// daemonHostAddress is DaemonHostAddress with the client handed in, so a
// test can drive every branch against a stub binary instead of needing
// one machine of each kind.
func daemonHostAddress(ctx context.Context, short *CLI) string {
	// `docker version` rather than `docker info`, for cost: measured on
	// Docker Desktop 4.98.0, version takes 0.1s and info takes 2.4s,
	// because info interrogates the daemon for everything it knows. On a
	// loaded CI runner that difference is the difference between
	// answering and timing out -- and a probe that times out falls back
	// to a name that does not resolve on Engine, which is this feature's
	// original bug wearing the probe's clothes. Server.Platform.Name is
	// also the explicit PRODUCT name ("Docker Desktop 4.98.0 (245422)",
	// "Docker Engine - Community") rather than the host OS, so the test
	// below is about the thing it means. Available() already reads
	// `docker version` for its own reason.
	out, err := short.run(ctx, "version", "--format", "{{.Server.Platform.Name}}")
	if err != nil || strings.TrimSpace(string(out)) == "" {
		// An older daemon may not carry Platform.Name. Fall back to the
		// heavier call rather than guessing from nothing.
		out, err = short.run(ctx, "info", "--format", "{{.OperatingSystem}}")
	}
	if err != nil {
		// Nothing is known about the daemon, which includes there being
		// no daemon at all -- the ordinary case for somebody running
		// Nimbus without Docker. Not worth a line of its own.
		return HostAlias
	}
	// Desktop runs the daemon in a VM; anything else runs it here. Matched
	// case-insensitively on the product name rather than on an OS list,
	// which would need a new entry for every distribution that ever runs
	// this.
	if strings.Contains(strings.ToLower(string(out)), "docker desktop") {
		return HostAlias
	}
	// Engine. The gateway is read with a RANGE rather than `index
	// .IPAM.Config 0`, because index on an empty list is a template
	// ERROR: docker exits non-zero, the probe falls back, and the realm
	// silently becomes a name that does not resolve here -- which is the
	// whole bug this probe exists to fix, reintroduced by the probe. A
	// range over an empty list is simply empty.
	gw, err := short.run(ctx, "network", "inspect", "bridge",
		"--format", "{{range .IPAM.Config}}{{.Gateway}} {{end}}")
	if err == nil {
		for _, field := range strings.Fields(string(gw)) {
			if field != "" {
				return field
			}
		}
	}
	// Engine with no gateway to be found. HostAlias is the only answer
	// left and it is known NOT to resolve for a process on this host, so
	// the registry's token realm will be unreachable -- say so, because
	// the alternative is a `docker login` that fails much later with an
	// error naming a hostname and nothing about why it was chosen.
	log.Printf("nimbus: could not read the Docker bridge gateway, so the "+
		"registry token realm will use %s, which does not resolve for a "+
		"process on this host; `docker login` to a Nimbus registry will "+
		"fail (docker info reported %q)", HostAlias, strings.TrimSpace(string(out)))
	return HostAlias
}
