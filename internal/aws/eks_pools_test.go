package aws

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Asere231/nimbus/internal/core"
	"github.com/Asere231/nimbus/internal/engines/docker"
	"github.com/Asere231/nimbus/internal/engines/k3s/k3stest"
)

// runningCluster is an ACTIVE cluster called c, on a stand-in for k3s.
func runningCluster(t *testing.T) (*Server, *docker.Fake, *k3stest.API) {
	t.Helper()
	s, f, _ := interruptedServer(t)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, []byte("CA"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cfg.CAFile, s.cfg.TLSURL = ca, "https://localhost:4704"
	arn := s.eksClusterARN("c")
	s.store.Put(&core.Resource{ID: arn, Cloud: "aws", Type: typeEKSCluster, Name: "c",
		Body: []byte(`{"name":"c","arn":"` + arn + `","status":"ACTIVE","resourcesVpcConfig":{"subnetIds":["subnet-1"],"endpointPublicAccess":true}}`)})
	api := k3stest.New(t, f)
	api.Run("nimbus-eks", arn, "c")
	f.Images["rancher/k3s:v1.34.12-k3s1"] = true
	s.reattach(t.Context())
	s.waitForStarts()
	return s, f, api
}

func eksOK(t *testing.T, s *Server, method, path, body string) map[string]any {
	t.Helper()
	rec, doc := restJSON(t, s, method, path, body)
	if rec.Code != 200 {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
	}
	return doc
}

func eksRefused(t *testing.T, s *Server, method, path, body, code, says string) {
	t.Helper()
	rec, doc := restJSON(t, s, method, path, body)
	if rec.Code < 400 || doc["__type"] != code || !strings.Contains(rec.Body.String(), says) {
		t.Errorf("%s %s %s: %d %s, want %s %q", method, path, body, rec.Code, rec.Body, code, says)
	}
}

func at(doc any, path ...string) any {
	for _, p := range path {
		m, _ := doc.(map[string]any)
		doc = m[p]
	}
	return doc
}

func TestANodeGroupsLabelsAndTaintsAreOnItsNodes(t *testing.T) {
	s, f, api := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"plain","nodeRole":"r","subnets":[],"scalingConfig":{"minSize":1,"maxSize":1,"desiredSize":1}}`)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"gpu","nodeRole":"r","subnets":[],"capacityType":"SPOT",
		"scalingConfig":{"minSize":0,"maxSize":3,"desiredSize":1},"labels":{"team":"ml"},"taints":[{"key":"gpu","value":"yes","effect":"NO_SCHEDULE"}]}`)
	s.waitForStarts()
	server := docker.Name("nimbus-eks", s.eksClusterARN("c"), "c")
	labels, taints := api.Node(server)
	if labels["eks.amazonaws.com/nodegroup"] != "plain" || len(taints) != 0 {
		t.Errorf("the server: %v %v", labels, taints)
	}
	labels, taints = api.Node(server + "-agent-1")
	if labels["eks.amazonaws.com/nodegroup"] != "gpu" || labels["eks.amazonaws.com/capacityType"] != "SPOT" || labels["team"] != "ml" ||
		len(taints) != 1 || at(taints[0], "effect") != "NoSchedule" {
		t.Errorf("the group's own: %v %v", labels, taints)
	}

	doc := eksOK(t, s, "POST", "/clusters/c/node-groups/gpu/update-config", `{"scalingConfig":{"desiredSize":2},
		"labels":{"addOrUpdateLabels":{"tier":"1"},"removeLabels":["team"]},"taints":{"addOrUpdateTaints":[{"key":"new","effect":"NO_EXECUTE"}],"removeTaints":[{"key":"gpu","effect":"NO_SCHEDULE"}]}}`)
	if at(doc, "update", "status") != "InProgress" || at(doc, "update", "type") != "ConfigUpdate" {
		t.Errorf("%v", doc)
	}
	id := fmt.Sprint(at(doc, "update", "id"))
	s.waitForStarts()
	if got := eksOK(t, s, "GET", "/clusters/c/updates/"+id+"?nodegroupName=gpu", ""); at(got, "update", "status") != "Successful" {
		t.Errorf("%v", got)
	}
	if got := eksOK(t, s, "GET", "/clusters/c/updates?nodegroupName=gpu", ""); fmt.Sprint(got["updateIds"]) != "["+id+"]" {
		t.Errorf("%v", got)
	}
	ng := eksOK(t, s, "GET", "/clusters/c/node-groups/gpu", "")["nodegroup"]
	if at(ng, "status") != "ACTIVE" || at(ng, "nimbusUpdates") != nil || fmt.Sprint(at(ng, "scalingConfig")) != "map[desiredSize:2 maxSize:3 minSize:0]" ||
		fmt.Sprint(at(ng, "labels")) != "map[tier:1]" || fmt.Sprint(at(ng, "health", "issues")) != "[]" {
		t.Errorf("%v", ng)
	}
	for _, agent := range []string{"-agent-1", "-agent-2"} {
		labels, taints = api.Node(server + agent)
		if labels["tier"] != "1" || labels["team"] != nil || len(taints) != 1 || at(taints[0], "key") != "new" || at(taints[0], "effect") != "NoExecute" {
			t.Errorf("%s: %v %v", agent, labels, taints)
		}
	}
	// A group may be of none.
	eksOK(t, s, "POST", "/clusters/c/node-groups/gpu/update-config", `{"scalingConfig":{"desiredSize":0}}`)
	s.waitForStarts()
	if n := len(f.Containers()); n != 1 {
		t.Errorf("%d nodes", n)
	}
}

