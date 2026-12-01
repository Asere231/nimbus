package aws

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// EC2 resource-level permissions.
//
// `docs/ROADMAP.md` said every EC2 action authorized against "*", so a
// policy restricting `ec2:TerminateInstances` to one instance id granted
// it on all of them -- "too much rather than too little, which is the
// direction a client cannot be hurt by, but it means a narrow EC2 policy
// cannot be PROVEN narrow". For a project whose point is showing whether
// permissions are right, that is the one thing worth being able to prove.
//
// Narrowing is also the direction that CAN hurt: if Nimbus composes an
// ARN a real policy does not match, a working narrow policy becomes a
// refused apply. So the ARN shape is pinned first, and the policy in
// every test below is one somebody would really write.

func ec2Status(t *testing.T, s *Server, key, action string, pairs ...string) (int, string) {
	t.Helper()
	form := url.Values{"Action": {action}, "Version": {"2016-11-15"}}
	for i := 0; i+1 < len(pairs); i += 2 {
		form.Set(pairs[i], pairs[i+1])
	}
	rec := asKey(t, s, key, "ec2", http.MethodPost, "/", form.Encode())
	return rec.Code, rec.Body.String()
}

// The ARN has to be exactly what real AWS names the resource, because a
// policy granting a specific one stops matching otherwise -- and the
// kinds are their own vocabulary, not the id prefix with a hyphen.
func TestAnEC2ResourceARNMatchesAWSsShape(t *testing.T) {
	s := newEnforcingServer(t, "")
	want := fmt.Sprintf("arn:aws:ec2:%s:%s:", s.cfg.Region, s.cfg.AccountID)

	if got := s.ec2ARN("instance", "i-0123"); got != want+"instance/i-0123" {
		t.Errorf("instance ARN = %q", got)
	}
	for id, kind := range map[string]string{
		"i-1":      "instance",
		"vpc-1":    "vpc",
		"subnet-1": "subnet",
		"sg-1":     "security-group",
		"rtb-1":    "route-table",
		"igw-1":    "internet-gateway",
		"nat-1":    "natgateway",
	} {
		got, ok := ec2KindForID(id)
		if !ok || got != kind {
			t.Errorf("ec2KindForID(%q) = %q, %v; want %q", id, got, ok, kind)
		}
	}
	// An id Nimbus does not know must NOT be guessed at: a made-up kind
	// composes an ARN no policy can match, which refuses a request that
	// should have been allowed.
	if _, ok := ec2KindForID("zzz-1"); ok {
		t.Error("an unknown id prefix was given a kind")
	}
	if _, ok := ec2KindForID("noseparator"); ok {
		t.Error("an id with no prefix was given a kind")
	}
}

// The headline case, and the one the entry said could not be proven.
func TestANarrowInstancePolicyIsProvenNarrow(t *testing.T) {
	s := newEnforcingServer(t, "")
	mine, theirs := "i-0000000000000mine", "i-000000000000thers"

	makeRole(t, s, "operator", fmt.Sprintf(`{
	  "Version": "2012-10-17",
	  "Statement": [{
	    "Effect": "Allow",
	    "Action": ["ec2:StopInstances", "ec2:StartInstances"],
	    "Resource": "arn:aws:ec2:%s:%s:instance/%s"
	  }]
	}`, s.cfg.Region, s.cfg.AccountID, mine))

	// The granted instance.
	if code, body := ec2Status(t, s, "operator", "StopInstances", "InstanceId.1", mine); code == 403 {
		t.Fatalf("a policy naming %s refused it: %s", mine, body)
	}
	// And not the other one.
	code, body := ec2Status(t, s, "operator", "StopInstances", "InstanceId.1", theirs)
	if code != 403 {
		t.Fatalf("stopping %s was allowed by a policy naming only %s: %d", theirs, mine, code)
	}
	// The refusal names the instance, which is the thing to go and look
	// at -- a denial naming "*" would say nothing.
	if !strings.Contains(body, theirs) {
		t.Errorf("the refusal does not name the instance:\n%s", body)
	}
}

// A request naming SEVERAL resources needs permission on every one. Real
// AWS refuses the whole call rather than acting on the subset it may:
// terminating two instances with access to one terminates neither.
func TestEveryInstanceInARequestMustBeAllowed(t *testing.T) {
	s := newEnforcingServer(t, "")
	mine, theirs := "i-0000000000000mine", "i-000000000000thers"

	makeRole(t, s, "operator", fmt.Sprintf(`{
	  "Version": "2012-10-17",
	  "Statement": [{
	    "Effect": "Allow", "Action": "ec2:TerminateInstances",
	    "Resource": "arn:aws:ec2:%s:%s:instance/%s"
	  }]
	}`, s.cfg.Region, s.cfg.AccountID, mine))

	code, body := ec2Status(t, s, "operator", "TerminateInstances",
		"InstanceId.1", mine, "InstanceId.2", theirs)
	if code != 403 {
		t.Fatalf("a call naming an allowed AND a forbidden instance was permitted: %d %s", code, body)
	}
	// And it is the FORBIDDEN one that is named, not the first in the
	// list -- otherwise the message sends somebody to the wrong instance.
	if !strings.Contains(body, theirs) {
		t.Errorf("the refusal names the wrong instance:\n%s", body)
	}
}

