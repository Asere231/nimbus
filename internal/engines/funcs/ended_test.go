package funcs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/engines/docker"
)

func TestAFunctionWhoseContainerDiesFailsAtOnce(t *testing.T) {
	f := docker.NewFakeFor(t)
	f.Images["img"] = true
	f.LogOnRun = func(string) string { return "exec /var/runtime/bootstrap: exec format error\n" }
	f.SetExitOnRun(func(docker.RunOptions) (int, bool) { return 126, true })
	e := New(Config{PortBase: docker.FreeLoopbackPort(), StartTimeout: time.Minute, Dir: t.TempDir()}, f)
	began := time.Now()
	err := e.Start(context.Background(), &Function{ResourceID: "arn:fn", Name: "fn", Image: "img", Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "exit code 126") || !strings.Contains(err.Error(), "exec format error") {
		t.Errorf("start = %v", err)
	}
	if d := time.Since(began); d > 20*time.Second {
		t.Errorf("it took %s", d)
	}
}