// The first group has the server's node. Two made in one tick of a coarse
// clock, as Windows' is, have the same time and are still in order.
func TestNodeGroupsKeepTheOrderTheyWereMadeIn(t *testing.T) {
	s, _, _ := runningCluster(t)
	for _, name := range []string{"b", "c", "a"} {
		eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"`+name+`","nodeRole":"r","subnets":[]}`)
	}
	s.waitForStarts()
	children := s.eksPoolResources(s.eksClusterARN("c"))
	for _, res := range children {
		var ng eksNodegroup
		if err := json.Unmarshal(res.Body, &ng); err != nil {
			t.Fatal(err)
		}
		ng.CreatedAt = 1
		res.CreatedAt = time.Unix(1, 0)
		res.Body, _ = json.Marshal(ng)
	}
	slices.SortFunc(children, func(a, b *core.Resource) int { return strings.Compare(a.Name, b.Name) })
	var got []string
	for _, p := range eksPools(children) {
		got = append(got, p.Name)
	}
	if fmt.Sprint(got) != "[nodegroup/b nodegroup/c nodegroup/a]" {
		t.Errorf("%v", got)
	}
	if ng := eksOK(t, s, "GET", "/clusters/c/node-groups/a", "")["nodegroup"]; at(ng, "nimbusOrder") != nil {
		t.Errorf("a client sees Nimbus's own number: %v", ng)
	}
}

func TestWhatANodeGroupRefuses(t *testing.T) {
	s, _, _ := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n"}`)
	eksRefused(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n"}`, "ResourceInUseException", "already exists")
	s.waitForStarts()
	for body, says := range map[string]string{
		`"launchTemplate":{"name":"x"}`:                                                  "launchTemplate",
		`"remoteAccess":{"ec2SshKey":"x"}`:                                               "remoteAccess",
		`"nodeRepairConfig":{"enabled":true}`:                                            "nodeRepairConfig",
		`"scalingConfig":{"minSize":2,"maxSize":3,"desiredSize":1}`:                      "Minimum capacity 2",
		`"scalingConfig":{"minSize":1,"maxSize":3,"desiredSize":4}`:                      "desired capacity 4",
		`"taints":[{"key":"a","effect":"NoSchedule"}]`:                                   "effect",
		`"taints":[{"key":"a","effect":"NO_EXECUTE"},{"key":"a","effect":"NO_EXECUTE"}]`: "twice",
		`"labels":{"a b":"c"}`:                                                           "label",
		`"labels":{"eks.amazonaws.com/x":"c"}`:                                           "reserved",
		`"capacityType":"FREE"`:                                                          "capacityType",
		`"updateConfig":{"maxUnavailable":101}`:                                          "maxUnavailable",
		`"updateConfig":{"maxUnavailable":1,"maxUnavailablePercentage":2}`:               "both",
	} {
		eksRefused(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"m",`+body+`}`, "InvalidParameterException", says)
	}
	update := "/clusters/c/node-groups/n/update-config"
	eksRefused(t, s, "POST", update, `{}`, "InvalidParameterException", "Nothing")
	eksRefused(t, s, "POST", update, `{"scalingConfig":{"maxSize":0}}`, "InvalidParameterException", "maxSize")
	eksRefused(t, s, "POST", strings.Replace(update, "/n/", "/none/", 1), `{"scalingConfig":{"maxSize":2}}`, "ResourceNotFoundException", "none")
}

func TestAnUpdateCutShortIsFinished(t *testing.T) {
	s, f, _ := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n"}`)
	s.waitForStarts()
	_ = updateTyped(s, s.eksNodegroupARN("c", "n"), func(ng *eksNodegroup) {
		ng.Status, ng.ScalingConfig.DesiredSize = "UPDATING", 3
		ng.Updates = newEKSUpdate("ConfigUpdate").onto(nil)
	})
	s.reattach(t.Context())
	s.waitForStarts()
	ng, _ := s.loadNodegroup("c", "n")
	if n := len(f.Containers()); n != 3 || ng.Status != "ACTIVE" || ng.Updates[0].Status != "Successful" {
		t.Errorf("%d nodes, %+v", n, ng)
	}
}

