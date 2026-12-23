package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/ui"
)

// `nimbus run -- terraform apply`: run a command and tell Nimbus when it
// begins and ends.
//
// Without it a run is inferred from the gaps between events (core.RunGap), so
// two quick applies merge into one and one with a long silence splits. This
// only marks the two moments. The command is not changed in any way: it keeps
// the terminal, its input and output, and its exit status.

func runCLI(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	uiURL := fs.String("ui", "http://localhost:4700", "the running visualizer to tell")
	name := fs.String("name", "", "what to call the run (default: the command and its next word)")
	_ = fs.Parse(args)
	if fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: nimbus run [--name NAME] -- COMMAND [ARGS]")
		fmt.Fprintln(os.Stderr, "\nExample:\n  nimbus run -- terraform apply")
		os.Exit(2)
	}
	os.Exit(runMarked(*uiURL, *name, fs.Args()))
}

func runMarked(uiURL, name string, command []string) int {
	if name == "" {
		name = runName(command)
	}
	name = clip(name)

	// Looked up before anything is marked, so a typo leaves no run behind.
	path, err := exec.LookPath(command[0])
	if err != nil {
		fmt.Fprintf(os.Stderr, "nimbus run: %v\n", err)
		return 127
	}
	mark, err := postMark(uiURL, ui.RunMarkRequest{Action: "start", Run: core.RunMark{Name: name}})
	if err != nil {
		fmt.Fprintf(os.Stderr, "nimbus run: %v\nIs Nimbus running? The command was not run.\n", err)
		return 1
	}

	cmd := exec.Command(path, command[1:]...)
	cmd.Args[0] = command[0]
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	code := waitFor(cmd)

	mark.Exit = &code
	if _, err := postMark(uiURL, ui.RunMarkRequest{Action: "end", Run: mark}); err != nil {
		fmt.Fprintf(os.Stderr, "nimbus run: the end of the run is not marked: %v\n", err)
	}
	return code
}

// waitFor runs the command to its end and answers the status a shell would.
//
// A signal must not end the wrapper first, or the run would have no end.
// Ctrl-C reaches the command by itself, because the terminal sends it to both,
// and passing it on as well would make two: Terraform takes the second as "stop
// now" and leaves its state behind. Only with no terminal is it passed on.
func waitFor(cmd *exec.Cmd) int {
	signals := make(chan os.Signal, 4)
	// One this process was started to ignore, as nohup does, is left ignored:
	// asking for it would undo that for the command too.
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			signal.Notify(signals, s)
		}
	}
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "nimbus run: %v\n", err)
		return 126
	}
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			select {
			case s := <-signals:
				if s != os.Interrupt || !hasTerminal() {
					_ = cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		fmt.Fprintf(os.Stderr, "nimbus run: %v\n", err)
		return 1
	}
	if ws, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return cmd.ProcessState.ExitCode()
}

// hasTerminal says whether this process has a controlling terminal, which is
// what sends Ctrl-C to the command as well. Windows has no /dev/tty and sends
// it to every process on the console.
func hasTerminal() bool {
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

func postMark(uiURL string, req ui.RunMarkRequest) (core.RunMark, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return core.RunMark{}, err
	}
	client := &http.Client{Timeout: 10 * time.Second}
	res, err := client.Post(strings.TrimRight(uiURL, "/")+"/api/runs", "application/json", bytes.NewReader(body))
	if err != nil {
		return core.RunMark{}, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	var mark core.RunMark
	// An older Nimbus lists its runs here whatever the method.
	if res.StatusCode != 200 || json.Unmarshal(raw, &mark) != nil || mark.ID == "" {
		return mark, fmt.Errorf("%s does not mark runs (it answered %s); it may be an older Nimbus", uiURL, res.Status)
	}
	return mark, nil
}

// runName is the command and the word after it, "terraform apply". It is shown
// in the visualizer and kept in the journal, and a command line may hold a
// password anywhere later ("vault login hunter2"), so it goes no further, and
// not past a word that looks like a flag, a setting or an address.
func runName(command []string) string {
	words := []string{filepath.Base(command[0])}
	for _, w := range command[1:] {
		if len(words) == 2 || w == "" || strings.HasPrefix(w, "-") || strings.ContainsAny(w, "=:@/\\") {
			break
		}
		words = append(words, w)
	}
	return clip(strings.Join(words, " "))
}

// clip shortens a name to what the server takes, between characters.
func clip(s string) string {
	const most = 200
	if len(s) <= most {
		return s
	}
	s = s[:most]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
