package docker

import (
	"context"
	"testing"
)

func TestDockerStatsIsRead(t *testing.T) {
	for line, want := range map[string]Stats{
		"12.50%|45.5MiB / 7.6GiB": {CPU: 0.125, Memory: int64(45.5 * (1 << 20))},
		"150.00%|1GiB / 2GiB":     {CPU: 1.5, Memory: 1 << 30},
		"0.00%|512B / 1GiB":       {CPU: 0, Memory: 512},
		"3.1%|2.5MB / 1GB":        {CPU: 0.031, Memory: 2500000},
	} {
		got, err := parseStats(line)
		if err != nil || got != want {
			t.Errorf("%q = %+v, %v, want %+v", line, got, err, want)
		}
	}
	for _, bad := range []string{"", "12%", "x%|1MiB / 2MiB", "1%|lots / 2MiB"} {
		if _, err := parseStats(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
}

func TestTheFakesStatsAreForARunningContainer(t *testing.T) {
	f := NewFake()
	ctx := context.Background()
	if _, err := f.Run(ctx, RunOptions{Name: "c", Image: "i"}); err != nil {
		t.Fatal(err)
	}
	f.SetStats("c", Stats{CPU: 0.5})
	if st, err := f.Stats(ctx, "c"); err != nil || st.CPU != 0.5 {
		t.Errorf("%+v %v", st, err)
	}
	_ = f.Stop(ctx, "c")
	if _, err := f.Stats(ctx, "c"); err == nil {
		t.Error("a stopped container has stats")
	}
}

// Against a real daemon: the format string and the parse agree with what
// docker prints.
func TestARealContainersStatsAreRead(t *testing.T) {
	ctx, d, image := realDockerOrSkip(t)
	name := "nimbus-stats-test"
	_ = d.Remove(ctx, name)
	t.Cleanup(func() { _ = d.Remove(context.Background(), name) })
	if _, err := d.Run(ctx, RunOptions{Name: name, Image: image, Args: []string{"sleep", "60"}}); err != nil {
		t.Fatalf("starting the container: %v", err)
	}
	st, err := d.Stats(ctx, name)
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if st.Memory <= 0 || st.CPU < 0 {
		t.Errorf("a running container reads %+v", st)
	}
}