func TestAClustersSettings(t *testing.T) {
	s := newEKSTestServer(t)
	doc := eksOK(t, s, "POST", "/clusters", `{"name":"c","roleArn":"r","resourcesVpcConfig":{"subnetIds":["a","b"],"endpointPrivateAccess":true},
		"logging":{"clusterLogging":[{"types":["api","audit"],"enabled":true}]},"upgradePolicy":{"supportType":"STANDARD"},"deletionProtection":true,
		"encryptionConfig":[{"resources":["secrets"],"provider":{"keyArn":"arn:aws:kms:us-east-1:1:key/k"}}],
		"kubernetesNetworkConfig":{"serviceIpv4Cidr":"172.20.0.0/16"},"tags":{"a":"b"}}`)
	c := doc["cluster"]
	for path, want := range map[string]string{
		"logging":                 "map[clusterLogging:[map[enabled:true types:[api audit]] map[enabled:false types:[authenticator controllerManager scheduler]]]]",
		"upgradePolicy":           "map[supportType:STANDARD]",
		"deletionProtection":      "true",
		"encryptionConfig":        "[map[provider:map[keyArn:arn:aws:kms:us-east-1:1:key/k] resources:[secrets]]]",
		"kubernetesNetworkConfig": "map[ipFamily:ipv4 serviceIpv4Cidr:172.20.0.0/16]",
		"tags":                    "map[a:b]",
		"nimbusWithoutAddons":     "<nil>",
		"resourcesVpcConfig":      "map[endpointPrivateAccess:true endpointPublicAccess:true publicAccessCidrs:[0.0.0.0/0] subnetIds:[a b]]",
	} {
		if got := fmt.Sprint(at(c, path)); got != want {
			t.Errorf("%s: %s, want %s", path, got, want)
		}
	}
	loaded, _ := s.loadEKSCluster("c")
	if args := strings.Join(loaded.networkArgs(), " "); args != "--service-cidr 172.20.0.0/16 --cluster-dns 172.20.0.10" {
		t.Error(args)
	}
	eksRefused(t, s, "DELETE", "/clusters/c", "", "InvalidRequestException", "deletion protection")

	for body, want := range map[string]string{
		`{"logging":{"clusterLogging":[{"types":["audit"],"enabled":false}]}}`: "LoggingUpdate",
		`{"resourcesVpcConfig":{"publicAccessCidrs":["10.0.0.0/8"]}}`:          "EndpointAccessUpdate",
		`{"resourcesVpcConfig":{"subnetIds":["c","d"]}}`:                       "VpcConfigUpdate",
		`{"upgradePolicy":{"supportType":"EXTENDED"}}`:                         "UpgradePolicyUpdate",
		`{"deletionProtection":false}`:                                         "DeletionProtectionUpdate",
		`{"accessConfig":{"authenticationMode":"API"}}`:                        "AccessConfigUpdate",
	} {
		u := eksOK(t, s, "POST", "/clusters/c/update-config", body)["update"]
		if at(u, "type") != want || at(u, "status") != "Successful" {
			t.Errorf("%s: %v", body, u)
		}
		if got := eksOK(t, s, "GET", "/clusters/c/updates/"+fmt.Sprint(at(u, "id")), ""); at(got, "update", "type") != want {
			t.Errorf("describing it: %v", got)
		}
	}
	c = eksOK(t, s, "GET", "/clusters/c", "")["cluster"]
	want := "map[clusterLogging:[map[enabled:true types:[api]] map[enabled:false types:[audit authenticator controllerManager scheduler]]]] map[supportType:EXTENDED] false API " +
		"map[endpointPrivateAccess:true endpointPublicAccess:true publicAccessCidrs:[10.0.0.0/8] subnetIds:[c d]]"
	if got := fmt.Sprintf("%v %v %v %v %v", at(c, "logging"), at(c, "upgradePolicy"), at(c, "deletionProtection"), at(c, "accessConfig", "authenticationMode"), at(c, "resourcesVpcConfig")); got != want {
		t.Errorf("%s\nwant %s", got, want)
	}
	for body, says := range map[string]string{
		`{}`: "not provided",
		`{"logging":{"clusterLogging":[{"types":["kubelet"],"enabled":true}]}}`:               "kubelet",
		`{"resourcesVpcConfig":{"endpointPublicAccess":false,"endpointPrivateAccess":false}}`: "cannot be false",
		`{"resourcesVpcConfig":{"publicAccessCidrs":["x"]}}`:                                  "publicAccessCidrs",
		`{"upgradePolicy":{"supportType":"NONE"}}`:                                            "supportType",
		`{"computeConfig":{"enabled":true}}`:                                                  "computeConfig",
		`{"kubernetesNetworkConfig":{"elasticLoadBalancing":{"enabled":true}}}`:               "elasticLoadBalancing",
		`{"kubernetesNetworkConfig":{"serviceIpv4Cidr":"172.21.0.0/16"}}`:                     "cannot be changed",
		`{"zonalShiftConfig":{"enabled":true}}`:                                               "zonalShiftConfig",
	} {
		eksRefused(t, s, "POST", "/clusters/c/update-config", body, "InvalidParameterException", says)
	}
	for body, says := range map[string]string{
		`"kubernetesNetworkConfig":{"serviceIpv4Cidr":"8.8.0.0/16"}`:   "within",
		`"kubernetesNetworkConfig":{"serviceIpv4Cidr":"10.0.0.0/8"}`:   "between",
		`"kubernetesNetworkConfig":{"serviceIpv4Cidr":"10.42.0.0/16"}`: "pods",
		`"kubernetesNetworkConfig":{"ipFamily":"ipv6"}`:                "ipv6",
		`"outpostConfig":{"outpostArns":["x"]}`:                        "outpostConfig",
		`"encryptionConfig":[{"resources":["pods"]}]`:                  "encryptionConfig",
	} {
		eksRefused(t, s, "POST", "/clusters", `{"name":"d",`+body+`}`, "InvalidParameterException", says)
	}
}

