package gcp

import (
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Asere231/nimbus/internal/engines/run"
)

// What a Cloud Run template says about its instances: checked when it is
// written, and read again by whatever starts or serves one.
//
// The rules are Google's, read 2026-12-24: the v2 reference (Container,
// RevisionScaling, Service) and the pages on CPU, memory, concurrency, request
// timeout and health checks.

const (
	defaultRunTimeout  = "300s"
	defaultConcurrency = 80
	defaultMaxScale    = 100
)

func containersOf(tmpl map[string]any) []map[string]any {
	list, _ := tmpl["containers"].([]any)
	var out []map[string]any
	for _, c := range list {
		if m := mapOf(c); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// ingressContainer is which container gets the requests: the one with a port,
// which a template with several has to say, or the only one.
func ingressContainer(containers []map[string]any) int {
	for i, c := range containers {
		if containerPortOf(c) != 0 {
			return i
		}
	}
	return 0
}

func containerPortOf(c map[string]any) int {
	ports, _ := c["ports"].([]any)
	for _, p := range ports {
		if n := atoiOr(asDecimal(mapOf(p)["containerPort"]), 0); n > 0 {
			return n
		}
	}
	return 0
}

// quantity reads Kubernetes' way of writing an amount: 500m, 1, 512Mi, 1G.
func quantity(v any) (float64, bool) {
	s := asDecimal(v)
	if f, ok := v.(float64); ok {
		return f, f > 0
	}
	at := strings.LastIndexAny(s, "0123456789.") + 1
	n, err := strconv.ParseFloat(s[:at], 64)
	unit, known := map[string]float64{"m": 0.001, "": 1, "k": 1e3, "M": 1e6, "G": 1e9,
		"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30}[s[at:]]
	return n * unit, err == nil && known && n > 0 && !math.IsInf(n, 0)
}

const mebibyte = 1 << 20

// memoryFor is the least and the most memory, in MiB, a number of CPUs goes
// with (the CPU page's table, and its requirements below one CPU).
func memoryFor(cpu float64) (low, high float64) {
	switch {
	case cpu < 0.5:
		return 128, 512
	case cpu < 1:
		return 128, 1024
	case cpu == 1:
		return 128, 4096
	case cpu == 2:
		return 128, 8192
	case cpu == 4:
		return 2048, 16384
	case cpu == 6:
		return 4096, 24576
	}
	return 4096, 32768
}

// limitsOf is a container's CPUs and bytes, with Cloud Run's defaults.
func limitsOf(c map[string]any) (cpu, memory float64, aerr *apiError) {
	limits := mapOf(mapOf(c["resources"])["limits"])
	cpu, memory = 1, 512*mebibyte
	for name, v := range limits {
		n, ok := quantity(v)
		switch name {
		case "cpu":
			cpu = n
		case "memory":
			memory = n
		case "nvidia.com/gpu":
			return 0, 0, badRequest("Nimbus has no GPUs, so resources.limits cannot ask for %q", name)
		default:
			return 0, 0, badRequest("resources.limits has %q: only cpu and memory are served", name)
		}
		if !ok {
			return 0, 0, badRequest("Invalid value %q for resources.limits.%s", asDecimal(v), name)
		}
	}
	if cpu < 0.08 || cpu > 1 && !slices.Contains([]float64{2, 4, 6, 8}, cpu) {
		return 0, 0, badRequest("Invalid value specified for cpu: %g. It is 0.08 to 1, or 2, 4, 6 or 8", cpu)
	}
	if low, high := memoryFor(cpu); memory < low*mebibyte || memory > high*mebibyte {
		return 0, 0, badRequest("Invalid value specified for memory: with %g CPU it is %g MiB to %g MiB", cpu, low, high)
	}
	return cpu, memory, nil
}

// isSet reports whether a field says something: not absent, null, empty, false
// or 0, which clients send for "no".
func isSet(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}

func refuseIfSet(body map[string]any, where, why string, fields ...string) *apiError {
	for _, f := range fields {
		if isSet(body[f]) {
			return badRequest("Nimbus does not serve %s%s: %s", where, f, why)
		}
	}
	return nil
}

// settleTemplate checks a revision template and fills in what Cloud Run fills
// in for a client.
func (s *Server) settleTemplate(tmpl map[string]any) *apiError {
	cpu, aerr := s.settleContainers(tmpl, false)
	if aerr != nil {
		return aerr
	}
	return settleScale(tmpl, cpu)
}

// settleContainers is the part of it that a job's task has too, whose main
// container is the first and has no port. It returns the main one's CPUs.
func (s *Server) settleContainers(tmpl map[string]any, job bool) (float64, *apiError) {
	containers := containersOf(tmpl)
	for _, c := range containers {
		if str(c["image"]) == "" {
			containers = nil
			break
		}
	}
	if len(containers) == 0 {
		return 0, badRequest("the template must name a container image")
	}
	if len(containers) > 10 {
		return 0, badRequest("a template has up to 10 containers, and not %d", len(containers))
	}
	if aerr := refuseIfSet(tmpl, "template.", "it has no GPUs", "nodeSelector"); aerr != nil {
		return 0, aerr
	}
	if aerr := refuseIfSet(tmpl, "template.", "it has no service mesh", "serviceMesh"); aerr != nil {
		return 0, aerr
	}
	if aerr := reservedLabels(tmpl, "template."); aerr != nil {
		return 0, aerr
	}
	exposed := 0
	for _, c := range containers {
		if containerPortOf(c) != 0 {
			exposed++
		}
	}
	if job && exposed > 0 {
		return 0, badRequest("a job's containers have no ports: nothing sends them requests")
	}
	if !job && (exposed > 1 || exposed == 0 && len(containers) > 1) {
		return 0, badRequest("Revision template should contain exactly one container with an exposed port")
	}
	main := ingressContainer(containers)
	names := map[string]bool{}
	for i, c := range containers {
		if len(containers) > 1 && str(c["name"]) == "" {
			c["name"] = "container-" + numberOf(i+1)
		}
		if name := str(c["name"]); name != "" {
			if names[name] {
				return 0, badRequest("two containers are called %q", name)
			}
			names[name] = true
		}
	}
	lowest := math.Inf(1)
	for i, c := range containers {
		cpu, memory, aerr := limitsOf(c)
		if aerr != nil {
			return 0, aerr
		}
		resources := mapOf(c["resources"])
		if resources == nil {
			// "if ResourceRequirements is set, the caller must explicitly set
			// this field to true"
			resources = map[string]any{}
			if !job {
				resources["cpuIdle"] = true
			}
			c["resources"] = resources
		}
		limits := mapOf(resources["limits"])
		if limits == nil {
			limits = map[string]any{}
			resources["limits"] = limits
		}
		limits["cpu"] = orDefault(limits["cpu"], "1000m")
		limits["memory"] = orDefault(limits["memory"], "512Mi")
		if i == main {
			lowest = cpu
			if cpu < 1 && resources["cpuIdle"] == false && !job {
				return 0, badRequest("cpuIdle has to be true with less than 1 CPU")
			}
		}
		if job && memory < 512*mebibyte {
			return 0, badRequest("a job's container needs at least 512 MiB of memory: jobs use the second generation execution environment")
		}
		if str(tmpl["executionEnvironment"]) == "EXECUTION_ENVIRONMENT_GEN2" && memory < 512*mebibyte {
			return 0, badRequest("the second generation execution environment needs at least 512 MiB of memory")
		}
		if aerr := s.settleContainer(c, job); aerr != nil {
			return 0, aerr
		}
	}
	if _, aerr := sidecarOrder(containers, main); aerr != nil {
		return 0, aerr
	}
	if _, aerr := mountsOf(tmpl, job); aerr != nil {
		return 0, aerr
	}
	if !job && lowest < 1 && str(tmpl["executionEnvironment"]) == "EXECUTION_ENVIRONMENT_GEN2" {
		return 0, badRequest("less than 1 CPU needs the first generation execution environment")
	}
	return lowest, nil
}

// settleScale is concurrency, the timeout and the revision's own scaling.
func settleScale(tmpl map[string]any, cpu float64) *apiError {
	concurrency, ok := wholeNumber(tmpl["maxInstanceRequestConcurrency"])
	if !ok || concurrency > 1000 {
		return badRequest("maxInstanceRequestConcurrency is 0 to 1000")
	}
	if concurrency == 0 {
		concurrency = defaultConcurrency
		if cpu < 1 {
			concurrency = 1
		}
	}
	if cpu < 1 && concurrency > 1 {
		return badRequest("Total cpu < 1 is not supported with concurrency > 1")
	}
	tmpl["maxInstanceRequestConcurrency"] = concurrency
	tmpl["timeout"] = orDefault(tmpl["timeout"], defaultRunTimeout)
	if aerr := durationIn(tmpl, "timeout", time.Second, time.Hour); aerr != nil {
		return aerr
	}
	scaling := mapOf(tmpl["scaling"])
	low, lowOK := wholeNumber(scaling["minInstanceCount"])
	high, highOK := wholeNumber(scaling["maxInstanceCount"])
	if !lowOK || !highOK {
		return badRequest("template.scaling: an instance count is a whole number, 0 or more")
	}
	if high != 0 && low > high {
		return badRequest("template.scaling: minInstanceCount %d is more than maxInstanceCount %d", low, high)
	}
	if aerr := runnable("template.scaling.minInstanceCount", low); aerr != nil {
		return aerr
	}
	concurrent, okC := utilization(scaling, "concurrencyUtilization", 0.95)
	cpus, okU := utilization(scaling, "cpuUtilization", 0.90)
	if !okC || !okU {
		return badRequest("template.scaling: concurrencyUtilization is 0.1 to 0.95, cpuUtilization is 0.1 to 0.90, and either is 0 to turn it off")
	}
	if concurrent == 0 && cpus == 0 {
		return badRequest("template.scaling: CPU and concurrency scaling cannot both be disabled")
	}
	return nil
}

func utilization(scaling map[string]any, field string, high float64) (float64, bool) {
	v, ok := scaling[field].(float64)
	if scaling[field] == nil {
		return 0.6, true
	}
	return v, ok && (v == 0 || v >= 0.1 && v <= high)
}

// wholeNumber reads an int32 field, 0 for none.
func wholeNumber(v any) (int, bool) {
	switch v := v.(type) {
	case nil:
		return 0, true
	case int:
		return v, v >= 0
	case float64:
		return int(v), v >= 0 && v == math.Trunc(v) && v < 1<<31
	}
	return 0, false
}

// runnable refuses to keep more instances running than this machine should.
func runnable(field string, n int) *apiError {
	if n > run.MaxReplicas {
		return badRequest("%s is %d, and Nimbus runs at most %d instances of a revision: each is a real container", field, n, run.MaxReplicas)
	}
	return nil
}

func (s *Server) settleContainer(c map[string]any, job bool) *apiError {
	if aerr := refuseIfSet(c, "container.", "it does not build from source", "sourceCode", "baseImageUri"); aerr != nil {
		return aerr
	}
	if aerr := refuseIfSet(c, "container.", "it has no sandboxes", "sandboxLauncher"); aerr != nil {
		return aerr
	}
	if ports, _ := c["ports"].([]any); len(ports) > 1 {
		return badRequest("a container exposes one port, and not %d", len(ports))
	} else if len(ports) == 1 {
		p := mapOf(ports[0])
		if n := atoiOr(asDecimal(p["containerPort"]), 8080); n < 1 || n > 65535 {
			return badRequest("containerPort is 1 to 65535")
		}
		if name := str(p["name"]); name != "" && name != "http1" && name != "h2c" {
			return badRequest("a port's name is http1 or h2c, and not %q", name)
		}
	}
	env, _ := c["env"].([]any)
	seen := map[string]bool{}
	for _, item := range env {
		e := mapOf(item)
		name := str(e["name"])
		if name == "" {
			return badRequest("an environment variable needs a name")
		}
		if seen[name] {
			return badRequest("the environment variable %s is set twice", name)
		}
		seen[name] = true
		if e["valueSource"] != nil {
			return badRequest("the environment variable %s comes from Secret Manager, which Nimbus does not serve", name)
		}
		reserved := []string{"PORT", "K_SERVICE", "K_REVISION", "K_CONFIGURATION"}
		if job {
			reserved = []string{"CLOUD_RUN_JOB", "CLOUD_RUN_EXECUTION", "CLOUD_RUN_TASK_INDEX", "CLOUD_RUN_TASK_ATTEMPT", "CLOUD_RUN_TASK_COUNT"}
		}
		if slices.Contains(reserved, name) {
			return badRequest("The following reserved env names were provided: %s. These values are automatically set by the system", name)
		}
	}
	for field, highest := range map[string]int{"startupProbe": 600, "livenessProbe": 3600, "readinessProbe": 3600} {
		if c[field] == nil {
			continue
		}
		if aerr := checkProbe(field, mapOf(c[field]), highest); aerr != nil {
			return aerr
		}
	}
	return nil
}

func checkProbe(field string, p map[string]any, highest int) *apiError {
	kinds := 0
	for _, kind := range []string{"httpGet", "tcpSocket", "grpc"} {
		if p[kind] != nil {
			kinds++
		}
	}
	if kinds != 1 {
		return badRequest("%s: exactly one of httpGet, tcpSocket or grpc must be specified", field)
	}
	if p["tcpSocket"] != nil && field != "startupProbe" {
		return badRequest("%s cannot be tcpSocket: it is httpGet or grpc", field)
	}
	get := func(name string, fallback int) (int, bool) {
		n, ok := wholeNumber(p[name])
		if n == 0 {
			return fallback, ok
		}
		return n, ok
	}
	delay, ok1 := get("initialDelaySeconds", 0)
	timeout, ok2 := get("timeoutSeconds", 1)
	period, ok3 := get("periodSeconds", 10)
	failures, ok4 := get("failureThreshold", 3)
	_, ok5 := get("successThreshold", 1)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || delay > highest || period > highest {
		return badRequest("%s: its numbers are whole and not negative, and its delay and period are at most %d", field, highest)
	}
	if timeout > period {
		return badRequest("%s: timeoutSeconds (%d) must not be more than periodSeconds (%d)", field, timeout, period)
	}
	if field == "startupProbe" && failures*period > highest {
		return badRequest("startupProbe: failureThreshold * periodSeconds is %d, and it is at most %d", failures*period, highest)
	}
	return nil
}

// probeOf reads a probe that checkProbe has passed.
func probeOf(v any) *run.Probe {
	p := mapOf(v)
	if p == nil {
		return nil
	}
	seconds := func(name string, fallback int) time.Duration {
		return time.Duration(max(atoiOr(asDecimal(p[name]), 0), fallback)) * time.Second
	}
	number := func(name string, fallback int) int {
		if n := atoiOr(asDecimal(p[name]), 0); n > 0 {
			return n
		}
		return fallback
	}
	out := &run.Probe{Kind: "tcp", Delay: seconds("initialDelaySeconds", 0),
		Timeout: time.Duration(number("timeoutSeconds", 1)) * time.Second,
		Period:  time.Duration(number("periodSeconds", 10)) * time.Second,
		// "Defaults to 3" failures; one success is enough.
		Failures: number("failureThreshold", 3), Successes: number("successThreshold", 1)}
	if get := mapOf(p["httpGet"]); p["httpGet"] != nil {
		out.Kind, out.Path, out.Headers = "http", "/"+strings.TrimPrefix(str(get["path"]), "/"), http.Header{}
		headers, _ := get["httpHeaders"].([]any)
		for _, h := range headers {
			out.Headers.Add(str(mapOf(h)["name"]), str(mapOf(h)["value"]))
		}
	}
	if p["grpc"] != nil {
		out.Kind, out.Service = "grpc", str(mapOf(p["grpc"])["service"])
	}
	return out
}

// reservedLabels refuses what the v2 API refuses: Google's own namespaces.
func reservedLabels(body map[string]any, where string) *apiError {
	for _, field := range []string{"labels", "annotations"} {
		for k := range mapOf(body[field]) {
			ns, _, _ := strings.Cut(k, "/")
			if slices.Contains([]string{"run.googleapis.com", "cloud.googleapis.com", "serving.knative.dev", "autoscaling.knative.dev"}, ns) {
				return badRequest("%s%s cannot have %q: Cloud Run API v2 does not support that namespace, and has a field for it", where, field, k)
			}
		}
	}
	return nil
}

// --- volumes and containers ---------------------------------------------------

// mounts is where a container has empty volumes: its own, at these paths, and
// those it shares, which it has from the containers at these places. That one
// started before it, and has them at the same paths, which is the one way
// Docker shares a volume that has no name.
type mounts struct {
	own  []string
	from []int
}

// mountsOf is each container's mounts, by its place. A service starts its
// ingress container first and a job its main container last.
func mountsOf(tmpl map[string]any, job bool) ([]mounts, *apiError) {
	volumes := map[string]bool{}
	list, _ := tmpl["volumes"].([]any)
	for _, item := range list {
		v := mapOf(item)
		name := str(v["name"])
		for kind, what := range map[string]string{"secret": "Secret Manager", "cloudSqlInstance": "Cloud SQL", "nfs": "NFS volumes", "gcs": "Cloud Storage FUSE"} {
			if v[kind] != nil {
				return nil, badRequest("the volume %q needs %s, which Nimbus does not serve", name, what)
			}
		}
		if v["emptyDir"] == nil || name == "" || volumes[name] {
			return nil, badRequest("a volume needs a name of its own and an emptyDir")
		}
		volumes[name] = true
	}
	containers := containersOf(tmpl)
	main := ingressContainer(containers)
	order, aerr := sidecarOrder(containers, main)
	if aerr != nil {
		return nil, aerr
	}
	if job {
		order = append(order, main)
	} else {
		order = append([]int{main}, order...)
	}
	out := make([]mounts, len(containers))
	users := map[string][]int{}                         // volume to containers
	where := make([]map[string]string, len(containers)) // volume to path
	for i, c := range containers {
		where[i] = map[string]string{}
		list, _ := c["volumeMounts"].([]any)
		for _, item := range list {
			m := mapOf(item)
			name, at := str(m["name"]), str(m["mountPath"])
			if !volumes[name] {
				return nil, badRequest("volumeMounts names the volume %q, which the template does not have", name)
			}
			if !strings.HasPrefix(at, "/") || path.Clean(at) == "/" || strings.ContainsAny(at, `:,"`) || str(m["subPath"]) != "" {
				return nil, badRequest("the volume %q cannot be mounted at %q: a mount has an absolute path, without ':', and no subPath here", name, at)
			}
			if _, twice := where[i][name]; twice {
				return nil, badRequest("a container mounts the volume %q twice", name)
			}
			where[i][name] = path.Clean(at)
			users[name] = append(users[name], i)
		}
	}
	for name, by := range users {
		first := order[slices.IndexFunc(order, func(i int) bool { return slices.Contains(by, i) })]
		out[first].own = append(out[first].own, where[first][name])
		for _, i := range by {
			if i == first {
				continue
			}
			if where[i][name] != where[first][name] {
				return nil, badRequest("the volume %q is shared, and Nimbus shares one only at the same path in each container", name)
			}
			if !job && first != main {
				return nil, badRequest("the volume %q is shared, and Nimbus shares one only with the container that gets the requests", name)
			}
			if !slices.Contains(out[i].from, first) {
				out[i].from = append(out[i].from, first)
			}
		}
	}
	for i := range out {
		slices.Sort(out[i].own)
		slices.Sort(out[i].from)
	}
	return out, nil
}

// sidecarOrder is the sidecars in the order they start: after those they
// depend on. The ingress container is always first, because the others live in
// its network; Cloud Run can have it wait for them.
func sidecarOrder(containers []map[string]any, main int) ([]int, *apiError) {
	place := map[string]int{}
	for i, c := range containers {
		place[str(c["name"])] = i
	}
	var out []int
	state := make([]int, len(containers)) // 1 being visited, 2 done
	var visit func(i int) *apiError
	visit = func(i int) *apiError {
		if state[i] == 2 {
			return nil
		}
		if state[i] == 1 {
			return badRequest("dependsOn goes round in a circle at the container %q", str(containers[i]["name"]))
		}
		state[i] = 1
		for _, name := range stringList(containers[i]["dependsOn"]) {
			j, ok := place[name]
			if !ok {
				return badRequest("dependsOn names the container %q, which the template does not have", name)
			}
			if aerr := visit(j); aerr != nil {
				return aerr
			}
		}
		state[i] = 2
		if i != main {
			out = append(out, i)
		}
		return nil
	}
	for i := range containers {
		if aerr := visit(i); aerr != nil {
			return nil, aerr
		}
	}
	return out, nil
}

func envOf(c map[string]any) map[string]string {
	env := map[string]string{}
	items, _ := c["env"].([]any)
	for _, item := range items {
		if name := str(mapOf(item)["name"]); name != "" {
			env[name] = str(mapOf(item)["value"])
		}
	}
	return env
}

// instanceSpec is a template as the engine runs it. What the template got past
// settleTemplate with is not checked again.
func (s *Server) instanceSpec(id, service, revision string, tmpl map[string]any) *run.Service {
	containers := containersOf(tmpl)
	if len(containers) == 0 {
		return &run.Service{ResourceID: id, Name: service}
	}
	at := ingressContainer(containers)
	main := containers[at]
	mounted, _ := mountsOf(tmpl, false)
	if mounted == nil {
		mounted = make([]mounts, len(containers))
	}
	cpu, memory, _ := limitsOf(main)
	svc := &run.Service{
		ResourceID: id,
		// The SERVICE's name, not the revision's: it is what the
		// `nimbus.service` label carries, by which everything finds a
		// service's containers. The id is already in the container's name.
		Name:          service,
		Image:         str(main["image"]),
		Command:       stringList(main["command"]),
		Args:          stringList(main["args"]),
		Env:           envOf(main),
		ContainerPort: containerPortOf(main),
		WorkDir:       str(main["workingDir"]),
		CPUs:          cpu, Memory: int64(memory),
		EmptyDirs: mounted[at].own,
		Startup:   s.startupProbe(main["startupProbe"]),
	}
	// A container is told about itself through these. K_REVISION is the only
	// honest way to see which side of a split served a request: Cloud Run
	// sends no header that says so.
	owner, _, _ := strings.Cut(id, "/revisions/")
	meta, alias := s.metadataEnv(str(tmpl["serviceAccount"]), regionOf(id), owner)
	svc.HostAliases = []string{alias}
	svc.Env = withMetadata(svc.Env, meta)
	svc.Env["K_SERVICE"], svc.Env["K_REVISION"], svc.Env["K_CONFIGURATION"] = service, revision, service

	order, aerr := sidecarOrder(containers, at)
	if aerr != nil {
		return svc
	}
	for _, i := range order {
		c := containers[i]
		cpu, memory, _ := limitsOf(c)
		env := withMetadata(envOf(c), meta)
		env["K_SERVICE"], env["K_REVISION"], env["K_CONFIGURATION"] = service, revision, service
		svc.Sidecars = append(svc.Sidecars, run.Sidecar{
			Name: orDefaultString(str(c["name"]), "sidecar-"+numberOf(i)), Image: str(c["image"]),
			Command: stringList(c["command"]), Args: stringList(c["args"]), Env: env,
			WorkDir: str(c["workingDir"]), CPUs: cpu, Memory: int64(memory),
			EmptyDirs: mounted[i].own, SharesVolumes: len(mounted[i].from) > 0,
		})
	}
	return svc
}

// startupProbe is the one a container has, or Cloud Run's own: a connection to
// its port, once, for 240 seconds.
func (s *Server) startupProbe(v any) *run.Probe {
	if p := probeOf(v); p != nil {
		return p
	}
	wait := 240 * time.Second
	if s.cfg.ClusterTimeout > 0 {
		wait = min(wait, s.cfg.ClusterTimeout) // which only a test sets
	}
	return &run.Probe{Kind: "tcp", Timeout: wait, Period: wait, Failures: 1}
}

// --- a service's own fields ----------------------------------------------------

var (
	runName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,47}[a-z0-9])?$`)
	runTag  = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,44}[a-z0-9])?$`)
)

