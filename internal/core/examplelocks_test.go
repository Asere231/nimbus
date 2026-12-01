package core

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every example's Terraform lock file must be COMMITTED and must carry a
// hash for every platform Nimbus is used on.
//
// A lock file written by a plain `terraform init` records only the
// platform it ran on, so the next person on a different OS has their
// first `init` silently rewrite it -- which looks like local damage and
// shows up in `git status` for a command they were told to run. The repo
// commits them on purpose, to pin the provider versions each example was
// proven against.
//
// This is a test rather than a note because the note was WRONG in both
// halves. It claimed four examples had no committed lock file (two did --
// `azure-rbac-enforced` keeps one per root module, and the check had
// looked in the wrong directory) and that every other example carried all
// four platforms (seventeen of twenty-five carried one). A hand-maintained
// claim about twenty-five directories is exactly the kind this project
// keeps finding stale.
//
// Regenerate with, in the example's directory:
//
//	terraform providers lock -platform=linux_amd64 -platform=darwin_arm64 \
//	  -platform=darwin_amd64 -platform=windows_amd64

// lockPlatforms is how many platforms each provider must be locked for:
// Linux and Windows on amd64, and both Mac architectures.
const lockPlatforms = 4

var (
	lockProviderLine = regexp.MustCompile(`(?m)^provider "`)
	lockH1Line       = regexp.MustCompile(`"h1:`)
)

func TestEveryExampleLocksEveryPlatform(t *testing.T) {
	root := repoRoot(t)

	// A root module is a directory holding .tf files. Found by walking,
	// because listing them by hand is the thing that drifted.
	var modules []string
	err := filepath.WalkDir(filepath.Join(root, "examples"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Terraform's own working directory, which is not committed.
			if d.Name() == ".terraform" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".tf") {
			dir := filepath.Dir(path)
			for _, seen := range modules {
				if seen == dir {
					return nil
				}
			}
			modules = append(modules, dir)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(modules) == 0 {
		t.Fatal("found no example root modules, so this test proves nothing")
	}

	for _, dir := range modules {
		rel, _ := filepath.Rel(root, dir)
		lock := filepath.Join(dir, ".terraform.lock.hcl")

		body, err := os.ReadFile(lock)
		if err != nil {
			t.Errorf("%s has .tf files and no .terraform.lock.hcl.\n"+
				"Generate one for all four platforms; see the comment on this test.", rel)
			continue
		}

		// A lock file that exists and is IGNORED is the failure that
		// started this: `.terraform*` in a per-example .gitignore also
		// matches `.terraform.lock.hcl`, so one directory's lock file was
		// invisible for several milestones. Checked by reading the
		// .gitignore files rather than by running git, so the test needs
		// no repository.
		if ignored, by := lockIsIgnored(t, root, dir); ignored {
			t.Errorf("%s/.terraform.lock.hcl is ignored by %s.\n"+
				"Use `.terraform/` -- with the slash -- so the glob does not swallow the lock file.",
				rel, by)
		}

		providers := len(lockProviderLine.FindAllString(string(body), -1))
		if providers == 0 {
			t.Errorf("%s/.terraform.lock.hcl names no providers", rel)
			continue
		}
		if got, want := len(lockH1Line.FindAllString(string(body), -1)), providers*lockPlatforms; got < want {
			t.Errorf("%s/.terraform.lock.hcl has %d h1 hashes for %d provider(s); want %d "+
				"(%d platforms each). A `terraform init` on one OS records only that one.",
				rel, got, providers, want, lockPlatforms)
		}
	}
}

// lockIsIgnored reports whether a .gitignore between the repository root
// and dir would swallow the lock file. Deliberately narrow: it looks for
// the one pattern that caused this, rather than reimplementing gitignore.
func lockIsIgnored(t *testing.T, root, dir string) (bool, string) {
	t.Helper()
	for d := dir; strings.HasPrefix(d, root); d = filepath.Dir(d) {
		body, err := os.ReadFile(filepath.Join(d, ".gitignore"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(body), "\n") {
			switch strings.TrimSpace(line) {
			case ".terraform*", ".terraform.lock.hcl", "*.hcl":
				rel, _ := filepath.Rel(root, filepath.Join(d, ".gitignore"))
				return true, rel
			}
		}
	}
	return false, ""
}
