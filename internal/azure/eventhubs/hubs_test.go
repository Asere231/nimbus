package eventhubs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/amqp"
)

const id = "/ns/a/eventhubs/h"

type fixture struct {
	*Hubs
	t   *testing.T
	set Settings
	at  time.Time
}

// running is the last one to use a directory. The next stands for a restart,
// so the first lets go of its files, which Windows will not delete while open.
var running = map[string]*Hubs{}

func newFixture(t *testing.T, dir string) *fixture {
	if old := running[dir]; dir != "" && old != nil {
		old.Close()
	}
	f := &fixture{t: t, set: Settings{Partitions: 2, Retention: time.Hour}, at: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	f.Hubs = New(dir, func(string) (Settings, bool) { return f.set, f.set.Partitions > 0 })
	f.now = func() time.Time { return f.at }
	running[dir] = f.Hubs
	t.Cleanup(f.Hubs.Close)
	return f
}

func (f *fixture) send(part int, list ...string) {
	f.t.Helper()
	var ms []*amqp.Message
	for _, s := range list {
		ms = append(ms, &amqp.Message{Body: amqp.DataBody([]byte(s))})
	}
	if aerr := f.Send(id, part, "", ms); aerr != nil {
		f.t.Fatal(aerr)
	}
}

func read(t *testing.T, r *Reader) string {
	t.Helper()
	var out []string
	for {
		d, aerr := r.Next(context.Background(), false)
		if aerr != nil {
			return aerr.Condition
		}
		if d == nil {
			return strings.Join(out, ",")
		}
		m, err := amqp.ParseMessage(d.Payload)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(m.Data()))
	}
}

func (f *fixture) from(filter string) string {
	f.t.Helper()
	r, aerr := f.Read(id, "g", 0, filter, nil, nil)
	if aerr != nil {
		return aerr.Condition
	}
	defer r.Close()
	return read(f.t, r)
}

func TestWhereAReaderStarts(t *testing.T) {
	f := newFixture(t, "")
	f.send(0, "a")
	f.at = f.at.Add(time.Second)
	f.send(0, "b")
	f.at = f.at.Add(time.Second)
	f.send(0, "c")
	ms := f.at.Add(-time.Second).UnixMilli()
	for filter, want := range map[string]string{
		"":                                    "a,b,c",
		"amqp.annotation.x-opt-offset > '-1'": "a,b,c",
		"amqp.annotation.x-opt-offset > '0'":  "b,c",
		"amqp.annotation.x-opt-offset >= '1'": "b,c",
		"amqp.annotation.x-opt-sequence-number > '1'":                   "c",
		"amqp.annotation.x-opt-offset > '2'":                            "",
		"amqp.annotation.x-opt-offset > '@latest'":                      "",
		"amqp.annotation.x-opt-offset > '9'":                            "com.microsoft:argument-out-of-range",
		fmt.Sprintf("amqp.annotation.x-opt-enqueued-time > '%d'", ms):   "c",
		fmt.Sprintf("amqp.annotation.x-opt-enqueued-time >= '%d'", ms):  "b,c",
		fmt.Sprintf("amqp.annotation.x-opt-enqueued-time > '%d'", ms*2): "",
		"amqp.annotation.x-opt-offset < '1'":                            "amqp:invalid-field",
		"amqp.annotation.x-opt-offset > 'x'":                            "amqp:invalid-field",
	} {
		if got := f.from(filter); got != want {
			t.Errorf("%q reads %q, want %q", filter, got, want)
		}
	}
	// Reading takes nothing, and an event is only as old as the retention.
	f.at = f.at.Add(time.Hour - time.Second)
	if got := f.from(""); got != "c" {
		t.Errorf("after an hour: %q", got)
	}
	f.at = f.at.Add(time.Hour)
	i, _ := f.Partition(id, 0)
	if !i.Empty || i.Begin != 3 || i.Last != 2 || i.LastAt.IsZero() {
		t.Errorf("an emptied partition: %+v", i)
	}
}

func TestWhichPartition(t *testing.T) {
	f := newFixture(t, "")
	f.set.Partitions = 4
	for i := 0; i < 8; i++ {
		f.send(-1, "x")
	}
	for p := 0; p < 4; p++ {
		if i, _ := f.Partition(id, p); i.Last != 1 {
			t.Errorf("in turn, partition %d ends at %d", p, i.Last)
		}
	}
	where := func() int {
		for p := 0; p < 4; p++ {
			if i, _ := f.Partition(id, p); i.Last > 1 {
				return p
			}
		}
		return -1
	}
	keyed := func(k string) {
		m := &amqp.Message{Body: amqp.DataBody([]byte("k"))}
		m.MessageAnn = m.MessageAnn.Set(partitionKey, k)
		if aerr := f.Send(id, -1, "", []*amqp.Message{m}); aerr != nil {
			t.Fatal(aerr)
		}
	}
	for i := 0; i < 5; i++ {
		keyed("one")
	}
	if i, _ := f.Partition(id, where()); i.Last != 6 {
		t.Errorf("one key, several partitions: %+v", i)
	}
}

