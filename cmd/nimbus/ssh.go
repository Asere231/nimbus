package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
)

// `nimbus ssh` -- a shell on an instance.
//
// It is not SSH: it is `docker exec`, and needs no key. Real SSH exists
// too -- every instance answers `ssh -i key user@127.0.0.1 -p PORT`,
// served from the host (internal/engines/vm/ssh.go) -- and `--print` prints
// that command for an instance rather than running anything. The command
// is called `ssh` because that is the thing a reader is looking for.
//
// It is also cloud-neutral, and stays that way without a per-cloud table:
// it asks the running Nimbus for every resource and picks the ones whose
// body records a backing container. An EC2 instance records
// `nimbusContainer`; when GCE and Azure instances record theirs the same
// way, this works for them with no change here.

func sshCLI(args []string) {
	fs := flag.NewFlagSet("ssh", flag.ExitOnError)
	uiPort := fs.Int("ui-port", 4700, "the port Nimbus serves the visualizer on")
	host := fs.String("host", "localhost", "hostname Nimbus is reachable on")
	shell := fs.String("shell", "", "shell to run (default: sh, or bash if the image has it)")
	printOnly := fs.Bool("print", false, "print the real ssh command for the instance instead of running a shell")

	// The instance name comes before the flags, because Go's flag package
	// stops at the first non-flag argument: `ssh web --shell bash` would
	// otherwise leave --shell unparsed, which is how anyone would type it.
	// Everything after `--` is the command to run instead of a shell.
	name, rest := "", args
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		name, rest = rest[0], rest[1:]
	}
	var command []string
	for i, a := range rest {
		if a == "--" {
			command = rest[i+1:]
			rest = rest[:i]
			break
		}
	}
	_ = fs.Parse(rest)
	if name == "" {
		fmt.Fprintln(os.Stderr, "usage: nimbus ssh INSTANCE [--shell sh] [-- command...]")
		fmt.Fprintln(os.Stderr, "       nimbus ssh INSTANCE --print")
		fmt.Fprintln(os.Stderr, "\nGives you a shell on an instance. This is `docker exec`, and needs no key.")
		fmt.Fprintln(os.Stderr, "Every instance also answers real SSH on a port of its own; --print shows the command.")
		os.Exit(2)
	}

	base := fmt.Sprintf("http://%s:%d", *host, *uiPort)
	inst, err := findInstance(base, name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "nimbus: %v\n", err)
		os.Exit(1)
	}
	if *printOnly {
		line, err := sshCommandFor(inst)
		if err != nil {
			fmt.Fprintf(os.Stderr, "nimbus: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(line)
		fmt.Fprintln(os.Stderr, "KEY is the private half of the instance's key pair.")
		return
	}
	container := inst.Container

	// A command gets no TTY; an interactive shell does.
	//
	// There is deliberately no "is stdin a terminal?" check. Detecting
	// that needs an ioctl the standard library does not expose, and the
	// obvious stand-in is wrong: /dev/null IS a character device, so
	// os.ModeCharDevice says "terminal" for a process whose stdin is
	// /dev/null -- which is how this first failed, with docker answering
	// "cannot attach stdin to a TTY-enabled container". Asking for a shell
	// means someone is typing; asking for a command means nobody is.
	dockerArgs := []string{"exec", "-i"}
	if len(command) == 0 {
		dockerArgs = append(dockerArgs, "-t")
		sh := *shell
		if sh == "" {
			sh = "sh"
		}
		command = []string{sh}
	}
	dockerArgs = append(dockerArgs, container)
	dockerArgs = append(dockerArgs, command...)

	cmd := exec.Command("docker", dockerArgs...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Docker Desktop prints a "What's next: Try Docker Debug ... ->
	// docker debug nimbus-ec2-web-b640338a" hint after an interactive
	// exec. It is addressed to someone who was thinking about a
	// CONTAINER, and this command exists so that nobody has to: it
	// leaks the generated container name as the parting words of a
	// session about an instance. Measured on Docker Desktop 29.9.2 on
	// macOS; the variable is the documented way to turn it off and is
	// ignored by versions that never print it.
	cmd.Env = append(os.Environ(), "DOCKER_CLI_HINTS=false")
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.ExitCode())
		}
		fmt.Fprintf(os.Stderr, "nimbus: running docker exec: %v\n", err)
		os.Exit(1)
	}
}

// instanceInfo is what an instance records for the CLI: the container
// behind it, and where it answers SSH.
type instanceInfo struct {
	Name      string
	Container string
	SSHPort   int
	SSHUser   string
}

// sshCommandFor is the plain ssh command for an instance. KEY stays a
// placeholder: Nimbus keeps only the public half of a key pair.
func sshCommandFor(i instanceInfo) (string, error) {
	if i.SSHPort == 0 {
		return "", fmt.Errorf("instance %s does not answer SSH: it was started before Nimbus served SSH, "+
			"or Nimbus has no SSH host key. Recreate it, or use `nimbus ssh %s`", i.Name, i.Name)
	}
	user := i.SSHUser
	if user == "" {
		user = "root"
	}
	return fmt.Sprintf("ssh -i KEY -p %d %s@127.0.0.1", i.SSHPort, user), nil
}

// findInstance asks the running Nimbus about an instance, by name or by id.
func findInstance(base, want string) (instanceInfo, error) {
	resp, err := http.Get(base + "/api/resources")
	if err != nil {
		return instanceInfo{}, fmt.Errorf("asking Nimbus for its resources: %w\n\n"+
			"Is it running? Start it with: nimbus start", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return instanceInfo{}, fmt.Errorf("Nimbus answered %s for /api/resources", resp.Status)
	}

	var resources []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
		Body struct {
			Container string `json:"nimbusContainer"`
			SSHPort   int    `json:"nimbusSSHPort"`
			SSHUser   string `json:"nimbusSSHUser"`
		} `json:"body"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&resources); err != nil {
		return instanceInfo{}, fmt.Errorf("reading Nimbus's resources: %w", err)
	}

	var names []string
	for _, r := range resources {
		if r.Body.Container == "" {
			continue // not something with a shell
		}
		names = append(names, r.Name)
		if strings.EqualFold(r.Name, want) || strings.EqualFold(r.ID, want) {
			return instanceInfo{Name: r.Name, Container: r.Body.Container,
				SSHPort: r.Body.SSHPort, SSHUser: r.Body.SSHUser}, nil
		}
	}

	if len(names) == 0 {
		return instanceInfo{}, fmt.Errorf("no instance %q: nothing running has a shell", want)
	}
	sort.Strings(names)
	return instanceInfo{}, fmt.Errorf("no instance %q. Running: %s", want, strings.Join(names, ", "))
}
