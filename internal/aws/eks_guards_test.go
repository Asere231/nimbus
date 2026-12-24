package aws

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestANodeGroupWaitsForItsCluster(t *testing.T) {
	s, _, _ := runningCluster(t)
	for _, status := range []string{"CREATING", eksDeleting} {
		s.setEKSClusterFields(s.eksClusterARN("c"), map[string]any{"status": status})
		eksRefused(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n"}`, "InvalidRequestException", "not in ACTIVE")
		eksRefused(t, s, "POST", "/clusters/c/fargate-profiles", `{"fargateProfileName":"p",`+execRole+`,"selectors":[{"namespace":"a"}]}`, "InvalidRequestException", "not in ACTIVE")
	}
	if s.store.Exists(s.eksNodegroupARN("c", "n")) {
		t.Error("the refused group was stored")
	}
}

func TestMoreThatEKSRefuses(t *testing.T) {
	s, _, _ := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n","labels":{"a":"1"}}`)
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"kube-proxy"}`)
	s.waitForStarts()
	group, update, addon := "/clusters/c/node-groups", "/clusters/c/node-groups/n/update-config", "/clusters/c/addons/kube-proxy/update"
	invalid := "InvalidParameterException"
	for _, c := range []struct{ path, body, code, says string }{
		{group, `{}`, invalid, "nodegroupName"},
		{group, `{"nodegroupName":"m","scalingConfig":{"minSize":-1,"maxSize":1,"desiredSize":1}}`, invalid, "negative"},
		{group, `{"nodegroupName":"m","updateConfig":{"maxUnavailable":1,"updateStrategy":"FAST"}}`, invalid, "updateStrategy"},
		{update, `{"labels":{"addOrUpdateLabels":{"a":"2"},"removeLabels":["a"]}}`, invalid, "both set and removed"},
		{update, `{"updateConfig":{"maxUnavailable":101}}`, invalid, "maxUnavailable"},
		{addon, `{"serviceAccountRoleArn":"me"}`, invalid, "serviceAccountRoleArn"},
		{"/clusters/c/update-config", `{"accessConfig":{"authenticationMode":"NONE"}}`, invalid, "authenticationMode"},
		{"/clusters/c/fargate-profiles", `{"fargateProfileName":"p",` + execRole + `,"selectors":[{"namespace":"a","labels":{"a":"","b":"","c":"","d":"","e":"","f":""}}]}`, invalid, "5 labels"},
	} {
		eksRefused(t, s, "POST", c.path, c.body, c.code, c.says)
	}
	// Under way already.
	_ = updateTyped(s, s.eksNodegroupARN("c", "n"), func(ng *eksNodegroup) { ng.Status = "UPDATING" })
	eksRefused(t, s, "POST", update, `{"scalingConfig":{"maxSize":2}}`, "ResourceInUseException", "Active")
	_ = updateTyped(s, s.eksAddonARN("c", "kube-proxy"), func(a *eksAddon) { a.Status = "UPDATING" })
	eksRefused(t, s, "POST", addon, `{"resolveConflicts":"NONE"}`, "ResourceInUseException", "UPDATING")

	eksRefused(t, s, "GET", "/addons/supported-versions?kubernetesVersion=latest", "", invalid, "version")
	tags := "/tags/" + strings.ReplaceAll(s.eksClusterARN("c"), "/", "%2F")
	var many []string
	for i := range 51 {
		many = append(many, fmt.Sprintf(`"k%d":""`, i))
	}
	for _, body := range []string{`{"tags":{"":"x"}}`, `{"tags":{"` + strings.Repeat("k", 129) + `":"x"}}`, `{"tags":{` + strings.Join(many, ",") + `}}`} {
		eksRefused(t, s, "POST", tags, body, "BadRequestException", "")
	}
	eksRefused(t, s, "DELETE", tags, "", "BadRequestException", "tagKeys")
	if got := fmt.Sprint(eksOK(t, s, "GET", tags, "")["tags"]); got != "map[]" {
		t.Errorf("the refused tags: %s", got)
	}
}

func TestWhatAnUpdateRemembers(t *testing.T) {
	s, _, _ := runningCluster(t)
	eksOK(t, s, "POST", "/clusters/c/node-groups", `{"nodegroupName":"n","labels":{"a":"1","b":"2"}}`)
	s.waitForStarts()
	doc := eksOK(t, s, "POST", "/clusters/c/node-groups/n/update-config", `{"scalingConfig":{"maxSize":4},"labels":{"removeLabels":["a"]},"updateConfig":{"maxUnavailablePercentage":50}}`)
	if got := fmt.Sprint(at(doc, "update", "params")); got != `[map[type:LabelsToRemove value:["a"]] map[type:MaxSize value:4] map[type:MaxUnavailablePercentage value:50]]` {
		t.Errorf("its params: %s", got)
	}
	s.waitForStarts()
	ng := eksOK(t, s, "GET", "/clusters/c/node-groups/n", "")["nodegroup"]
	if got := fmt.Sprint(at(ng, "labels"), at(ng, "updateConfig")); got != "map[b:2] map[maxUnavailablePercentage:50]" {
		t.Error(got)
	}
	// What ended stays as it ended.
	done, going := newEKSUpdate("A"), newEKSUpdate("B")
	done.Status = "Successful"
	updates := going.onto(done.onto(nil))
	settleUpdates(updates, "Code", errors.New("why"))
	if updates[0].Status != "Successful" || updates[1].Status != "Failed" || updates[1].Errors[0].ErrorMessage != "why" {
		t.Errorf("%+v", updates)
	}
	// Security groups alone are a change of the VPC settings, and none is too.
	eksOK(t, s, "POST", "/clusters/c/update-config", `{"resourcesVpcConfig":{"securityGroupIds":["sg-1"]}}`)
	c, _ := s.loadEKSCluster("c")
	if fmt.Sprint(c.ResourcesVpcConfig.SecurityGroupIds, c.ResourcesVpcConfig.SubnetIds) != "[sg-1] [subnet-1]" {
		t.Errorf("%+v", c.ResourcesVpcConfig)
	}
}

func TestAnAddonKeepsWhatItWasGiven(t *testing.T) {
	s, _, _ := runningCluster(t)
	role := "arn:aws:iam::000000000000:role/r"
	eksOK(t, s, "POST", "/clusters/c/addons", `{"addonName":"vpc-cni","serviceAccountRoleArn":"`+role+`"}`)
	s.waitForStarts()
	doc := eksOK(t, s, "POST", "/clusters/c/addons/vpc-cni/update", `{"configurationValues":"{\"enableNetworkPolicy\":\"true\"}"}`)
	if got := fmt.Sprint(at(doc, "update", "params")); got != `[map[type:ConfigurationValues value:{"enableNetworkPolicy":"true"}]]` {
		t.Error(got)
	}
	s.waitForStarts()
	a := eksOK(t, s, "GET", "/clusters/c/addons/vpc-cni", "")["addon"]
	if at(a, "serviceAccountRoleArn") != role || at(a, "status") != "ACTIVE" || at(a, "configurationValues") != `{"enableNetworkPolicy":"true"}` {
		t.Errorf("%v", a)
	}
	doc = eksOK(t, s, "POST", "/clusters/c/addons/vpc-cni/update", `{"serviceAccountRoleArn":""}`)
	s.waitForStarts()
	if got := fmt.Sprint(at(eksOK(t, s, "POST", "/clusters/c/addons/vpc-cni/update", `{"serviceAccountRoleArn":"`+role+`"}`), "update", "params")); !strings.Contains(got, "ServiceAccountRoleArn") {
		t.Error(got)
	}
	s.waitForStarts()
	doc = eksOK(t, s, "POST", "/clusters/c/addons/vpc-cni/update", `{"serviceAccountRoleArn":""}`)
	s.waitForStarts()
	if a = eksOK(t, s, "GET", "/clusters/c/addons/vpc-cni", "")["addon"]; at(a, "serviceAccountRoleArn") != nil || at(a, "configurationValues") == nil {
		t.Errorf("the role taken away: %v, %v", a, doc)
	}
	if doc := eksOK(t, s, "GET", "/addons/configuration-schemas?addonName=vpc-cni&addonVersion="+eksAddons["vpc-cni"].version, ""); !strings.Contains(fmt.Sprint(doc["configurationSchema"]), "enableNetworkPolicy") {
		t.Errorf("%v", doc)
	}
}

func TestAddonConfigurationsThatDoNotFit(t *testing.T) {
	for values, says := range map[string]string{
		`{"tolerations":{}}`: "list", `{"computeType":"mars"}`: "fargate or ec2", `{"resources":[]}`: "object", `{"nodeSelector":"x"}`: "object",
	} {
		if _, err := addonPatch("coredns", values); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", values, err)
		}
	}
	was, err := addonPatch("coredns", `{"tolerations":[{"key":"a"}],"computeType":"Fargate","podAnnotations":{"x":"y"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(nullsFor(was, nil)); got != "map[spec:map[template:map[metadata:map[annotations:map[eks.amazonaws.com/compute-type:<nil> x:<nil>]] spec:map[tolerations:<nil>]]]]" {
		t.Error(got)
	}
	if got := nullsFor(was, was); len(got) != 0 {
		t.Errorf("nothing changed, and this comes off: %v", got)
	}
}

func TestOneFargateProfileIsDeletedAtATime(t *testing.T) {
	s, _, _ := runningCluster(t)
	for _, name := range []string{"a", "b"} {
		eksOK(t, s, "POST", "/clusters/c/fargate-profiles", `{"fargateProfileName":"`+name+`",`+execRole+`,"selectors":[{"namespace":"`+name+`"}]}`)
		s.waitForStarts()
	}
	_ = updateTyped(s, s.eksFargateARN("c", "a"), func(p *eksFargateProfile) { p.Status = eksDeleting })
	eksRefused(t, s, "DELETE", "/clusters/c/fargate-profiles/b", "", "ResourceInUseException", "Cannot delete")
	if rec, _ := restJSON(t, s, "POST", "/_nimbus/eks-fargate/c", `{}`); rec.Code != 400 {
		t.Errorf("not a review: %d", rec.Code)
	}
	// A start that ends after the delete was asked for leaves it deleting.
	s.provisionFargateProfile("c", "a")
	if p, _ := s.loadFargateProfile("c", "a"); p.Status != eksDeleting {
		t.Errorf("it reads %s", p.Status)
	}
}