// Tagging is the one action whose resources are of MIXED kinds, read off
// each id's own prefix. "May tag only its own instances" is a policy
// people really write.
func TestTaggingIsAuthorizedPerResourceKind(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "tagger", fmt.Sprintf(`{
	  "Version": "2012-10-17",
	  "Statement": [{
	    "Effect": "Allow", "Action": "ec2:CreateTags",
	    "Resource": "arn:aws:ec2:%s:%s:instance/*"
	  }]
	}`, s.cfg.Region, s.cfg.AccountID))

	// An instance: allowed by instance/*.
	if code, body := ec2Status(t, s, "tagger", "CreateTags",
		"ResourceId.1", "i-123", "Tag.1.Key", "Name", "Tag.1.Value", "web"); code == 403 {
		t.Fatalf("tagging an instance was refused by a policy granting instance/*: %s", body)
	}
	// A VPC: not.
	code, body := ec2Status(t, s, "tagger", "CreateTags",
		"ResourceId.1", "vpc-123", "Tag.1.Key", "Name", "Tag.1.Value", "net")
	if code != 403 {
		t.Fatalf("tagging a vpc was allowed by a policy granting only instance/*: %d", code)
	}
	if !strings.Contains(body, "vpc-123") {
		t.Errorf("the refusal does not name the vpc:\n%s", body)
	}
}

// Every Describe still authorizes against "*", because AWS itself requires
// that for a filter-based query -- it has no single resource. A policy
// written the way AWS documents it must keep working.
func TestADescribeStillAuthorizesAgainstStar(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "viewer", `{
	  "Version": "2012-10-17",
	  "Statement": [{"Effect": "Allow", "Action": "ec2:Describe*", "Resource": "*"}]
	}`)

	for _, action := range []string{"DescribeInstances", "DescribeVpcs", "DescribeSubnets"} {
		if code, body := ec2Status(t, s, "viewer", action); code == 403 {
			t.Errorf("%s was refused for a principal granted ec2:Describe* on *: %s", action, body)
		}
	}
}

// A malformed request is the HANDLER's to explain. Authorization must not
// pre-empt it with a denial naming an empty resource -- the rule
// sts:AssumeRole already follows.
func TestAnActionNamingNoResourceWidensRatherThanRefusing(t *testing.T) {
	s := newEnforcingServer(t, "")
	makeRole(t, s, "operator", `{
	  "Version": "2012-10-17",
	  "Statement": [{"Effect": "Allow", "Action": "ec2:*", "Resource": "*"}]
	}`)

	// No InstanceId at all: whatever happens, it must not be a 403 about
	// a resource nobody named.
	code, body := ec2Status(t, s, "operator", "StopInstances")
	if code == 403 {
		t.Errorf("a request naming no instance was refused by authorization: %s", body)
	}
}

// An id whose kind Nimbus does not know must NOT be given an invented
// ARN, and the reason is the opposite of what "*" suggests.
//
// A policy pattern is matched AGAINST the request's resource, so a
// request resource of "*" is matched only by a policy that itself grants
// "*" -- measured: a policy naming a specific instance does not match a
// request of "*". It is therefore the STRICTEST option, not a widening.
// Composing `arn:aws:ec2:…:zzz/zzz-1` instead would be matched by a broad
// policy like `arn:aws:ec2:…:*`, and would ALLOW something nobody granted.
// Being unable to name a resource should cost access, not grant it.
func TestAnUnknownIDIsNotGivenAnInventedARN(t *testing.T) {
	s := newEnforcingServer(t, "")
	// Broad, but NOT a bare "*": every EC2 resource in this account and
	// region. An invented ARN would slip through this; "*" does not.
	makeRole(t, s, "tagger", fmt.Sprintf(`{
	  "Version": "2012-10-17",
	  "Statement": [{
	    "Effect": "Allow", "Action": "ec2:CreateTags",
	    "Resource": "arn:aws:ec2:%s:%s:*"
	  }]
	}`, s.cfg.Region, s.cfg.AccountID))

	// A known kind is named, so the broad policy covers it.
	if code, body := ec2Status(t, s, "tagger", "CreateTags",
		"ResourceId.1", "i-123", "Tag.1.Key", "k", "Tag.1.Value", "v"); code == 403 {
		t.Fatalf("tagging an instance was refused by a policy granting every EC2 resource: %s", body)
	}

	// An unknown kind cannot be named, so it is refused rather than
	// guessed into something the policy happens to match.
	code, _ := ec2Status(t, s, "tagger", "CreateTags",
		"ResourceId.1", "zzz-123", "Tag.1.Key", "k", "Tag.1.Value", "v")
	if code != 403 {
		t.Errorf("an id of unknown kind was allowed (%d): its ARN was guessed at, and a "+
			"broad policy matched the guess", code)
	}
}
