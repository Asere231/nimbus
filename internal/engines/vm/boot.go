package vm

import (
	"encoding/base64"
	"strings"
)

// BootLogPath is where an instance's boot output lands, on every cloud.
// Exported because the engine waits for it and `nimbus ssh` examples name
// it: one definition, so the script and the wait cannot drift apart.
const BootLogPath = "/var/log/nimbus-boot.log"

// BootScriptPath is where the boot script is written inside the instance,
// and bootMarkerPath records that the FIRST boot has happened.
//
// The marker is what stops a changed boot script being ignored. The script
// travels in an environment variable baked in at `docker run`, and a
// container's environment cannot be changed afterwards -- so a restart was
// re-running the ORIGINAL script, whatever the instance's metadata said by
// then. Measured on 2026-12-10: `gcloud compute instances add-metadata`
// changed `startup-script`, the metadata SERVER answered the new one (it
// reads the store on every request), and a stop/start re-ran the old one.
// Two sources of truth disagreeing, with nothing failing.
//
// Real GCE does not work that way. Google's Linux startup-script page
// (read 2026-12-10) puts `startup-script` in an order-of-execution table
// as running "First during each boot after the initial boot", and says the
// guest agent "reads the script content or URL from the instance's metadata
// and initiates execution" -- so the CURRENT script runs at each boot.
//
// The fix keeps the first boot exactly as it was, which is what the log
// file's timing depends on, and hands later boots to the engine: the
// bootstrap skips the baked script once the marker exists, and Resume
// execs the current one. The alternative -- fetching the script over HTTP
// from the instance's own metadata service, which is what a real guest
// agent does -- is not available here: `debian:12` ships neither curl nor
// wget, and busybox's sh has no /dev/tcp, so there is no portable fetch
// inside the images these instances actually run.
const (
	BootScriptPath = "/var/lib/nimbus/boot-script"
	bootMarkerPath = "/var/lib/nimbus/booted"
)

// The bootstrap an instance runs.
//
// Two decisions in here are worth more than the script itself.
//
// **User data travels in an environment variable, base64-encoded, and is
// decoded inside the container.** It is not interpolated into this command.
// User data is whatever someone wrote -- quotes, backticks, dollar signs,
// newlines -- and splicing it into an `sh -c` string would let an ordinary
// script break the boot, or run something the bootstrap meant to keep
// separate. The same goes for the authorized-keys file. `base64 -d` is in
// busybox and in coreutils, so this works on alpine and on ubuntu alike.
//
// **Nothing here uses `set -e`, and the script ends in a blocking loop.**
// A machine does not exit when its boot script finishes, and a container
// that exits reads as an instance that crashed seconds after the apply --
// which looks like a Nimbus bug and is the first thing anyone would hit.
// Real EC2 does not terminate an instance whose user data failed either, so
// a failing script is reported and stepped over rather than fatal.
//
// The paths are deliberately NOT named after any cloud. EC2 calls this
// user data, GCE calls it a startup script and Azure calls it custom data;
// the engine calls it the boot script and writes /var/log/nimbus-boot.log,
// so an example on any cloud points at the same file. Naming it
// user-data.log was AWS's vocabulary inside a cloud-neutral engine, which
// the GCE example found by looking for a file that was not there.
//
// One sharp edge, measured rather than imagined: a boot script that
// REDIRECTS INTO /var/log/nimbus-boot.log fights the `tee` that captures
// it. Both open the file, the script's stdout then goes to its own
// redirect rather than through the pipe, and what is left is a
// zero-length file -- while the console (`docker logs`) still has
// everything. The console is the source of truth; the file is a
// convenience. Examples echo to stdout and let the capture do the writing.
//
// The log file is TRUNCATED INTO EXISTENCE before anything else runs, and
// the boot script's output is appended rather than written. Without that,
// the file does not exist until the script's pipeline starts, and the
// instance is reachable before then: CI ran `nimbus ssh NAME -- cat
// /var/log/nimbus-boot.log` forty milliseconds after a successful apply
// and got "No such file or directory". The example offers that very
// command as a Terraform output, so it has to work the moment the apply
// returns. An instance with no boot script gets an empty log rather than
// none, which is the honest answer to "what did it print".
//
// Only at the FIRST boot, though: until 2026-12-26 each one emptied it, and an
// Azure VM, whose custom data runs once, lost its log to a deallocate.
//
// A readiness probe polling for the file was written and then thrown away:
// the Docker Fake refuses an uncanned exec, so every test that forgot to
// allow one would have burned the whole timeout and still PASSED -- silent
// slowness instead of a failure, in every future test. Creating the file
// as the bootstrap's second act fixes the measured problem; anything
// wanting the FINISHED log should wait for `nimbus: boot script finished`
// on the console, which is a definite signal rather than a timing guess.
//
// `sleep infinity` is deliberately avoided: busybox does not accept it.
const bootScript = `
mkdir -p /var/lib/nimbus /var/log /root/.ssh 2>/dev/null
[ -f ` + bootMarkerPath + ` ] || : > ` + BootLogPath + `
if [ -n "$NIMBUS_SSH_KEYS" ]; then
  printf '%s' "$NIMBUS_SSH_KEYS" | base64 -d > /root/.ssh/authorized_keys 2>/dev/null
  chmod 700 /root/.ssh 2>/dev/null
  chmod 600 /root/.ssh/authorized_keys 2>/dev/null
fi
echo "nimbus: instance booting"
if [ -n "$NIMBUS_USER_DATA" ] && [ ! -f ` + bootMarkerPath + ` ]; then
  printf '%s' "$NIMBUS_USER_DATA" | base64 -d > ` + BootScriptPath + ` 2>/dev/null
  chmod +x ` + BootScriptPath + ` 2>/dev/null
  echo "nimbus: running the boot script"
  sh ` + BootScriptPath + ` 2>&1 | tee -a ` + BootLogPath + `
  echo "nimbus: boot script finished"
fi
: > ` + bootMarkerPath + ` 2>/dev/null
echo "nimbus: instance ready"
while true; do sleep 3600; done
`