func TestTagsOfEKSResources(t *testing.T) {
	s, _, _ := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"kube-proxy","tags":{"x":"1"}}`)
	s.waitForStarts()
	for _, arn := range []string{s.eksClusterARN("c"), s.eksAddonARN("c", "kube-proxy")} {
		path := "/tags/" + strings.ReplaceAll(arn, "/", "%2F")
		eksOK(t, s, "POST", path, `{"tags":{"a":"b","x":"2"}}`)
		eksOK(t, s, "DELETE", path+"?tagKeys=a", "")
		if got := fmt.Sprint(eksOK(t, s, "GET", path, "")["tags"]); got != "map[x:2]" {
			t.Errorf("%s: %s", arn, got)
		}
	}
	eksRefused(t, s, "GET", "/tags/arn:aws:eks:us-east-1:000000000000:cluster%2Fnone", "", "NotFoundException", "none")
	if got := fmt.Sprint(at(eksOK(t, s, "GET", "/clusters/c/addons/kube-proxy", ""), "addon", "tags")); got != "map[x:2]" {
		t.Error(got)
	}
}

// --- Fargate --------------------------------------------------------------

const execRole = `"podExecutionRoleArn":"arn:aws:iam::000000000000:role/pods"`

// admitted is a pod as the Fargate webhook lets it in.
func admitted(t *testing.T, s *Server, namespace, pod string) (labels, spec map[string]any) {
	t.Helper()
	rec, doc := restJSON(t, s, "POST", "/_nimbus/eks-fargate/c", `{"kind":"AdmissionReview","apiVersion":"admission.k8s.io/v1","request":{"uid":"u","namespace":"`+namespace+`","operation":"CREATE","object":`+pod+`}}`)
	if rec.Code != 200 || at(doc, "response", "allowed") != true || at(doc, "response", "uid") != "u" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var review struct {
		Response struct{ Patch []byte }
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &review)
	var body map[string]any
	_ = json.Unmarshal([]byte(pod), &body)
	var ops []jsonPatchOp
	_ = json.Unmarshal(review.Response.Patch, &ops)
	for _, op := range ops {
		parts := strings.Split(strings.TrimPrefix(op.Path, "/"), "/")
		into := body
		for _, p := range parts[:len(parts)-1] {
			into, _ = into[p].(map[string]any)
		}
		last := strings.ReplaceAll(parts[len(parts)-1], "~1", "/")
		if into == nil || op.Op == "remove" && into[last] == nil {
			t.Fatalf("the patch does not apply: %+v", op)
		}
		if op.Op == "remove" {
			delete(into, last)
		} else {
			into[last] = op.Value
		}
	}
	labels, _ = at(body, "metadata", "labels").(map[string]any)
	spec, _ = body["spec"].(map[string]any)
	return labels, spec
}

func TestPodsRunWithTheProfileThatSelectsThem(t *testing.T) {
	s, f, api := runningCluster(t)
	profile := func(name, selectors string) {
		t.Helper()
		doc := eksOK(t, s, "POST", "/clusters/c/fargate-profiles", `{"fargateProfileName":"`+name+`",`+execRole+`,"selectors":[`+selectors+`]}`)
		if at(doc, "fargateProfile", "status") != "CREATING" || fmt.Sprint(at(doc, "fargateProfile", "subnets")) != "[subnet-1]" {
			t.Errorf("%v", doc)
		}
		s.waitForStarts()
		if got := eksOK(t, s, "GET", "/clusters/c/fargate-profiles/"+name, ""); at(got, "fargateProfile", "status") != "ACTIVE" {
			t.Fatalf("%v", got)
		}
	}
	profile("web", `{"namespace":"prod-*","labels":{"tier":"we?"}},{"namespace":"kube-system"}`)
	profile("all", `{"namespace":"prod-*"}`)
	if n := len(f.Containers()); n != 3 {
		t.Errorf("%d nodes", n)
	}
	labels, taints := api.Node(docker.Name("nimbus-eks", s.eksClusterARN("c"), "c") + "-agent-1")
	if labels[fargateLabel] != "web" || len(taints) != 1 || at(taints[0], "key") != computeTypeKey {
		t.Errorf("its node: %v %v", labels, taints)
	}
	hooks := 0
	for _, sent := range api.Sent() {
		if strings.Contains(sent.Path, "mutatingwebhookconfigurations") {
			hooks++
			if !strings.Contains(sent.Body, "https://host.docker.internal:4704/_nimbus/eks-fargate/c") {
				t.Errorf("%s", sent.Body)
			}
		}
	}
	if hooks != 2 {
		t.Errorf("the webhook was registered %d times", hooks)
	}

	plain := `{"metadata":{"labels":{"tier":"web"}},"spec":{"containers":[{"name":"a"}]}}`
	for _, c := range []struct{ what, namespace, pod, want string }{
		{"two match, and the first by name wins", "prod-1", plain, "all"},
		{"the one it asks for", "prod-1", `{"metadata":{"labels":{"tier":"web","eks.amazonaws.com/fargate-profile":"web"}},"spec":{}}`, "web"},
		{"one it asks for that does not select it", "prod-1", `{"metadata":{"labels":{"tier":"db","eks.amazonaws.com/fargate-profile":"web"}},"spec":{}}`, ""},
		{"no labels at all", "kube-system", `{"metadata":{},"spec":{}}`, "web"},
		{"another namespace", "default", plain, ""},
		{"a DaemonSet's", "prod-1", `{"metadata":{"ownerReferences":[{"kind":"DaemonSet"}]},"spec":{}}`, ""},
		{"one kept on EC2", "kube-system", `{"metadata":{"annotations":{"eks.amazonaws.com/compute-type":"ec2"}},"spec":{}}`, ""},
	} {
		labels, spec := admitted(t, s, c.namespace, c.pod)
		got := fmt.Sprint(at(spec, "nodeSelector", fargateLabel))
		if c.want == "" && got != "<nil>" || c.want != "" && (got != c.want || labels[fargateLabel] != c.want) {
			t.Errorf("%s: %v %v", c.what, labels, spec)
		}
	}
	_, spec := admitted(t, s, "prod-1", `{"metadata":{},"spec":{"nodeSelector":{"a":"b"},"affinity":{"x":1},"topologySpreadConstraints":[{}],"tolerations":[{"key":"mine"}]}}`)
	if fmt.Sprint(spec) != "map[nodeSelector:map["+fargateLabel+":all] tolerations:[map[key:mine] map[effect:NoSchedule key:"+computeTypeKey+" operator:Equal value:fargate]]]" {
		t.Errorf("%v", spec)
	}
	for _, unsupported := range []string{`{"hostNetwork":true}`, `{"containers":[{"securityContext":{"privileged":true}}]}`, `{"initContainers":[{"ports":[{"hostPort":80}]}]}`} {
		if _, spec := admitted(t, s, "prod-1", `{"metadata":{},"spec":`+unsupported+`}`); spec["schedulerName"] != fargateScheduler {
			t.Errorf("%s: %v", unsupported, spec)
		}
	}

	// A profile on its way out has no pods, and its node goes.
	eksOK(t, s, "DELETE", "/clusters/c/fargate-profiles/all", "")
	if _, spec := admitted(t, s, "prod-1", plain); at(spec, "nodeSelector", fargateLabel) == "all" {
		t.Error("a deleted profile still takes pods")
	}
	s.waitForStarts()
	eksRefused(t, s, "GET", "/clusters/c/fargate-profiles/all", "", "ResourceNotFoundException", "all")
	if n := len(f.Containers()); n != 2 {
		t.Errorf("%d nodes after the delete", n)
	}
	if got := fmt.Sprint(eksOK(t, s, "GET", "/clusters/c/fargate-profiles", "")["fargateProfileNames"]); got != "[web]" {
		t.Error(got)
	}
}

func TestWhatAFargateProfileRefuses(t *testing.T) {
	s, _, _ := runningCluster(t)
	good := `"fargateProfileName":"p",` + execRole + `,"selectors":[{"namespace":"a"}]`
	eksOK(t, s, "POST", "/clusters/c/fargate-profiles", `{`+good+`}`)
	s.waitForStarts()
	eksRefused(t, s, "POST", "/clusters/c/fargate-profiles", `{`+good+`}`, "ResourceInUseException", "already exists")
	six := `,"selectors":[` + strings.Repeat(`{"namespace":"a"},`, 5) + `{"namespace":"a"}]`
	for body, says := range map[string]string{
		`"fargateProfileName":"-",` + execRole + `,"selectors":[{"namespace":"a"}]`: "fargateProfileName",
		`"fargateProfileName":"q","selectors":[{"namespace":"a"}]`:                  "podExecutionRoleArn",
		`"fargateProfileName":"q",` + execRole:                                      "selectors",
		`"fargateProfileName":"q",` + execRole + `,"selectors":[{}]`:                "namespace",
		`"fargateProfileName":"q",` + execRole + six:                                "between 1 and 5",
	} {
		eksRefused(t, s, "POST", "/clusters/c/fargate-profiles", `{`+body+`}`, "InvalidParameterException", says)
	}
	_ = updateTyped(s, s.eksFargateARN("c", "p"), func(p *eksFargateProfile) { p.Status = eksDeleting })
	eksRefused(t, s, "POST", "/clusters/c/fargate-profiles", strings.Replace(`{`+good+`}`, `"p"`, `"q"`, 1), "ResourceInUseException", "DELETING")
	s.cfg.TLSURL = ""
	s.reattach(t.Context()) // which finishes the delete
	s.waitForStarts()
	eksOK(t, s, "POST", "/clusters/c/fargate-profiles", `{`+good+`}`)
	s.waitForStarts()
	if p, _ := s.loadFargateProfile("c", "p"); p.Status != "CREATE_FAILED" || !strings.Contains(p.Health.Issues[0].Message, "TLS") {
		t.Errorf("%+v", p)
	}
}

func TestAPublicSubnetCannotHaveFargate(t *testing.T) {
	s, _, _ := runningCluster(t)
	s.store.Put(&core.Resource{ID: "subnet-9", Cloud: "aws", Type: typeSubnet, Body: []byte(`{"subnetId":"subnet-9","vpcId":"v"}`)})
	s.store.Put(&core.Resource{ID: "rtb-1", Cloud: "aws", Type: typeRouteTbl, Body: []byte(`{"vpcId":"v","associationSet":[{"main":true}],"routeSet":[{"gatewayId":"igw-1"}]}`)})
	body := `{"fargateProfileName":"p",` + execRole + `,"selectors":[{"namespace":"a"}],"subnets":["subnet-9"]}`
	eksRefused(t, s, "POST", "/clusters/c/fargate-profiles", body, "InvalidParameterException", "not a private subnet")
	s.store.Put(&core.Resource{ID: "rtb-2", Cloud: "aws", Type: typeRouteTbl, Body: []byte(`{"vpcId":"v","associationSet":[{"subnetId":"subnet-9"}],"routeSet":[{"natGatewayId":"nat-1"}]}`)})
	eksOK(t, s, "POST", "/clusters/c/fargate-profiles", body)
	s.waitForStarts()
}

// --- add-ons --------------------------------------------------------------

func addonStatus(t *testing.T, s *Server, name string) any {
	t.Helper()
	return at(eksOK(t, s, "GET", "/clusters/c/addons/"+name, ""), "addon", "status")
}

func TestAnAddonIsInstalledConfiguredAndRemoved(t *testing.T) {
	s, f, api := runningCluster(t)
	api.Objects.Store(deploymentsPath+"coredns", `{"metadata":{"generation":2},"spec":{"replicas":2},"status":{"observedGeneration":2,"updatedReplicas":2,"availableReplicas":2}}`)
	config := func(v string) string { raw, _ := json.Marshal(v); return `"configurationValues":` + string(raw) }
	doc := eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"coredns","addonVersion":"v1.14.7-eksbuild.1","resolveConflicts":"OVERWRITE",`+
		config(`{"replicaCount":2,"resources":{"limits":{"memory":"200Mi","cpu":"1"}},"computeType":"Fargate","podAnnotations":{"a":"b"}}`)+`}`)
	if at(doc, "addon", "status") != "CREATING" {
		t.Errorf("%v", doc)
	}
	s.waitForStarts()
	patches := func() (out []string) {
		for _, sent := range api.Sent() {
			if strings.HasPrefix(sent.Path, deploymentsPath) {
				out = append(out, sent.Body)
			}
		}
		return out
	}
	want := `{"spec":{"replicas":2,"template":{"metadata":{"annotations":{"a":"b","eks.amazonaws.com/compute-type":"fargate"}},"spec":{"containers":[{"name":"coredns","resources":{"limits":{"cpu":"1","memory":"200Mi"}}}]}}}}`
	if got := patches(); len(got) != 1 || got[0] != want {
		t.Errorf("%v", got)
	}
	calls := strings.Join(f.AllCalls(), "\n")
	if i, j := strings.Index(calls, ".skip"), strings.Index(calls, "kubectl apply -f "+k3sManifests+"coredns.yaml"); i < 0 || j < i {
		t.Errorf("%s", calls)
	}
	if got := addonStatus(t, s, "coredns"); got != "ACTIVE" {
		t.Error(got)
	}

	doc = eksOK(t, s, "POST", "/clusters/c/addons/coredns/update", `{`+config(`{"resources":{"limits":{"memory":"300Mi"}}}`)+`}`)
	s.waitForStarts()
	if got := patches(); len(got) != 3 || got[1] != `{"spec":{"replicas":null,"template":{"metadata":{"annotations":{"a":null,"eks.amazonaws.com/compute-type":null}},"spec":{"containers":[{"name":"coredns","resources":{"limits":{"cpu":null}}}]}}}}` {
		t.Errorf("%v", got)
	}
	got := eksOK(t, s, "GET", "/clusters/c/updates/"+fmt.Sprint(at(doc, "update", "id"))+"?addonName=coredns", "")
	if at(got, "update", "status") != "Successful" || at(got, "update", "type") != "AddonUpdate" {
		t.Errorf("%v", got)
	}
	removed := "kubectl delete -f " + k3sManifests + "coredns.yaml"
	eksOK(t, s, "DELETE", "/clusters/c/addons/coredns?preserve=true", "")
	s.waitForStarts()
	if strings.Contains(strings.Join(f.AllCalls(), "\n"), removed) {
		t.Error("the software was to be kept")
	}
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"coredns"}`)
	s.waitForStarts()
	eksOK(t, s, "DELETE", "/clusters/c/addons/coredns", "")
	s.waitForStarts()
	if !strings.Contains(strings.Join(f.AllCalls(), "\n"), removed) {
		t.Error("the software was not removed")
	}
	eksRefused(t, s, "GET", "/clusters/c/addons/coredns", "", "ResourceNotFoundException", "coredns")
}

func TestAnAddonWithoutItsReplicasIsDegraded(t *testing.T) {
	was := addonPatience
	addonPatience = 0
	defer func() { addonPatience = was }()
	s, _, api := runningCluster(t)
	api.Objects.Store(deploymentsPath+"metrics-server", `{"status":{"availableReplicas":0}}`)
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"metrics-server"}`)
	s.waitForStarts()
	if got := addonStatus(t, s, "metrics-server"); got != "DEGRADED" {
		t.Error(got)
	}
	api.Objects.Store(deploymentsPath+"metrics-server", `{"status":{"availableReplicas":1,"updatedReplicas":1}}`)
	if got := addonStatus(t, s, "metrics-server"); got != "ACTIVE" {
		t.Errorf("once it has them: %v", got)
	}
	// One being made when Nimbus stopped is made by the next.
	_ = updateTyped(s, s.eksAddonARN("c", "metrics-server"), func(a *eksAddon) { a.Status = "CREATING" })
	s.reattach(t.Context())
	s.waitForStarts()
	if got := addonStatus(t, s, "metrics-server"); got != "ACTIVE" {
		t.Errorf("after a restart: %v", got)
	}
}