// checkService checks what a service says about itself, its template apart.
func (s *Server) checkService(body map[string]any, name string) *apiError {
	if !runName.MatchString(name) {
		return badRequest("Invalid service name %q: it is lowercase letters, digits and hyphens, begins with a letter, does not end with a hyphen, and has fewer than 50 characters", name)
	}
	for field, why := range map[string]string{
		"binaryAuthorization": "nothing here attests images", "iapEnabled": "it has no Identity-Aware Proxy",
		"multiRegionSettings": "a service is in one region here", "buildConfig": "it does not build from source",
	} {
		if aerr := refuseIfSet(body, "", why, field); aerr != nil {
			return aerr
		}
	}
	if aerr := reservedLabels(body, ""); aerr != nil {
		return aerr
	}
	if v := str(body["ingress"]); v != "" && !slices.Contains([]string{"INGRESS_TRAFFIC_UNSPECIFIED", ingressAll, ingressInternal, ingressBalancer, "INGRESS_TRAFFIC_NONE"}, v) {
		return badRequest("Invalid ingress %q", v)
	}
	scaling := mapOf(body["scaling"])
	for _, field := range []string{"minInstanceCount", "maxInstanceCount", "manualInstanceCount"} {
		n, ok := wholeNumber(scaling[field])
		if !ok {
			return badRequest("scaling.%s is a whole number, 0 or more", field)
		}
		if field != "maxInstanceCount" {
			if aerr := runnable("scaling."+field, n); aerr != nil {
				return aerr
			}
		}
	}
	switch mode := str(scaling["scalingMode"]); mode {
	case "", "SCALING_MODE_UNSPECIFIED", "AUTOMATIC", "MANUAL":
	default:
		return badRequest("Invalid scaling.scalingMode %q", mode)
	}
	low, _ := wholeNumber(scaling["minInstanceCount"])
	high, _ := wholeNumber(scaling["maxInstanceCount"])
	if high != 0 && low > high {
		return badRequest("scaling: minInstanceCount %d is more than maxInstanceCount %d", low, high)
	}
	return nil
}

