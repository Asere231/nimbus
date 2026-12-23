package journal

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func read(path string) (*File, []string) {
	var got []string
	return Open(path, func(l []byte) { got = append(got, string(l[:len(l)-1])) }), got
}

func TestAJournalIsReadBackAndRewritten(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "q.log")
	j, _ := read(p)
	j.Add(1, "two")
	j.Add(map[string]int{"n": 3})
	j.Close()
	raw, _ := os.ReadFile(p)
	_ = os.WriteFile(p, append(raw, `{"cut": `...), 0o600) // killed in the middle of a write
	j, got := read(p)
	if len(got) != 3 || got[1] != `"two"` || got[2] != `{"n":3}` {
		t.Fatalf("read back %v", got)
	}
	if j.Stale(0) {
		t.Error("three lines are already stale")
	}
	j.Add("next")
	if _, got = read(p); len(got) != 4 || got[3] != `"next"` {
		t.Fatalf("a change after a cut line: %v", got)
	}
	j.Rewrite("only")
	j.Add("more")
	if _, got = read(p); len(got) != 2 || got[0] != `"only"` {
		t.Fatalf("after a rewrite %v", got)
	}
	for i := 0; i < 1000; i++ {
		j.Add(i)
	}
	if !j.Stale(0) || j.Stale(1) {
		t.Errorf("%d lines", j.lines)
	}
	j.Remove()
	if _, err := os.Stat(p); err == nil {
		t.Error("still there")
	}
	var none *File
	none.Add(1)
	none.Rewrite(1)
	none.Remove()
	none.Close()
}

// full is a file on a disk that fills in the middle of a write.
type full struct {
	*os.File
	room int
}

func (f *full) Write(p []byte) (int, error) {
	if len(p) <= f.room {
		return f.File.Write(p)
	}
	n, _ := f.File.Write(p[:f.room])
	return n, errors.New("no space left on device")
}

func TestAWriteThatIsCutShortTakesNothingWithIt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "q.log")
	j, _ := read(p)
	j.Add("one")
	disk := &full{j.f.(*os.File), 4}
	j.f = disk
	j.Add("lost, for want of space")
	if !j.Stale(1000) {
		t.Error("a file that misses a change is not due to be written again")
	}
	disk.room = 1 << 20
	j.Add("two")
	if _, got := read(p); len(got) != 2 || got[1] != `"two"` {
		t.Fatalf("read back %v", got)
	}
	j.Rewrite("all", "of it")
	if _, got := read(p); len(got) != 2 || got[0] != `"all"` || j.Stale(1000) {
		t.Errorf("after a rewrite %v", got)
	}
	left, _ := filepath.Glob(p + "*")
	if len(left) != 1 {
		t.Errorf("files left: %v", left)
	}
}