func TestWhichAddonsThereAre(t *testing.T) {
	s, _, _ := runningCluster(t)
	names := func(query string) string {
		var out []string
		for _, a := range eksOK(t, s, "GET", "/addons/supported-versions"+query, "")["addons"].([]any) {
			v := at(a, "addonVersions").([]any)[0]
			out = append(out, fmt.Sprintf("%v@%v", at(a, "addonName"), at(at(v, "compatibilities").([]any)[0], "clusterVersion")))
		}
		return strings.Join(out, " ")
	}
	if got := names(""); got != "coredns@1.34 kube-proxy@1.34 metrics-server@1.34 vpc-cni@1.34" {
		t.Error(got)
	}
	if got := names("?kubernetesVersion=1.31&addonName=vpc-cni"); got != "vpc-cni@1.31" {
		t.Error(got)
	}
	if got := names("?owners=community"); got != "metrics-server@1.34" {
		t.Error(got)
	}
	schema := fmt.Sprint(eksOK(t, s, "GET", "/addons/configuration-schemas?addonName=coredns&addonVersion=v1.14.7-eksbuild.1", "")["configurationSchema"])
	if !strings.Contains(schema, "replicaCount") {
		t.Error(schema)
	}
	eksRefused(t, s, "GET", "/addons/supported-versions?addonName=aws-ebs-csi-driver", "", "InvalidParameterException", "aws-ebs-csi-driver")
	for body, says := range map[string]string{
		`"addonName":"aws-ebs-csi-driver"`:                                         "coredns, kube-proxy, metrics-server, vpc-cni",
		`"addonName":"coredns","addonVersion":"v1.11.1-eksbuild.9"`:                "v1.14.7-eksbuild.1",
		`"addonName":"coredns","resolveConflicts":"MAYBE"`:                         "resolveConflicts",
		`"addonName":"coredns","configurationValues":"{\"corefile\":\"x\"}"`:       "corefile",
		`"addonName":"coredns","configurationValues":"{\"replicaCount\":1.5}"`:     "replicaCount",
		`"addonName":"coredns","configurationValues":"replicaCount: 2"`:            "JSON",
		`"addonName":"kube-proxy","configurationValues":"{\"mode\":\"ipvs\"}"`:     "mode",
		`"addonName":"vpc-cni","configurationValues":"{\"env\":{}}"`:               "env",
		`"addonName":"coredns","podIdentityAssociations":[{"serviceAccount":"a"}]`: "podIdentityAssociations",
	} {
		eksRefused(t, s, "POST", "/clusters/c/addons", `{`+body+`}`, "InvalidParameterException", says)
	}
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"vpc-cni","configurationValues":"{\"enableNetworkPolicy\":\"true\"}","serviceAccountRoleArn":"arn:aws:iam::000000000000:role/cni"}`)
	s.waitForStarts()
	eksRefused(t, s, "POST", "/clusters/c/addons", `{"addonName":"vpc-cni"}`, "ResourceInUseException", "already exists")
	if got := fmt.Sprint(eksOK(t, s, "GET", "/clusters/c/addons", "")["addons"]); got != "[vpc-cni]" {
		t.Error(got)
	}
}