// bootCommand is the container's command: a shell and the script above.
//
// /bin/sh rather than bash, because alpine has no bash, and the script is
// POSIX for the same reason.
func bootCommand() []string {
	return []string{"/bin/sh", "-c", strings.TrimSpace(bootScript)}
}

// authorizedKeys joins public keys into the file's format: one per line.
func authorizedKeys(keys []string) string {
	clean := make([]string, 0, len(keys))
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			clean = append(clean, k)
		}
	}
	if len(clean) == 0 {
		return ""
	}
	return strings.Join(clean, "\n") + "\n"
}

// rebootCommand is what the engine execs on a boot AFTER the first, with
// the instance's CURRENT boot script. The bootstrap has already skipped the
// baked copy, so this is the only script that runs -- which is what makes a
// changed one take effect and an old one not re-run.
//
// The script arrives base64-encoded for the same reason it does at create:
// it is whatever somebody wrote, and splicing it into an `sh -c` string
// would let an ordinary script with a quote in it break the boot.
//
// The output is captured to a file first, then APPENDED to the boot log and
// COPIED to the console. An exec's stdout goes to the exec, not to the
// container's PID 1, so `docker logs` -- which CLAUDE.md calls the source
// of truth for a boot -- would show nothing at all for a restart. Measured:
// the first version of this teed straight to the log file and a real
// container's console never mentioned the new script, so the test looking
// for it timed out after 45 seconds.
//
// Writing to /proc/1/fd/1 is how a process reaches the container's own
// stdout, and it is BEST-EFFORT on purpose: a redirect that cannot be
// opened would make the shell abandon the whole pipeline, so the script
// would not run at all because its output had nowhere to go. The log file
// is written first and unconditionally; the console copy may fail and the
// boot still happened.
func rebootCommand(script string) []string {
	encoded := base64.StdEncoding.EncodeToString([]byte(script))
	return []string{"/bin/sh", "-c", strings.TrimSpace(`
mkdir -p /var/lib/nimbus /var/log 2>/dev/null
printf '%s' "` + encoded + `" | base64 -d > ` + BootScriptPath + ` 2>/dev/null
chmod +x ` + BootScriptPath + ` 2>/dev/null
{ echo "nimbus: running the boot script"
  sh ` + BootScriptPath + ` 2>&1
  echo "nimbus: boot script finished"
} > /var/lib/nimbus/last-boot 2>&1
cat /var/lib/nimbus/last-boot >> ` + BootLogPath + ` 2>/dev/null
cat /var/lib/nimbus/last-boot > /proc/1/fd/1 2>/dev/null || true
`)}
}