func TestAnOwnerTakesThePartition(t *testing.T) {
	f := newFixture(t, "")
	level := func(n int64) *int64 { return &n }
	open := func(l *int64) (*Reader, string) {
		r, aerr := f.Read(id, "g", 0, "", l, nil)
		if aerr != nil {
			return nil, aerr.Condition
		}
		return r, ""
	}
	for i := 0; i < maxReaders; i++ {
		if _, why := open(nil); why != "" {
			t.Fatal(why)
		}
	}
	if _, why := open(nil); why != "amqp:resource-limit-exceeded" {
		t.Errorf("a sixth reader: %q", why)
	}
	if _, aerr := f.Read(id, "other", 0, "", nil, nil); aerr != nil {
		t.Errorf("another group: %v", aerr)
	}
	first, why := open(level(1))
	if why != "" {
		t.Fatal(why)
	}
	for _, l := range []*int64{nil, level(0)} {
		if _, why := open(l); why != "amqp:link:stolen" {
			t.Errorf("beside a higher owner: %q", why)
		}
	}
	done := make(chan *amqp.Error)
	go func() { _, aerr := first.Next(context.Background(), true); done <- aerr }()
	time.Sleep(20 * time.Millisecond) // until it waits
	second, why := open(level(1))     // the same level takes it too
	if why != "" {
		t.Fatal(why)
	}
	select {
	case aerr := <-done:
		if aerr == nil || aerr.Condition != "amqp:link:stolen" {
			t.Errorf("the first owner: %v", aerr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first owner waits on")
	}
	first.Close() // which is not the second's
	if _, why := open(nil); why == "" {
		t.Error("the second owner lost its place")
	}
	second.Close()
	if _, why := open(nil); why != "" {
		t.Error(why)
	}
}

func TestAReaderWaitsAndGoesBack(t *testing.T) {
	f := newFixture(t, "")
	r, _ := f.Read(id, "g", 0, "amqp.annotation.x-opt-offset > '@latest'", nil, nil)
	got := make(chan *amqp.Delivery)
	go func() { d, _ := r.Next(context.Background(), true); got <- d }()
	time.Sleep(20 * time.Millisecond)
	f.send(1, "elsewhere")
	f.send(0, "here")
	d := <-got
	m, _ := amqp.ParseMessage(d.Payload)
	if string(m.Data()) != "here" || m.MessageAnn.Get("x-opt-offset") != "0" || m.MessageAnn.Get("x-opt-sequence-number") != int64(0) {
		t.Errorf("%s %v", m.Data(), m.MessageAnn)
	}
	d.Release() // it was not sent after all
	if got := read(t, r); got != "here" {
		t.Errorf("after a release: %q", got)
	}
	f.set.Partitions = 0
	if got := read(t, r); got != "amqp:not-found" {
		t.Errorf("of a deleted hub: %q", got)
	}
}

func TestTheEventsAreKept(t *testing.T) {
	dir := t.TempDir()
	f := newFixture(t, dir)
	f.send(0, "a", "b")
	f.send(1, "z")
	f = newFixture(t, dir)
	f.send(0, "c")
	if got := f.from(""); got != "a,b,c" {
		t.Errorf("after a restart: %q", got)
	}
	// What has been dropped goes from the file, and the numbers go on.
	f.at = f.at.Add(2 * time.Hour)
	for i := 0; i < 3000; i++ {
		f.send(0, "n")
	}
	f.at = f.at.Add(2 * time.Hour)
	f.send(1, "y")
	files, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	if len(files) != 1 {
		t.Fatal(files)
	}
	if st, _ := os.Stat(files[0]); st.Size() > 2000 {
		t.Errorf("the file has %d bytes for one event", st.Size())
	}
	f2 := newFixture(t, dir)
	f2.at = f.at
	if i, _ := f2.Partition(id, 0); i.Last != 3002 || !i.Empty || i.LastAt.IsZero() {
		t.Errorf("an emptied partition after a restart: %+v", i)
	}
	f2.RemoveUnder("/NS/A")
	if files, _ := filepath.Glob(filepath.Join(dir, "*.log")); len(files) != 0 {
		t.Error("a deleted hub left its file")
	}
}