const (
	ingressAll      = "INGRESS_TRAFFIC_ALL"
	ingressInternal = "INGRESS_TRAFFIC_INTERNAL_ONLY"
	ingressBalancer = "INGRESS_TRAFFIC_INTERNAL_LOAD_BALANCER"
)

// instanceSettings is how a revision's instances are used.
type instanceSettings struct {
	concurrency, min, max int
	target                float64 // of the concurrency, before another instance
	timeout               time.Duration
	h2, affinity          bool
	liveness, readiness   *run.Probe
}

// share is a revision's part of a number the service has as a whole. "This
// number of instances is divided among all revisions with specified traffic
// based on the percent of traffic they are receiving"; rounding up is NIMBUS'S
// CHOICE.
func shareOf(n, percent int) int { return (n*percent + 99) / 100 }

// revisionSettings reads a revision's template and what its service adds, for
// a revision that gets percent of the traffic.
func revisionSettings(service, tmpl map[string]any, percent int) instanceSettings {
	out := instanceSettings{concurrency: defaultConcurrency, max: defaultMaxScale, timeout: 5 * time.Minute}
	if n := atoiOr(asDecimal(tmpl["maxInstanceRequestConcurrency"]), 0); n > 0 {
		out.concurrency = n
	}
	if d, ok := secondsOf(tmpl["timeout"]); ok && d > 0 {
		out.timeout = d
	}
	own := mapOf(tmpl["scaling"])
	out.min, _ = wholeNumber(own["minInstanceCount"])
	if n, _ := wholeNumber(own["maxInstanceCount"]); n > 0 {
		out.max = n
	}
	out.target, _ = utilization(own, "concurrencyUtilization", 0.95)
	if all := mapOf(service["scaling"]); percent > 0 {
		low, _ := wholeNumber(all["minInstanceCount"])
		high, _ := wholeNumber(all["maxInstanceCount"])
		out.min = max(out.min, shareOf(low, percent))
		if high > 0 {
			out.max = min(out.max, shareOf(high, percent))
		}
		if str(all["scalingMode"]) == "MANUAL" {
			n, _ := wholeNumber(all["manualInstanceCount"])
			out.min = shareOf(n, percent)
			out.max = out.min
		}
	}
	out.max = min(out.max, run.MaxReplicas)
	out.min = min(out.min, out.max)
	if containers := containersOf(tmpl); len(containers) > 0 {
		c := containers[ingressContainer(containers)]
		ports, _ := c["ports"].([]any)
		out.h2 = len(ports) > 0 && str(mapOf(ports[0])["name"]) == "h2c"
		out.liveness, out.readiness = probeOf(c["livenessProbe"]), probeOf(c["readinessProbe"])
	}
	out.affinity = tmpl["sessionAffinity"] == true
	return out
}
